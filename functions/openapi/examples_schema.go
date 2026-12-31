// Copyright 2023-2024 Princess Beef Heavy Industries, LLC / Dave Shanley
// https://pb33f.io

package openapi

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/daveshanley/vacuum/model"
	vacuumUtils "github.com/daveshanley/vacuum/utils"
	"github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi-validator/strict"
	v3Base "github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/pb33f/libopenapi/datamodel/low"
	lowBase "github.com/pb33f/libopenapi/datamodel/low/base"
	"github.com/pb33f/libopenapi/index"
	"github.com/pb33f/libopenapi/orderedmap"
	"github.com/pb33f/libopenapi/utils"
)

// ExamplesSchema will check anything that has an example, has a schema and it's valid.
type ExamplesSchema struct{}

// GetSchema returns a model.RuleFunctionSchema defining the options for example schema validation.
func (es ExamplesSchema) GetSchema() model.RuleFunctionSchema {
	return model.RuleFunctionSchema{
		Name: "oasExampleSchema",
		Properties: []model.RuleFunctionProperty{
			{
				Name:        "strictMode",
				Description: "Report properties in examples that are not declared by the schema (default is false)",
			},
			{
				Name:        "formatAssertions",
				Description: "Assert string formats such as date-time and UUID (default is false)",
			},
			{
				Name:        "contentAssertions",
				Description: "Assert content encoding and media type constraints (default is false)",
			},
		},
		MaxProperties: 3,
	}
}

// GetCategory returns the category of the ExamplesMissing rule.
func (es ExamplesSchema) GetCategory() string {
	return model.FunctionCategoryOpenAPI
}

var bannedErrors = []string{"if-then failed", "if-else failed", "allOf failed", "oneOf failed"}

// RunRule will execute the ComponentDescription rule, based on supplied context and a supplied []*yaml.Node slice.
func (es ExamplesSchema) RunRule(_ []*yaml.Node, ruleContext model.RuleFunctionContext) []model.RuleFunctionResult {
	var results []model.RuleFunctionResult

	if ruleContext.DrDocument == nil {
		return results
	}

	// get configuration values from context, use defaults if not set
	maxConcurrentValidations := ruleContext.MaxConcurrentValidations
	if maxConcurrentValidations <= 0 {
		maxConcurrentValidations = 10 // Default: 10 parallel validations
	}

	validationTimeout := ruleContext.ValidationTimeout
	if validationTimeout <= 0 {
		validationTimeout = 10 * time.Second // Default: 10 seconds
	}

	// create a timeout context for the entire validation process. It also ends with
	// the rule, so nothing is started for a rule that has been given up on.
	parentCtx := ruleContext.ExecutionContext
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, validationTimeout)
	defer cancel()

	opts := ruleContext.GetOptionsStringMap()
	parseBoolOption := func(name string) bool {
		val := opts[name]
		if val == "" {
			return false
		}

		parsed, err := strconv.ParseBool(val)
		if err != nil {
			if ruleContext.Logger != nil {
				ruleContext.Logger.Warn("invalid boolean function option", "option", name, "value", val)
			}
			return false
		}
		return parsed
	}

	strictMode := parseBoolOption("strictMode")
	formatAssertions := parseBoolOption("formatAssertions")
	contentAssertions := parseBoolOption("contentAssertions")

	// create semaphore for concurrency limiting
	sem := make(chan struct{}, maxConcurrentValidations)

	// track active workers
	var activeWorkers int32
	var completedWorkers int32

	buildResult := func(message, path string, key, node *yaml.Node, component v3.AcceptsRuleResults) model.RuleFunctionResult {
		// try to find all paths for this node if it's a schema
		var allPaths []string
		if schema, ok := component.(*v3.Schema); ok {
			_, allPaths = vacuumUtils.LocateSchemaPropertyPaths(ruleContext, schema, key, node)
		}

		result := model.RuleFunctionResult{
			Message:   message,
			StartNode: key,
			EndNode:   vacuumUtils.BuildEndNode(key),
			Path:      path,
			Rule:      ruleContext.Rule,
		}

		// set the Paths array if we found multiple locations
		if len(allPaths) > 1 {
			result.Paths = allPaths
		}

		component.AddRuleFunctionResult(v3.ConvertRuleResult(&result))
		return result
	}

	// expLock keeps the validation of parameter, header and media type examples
	// serial. resultsLock is only ever held to add or read results, so they can be
	// read while a validation that cannot be interrupted is still running.
	var expLock, resultsLock sync.Mutex
	var wg sync.WaitGroup

	addResults := func(found []model.RuleFunctionResult) {
		if len(found) == 0 {
			return
		}
		resultsLock.Lock()
		defer resultsLock.Unlock()
		results = append(results, found...)
	}

	// validateInTurn waits for the previous validation, then runs this one unless
	// time ran out while it waited.
	validateInTurn := func(validate func() []model.RuleFunctionResult) {
		expLock.Lock()
		defer expLock.Unlock()
		if ctx.Err() == nil {
			addResults(validate())
		}
	}

	// helper function to spawn workers with context and concurrency control
	spawnWorker := func(work func()) {
		// check if context is already cancelled before spawning
		select {
		case <-ctx.Done():
			return
		default:
		}

		atomic.AddInt32(&activeWorkers, 1)
		wg.Add(1)

		go func() {
			defer wg.Done()
			defer atomic.AddInt32(&completedWorkers, 1)
			defer atomic.AddInt32(&activeWorkers, -1)

			// recover from panics to prevent crashes
			defer func() {
				if r := recover(); r != nil {
					// log panic if logger available
					if ruleContext.Logger != nil {
						ruleContext.Logger.Error("ExamplesSchema validation panic", "error", r)
					}
				}
			}()

			// try to acquire semaphore with context
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				// context cancelled while waiting for semaphore
				return
			}

			// check context again before starting work
			select {
			case <-ctx.Done():
				return
			default:
				work()
			}
		}()
	}

	var validatorOptions []config.Option
	if formatAssertions {
		validatorOptions = append(validatorOptions, config.WithFormatAssertions())
	}
	if contentAssertions {
		validatorOptions = append(validatorOptions, config.WithContentAssertions())
	}

	validator := schema_validation.NewSchemaValidator(validatorOptions...)
	xmlValidator := schema_validation.NewXMLValidator(validatorOptions...)
	version := ruleContext.Document.GetSpecInfo().VersionNumeric

	// appendStrictResults performs strict validation and appends any undeclared property errors.
	// This is extracted to avoid duplicating the strict validation logic in multiple places.
	appendStrictResults := func(
		rx []model.RuleFunctionResult,
		example any,
		schema *v3.Schema,
		validationSchema *v3Base.Schema,
		path string,
		keyNode, valueNode *yaml.Node,
	) []model.RuleFunctionResult {
		if !strictMode || len(rx) > 0 {
			return rx
		}
		if !isObjectExample(example) || schema == nil || validationSchema == nil {
			return rx
		}

		direction := deriveDirectionFromPath(path)
		undeclared := validateExampleStrict(validationSchema, example, version, path, direction)
		for _, u := range undeclared {
			rx = append(rx, buildResult(
				vacuumUtils.SuppliedOrDefault(ruleContext.Rule.Message, formatUndeclaredMessage(u)),
				path, keyNode, valueNode, schema))
		}
		return rx
	}

	newCachedValidationSchema := func(s *v3.Schema) func() *v3Base.Schema {
		var validationSchema *v3Base.Schema
		var loaded bool
		return func() *v3Base.Schema {
			if !loaded {
				validationSchema = cloneSchemaForExampleValidation(s, ruleContext)
				loaded = true
			}
			return validationSchema
		}
	}

	validateSchema := func(iKey *int,
		sKey, label string,
		s *v3.Schema,
		obj v3.AcceptsRuleResults,
		node *yaml.Node,
		keyNode *yaml.Node,
		getValidationSchema func() *v3Base.Schema,
		example any,
	) []model.RuleFunctionResult {
		var rx []model.RuleFunctionResult
		if s != nil && s.Value != nil {
			validationSchema := getValidationSchema()
			if validationSchema == nil {
				return rx
			}

			var valid bool
			var validationErrors []*errors.ValidationError
			if version > 0 {
				valid, validationErrors = validator.ValidateSchemaObjectWithVersion(validationSchema, example, version)
			} else {
				valid, validationErrors = validator.ValidateSchemaObject(validationSchema, example)
			}

			// compute path for error reporting (needed for both normal and strict validation)
			var path string
			if iKey == nil && sKey == "" {
				path = fmt.Sprintf("%s.%s", obj.(v3.Foundational).GenerateJSONPath(), label)
			}
			if iKey != nil && sKey == "" {
				path = fmt.Sprintf("%s.%s[%d]", obj.(v3.Foundational).GenerateJSONPath(), label, *iKey)
			}
			if iKey == nil && sKey != "" {
				path = fmt.Sprintf("%s.%s['%s']", obj.(v3.Foundational).GenerateJSONPath(), label, sKey)
			}

			if !valid {
				for _, r := range validationErrors {
					if message, ok := exampleNotChecked(r); ok {
						rx = append(rx, buildResult(message, path, keyNode, node, s))
					}
					for _, err := range r.SchemaValidationErrors {
						reason := formatExampleValidationReason(err, node)
						result := buildResult(vacuumUtils.SuppliedOrDefault(ruleContext.Rule.Message, reason),
							path, keyNode, node, s)

						banned := false
						for g := range bannedErrors {
							if strings.Contains(err.Reason, bannedErrors[g]) {
								banned = true
								continue
							}
						}
						if !banned {
							rx = append(rx, result)
						}
					}
				}
			}

			// NOTE: Strict validation only applies to JSON examples. XML examples are strings
			// (not maps) and use a separate validation path. If this changes, add explicit
			// content-type check here.
			rx = appendStrictResults(rx, example, s, validationSchema, path, keyNode, node)
		}
		return rx
	}

	if ruleContext.DrDocument != nil && ruleContext.DrDocument.Schemas != nil {
		for i := range ruleContext.DrDocument.Schemas {
			s := ruleContext.DrDocument.Schemas[i]
			spawnWorker(func() {
				// Keep cloned validation schemas scoped to this worker. Sharing them
				// across workers would reintroduce mutable schema state.
				getValidationSchema := newCachedValidationSchema(s)

				// check context at start of work
				select {
				case <-ctx.Done():
					return
				default:
				}

				if s.Value.Examples != nil {
					for x, ex := range s.Value.Examples {
						// check context in loop
						select {
						case <-ctx.Done():
							return
						default:
						}

						isRef, _, _ := utils.IsNodeRefValue(ex)
						if isRef {
							// extract node
							fNode, _, _, _ := low.LocateRefNodeWithContext(s.Value.ParentProxy.GoLow().GetContext(),
								ex, ruleContext.Index)
							if fNode != nil {
								ex = fNode
							} else {
								continue
							}
						}

						var example any
						_ = ex.Decode(&example)
						result := validateSchema(&x, "", "examples",
							s, s, s.Value.GoLow().Examples.Value[x].ValueNode,
							s.Value.GoLow().Examples.GetKeyNode(), getValidationSchema, example)

						addResults(result)
					}
				}

				if s.Value.Example != nil && ctx.Err() == nil {

					isRef, _, _ := utils.IsNodeRefValue(s.Value.Example)
					ref := s.Value.Example
					if isRef {
						// extract node
						fNode, _, _, _ := low.LocateRefNodeWithContext(s.Value.ParentProxy.GoLow().GetContext(),
							s.Value.Example, ruleContext.Index)
						if fNode != nil {
							ref = fNode
						}
					}
					refForDecode := utils.CloneYAMLNode(ref)
					changeKeys(0, refForDecode)
					var example interface{}
					_ = refForDecode.Decode(&example)

					result := validateSchema(nil, "", "example", s, s, s.Value.Example,
						s.Value.GoLow().Example.GetKeyNode(), getValidationSchema, example)
					addResults(result)
				}
			})
		}
	}

	// exampleValidatorFunc defines the function signature for validating examples
	type exampleValidatorFunc func(example any) (bool, []*errors.ValidationError, *v3Base.Schema)

	// processValidationErrors converts validation errors to rule function results
	processValidationErrors := func(
		validationErrors []*errors.ValidationError,
		path string,
		keyNode, valueNode *yaml.Node,
		schema *v3.Schema,
	) []model.RuleFunctionResult {
		var rx []model.RuleFunctionResult
		for _, r := range validationErrors {
			if message, ok := exampleNotChecked(r); ok {
				rx = append(rx, buildResult(message, path, keyNode, valueNode, schema))
			}
			for _, err := range r.SchemaValidationErrors {
				reason := formatExampleValidationReason(err, valueNode)
				result := buildResult(
					vacuumUtils.SuppliedOrDefault(ruleContext.Rule.Message, reason),
					path, keyNode, valueNode, schema)

				// check if this is a banned error
				banned := false
				for g := range bannedErrors {
					if strings.Contains(err.Reason, bannedErrors[g]) {
						banned = true
						break
					}
				}
				if !banned {
					rx = append(rx, result)
				}
			}
		}
		return rx
	}

	// createJSONValidator creates a validator for JSON examples
	createJSONValidator := func(s *v3.Schema, ver float32) exampleValidatorFunc {
		getValidationSchema := newCachedValidationSchema(s)
		return func(example any) (bool, []*errors.ValidationError, *v3Base.Schema) {
			validationSchema := getValidationSchema()
			if validationSchema != nil {
				if ver > 0 {
					valid, validationErrors := validator.ValidateSchemaObjectWithVersion(validationSchema, example, ver)
					return valid, validationErrors, validationSchema
				}
				valid, validationErrors := validator.ValidateSchemaObject(validationSchema, example)
				return valid, validationErrors, validationSchema
			}
			return true, nil, nil
		}
	}

	// createXMLValidator creates a validator for XML examples
	createXMLValidator := func(s *v3.Schema, ver float32) exampleValidatorFunc {
		getValidationSchema := newCachedValidationSchema(s)
		return func(example any) (bool, []*errors.ValidationError, *v3Base.Schema) {
			validationSchema := getValidationSchema()
			if xmlStr, ok := example.(string); ok {
				if validationSchema == nil {
					return true, nil, nil
				}
				if ver > 0 {
					valid, validationErrors := xmlValidator.ValidateXMLStringWithVersion(validationSchema, xmlStr, ver)
					return valid, validationErrors, validationSchema
				}
				valid, validationErrors := xmlValidator.ValidateXMLString(validationSchema, xmlStr)
				return valid, validationErrors, validationSchema
			}
			return true, nil, validationSchema
		}
	}

	parseExamples := func(s *v3.Schema,
		obj v3.AcceptsRuleResults,
		examples *orderedmap.Map[string, *v3Base.Example],
		validatorFunc exampleValidatorFunc,
	) []model.RuleFunctionResult {
		var rx []model.RuleFunctionResult
		for examplesPairs := examples.First(); examplesPairs != nil && ctx.Err() == nil; examplesPairs = examplesPairs.Next() {
			example := examplesPairs.Value()
			exampleKey := examplesPairs.Key()

			var ex any
			if example.Value != nil {
				_ = example.Value.Decode(&ex)
				valid, validationErrors, validationSchema := validatorFunc(ex)

				path := fmt.Sprintf("%s.examples['%s']", obj.(v3.Foundational).GenerateJSONPath(), exampleKey)
				if !valid {
					rx = append(rx, processValidationErrors(validationErrors, path,
						example.GoLow().KeyNode, example.Value, s)...)
				}

				rx = appendStrictResults(rx, ex, s, validationSchema, path, example.GoLow().KeyNode, example.Value)
			}
		}
		return rx
	}

	parseExample := func(s *v3.Schema, obj v3.AcceptsRuleResults, node, key *yaml.Node, validatorFunc exampleValidatorFunc) []model.RuleFunctionResult {
		var rx []model.RuleFunctionResult
		var ex any
		_ = node.Decode(&ex)

		valid, validationErrors, validationSchema := validatorFunc(ex)
		path := fmt.Sprintf("%s.example", obj.(v3.Foundational).GenerateJSONPath())
		if !valid {
			rx = append(rx, processValidationErrors(validationErrors, path, key, node, s)...)
		}

		rx = appendStrictResults(rx, ex, s, validationSchema, path, key, node)
		return rx
	}

	if ruleContext.DrDocument != nil && ruleContext.DrDocument.Parameters != nil {
		for i := range ruleContext.DrDocument.Parameters {
			p := ruleContext.DrDocument.Parameters[i]
			spawnWorker(func() {
				// check context at start of work
				select {
				case <-ctx.Done():
					return
				default:
				}

				if p.Value.Examples.Len() >= 1 && p.SchemaProxy != nil {
					jsonValidator := createJSONValidator(p.SchemaProxy.Schema, version)
					validateInTurn(func() []model.RuleFunctionResult {
						return parseExamples(p.SchemaProxy.Schema, p, p.Value.Examples, jsonValidator)
					})
				} else {
					if p.Value.Example != nil && p.SchemaProxy != nil {
						jsonValidator := createJSONValidator(p.SchemaProxy.Schema, version)
						validateInTurn(func() []model.RuleFunctionResult {
							return parseExample(p.SchemaProxy.Schema, p, p.Value.Example,
								p.Value.GoLow().Example.GetKeyNode(), jsonValidator)
						})
					}
				}
			})
		}
	}

	if ruleContext.DrDocument != nil && ruleContext.DrDocument.Headers != nil {
		for i := range ruleContext.DrDocument.Headers {
			h := ruleContext.DrDocument.Headers[i]
			spawnWorker(func() {
				// check context at start of work
				select {
				case <-ctx.Done():
					return
				default:
				}

				if h.Value.Examples.Len() >= 1 && h.Schema != nil {
					jsonValidator := createJSONValidator(h.Schema.Schema, version)
					validateInTurn(func() []model.RuleFunctionResult {
						return parseExamples(h.Schema.Schema, h, h.Value.Examples, jsonValidator)
					})
				} else {
					if h.Value.Example != nil && h.Schema != nil {
						jsonValidator := createJSONValidator(h.Schema.Schema, version)
						validateInTurn(func() []model.RuleFunctionResult {
							return parseExample(h.Schema.Schema, h, h.Value.Example,
								h.Value.GoLow().Example.GetKeyNode(), jsonValidator)
						})
					}
				}
			})
		}
	}

	if ruleContext.DrDocument != nil && ruleContext.DrDocument.MediaTypes != nil {
		for i := range ruleContext.DrDocument.MediaTypes {
			mt := ruleContext.DrDocument.MediaTypes[i]
			spawnWorker(func() {
				// check context at start of work
				select {
				case <-ctx.Done():
					return
				default:
				}

				// check if this is xml content type
				mediaTypeStr := mt.GetKeyValue()
				isXML := schema_validation.IsXMLContentType(mediaTypeStr)

				if mt.Value.Examples.Len() >= 1 && mt.SchemaProxy != nil {
					var exampleValidator exampleValidatorFunc
					if isXML {
						exampleValidator = createXMLValidator(mt.SchemaProxy.Schema, version)
					} else {
						exampleValidator = createJSONValidator(mt.SchemaProxy.Schema, version)
					}
					validateInTurn(func() []model.RuleFunctionResult {
						return parseExamples(mt.SchemaProxy.Schema, mt, mt.Value.Examples, exampleValidator)
					})
				} else {
					if mt.Value.Example != nil && mt.SchemaProxy != nil {
						var exampleValidator exampleValidatorFunc
						if isXML {
							exampleValidator = createXMLValidator(mt.SchemaProxy.Schema, version)
						} else {
							exampleValidator = createJSONValidator(mt.SchemaProxy.Schema, version)
						}
						validateInTurn(func() []model.RuleFunctionResult {
							return parseExample(mt.SchemaProxy.Schema, mt, mt.Value.Example,
								mt.Value.GoLow().Example.GetKeyNode(), exampleValidator)
						})
					}
				}
			})
		}
	}

	// wait for all workers to complete or context to timeout
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// all workers completed normally
		if ruleContext.Logger != nil && atomic.LoadInt32(&completedWorkers) > 0 {
			ruleContext.Logger.Debug("ExamplesSchema completed validations",
				"completed", atomic.LoadInt32(&completedWorkers))
		}
	case <-ctx.Done():
		// timeout occurred - return whatever results we have. A validation that is
		// still running may add to results, so return a copy it cannot reach.
		resultsLock.Lock()
		found := slices.Clone(results)
		resultsLock.Unlock()
		if ruleContext.Logger != nil {
			ruleContext.Logger.Warn("ExamplesSchema validation timeout",
				"timeout", validationTimeout,
				"active", atomic.LoadInt32(&activeWorkers),
				"completed", atomic.LoadInt32(&completedWorkers),
				"results", len(found))
		}
		return found
	}

	return results
}

// exampleNotChecked says why an example could not be checked against a schema that names an address outside the document.
func exampleNotChecked(err *errors.ValidationError) (string, bool) {
	address, ok := vacuumUtils.SchemaAddressNotLoaded(err)
	return fmt.Sprintf("example is not checked: its schema uses `%s`, which is not part of the document", address), ok
}

// cloneSchemaForExampleValidation rebuilds a schema from copied YAML nodes so
// validator rendering cannot mutate the shared Doctor/libopenapi model.
func cloneSchemaForExampleValidation(schema *v3.Schema, ruleContext model.RuleFunctionContext) *v3Base.Schema {
	if schema == nil || schema.Value == nil || schema.Value.GoLow() == nil {
		return nil
	}

	lowSchema := schema.Value.GoLow()
	idx := lowSchema.GetIndex()
	if idx == nil {
		idx = ruleContext.Index
	}
	buildCtx := lowSchema.GetContext()
	if buildCtx == nil {
		buildCtx = context.Background()
	}

	sourceRoot := lowSchema.GetRootNode()
	if sourceRoot == nil {
		return nil
	}

	// ResolveRefsInNode intentionally resolves local refs only. Nested external
	// refs remain bound to the existing index/rolodex until that path has its own
	// isolated external-document clone.
	root := utils.CloneYAMLNode(index.ResolveRefsInNode(sourceRoot, idx))
	if root == nil {
		return nil
	}

	if isRef, _, _ := utils.IsNodeRefValue(root); isRef {
		if idx == nil {
			return nil
		}
		ref, _, _, refCtx := low.LocateRefNodeWithContext(buildCtx, root, idx)
		if ref == nil {
			return nil
		}
		root = utils.CloneYAMLNode(ref)
		if refCtx != nil {
			buildCtx = refCtx
		}
	}

	var clone lowBase.Schema
	if err := clone.Build(buildCtx, root, idx); err != nil {
		return nil
	}
	return v3Base.NewSchema(&clone)
}

// all keys need to be strings, anything else and we're going to have a bad time.
func changeKeys(depth int, node *yaml.Node) {
	if depth > 500 {
		return
	}
	if node.Tag == "!!timestamp" {
		node.Tag = "!!str"
	}
	for i, no := range node.Content {
		if i%2 != 0 {
			continue // keys only.
		}
		if node.Tag != "!!seq" && no.Tag != "!!str" {
			no.Tag = "!!str"
		}
		if len(no.Content) > 0 {
			depth++
			changeKeys(depth, no)
		}
	}
}

// deriveDirectionFromPath determines if an example is in request or response context.
// Uses ".responses." segment match to avoid false positives on schema names.
func deriveDirectionFromPath(path string) strict.Direction {
	// Match ".responses." as a path segment to avoid false positives
	// e.g., "$.paths./pets.get.responses.200.content..." matches
	// e.g., "$.components.schemas.MyResponses..." does NOT match
	if strings.Contains(path, ".responses.") {
		return strict.DirectionResponse
	}
	return strict.DirectionRequest
}

// needsNormalization checks if the value contains any map[interface{}]interface{} that needs conversion.
func needsNormalization(v any) bool {
	switch val := v.(type) {
	case map[interface{}]interface{}:
		return true
	case map[string]any:
		for _, v := range val {
			if needsNormalization(v) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range val {
			if needsNormalization(item) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// normalizeToStringMap converts map[interface{}]interface{} to map[string]any recursively.
// YAML decoding produces map[interface{}]interface{}, but strict validator requires map[string]any.
// Non-string keys are converted to strings via fmt.Sprintf to avoid silent data loss.
func normalizeToStringMap(v any) any {
	// Fast path: skip allocation if no normalization needed
	if !needsNormalization(v) {
		return v
	}
	return doNormalize(v)
}

func doNormalize(v any) any {
	switch val := v.(type) {
	case map[interface{}]interface{}:
		// Always need to convert interface{} keys to string keys
		result := make(map[string]any, len(val))
		for k, v := range val {
			// Convert any key type to string - don't silently drop non-string keys
			ks := fmt.Sprintf("%v", k)
			result[ks] = doNormalize(v)
		}
		return result
	case map[string]any:
		// Check if any child needs normalization before allocating
		childNeedsNorm := false
		for _, v := range val {
			if needsNormalization(v) {
				childNeedsNorm = true
				break
			}
		}
		if !childNeedsNorm {
			return val // Return original without allocation
		}
		result := make(map[string]any, len(val))
		for k, v := range val {
			result[k] = doNormalize(v)
		}
		return result
	case []any:
		// Check if any element needs normalization before allocating
		childNeedsNorm := false
		for _, item := range val {
			if needsNormalization(item) {
				childNeedsNorm = true
				break
			}
		}
		if !childNeedsNorm {
			return val // Return original without allocation
		}
		result := make([]any, len(val))
		for i, item := range val {
			result[i] = doNormalize(item)
		}
		return result
	default:
		return v
	}
}

// validateExampleStrict performs strict validation to detect undeclared properties.
func validateExampleStrict(
	schema *v3Base.Schema,
	example any,
	version float32,
	basePath string,
	direction strict.Direction,
) []strict.UndeclaredValue {
	if schema == nil {
		return nil
	}

	// Normalize YAML maps to map[string]any for strict validator
	normalized := normalizeToStringMap(example)

	validationOpts := config.NewValidationOptions(config.WithStrictMode())
	v := strict.NewValidator(validationOpts, version)
	result := v.Validate(strict.Input{
		Schema:    schema,
		Data:      normalized,
		Direction: direction,
		Options:   validationOpts,
		BasePath:  basePath,
		Version:   version,
	})

	if result != nil && !result.Valid {
		return result.UndeclaredValues
	}
	return nil
}

// formatUndeclaredMessage formats an error message for an undeclared property
func formatUndeclaredMessage(u strict.UndeclaredValue) string {
	message := fmt.Sprintf("example contains undeclared property '%s' at %s", u.Name, u.Path)
	if len(u.DeclaredProperties) > 0 {
		message += fmt.Sprintf(" (declared properties: %v)", u.DeclaredProperties)
	}
	return message
}

// isObjectExample checks if example data is an object (map) type
func isObjectExample(example any) bool {
	switch example.(type) {
	case map[string]any, map[interface{}]interface{}:
		return true
	default:
		return false
	}
}
