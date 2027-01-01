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
//
// One migration serves every rename in a document. What it holds is true whatever the property: which schemas there
// are, which apply together, and which values each of them describes. A rename then looks only at its own schema and
// at what that leads to.
type renameMigration struct {
	document *reviewIndex
	nodes    map[string]*yaml.Node
	paths    map[*yaml.Node]string
	oas2     bool
	blocked  string            // why nothing in the document can be renamed
	claimed  map[string]string // names that something outside the schemas depends on, and why
	schemas  map[*yaml.Node]bool
	owners   []string                    // what has a schema beside its data, such as a media type
	wider    map[*yaml.Node][]*yaml.Node // the schemas that apply each schema directly
	linked   map[*yaml.Node]bool
	closures map[*yaml.Node][]*yaml.Node
	walked   map[[2]*yaml.Node]bool
	values   map[*yaml.Node][]*yaml.Node // the objects that each schema is applied to directly
	applied  renameScope
}

// renameScope holds the schemas that share their instances with one schema. Findings arrive in the order of their
// places, so the properties of a schema follow each other and the last scope is the one worth keeping.
type renameScope struct {
	schema   *yaml.Node
	together []*yaml.Node // every schema that applies along with it, itself included, in the order of their places
	objects  []*yaml.Node // the authored objects that it describes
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

// joined lists the schemas that one schema applies to its own instance: what it refers to, and the members of its
// compositions and conditions.
func (m *renameMigration) joined(n *yaml.Node) []*yaml.Node {
	var all []*yaml.Node
	add := func(x *yaml.Node) {
		if x != nil && x.Kind == yaml.MappingNode {
			all = append(all, x)
		}
	}
	add(m.target(n))
	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		if members := field(n, key); members != nil && members.Kind == yaml.SequenceNode {
			for _, member := range members.Content {
				add(member)
			}
		}
	}
	for _, key := range []string{"if", "then", "else"} {
		add(field(n, key))
	}
	return all
}

// closure lists a schema with every schema applied to the same instance along with it, all the way down.
func (m *renameMigration) closure(n *yaml.Node) []*yaml.Node {
	if all, ok := m.closures[n]; ok {
		return all
	}
	all := m.reach(n)
	m.closures[n] = all
	return all
}

// reach lists some schemas with every schema that they apply to the same instance.
func (m *renameMigration) reach(from ...*yaml.Node) []*yaml.Node {
	seen := map[*yaml.Node]bool{}
	var all []*yaml.Node
	var visit func(*yaml.Node)
	visit = func(x *yaml.Node) {
		if x == nil || x.Kind != yaml.MappingNode || seen[x] {
			return
		}
		seen[x] = true
		all = append(all, x)
		for _, next := range m.joined(x) {
			visit(next)
		}
	}
	for _, n := range from {
		visit(n)
	}
	return all
}

// link records which schemas apply the ones that n leads to.
func (m *renameMigration) link(n *yaml.Node) {
	if n == nil || n.Kind != yaml.MappingNode || m.linked[n] {
		return
	}
	m.linked[n] = true
	for _, next := range m.joined(n) {
		m.wider[next] = append(m.wider[next], n)
		m.link(next)
	}
}

// walk follows a value through the schema that describes it and records every object against the schema that is
// applied to it.
func (m *renameMigration) walk(schema, value *yaml.Node) {
	if schema == nil || value == nil || m.document.ctx.Err() != nil {
		return
	}
	pair := [2]*yaml.Node{schema, value}
	if m.walked[pair] {
		return
	}
	m.walked[pair] = true
	if value.Kind == yaml.MappingNode {
		m.link(schema)
		m.values[schema] = append(m.values[schema], value)
	}
	for _, n := range m.closure(schema) {
		switch value.Kind {
		case yaml.MappingNode:
			properties, patterns, extra := field(n, "properties"), field(n, "patternProperties"), field(n, "additionalProperties")
			for i := 0; i+1 < len(value.Content); i += 2 {
				if child := field(properties, value.Content[i].Value); child != nil {
					m.walk(child, value.Content[i+1])
					continue
				}
				if patterns != nil && patterns.Kind == yaml.MappingNode {
					for j := 1; j < len(patterns.Content); j += 2 {
						m.walk(patterns.Content[j], value.Content[i+1])
					}
				}
				m.walk(extra, value.Content[i+1])
			}
		case yaml.SequenceNode:
			items, prefix := field(n, "items"), field(n, "prefixItems")
			for i, element := range value.Content {
				switch {
				case prefix != nil && prefix.Kind == yaml.SequenceNode && i < len(prefix.Content):
					m.walk(prefix.Content[i], element)
				case items != nil && items.Kind == yaml.SequenceNode:
					if i < len(items.Content) {
						m.walk(items.Content[i], element)
					}
				default:
					m.walk(items, element)
				}
			}
		}
	}
}

// find adds every schema that the document has at one of the pointers, or inside or behind a schema there.
func (m *renameMigration) find(root *yaml.Node, pointers []string) {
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
		if n == nil || n.Kind != yaml.MappingNode || m.schemas[n] || m.document.ended(len(m.schemas)) {
			return
		}
		m.schemas[n] = true
		m.link(n)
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
		add(m.nodes[pointer])
	}
}

// newRenameMigration reads what every rename in the document needs to know.
func newRenameMigration(document *reviewIndex) *renameMigration {
	m := &renameMigration{
		document: document, nodes: document.nodes, paths: make(map[*yaml.Node]string, len(document.nodes)),
		oas2: field(document.root, "swagger") != nil, claimed: map[string]string{}, schemas: map[*yaml.Node]bool{},
		wider: map[*yaml.Node][]*yaml.Node{}, linked: map[*yaml.Node]bool{}, closures: map[*yaml.Node][]*yaml.Node{}, walked: map[[2]*yaml.Node]bool{}, values: map[*yaml.Node][]*yaml.Node{},
	}
	claim := func(name, reason string) {
		if m.claimed[name] == "" {
			m.claimed[name] = reason
		}
	}
	asyncAPI := field(document.root, "asyncapi") != nil
	var found []string
	for i, pointer := range document.pointers() {
		if document.ended(i) {
			return m
		}
		node := m.nodes[pointer]
		m.paths[node] = pointer
		parts, _ := tokens(pointer)
		data, named := renamePath(parts)
		if data {
			continue
		}
		last := ""
		if len(parts) > 0 {
			last = parts[len(parts)-1]
		}
		// A map of names is not a described value, whatever its members are called.
		if node.Kind == yaml.MappingNode && (named || !renameNamePositions[last]) {
			if schema := field(node, "schema"); schema != nil && schema.Kind == yaml.MappingNode {
				m.owners = append(m.owners, pointer)
			}
		}
		if len(parts) == 0 {
			continue
		}
		if node.Kind == yaml.ScalarNode && node.Value != "" {
			if m.blocked = m.blocks(last, node.Value, asyncAPI); m.blocked != "" {
				return m
			}
		}
		if last == "discriminator" {
			name := node
			if node.Kind == yaml.MappingNode {
				name = field(node, "propertyName")
			}
			if name != nil && name.Kind == yaml.ScalarNode {
				claim(name.Value, "property is a discriminator")
			}
		}
		if node.Kind == yaml.ScalarNode && strings.Contains(node.Value, "#/") {
			for _, match := range renameRuntimePointer.FindAllStringSubmatch(node.Value, -1) {
				used, _ := tokens(match[1])
				for _, token := range used {
					claim(token, "property is used by a runtime expression")
				}
			}
		}
		if last == "schema" || len(parts) == 3 && parts[0] == "components" && parts[1] == "schemas" || len(parts) == 2 && (parts[0] == "definitions" || parts[0] == "$defs") {
			found = append(found, pointer)
		}
	}
	m.find(document.root, found)
	m.read()
	return m
}

// blocks says why a value stops every rename. A rename follows references to find what else is written in the old
// name, so each must lead somewhere in this document. AsyncAPI keeps its data in places the migration does not read yet.
func (m *renameMigration) blocks(key, value string, asyncAPI bool) string {
	switch key {
	case "$dynamicRef", "$recursiveRef":
		return renameNeedsLocalReferences
	case "$ref":
		pointer, err := url.PathUnescape(strings.TrimPrefix(value, "#"))
		if !strings.HasPrefix(value, "#") || err != nil || m.nodes[pointer] == nil {
			return renameNeedsLocalReferences
		}
		if asyncAPI {
			return renameNeedsOpenAPI
		}
	}
	return ""
}

// read follows all the authored data in the document: what sits beside a schema, and what a schema holds itself.
func (m *renameMigration) read() {
	for _, pointer := range m.owners {
		node := m.nodes[pointer]
		schema := field(node, "schema")
		m.walk(schema, field(node, "example"))
		examples := field(node, "examples")
		if examples == nil || examples.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(examples.Content); i += 2 {
			example := examples.Content[i+1]
			if m.oas2 {
				m.walk(schema, example)
				continue
			}
			if named := m.target(example); named != nil {
				example = named
			}
			m.walk(schema, field(example, "value"))
		}
	}
	for schema := range m.schemas {
		for _, key := range []string{"example", "default", "const"} {
			m.walk(schema, field(schema, key))
		}
		for _, key := range []string{"examples", "enum"} {
			if values := field(schema, key); values != nil && values.Kind == yaml.SequenceNode {
				for _, each := range values.Content {
					m.walk(schema, each)
				}
			}
		}
	}
}

// scope finds every schema that has a say in the names of one schema's properties, and every object they name.
func (m *renameMigration) scope(schema *yaml.Node) renameScope {
	if m.applied.schema == schema {
		return m.applied
	}
	scope := renameScope{schema: schema}
	// An instance of a schema that applies this one, at any distance, is an instance of this one too.
	reaching := map[*yaml.Node]bool{schema: true}
	described := map[*yaml.Node]bool{}
	from := []*yaml.Node{schema}
	for queue := []*yaml.Node{schema}; len(queue) > 0; queue = queue[1:] {
		for _, object := range m.values[queue[0]] {
			if !described[object] {
				described[object] = true
				scope.objects = append(scope.objects, object)
			}
		}
		for _, wider := range m.wider[queue[0]] {
			if reaching[wider] {
				continue
			}
			reaching[wider] = true
			queue = append(queue, wider)
			if m.schemas[wider] {
				from = append(from, wider)
			}
		}
	}
	scope.together = m.reach(from...)
	sort.Slice(scope.together, func(i, j int) bool { return m.paths[scope.together[i]] < m.paths[scope.together[j]] })
	m.applied = scope
	return scope
}

// member returns the value that an object has under a name.
func (m *renameMigration) member(object *yaml.Node, name string) *yaml.Node {
	if object == nil || object.Kind != yaml.MappingNode {
		return nil
	}
	return m.nodes[m.paths[object]+"/"+EscapeToken(name)]
}

// rename renames one schema property and everything written in its name.
func (m *renameMigration) rename(schemaPath, old, value string) ([]Operation, string) {
	// The name must not be one that something outside the schemas depends on.
	if reason := m.claimed[old]; reason != "" {
		return nil, reason
	}

	// Every schema applied to an instance together with this one has a say in the name.
	schema := m.nodes[schemaPath]
	scope := m.scope(schema)
	var required []Operation
	for _, node := range scope.together {
		properties := field(node, "properties")
		if node != schema && m.member(properties, old) != nil {
			return nil, "property is declared by more than one schema applied together"
		}
		if m.member(properties, value) != nil {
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
			if node == schema {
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

	// Authored data: every object that this schema describes and that holds the old name.
	var data []string
	for _, object := range scope.objects {
		if m.member(object, old) == nil {
			continue
		}
		if m.member(object, value) != nil {
			return nil, "normalized example key already exists"
		}
		data = append(data, m.paths[object])
	}

	ops := []Operation{{Op: "move", From: schemaPath + "/properties/" + EscapeToken(old), Path: schemaPath + "/properties/" + EscapeToken(value)}}
	ops = append(ops, required...)
	// A value inside another that is renamed too goes first, while the way to it still holds.
	sort.Slice(data, func(i, j int) bool {
		if len(data[i]) != len(data[j]) {
			return len(data[i]) > len(data[j])
		}
		return data[i] < data[j]
	})
	for _, pointer := range data {
		ops = append(ops, Operation{Op: "move", From: pointer + "/" + EscapeToken(old), Path: pointer + "/" + EscapeToken(value)})
	}
	return ops, ""
}
