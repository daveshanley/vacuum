// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package repair

import (
	"github.com/pb33f/go-yaml"
	"strings"
)

// hasResourceScope reports whether a part of a document identifies itself as a schema resource.
func hasResourceScope(n *yaml.Node) bool {
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			if child.Value == "$id" || child.Value == "$dynamicAnchor" {
				return true
			}
			continue
		}
		if hasResourceScope(child) {
			return true
		}
	}
	return false
}

func reviewedLocalReference(root *yaml.Node, nodes map[string]*yaml.Node, f Finding) ([]Operation, string) {
	owner, path := reviewedOwner(nodes, f.Pointer)
	ref := field(owner, "$ref")
	if ref == nil || !strings.HasPrefix(ref.Value, "#/") {
		return nil, "a resolved local reference is required"
	}
	targetPath := strings.TrimPrefix(ref.Value, "#")
	target := nodes[targetPath]
	if target == nil || target.Kind != yaml.MappingNode || field(target, "$ref") != nil {
		return nil, "reference target is missing or requires chained resolution"
	}
	switch f.RuleID {
	case "no-$ref-siblings":
		var ops []Operation
		for i := 0; i < len(owner.Content); i += 2 {
			key, value := owner.Content[i], owner.Content[i+1]
			if key.Value == "$ref" {
				continue
			}
			existing := field(target, key.Value)
			if existing == nil || !uncommented(key) || !uncommented(value) {
				return nil, "reference siblings are not redundant or contain comments"
			}
			equal, err := equalNodes(value, existing)
			if err != nil || !equal {
				return nil, "reference siblings differ from the target"
			}
			ops = append(ops, Operation{Op: "remove", Path: path + "/" + EscapeToken(key.Value)})
		}
		return ops, ""
	case "path-item-refs":
		parts, _ := tokens(path)
		targetParts, _ := tokens(targetPath)
		operation := func(p []string) bool {
			return len(p) == 3 && (p[0] == "paths" || p[0] == "webhooks") && reviewedHTTPMethod(p[2]) || len(p) == 4 && p[0] == "components" && p[1] == "pathItems" && reviewedHTTPMethod(p[3])
		}
		if !operation(parts) || !operation(targetParts) || len(owner.Content) != 2 || !uncommented(owner) || !uncommented(target) {
			return nil, "operation inlining requires an exact uncommented local operation"
		}
		if field(target, "operationId") != nil {
			return nil, "operation inlining would duplicate its operationId"
		}
		// Local root references keep their scope. Nested resource identifiers need a
		// resolver-aware transform instead of copying schema resources.
		if hasResourceScope(target) {
			return nil, "operation contains nested schema resource scope"
		}
		return []Operation{{Op: "copy", From: targetPath, Path: path}}, ""
	}
	return nil, "unsupported local reference repair"
}
