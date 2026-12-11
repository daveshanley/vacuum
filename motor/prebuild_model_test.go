// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// A second BuildV3Model call returns no errors, so the prebuilt model must carry the first call's errors.
func TestPrebuildV3Model_KeepsBuildErrors(t *testing.T) {
	spec := []byte(`openapi: 3.0.3
info:
  title: broken refs
  version: 1.0.0
paths:
  /a:
    get:
      responses:
        '200':
          description: ok
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Missing'
`)
	control, err := newExecutionControl(nil)
	require.NoError(t, err)
	defer control.Close()

	doc, err := libopenapi.NewDocument(spec)
	require.NoError(t, err)
	built := prebuildV3Model(doc, "", control)
	require.True(t, built.built)
	require.NotNil(t, built.model)
	assert.Error(t, built.errs, "the missing reference is reported once")

	_, again := doc.BuildV3Model()
	assert.NoError(t, again, "a second build returns the cached model without its errors")

	// an override, a non-3 document and a cancelled run do not prebuild
	assert.False(t, prebuildV3Model(doc, model.OAS31, control).built)
	swagger, err := libopenapi.NewDocument([]byte("swagger: '2.0'\ninfo:\n  title: t\n  version: 1\npaths: {}\n"))
	require.NoError(t, err)
	assert.False(t, prebuildV3Model(swagger, "", control).built)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	stopped, err := newExecutionControl(&ExecutionOptions{Context: cancelled})
	require.NoError(t, err)
	defer stopped.Close()
	assert.False(t, prebuildV3Model(doc, "", stopped).built)
}

func TestRuleSetUsesFunction(t *testing.T) {
	recommended := rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet()
	assert.True(t, ruleSetUsesFunction(recommended, "oasDocumentSchema"))
	assert.False(t, ruleSetUsesFunction(recommended, "noSuchFunction"))
	assert.False(t, ruleSetUsesFunction(nil, "oasDocumentSchema"))

	listed := &rulesets.RuleSet{Rules: map[string]*model.Rule{
		"custom": {Then: []any{map[string]any{"function": "truthy"}, map[string]any{"function": "oasDocumentSchema"}}},
	}}
	assert.True(t, ruleSetUsesFunction(listed, "oasDocumentSchema"))

	withNil := &rulesets.RuleSet{Rules: map[string]*model.Rule{
		"removed": nil,
		"custom":  {Then: map[string]any{"function": "truthy"}},
	}}
	assert.False(t, ruleSetUsesFunction(withNil, "oasDocumentSchema"))
}
