// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
	"testing"

	v3 "github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	highbase "github.com/pb33f/libopenapi/datamodel/high/base"
	lowbase "github.com/pb33f/libopenapi/datamodel/low/base"
	"github.com/pb33f/testify/assert"
)

// valueModel is a located model whose value is set by the test.
type valueModel struct {
	*v3.Foundation
	value any
}

func (m *valueModel) GetValue() any { return m.value }

// untypedLow goes low to a value that has no root node.
type untypedLow struct{}

func (untypedLow) GoLowUntyped() any { return "no root node" }

func TestSchemaRootForOwnNodes_RejectsSchemasWithoutARoot(t *testing.T) {
	key := &yaml.Node{Kind: yaml.ScalarNode, Value: "type"}
	value := &yaml.Node{Kind: yaml.ScalarNode, Value: "object"}

	assert.Nil(t, schemaRootForOwnNodes(nil, key, value))
	assert.Nil(t, schemaRootForOwnNodes(&v3.Schema{}, key, value))
	assert.Nil(t, schemaRootForOwnNodes(&v3.Schema{Value: &highbase.Schema{}}, key, value))

	noRoot := &v3.Schema{Value: highbase.NewSchema(&lowbase.Schema{})}
	assert.Nil(t, schemaRootForOwnNodes(noRoot, nil, value))
	assert.Nil(t, schemaRootForOwnNodes(noRoot, key, value))

	root := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{key, value}}
	rooted := &v3.Schema{Value: highbase.NewSchema(&lowbase.Schema{RootNode: root})}
	assert.Same(t, root, schemaRootForOwnNodes(rooted, key, value))
	assert.Same(t, root, schemaRootForOwnNodes(rooted, key, key))
	assert.Nil(t, schemaRootForOwnNodes(rooted, value, key))
}

func TestModelRootNode_ReturnsNilWhenTheModelHasNoLowRoot(t *testing.T) {
	assert.Nil(t, modelRootNode(&v3.Foundation{}))
	assert.Nil(t, modelRootNode(&valueModel{Foundation: &v3.Foundation{}, value: "not a model"}))
	assert.Nil(t, modelRootNode(&valueModel{Foundation: &v3.Foundation{}, value: untypedLow{}}))

	root := &yaml.Node{Kind: yaml.MappingNode}
	schema := highbase.NewSchema(&lowbase.Schema{RootNode: root})
	assert.Same(t, root, modelRootNode(&valueModel{Foundation: &v3.Foundation{}, value: schema}))
}
