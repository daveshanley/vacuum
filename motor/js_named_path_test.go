// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"fmt"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/plugin"
	jsplugin "github.com/daveshanley/vacuum/plugin/javascript"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

const jsNamedPathSpec = `openapi: 3.1.0
info:
  title: named paths
  version: 1.0.0
paths:
  /a:
    get:
      responses:
        '200':
          description: ok
          content:
            '*/*':
              schema:
                $ref: '#/components/schemas/Pet'
  /b:
    post:
      responses:
        '201':
          description: ok
          content:
            '*/*':
              schema:
                $ref: '#/components/schemas/Pet'
  /c:
    get:
      responses:
        '200':
          description: ok
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Pet'
components:
  schemas:
    Pet:
      type: object
      properties:
        name:
          type: string
        tag:
          type: string
`

// lintWithJSFunction runs one rule, backed by a JavaScript custom function, over jsNamedPathSpec.
func lintWithJSFunction(t *testing.T, given any, script string, options map[string]any) []model.RuleFunctionResult {
	t.Helper()
	function := jsplugin.NewJSRuleFunction("namedPaths", script)
	plugin.RegisterCoreFunctions(function)
	require.NoError(t, function.CheckScript())
	rule := &model.Rule{
		Id:           "named-paths",
		Given:        given,
		Resolved:     true,
		RuleCategory: model.RuleCategories[model.CategoryValidation],
		Type:         rulesets.Validation,
		Severity:     model.SeverityError,
		Then:         model.RuleAction{Function: "namedPaths", FunctionOptions: options},
	}
	result := ApplyRulesToRuleSet(&RuleSetExecution{
		RuleSet:         &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
		Spec:            []byte(jsNamedPathSpec),
		SilenceLogs:     true,
		CustomFunctions: map[string]model.RuleFunction{"namedPaths": function},
	})
	t.Cleanup(result.ReleaseOwnedResources)
	require.Empty(t, result.Errors)
	return result.Results
}

func jsResultPaths(results []model.RuleFunctionResult) []string {
	paths := make([]string, len(results))
	for i := range results {
		paths[i] = results[i].Path
	}
	return paths
}

// A JavaScript function's findings all carry the line of the node it was given,
// so only the paths it names tell them apart.
func TestJSFunctionFindingsWithDifferentNamedPathsAreAllKept(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths", `
function runRule(input) {
  const results = [];
  for (const path of Object.keys(input).sort()) {
    for (const method of Object.keys(input[path]).sort()) {
      results.push({ message: "same words", path: "$.paths['" + path + "']['" + method + "']" });
    }
  }
  return results;
}`, nil)

	assert.Equal(t, []string{"$.paths['/a']['get']", "$.paths['/b']['post']", "$.paths['/c']['get']"}, jsResultPaths(results))
	for _, result := range results {
		assert.Empty(t, result.Paths)
	}
}

func TestJSBatchFunctionFindingsWithDifferentNamedPathsAreAllKept(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths", `
function runRule(inputs) {
  const results = [];
  for (const input of inputs) {
    for (const path of Object.keys(input.value).sort()) {
      results.push({ message: "same words", path: "$.paths['" + path + "']", input: input });
    }
  }
  return results;
}`, map[string]any{"batch": true})

	assert.Equal(t, []string{"$.paths['/a']", "$.paths['/b']", "$.paths['/c']"}, jsResultPaths(results))
}

// '*/*' is a media type here, not a selector to be replaced by the given node's path.
func TestJSFunctionNamedPathWithWildcardMediaTypeIsKept(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths", `
function runRule() {
  return [
    { message: "same words", path: "$.paths['/a'].get.responses['200'].content['*/*']" },
    { message: "same words", path: "$.paths['/b'].post.responses['201'].content['*/*']" },
  ];
}`, nil)

	assert.Equal(t, []string{
		"$.paths['/a'].get.responses['200'].content['*/*']",
		"$.paths['/b'].post.responses['201'].content['*/*']",
	}, jsResultPaths(results))
}

// The Pet schema is one node, visited once for each of the three references to it.
func TestJSFunctionFindingsOnNodeReachedThroughSeveralReferences(t *testing.T) {
	const given = "$.paths.*.*.responses.*.content.*.schema.properties"

	t.Run("no path named", func(t *testing.T) {
		results := lintWithJSFunction(t, given, `
function runRule() {
  return [{ message: "same words" }];
}`, nil)
		require.Len(t, results, 1)
	})

	t.Run("one path named", func(t *testing.T) {
		results := lintWithJSFunction(t, given, `
function runRule() {
  return [{ message: "same words", path: "$.components.schemas.Pet.properties.name" }];
}`, nil)
		assert.Equal(t, []string{"$.components.schemas.Pet.properties.name"}, jsResultPaths(results))
	})

	t.Run("two paths named", func(t *testing.T) {
		results := lintWithJSFunction(t, given, `
function runRule(input) {
  return Object.keys(input).sort().map((name) => ({
    message: "same words",
    path: "$.components.schemas.Pet.properties." + name,
  }));
}`, nil)
		assert.Equal(t, []string{
			"$.components.schemas.Pet.properties.name",
			"$.components.schemas.Pet.properties.tag",
		}, jsResultPaths(results))
	})
}

// The named path must outlast the merge of those three visits, wherever in the document it points.
func TestJSFunctionNamedPathOutsideTheGivenNodeIsKept(t *testing.T) {
	results := lintWithJSFunction(t, "$..properties", `
function runRule() {
  return [
    { message: "same words", path: "$.info.title" },
    { message: "same words", path: "$.info.version" },
  ];
}`, nil)

	assert.Equal(t, []string{"$.info.title", "$.info.version"}, jsResultPaths(results))
	for _, result := range results {
		assert.Empty(t, result.Paths)
	}
}

// A rule given a part of components has its paths completed from the finding's node, which must be the named one.
func TestJSFunctionNamedPathsBelowComponentsAreKept(t *testing.T) {
	results := lintWithJSFunction(t, "$.components.schemas", `
function runRule() {
  return [
    { message: "same words", path: "$.components.schemas.Pet" },
    { message: "same words", path: "$.components.schemas.Pet.properties.tag" },
  ];
}`, nil)

	assert.Equal(t, []string{
		"$.components.schemas['Pet']",
		"$.components.schemas['Pet'].properties['tag']",
	}, jsResultPaths(results))
	// Each lists the uses of its own schema or property, not those of the given node.
	assert.Contains(t, results[0].Paths, "$.paths['/a'].get.responses['200'].content['*/*'].schema")
	assert.Contains(t, results[1].Paths, "$.paths['/a'].get.responses['200'].content['*/*'].schema.properties['tag']")
}

func TestJSFunctionNamedPathsOnSelectedKeyAreKept(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths['/a']~", `
function runRule() {
  return [
    { message: "same words", path: "$.paths['/a'].get" },
    { message: "same words", path: "$.paths['/a'].post" },
  ];
}`, nil)

	assert.Equal(t, []string{"$.paths['/a'].get", "$.paths['/a'].post"}, jsResultPaths(results))
}

// Two uses of one schema are two places when the function names them, and each still lists the other uses.
func TestJSFunctionNamedPathsThroughReferencesAreKept(t *testing.T) {
	first := "$.paths['/a'].get.responses['200'].content['*/*'].schema.properties"
	second := "$.paths['/c'].get.responses['200'].content['application/json'].schema.properties"
	results := lintWithJSFunction(t, "$..properties", `
function runRule() {
  return [
    { message: "same words", path: "`+first+`" },
    { message: "same words", path: "`+second+`" },
  ];
}`, nil)

	assert.Equal(t, []string{first, second}, jsResultPaths(results))
	for _, result := range results {
		if len(result.Paths) > 0 {
			assert.Equal(t, result.Path, result.Paths[0])
		}
	}
}

// Findings passed on from a core function carry the given selector as their path,
// which names no place of its own.
func TestJSFunctionPassingOnCoreFindingsKeepsOnePerNode(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths.*.*.responses.*.content.*.schema.properties", `
function runRule(input) {
  return vacuum_truthy(input.missing || "", context);
}`, nil)
	require.Len(t, results, 1)
	assert.NotContains(t, results[0].Path, "*.*")
}

// OpenLint takes the path of a resolved finding from the document again, by the node the function was given.
func TestOpenLintJSFunctionFindingsWithDifferentNamedPathsAreAllKept(t *testing.T) {
	const script = `
function getSchema() { return { name: "namedPaths" }; }
function runRule() {
  return [
    { message: "same words", path: "$.paths['/a'].get" },
    { message: "same words", path: "$.paths['/b'].post" },
  ];
}`
	for name, then := range map[string]model.RuleAction{
		"given node":    {Function: "namedPaths"},
		"missing field": {Function: "namedPaths", Field: "missing"},
	} {
		for _, resolved := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s resolved %t", name, resolved), func(t *testing.T) {
				function := jsplugin.NewJSRuleFunction("namedPaths", script)
				rule := &model.Rule{
					Id: "named-paths", Given: "$.paths", Resolved: resolved, Severity: model.SeverityError,
					RuleCategory: model.RuleCategories[model.CategoryValidation], Then: then,
				}
				result := ApplyRulesToRuleSetWithOptions(&RuleSetExecution{
					RuleSet:         &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
					Spec:            []byte(jsNamedPathSpec),
					SilenceLogs:     true,
					CustomFunctions: map[string]model.RuleFunction{"namedPaths": function},
				}, &ExecutionOptions{Contract: model.OpenLintV1Draft})
				t.Cleanup(result.ReleaseOwnedResources)
				require.Empty(t, result.Errors)
				assert.Equal(t, []string{"$.paths['/a'].get", "$.paths['/b'].post"}, jsResultPaths(result.Results))
			})
		}
	}
}

// A core function that a script calls is given a value, not a node, so it cannot say where the value is. It
// answers with the first given path or with "unknown", and neither moves the finding.
func TestJSFunctionPassingOnCoreFindingsWithSeveralGivenPaths(t *testing.T) {
	type finding struct {
		line int
		path string
	}
	for script, want := range map[string][]finding{
		`return vacuum_truthy(input.nope || "", context)`:                                    {{3, "$.info"}, {7, "$.info"}},
		`return vacuum_truthy("", context).map(r => ({ message: r.message, path: r.path }))`: {{3, "$.info"}, {7, "$.info"}},
		`return vacuum_pattern("Upper", context)`:                                            {{3, "$.info"}, {7, "$.paths['/a']"}},
		`return [{ message: "same words", path: "$.info.title" }]`:                           {{3, "$.info.title"}},
	} {
		for _, given := range []any{[]string{"$.info", "$.paths['/a']"}, []any{"$.info", "$.paths['/a']"}} {
			var got []finding
			for _, result := range lintWithJSFunction(t, given, "function runRule(input) { "+script+" }", map[string]any{"match": "^[a-z]+$"}) {
				got = append(got, finding{result.StartNode.Line, result.Path})
			}
			assert.Equal(t, want, got, script)
		}
	}
}
