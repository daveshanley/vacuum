// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/daveshanley/vacuum/model"
	jsplugin "github.com/daveshanley/vacuum/plugin/javascript"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// jsNamedPathLine returns the line of the only place in jsNamedPathSpec that holds text, counting from after.
func jsNamedPathLine(t *testing.T, after, text string) int {
	t.Helper()
	start := strings.Index(jsNamedPathSpec, after)
	require.GreaterOrEqual(t, start, 0, after)
	offset := strings.Index(jsNamedPathSpec[start:], text)
	require.GreaterOrEqual(t, offset, 0, text)
	return strings.Count(jsNamedPathSpec[:start+offset], "\n") + 1
}

func jsResultLines(results []model.RuleFunctionResult) []int {
	lines := make([]int, len(results))
	for i := range results {
		lines[i] = results[i].StartNode.Line
	}
	return lines
}

func TestJSFunctionFindingIsLocatedAtItsNamedPath(t *testing.T) {
	given := jsNamedPathLine(t, "paths:", "  /a:")
	for name, tc := range map[string]struct {
		path string
		line int
	}{
		"scalar":                 {"$.info.title", jsNamedPathLine(t, "info:", "title")},
		"mapping":                {"$.paths['/b']['post']", jsNamedPathLine(t, "post:", "responses")},
		"key with a wildcard":    {"$.paths['/a'].get.responses['200'].content['*/*']", jsNamedPathLine(t, "content:", "schema")},
		"through a reference":    {"$.paths['/a'].get.responses['200'].content['*/*'].schema.properties.tag", jsNamedPathLine(t, "tag:", "type")},
		"document":               {"$", 1},
		"not in the document":    {"$.paths['/nope']", given},
		"selector":               {"$.paths.*.get", given},
		"not a path":             {"somewhere", given},
		"no path":                {"", given},
		"index past the end":     {"$.paths[3]", given},
		"same as the rule's":     {"$.paths", given},
		"below a scalar's value": {"$.info.title.more", given},
	} {
		t.Run(name, func(t *testing.T) {
			results := lintWithJSFunction(t, "$.paths", `
function runRule() {
  return [{ message: "same words", path: `+strconv.Quote(tc.path)+` }];
}`, nil)
			require.Len(t, results, 1)
			result := results[0]
			assert.Equal(t, tc.line, result.StartNode.Line)
			assert.Equal(t, result.StartNode, result.EndNode)
			assert.Equal(t, tc.line, result.Range.Start.Line)
			assert.Equal(t, result.StartNode.Column, result.Range.Start.Char)
			assert.Equal(t, result.Range.Start, result.Range.End)
		})
	}
}

func TestJSBatchFunctionFindingsAreLocatedAtTheirNamedPaths(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths", `
function runRule(inputs) {
  return [
    { message: "same words", path: "$.info.title", input: inputs[0] },
    { message: "same words", path: "$.info.version", input: inputs[0] },
  ];
}`, map[string]any{"batch": true})
	assert.Equal(t, []int{jsNamedPathLine(t, "info:", "title"), jsNamedPathLine(t, "info:", "version")}, jsResultLines(results))
	for _, result := range results {
		if result.Origin != nil {
			assert.Equal(t, result.StartNode.Line, result.Origin.Line)
		}
	}
}

// The Pet and Cat visits both name the one place, so there is one finding.
func TestJSFunctionFindingsFromDifferentNodesNamingOnePlaceAreOne(t *testing.T) {
	results := lintWithJSFunction(t, "$.paths.*", `
function runRule() {
  return [{ message: "same words", path: "$.info.title" }];
}`, nil)
	assert.Equal(t, []string{"$.info.title"}, jsResultPaths(results))
}

func TestJSFunctionFindingInAnotherFileIsLocatedThere(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pet.yaml"), []byte("type: object\ndescription: a pet\nproperties:\n  name:\n    type: string\n"), 0o600))
	spec := []byte("openapi: 3.1.0\ninfo:\n  title: files\n  version: 1.0.0\npaths: {}\ncomponents:\n  schemas:\n    Pet:\n      $ref: ./pet.yaml\n")
	path := filepath.Join(dir, "root.yaml")
	require.NoError(t, os.WriteFile(path, spec, 0o600))
	function := jsplugin.NewJSRuleFunction("namedPaths", `
function runRule() {
  return [
    { message: "same words", path: "$.components.schemas.Pet.properties.name" },
    { message: "same words", path: "$.info.title" },
  ];
}`)
	rule := &model.Rule{
		Id: "named-paths", Given: "$.components", Resolved: true, Severity: model.SeverityError,
		RuleCategory: model.RuleCategories[model.CategoryValidation], Then: model.RuleAction{Function: "namedPaths"},
	}
	result := ApplyRulesToRuleSet(&RuleSetExecution{
		RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
		Spec:    spec, SpecFileName: path, Base: dir, AllowLookup: true, SilenceLogs: true,
		CustomFunctions: map[string]model.RuleFunction{"namedPaths": function},
	})
	t.Cleanup(result.ReleaseOwnedResources)
	require.Empty(t, result.Errors)
	require.Len(t, result.Results, 2)
	for _, finding := range result.Results {
		require.NotNil(t, finding.Origin, finding.Path)
		if finding.Path == "$.info.title" {
			assert.Equal(t, "root.yaml", filepath.Base(finding.Origin.AbsoluteLocation))
			assert.Equal(t, 3, finding.Origin.Line)
		} else {
			assert.Equal(t, "pet.yaml", filepath.Base(finding.Origin.AbsoluteLocation))
			assert.Equal(t, 5, finding.Origin.Line)
		}
	}
}

// An auto-fix edits the node its rule selected, wherever the finding is shown.
func TestAutoFixReceivesTheGivenNodeOfAFindingWithANamedPath(t *testing.T) {
	for _, resolved := range []bool{true, false} {
		t.Run(strconv.FormatBool(resolved), func(t *testing.T) {
			function := jsplugin.NewJSRuleFunction("namedPaths", `
function runRule(input) {
  return input === "fixed" ? [] : [{ message: "same words", path: "$.info.version" }];
}`)
			rule := &model.Rule{
				Id: "named-paths", Given: "$.info.title", Resolved: resolved, Severity: model.SeverityError, AutoFixFunction: "fix",
				RuleCategory: model.RuleCategories[model.CategoryValidation], Then: model.RuleAction{Function: "namedPaths"},
			}
			result := ApplyRulesToRuleSet(&RuleSetExecution{
				RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
				Spec:    []byte(jsNamedPathSpec), SilenceLogs: true, ApplyAutoFixes: true,
				CustomFunctions: map[string]model.RuleFunction{"namedPaths": function},
				AutoFixFunctions: map[string]model.AutoFixFunction{"fix": func(node, _ *yaml.Node, _ *model.RuleFunctionContext) (*yaml.Node, error) {
					node.Value = "fixed"
					return node, nil
				}},
			})
			t.Cleanup(result.ReleaseOwnedResources)
			require.Empty(t, result.Errors)
			assert.Empty(t, result.Results)
			assert.Len(t, result.FixedResults, 1)
			assert.Contains(t, string(result.ModifiedSpec), "title: fixed")
			assert.Contains(t, string(result.ModifiedSpec), "version: 1.0.0")
		})
	}
}
