// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package openapi

import (
	"testing"

	"github.com/daveshanley/vacuum/model"
	drModel "github.com/pb33f/doctor/model"
	v3 "github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi"
	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// Each finding kind must carry an origin in the file of the model that it reports.
func TestExamplesMissing_FindingsHaveOwnOrigins(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: origins
  version: 1.0.0
paths:
  /pets:
    post:
      parameters:
        - name: filter
          in: query
          schema:
            type: object
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: string
      responses:
        '200':
          description: ok
          headers:
            X-Page:
              schema:
                type: object`

	document, err := libopenapi.NewDocument([]byte(yml))
	require.NoError(t, err)
	m, errs := document.BuildV3Model()
	require.NoError(t, errs)

	rule := buildOpenApiTestRuleAction("$", "examples_missing", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	ctx.Document = document
	ctx.DrDocument = drModel.NewDrDocument(m)
	ctx.Rule = &rule

	res := ExamplesMissing{}.RunRule(nil, ctx)

	byMessage := make(map[string]model.RuleFunctionResult, len(res))
	for _, r := range res {
		byMessage[r.Message] = r
	}
	for _, message := range []string{
		"parameter is missing `examples` or `example`",
		"header is missing `examples` or `example`",
		"media type is missing `examples` or `example`",
		model.GetStringTemplates().BuildMissingExampleMessage("name"),
	} {
		r, ok := byMessage[message]
		require.True(t, ok, "missing finding %q", message)
		require.NotNil(t, r.StartNode, message)
	}

	property := byMessage[model.GetStringTemplates().BuildMissingExampleMessage("name")]
	require.NotNil(t, property.Origin)
	assert.Same(t, m.Index, property.Origin.Index)
	assert.Equal(t, property.StartNode.Line, property.Origin.Line)

	mediaType := byMessage["media type is missing `examples` or `example`"]
	require.NotNil(t, mediaType.Origin)
	assert.Same(t, m.Index, mediaType.Origin.Index)
}

func TestOwnedOrigin_OnlyForNodesTheOwnerParsed(t *testing.T) {
	document, err := libopenapi.NewDocument([]byte("openapi: 3.1.0\ninfo:\n  title: t\n  version: 1.0.0\n"))
	require.NoError(t, err)
	m, errs := document.BuildV3Model()
	require.NoError(t, errs)
	owner := m.Index

	assert.Nil(t, ownedOrigin(nil, owner))
	assert.Nil(t, ownedOrigin(m.Model.Info.GoLow().KeyNode, nil))
	foreign := &yaml.Node{Kind: yaml.ScalarNode, Value: "info", Line: 2, Column: 1}
	assert.Nil(t, ownedOrigin(foreign, owner), "an equal node from another parse is not owned")

	key := m.Model.Info.GoLow().KeyNode
	origin := ownedOrigin(key, owner)
	require.NotNil(t, origin)
	stored, _ := owner.GetNode(key.Line, key.Column)
	assert.Same(t, stored, origin.Node)
	assert.Equal(t, key.Line, origin.Line)
	assert.Equal(t, key.Column, origin.Column)
	assert.Equal(t, owner.GetSpecAbsolutePath(), origin.AbsoluteLocation)
	assert.Same(t, owner, origin.Index)
}

func TestOwnerIndexes_NilWithoutALowModel(t *testing.T) {
	assert.Nil(t, mediaTypeIndex(nil, nil))
	assert.Nil(t, mediaTypeIndex(&v3.MediaType{}, nil))
	assert.Nil(t, mediaTypeIndex(&v3.MediaType{Value: &highv3.MediaType{}}, nil))

	assert.Nil(t, schemaIndex(nil))
	assert.Nil(t, schemaIndex(&v3.Schema{}))
}
