// Copyright 2023 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
	"strings"
	"sync"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high"
	"github.com/pb33f/libopenapi/datamodel/low"
	"github.com/pb33f/libopenapi/index"
)

// schemaPathResult caches the result of a LocateSchemaPropertyPaths call.
type schemaPathResult struct {
	primaryPath string
	allPaths    []string
}

// A schema's different property nodes can locate different owning models.
// Include both lookup nodes so concurrent rules cannot reuse another property's paths.
type schemaPathCacheKey struct {
	schema *v3.Schema
	key    *yaml.Node
	value  *yaml.Node
}

// LocateSchemaPropertyPaths finds all paths where a schema property appears in the document.
// It uses DrDocument.LocateModelsByKeyAndValue to find all locations where the schema
// is referenced, not just its definition location.
// Results are cached in context.SchemaPathCache when available, so multiple OWASP rules
// checking the same schema avoid redundant LocateModelsByKeyAndValue calls.
// Returns the primary path and all paths where the schema appears.
func LocateSchemaPropertyPaths(
	context model.RuleFunctionContext,
	schema *v3.Schema,
	keyNode *yaml.Node,
	valueNode *yaml.Node,
) (primaryPath string, allPaths []string) {
	cacheKey := schemaPathCacheKey{schema: schema, key: keyNode, value: valueNode}
	// Check cache first
	if context.SchemaPathCache != nil {
		if cached, ok := context.SchemaPathCache.Load(cacheKey); ok {
			r := cached.(*schemaPathResult)
			return r.primaryPath, r.allPaths
		}
	}

	// Start with the schema's own path
	primaryPath = schema.GenerateJSONPath()

	lookupCompleted := false

	var locatedPaths []string

	// Try to find all locations where this schema appears
	if context.DrDocument != nil && keyNode != nil && valueNode != nil {
		locatedObjects, err := context.DrDocument.LocateModelsByKeyAndValue(keyNode, valueNode)
		if err == nil {
			lookupCompleted = true
		}
		if err == nil && locatedObjects != nil && len(locatedObjects) > 0 {
			ownRoot := schemaRootForOwnNodes(schema, keyNode, valueNode)
			for _, obj := range locatedObjects {
				if ownRoot != nil && modelRootNode(obj) != ownRoot {
					continue
				}
				locatedPaths = append(locatedPaths, obj.GenerateJSONPath())
			}
		}
	}

	locatedPaths = append(locatedPaths, locateSchemaReferenceAliasPaths(context, schema)...)
	if len(locatedPaths) > 0 {
		primaryPath, allPaths = buildStablePrimaryAndPaths(primaryPath, locatedPaths)

		// Store in cache
		if context.SchemaPathCache != nil {
			context.SchemaPathCache.Store(cacheKey, &schemaPathResult{
				primaryPath: primaryPath,
				allPaths:    allPaths,
			})
		}
		return primaryPath, allPaths
	}

	// If we couldn't locate via LocateModelsByKeyAndValue,
	// fall back to the schema's own path
	primaryPath, allPaths = buildStablePrimaryAndPaths(primaryPath, nil)

	// Only cache fallback results when a full lookup actually ran.
	// This prevents nil-node calls from poisoning the cache with incomplete paths.
	if context.SchemaPathCache != nil && lookupCompleted {
		context.SchemaPathCache.Store(cacheKey, &schemaPathResult{
			primaryPath: primaryPath,
			allPaths:    allPaths,
		})
	}
	return primaryPath, allPaths
}

// LocateReferencedPropertyPaths returns the declared property path and its
// aliases when several operations reference the containing file directly.
func LocateReferencedPropertyPaths(ctx model.RuleFunctionContext, owner *index.SpecIndex, proxy *v3.SchemaProxy) (string, []string) {
	if proxy == nil {
		return "", nil
	}
	declared := proxy.GenerateJSONPath()
	if ctx.Index == nil || owner == nil || owner == ctx.Index {
		return declared, nil
	}
	file := owner.GetSpecAbsolutePath()
	if file == "" || ctx.Index.GetAllReferences()[file] == nil {
		return declared, nil
	}
	refs := repeatedFileReferences(ctx)[file]
	if len(refs) < 2 {
		return declared, nil
	}
	suffix, ok := NodePathIndexForContext(ctx, owner.GetRootNode()).Lookup(proxy.KeyNode)
	if !ok {
		return declared, nil
	}
	suffix = strings.TrimPrefix(suffix, "$")
	root := NodePathIndexForContext(ctx, ctx.Index.GetRootNode())
	paths := make([]string, 0, len(refs))
	for _, ref := range refs {
		if path, found := root.Lookup(ref); found {
			if alias := canonicalSchemaPath(path+suffix, true); alias != "" {
				paths = append(paths, alias)
			}
		}
	}
	if len(paths) < 2 {
		return declared, nil
	}
	// Doctor writes literal keys. Escape backslashes before parsing so a
	// property such as project\name cannot turn into a second path with a newline.
	declared = strings.ReplaceAll(declared, `\`, `\\`)
	return buildStablePrimaryAndPaths(canonicalSchemaPath(declared, true), paths)
}

type fileReferencesKey struct{ source *index.SpecIndex }

// Group references once per document. The index already holds one occurrence
// of each target, so only repeated files need extra storage.
func repeatedFileReferences(ctx model.RuleFunctionContext) map[string][]*yaml.Node {
	build := func() map[string][]*yaml.Node {
		refs := make(map[string][]*yaml.Node)
		unique := ctx.Index.GetAllReferences()
		for _, ref := range ctx.Index.GetAllSequencedReferences() {
			if ref == nil || strings.Contains(ref.FullDefinition, "#") {
				continue
			}
			file := ref.FullDefinition
			first := unique[file]
			if first == nil || first == ref {
				continue
			}
			if refs[file] == nil {
				refs[file] = []*yaml.Node{first.Node}
			}
			refs[file] = append(refs[file], ref.Node)
		}
		return refs
	}
	if ctx.SchemaPathCache == nil {
		return build()
	}
	key := fileReferencesKey{ctx.Index}
	if cached, ok := ctx.SchemaPathCache.Load(key); ok {
		return cached.(func() map[string][]*yaml.Node)()
	}
	cached, _ := ctx.SchemaPathCache.LoadOrStore(key, sync.OnceValue(build))
	return cached.(func() map[string][]*yaml.Node)()
}

func locateSchemaReferenceAliasPaths(context model.RuleFunctionContext, schema *v3.Schema) []string {
	if schema == nil || schema.Value == nil || schema.Value.GoLow() == nil ||
		schema.Value.GoLow().RootNode == nil || context.Index == nil {
		return nil
	}

	targetIndex := schema.Value.GoLow().GetIndex()
	if targetIndex == nil || targetIndex.GetRootNode() == nil {
		return nil
	}

	sourceRoot := context.Index.GetRootNode()
	if sourceRoot == nil {
		return nil
	}
	if targetIndex.GetRootNode() == sourceRoot {
		return nil
	}

	sourceDocumentPath := context.Index.GetSpecAbsolutePath()
	targetDocumentPath := targetIndex.GetSpecAbsolutePath()
	if targetDocumentPath == "" ||
		(sourceDocumentPath != "" && sourceDocumentPath == targetDocumentPath) {
		return nil
	}

	targetPathIndex := NodePathIndexForContext(context, targetIndex.GetRootNode())
	targetSchemaPath, ok := targetPathIndex.Lookup(schema.Value.GoLow().RootNode)
	if !ok || targetSchemaPath == "" {
		return nil
	}

	sourcePathIndex := NodePathIndexForContext(context, sourceRoot)

	var paths []string
	for _, ref := range context.Index.GetAllSequencedReferences() {
		if ref == nil || ref.Node == nil || ref.Path == "" {
			continue
		}
		if !referenceTargetsDocument(ref, targetDocumentPath) {
			continue
		}
		sourcePath, ok := sourcePathIndex.Lookup(ref.Node)
		if !ok || sourcePath == "" {
			continue
		}
		paths = append(paths, expandSchemaReferenceAliasPaths(
			ref.Path,
			sourcePath,
			targetSchemaPath,
			targetIndex.GetAllSequencedReferences(),
			targetPathIndex,
			targetDocumentPath,
			nil,
			0,
		)...)
	}
	return paths
}

const maxSchemaReferenceAliasDepth = 16

func expandSchemaReferenceAliasPaths(
	currentTargetPath string,
	currentSourcePath string,
	targetSchemaPath string,
	targetReferences []*index.Reference,
	targetPathIndex *NodePathIndex,
	targetDocumentPath string,
	seen map[string]struct{},
	depth int,
) []string {
	if currentTargetPath == "" || currentSourcePath == "" || targetSchemaPath == "" {
		return nil
	}
	if seen == nil {
		seen = make(map[string]struct{})
	}

	seenKey := currentTargetPath + "\x00" + currentSourcePath
	if _, ok := seen[seenKey]; ok {
		return nil
	}
	seen[seenKey] = struct{}{}
	defer delete(seen, seenKey)

	var paths []string
	if suffix, ok := trimResultPathPrefix(targetSchemaPath, currentTargetPath); ok {
		paths = append(paths, canonicalizeSchemaAliasPath(currentSourcePath+suffix))
	}
	if depth >= maxSchemaReferenceAliasDepth {
		return paths
	}

	for _, nestedRef := range targetReferences {
		if nestedRef == nil || nestedRef.Node == nil || nestedRef.Path == "" {
			continue
		}
		if !referenceTargetsDocument(nestedRef, targetDocumentPath) {
			continue
		}

		nestedSourcePath, ok := targetPathIndex.Lookup(nestedRef.Node)
		if !ok || nestedSourcePath == "" {
			continue
		}
		nestedSuffix, ok := trimResultPathPrefix(nestedSourcePath, currentTargetPath)
		if !ok {
			continue
		}

		nextSourcePath := canonicalizeSchemaAliasPath(currentSourcePath + nestedSuffix)
		paths = append(paths, expandSchemaReferenceAliasPaths(
			nestedRef.Path,
			nextSourcePath,
			targetSchemaPath,
			targetReferences,
			targetPathIndex,
			targetDocumentPath,
			seen,
			depth+1,
		)...)
	}

	return paths
}

func referenceTargetsDocument(ref *index.Reference, targetDocumentPath string) bool {
	if ref == nil {
		return false
	}
	if targetDocumentPath == "" || ref.FullDefinition == "" {
		return true
	}
	if !strings.HasPrefix(ref.FullDefinition, targetDocumentPath) {
		return false
	}
	return len(ref.FullDefinition) > len(targetDocumentPath) &&
		ref.FullDefinition[len(targetDocumentPath)] == '#'
}

func trimResultPathPrefix(path, prefix string) (string, bool) {
	if resultPathHasPrefix(path, prefix) {
		return strings.TrimPrefix(path, prefix), true
	}

	normalizedPath := normalizeSimpleBracketResultPath(path)
	normalizedPrefix := normalizeSimpleBracketResultPath(prefix)
	if !resultPathHasPrefix(normalizedPath, normalizedPrefix) {
		return "", false
	}
	return strings.TrimPrefix(normalizedPath, normalizedPrefix), true
}

func normalizeSimpleBracketResultPath(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); {
		if i+3 < len(path) && path[i] == '[' && (path[i+1] == '\'' || path[i+1] == '"') {
			quote := path[i+1]
			end := i + 2
			for end < len(path) && path[end] != quote {
				end++
			}
			if end+1 < len(path) && path[end+1] == ']' {
				key := path[i+2 : end]
				if IsSimpleResultPathKey(key) {
					b.WriteByte('.')
					b.WriteString(key)
					i = end + 2
					continue
				}
			}
		}
		b.WriteByte(path[i])
		i++
	}
	return b.String()
}

func canonicalizeSchemaAliasPath(path string) string {
	for _, marker := range []string{".properties.", ".patternProperties."} {
		for {
			idx := strings.Index(path, marker)
			if idx < 0 {
				break
			}
			keyStart := idx + len(marker)
			keyEnd := keyStart
			for keyEnd < len(path) && path[keyEnd] != '.' && path[keyEnd] != '[' {
				keyEnd++
			}
			if keyEnd == keyStart {
				break
			}
			key := path[keyStart:keyEnd]
			path = path[:idx+len(marker)-1] + "['" + key + "']" + path[keyEnd:]
		}
	}
	return path
}

func resultPathHasPrefix(path, prefix string) bool {
	if path == prefix {
		return true
	}
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	if len(path) == len(prefix) {
		return true
	}
	next := path[len(prefix)]
	return next == '.' || next == '['
}

// schemaRootForOwnNodes returns the root mapping of schema when key and value are schema's own nodes: its key and
// value, or a field of its mapping. Only models built from that mapping are locations of schema then. doctor indexes
// models by line number and does not index a model reached through a $ref, so without this check a lookup can return
// a model from another file that sits on the same line. It returns nil when the nodes belong to something else.
func schemaRootForOwnNodes(schema *v3.Schema, key, value *yaml.Node) *yaml.Node {
	if schema == nil || schema.Value == nil || schema.Value.GoLow() == nil || key == nil {
		return nil
	}
	root := schema.Value.GoLow().RootNode
	if root == nil {
		return nil
	}
	if key == schema.GetKeyNode() && value == schema.GetValueNode() {
		return root
	}
	if root.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i] == key && (value == key || root.Content[i+1] == value) {
				return root
			}
		}
	}
	return nil
}

// modelRootNode returns the root node of the low-level model behind a located doctor model, or nil.
func modelRootNode(model v3.Foundational) *yaml.Node {
	valued, ok := model.(v3.HasValue)
	if !ok {
		return nil
	}
	goesLow, ok := valued.GetValue().(high.GoesLowUntyped)
	if !ok {
		return nil
	}
	rooted, ok := goesLow.GoLowUntyped().(low.HasRootNode)
	if !ok {
		return nil
	}
	return rooted.GetRootNode()
}
