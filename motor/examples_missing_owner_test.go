// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// Two external responses define different media types on the same line. Each finding must keep its own file:
// a search by line, column and content matches either file, and the motor then collapses the two findings.
func TestExamplesMissing_MediaTypeKeepsAuthoredFile(t *testing.T) {
	for _, variant := range []struct {
		name       string
		betaPrefix string
		referenced bool
	}{
		{name: "matching lines"},
		{name: "referenced media at matching lines", referenced: true},
		{name: "different lines", betaPrefix: strings.Repeat("\n", 9)},
	} {
		t.Run(variant.name, func(t *testing.T) {
			dir, specPath, specBytes := writeExternalMediaTypeFixture(t, variant.betaPrefix, variant.referenced)
			rule := rulesets.GetOAS3ExamplesMissingRule()
			ruleSet := &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}}

			for i := 0; i < 20; i++ {
				results := ApplyRulesToRuleSet(&RuleSetExecution{
					RuleSet:           ruleSet,
					Spec:              specBytes,
					SpecFileName:      specPath,
					Base:              dir,
					AllowLookup:       true,
					NodeLookupTimeout: 5 * time.Second,
					SilenceLogs:       true,
				})
				require.Empty(t, results.Errors, "iteration %d", i)

				var got []string
				for _, result := range results.Results {
					if result.RuleId != rulesets.Oas3ExampleMissingCheck ||
						!strings.HasPrefix(result.Message, "media type is missing") {
						continue
					}
					require.NotNil(t, result.Origin, "iteration %d: %s", i, result.Path)
					got = append(got, result.Path+" -> "+filepath.Base(result.Origin.AbsoluteLocation))
				}
				results.ReleaseOwnedResources()
				sort.Strings(got)
				assert.Equal(t, []string{
					"$.paths['/alpha'].get.responses['200'].content['application/json'] -> alpha.yaml",
					"$.paths['/beta'].get.responses['200'].content['application/json'] -> beta.yaml",
				}, got, "iteration %d", i)
			}
		})
	}
}

func writeExternalMediaTypeFixture(t *testing.T, betaPrefix string, referenced bool) (string, string, []byte) {
	t.Helper()
	dir := t.TempDir()
	response := func(name string) string {
		if referenced {
			target := name + "-media.yaml"
			require.NoError(t, os.WriteFile(filepath.Join(dir, target), []byte("\n\n\nschema:\n  type: object\n"), 0o644))
			return "description: " + name + " result\ncontent:\n  application/json:\n    $ref: " + target + "\n"
		}
		return "description: " + name + " result\ncontent:\n  application/json:\n    schema:\n      type: object\n" +
			"      description: " + name + " schema\n"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte(response("alpha")), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "beta.yaml"), []byte(betaPrefix+response("beta")), 0o644))

	specPath := filepath.Join(dir, "openapi.yaml")
	specBytes := []byte(`openapi: 3.0.3
info:
  title: External response sources
  version: 1.0.0
paths:
  /alpha:
    get:
      operationId: alpha
      summary: alpha
      responses:
        '200':
          $ref: alpha.yaml
  /beta:
    get:
      operationId: beta
      summary: beta
      responses:
        '200':
          $ref: beta.yaml
`)
	if referenced {
		specBytes = []byte(strings.Replace(string(specBytes), "3.0.3", "3.2.0", 1))
	}
	require.NoError(t, os.WriteFile(specPath, specBytes, 0o644))
	return dir, specPath, specBytes
}

// Two operation files hold byte-identical inline request bodies, so their property keys sit at the same line and
// column. Each finding must keep its own file, so neither is merged into the other. The path of each finding comes
// from doctor's model lookup by line, which cannot yet tell the two files apart.
func TestExamplesMissing_IdenticalInlinePropertiesKeepTheirFiles(t *testing.T) {
	dir := t.TempDir()
	operation := func(id string) string {
		return "operationId: " + id + "\nsummary: " + id + "\nrequestBody:\n  content:\n    application/json:\n" +
			"      schema:\n        properties:\n          rules:\n            type: array\n            items:\n" +
			"              type: object\nresponses:\n  '204':\n    description: ok\n"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "add.yaml"), []byte(operation("addRules")), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "remove.yaml"), []byte(operation("removeRules")), 0o644))
	specPath := filepath.Join(dir, "openapi.yaml")
	specBytes := []byte("openapi: 3.0.3\ninfo:\n  title: twins\n  version: 1.0.0\npaths:\n  /rules:\n    post:\n" +
		"      $ref: add.yaml\n    delete:\n      $ref: remove.yaml\n")
	require.NoError(t, os.WriteFile(specPath, specBytes, 0o644))

	rule := rulesets.GetOAS3ExamplesMissingRule()
	ruleSet := &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}}
	for i := 0; i < 20; i++ {
		results := ApplyRulesToRuleSet(&RuleSetExecution{
			RuleSet: ruleSet, Spec: specBytes, SpecFileName: specPath, Base: dir,
			AllowLookup: true, NodeLookupTimeout: 5 * time.Second, SilenceLogs: true,
		})
		require.Empty(t, results.Errors, "iteration %d", i)

		var got []string
		for _, result := range results.Results {
			if strings.Contains(result.Message, "`rules`") {
				require.NotNil(t, result.Origin, "iteration %d", i)
				got = append(got, filepath.Base(result.Origin.AbsoluteLocation))
			}
		}
		sort.Strings(got)
		assert.Equal(t, []string{"add.yaml", "remove.yaml"}, got, "iteration %d", i)
	}
}

// A rule on the resolved document reports nodes from the resolved parse. Two operation files with `responses:` at
// the same line and column must each keep their own file. When `responses:` is the first key of the file, the index
// stores the enclosing mapping at that position, not the key.
func TestResolvedRuleFindingsKeepTheirFiles(t *testing.T) {
	for _, variant := range []struct {
		name      string
		operation func(id string) string
	}{
		{name: "responses after operationId", operation: func(id string) string {
			return "operationId: " + id + "\nresponses:\n  '400':\n    description: bad\n"
		}},
		{name: "responses first", operation: func(id string) string {
			return "responses:\n  '400':\n    description: bad\noperationId: " + id + "\n"
		}},
	} {
		t.Run(variant.name, func(t *testing.T) {
			assertResolvedFindingsKeepTheirFiles(t, variant.operation)
		})
	}
}

func assertResolvedFindingsKeepTheirFiles(t *testing.T, operation func(id string) string) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "first.yaml"), []byte(operation("first")), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "second.yaml"), []byte(operation("second")), 0o644))
	specPath := filepath.Join(dir, "openapi.yaml")
	specBytes := []byte("openapi: 3.0.3\ninfo:\n  title: twins\n  version: 1.0.0\npaths:\n  /first:\n    get:\n" +
		"      $ref: first.yaml\n  /second:\n    get:\n      $ref: second.yaml\n")
	require.NoError(t, os.WriteFile(specPath, specBytes, 0o644))

	rs := rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet()
	rule := rs.Rules[rulesets.OperationSuccessResponse]
	require.NotNil(t, rule)
	ruleSet := &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}}
	for i := 0; i < 20; i++ {
		results := ApplyRulesToRuleSet(&RuleSetExecution{
			RuleSet: ruleSet, Spec: specBytes, SpecFileName: specPath, Base: dir,
			AllowLookup: true, NodeLookupTimeout: 5 * time.Second, SilenceLogs: true,
		})
		require.Empty(t, results.Errors, "iteration %d", i)

		var got []string
		for _, result := range results.Results {
			require.NotNil(t, result.Origin, "iteration %d", i)
			got = append(got, result.Path+" -> "+filepath.Base(result.Origin.AbsoluteLocation))
		}
		sort.Strings(got)
		assert.Equal(t, []string{
			"$.paths['/first'].get.responses -> first.yaml",
			"$.paths['/second'].get.responses -> second.yaml",
		}, got, "iteration %d", i)
	}
}

// OpenAPI 3.2 allows a media type to be a $ref. The finding starts at the media type key, which is written in the
// root file, not in the file that holds the referenced mapping. Both media type branches are covered: a schema
// without properties, and a schema whose property has no example.
func TestExamplesMissing_ReferencedMediaTypeKeyStaysInRootFile(t *testing.T) {
	dir := t.TempDir()
	pad := strings.Repeat("# padding\n", 11)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "media.yml"),
		[]byte(pad+"schema:\n  type: object\n  description: plain\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "props.yml"),
		[]byte(pad+"schema:\n  type: object\n  properties:\n    name:\n      type: string\n"), 0o644))
	specPath := filepath.Join(dir, "root.yml")
	specBytes := []byte(`openapi: 3.2.0
info:
  title: media refs
  version: 1.0.0
paths:
  /pets:
    get:
      responses:
        '200':
          content:
            application/json:
              $ref: media.yml
          description: ok
        '201':
          content:
            application/xml:
              $ref: props.yml
          description: ok
`)
	require.NoError(t, os.WriteFile(specPath, specBytes, 0o644))

	rule := rulesets.GetOAS3ExamplesMissingRule()
	ruleSet := &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}}
	results := ApplyRulesToRuleSet(&RuleSetExecution{
		RuleSet: ruleSet, Spec: specBytes, SpecFileName: specPath, Base: dir,
		AllowLookup: true, NodeLookupTimeout: 5 * time.Second, SilenceLogs: true,
	})
	require.Empty(t, results.Errors)

	var got []string
	for _, result := range results.Results {
		if !strings.HasPrefix(result.Message, "media type is missing") {
			continue
		}
		require.NotNil(t, result.Origin, result.Path)
		got = append(got, fmt.Sprintf("%s -> %s:%d", result.Path, filepath.Base(result.Origin.AbsoluteLocation),
			result.Origin.Line))
	}
	sort.Strings(got)
	assert.Equal(t, []string{
		"$.paths['/pets'].get.responses['200'].content['application/json'] -> root.yml:11",
		"$.paths['/pets'].get.responses['201'].content['application/xml'] -> props.yml:12",
	}, got)
}

// The list caches the schema as array items. The other responses use the
// same project property, so one finding must retain each path once.
func TestExamplesMissing_CachedPropertyKeepsDeclaration(t *testing.T) {
	t.Run("plain key", func(t *testing.T) {
		checkCachedPropertyDeclaration(t, "project", "['project']")
	})
	t.Run("literal backslash", func(t *testing.T) {
		checkCachedPropertyDeclaration(t, `project\name`, `["project\\name"]`)
	})
}

func checkCachedPropertyDeclaration(t *testing.T, name, keyPath string) {
	t.Helper()
	dir, path, spec := writeExternalMediaTypeFixture(t, "", false)
	spec = append(spec, `        default:
          $ref: beta.yaml
    post:
      responses:
        default:
          $ref: beta.yaml
  /team's-project:
    get:
      responses:
        '200':
          $ref: beta.yaml
`...)
	require.NoError(t, os.WriteFile(path, spec, 0o644))
	for file, body := range map[string]string{
		"alpha.yaml": `description: list
content:
  application/json:
    schema:
      type: array
      items:
        $ref: project.yaml
`,
		"beta.yaml": fmt.Sprintf(`description: one
content:
  application/json:
    schema:
      properties:
        %s:
          $ref: project.yaml
`, name),
		"project.yaml": "type: object\nproperties:\n  value:\n    type: string\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644))
	}
	rule := rulesets.GetOAS3ExamplesMissingRule()
	results := ApplyRulesToRuleSet(&RuleSetExecution{
		RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
		Spec:    spec, SpecFileName: path, Base: dir, AllowLookup: true, SilenceLogs: true,
	})
	defer results.ReleaseOwnedResources()
	require.Empty(t, results.Errors)
	var found int
	for _, result := range results.Results {
		if result.Message != model.GetStringTemplates().BuildMissingExampleMessage(name) {
			continue
		}
		found++
		require.NotNil(t, result.Origin)
		assert.Equal(t, "beta.yaml", filepath.Base(result.Origin.AbsoluteLocation))
		assert.Equal(t, 6, result.Origin.Line)
		assert.Equal(t, name, result.StartNode.Value)
		property := ".content['application/json'].schema.properties" + keyPath
		want := []string{
			`$.paths["/team's-project"].get.responses['200']` + property,
			"$.paths['/beta'].get.responses['200']" + property,
			"$.paths['/beta'].get.responses['default']" + property,
			"$.paths['/beta'].post.responses['default']" + property,
		}
		assert.Equal(t, want[0], result.Path)
		assert.Equal(t, want, result.Paths)
	}
	require.Equal(t, 1, found)
}

func TestExamplesMissing_DeclaredPropertyPrecedesAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "openapi.yaml")
	spec := []byte(`openapi: 3.0.3
info: {title: Projects, version: '1'}
paths:
  /alpha:
    get:
      responses:
        '200':
          description: List
          content:
            application/json:
              schema:
                type: array
                items:
                  $ref: 'project.yaml#/project'
  /beta:
    get:
      responses:
        '200':
          description: One
          content:
            application/json:
              schema:
                properties:
                  project:
                    $ref: 'project.yaml#/project'
`)
	require.NoError(t, os.WriteFile(path, spec, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "project.yaml"), []byte("project:\n  type: object\n"), 0o644))
	rule := rulesets.GetOAS3ExamplesMissingRule()
	results := ApplyRulesToRuleSet(&RuleSetExecution{
		RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
		Spec:    spec, SpecFileName: path, Base: dir, AllowLookup: true, SilenceLogs: true,
	})
	defer results.ReleaseOwnedResources()
	require.Empty(t, results.Errors)
	for _, result := range results.Results {
		if result.Message == model.GetStringTemplates().BuildMissingExampleMessage("project") {
			const declared = "$.paths['/beta'].get.responses['200'].content['application/json'].schema.properties['project']"
			assert.Equal(t, declared, result.Path)
			assert.Equal(t, []string{
				declared,
				"$.paths['/alpha'].get.responses['200'].content['application/json'].schema.items",
			}, result.Paths)
			return
		}
	}
	t.Fatal("missing project finding")
}
