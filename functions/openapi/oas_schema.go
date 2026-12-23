// Copyright 2022-2023 Dave Shanley / Quobix
// Princess Beef Heavy Industries LLC
// SPDX-License-Identifier: MIT

package openapi

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/daveshanley/vacuum/functions/core"
	"github.com/daveshanley/vacuum/model"
	vacuumUtils "github.com/daveshanley/vacuum/utils"
	"github.com/dlclark/regexp2/v2"
	"github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonschema/v6"
	"github.com/pb33f/jsonschema/v6/kind"
	"github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/libopenapi/utils"
)

// ErrorClassification represents the semantic category of a validation error
type ErrorClassification int

const (
	ErrorClassNoise        ErrorClassification = iota // Filter out - noise from oneOf/anyOf branches
	ErrorClassLowPriority                             // Show if no high priority errors exist
	ErrorClassHighPriority                            // Always show - represents actual validation issues
)

// ErrorContext captures the semantic context needed to interpret validation errors
type ErrorContext struct {
	SchemaURL        string
	InstanceLocation []string
	ErrorKind        jsonschema.ErrorKind
	SchemaKeyword    string // Extracted from SchemaURL: "unevaluatedProperties", "additionalProperties", etc.
}

// InstancePath returns the instance location as a slash-delimited path (computed lazily)
func (ec ErrorContext) InstancePath() string {
	return "/" + strings.Join(ec.InstanceLocation, "/")
}

// NewErrorContext extracts semantic context from a ValidationError
func NewErrorContext(err *jsonschema.ValidationError) ErrorContext {
	ctx := ErrorContext{
		SchemaURL:        err.SchemaURL,
		InstanceLocation: err.InstanceLocation,
		ErrorKind:        err.ErrorKind,
	}
	ctx.SchemaKeyword = extractSchemaKeyword(err.SchemaURL)
	return ctx
}

// extractSchemaKeyword extracts the last path component from a schema URL
// e.g., "file:///.../schema#/$defs/paths/unevaluatedProperties" -> "unevaluatedProperties"
func extractSchemaKeyword(schemaURL string) string {
	if idx := strings.LastIndex(schemaURL, "/"); idx != -1 && idx < len(schemaURL)-1 {
		return schemaURL[idx+1:]
	}
	return ""
}

// String returns a string representation of the classification for debugging
func (ec ErrorClassification) String() string {
	switch ec {
	case ErrorClassNoise:
		return "Noise"
	case ErrorClassLowPriority:
		return "LowPriority"
	case ErrorClassHighPriority:
		return "HighPriority"
	default:
		return "Unknown"
	}
}

// isConstraintViolation checks if an ErrorKind represents a concrete constraint violation
func isConstraintViolation(ek jsonschema.ErrorKind) bool {
	switch ek.(type) {
	case *kind.Type, *kind.Pattern, *kind.Format, *kind.Const,
		*kind.AdditionalProperties,
		*kind.MinLength, *kind.MaxLength, *kind.Minimum, *kind.Maximum,
		*kind.MinItems, *kind.MaxItems, *kind.MinProperties, *kind.MaxProperties,
		*kind.UniqueItems, *kind.PropertyNames, *kind.MultipleOf,
		*kind.Not:
		return true
	}
	return false
}

// ClassifyError determines how to handle an error based on full context
func ClassifyError(ctx ErrorContext) ErrorClassification {
	if ctx.ErrorKind == nil {
		return ErrorClassNoise
	}

	switch k := ctx.ErrorKind.(type) {
	case *kind.FalseSchema:
		return classifyFalseSchema(ctx)
	case *kind.Required:
		return classifyRequired(k)
	case *kind.Enum:
		return ErrorClassLowPriority
	default:
		if isConstraintViolation(ctx.ErrorKind) {
			return ErrorClassHighPriority
		}
		return ErrorClassLowPriority
	}
}

func isExplicitProperty(schemaURL string) bool {
	last := strings.LastIndexByte(schemaURL, '/')
	return last >= 0 && strings.HasSuffix(schemaURL[:last], "/properties")
}

// classifyFalseSchema determines if a FalseSchema error is signal or noise
func classifyFalseSchema(ctx ErrorContext) ErrorClassification {
	// A property explicitly forbidden by a boolean schema is a real constraint.
	if isExplicitProperty(ctx.SchemaURL) {
		return ErrorClassHighPriority
	}
	// FalseSchema from constraint keywords = real error (property doesn't match allowed patterns)
	switch ctx.SchemaKeyword {
	case "unevaluatedProperties", "additionalProperties":
		return ErrorClassHighPriority
	default:
		// FalseSchema from oneOf/anyOf branches = noise
		return ErrorClassNoise
	}
}

// classifyRequired determines if a Required error is signal or noise
func classifyRequired(k *kind.Required) ErrorClassification {
	// "missing properties: [$ref]" is noise from oneOf branches in OpenAPI schemas
	for _, missing := range k.Missing {
		if missing == "$ref" {
			return ErrorClassNoise
		}
	}
	return ErrorClassHighPriority
}

// ErrorFormatter generates human-readable messages for validation errors
type ErrorFormatter interface {
	Format(ctx ErrorContext) string
}

// DefaultErrorFormatter provides generic jsonschema error formatting
type DefaultErrorFormatter struct{}

// Format converts ErrorKind to a readable string
func (f DefaultErrorFormatter) Format(ctx ErrorContext) string {
	if ctx.ErrorKind == nil {
		return ""
	}
	switch k := ctx.ErrorKind.(type) {
	case *kind.Required:
		return fmt.Sprintf("missing properties: `%v`", k.Missing)
	case *kind.AdditionalProperties:
		return fmt.Sprintf("additional properties not allowed: `%v`", k.Properties)
	case *kind.Type:
		return fmt.Sprintf("expected type `%v`, got `%v`", k.Want, k.Got)
	case *kind.Enum:
		return fmt.Sprintf("value must be one of: `%v`", k.Want)
	case *kind.FalseSchema:
		return "property not allowed"
	case *kind.Pattern:
		return fmt.Sprintf("does not match pattern `%s`", k.Want)
	case *kind.MinLength:
		return fmt.Sprintf("length must be >= `%d`", k.Want)
	case *kind.MaxLength:
		return fmt.Sprintf("length must be <= `%d`", k.Want)
	case *kind.Minimum:
		return fmt.Sprintf("must be >= `%v`", k.Want)
	case *kind.Maximum:
		return fmt.Sprintf("must be <= `%v`", k.Want)
	case *kind.MinItems:
		return fmt.Sprintf("must have >= `%d` items", k.Want)
	case *kind.MaxItems:
		return fmt.Sprintf("must have <= `%d` items", k.Want)
	case *kind.MinProperties:
		return fmt.Sprintf("must have >= `%d` properties", k.Want)
	case *kind.MaxProperties:
		return fmt.Sprintf("must have <= `%d` properties", k.Want)
	case *kind.Const:
		return fmt.Sprintf("must be `%v`", k.Want)
	case *kind.Format:
		return fmt.Sprintf("invalid format: expected `%s`", k.Want)
	case *kind.Not:
		return "violates `not` constraint"
	default:
		return fmt.Sprintf("%v", ctx.ErrorKind)
	}
}

// OpenAPIErrorFormatter provides OpenAPI-aware error formatting with context-specific messages
type OpenAPIErrorFormatter struct {
	DefaultErrorFormatter
}

// Format generates a context-aware error message with OpenAPI-specific handling
func (f OpenAPIErrorFormatter) Format(ctx ErrorContext) string {
	if _, ok := ctx.ErrorKind.(*kind.FalseSchema); ok {
		return f.formatFalseSchema(ctx)
	}
	return f.DefaultErrorFormatter.Format(ctx)
}

// formatFalseSchema generates specific messages for FalseSchema errors based on context
func (f OpenAPIErrorFormatter) formatFalseSchema(ctx ErrorContext) string {
	if len(ctx.InstanceLocation) == 2 && ctx.InstanceLocation[0] == "paths" {
		pathKey := ctx.InstanceLocation[1]
		if !strings.HasPrefix(pathKey, "/") && !strings.HasPrefix(pathKey, "x-") {
			return fmt.Sprintf("path `%s` is invalid: paths must begin with `/` or `x-`", pathKey)
		}
		return fmt.Sprintf("path `%s` is not allowed", pathKey)
	}

	if len(ctx.InstanceLocation) > 0 && (ctx.SchemaKeyword == "unevaluatedProperties" || isExplicitProperty(ctx.SchemaURL)) {
		property := ctx.InstanceLocation[len(ctx.InstanceLocation)-1]
		return fmt.Sprintf("property `%s` is not allowed", property)
	}

	return f.DefaultErrorFormatter.Format(ctx)
}

// oasSchemaCache caches compiled OAS JSON Schemas keyed by version number.
// There are at most 4 entries (2.0, 3.0, 3.1, 3.2) so a sync.Map is ideal.
var oasSchemaCache sync.Map

// PrepareDocumentSchemaValidation compiles the OpenAPI meta-schema and builds the document's JSON view ahead of the
// document schema rule, so that work can overlap the model build. The rule reads both from their caches; calling
// this has no other effect.
func PrepareDocumentSchemaValidation(info *datamodel.SpecInfo) {
	if info == nil || info.SpecType == "" {
		return
	}
	_, _ = getOrCompileOASSchema(info.APISchema, info.VersionNumeric)
	_, _, _ = specJSONForRead(info)
}

type oasSchemaRegexp struct{ *regexp2.Regexp }

func (r oasSchemaRegexp) MatchString(value string) bool {
	matched, err := r.Regexp.MatchString(value)
	return err == nil && matched
}

// compileOASSchemaRegexp is the regular expression engine used by the OAS schema.
// JSON Schema defines `pattern` (and the `regex` format) as ECMA-262, so expressions
// Go's RE2 engine cannot compile, such as lookarounds or repeat counts over 1000,
// fall back to regexp2 in ECMAScript mode. Expressions RE2 accepts keep using it.
func compileOASSchemaRegexp(pattern string) (jsonschema.Regexp, error) {
	if rx, err := regexp.Compile(pattern); err == nil {
		return rx, nil
	}
	if err := core.ValidateECMAScriptRegexpExtensions(pattern); err != nil {
		return nil, err
	}
	rx, err := regexp2.Compile(pattern, regexp2.ECMAScript)
	if err != nil {
		return nil, err
	}
	rx.MatchTimeout = time.Second
	return oasSchemaRegexp{rx}, nil
}

// oasSchemaRegexEngine is applied both to the cached OAS schema and to the validator's
// own compilation, which it falls back to when no precompiled schema is available.
var oasSchemaRegexEngine = config.WithRegexEngine(compileOASSchemaRegexp)

func getOrCompileOASSchema(apiSchema string, version float32) (*jsonschema.Schema, error) {
	if cached, ok := oasSchemaCache.Load(version); ok {
		return cached.(*jsonschema.Schema), nil
	}
	options := config.NewValidationOptions(oasSchemaRegexEngine)
	compiled, err := helpers.NewCompiledSchemaWithVersion("schema", []byte(apiSchema), options, version)
	if err != nil {
		return nil, err
	}
	oasSchemaCache.Store(version, compiled)
	return compiled, nil
}

// OASSchema  will check that the document is a valid OpenAPI schema.
type OASSchema struct {
}

// GetSchema returns a model.RuleFunctionSchema defining the schema of the OASSchema rule.
func (os OASSchema) GetSchema() model.RuleFunctionSchema {
	return model.RuleFunctionSchema{
		Name: "oasSchema",
	}
}

// GetCategory returns the category of the OASSchema rule.
func (os OASSchema) GetCategory() string {
	return model.FunctionCategoryOpenAPI
}

// RunRule will execute the OASSchema rule, based on supplied context and a supplied []*yaml.Node slice.
func (os OASSchema) RunRule(nodes []*yaml.Node, context model.RuleFunctionContext) []model.RuleFunctionResult {

	if len(nodes) <= 0 {
		return nil
	}

	var results []model.RuleFunctionResult
	info := context.SpecInfo

	if info == nil {
		return results
	}
	if info.SpecType == "" {
		// spec type is un-known, there is no point in running this rule.
		return results
	}

	// Early return when no JSON representation is available (e.g. turbo mode with
	// SkipJSONConversion). Newer libopenapi builds the JSON view lazily; use its
	// accessors when present and fall back to the released eager fields otherwise.
	validationInfo := info
	if context.Document != nil && context.Document.GetSpecInfo() != nil {
		validationInfo = context.Document.GetSpecInfo()
	}

	// libopenapi-validator v0.13.x still reads the deprecated SpecInfo fields
	// directly, so hydrate the same SpecInfo instance it will validate.
	specJSON, specJSONBytes, specJSONErr := specJSONForRead(validationInfo)
	if specJSON == nil && (specJSONBytes == nil || len(*specJSONBytes) == 0) {
		// a nil JSON view means either conversion was intentionally skipped
		// (no error) or the document cannot be represented as JSON at all -
		// surface the failure instead of silently skipping schema validation.
		if specJSONErr != nil {
			n := &yaml.Node{Line: 1, Column: 0}
			if info.RootNode != nil {
				n = info.RootNode
			}
			results = append(results, model.RuleFunctionResult{
				Message:   fmt.Sprintf("schema invalid: document cannot be converted to JSON: %s", specJSONErr.Error()),
				StartNode: n,
				EndNode:   vacuumUtils.BuildEndNode(n),
				Path:      "$",
				Rule:      context.Rule,
			})
		}
		return results
	}

	// Use a cached compiled schema when possible to avoid recompiling the OAS schema every invocation
	compiledSchema, _ := getOrCompileOASSchema(info.APISchema, info.VersionNumeric)
	valid, validationErrors := schema_validation.ValidateOpenAPIDocumentWithPrecompiled(
		context.Document, compiledSchema, oasSchemaRegexEngine)

	// For OpenAPI 3.1+, check for nullable keyword usage which is not allowed
	version := validationInfo.VersionNumeric
	if version >= 3 && version < 3.1 {
		nameResults := checkComponentNames(validationInfo.RootNode, context.Rule)
		for i := range nameResults {
			addResultToModelByLine(&nameResults[i], context.DrDocument, nameResults[i].StartNode.Line)
		}
		results = append(results, nameResults...)
	}
	if version >= 3.1 {
		nullableResults := checkSchemaVocabulary(context)
		results = append(results, nullableResults...)
	}

	if valid {
		return results // Return any nullable violations even if document is otherwise valid
	}

	// Each flattened failure retains the same original tree. Read that tree once
	// and report its individual document errors, rather than its schema branches.
	seenTrees := make(map[*jsonschema.ValidationError]struct{})
	seenResults := make(map[string]struct{})
	appendResult := func(res model.RuleFunctionResult) {
		hash := hashDocumentValidationResult(&res)
		if _, ok := seenResults[hash]; ok {
			return
		}
		seenResults[hash] = struct{}{}
		results = append(results, res)
		addResultToModelByLine(&res, context.DrDocument, res.StartNode.Line)
	}
	for _, validationError := range validationErrors {
		if len(validationError.SchemaValidationErrors) == 0 {
			appendResult(buildDocumentValidationResult(validationError, context.Rule, validationInfo.RootNode))
			continue
		}
		for _, failure := range validationError.SchemaValidationErrors {
			// Property-name children refer to the key string, not the document.
			// Keep the validator's normalized key location and enhanced reason.
			if strings.HasSuffix(failure.KeywordLocation, "/propertyNames") && len(failure.InstancePath) > 0 {
				appendResult(propertyNameResult(validationInfo.RootNode, failure.InstancePath, failure.Reason, context.Rule))
				continue
			}
			root := failure.OriginalJsonSchemaError
			if root == nil {
				appendResult(buildSchemaValidationResult(failure, context.Rule, validationInfo.RootNode))
				continue
			}
			if _, ok := seenTrees[root]; ok {
				continue
			}
			seenTrees[root] = struct{}{}
			for _, leaf := range extractLeafValidationErrors(root) {
				leafFailure := &errors.SchemaValidationFailure{
					InstancePath:            leaf.err.InstanceLocation,
					Reason:                  leaf.message,
					OriginalJsonSchemaError: leaf.err,
					KeywordLocation:         leaf.err.SchemaURL,
				}
				appendResult(buildSchemaValidationResult(leafFailure, context.Rule, validationInfo.RootNode))
			}
		}
	}
	return results
}

type modelByLineLocator interface {
	LocateModelByLine(line int) ([]v3.Foundational, error)
}

func addResultToModelByLine(result *model.RuleFunctionResult, locator modelByLineLocator, line int) {
	if result == nil || locator == nil {
		return
	}
	if line < 1 {
		line = 1
	}
	modelByLine, err := locator.LocateModelByLine(line)
	if err != nil || len(modelByLine) == 0 {
		return
	}
	if arr, ok := modelByLine[0].(v3.AcceptsRuleResults); ok {
		arr.AddRuleFunctionResult(v3.ConvertRuleResult(result))
	}
}

func buildDocumentValidationResult(validationError *errors.ValidationError, rule *model.Rule, rootNode *yaml.Node) model.RuleFunctionResult {
	line := validationError.SpecLine
	if line == 0 {
		line = 1
	}
	n := &yaml.Node{
		Line:   line,
		Column: validationError.SpecCol,
	}

	reason := validationError.Reason
	if reason == "" {
		reason = validationError.Message
	}
	if reason == "" {
		reason = "schema validation failed"
	}

	return model.RuleFunctionResult{
		Message:   fmt.Sprintf("schema invalid: %v", reason),
		StartNode: n,
		EndNode:   vacuumUtils.BuildEndNode(n),
		Path:      validationErrorResultPath(validationError, rootNode),
		Rule:      rule,
	}
}

func validationErrorResultPath(validationError *errors.ValidationError, rootNode *yaml.Node) string {
	if validationError == nil {
		return "$"
	}
	if pointer, ok := validationError.Context.(string); ok {
		return jsonPointerToJSONPath(pointer, rootNode)
	}
	return "$"
}

func jsonPointerToJSONPath(pointer string, rootNode *yaml.Node) string {
	if pointer == "" || !strings.HasPrefix(pointer, "/") {
		return "$"
	}

	path := "$"
	node := documentContentNode(rootNode)
	for _, segment := range strings.Split(pointer[1:], "/") {
		node = utils.NodeAlias(node)
		segment = strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
		if node != nil && node.Kind == yaml.SequenceNode {
			if index, err := strconv.Atoi(segment); err == nil && index >= 0 {
				path += fmt.Sprintf("[%d]", index)
				if index < len(node.Content) {
					node = node.Content[index]
				} else {
					node = nil
				}
				continue
			}
		}
		if isJSONPathIdentifier(segment) {
			path += "." + segment
		} else {
			path += "['" + escapeJSONPathSegment(segment) + "']"
		}
		node = mappingValueNode(node, segment)
	}
	return path
}

func escapeJSONPathSegment(segment string) string {
	segment = strings.ReplaceAll(segment, "\\", "\\\\")
	return strings.ReplaceAll(segment, "'", "\\'")
}

func documentContentNode(node *yaml.Node) *yaml.Node {
	if node != nil && node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		return node.Content[0]
	}
	return node
}

func mappingValueNode(node *yaml.Node, key string) *yaml.Node {
	node = utils.ResolveMergeNodes(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func isJSONPathIdentifier(segment string) bool {
	if segment == "" {
		return false
	}
	for i, r := range segment {
		valid := r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9'
		if !valid {
			return false
		}
	}
	return true
}

type specJSONReader interface {
	GetSpecJSON() *map[string]interface{}
	GetSpecJSONBytes() *[]byte
	GetSpecJSONError() error
}

func specJSONForRead(info *datamodel.SpecInfo) (*map[string]interface{}, *[]byte, error) {
	if info == nil {
		return nil, nil, nil
	}
	// TODO: remove this compatibility shim once libopenapi-validator reads
	// SpecInfo through the lazy JSON accessors directly.
	if reader, ok := any(info).(specJSONReader); ok {
		return reader.GetSpecJSON(), reader.GetSpecJSONBytes(), reader.GetSpecJSONError()
	}
	return info.SpecJSON, info.SpecJSONBytes, nil
}

func hashDocumentValidationResult(res *model.RuleFunctionResult) string {
	if res == nil {
		return ""
	}
	line := 0
	column := 0
	if res.StartNode != nil {
		line = res.StartNode.Line
		column = res.StartNode.Column
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d:%s", res.Path, line, column, res.Message))))
}

// checkSchemaVocabulary checks version-specific fields on typed OpenAPI schemas.
func checkSchemaVocabulary(context model.RuleFunctionContext) []model.RuleFunctionResult {
	var results []model.RuleFunctionResult

	if context.DrDocument == nil {
		return results
	}

	// Validate OAS vocabulary fields on typed Schema Objects.
	if context.DrDocument.Schemas != nil {
		for _, schema := range context.DrDocument.Schemas {
			if schema.Value != nil && schema.Value.XML != nil && context.SpecInfo != nil && context.SpecInfo.VersionNumeric >= 3.2 {
				xml := schema.Value.XML.GoLow()
				if xml != nil && xml.NodeType.ValueNode != nil {
					for _, field := range []struct {
						name string
						node *yaml.Node
					}{
						{"attribute", xml.Attribute.KeyNode}, {"wrapped", xml.Wrapped.KeyNode},
					} {
						if field.node != nil {
							path := schema.GenerateJSONPath() + ".xml." + field.name
							results = append(results, schemaFieldResult(path, field.node, "xml."+field.name+" cannot be used with xml.nodeType", context.Rule))
						}
					}
				}
			}
			if schema.Value != nil && schema.Value.Nullable != nil && *schema.Value.Nullable {
				// Found nullable keyword in OpenAPI 3.1+ schema
				result := model.RuleFunctionResult{
					Message:   "The `nullable` keyword is not supported in OpenAPI 3.1. Use `type: ['string', 'null']` instead.",
					StartNode: schema.Value.GoLow().Nullable.KeyNode,
					EndNode:   vacuumUtils.BuildEndNode(schema.Value.GoLow().Nullable.KeyNode),
					Path:      schema.GenerateJSONPath() + ".nullable",
					Rule:      context.Rule,
				}
				results = append(results, result)
			}
		}
	}

	return results
}

// defaultFormatter is a package-level singleton to avoid repeated allocations
var defaultFormatter = OpenAPIErrorFormatter{}

type schemaLeafError struct {
	err         *jsonschema.ValidationError
	alternative *jsonschema.ValidationError
	message     string
}

// extractLeafValidationErrors retains individual document locations while filtering
// alternative-schema noise. A concrete failure only suppresses lower-priority
// alternatives at that location, or below it within the same oneOf/anyOf.
// Unrelated invalid fields must still appear.
func extractLeafValidationErrors(err *jsonschema.ValidationError) []schemaLeafError {
	var leaves []schemaLeafError
	type errorLocation struct {
		alternative *jsonschema.ValidationError
		pointer     string
	}
	highPriority := make(map[errorLocation]bool)
	type pendingError struct {
		err         *jsonschema.ValidationError
		alternative *jsonschema.ValidationError
	}
	// An explicit stack handles deeply nested schema branches without recursion.
	pending := []pendingError{{err: err}}
	for len(pending) > 0 {
		item := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		e := item.err
		if e == nil {
			continue
		}
		if _, ok := e.ErrorKind.(*kind.PropertyNames); ok {
			continue // The validator supplies the offending key separately.
		}
		if len(e.Causes) > 0 {
			switch e.ErrorKind.(type) {
			case *kind.OneOf, *kind.AnyOf:
				item.alternative = e
			}
			for _, cause := range e.Causes {
				pending = append(pending, pendingError{err: cause, alternative: item.alternative})
			}
			continue
		}
		ctx := NewErrorContext(e)
		classification := ClassifyError(ctx)
		if classification == ErrorClassNoise {
			continue
		}
		pointer := instancePointer(e.InstanceLocation)
		leaves = append(leaves, schemaLeafError{err: e, alternative: item.alternative, message: "`" + pointer + "` " + defaultFormatter.Format(ctx)})
		if classification == ErrorClassHighPriority {
			highPriority[errorLocation{item.alternative, pointer}] = true
		}
	}

	seen := make(map[string]bool)
	filtered := leaves[:0]
	for _, leaf := range leaves {
		ctx := NewErrorContext(leaf.err)
		if ClassifyError(ctx) == ErrorClassLowPriority {
			location := errorLocation{leaf.alternative, instancePointer(leaf.err.InstanceLocation)}
			suppressed := highPriority[location]
			// Rejected alternatives can fail an enum below a missing required field.
			// Scope ancestor suppression to the nearest oneOf/anyOf error tree.
			for !suppressed && location.alternative != nil {
				slash := strings.LastIndexByte(location.pointer, '/')
				if slash < 0 {
					break
				}
				location.pointer = location.pointer[:slash]
				suppressed = highPriority[location]
			}
			if suppressed {
				continue
			}
		}
		if !seen[leaf.message] {
			seen[leaf.message] = true
			filtered = append(filtered, leaf)
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].message < filtered[j].message })
	return filtered
}

func instancePointer(path []string) string {
	var pointer strings.Builder
	for _, segment := range path {
		pointer.WriteByte('/')
		pointer.WriteString(strings.ReplaceAll(strings.ReplaceAll(segment, "~", "~0"), "/", "~1"))
	}
	return pointer.String()
}

func buildSchemaValidationResult(failure *errors.SchemaValidationFailure, rule *model.Rule, root *yaml.Node) model.RuleFunctionResult {
	location := jsonPointerToJSONPath(instancePointer(failure.InstancePath), root)
	node := resolveInstanceNode(root, failure.InstancePath)
	if node == nil {
		node = &yaml.Node{Line: failure.Line, Column: failure.Column}
	}
	reason := failure.Reason
	if isNotValidationError(failure) {
		reason = formatSchemaValidationReason(failure, "violates `not`")
	}
	if reason == "" {
		reason = "schema validation failed"
	}
	res := model.RuleFunctionResult{
		Message:   "schema invalid: " + reason,
		StartNode: node,
		EndNode:   vacuumUtils.BuildEndNode(node),
		Path:      location,
		Paths:     []string{location},
		Rule:      rule,
	}
	// Repair only the authored array identified by the validator's instance path.
	if strings.HasSuffix(failure.KeywordLocation, "/uniqueItems") {
		res.RepairNode = validationInstanceNode(root, failure.InstancePath)
		res.DiagnosticCode = "schema-unique-items"
	}
	return res
}

// errorKindToString converts a jsonschema ErrorKind to a human-readable string.
// Deprecated: Use DefaultErrorFormatter.Format instead.
func errorKindToString(ek jsonschema.ErrorKind) string {
	return DefaultErrorFormatter{}.Format(ErrorContext{ErrorKind: ek})
}

func validationInstanceNode(root *yaml.Node, path []string) *yaml.Node {
	node := documentContentNode(root)
	for _, token := range path {
		if node == nil {
			return nil
		}
		if node.Kind == yaml.SequenceNode {
			i, err := strconv.Atoi(token)
			if err != nil || i < 0 || i >= len(node.Content) || strconv.Itoa(i) != token {
				return nil
			}
			node = node.Content[i]
		} else {
			node = mappingValueNode(node, token)
		}
	}
	return node
}
