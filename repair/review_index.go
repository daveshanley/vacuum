// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package repair

import (
	"context"
	"net/url"
	"sort"
	"strings"

	"github.com/pb33f/go-yaml"
)

// reviewIndex answers what recipes ask about a whole document. Each answer is worked out once, when a finding first
// needs it. A recipe that read the document itself would read it again for every finding of its rule.
//
// An answer that is cut short by the end of the context is incomplete. The planner checks the context after every
// finding and drops the plan, so no such answer is used.
type reviewIndex struct {
	ctx         context.Context
	root        *yaml.Node
	nodes       map[string]*yaml.Node
	reservedIDs map[string]string

	sorted       []string
	keys         map[string][]string
	tags         map[string]bool
	components   *componentReferences
	operationIDs *operationIDIndex
	arazzo       *arazzoIdentifiers
	pathRefs     *bool
	order        *sequenceRepair
	renames      *renameMigration
}

func newReviewIndex(ctx context.Context, root *yaml.Node, nodes map[string]*yaml.Node) *reviewIndex {
	return &reviewIndex{ctx: ctx, root: root, nodes: nodes, reservedIDs: make(map[string]string)}
}

// ended reports whether the context is over. Loops over a document ask it with their position, and it looks at the
// context once in a while rather than on every step.
func (x *reviewIndex) ended(step int) bool {
	return step%1024 == 0 && x.ctx.Err() != nil
}

// pointers lists every place in the document in a stable order.
func (x *reviewIndex) pointers() []string {
	if x.sorted == nil {
		x.sorted = make([]string, 0, len(x.nodes))
		for pointer := range x.nodes {
			x.sorted = append(x.sorted, pointer)
		}
		sort.Strings(x.sorted)
	}
	return x.sorted
}

// indexedKeys are the keys that recipes look for wherever they are in a document.
var indexedKeys = map[string]bool{
	"$ref": true, "$dynamicRef": true, "$recursiveRef": true, "$id": true, "discriminator": true, "operationId": true, "operationRef": true,
}

// at lists the places of the values that a key has throughout the document. The key must be one of indexedKeys.
func (x *reviewIndex) at(key string) []string {
	if x.keys == nil {
		x.keys = make(map[string][]string)
		for pointer := range x.nodes {
			if last := pointer[strings.LastIndexByte(pointer, '/')+1:]; indexedKeys[last] {
				x.keys[last] = append(x.keys[last], pointer)
			}
		}
		for _, pointers := range x.keys {
			sort.Strings(pointers)
		}
	}
	return x.keys[key]
}

// globalTags names the tags that the document declares.
func (x *reviewIndex) globalTags() map[string]bool {
	if x.tags == nil {
		x.tags = make(map[string]bool)
		if global := field(x.root, "tags"); global != nil && global.Kind == yaml.SequenceNode {
			for _, item := range global.Content {
				if name := field(item, "name"); name != nil {
					x.tags[name.Value] = true
				}
			}
		}
	}
	return x.tags
}

// componentReferences says which schemas have references to them, and what else could use a schema unseen.
type componentReferences struct {
	used             map[string]bool
	scoped, external bool
}

func (x *reviewIndex) componentReferences() *componentReferences {
	if x.components != nil {
		return x.components
	}
	c := &componentReferences{used: make(map[string]bool)}
	x.components = c
	for _, key := range []string{"discriminator", "$id", "$dynamicRef", "$recursiveRef"} {
		c.scoped = c.scoped || len(x.at(key)) > 0
	}
	for i, pointer := range x.at("$ref") {
		if x.ended(i) {
			break
		}
		ref, err := url.PathUnescape(x.nodes[pointer].Value)
		if err != nil || !strings.HasPrefix(ref, "#/") {
			c.external = true
			continue
		}
		// A reference to something inside a schema uses that schema. A schema is two or three names deep.
		target := ref[1:]
		for end, depth := 1, 1; depth <= 3; depth++ {
			next := strings.IndexByte(target[end:], '/')
			if next < 0 {
				c.used[target] = true
				break
			}
			c.used[target[:end+next]] = true
			end += next + 1
		}
	}
	return c
}

// referencesPaths reports whether anything in the document could refer to a path by its name.
func (x *reviewIndex) referencesPaths() bool {
	if x.pathRefs == nil {
		found := false
		for _, key := range []string{"$ref", "$dynamicRef", "$recursiveRef", "operationRef"} {
			for _, pointer := range x.at(key) {
				if x.nodes[pointer].Value != "" {
					found = true
					break
				}
			}
		}
		x.pathRefs = &found
	}
	return *x.pathRefs
}

// operationIDIndex holds the operation identifiers of a document, and where each is written.
type operationIDIndex struct {
	unrecognized bool
	defined      map[string]int
	definitions  map[string]bool
	pointers     map[string][]string
}

func (x *reviewIndex) operationIdentifiers() *operationIDIndex {
	if x.operationIDs != nil {
		return x.operationIDs
	}
	ids := &operationIDIndex{defined: make(map[string]int), definitions: make(map[string]bool), pointers: make(map[string][]string)}
	x.operationIDs = ids
	for i, path := range x.at("operationId") {
		if x.ended(i) {
			break
		}
		node := x.nodes[path]
		if node.Tag != "!!str" {
			continue
		}
		ps, _ := tokens(path)
		definition := len(ps) == 4 && ps[0] == "paths" && reviewedHTTPMethod(ps[2])
		link := len(ps) == 4 && ps[0] == "components" && ps[1] == "links" || len(ps) == 6 && ps[0] == "components" && ps[1] == "responses" && ps[3] == "links" || len(ps) == 8 && (ps[0] == "paths" || ps[0] == "webhooks") && reviewedHTTPMethod(ps[2]) && ps[3] == "responses" && ps[5] == "links"
		if !definition && !link {
			if reviewedDataPath(ps) {
				continue
			}
			ids.unrecognized = true
			break
		}
		if definition {
			ids.defined[node.Value]++
			ids.definitions[path] = true
		}
		ids.pointers[node.Value] = append(ids.pointers[node.Value], path)
	}
	return ids
}

// arazzoIdentifiers holds the workflow and step identifiers of an Arazzo document, and what could refer to them.
type arazzoIdentifiers struct {
	defined                   map[string]bool
	dependencies, expressions bool
}

func (x *reviewIndex) arazzoIdentifiers() *arazzoIdentifiers {
	if x.arazzo != nil {
		return x.arazzo
	}
	ids := &arazzoIdentifiers{defined: make(map[string]bool)}
	x.arazzo = ids
	step := 0
	for path, node := range x.nodes {
		if x.ended(step) {
			break
		}
		step++
		if strings.Contains(path, "/dependsOn") {
			ids.dependencies = true
			break
		}
		if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
			continue
		}
		ps, _ := tokens(path)
		if len(ps) == 3 && ps[0] == "workflows" && ps[2] == "workflowId" || len(ps) == 5 && ps[0] == "workflows" && ps[2] == "steps" && ps[4] == "stepId" {
			ids.defined[node.Value] = true
			continue
		}
		if strings.Contains(node.Value, "$") || strings.HasSuffix(path, "/workflowId") || strings.HasSuffix(path, "/stepId") {
			ids.expressions = true
		}
	}
	return ids
}

// pathOrder proposes the order of the paths. The proposal holds all of them, and every finding about their order
// shares it.
func (x *reviewIndex) pathOrder() ([]Operation, string) {
	if x.order == nil {
		ops, reason := reviewedPathOrder(x.root)
		x.order = &sequenceRepair{ops: ops, reason: reason}
	}
	return x.order.ops, x.order.reason
}

// propertyRenames returns the migration that every property rename in the document shares.
func (x *reviewIndex) propertyRenames() *renameMigration {
	if x.renames == nil {
		x.renames = newRenameMigration(x)
	}
	return x.renames
}
