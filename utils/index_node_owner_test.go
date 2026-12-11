// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
	"testing"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

func TestIndexedNodeFor(t *testing.T) {
	document, err := libopenapi.NewDocument([]byte("openapi: 3.1.0\ninfo:\n  title: t\n  version: 1.0.0\n" +
		"tags:\n  - name: a\n"))
	require.NoError(t, err)
	m, errs := document.BuildV3Model()
	require.NoError(t, errs)
	idx := m.Index
	root := idx.GetRootNode().Content[0]

	assert.Nil(t, IndexedNodeFor(nil, root))
	assert.Nil(t, IndexedNodeFor(idx, nil))

	// the first key of the document starts where the root mapping starts.
	firstKey := root.Content[0]
	stored, ok := idx.GetNode(firstKey.Line, firstKey.Column)
	require.True(t, ok)
	assert.Same(t, stored, IndexedNodeFor(idx, firstKey))
	assert.Same(t, stored, IndexedNodeFor(idx, root))

	// a sequence item starts after the dash, so it is stored at its own position.
	tag := m.Model.Tags[0].GoLow().RootNode
	assert.NotNil(t, IndexedNodeFor(idx, tag))

	// an equal node from another parse is not this index's node, at a container or a scalar position.
	assert.Nil(t, IndexedNodeFor(idx, &yaml.Node{Kind: yaml.ScalarNode, Value: "openapi", Line: 1, Column: 1}))
	assert.Nil(t, IndexedNodeFor(idx, &yaml.Node{Kind: yaml.ScalarNode, Value: "info", Line: 2, Column: 1}))
	assert.Nil(t, IndexedNodeFor(idx, &yaml.Node{Kind: yaml.ScalarNode, Line: 900, Column: 1}))
}
