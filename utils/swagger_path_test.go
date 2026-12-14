// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package utils

import (
	"fmt"
	"sync"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/testify/require"
)

func swaggerPathContext() model.RuleFunctionContext {
	return model.RuleFunctionContext{Contract: model.NativeContract, SpecInfo: &datamodel.SpecInfo{SpecFormat: model.OAS2}}
}

func checkSwaggerPaths(t *testing.T, root *yaml.Node) *NodePathIndex {
	t.Helper()
	expected := BuildNodePathIndex(root)
	actual := NodePathIndexForContext(swaggerPathContext(), root)
	for node, path := range expected.paths {
		got, ok := actual.Lookup(node)
		require.True(t, ok, path)
		require.Equal(t, path, got)
		want, unique := expected.LookupUnique(node)
		got, ok = actual.LookupUnique(node)
		require.Equal(t, want, got)
		require.Equal(t, unique, ok, path)
	}
	_, ok := actual.Lookup(&yaml.Node{})
	require.False(t, ok)
	return actual
}

func TestSwaggerPathSharedDescendants(t *testing.T) {
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("a.b: [ {name: &item [value, other]}, *item ]\n"), &doc))
	items := doc.Content[0].Content[1]
	items.Content = append(items.Content, nil, items.Content[1])
	root := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{&doc, nil, &doc, &doc}}
	idx := checkSwaggerPaths(t, root)
	require.NotNil(t, idx.positions)
	leaf := items.Content[0].Content[1].Content[0]
	path, unique := idx.LookupUnique(leaf)
	require.False(t, unique)
	require.Equal(t, "$[3]['a.b'][0].name[0]", path)

	ctx := swaggerPathContext()
	ctx.SchemaPathCache = new(sync.Map)
	cached := NodePathIndexForContext(ctx, root)
	require.Same(t, cached, NodePathIndexForContext(ctx, root))
	require.NotNil(t, cached.positions)
	require.Nil(t, NodePathIndexForContext(ctx, nil))
	ctx.SpecInfo = nil
	require.Same(t, cached, NodePathIndexForContext(ctx, root))
	ctx.Contract = model.OpenLintV1Draft
	require.Nil(t, NodePathIndexForContext(ctx, root).positions)
}

func TestSwaggerPathSameRenderedLocation(t *testing.T) {
	key := &yaml.Node{Kind: yaml.ScalarNode, Value: "name"}
	value := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{key}}
	root := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{key, value, key, value}}
	idx := checkSwaggerPaths(t, root)
	require.NotNil(t, idx.positions)
	path, unique := idx.LookupUnique(value)
	require.True(t, unique)
	require.Equal(t, "$.name", path)
	_, unique = idx.LookupUnique(key)
	require.False(t, unique)
}

func TestSwaggerPathComplexKeys(t *testing.T) {
	child := &yaml.Node{Kind: yaml.ScalarNode, Value: "inner"}
	key := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{child}}
	mapping := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{key, {Kind: yaml.ScalarNode, Value: "value"}}}
	outer := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "outer"}, mapping}}
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{outer}}
	root := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{doc}}
	idx := checkSwaggerPaths(t, root)
	_, present := idx.Lookup(child)
	require.False(t, present)
	root.Content = append(root.Content, key)
	idx = checkSwaggerPaths(t, root)
	path, unique := idx.LookupUnique(child)
	require.True(t, unique)
	require.Equal(t, "$[1][0]", path)
}

func BenchmarkSwaggerPathSharedDefinitions(b *testing.B) {
	definition := &yaml.Node{Kind: yaml.MappingNode}
	for i := range 32 {
		definition.Content = append(definition.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: fmt.Sprintf("property%d", i)}, &yaml.Node{Kind: yaml.ScalarNode, Value: "string"})
	}
	root := &yaml.Node{Kind: yaml.MappingNode}
	for i := range 64 {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: fmt.Sprintf("/pets/%d", i)}, definition)
	}
	ctx := swaggerPathContext()
	b.ReportAllocs()
	for b.Loop() {
		idx := NodePathIndexForContext(ctx, root)
		if _, unique := idx.LookupUnique(definition.Content[1]); unique {
			b.Fatal("shared property has a unique location")
		}
	}
}
