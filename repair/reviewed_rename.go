// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package repair

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pb33f/go-yaml"
)

// A property rename is a coordinated migration. The name is written in more places than the schema that declares
// it: the required lists of that schema and of every schema applied together with it, and every piece of authored
// data the schema describes, wherever a reference carries it: examples, defaults, constants and enumerations of
// schemas, and the examples of media types, parameters and headers. renameMigration finds them all, or gives the
// reason the rename cannot be made safely.
type renameMigration struct {
	nodes    map[string]*yaml.Node
	paths    map[*yaml.Node]string
	schema   *yaml.Node
	old, new string
	oas2     bool
	closures map[*yaml.Node][]*yaml.Node
	walked   map[[2]*yaml.Node]bool
	moved    map[*yaml.Node]bool
	data     []string
	reason   string
}

const (
	renameNeedsLocalReferences = "property renaming requires references that resolve within the document"
	renameNeedsOpenAPI         = "property renaming does not follow references in AsyncAPI documents"
	renameNeedsMigration       = "property has dependent constraints or data requiring coordinated migration"
)

// Names in these positions are chosen by the author, so "example" or "default" there is a name, not data.
var renameNamePositions = map[string]bool{
	"properties": true, "patternProperties": true, "$defs": true, "definitions": true, "dependentSchemas": true,
	"schemas": true, "responses": true, "parameters": true, "headers": true, "requestBodies": true, "content": true,
	"paths": true, "callbacks": true, "links": true, "securitySchemes": true, "variables": true, "pathItems": true,
	"webhooks": true,
}

// renamePath reads a pointer: whether it leads into authored data or an extension rather than the contract, and
// whether its last part is a name the author chose.
func renamePath(parts []string) (data, named bool) {
	for i, part := range parts {
		// A name follows a container, unless that container is itself somebody's name.
		named = i > 0 && !named && renameNamePositions[parts[i-1]]
		if named {
			continue
		}
		if strings.HasPrefix(part, "x-") {
			return true, false
		}
		switch part {
		case "example", "examples", "default", "enum", "const":
			return true, false
		}
	}
	return false, named
}

// renameDataPath reports whether a pointer leads into authored data or an extension rather than the contract.
func renameDataPath(parts []string) bool {
	data, _ := renamePath(parts)
	return data
}

var renameRuntimePointer = regexp.MustCompile(`\$(?:request|response)\.body#(/[^\s{}"']*)`)

// target follows a reference to the node it names, or returns nil.
func (m *renameMigration) target(n *yaml.Node) *yaml.Node {
	ref := field(n, "$ref")
	if ref == nil || ref.Kind != yaml.ScalarNode || !strings.HasPrefix(ref.Value, "#") {
		return nil
	}
	pointer, err := url.PathUnescape(ref.Value[1:])
	if err != nil {
		return nil
	}
	return m.nodes[pointer]
}

// closure lists a schema with every schema applied to the same instance along with it: what it refers to, and the
// members of its compositions and conditions, all the way down.
func (m *renameMigration) closure(n *yaml.Node) []*yaml.Node {
	if all, ok := m.closures[n]; ok {
		return all
	}
	seen := map[*yaml.Node]bool{}
	var all []*yaml.Node
	var visit func(*yaml.Node)
	visit = func(x *yaml.Node) {
		if x == nil || x.Kind != yaml.MappingNode || seen[x] {
			return
		}
		seen[x] = true
		all = append(all, x)
		visit(m.target(x))
		for _, key := range []string{"allOf", "oneOf", "anyOf"} {
			if members := field(x, key); members != nil && members.Kind == yaml.SequenceNode {
				for _, member := range members.Content {
					visit(member)
				}
			}
		}
		for _, key := range []string{"if", "then", "else"} {
			visit(field(x, key))
		}
	}
	visit(n)
	m.closures[n] = all
	return all
}

// walk follows a value through the schema that describes it and records every mapping that holds the old name
// as an instance of the renamed schema.
func (m *renameMigration) walk(schema, value *yaml.Node, pointer string) {
	if schema == nil || value == nil || m.reason != "" {
		return
	}
	pair := [2]*yaml.Node{schema, value}
	if m.walked[pair] {
		return
	}
	m.walked[pair] = true
	for _, n := range m.closure(schema) {
		switch value.Kind {
		case yaml.MappingNode:
			if n == m.schema {
				if _, held := mapIndex(value, m.old); held && !m.moved[value] {
					if _, taken := mapIndex(value, m.new); taken {
						m.reason = "normalized example key already exists"
						return
					}
					m.moved[value] = true
					m.data = append(m.data, pointer)
				}
			}
			properties, patterns, extra := field(n, "properties"), field(n, "patternProperties"), field(n, "additionalProperties")
			for i := 0; i+1 < len(value.Content); i += 2 {
				key, at := value.Content[i].Value, pointer+"/"+EscapeToken(value.Content[i].Value)
				if child := field(properties, key); child != nil {
					m.walk(child, value.Content[i+1], at)
					continue
				}
				if patterns != nil && patterns.Kind == yaml.MappingNode {
					for j := 1; j < len(patterns.Content); j += 2 {
						m.walk(patterns.Content[j], value.Content[i+1], at)
					}
				}
				m.walk(extra, value.Content[i+1], at)
			}
		case yaml.SequenceNode:
			items, prefix := field(n, "items"), field(n, "prefixItems")
			for i, element := range value.Content {
				at := pointer + "/" + strconv.Itoa(i)
				switch {
				case prefix != nil && prefix.Kind == yaml.SequenceNode && i < len(prefix.Content):
					m.walk(prefix.Content[i], element, at)
				case items != nil && items.Kind == yaml.SequenceNode:
					if i < len(items.Content) {
						m.walk(items.Content[i], element, at)
					}
				default:
					m.walk(items, element, at)
				}
			}
		}
	}
}

// schemas finds every schema in the document, in a stable order.
func (m *renameMigration) schemas(root *yaml.Node, pointers []string) []*yaml.Node {
	seen := map[*yaml.Node]bool{}
	var all []*yaml.Node
	var add func(*yaml.Node)
	each := func(n *yaml.Node) {
		if n == nil {
			return
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 1; i < len(n.Content); i += 2 {
				add(n.Content[i])
			}
		case yaml.SequenceNode:
			for _, member := range n.Content {
				add(member)
			}
		}
	}
	add = func(n *yaml.Node) {
		if n == nil || n.Kind != yaml.MappingNode || seen[n] {
			return
		}
		seen[n] = true
		all = append(all, n)
		add(m.target(n))
		for _, key := range []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "allOf", "oneOf", "anyOf", "prefixItems"} {
			each(field(n, key))
		}
		if items := field(n, "items"); items != nil && items.Kind == yaml.SequenceNode {
			each(items)
		}
		for _, key := range []string{"items", "additionalProperties", "additionalItems", "not", "if", "then", "else", "contains", "propertyNames", "unevaluatedProperties", "unevaluatedItems"} {
			add(field(n, key))
		}
	}
	bare := true
	for _, key := range []string{"openapi", "swagger", "asyncapi", "arazzo"} {
		if field(root, key) != nil {
			bare = false
		}
	}
	if bare {
		add(root)
	}
	for _, pointer := range pointers {
		parts, _ := tokens(pointer)
		if len(parts) == 0 || renameDataPath(parts) {
			continue
		}
		last := parts[len(parts)-1]
		switch {
		case last == "schema":
			add(m.nodes[pointer])
		case len(parts) == 3 && parts[0] == "components" && parts[1] == "schemas":
			add(m.nodes[pointer])
		case len(parts) == 2 && (parts[0] == "definitions" || parts[0] == "$defs"):
			add(m.nodes[pointer])
		}
	}
	return all
}

// reviewedCoordinatedRename renames one schema property and everything written in its name.
func reviewedCoordinatedRename(root *yaml.Node, nodes map[string]*yaml.Node, schemaPath, old, value string) ([]Operation, string) {
	m := &renameMigration{
		nodes: nodes, paths: make(map[*yaml.Node]string, len(nodes)), schema: nodes[schemaPath], old: old, new: value,
		oas2: field(root, "swagger") != nil, closures: map[*yaml.Node][]*yaml.Node{}, walked: map[[2]*yaml.Node]bool{}, moved: map[*yaml.Node]bool{},
	}
	pointers := make([]string, 0, len(nodes))
	for pointer, node := range nodes {
		pointers = append(pointers, pointer)
		m.paths[node] = pointer
	}
	sort.Strings(pointers)

	// The name must not be one that something outside the schemas depends on.
	for _, pointer := range pointers {
		node := nodes[pointer]
		parts, _ := tokens(pointer)
		if len(parts) == 0 || renameDataPath(parts) {
			continue
		}
		if parts[len(parts)-1] == "discriminator" {
			name := node
			if node.Kind == yaml.MappingNode {
				name = field(node, "propertyName")
			}
			if name != nil && name.Kind == yaml.ScalarNode && name.Value == old {
				return nil, "property is a discriminator"
			}
		}
		if node.Kind == yaml.ScalarNode && strings.Contains(node.Value, "#/") {
			for _, found := range renameRuntimePointer.FindAllStringSubmatch(node.Value, -1) {
				used, _ := tokens(found[1])
				for _, token := range used {
					if token == old {
						return nil, "property is used by a runtime expression"
					}
				}
			}
		}
	}

	// Every schema applied to an instance together with this one has a say in the name.
	all := m.schemas(root, pointers)
	together := map[*yaml.Node]bool{m.schema: true}
	for _, candidate := range append([]*yaml.Node{m.schema}, all...) {
		members := m.closure(candidate)
		for _, member := range members {
			if member == m.schema {
				for _, each := range members {
					together[each] = true
				}
				break
			}
		}
	}
	applied := make([]*yaml.Node, 0, len(together))
	for node := range together {
		applied = append(applied, node)
	}
	sort.Slice(applied, func(i, j int) bool { return m.paths[applied[i]] < m.paths[applied[j]] })
	var required []Operation
	for _, node := range applied {
		properties := field(node, "properties")
		if node != m.schema && field(properties, old) != nil {
			return nil, "property is declared by more than one schema applied together"
		}
		if field(properties, value) != nil {
			return nil, "normalized property already exists"
		}
		for _, key := range []string{"dependentRequired", "dependentSchemas", "dependencies", "propertyNames", "patternProperties"} {
			if field(node, key) != nil {
				return nil, renameNeedsMigration
			}
		}
		names := field(node, "required")
		if names == nil {
			continue
		}
		if names.Kind != yaml.SequenceNode {
			if node == m.schema {
				return nil, "required must be an array"
			}
			continue
		}
		for i, name := range names.Content {
			if name.Tag == "!!str" && name.Value == old {
				encoded, _ := json.Marshal(value)
				required = append(required, Operation{Op: "replace", Path: m.paths[node] + "/required/" + strconv.Itoa(i), Value: encoded})
			}
		}
	}
	sort.Slice(required, func(i, j int) bool { return required[i].Path < required[j].Path })

	// Authored data: what sits beside a schema, and what a schema holds itself.
	for _, pointer := range pointers {
		node := nodes[pointer]
		parts, _ := tokens(pointer)
		data, named := renamePath(parts)
		if node.Kind != yaml.MappingNode || data {
			continue
		}
		// A map of names is not a described value, whatever its members are called.
		if len(parts) > 0 && !named && renameNamePositions[parts[len(parts)-1]] {
			continue
		}
		schema := field(node, "schema")
		if schema == nil || schema.Kind != yaml.MappingNode {
			continue
		}
		m.walk(schema, field(node, "example"), pointer+"/example")
		examples := field(node, "examples")
		if examples == nil || examples.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(examples.Content); i += 2 {
			example, at := examples.Content[i+1], pointer+"/examples/"+EscapeToken(examples.Content[i].Value)
			if m.oas2 {
				m.walk(schema, example, at)
				continue
			}
			if named := m.target(example); named != nil {
				example, at = named, m.paths[named]
			}
			m.walk(schema, field(example, "value"), at+"/value")
		}
	}
	for _, schema := range all {
		pointer := m.paths[schema]
		for _, key := range []string{"example", "default", "const"} {
			m.walk(schema, field(schema, key), pointer+"/"+key)
		}
		for _, key := range []string{"examples", "enum"} {
			if values := field(schema, key); values != nil && values.Kind == yaml.SequenceNode {
				for i, each := range values.Content {
					m.walk(schema, each, pointer+"/"+key+"/"+strconv.Itoa(i))
				}
			}
		}
	}
	if m.reason != "" {
		return nil, m.reason
	}

	ops := []Operation{{Op: "move", From: schemaPath + "/properties/" + EscapeToken(old), Path: schemaPath + "/properties/" + EscapeToken(value)}}
	ops = append(ops, required...)
	// A value inside another that is renamed too goes first, while the way to it still holds.
	sort.Slice(m.data, func(i, j int) bool {
		if len(m.data[i]) != len(m.data[j]) {
			return len(m.data[i]) > len(m.data[j])
		}
		return m.data[i] < m.data[j]
	})
	for _, pointer := range m.data {
		ops = append(ops, Operation{Op: "move", From: pointer + "/" + EscapeToken(old), Path: pointer + "/" + EscapeToken(value)})
	}
	return ops, ""
}
