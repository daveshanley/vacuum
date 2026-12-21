// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package rulesets

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/daveshanley/vacuum/plugin/jsruleset"
	"github.com/dlclark/regexp2/v2"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonschema/v6"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/daveshanley/vacuum/model"
)

// The unmodified schema is from OpenLint spec revision
// 4e95c96e4a7ecb17320cd11fc2fcd2571e8d0291; see schemas/OPENLINT-LICENSE.
//
//go:embed schemas/openlint-v1.schema.json
var openLintSchema string

// Adapted from @openlint/ruleset-openapi 0.1.0, as shipped by OpenLint CLI 1.2.0.
// Callable functions are bound to Go implementations. See packaged/OPENLINT-OPENAPI-LICENSE.
//
//go:embed packaged/openlint-openapi-0.1.0.json
var openLintOpenAPIPackage []byte

type openLintDefinition struct {
	Overrides       []map[string]any `json:"overrides"`
	ParserOptions   map[string]any   `json:"parserOptions"`
	Functions       []string         `json:"functions"`
	FunctionsDir    string           `json:"functionsDir"`
	client          *http.Client
	parserOverrides map[string]any
	pointers        []openLintPointerOverride
	scopes          []*RuleSet
}

// An alias scope can be shared by several overrides. It is independent of the
// owner of a rule's functions and never replaces the declarations on a RuleSet.
type openLintAliasScope struct {
	aliases map[string]*ParsedAlias
}

type openLintRule struct {
	properties map[string]any
	enabled    bool
	owner      *RuleSet
	// A redefinition supplies its own selector. Shorthands keep the selector's scope.
	givenScope *openLintAliasScope
}

func decodeOpenLintRuleSet(data []byte) (*RuleSet, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	schema, err := compiledOpenLintSchema()
	if err != nil {
		return nil, err
	}
	if err = schema.Validate(raw); err != nil {
		return nil, fmt.Errorf("invalid OpenLint ruleset: %w", err)
	}
	rs := &RuleSet{Contract: model.OpenLintV1Draft, openLint: &openLintDefinition{}}
	if err = json.Unmarshal(data, rs); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, rs.openLint); err != nil {
		return nil, err
	}
	if len(rs.Aliases) > 0 {
		rs.ParsedAliases, err = ParseAliases(rs.Aliases)
		if err != nil {
			return nil, err
		}
	}
	return rs, nil
}

func createOpenLintRuleSet(data []byte) (*RuleSet, error) {
	rs, err := decodeOpenLintRuleSet(data)
	if err != nil {
		return nil, err
	}
	if err := validateOpenLintAliases(rs.ParsedAliases); err != nil {
		return nil, err
	}
	return rs, nil
}

// Walk references from every format target without expanding mutually exclusive
// paths together. A name stays unfinished until all its dependencies are valid.
func validateOpenLintAliases(aliases map[string]*ParsedAlias) error {
	if len(aliases) == 0 {
		return nil
	}
	paths := ResolveAliasesWithMatcher(aliases, "", func(string, string) bool { return true })
	done := make(map[string]bool, len(paths))
	var visit func(string) error
	visit = func(name string) error {
		if complete, seen := done[name]; seen {
			if !complete {
				return fmt.Errorf("circular alias reference: %s", name)
			}
			return nil
		}
		done[name] = false
		for _, path := range paths[name] {
			if !strings.HasPrefix(path, "#") {
				continue
			}
			ref, _, valid := parseAliasRef(path)
			if !valid || aliases[ref] == nil {
				return fmt.Errorf("unknown alias reference: #%s", ref)
			}
			if err := visit(ref); err != nil {
				return err
			}
		}
		done[name] = true
		return nil
	}
	for name := range paths {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}

func (rsm ruleSetsModel) generateOpenLintRuleSet(root *RuleSet, client *http.Client) *RuleSet {
	return rsm.generateOpenLintRuleSetWithContext(context.Background(), root, client)
}

func (rsm ruleSetsModel) generateOpenLintRuleSetWithContext(parent context.Context, root *RuleSet, client *http.Client) *RuleSet {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	active := map[string]bool{}
	loaded := map[string]*RuleSet{}
	complete := map[*RuleSet]bool{}
	var walk func(*RuleSet) error
	walk = func(rs *RuleSet) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := rs.validateOpenLintFunctionSource(); err != nil {
			return err
		}
		location := rs.sourceLocation.path
		if rs.sourceLocation.remoteURL != nil {
			location = rs.sourceLocation.remoteURL.String()
		}
		if active[location] {
			return fmt.Errorf("ruleset inheritance cycle at %s", location)
		}
		if complete[rs] {
			return nil
		}
		loaded[location] = rs
		active[location] = true
		defer delete(active, location)
		walkExtends := func(extends any, inherit bool) error {
			entries := []any{}
			switch e := extends.(type) {
			case string:
				entries = append(entries, e)
			case []any:
				entries = e
			}
			for _, entry := range entries {
				mode := "recommended"
				name, _ := entry.(string)
				if tuple, ok := entry.([]any); ok {
					name, _ = tuple[0].(string)
					mode, _ = tuple[1].(string)
				}
				remote := strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://")
				if name != "openlint:openapi" && !remote {
					if rs.sourceLocation.remoteURL != nil {
						ref, err := rs.sourceLocation.remoteURL.Parse(name)
						if err != nil {
							return err
						}
						name, remote = ref.String(), true
					} else {
						name = filepath.Join(filepath.Dir(location), name)
					}
				}
				parent := loaded[name]
				var err error
				if parent == nil {
					switch {
					case name == "openlint:openapi":
						parent, err = createOpenLintRuleSet(openLintOpenAPIPackage)
						if err == nil {
							parent.sourceLocation.path = name
						}
					case remote:
						parent, err = DownloadRemoteRuleSetWithContract(ctx, name, client, model.OpenLintV1Draft)
					default:
						parent, err = LoadLocalRuleSetWithReaderAndContract(ctx, name, rs.readLocalFile, model.OpenLintV1Draft)
					}
					if err != nil {
						return err
					}
					loaded[name] = parent
				}
				if err = walk(parent); err != nil {
					return err
				}
				if inherit {
					rs.openLintParents = append(rs.openLintParents, parent)
					rs.openLintParentModes = append(rs.openLintParentModes, mode)
				}
			}
			return nil
		}
		if err := walkExtends(rs.Extends, true); err != nil {
			return err
		}
		// Overrides participate in cycle detection even when no document matches.
		// Their rules remain separate until ForOpenLintDocument applies them.
		for _, override := range rs.openLint.Overrides {
			if err := rs.validateOpenLintOverrideAliases(override); err != nil {
				return err
			}
			if err := walkExtends(override["extends"], false); err != nil {
				return err
			}
		}
		rs.openLint.client = client
		if err := rs.assembleOpenLintRules(); err != nil {
			return err
		}
		if err := rs.renderOpenLintRules(nil, false); err != nil {
			return err
		}
		complete[rs] = true
		return nil
	}
	if err := walk(root); err != nil {
		root.addLoadError(err)
	}
	return root
}

// A sibling override can change an alias's value, but cannot declare it for this rule.
func (rs *RuleSet) validateOpenLintOverrideAliases(override map[string]any) error {
	rules, _ := override["rules"].(map[string]any)
	local, _ := override["aliases"].(map[string]any)
	if len(local) > 0 {
		// Validate the declaration even if a later override shadows it.
		parsed, err := ParseAliases(local)
		if err != nil {
			return err
		}
		for name, alias := range rs.ParsedAliases {
			if parsed[name] == nil {
				parsed[name] = alias
			}
		}
		if err := validateOpenLintAliases(parsed); err != nil {
			return err
		}
	}
	for name, value := range rules {
		rule, _ := value.(map[string]any)
		for _, path := range openLintGiven(rule["given"]) {
			ref, _, ok := parseAliasRef(path)
			if strings.HasPrefix(path, "#") && (!ok || local[ref] == nil && rs.ParsedAliases[ref] == nil) {
				return fmt.Errorf("rule %q: unknown alias: #%s in rule given path", name, ref)
			}
		}
	}
	return nil
}

func (rs *RuleSet) assembleOpenLintRules() error {
	definitions := map[string]openLintRule{}
	for i, parent := range rs.openLintParents {
		for name, rule := range parent.openLintRules {
			rule.properties = maps.Clone(rule.properties)
			switch rs.openLintParentModes[i] {
			case "off":
				rule.enabled = false
			case "all":
				rule.enabled = true
			case "recommended":
				if recommended, ok := rule.properties["recommended"].(bool); ok && !recommended {
					rule.enabled = false
				}
			}
			if previous, exists := definitions[name]; exists {
				for k, v := range rule.properties {
					previous.properties[k] = v
				}
				previous.givenScope = rule.givenScope
				previous.enabled = rule.enabled
				definitions[name] = previous
			} else {
				definitions[name] = rule
			}
		}
	}
	if err := applyOpenLintDefinitions(definitions, rs.RuleDefinitions, rs, &openLintAliasScope{rs.ParsedAliases}); err != nil {
		return err
	}

	rs.openLintRules = definitions
	return nil
}

func (rs *RuleSet) renderOpenLintRules(matches map[string]bool, includeDisabled bool) error {
	definitions := rs.openLintRules
	rs.FormatMatches = maps.Clone(matches)
	rs.Rules = map[string]*model.Rule{}
	// Format matches are document-specific. Share expansions only within this render.
	expanded := make(map[*openLintAliasScope]map[string][]string)
	for name, definition := range definitions {
		properties := maps.Clone(definition.properties)
		if properties["given"] == nil || properties["then"] == nil {
			return fmt.Errorf("rule %q requires given and then", name)
		}
		severity := "warn"
		switch v := properties["severity"].(type) {
		case string:
			severity = v
		case float64:
			severity = map[int]string{-1: "off", 0: "error", 1: "warn", 2: "info", 3: "hint"}[int(v)]
		}
		properties["severity"] = severity
		if _, ok := properties["resolved"]; !ok {
			properties["resolved"] = true
		}
		if _, ok := properties["formats"]; !ok {
			properties["formats"] = definition.owner.Formats
		}
		if _, ok := properties["documentationUrl"]; !ok && definition.owner.DocumentationURI != "" {
			properties["documentationUrl"] = definition.owner.DocumentationURI + "#" + name
		}
		data, err := json.Marshal(properties)
		if err != nil {
			return err
		}
		var rule model.Rule
		if err = json.Unmarshal(data, &rule); err != nil {
			return err
		}
		rule.Id = name
		rule.RuleCategory = model.RuleCategories[model.CategoryValidation]
		scope := definition.givenScope
		aliases := expanded[scope]
		if aliases == nil && len(scope.aliases) > 0 {
			aliases, err = openLintAliases(scope.aliases, matches)
			if err != nil {
				return err
			}
			expanded[scope] = aliases
		}
		given, err := ExpandRuleGivenPaths(openLintGiven(rule.Given), aliases)
		if err != nil {
			return err
		}
		rule.Given = given
		rule.Then = bindOpenLintActions(rule.Then, definition.owner)
		if includeDisabled || definition.enabled && severity != "off" && len(given) > 0 {
			rs.Rules[name] = &rule
		}
	}
	return nil
}

// RulesForValidation returns all effective definitions, including disabled rules.
// OpenLint validates definitions before activation; the execution set is unchanged.
func (rs *RuleSet) RulesForValidation() (map[string]*model.Rule, error) {
	if rs == nil {
		return nil, nil
	}
	if rs.Contract != model.OpenLintV1Draft || rs.openLint == nil {
		return rs.Rules, nil
	}
	view := rs.CopyForExecution()
	if err := view.renderOpenLintRules(nil, true); err != nil {
		return nil, err
	}
	return view.Rules, nil
}

func (rs *RuleSet) validateOpenLintFunctionSource() error {
	if rs.sourceLocation.remoteURL != nil && rs.openLint != nil && len(rs.openLint.Functions) > 0 {
		return fmt.Errorf("remote ruleset %q cannot load local JavaScript functions; declare them in a local ruleset", rs.sourceLocation.remoteURL.String())
	}
	return nil
}

func openLintGiven(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, p := range v {
			if s, ok := p.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

var openLintSchemaOnce sync.Once
var openLintSchemaCompiled *jsonschema.Schema
var openLintSchemaError error

type openLintSchemaRegexp struct{ *regexp2.Regexp }

func (r openLintSchemaRegexp) MatchString(value string) bool {
	matched, err := r.Regexp.MatchString(value)
	return err == nil && matched
}

func compiledOpenLintSchema() (*jsonschema.Schema, error) {
	openLintSchemaOnce.Do(func() {
		compiler := jsonschema.NewCompiler()
		compiler.UseRegexpEngine(func(pattern string) (jsonschema.Regexp, error) {
			rx, err := regexp2.Compile(pattern, regexp2.ECMAScript)
			if err != nil {
				return nil, err
			}
			rx.MatchTimeout = time.Second
			return openLintSchemaRegexp{rx}, nil
		})
		var data any
		if openLintSchemaError = json.Unmarshal([]byte(openLintSchema), &data); openLintSchemaError != nil {
			return
		}
		if openLintSchemaError = compiler.AddResource("openlint-schema.json", data); openLintSchemaError != nil {
			return
		}
		openLintSchemaCompiled, openLintSchemaError = compiler.Compile("openlint-schema.json")
	})
	return openLintSchemaCompiled, openLintSchemaError
}

func applyOpenLintDefinitions(definitions map[string]openLintRule, values map[string]any, owner *RuleSet, selectors *openLintAliasScope) error {
	for name, value := range values {
		previous, exists := definitions[name]
		if properties, ok := value.(map[string]any); ok {
			if !exists {
				previous = openLintRule{properties: map[string]any{}, owner: owner}
			}
			previous.givenScope = selectors
			previous.properties = maps.Clone(previous.properties)
			for key, value := range properties {
				previous.properties[key] = value
			}
			recommended, exists := previous.properties["recommended"].(bool)
			previous.enabled = !exists || recommended
		} else {
			if !exists {
				return fmt.Errorf("rule %q is not defined", name)
			}
			previous.properties = maps.Clone(previous.properties)
			switch v := value.(type) {
			case bool:
				previous.enabled = v
			case string, float64:
				previous.properties["severity"] = v
				previous.enabled = true
			}
		}
		definitions[name] = previous
	}
	return nil
}

func openLintAliases(parsed map[string]*ParsedAlias, matches map[string]bool) (map[string][]string, error) {
	aliases := map[string][]string{}
	for name, alias := range parsed {
		if alias.Simple != nil {
			aliases[name] = []string(alias.Simple)
			continue
		}
		aliases[name] = nil
		if alias.Targeted != nil {
			for _, target := range alias.Targeted.Targets {
				for _, format := range target.Formats {
					if matches == nil || matches[format] {
						aliases[name] = target.Given
						break
					}
				}
			}
		}
	}
	return ExpandAliasReferences(aliases)
}

// OpenLintFormats returns the format identifiers declared by this ruleset and
// its parents. Alias-only identifiers do not participate in detection.
func (rs *RuleSet) OpenLintFormats() []string {
	names := map[string]bool{}
	var walk func(*RuleSet)
	walk = func(source *RuleSet) {
		if source == nil {
			return
		}
		for _, name := range source.Formats {
			names[name] = true
		}
		for _, value := range source.RuleDefinitions {
			if rule, ok := value.(map[string]any); ok {
				for _, name := range openLintGiven(rule["formats"]) {
					names[name] = true
				}
			}
		}
		for _, parent := range source.openLintParents {
			walk(parent)
		}
		if source.openLint != nil {
			for _, scope := range source.openLint.scopes {
				walk(scope)
			}
		}
	}
	walk(rs)
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

type openLintPointerOverride struct {
	path  []string
	rules map[string]any
}

// HasOpenLintOverrides reports whether an OpenLint ruleset or a parent can
// select different rules for byte-identical files at different paths.
func (rs *RuleSet) HasOpenLintOverrides() bool {
	if rs == nil || rs.openLint == nil {
		return false
	}
	if len(rs.openLint.Overrides) > 0 {
		return true
	}
	for _, parent := range rs.openLintParents {
		if parent.HasOpenLintOverrides() {
			return true
		}
	}
	return false
}

// ForOpenLintDocument prepares an isolated rule set for a source document.
// Loading-time definitions remain immutable across concurrent invocations.
func (rs *RuleSet) ForOpenLintDocument(ctx context.Context, source string, detect func([]string) map[string]bool) (*RuleSet, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result, err := rs.prepareOpenLintDocument(ctx, source, detect)
	if err != nil || result == nil || result.openLint == nil {
		return result, err
	}
	// The outer executable collects functions from every parent and override.
	if err := result.prepareOpenLintFunctions(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

func (rs *RuleSet) prepareOpenLintDocument(ctx context.Context, source string, detect func([]string) map[string]bool) (*RuleSet, error) {
	if rs == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := rs.validateOpenLintFunctionSource(); err != nil {
		return nil, err
	}
	if rs.openLint == nil {
		result := rs.CopyForExecution()
		result.Contract = model.OpenLintV1Draft
		if detect != nil {
			result.FormatMatches = detect(result.OpenLintFormats())
		}
		return result, nil
	}
	result := rs.CopyForExecution()
	definition := *rs.openLint
	definition.pointers = nil
	definition.scopes = nil
	definition.parserOverrides = nil
	result.openLint = &definition
	if err := result.prepareOpenLintParents(ctx, source); err != nil {
		return nil, err
	}
	// Loading already validated the original selectors. For a raw RuleSet,
	// validate them before an override can replace an invalid definition.
	if rs.openLintRules == nil && len(rs.openLint.Overrides) > 0 {
		for _, override := range rs.openLint.Overrides {
			if err := rs.validateOpenLintOverrideAliases(override); err != nil {
				return nil, err
			}
		}
		if err := result.renderOpenLintRules(nil, false); err != nil {
			return nil, err
		}
	}
	if err := result.applyOpenLintOverrides(ctx, source); err != nil {
		return nil, err
	}
	var matches map[string]bool
	if detect != nil {
		matches = detect(result.OpenLintFormats())
	}
	if err := result.renderOpenLintRules(matches, false); err != nil {
		return nil, err
	}
	return result, nil
}

func (rs *RuleSet) prepareOpenLintParents(ctx context.Context, source string) error {
	parents := rs.openLintParents
	rs.openLintParents = nil
	for _, parent := range parents {
		prepared, err := parent.prepareOpenLintDocument(ctx, source, nil)
		if err != nil {
			return err
		}
		rs.openLintParents = append(rs.openLintParents, prepared)
		rs.openLint.pointers = append(rs.openLint.pointers, prepared.openLint.pointers...)
	}
	return rs.assembleOpenLintRules()
}

func (rs *RuleSet) applyOpenLintOverrides(ctx context.Context, source string) error {
	var combined map[string]*ParsedAlias
	var hasOverrideRules bool
	inheritedPointers := rs.openLint.pointers
	rs.openLint.pointers = nil
	for _, override := range rs.openLint.Overrides {
		if err := ctx.Err(); err != nil {
			return err
		}
		pointers, match, err := rs.matchOpenLintOverride(source, override)
		if err != nil {
			return err
		}
		if !match {
			continue
		}
		if pointers != nil {
			values, _ := override["rules"].(map[string]any)
			for _, pointer := range pointers {
				rs.openLint.pointers = append(rs.openLint.pointers, openLintPointerOverride{pointer, values})
			}
			continue
		}
		raw := maps.Clone(override)
		delete(raw, "files")
		_, hasRules := raw["rules"]
		hasOverrideRules = hasOverrideRules || hasRules
		if !hasRules {
			inheritedPointers = nil
			raw["rules"] = map[string]any{}
		}
		data, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		// An override alias may reference a root alias. Expand after combining.
		fragment, err := decodeOpenLintRuleSet(data)
		if err != nil {
			return err
		}
		fragment.sourceLocation = rs.sourceLocation
		fragment.readLocalFile = rs.readLocalFile
		if len(fragment.ParsedAliases) > 0 {
			if combined == nil {
				combined = make(map[string]*ParsedAlias, max(len(rs.ParsedAliases), len(fragment.ParsedAliases)))
				maps.Copy(combined, rs.ParsedAliases)
			}
			maps.Copy(combined, fragment.ParsedAliases)
		}
		if _, has := override["formats"]; !has {
			fragment.Formats = rs.Formats
		}
		if fragment.DocumentationURI == "" {
			fragment.DocumentationURI = rs.DocumentationURI
		}
		values := fragment.RuleDefinitions
		fragment.RuleDefinitions = nil
		model := ruleSetsModel{}
		model.generateOpenLintRuleSetWithContext(ctx, fragment, rs.openLint.client)
		if err := fragment.LoadError(); err != nil {
			return err
		}
		if len(fragment.openLintParents) > 0 {
			if err := fragment.prepareOpenLintParents(ctx, source); err != nil {
				return err
			}
			inheritedPointers = append(inheritedPointers, fragment.openLint.pointers...)
		}
		if hasRules {
			fragment.RuleDefinitions = values
		}
		rs.openLint.scopes = append(rs.openLint.scopes, fragment)
		if len(fragment.openLint.ParserOptions) > 0 {
			if rs.openLint.parserOverrides == nil {
				rs.openLint.parserOverrides = make(map[string]any)
			}
			maps.Copy(rs.openLint.parserOverrides, fragment.openLint.ParserOptions)
		}
	}
	// Replacing a parent also drops its pointer severities. Direct pointer
	// overrides still apply in their original order after inherited ones.
	rs.openLint.pointers = append(inheritedPointers, rs.openLint.pointers...)
	if len(rs.openLint.scopes) == 0 {
		return nil
	}
	if combined != nil {
		if err := validateOpenLintAliases(combined); err != nil {
			return err
		}
	} else {
		combined = rs.ParsedAliases
	}
	selectors := &openLintAliasScope{combined}
	// Alias values combine across all matches. Rule availability, including
	// the validity of a shorthand, changes in declaration order.
	for i, scope := range rs.openLint.scopes {
		if scope.RuleDefinitions == nil {
			root := selectors
			if hasOverrideRules {
				root = &openLintAliasScope{rs.ParsedAliases}
			}
			if err := rs.replaceOpenLintParents(scope, rs.openLint.scopes[:i], root, selectors); err != nil {
				return err
			}
			continue
		}
		maps.Copy(rs.openLintRules, scope.openLintRules)
		if err := applyOpenLintDefinitions(rs.openLintRules, scope.RuleDefinitions, scope, selectors); err != nil {
			return err
		}
	}
	return nil
}

// An extends-only override replaces inherited properties. Replay the declarations
// already checked in order, dropping adjustments to rules that no longer exist.
func (rs *RuleSet) replaceOpenLintParents(parent *RuleSet, earlier []*RuleSet, root, selectors *openLintAliasScope) error {
	definitions := maps.Clone(parent.openLintRules)
	reapply := func(owner *RuleSet, scope *openLintAliasScope) error {
		if len(owner.RuleDefinitions) == 0 {
			return nil
		}
		values := maps.Clone(owner.RuleDefinitions)
		maps.DeleteFunc(values, func(name string, value any) bool {
			_, object := value.(map[string]any)
			_, inherited := definitions[name]
			return !object && !inherited
		})
		return applyOpenLintDefinitions(definitions, values, owner, scope)
	}
	if err := reapply(rs, root); err != nil {
		return err
	}
	for _, override := range earlier {
		if err := reapply(override, selectors); err != nil {
			return err
		}
	}
	rs.openLintRules = definitions
	return nil
}

func (rs *RuleSet) matchOpenLintOverride(source string, override map[string]any) ([][]string, bool, error) {
	if source == "" {
		return nil, false, nil
	}
	directory := filepath.Dir(rs.sourceLocation.path)
	if !filepath.IsAbs(directory) {
		var err error
		directory, err = filepath.Abs(directory)
		if err != nil {
			return nil, false, err
		}
	}
	relative, err := filepath.Rel(directory, source)
	if err != nil {
		return nil, false, err
	}
	relative = filepath.ToSlash(relative)
	patterns := openLintGiven(override["files"])
	// Scope depends on every entry, including globs that do not match this file.
	pointerScoped := true
	for _, pattern := range patterns {
		if !strings.Contains(pattern, "#") {
			pointerScoped = false
			break
		}
	}
	var pointers [][]string
	matched := false
	for _, pattern := range patterns {
		glob, pointer, hasPointer := strings.Cut(pattern, "#")
		ok, err := openLintGlob(glob, relative)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			continue
		}
		matched = true
		if pointerScoped && hasPointer {
			segments := []string{}
			if pointer != "" {
				for _, segment := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
					segments = append(segments, strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~"))
				}
			}
			pointers = append(pointers, segments)
		}
	}
	return pointers, matched, nil
}

func openLintGlob(pattern, name string) (bool, error) {
	parts, segments := strings.Split(pattern, "/"), strings.Split(name, "/")
	type position struct{ p, n int }
	memo := map[position]bool{}
	seen := map[position]bool{}
	var visit func(int, int) (bool, error)
	visit = func(p, n int) (bool, error) {
		key := position{p, n}
		if seen[key] {
			return memo[key], nil
		}
		seen[key] = true
		if p == len(parts) {
			return n == len(segments), nil
		}
		if parts[p] == "**" {
			ok, err := visit(p+1, n)
			if err != nil || ok {
				memo[key] = ok
				return ok, err
			}
			if n < len(segments) {
				ok, err = visit(p, n+1)
				memo[key] = ok
				return ok, err
			}
			return false, nil
		}
		if n >= len(segments) {
			return false, nil
		}
		ok, err := path.Match(parts[p], segments[n])
		if err != nil || !ok {
			return false, err
		}
		ok, err = visit(p+1, n+1)
		memo[key] = ok
		return ok, err
	}
	return visit(0, 0)
}

// OpenLintSeverity applies pointer-scoped severity overrides to a result path.
// The returned value "off" means that the result is disabled at this location.
func (rs *RuleSet) OpenLintSeverity(ruleID string, resultPath []string, current string) string {
	if rs == nil || rs.openLint == nil {
		return current
	}
	for _, override := range rs.openLint.pointers {
		if len(override.path) > len(resultPath) {
			continue
		}
		match := true
		for i, segment := range override.path {
			if segment != resultPath[i] {
				match = false
				break
			}
		}
		if match {
			if value, ok := override.rules[ruleID]; ok {
				current = openLintSeverity(value, current)
			}
		}
	}
	return current
}

func openLintSeverity(value any, fallback string) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return map[int]string{-1: "off", 0: "error", 1: "warn", 2: "info", 3: "hint"}[int(v)]
	}
	return fallback
}

// ParserSeverity returns the configured parser diagnostic severity.
func (rs *RuleSet) ParserSeverity(kind, fallback string) string {
	if rs == nil || rs.openLint == nil {
		return fallback
	}
	if value, ok := rs.openLint.parserOverrides[kind]; ok {
		return openLintSeverity(value, fallback)
	}
	return openLintSeverity(rs.openLint.ParserOptions[kind], fallback)
}

func functionBinding(owner *RuleSet, name string) string {
	directory := owner.openLint.FunctionsDir
	if directory == "" {
		directory = "functions"
	}
	return filepath.Join(filepath.Dir(owner.sourceLocation.path), directory, name+".js")
}
func bindOpenLintActions(value any, owner *RuleSet) any {
	if owner == nil || owner.openLint == nil || len(owner.openLint.Functions) == 0 {
		return value
	}
	switch actions := value.(type) {
	case []any:
		copy := make([]any, len(actions))
		for i, action := range actions {
			copy[i] = bindOpenLintActions(action, owner)
		}
		return copy
	case map[string]any:
		copy := maps.Clone(actions)
		name, _ := copy["function"].(string)
		for _, custom := range owner.openLint.Functions {
			if name == custom {
				copy["function"] = functionBinding(owner, name)
				break
			}
		}
		return copy
	}
	return value
}

func (rs *RuleSet) prepareOpenLintFunctions(parent context.Context) error {
	files := map[string]string{}
	owners := map[*RuleSet]bool{}
	var collect func(*RuleSet) error
	collect = func(owner *RuleSet) error {
		if err := parent.Err(); err != nil {
			return err
		}
		if owner == nil || owners[owner] {
			return nil
		}
		if err := owner.validateOpenLintFunctionSource(); err != nil {
			return err
		}
		owners[owner] = true
		if owner.openLint != nil {
			directory := owner.openLint.FunctionsDir
			if directory == "" {
				directory = "functions"
			}
			for _, name := range owner.openLint.Functions {
				files[functionBinding(owner, name)] = filepath.Join(filepath.Dir(owner.sourceLocation.path), directory, name+".js")
			}
		}
		for _, inherited := range owner.openLintParents {
			if err := collect(inherited); err != nil {
				return err
			}
		}
		if owner.openLint != nil {
			for _, scope := range owner.openLint.scopes {
				if err := collect(scope); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := collect(rs); err != nil {
		return err
	}
	for _, rule := range rs.openLintRules {
		if err := collect(rule.owner); err != nil {
			return err
		}
	}
	if len(files) == 0 {
		return nil
	}
	read := rs.readLocalFile
	if read == nil {
		read = os.ReadFile
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	prepared, err := jsruleset.PrepareFunctions(ctx, rs.sourceLocation.path, files, read)
	if err != nil {
		return err
	}
	rs.Executable = prepared
	return nil
}

func validateOpenLintDocument(data []byte) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var first, second yaml.Node
	if err := decoder.Decode(&first); err != nil {
		return fmt.Errorf("invalid ruleset document: %w", err)
	}
	if err := decoder.Decode(&second); err != io.EOF {
		if err != nil {
			return fmt.Errorf("invalid ruleset document: %w", err)
		}
		return fmt.Errorf("ruleset must contain exactly one document")
	}
	return nil
}
