// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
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
	stored, ok := idx.GetNode(node.Line, node.Column)
	for candidate := stored; ok; {
		if candidate == node {
			return stored
		}
		ok = (candidate.Kind == yaml.MappingNode || candidate.Kind == yaml.SequenceNode) &&
			len(candidate.Content) > 0 &&
			candidate.Content[0].Line == node.Line && candidate.Content[0].Column == node.Column
		if ok {
			candidate = candidate.Content[0]
		}
	}
	return nil
}
