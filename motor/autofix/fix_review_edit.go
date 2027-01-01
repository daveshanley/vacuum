// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"encoding/json"

	"github.com/daveshanley/vacuum/repair"
	"github.com/daveshanley/vacuum/utils"
	"github.com/pb33f/go-yaml"
)

// proposedWrites finds the first operation that writes each place, among those that give it a value.
func proposedWrites(operations []repair.Operation) map[string]repair.Operation {
	writes := make(map[string]repair.Operation)
	for _, op := range operations {
		if _, known := writes[op.Path]; !known && (op.Op == "add" || op.Op == "replace") {
			writes[op.Path] = op
		}
	}
	return writes
}

// sharedValues turns proposed values into text. Findings can share one proposal that holds a large part of the
// document, such as the order of its paths, so they share its text too.
type sharedValues map[*byte]string

func (s sharedValues) text(value json.RawMessage) string {
	if len(value) == 0 {
		return ""
	}
	text, known := s[&value[0]]
	if !known {
		text = string(value)
		s[&value[0]] = text
	}
	return text
}

// The provider identifies a single value edit. Compound transforms must retain
// their linked edits and are never reduced to an independently editable field.
func editableProposalOperation(group []repair.Operation, finding repair.Finding, metadataField string, writes map[string]repair.Operation, nodes map[string]*yaml.Node) (repair.Operation, bool) {
	if len(group) > 0 {
		if len(group) == 1 && group[0].Op == "copy" {
			node := nodes[group[0].From]
			if node == nil {
				return repair.Operation{}, false
			}
			value, err := utils.RenderRepairJSON(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{node}}, nil)
			if err != nil {
				return repair.Operation{}, false
			}
			op := group[0]
			op.Value = value
			return op, true
		}
		if len(group) == 1 && (group[0].Op == "add" || group[0].Op == "replace") {
			return group[0], true
		}
		return repair.Operation{}, false
	}
	if metadataField == "" {
		return repair.Operation{}, false
	}
	op, ok := writes[finding.Pointer+"/"+repair.EscapeToken(metadataField)]
	return op, ok
}
