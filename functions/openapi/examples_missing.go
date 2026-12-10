// Copyright 2024 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package openapi

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/daveshanley/vacuum/model"
	vacuumUtils "github.com/daveshanley/vacuum/utils"
	"github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/pb33f/libopenapi/index"
)

// ExamplesMissing will check anything that can have an example, has one.
type ExamplesMissing struct {
}

// GetCategory returns the category of the ExamplesMissing rule.
func (em ExamplesMissing) GetCategory() string {
	return model.FunctionCategoryOpenAPI
}

// GetSchema returns a model.RuleFunctionSchema defining the schema of the ComponentDescription rule.
func (em ExamplesMissing) GetSchema() model.RuleFunctionSchema {
	return model.RuleFunctionSchema{Name: "oasExampleMissing"}
}

// RunRule will execute the ComponentDescription rule, based on supplied context and a supplied []*yaml.Node slice.
func (em ExamplesMissing) RunRule(_ []*yaml.Node, context model.RuleFunctionContext) []model.RuleFunctionResult {

	var results []model.RuleFunctionResult

	if context.DrDocument == nil {
		return results
	}

	// create a string buffer for caching seen schemas
	var buf strings.Builder

	// owner is the index of the model object whose own mapping holds node, or nil when that is not known.
	buildResult := func(message, path string, node, valueNode *yaml.Node, owner *index.SpecIndex,
		component v3.AcceptsRuleResults, repairOnly bool) model.RuleFunctionResult {

		origin := ownedOrigin(node, owner)
		if origin == nil {
			origin = context.Document.GetRolodex().FindNodeOriginWithValue(node, valueNode, nil, "")
		}
		if origin == nil {
			origin = context.Document.GetRolodex().FindNodeOrigin(valueNode)
		}
		result := model.RuleFunctionResult{
			RepairOnly: repairOnly,
			Message:    message,
			StartNode:  node,
			EndNode:    vacuumUtils.BuildEndNode(node),
			Path:       path,
			Rule:       context.Rule,
			Origin:     origin,
		}
		if !repairOnly {
			component.AddRuleFunctionResult(v3.ConvertRuleResult(&result))
		}
		return result
	}

	isExampleNodeNull := func(nodes []*yaml.Node) bool {
		if len(nodes) <= 0 {
			return true
		}
		for i := range nodes {
			if nodes[i] == nil || nodes[i].Tag == "!!null" {
				return true
			}
		}
		return false
	}

	seen := make(map[string]bool)

	if context.DrDocument.Parameters != nil {
	paramClear:
		for i := range context.DrDocument.Parameters {
			p := context.DrDocument.Parameters[i]
			if p.SchemaProxy != nil && isSchemaBoolean(p.SchemaProxy.Schema) {
				continue
			}
			if p.SchemaProxy != nil && p.SchemaProxy.Schema != nil && p.SchemaProxy.Schema.Value != nil && (p.SchemaProxy.Schema.Value.Examples != nil || p.SchemaProxy.Schema.Value.Example != nil) {
				continue
			}
			if p.SchemaProxy != nil && (isSchemaBoolean(p.SchemaProxy.Schema) ||
				isSchemaEnum(p.SchemaProxy.Schema) || isSchemaNumber(p.SchemaProxy.Schema) || isSchemaString(p.SchemaProxy.Schema)) {
				continue
			}

			if (p.SchemaProxy != nil && p.SchemaProxy.Schema != nil && p.SchemaProxy.Schema.Value != nil) &&
				(p.SchemaProxy.Schema.Value.Const != nil || p.SchemaProxy.Schema.Value.Default != nil) {
				continue
			}

			if p.SchemaProxy != nil && p.SchemaProxy.Schema != nil && p.SchemaProxy.Schema.Value != nil {
				if len(p.SchemaProxy.Schema.Value.Type) <= 0 {
					continue
				}

				if p.SchemaProxy.Schema.Value.Items != nil && p.SchemaProxy.Schema.Value.Items.IsA() && p.SchemaProxy.Schema.Value.Items.A != nil {
					schema := p.SchemaProxy.Schema.Value.Items.A.Schema()
					if schema != nil && (len(schema.Enum) > 0 || hasExtensibleEnum(schema)) {
						continue
					}
				}
			}

			// check if the parameter has any content defined with examples
			if p.Content != nil && p.Content.Len() > 0 {
				for con := p.Content.First(); con != nil; con = con.Next() {
					v := con.Value()
					if v.Examples != nil && (p.Examples == nil || p.Examples.Len() >= 0) {
						// add to seen elements, so when checking schemas we can mark them as good.
						buf.WriteString(fmt.Sprintf("%s:%d:%d", p.Value.GoLow().GetIndex().GetSpecAbsolutePath(),
							p.Value.GoLow().KeyNode.Line, p.Value.GoLow().KeyNode.Column))
						if _, ok := seen[buf.String()]; !ok {
							seen[buf.String()] = true
						}
						buf.Reset()
						break paramClear
					}
				}
			}

			if p.Value.Examples.Len() <= 0 && isExampleNodeNull([]*yaml.Node{p.Value.Example}) {
				n := p.Value.GoLow().RootNode
				if p.Value.GoLow().KeyNode != nil {
					if p.Value.GoLow().KeyNode.Line == n.Line-1 {
						n = p.Value.GoLow().KeyNode
					}
				}
				results = append(results,
					buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message, "parameter is missing `examples` or `example`"),
						p.GenerateJSONPath(),
						n, p.GetValueNode(), nil, p, false))
			} else {
				// add to seen elements, so when checking schemas we can mark them as good.
				buf.WriteString(fmt.Sprintf("%s:%d:%d", p.Value.GoLow().GetIndex().GetSpecAbsolutePath(),
					p.Value.GoLow().KeyNode.Line, p.Value.GoLow().KeyNode.Column))
				if _, ok := seen[buf.String()]; !ok {
					seen[buf.String()] = true
				}
				buf.Reset()
			}
		}
	}

	if context.DrDocument.Headers != nil {
		for i := range context.DrDocument.Headers {
			h := context.DrDocument.Headers[i]
			if h == nil || h.Schema == nil {
				continue
			}
			if h.Schema.Schema != nil && isSchemaBoolean(h.Schema.Schema) {
				continue
			}
			if h.Schema != nil && (h.Schema.Schema.Value.Examples != nil || h.Schema.Schema.Value.Example != nil) {
				continue
			}

			if h.Schema != nil && isSchemaBoolean(h.Schema.Schema) ||
				isSchemaEnum(h.Schema.Schema) || isSchemaNumber(h.Schema.Schema) || isSchemaString(h.Schema.Schema) {
				continue
			}

			if (h.Schema != nil && h.Schema.Schema != nil && h.Schema.Schema.Value != nil) &&
				(h.Schema.Schema.Value.Const != nil || h.Schema.Schema.Value.Default != nil) {
				continue
			}

			if h.Schema != nil {
				if len(h.Schema.Schema.Value.Type) <= 0 {
					continue
				}

				if h.Schema.Schema.Value.Items != nil && h.Schema.Schema.Value.Items.IsA() && h.Schema.Schema.Value.Items.A != nil {
					schema := h.Schema.Schema.Value.Items.A.Schema()
					if schema != nil && (len(schema.Enum) > 0 || hasExtensibleEnum(schema)) {
						continue
					}
				}
			}

			if h.Value.Examples.Len() <= 0 && isExampleNodeNull([]*yaml.Node{h.Value.Example}) {
				n := h.Value.GoLow().RootNode
				if h.Value.GoLow().KeyNode != nil {
					if h.Value.GoLow().KeyNode.Line == n.Line-1 {
						n = h.Value.GoLow().KeyNode
					}
				}
				results = append(results,
					buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message, "header is missing `examples` or `example`"),
						h.GenerateJSONPath(),
						n, h.GetValueNode(), nil, h, false))
			} else {
				buf.WriteString(fmt.Sprintf("%s:%d:%d", h.Value.GoLow().GetIndex().GetSpecAbsolutePath(),
					h.Value.GoLow().KeyNode.Line, h.Value.GoLow().KeyNode.Column))
				if _, ok := seen[buf.String()]; !ok {
					seen[buf.String()] = true
				}
				buf.Reset()
			}
		}
	}

	if context.DrDocument.MediaTypes != nil {
		for i := range context.DrDocument.MediaTypes {
			mt := context.DrDocument.MediaTypes[i]
			mtSchema := v3.SchemaFromProxyForRead(mt.SchemaProxy)

			if mtSchema != nil && isSchemaBoolean(mtSchema) {
				continue
			}
			if mtSchema != nil &&
				mtSchema.Value != nil &&
				(mtSchema.Value.Examples != nil || mtSchema.Value.Example != nil) {
				continue
			}

			if mtSchema != nil && (isSchemaBoolean(mtSchema) ||
				isSchemaEnum(mtSchema) || isSchemaNumber(mtSchema) || isSchemaString(mtSchema)) {
				continue
			}

			if mtSchema != nil &&
				mtSchema.Value != nil &&
				(mtSchema.Value.Const != nil || mtSchema.Value.Default != nil) {
				continue
			}

			propErr := false
			hasProps := false
			hasArrayItemsWithExamples := false

			// Check for array items with examples
			if mtSchema != nil {
				hasArrayItemsWithExamples = checkArrayItems(mtSchema)
			}

			// doctor schema-cache aliases build child fields lazily; the
			// *ForRead accessors hydrate them before reading.
			if mtSchema != nil {
				mtProps := mtSchema.PropertiesForRead()
				if mtProps != nil && mtProps.Len() > 0 {

					hasProps = true
					for name, proxy := range mtProps.FromOldest() {
						prop := proxy.SchemaForRead()
						if prop == nil || prop.Value == nil || checkProps(prop) {
							continue
						}
						keyNode, valueNode := schemaTypeLookupNodes(prop)
						locatedPath, allPaths := vacuumUtils.LocateSchemaPropertyPaths(context, prop, keyNode, valueNode)
						result := buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message,
							model.GetStringTemplates().BuildMissingExampleMessage(name)),
							locatedPath, prop.KeyNode, mt.ValueNode, schemaIndex(mtSchema), mt, propErr)
						propErr = true
						if len(allPaths) > 1 {
							result.Paths = allPaths
						}
						results = append(results, result)
						if !context.ExhaustiveRepairFindings {
							break
						}
					}
				}
			}

			buf.WriteString(fmt.Sprintf("%s:%d:%d", mt.Value.GoLow().GetIndex().GetSpecAbsolutePath(),
				mt.Value.GoLow().KeyNode.Line, mt.Value.GoLow().KeyNode.Column))
			if _, ok := seen[buf.String()]; !ok {
				seen[buf.String()] = true
			}
			buf.Reset()

			// Skip if array items have examples
			if hasArrayItemsWithExamples {
				continue
			}

			if hasProps && propErr && mt.Value.Examples.Len() <= 0 && isExampleNodeNull([]*yaml.Node{mt.Value.Example}) {

				n := mt.Value.GoLow().RootNode
				if mt.Value.GoLow().KeyNode != nil {
					if mt.Value.GoLow().KeyNode.Line == n.Line-1 {
						n = mt.Value.GoLow().KeyNode
					}
				}
				path := mt.GenerateJSONPath()
				results = append(results,
					buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message, "media type is missing `examples` or `example`"),
						path,
						n, mt.ValueNode, mediaTypeIndex(mt), mt, false))
				continue
			}

			if !hasProps && mt.Value.Examples.Len() <= 0 && isExampleNodeNull([]*yaml.Node{mt.Value.Example}) {

				n := mt.Value.GoLow().RootNode
				if mt.Value.GoLow().KeyNode != nil {
					if mt.Value.GoLow().KeyNode.Line == n.Line-1 {
						n = mt.Value.GoLow().KeyNode
					}
				}
				path := mt.GenerateJSONPath()
				results = append(results,
					buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message, "media type is missing `examples` or `example`"),
						path,
						n, mt.ValueNode, mediaTypeIndex(mt), mt, false))
				continue
			}
		}
	}

	if context.DrDocument.Schemas != nil {
		for i := range context.DrDocument.Schemas {
			s := context.DrDocument.Schemas[i]
			if s == nil || s.Value == nil {
				continue
			}
			if isSchemaBoolean(s) || isSchemaEnum(s) || isSchemaNumber(s) || isSchemaString(s) {
				continue
			}

			if (s.Value != nil) &&
				(s.Value.Const != nil || s.Value.Default != nil) {
				continue
			}

			if len(s.Value.Type) <= 0 {
				continue
			}

			if s.Value.Items != nil && s.Value.Items.IsA() && s.Value.Items.A != nil {
				schema := s.Value.Items.A.Schema()
				if schema != nil && (len(schema.Enum) > 0 || hasExtensibleEnum(schema)) {
					continue
				}
			}

			hash := extractHash(s)
			if _, ok := seen[hash]; ok {
				continue

			}
			seen[hash] = true

			// check if this schema has a parent, and if the parent is a schema
			if s.Parent != nil {
				if checkParent(s.Parent, 0) {
					continue
				}
			}

			propErr := false
			hasProps := false
			hasArrayItemsWithExamples := checkArrayItems(s)

			// Skip if array items have examples
			if hasArrayItemsWithExamples {
				continue
			}

			if sProps := s.PropertiesForRead(); sProps != nil && sProps.Len() > 0 {
				hasProps = true
				for name, proxy := range sProps.FromOldest() {
					prop := proxy.SchemaForRead()
					if prop == nil || prop.Value == nil || checkProps(prop) {
						continue
					}
					keyNode, valueNode := schemaTypeLookupNodes(prop)
					locatedPath, allPaths := vacuumUtils.LocateSchemaPropertyPaths(context, prop, keyNode, valueNode)
					result := buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message,
						fmt.Sprintf("schema property `%s` is missing `examples` or `example`", name)),
						locatedPath, prop.KeyNode, s.ValueNode, schemaIndex(s), s, propErr)
					propErr = true
					if len(allPaths) > 1 {
						result.Paths = allPaths
					}
					results = append(results, result)
					if !context.ExhaustiveRepairFindings {
						break
					}
				}
			}

			if hasProps && propErr && isExampleNodeNull(s.Value.Examples) && isExampleNodeNull([]*yaml.Node{s.Value.Example}) {
				// Find all locations where this schema appears
				keyNode, valueNode := schemaTypeLookupNodes(s)
				locatedPath, allPaths := vacuumUtils.LocateSchemaPropertyPaths(context, s, keyNode, valueNode)

				result := buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message, "schema is missing `examples` or `example`"),
					locatedPath,
					s.Value.ParentProxy.GetSchemaKeyNode(), s.Value.ParentProxy.GetValueNode(), nil, s, false)

				// Set the Paths array if there are multiple locations
				if len(allPaths) > 1 {
					result.Paths = allPaths
				}

				results = append(results, result)
			}

			if !hasProps && isExampleNodeNull(s.Value.Examples) && isExampleNodeNull([]*yaml.Node{s.Value.Example}) {
				// Find all locations where this schema appears
				keyNode, valueNode := schemaTypeLookupNodes(s)
				locatedPath, allPaths := vacuumUtils.LocateSchemaPropertyPaths(context, s, keyNode, valueNode)

				result := buildResult(vacuumUtils.SuppliedOrDefault(context.Rule.Message, "schema is missing `examples` or `example`"),
					locatedPath,
					s.Value.ParentProxy.GetSchemaKeyNode(), s.Value.ParentProxy.GetValueNode(), nil, s, false)

				// Set the Paths array if there are multiple locations
				if len(allPaths) > 1 {
					result.Paths = allPaths
				}

				results = append(results, result)
			}
		}
	}
	seen = nil
	buf.Reset()
	return results
}

func checkProps(s *v3.Schema) bool {
	if s == nil || s.Value == nil {
		return false
	}

	if len(s.Value.Examples) > 0 {
		return true
	}
	if s.Value.Example != nil {
		return true
	}
	// const values serve as implicit examples (issue #765)
	if s.Value.Const != nil {
		return true
	}
	if s.Value.Default != nil {
		return true
	}
	// doctor aliases hydrate child fields lazily - use the *ForRead
	// accessors so cache-hit occurrences expose their properties.
	if props := s.PropertiesForRead(); props != nil && props.Len() > 0 {
		for _, p := range props.FromOldest() {
			if p == nil {
				continue
			}
			return checkProps(p.SchemaForRead())
		}
	}
	return false
}

func schemaTypeLookupNodes(schema *v3.Schema) (*yaml.Node, *yaml.Node) {
	if schema == nil || schema.Value == nil {
		return schemaFallbackLookupNodes(schema)
	}
	lowSchema := schema.Value.GoLow()
	if lowSchema == nil {
		return schemaFallbackLookupNodes(schema)
	}
	if lowSchema.Type.KeyNode != nil || lowSchema.Type.ValueNode != nil {
		return lowSchema.Type.KeyNode, lowSchema.Type.ValueNode
	}
	return schemaFallbackLookupNodes(schema)
}

func schemaFallbackLookupNodes(schema *v3.Schema) (*yaml.Node, *yaml.Node) {
	if schema == nil {
		return nil, nil
	}
	return schema.GetKeyNode(), schema.GetValueNode()
}

// checkArrayItems checks if array items have examples in their properties
func checkArrayItems(s *v3.Schema) bool {
	if s == nil || s.Value == nil {
		return false
	}

	// Check if this is an array type
	if !slices.Contains(s.Value.Type, "array") {
		return false
	}

	// Check if items exist
	if s.Value.Items == nil {
		return false
	}

	// Check if items is a single schema (A) - OpenAPI 3.0 style
	if s.Value.Items.IsA() && s.Value.Items.A != nil {
		itemSchema := s.Value.Items.A.Schema()
		if itemSchema != nil {
			// Check examples directly on the item schema first
			if itemSchema.Example != nil || len(itemSchema.Examples) > 0 {
				return true
			}
			// const values serve as implicit examples (issue #765)
			if itemSchema.Const != nil || itemSchema.Default != nil {
				return true
			}

			// Check if all properties have examples
			if itemSchema.Properties != nil && itemSchema.Properties.Len() > 0 {
				allHaveExamples := true
				for _, prop := range itemSchema.Properties.FromOldest() {
					propSchema := prop.Schema()
					if propSchema != nil {
						// const values serve as implicit examples (issue #765)
						if propSchema.Example == nil && len(propSchema.Examples) == 0 &&
							propSchema.Const == nil && propSchema.Default == nil {
							allHaveExamples = false
							break
						}
					} else {
						allHaveExamples = false
						break
					}
				}
				return allHaveExamples
			}
		}
	}

	// Items.B is a boolean in OpenAPI 3.1, not an array of schemas
	// In OpenAPI 3.1, Items can be either a schema or boolean
	// We only need to handle the schema case (A), not B

	return false
}
func checkParent(s any, depth int) bool {
	if depth > 10 {
		return false
	}
	if sp, ok := s.(*v3.SchemaProxy); ok {

		// check the parent schema for an example
		if sp.Parent != nil {

			if pp, kk := sp.Parent.(*v3.Schema); kk {
				if pp.Value != nil {
					if pp.Value.Example != nil || pp.Value.Examples != nil {
						return true
					}

					if isSchemaBoolean(pp) || isSchemaEnum(pp) || isSchemaNumber(pp) || isSchemaString(pp) {
						return true
					}

					if len(pp.Value.Type) <= 0 {
						return true
					}

					if pp.Value.Items != nil && pp.Value.Items.IsA() && pp.Value.Items.A != nil {
						schema := pp.Value.Items.A.Schema()
						if schema != nil && (len(schema.Enum) > 0 || hasExtensibleEnum(schema)) {
							return true
						}
					}
					depth++
					return checkParent(pp, depth)
				}
			}
		}
	}
	return false
}

type contextualPosition interface {
	GetIndex() *index.SpecIndex
	GetContext() context.Context
	GetKeyNode() *yaml.Node
}

func extractHash(s *v3.Schema) string {
	if s != nil && s.Parent != nil {
		if p := s.Parent.(v3.Foundational).GetParent(); p != nil {
			// check if p implements HasValue
			if hv, ok := p.(v3.HasValue); ok {
				// check if hv.Value implements GoesLowUntyped
				if gl, ko := hv.GetValue().(high.GoesLowUntyped); ko {
					// check if gl.GoesLowUntyped() implements contextualPosition
					if cp, kk := gl.GoLowUntyped().(contextualPosition); kk {
						return fmt.Sprintf("%s:%d:%d", cp.GetIndex().GetSpecAbsolutePath(),
							cp.GetKeyNode().Line, cp.GetKeyNode().Column)
					}
				}
			}
		}
	}
	return ""
}

func isSchemaBoolean(schema *v3.Schema) bool {
	if schema == nil || schema.Value == nil {
		return false
	}
	if slices.Contains(schema.Value.Type, "boolean") {
		return true
	}
	return false
}

func isSchemaString(schema *v3.Schema) bool {
	if schema == nil || schema.Value == nil {
		return false
	}
	if slices.Contains(schema.Value.Type, "string") {
		return true
	}
	return false
}

func isSchemaNumber(schema *v3.Schema) bool {
	if schema == nil || schema.Value == nil {
		return false
	}
	if slices.Contains(schema.Value.Type, "number") {
		return true
	}
	if slices.Contains(schema.Value.Type, "integer") {
		return true
	}
	return false
}

func isSchemaEnum(schema *v3.Schema) bool {
	if schema == nil || schema.Value == nil {
		return false
	}
	if len(schema.Value.Enum) > 0 {
		return true
	}
	if schema.Value != nil {
		return hasExtensibleEnum(schema.Value)
	}
	return false
}
func hasExtensibleEnum(schema *base.Schema) bool {
	if schema == nil {
		return false
	}
	lowSchema := schema.GoLow()
	if lowSchema != nil && lowSchema.Extensions != nil {
		for ext := lowSchema.Extensions.First(); ext != nil; ext = ext.Next() {
			if ext.Key().Value == "x-extensible-enum" {
				return true
			}
		}
	}
	return false
}

// ownedOrigin returns the origin of node in the file of owner. A caller passes owner only when node is written in
// the mapping of the model object that owner built: a media type key or root, or a property key of a schema. The
// Rolodex search matches on line, column and content, so it returns the wrong file when another file has an equal
// node at the same position, and the motor then merges two findings into one.
//
// The owner's own lookup runs first: it keeps the node that the index stores at that position, which later path
// reconciliation reads, and it cannot return another file.
func ownedOrigin(node *yaml.Node, owner *index.SpecIndex) *index.NodeOrigin {
	if node == nil || owner == nil {
		return nil
	}
	if origin := owner.FindNodeOrigin(node); origin != nil {
		return origin
	}
	return &index.NodeOrigin{
		Node:             node,
		Line:             node.Line,
		Column:           node.Column,
		AbsoluteLocation: owner.GetSpecAbsolutePath(),
		Index:            owner,
	}
}

// mediaTypeIndex returns the index that built mt. A media type is never a $ref target, so its key and value are
// in that index's file.
func mediaTypeIndex(mt *v3.MediaType) *index.SpecIndex {
	if mt == nil || mt.Value == nil || mt.Value.GoLow() == nil {
		return nil
	}
	return mt.Value.GoLow().GetIndex()
}

// schemaIndex returns the index that built s. The keys of its properties map are in that index's file.
func schemaIndex(s *v3.Schema) *index.SpecIndex {
	if s == nil || s.Value == nil || s.Value.GoLow() == nil {
		return nil
	}
	return s.Value.GoLow().GetIndex()
}
