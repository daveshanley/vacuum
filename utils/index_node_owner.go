// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
	"iter"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
)

// IndexedNodeFor returns the node that idx stores at the position of node when idx parsed node itself, or nil.
// Each file is parsed on its own, so only the index of the file that holds node can return it. A mapping or a
// sequence starts where its first entry starts and the index keeps the outer node there, so the first entries at that
// position are compared too. The stored node is returned because it is the node a line search would report.
func IndexedNodeFor(idx *index.SpecIndex, node *yaml.Node) *yaml.Node {
	if idx == nil || node == nil {
		return nil
	}
	for stored, candidate := range IndexedNodesAt(idx, node.Line, node.Column) {
		if candidate == node {
			return stored
		}
	}
	return nil
}

// IndexedNodesAt yields the stored node paired with each node the index parsed
// at that position. A mapping and its first key can share a line and column.
func IndexedNodesAt(idx *index.SpecIndex, line, column int) iter.Seq2[*yaml.Node, *yaml.Node] {
	return func(yield func(*yaml.Node, *yaml.Node) bool) {
		stored, _ := idx.GetNode(line, column)
		for n := stored; n != nil && n.Line == line && n.Column == column; n = n.Content[0] {
			if !yield(stored, n) || len(n.Content) == 0 || (n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode) {
				return
			}
			// Resolution can replace a $ref mapping's contents. Its first key
			// belongs here only if this index also parsed the paired value.
			if n.Kind == yaml.MappingNode && len(n.Content) > 1 {
				value := n.Content[1]
				if indexed, _ := idx.GetNode(value.Line, value.Column); indexed != value {
					return
				}
			}
		}
	}
}
