// Copyright 2020-2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// https://quobix.com/vacuum/ | https://pb33f.io
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/daveshanley/vacuum/motor/autofix/runtime"

	vacuumUtils "github.com/daveshanley/vacuum/utils"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/sourcegraph/conc"

	arazzo_context "github.com/daveshanley/vacuum/arazzo"
	asyncapi_context "github.com/daveshanley/vacuum/asyncapi"
	"github.com/daveshanley/vacuum/functions"
	openapi_functions "github.com/daveshanley/vacuum/functions/openapi"
	schemautil "github.com/daveshanley/vacuum/jsonschema"
	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/go-viper/mapstructure/v2"
	doctorModel "github.com/pb33f/doctor/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/libopenapi/index"
	"github.com/pb33f/libopenapi/utils"
)

// todo: move copy into virtual file system or some kind of map.
const CircularReferencesFix string = "Circular references are created by schemas that reference back to themselves somewhere " +
	"in the chain. The link could be very deep, or it could be super shallow. Sometimes it's hard to know what is looping " +
	"without resolving the references. This model is looping, Remove the looping link in the chain. This can also appear with missing or " +
	"references that cannot be located or resolved correctly."

type RuleLookupError struct {
	RuleId string
	Given  string
	Err    error
}

// ExecutionOptions configures one ruleset execution. Model preparation checks
// cancellation between synchronous phases; an active upstream build or caller
// handler must return before that phase can stop. Rule functions may finish
// after cancellation, but incomplete output is discarded. Auto-fix target and
// document edits remain private until the complete rule succeeds. Other objects
// exposed through RuleFunctionContext remain caller-owned and must not be mutated.
type ExecutionOptions struct {
	// Contract selects the rule contract; empty uses the loaded ruleset contract.
	Contract model.Contract
	// ReportFunctionErrors asks supporting functions to report runtime failures as
	// execution errors in addition to their legacy diagnostic output.
	ReportFunctionErrors bool

	// Evidence optionally collects bounded rule execution evidence. Do not share it between invocations.
	Evidence *ExecutionEvidence

	// Context is the base context for the complete motor invocation; nil uses context.Background.
	Context context.Context
	// RunTimeout sets a deadline when positive; earlier caller cancellation wins.
	// Preparation stops between phases, so this is not a hard preparation-time bound.
	RunTimeout time.Duration
	// MaxRuleConcurrency caps active motor rule workers. Zero uses 32; negative values are invalid.
	MaxRuleConcurrency int

	ResolveAllRefs       bool // Force resolved document/index selection for all rules
	NestedRefsDocContext bool // Resolve nested relative refs from the referenced document's path/index in resolved execution
}

// RuleSetExecution is an instruction set for executing a ruleset. It's a convenience structure to allow the signature
// of ApplyRulesToRuleSet to change, without a huge refactor. The ApplyRulesToRuleSet function only returns a single error also.
type RuleSetExecution struct {
	RuleSet                         *rulesets.RuleSet                // The RuleSet in which to apply
	SpecFileName                    string                           // The path of the specification file, used to correctly label location
	Spec                            []byte                           // The raw bytes of the OpenAPI specification.
	SpecInfo                        *datamodel.SpecInfo              // Pre-parsed spec-info.
	IndexUnresolved                 *index.SpecIndex                 // The unresolved index, even if a file is not an OpenAPI spec, it's still indexed.
	IndexResolved                   *index.SpecIndex                 // The resolved index, like the unresolved one, but with references resolved.
	CustomFunctions                 map[string]model.RuleFunction    // custom functions loaded from plugin.
	AutoFixFunctions                map[string]model.AutoFixFunction // auto-fix functions loaded from plugin.
	PanicFunction                   func(p any)                      // In case of emergency, do this thing here.
	SilenceLogs                     bool                             // Prevent any warnings about rules/rule-sets being printed.
	Base                            string                           // The base path or URL of the specification, used for resolving relative or remote paths.
	AllowLookup                     bool                             // Allow remote lookup of files or links
	Document                        libopenapi.Document              // a ready to render model.
	DrDocument                      *doctorModel.DrDocument          // a high level, more powerful model, powered by the doctorModel.
	Arazzo                          *arazzo_context.Context          // Arazzo context for this execution.
	AsyncAPI                        *asyncapi_context.Context        // AsyncAPI context, populated only for AsyncAPI execution.
	SkipDocumentCheck               bool                             // Skip the document check, useful for fragments and non openapi specs.
	Logger                          *slog.Logger                     // A custom logger.
	Timeout                         time.Duration                    // The timeout for each rule to run, prevents run-away rules, default is five seconds.
	NodeLookupTimeout               time.Duration                    // The timeout for each node yaml path lookup, prevents any endless loops, default is 500ms (https://github.com/daveshanley/vacuum/issues/502)
	BuildGraph                      bool                             // Build a graph of the document, powered by the doctorModel. (default is false)
	RenderChanges                   bool                             // Not used by vacuum, used by the openapi doctor (defaults to false).
	BuildDeepGraph                  bool                             // Build a deep graph of the document, all paths in the graph will be followed, no caching on schemas. (default is false). Required when using ignore files as an object can be referenced in multiple places.
	ExtractReferencesSequentially   bool                             // Extract references sequentially, defaults to false, can be slow.
	ExtractReferencesFromExtensions bool                             // Extract references from extension objects (x-), this may pull in all kinds of non-parsable files in.
	RepairIgnores                   model.IgnoredItems               // Ignore-file selections used by the explicit repair API.
	ApplyAutoFixes                  bool                             // Apply auto-fixes for rules that support it
	CanonicalDocument               *yaml.Node                       // The single source of truth for all modifications

	// https://pb33f.io/libopenapi/circular-references/#circular-reference-results
	IgnoreCircularArrayRef       bool // Ignore array circular references
	IgnoreCircularPolymorphicRef bool // Ignore polymorphic circular references

	// not generally used.
	StorageRoot string // The root path for storage, used for storing files upstream by the doctorModel. You probably don't need this.
	RolodexFS   fs.FS  // supply a custom local filesystem to be used by the rolodex, useful if you need fine grained control over local file references.

	// HTTP client configuration for TLS/certificate support
	HTTPClientConfig vacuumUtils.HTTPClientConfig // Configuration for custom HTTP client with certificate support

	// FetchConfig configures JavaScript fetch() requests in custom functions.
	// Threading chain: CLI flags → GetFetchConfig() → RuleSetExecution.FetchConfig →
	// ruleContext.fetchConfig → RuleFunctionContext.FetchConfig → NewFetchModuleFromConfig()
	FetchConfig *vacuumUtils.FetchConfig

	// Turbo mode and experimental optimization flags
	TurboMode            bool // Skip expensive rules and inline ignore checks
	SkipResolve          bool // Skip second-pass reference resolution
	SkipCircularCheck    bool // Skip circular reference result injection
	SkipSchemaErrors     bool // Skip schema build error injection
	SpecFormat           string
	CaptureRepairSources bool // Capture dependency bytes and exhaustive findings for reviewed fixes.
	ruleWaitGroup        sync.WaitGroup
	activeRuleWorkers    atomic.Int64
}

// RuleSetExecutionResult returns the results of running the ruleset against the supplied spec.
type RuleSetExecutionResult struct {
	// RepairIgnoresApplied prevents path-based ignores from being reapplied after edits move nodes.
	RepairIgnoresApplied bool

	// RepairWarnings explain declined candidate edits; baseline lint results remain valid.
	RepairWarnings []string

	RuleSetExecution *RuleSetExecution                // The execution struct that was used invoking the result.
	Results          []model.RuleFunctionResult       // The results of the execution.
	IgnoredResults   []model.RuleFunctionResult       // Results that were ignored due to inline ignore directives.
	FixedResults     []model.RuleFunctionResult       // Results that were automatically fixed.
	Index            *index.SpecIndex                 // The index that was created from the specification, used by the rules.
	SpecInfo         *datamodel.SpecInfo              // A reference to the SpecInfo object, used by all the rules.
	Errors           []error                          // Any errors that were returned.
	FilesProcessed   int                              // number of files extracted by the rolodex
	FileSize         int64                            // total filesize loaded by the rolodex
	DocumentConfig   *datamodel.DocumentConfiguration // Reusable document configuration, without the invocation-bound HTTP context.
	Arazzo           *arazzo_context.Context          // Arazzo context and validation coverage.
	AsyncAPI         *asyncapi_context.Context        // The AsyncAPI context created for AsyncAPI execution.
	ModifiedSpec     []byte                           // The spec with autofix changes applied (if any fixes were made).
	RepairSources    *runtime.Sources                 // Frozen Arazzo dependency bytes; valid until ReleaseOwnedResources.
	ownedDocument    libopenapi.Document
	unresolvedDoc    libopenapi.Document
	ownedIndex       *index.SpecIndex
	releaseOnce      sync.Once
	releaseClearAll  atomic.Bool
	releaseCleared   atomic.Bool
	releaseDone      chan struct{}
}

// HasTruncatedPaths reports whether result-path reconciliation limited resolved aliases.
func (r *RuleSetExecutionResult) HasTruncatedPaths() bool {
	if r == nil {
		return false
	}
	for i := range r.Results {
		if r.Results[i].PathsTruncated {
			return true
		}
	}
	return false
}

type ruleContext struct {
	exhaustiveRepairFindings bool
	contract                 model.Contract
	reportFunctionErrors     bool

	evidence    *RuleEvidence
	sampleLimit int

	rule               *model.Rule
	specNode           *yaml.Node
	specNodeUnresolved *yaml.Node
	builtinFunctions   functions.Functions
	ruleResults        *[]model.RuleFunctionResult
	ignoredResults     *[]model.RuleFunctionResult
	fixedResults       *[]model.RuleFunctionResult
	errors             *[]error
	index              *index.SpecIndex
	indexUnresolved    *index.SpecIndex
	specInfo           *datamodel.SpecInfo
	customFunctions    map[string]model.RuleFunction
	autoFixFunctions   map[string]model.AutoFixFunction
	panicFunc          func(p any)
	silenceLogs        bool
	document           libopenapi.Document
	drDocument         *doctorModel.DrDocument
	arazzo             *arazzo_context.Context
	asyncAPI           *asyncapi_context.Context
	skipDocumentCheck  bool
	logger             *slog.Logger
	nodeLookupTimeout  time.Duration
	ruleTimeout        time.Duration
	applyAutoFixes     bool
	resolvedExecution  bool
	fetchConfig        *vacuumUtils.FetchConfig
	turboMode          bool
	hasInlineIgnores   bool
	ignoreIndex        *inlineIgnoreIndex
	sourceIgnores      map[string]sourceInlineIgnore
	schemaPathCache    *sync.Map
	messageUpdates     *sync.Map
	ruleJSONPathCache  *sync.Map
	expandedAliases    map[string][]string // all aliases resolved for this spec's format; nil when no aliases
	runGuard           *ruleRunGuard
	executionContext   context.Context
	unfinished         *bool // set by contextEnded; read once the rule's worker is done
	autoFixGate        chan struct{}
	autoFixState       *runtime.State
}

// contextEnded reports whether the rule's context is over. A rule that sees this
// stops where it is, so it is also marked unfinished: whatever it has collected is
// partial and must not be reported as the rule's result.
func (ctx ruleContext) contextEnded() bool {
	if ctx.executionContext == nil || ctx.executionContext.Err() == nil {
		return false
	}
	if ctx.unfinished != nil {
		*ctx.unfinished = true
	}
	return true
}

func (e *RuleLookupError) Error() string {
	if e == nil {
		return "rule lookup failed"
	}

	var message string
	switch {
	case e.RuleId != "" && e.Given != "":
		message = fmt.Sprintf("rule %s lookup failed for given %s", e.RuleId, e.Given)
	case e.RuleId != "":
		message = fmt.Sprintf("rule %s lookup failed", e.RuleId)
	case e.Given != "":
		message = fmt.Sprintf("rule lookup failed for given %s", e.Given)
	default:
		message = "rule lookup failed"
	}
	if e.Err != nil {
		return message + ": " + e.Err.Error()
	}
	return message
}

func (e *RuleLookupError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// buildLocationString efficiently builds a location string in format "line:column"
// This replaces fmt.Sprintf("%d:%d", line, column) which was a performance bottleneck
func buildLocationString(line, column int) string {
	// Pre-allocate with reasonable capacity for most line numbers
	var builder strings.Builder
	builder.Grow(12) // Should handle most line:column combinations efficiently
	builder.WriteString(strconv.Itoa(line))
	builder.WriteByte(':')
	builder.WriteString(strconv.Itoa(column))
	return builder.String()
}

// CloneDocumentConfiguration copies configuration values that can be changed by a run.
func CloneDocumentConfiguration(config *datamodel.DocumentConfiguration) *datamodel.DocumentConfiguration {
	if config == nil {
		return datamodel.NewDocumentConfiguration()
	}

	clone := *config
	if config.BaseURL != nil {
		baseURL := *config.BaseURL
		clone.BaseURL = &baseURL
	}
	if config.FileFilter != nil {
		clone.FileFilter = append([]string(nil), config.FileFilter...)
	}
	return &clone
}

func syncIndexConfigFromDocumentConfig(indexConfig *index.SpecIndexConfig, docConfig *datamodel.DocumentConfiguration) {
	if indexConfig == nil || docConfig == nil {
		return
	}

	indexConfig.BaseURL = docConfig.BaseURL
	indexConfig.BasePath = docConfig.BasePath
	indexConfig.SpecFilePath = docConfig.SpecFilePath
	indexConfig.AllowFileLookup = docConfig.AllowFileReferences
	indexConfig.AllowRemoteLookup = docConfig.AllowRemoteReferences
	indexConfig.AvoidBuildIndex = docConfig.AvoidIndexBuild
	indexConfig.SkipDocumentCheck = docConfig.BypassDocumentCheck
	indexConfig.IgnorePolymorphicCircularReferences = docConfig.IgnorePolymorphicCircularReferences
	indexConfig.IgnoreArrayCircularReferences = docConfig.IgnoreArrayCircularReferences
	if docConfig.Logger != nil {
		indexConfig.Logger = docConfig.Logger
	}
	indexConfig.ExtractRefsSequentially = docConfig.ExtractRefsSequentially
	indexConfig.ExcludeExtensionRefs = docConfig.ExcludeExtensionRefs
	indexConfig.UseSchemaQuickHash = docConfig.UseSchemaQuickHash
	indexConfig.AllowUnknownExtensionContentDetection = docConfig.AllowUnknownExtensionContentDetection
	indexConfig.TransformSiblingRefs = docConfig.TransformSiblingRefs
	indexConfig.MergeReferencedProperties = docConfig.MergeReferencedProperties
	indexConfig.ResolveNestedRefsWithDocumentContext = docConfig.ResolveNestedRefsWithDocumentContext
	indexConfig.PropertyMergeStrategy = docConfig.PropertyMergeStrategy
	indexConfig.SkipExternalRefResolution = docConfig.SkipExternalRefResolution
}

type ownedResultResources struct {
	resolvedDocument   libopenapi.Document
	unresolvedDocument libopenapi.Document
	resolvedIndex      *index.SpecIndex
}

func (r *ownedResultResources) release() {
	if r.resolvedIndex != nil {
		r.resolvedIndex.Release()
		r.resolvedIndex = nil
	}
	if r.resolvedDocument != nil {
		r.resolvedDocument.Release()
		r.resolvedDocument = nil
	}
	if r.unresolvedDocument != nil {
		r.unresolvedDocument.Release()
		r.unresolvedDocument = nil
	}
}

func (r *ownedResultResources) transfer(result *RuleSetExecutionResult) {
	result.ownedDocument = r.resolvedDocument
	result.unresolvedDoc = r.unresolvedDocument
	result.ownedIndex = r.resolvedIndex
	r.resolvedDocument = nil
	r.unresolvedDocument = nil
	r.resolvedIndex = nil
}

func (r *RuleSetExecutionResult) release(clearCaches bool) {
	if r == nil {
		return
	}

	if clearCaches {
		r.releaseClearAll.Store(true)
	}
	startedRelease := false
	r.releaseOnce.Do(func() {
		startedRelease = true
		r.releaseDone = make(chan struct{})
		execution := r.RuleSetExecution
		ownedResources := ownedResultResources{
			resolvedDocument:   r.ownedDocument,
			unresolvedDocument: r.unresolvedDoc,
			resolvedIndex:      r.ownedIndex,
		}
		r.RuleSetExecution = nil
		r.Results = nil
		r.IgnoredResults = nil
		r.FixedResults = nil
		r.Index = nil
		r.SpecInfo = nil
		r.Errors = nil
		r.DocumentConfig = nil
		r.ModifiedSpec = nil
		r.AsyncAPI = nil
		r.Arazzo = nil
		r.RepairSources = nil
		r.ownedDocument = nil
		r.unresolvedDoc = nil
		r.ownedIndex = nil

		finishRelease := func() {
			if execution != nil {
				execution.ruleWaitGroup.Wait()
			}
			ownedResources.release()

			if execution != nil && execution.DrDocument != nil {
				execution.DrDocument.Release()
				execution.DrDocument = nil
			}

			if execution != nil {
				if execution.IndexUnresolved != nil && execution.CanonicalDocument == execution.IndexUnresolved.GetRootNode() {
					execution.CanonicalDocument = nil
				}
				execution.IndexResolved = nil
				execution.IndexUnresolved = nil
			}

			close(r.releaseDone)
			r.clearCachesIfRequested()
		}

		if execution != nil && execution.activeRuleWorkers.Load() > 0 {
			go finishRelease()
			return
		}
		finishRelease()
	})

	if !startedRelease && clearCaches {
		select {
		case <-r.releaseDone:
			r.clearCachesIfRequested()
		default:
		}
	}
}

func (r *RuleSetExecutionResult) clearCachesIfRequested() {
	if r.releaseClearAll.Load() && r.releaseCleared.CompareAndSwap(false, true) {
		libopenapi.ClearAllCaches()
	}
}

// ReleaseOwnedResources frees result-owned documents, indexes and other
// retained execution resources without resetting libopenapi's process-wide
// caches. Caller-supplied documents are never released by vacuum. If a timed-out
// rule is still running, cleanup continues in the background after it exits.
func (r *RuleSetExecutionResult) ReleaseOwnedResources() {
	r.release(false)
}

// Release frees memory-heavy resources retained by the result once the caller is
// finished inspecting it. This includes vacuum-owned documents, the doctor
// document, indexes, and libopenapi's process-wide caches. If a timed-out rule
// is still running, cleanup continues in the background after it exits.
//
// The cache reset is global, not scoped to this result. Calling Release can
// affect other concurrent linting or document-processing routines running in the
// same process. Prefer ReleaseOwnedResources for long-lived or concurrent
// workflows. Resource destruction and cache reset are deferred when a detached
// rule is still running. Caller-supplied documents are never released by vacuum.
func (r *RuleSetExecutionResult) Release() {
	r.release(true)
}

// forEachRuleAction visits every supported representation of Rule.Then. It
// returns true when the visitor stops traversal early.
func forEachRuleAction(rule *model.Rule, visit func(model.RuleAction) bool) bool {
	if rule == nil || rule.Then == nil {
		return false
	}
	return forEachRuleActionValue(rule.Then, visit)
}

func forEachRuleActionValue(value interface{}, visit func(model.RuleAction) bool) bool {
	switch action := value.(type) {
	case model.RuleAction:
		return visit(action)
	case *model.RuleAction:
		return action != nil && visit(*action)
	case []model.RuleAction:
		for i := range action {
			if visit(action[i]) {
				return true
			}
		}
	case []*model.RuleAction:
		for _, item := range action {
			if item != nil && visit(*item) {
				return true
			}
		}
	case []interface{}:
		for _, item := range action {
			if forEachRuleActionValue(item, visit) {
				return true
			}
		}
	default:
		// Match runRule's decoding contract for library-supplied map and slice
		// types, including YAML maps with interface keys.
		var decoded model.RuleAction
		if err := mapstructure.Decode(value, &decoded); err == nil {
			return visit(decoded)
		}
		var decodedActions []model.RuleAction
		if err := mapstructure.Decode(value, &decodedActions); err == nil {
			for _, decoded := range decodedActions {
				if visit(decoded) {
					return true
				}
			}
		}

	}
	return false
}

// ruleUsesFunction checks whether a rule's Then field references the given function name.
func ruleUsesFunction(rule *model.Rule, funcName string) bool {
	return forEachRuleAction(rule, func(action model.RuleAction) bool {
		return action.Function == funcName
	})
}

// ApplyRulesToRuleSet is a replacement for ApplyRules. This function was created before trying to use
// vacuum as an API. The signature is not sufficient, but is embedded everywhere. This new method
// uses a message structure, to allow the signature to grow, without breaking anything.
func ApplyRulesToRuleSet(execution *RuleSetExecution) *RuleSetExecutionResult {
	return ApplyRulesToRuleSetWithOptions(execution, nil)
}

// ApplyRulesToRuleSetWithOptions applies a ruleset with explicit execution options.
func ApplyRulesToRuleSetWithOptions(execution *RuleSetExecution, executionOptions *ExecutionOptions) *RuleSetExecutionResult {
	control, controlErr := newExecutionControl(executionOptions)
	if controlErr != nil {
		return &RuleSetExecutionResult{RuleSetExecution: execution, Errors: []error{controlErr}}
	}
	defer control.Close()

	if execution == nil {
		return executionErrorResult(nil, control, errors.New("ruleset execution cannot be nil"))
	}
	if controlErr := control.Err(); controlErr != nil {
		return executionErrorResult(execution, control)
	}
	if err := execution.RuleSet.LoadError(); err != nil {
		return executionErrorResult(execution, control, err)
	}

	opts := ExecutionOptions{}
	if executionOptions != nil {
		opts = *executionOptions
	}
	if opts.Contract == model.NativeContract && execution.RuleSet != nil {
		opts.Contract = execution.RuleSet.Contract
	}
	var openLintSource *datamodel.SpecInfo
	var parserResults []model.RuleFunctionResult
	if opts.Contract == model.OpenLintV1Draft {
		copyExecution := copyExecutionConfig(execution)
		copyExecution.SkipDocumentCheck = true
		execution = copyExecution
		opts.ReportFunctionErrors = true
		control.reportFunctionErrors = true
		var valid bool
		openLintSource, parserResults, valid = parseOpenLintDocument(execution.Spec)
		if !valid {
			return &RuleSetExecutionResult{RuleSetExecution: execution, SpecInfo: openLintSource, Results: parserResults}
		}
		var declared []string
		var matches map[string]bool
		prepared, err := execution.RuleSet.ForOpenLintDocument(control.Context(), execution.SpecFileName, func(formats []string) map[string]bool {
			declared = formats
			matches = detectOpenLintFormats(openLintSource.RootNode, formats)
			return matches
		})
		if err != nil {
			return executionErrorResult(execution, control, &RuleExecutionError{Kind: RuleErrorConfiguration, Err: err})
		}
		execution.RuleSet = prepared
		execution.SpecInfo = openLintSource
		parserResults = append(parserResults, openLintParserDiagnostics(openLintSource.RootNode, prepared)...)
		anyFormat := false
		for _, matches := range matches {
			anyFormat = anyFormat || matches
		}
		if len(declared) > 0 && !anyFormat {
			parserResults = append(parserResults, openLintDiagnostic("unrecognized-format", "warn", "Document does not match the declared formats", "$", nil))
		}
	}
	if execution.RuleSet != nil && execution.RuleSet.Executable != nil {
		bound, closeScope, err := bindExecutableRuleset(execution, control)
		if err != nil {
			return executionErrorResult(execution, control, err)
		}
		defer closeScope()
		execution = bound
		opts.ReportFunctionErrors = true
		control.reportFunctionErrors = true
		if errs := ValidateRuleSet(execution.RuleSet, execution.CustomFunctions); len(errs) > 0 {
			return executionErrorResult(execution, control, errs...)
		}
	}
	if opts.Contract == model.OpenLintV1Draft {
		if errs := ValidateRuleSet(execution.RuleSet, execution.CustomFunctions); len(errs) > 0 {
			return executionErrorResult(execution, control, errs...)
		}
	}
	now := time.Now()
	builtinFunctions := functions.MapBuiltinFunctions()
	if errs := validateRuleFunctions(execution.RuleSet, builtinFunctions, execution.CustomFunctions); len(errs) > 0 {
		return &RuleSetExecutionResult{RuleSetExecution: execution, Errors: errs}
	}
	ruleResults := parserResults
	var ignoredResults []model.RuleFunctionResult
	var fixedResults []model.RuleFunctionResult

	if opts.Contract != model.OpenLintV1Draft {
		if arazzoResult, handled := applyArazzoRulesToRuleSet(execution, &opts, builtinFunctions, control); handled {
			return arazzoResult
		}
		if asyncResult, handled := applyAsyncAPIRulesToRuleSet(execution, &opts, builtinFunctions, control); handled {
			return asyncResult
		}
	}
	if controlErr := control.Err(); controlErr != nil {
		return executionErrorResult(execution, control)
	}

	// create new configurations
	indexConfig := index.CreateClosedAPIIndexConfig()
	indexConfig.ExcludeExtensionRefs = true // disable references in extensions being extracted by default
	indexConfig.SpecFilePath = execution.SpecFileName
	indexConfigUnresolved := index.CreateClosedAPIIndexConfig()
	indexConfigUnresolved.SpecFilePath = execution.SpecFileName

	// avoid building the index, we don't need it to run yet.
	indexConfig.AvoidBuildIndex = true

	docConfigResolved := datamodel.NewDocumentConfiguration()
	docConfigResolved.SpecFilePath = execution.SpecFileName
	docConfigResolved.LocalFS = execution.RolodexFS
	docConfigResolved.RemoteFS = execution.RolodexFS
	// Returned configuration remains reusable after this invocation is cancelled.
	// Only the internal model builders use the invocation-bound HTTP handler.
	reusableRemoteURLHandler := docConfigResolved.RemoteURLHandler
	documentConfigForReuse := func() *datamodel.DocumentConfiguration {
		config := *docConfigResolved
		config.RemoteURLHandler = reusableRemoteURLHandler
		return &config
	}

	if execution.IgnoreCircularArrayRef {
		docConfigResolved.IgnoreArrayCircularReferences = true
	}

	if execution.IgnoreCircularPolymorphicRef {
		docConfigResolved.IgnorePolymorphicCircularReferences = true
	}
	if !execution.ExtractReferencesFromExtensions {
		indexConfig.ExcludeExtensionRefs = true
		docConfigResolved.ExcludeExtensionRefs = true
	}

	// add new pretty logger.
	if execution.Logger == nil {
		var logger *slog.Logger
		if execution.SilenceLogs {
			// logger that goes to no-where
			logger = slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{
				Level: slog.LevelError,
			}))
		} else {
			// use simple logger that discards output for internal motor operations
			logger = slog.New(slog.NewTextHandler(io.Discard, nil))
		}
		docConfigResolved.Logger = logger
		indexConfig.Logger = logger

	} else {
		docConfigResolved.Logger = execution.Logger
		indexConfig.Logger = execution.Logger
	}

	indexConfig.Logger.Debug("applying rules to rule set")

	// Configure custom HTTP client if TLS/certificate options are provided
	httpClient, httpErr := vacuumUtils.CreateHTTPClientIfNeeded(execution.HTTPClientConfig)
	if httpErr != nil {
		return executionErrorResult(
			execution,
			control,
			fmt.Errorf("failed to create custom HTTP client: %w", httpErr),
		)
	}

	// Set the custom RemoteURLHandler for libopenapi
	docConfigResolved.RemoteURLHandler = vacuumUtils.CreateRemoteURLHandlerWithContext(control.Context(), httpClient)
	reusableRemoteURLHandler = vacuumUtils.CreateRemoteURLHandler(httpClient)
	if execution.RolodexFS != nil {
		docConfigResolved.RemoteURLHandler = RemoteFSHandler(control.Context(), execution.RolodexFS)
		reusableRemoteURLHandler = RemoteFSHandler(context.Background(), execution.RolodexFS)
	}

	if execution.Base != "" {

		// check if this is a URL or not
		if strings.HasPrefix(execution.Base, "http") {

			if !strings.HasSuffix(execution.Base, "/") {
				execution.Base = execution.Base + "/"
			}
			u, _ := url.Parse(execution.Base)
			indexConfig.BaseURL = u
			indexConfig.BasePath = ""
			indexConfigUnresolved.BaseURL = u
			indexConfigUnresolved.BasePath = ""
			docConfigResolved.BaseURL = u
			docConfigResolved.BasePath = ""
			indexConfig.AllowRemoteLookup = true
			indexConfigUnresolved.AllowRemoteLookup = true

		} else {
			indexConfig.AllowFileLookup = true
			indexConfig.BasePath = execution.Base
			indexConfigUnresolved.AllowFileLookup = true
			indexConfigUnresolved.BasePath = execution.Base
			docConfigResolved.BasePath = execution.Base
		}
	}

	if execution.AllowLookup {
		if indexConfig.BasePath == "" && indexConfig.BaseURL == nil {
			// Use the directory of the spec file as the base path if available
			// This ensures relative references in the spec work correctly
			if execution.SpecFileName != "" {
				specDir := filepath.Dir(execution.SpecFileName)
				if specDir != "" && specDir != "." {
					indexConfig.BasePath = specDir
					docConfigResolved.BasePath = specDir
					indexConfigUnresolved.BasePath = specDir
				} else {
					indexConfig.BasePath = "."
					docConfigResolved.BasePath = "."
				}
			} else {
				indexConfig.BasePath = "."
				docConfigResolved.BasePath = "."
			}
		}
		indexConfig.AllowFileLookup = true
		indexConfigUnresolved.AllowFileLookup = true
		indexConfig.AllowRemoteLookup = true
		indexConfigUnresolved.AllowRemoteLookup = true
		docConfigResolved.AllowRemoteReferences = true
		docConfigResolved.AllowFileReferences = true
	}

	if execution.ExtractReferencesSequentially {
		docConfigResolved.ExtractRefsSequentially = true
	}

	if execution.SkipDocumentCheck {
		docConfigResolved.BypassDocumentCheck = true
	}

	// Skip JSON conversion in turbo mode unless an active rule needs it.
	// The only built-in consumer is oasDocumentSchema (used by oas2-schema/oas3-schema rules).
	// Turbo normally strips those by ID, but a custom ruleset could re-add the function
	// under a different rule ID.
	if execution.TurboMode {
		needsJSON := false
		if execution.RuleSet != nil {
			for _, rule := range execution.RuleSet.Rules {
				if ruleUsesFunction(rule, "oasDocumentSchema") {
					needsJSON = true
					break
				}
			}
		}
		if !needsJSON {
			docConfigResolved.SkipJSONConversion = true
		}
	}

	docConfigResolved.ResolveNestedRefsWithDocumentContext = opts.NestedRefsDocContext
	docConfigUnresolved := *docConfigResolved
	docConfigUnresolved.ResolveNestedRefsWithDocumentContext = false
	indexConfig.ResolveNestedRefsWithDocumentContext = docConfigResolved.ResolveNestedRefsWithDocumentContext
	indexConfig.IgnoreArrayCircularReferences = docConfigResolved.IgnoreArrayCircularReferences
	indexConfig.IgnorePolymorphicCircularReferences = docConfigResolved.IgnorePolymorphicCircularReferences
	indexConfigUnresolved.ResolveNestedRefsWithDocumentContext = false

	docResolved := execution.Document
	var docUnresolved libopenapi.Document
	ownedResources := &ownedResultResources{}
	resourcesTransferred := false
	defer func() {
		if !resourcesTransferred {
			cleanup := func() {
				execution.ruleWaitGroup.Wait()
				ownedResources.release()
			}
			if execution.activeRuleWorkers.Load() > 0 {
				go cleanup()
				return
			}
			cleanup()
			return
		}
		ownedResources.release()
	}()

	// If no docResolved is supplied (default) then create a new one.
	// otherwise update the configuration with the supplied document.
	// and build it.

	indexConfig.Logger.Debug("building documents")
	nowDocs := time.Now()

	var specInfo *datamodel.SpecInfo
	var specInfoUnresolved *datamodel.SpecInfo
	// V3 models built while the other document was still parsing; see prebuildV3Model.
	var resolvedV3, unresolvedV3 prebuiltV3Model
	if openLintSource != nil {
		specInfoUnresolved = openLintSource
		// Resolution mutates nodes, so keep an independent graph. Clone the
		// parsed tree instead of decoding the same bytes and strings twice.
		resolvedInfo := *openLintSource
		resolvedInfo.RootNode = utils.CloneYAMLNode(openLintSource.RootNode)
		specInfo = &resolvedInfo
		indexConfig.SpecInfo = specInfo
		indexConfigUnresolved.SpecInfo = specInfoUnresolved
	} else if docResolved == nil {
		var resolvedErr error
		var unresolvedErr error
		var builtResolvedDoc libopenapi.Document
		var builtUnresolvedDoc libopenapi.Document

		// Building a model reads referenced files. A supplied RolodexFS is shared by both documents and may not be
		// safe for concurrent use, so with one the models are built one after the other, as before.
		prebuild := execution.RolodexFS == nil

		dc := docConfigUnresolved
		dc.SkipCircularReferenceCheck = false
		if dc.BaseURL != nil {
			// Building a model trims the base URL's path in place, and both documents build at the same time, so
			// the unresolved document gets its own copy, made before either build starts.
			baseURL := *dc.BaseURL
			dc.BaseURL = &baseURL
		}

		wg := conc.WaitGroup{}

		wg.Go(func() {
			builtResolvedDoc, resolvedErr = libopenapi.NewDocumentWithConfiguration(execution.Spec, docConfigResolved)
			if resolvedErr == nil && prebuild {
				resolvedV3 = prebuildV3Model(builtResolvedDoc, execution.SpecFormat, control)
			}
		})

		wg.Go(func() {
			builtUnresolvedDoc, unresolvedErr = libopenapi.NewDocumentWithConfiguration(execution.Spec, &dc)
			if unresolvedErr != nil {
				return
			}
			if info := builtUnresolvedDoc.GetSpecInfo(); control.Err() == nil && prepareDocumentSchema(execution, opts, info) {
				// The document schema rule reads the unresolved document's JSON view. Build it while the models
				// build; wg.Wait below joins it, so the document is never released while it is read.
				wg.Go(func() { prepareDocumentSchemaValidation(info) })
			}
			if prebuild {
				unresolvedV3 = prebuildV3Model(builtUnresolvedDoc, execution.SpecFormat, control)
			}
		})
		wg.Wait()

		ownedResources.resolvedDocument = builtResolvedDoc
		ownedResources.unresolvedDocument = builtUnresolvedDoc

		if resolvedErr != nil || unresolvedErr != nil {
			// Done here, we can't do anything else.
			return executionErrorResult(execution, control, errors.Join(resolvedErr, unresolvedErr))
		}

		docResolved = builtResolvedDoc
		docUnresolved = builtUnresolvedDoc
		specInfo = docResolved.GetSpecInfo()
		specInfoUnresolved = docUnresolved.GetSpecInfo()
		applySpecFormatOverride(specInfo, specInfoUnresolved, execution.SpecFormat)
		indexConfig.SpecInfo = specInfo

	} else {

		suppliedDocConfig := CloneDocumentConfiguration(docResolved.GetConfiguration())
		docConfigResolved = CloneDocumentConfiguration(suppliedDocConfig)
		reusableRemoteURLHandler = docConfigResolved.RemoteURLHandler
		docConfigResolved.ResolveNestedRefsWithDocumentContext = suppliedDocConfig.ResolveNestedRefsWithDocumentContext || opts.NestedRefsDocContext
		docConfigUnresolved = *CloneDocumentConfiguration(suppliedDocConfig)
		docConfigUnresolved.ResolveNestedRefsWithDocumentContext = false
		if docConfigResolved.Logger == nil {
			docConfigResolved.Logger = indexConfig.Logger
		}
		if docConfigUnresolved.Logger == nil {
			docConfigUnresolved.Logger = docConfigResolved.Logger
		}

		specBytes := *docResolved.GetSpecInfo().SpecBytes
		if opts.NestedRefsDocContext && !suppliedDocConfig.ResolveNestedRefsWithDocumentContext {
			rebuiltResolvedDoc, rErr := libopenapi.NewDocumentWithConfiguration(specBytes, docConfigResolved)
			if rErr != nil {
				return executionErrorResult(execution, control, rErr)
			}
			docResolved = rebuiltResolvedDoc
			ownedResources.resolvedDocument = rebuiltResolvedDoc
		}

		unresolvedDoc, uErr := libopenapi.NewDocumentWithConfiguration(specBytes, &docConfigUnresolved)
		if uErr != nil {
			// Done here, we can't do anything else.
			return executionErrorResult(execution, control, uErr)
		}
		docUnresolved = unresolvedDoc
		ownedResources.unresolvedDocument = unresolvedDoc

		specInfo = docResolved.GetSpecInfo()
		specInfoUnresolved = docUnresolved.GetSpecInfo()
		applySpecFormatOverride(specInfo, specInfoUnresolved, execution.SpecFormat)

		syncIndexConfigFromDocumentConfig(indexConfig, docConfigResolved)
		indexConfig.SpecInfo = specInfo
		syncIndexConfigFromDocumentConfig(indexConfigUnresolved, &docConfigUnresolved)
		indexConfigUnresolved.SpecInfo = specInfoUnresolved
	}

	if controlErr := control.Err(); controlErr != nil {
		result := &RuleSetExecutionResult{
			RuleSetExecution: execution,
			SpecInfo:         specInfo,
			DocumentConfig:   documentConfigForReuse(),
			Errors:           []error{controlErr},
		}
		ownedResources.transfer(result)
		return result
	}

	timeTaken := time.Since(nowDocs).Milliseconds()
	indexConfig.Logger.Debug("building docs completed", "ms", timeTaken)

	// build model
	var resolvedModelErrors error
	var indexResolved *index.SpecIndex
	var indexUnresolved *index.SpecIndex

	version := ""
	if docResolved != nil {
		version = docResolved.GetVersion()
	}
	if IsJSONSchemaFormat(execution.SpecFormat) || opts.Contract == model.OpenLintV1Draft {
		version = ""
	}

	// When skip-check is enabled, the document version might not be detected
	// but we still need to know if it's OAS2 or OAS3 for rule filtering
	if version == "" && execution.SkipDocumentCheck && specInfo != nil && !IsJSONSchemaFormat(execution.SpecFormat) && opts.Contract != model.OpenLintV1Draft {
		// Try to detect the version from the spec directly
		if specInfo.SpecType != "" {
			if strings.HasPrefix(strings.ToLower(specInfo.SpecType), "swagger") {
				version = "2.0"
				specInfo.SpecFormat = model.OAS2
				if specInfoUnresolved != nil {
					specInfoUnresolved.SpecFormat = model.OAS2
				}
			} else if strings.HasPrefix(strings.ToLower(specInfo.SpecType), "openapi") {
				// Try to get more specific version from SpecVersion field
				if specInfo.Version != "" {
					version = specInfo.Version
					if strings.HasPrefix(specInfo.Version, "3.2") {
						// Note: OAS 3.2 is set in specInfo when skip-check is NOT used,
						// but libopenapi's BuildV3Model doesn't handle OAS32 yet, so we
						// temporarily map it to OAS3 for model building while preserving
						// the actual format for rule filtering
						specInfo.SpecFormat = model.OAS32
						if specInfoUnresolved != nil {
							specInfoUnresolved.SpecFormat = model.OAS32
						}
					} else if strings.HasPrefix(specInfo.Version, "3.1") {
						specInfo.SpecFormat = model.OAS31
						if specInfoUnresolved != nil {
							specInfoUnresolved.SpecFormat = model.OAS31
						}
					} else {
						specInfo.SpecFormat = model.OAS3
						if specInfoUnresolved != nil {
							specInfoUnresolved.SpecFormat = model.OAS3
						}
					}
				} else {
					// Default to OAS3 if we know it's OpenAPI but not the specific version
					version = "3.0"
					specInfo.SpecFormat = model.OAS3
					if specInfoUnresolved != nil {
						specInfoUnresolved.SpecFormat = model.OAS3
					}
				}
			}
		}
	}

	var resolvingErrors []*index.ResolvingError
	var circularReferences []*index.CircularReferenceResult

	var rolodexResolved, rolodexUnresolved *index.Rolodex
	var specNodeResolved *yaml.Node
	prepareIndexes := func() {
		if rolodexResolved != nil {
			indexResolved = rolodexResolved.GetRootIndex()
		}
		if rolodexUnresolved != nil {
			indexUnresolved = rolodexUnresolved.GetRootIndex()
		}
		if version == "" || ownedResources.resolvedDocument != nil {
			ownedResources.resolvedIndex = indexResolved
		}
		execution.IndexResolved = indexResolved
		execution.IndexUnresolved = indexUnresolved
	}
	preparedResult := func(errs []error) *RuleSetExecutionResult {
		prepareIndexes()
		filesProcessed, fileSize := rolodexMetrics(rolodexResolved)
		result := &RuleSetExecutionResult{
			RuleSetExecution: execution,
			Index:            indexResolved,
			SpecInfo:         specInfo,
			FilesProcessed:   filesProcessed,
			FileSize:         fileSize,
			DocumentConfig:   documentConfigForReuse(),
			Errors:           appendContextErrorToErrors(errs, control.Err()),
		}
		ownedResources.transfer(result)
		resourcesTransferred = true
		return result
	}
	cancelledPreparation := func() *RuleSetExecutionResult {
		if control.Err() == nil {
			return nil
		}
		return preparedResult(nil)
	}

	indexConfig.Logger.Debug("building document models")
	nowModel := time.Now()

	var v3DocumentModel *v3.Document
	//var v2DocumentModel *v2.Swagger

	var drDocument *doctorModel.DrDocument

	if version != "" {
		switch version[0] {
		case '2':
			_, resolvedModelErrors = docResolved.BuildV2Model()
			rolodexResolved = docResolved.GetRolodex()
			if cancelled := cancelledPreparation(); cancelled != nil {
				return cancelled
			}

			docUnresolved.BuildV2Model()
			rolodexUnresolved = docUnresolved.GetRolodex()
			if cancelled := cancelledPreparation(); cancelled != nil {
				return cancelled
			}

			if rolodexUnresolved != nil && rolodexUnresolved.GetRootIndex() != nil {
				indexUnresolved = rolodexUnresolved.GetRootIndex()
				execution.CanonicalDocument = rolodexUnresolved.GetRootIndex().GetRootNode()
			}
			if rolodexResolved != nil {
				indexResolved = rolodexResolved.GetRootIndex()
				if !execution.SkipResolve && control.Err() == nil {
					rolodexResolved.Resolve()
				}
				if rolodexResolved.GetRootIndex() != nil {
					specNodeResolved = rolodexResolved.GetRootIndex().GetRootNode()
					resolvingErrors = rolodexResolved.GetRootIndex().GetResolver().GetResolvingErrors()
				}
				circularReferences = rolodexResolved.GetSafeCircularReferences()
			}

		case '3':

			now = time.Now()
			var mod *libopenapi.DocumentModel[v3.Document]

			took := resolvedV3.took
			if resolvedV3.built {
				resolvedModelErrors = resolvedV3.errs
			} else {
				_, resolvedModelErrors = docResolved.BuildV3Model()
				took = time.Since(now)
			}

			rolodexResolved = docResolved.GetRolodex()
			if cancelled := cancelledPreparation(); cancelled != nil {
				return cancelled
			}

			indexConfig.Logger.Debug("built resolved model", "ms", took.Milliseconds(), "prebuilt", resolvedV3.built)

			now = time.Now()
			var errs error
			took = unresolvedV3.took
			if unresolvedV3.built {
				mod, errs = unresolvedV3.model, unresolvedV3.errs
			} else {
				mod, errs = docUnresolved.BuildV3Model()
				took = time.Since(now)
			}
			if mod != nil {
				v3DocumentModel = &mod.Model
			} else {
				if execution.Logger != nil {
					execution.Logger.Error("unable to build unresolved model", "errors", errs)
				}
			}
			rolodexUnresolved = docUnresolved.GetRolodex()
			if cancelled := cancelledPreparation(); cancelled != nil {
				return cancelled
			}

			indexConfig.Logger.Debug("built unresolved model", "ms", took.Milliseconds(), "prebuilt", unresolvedV3.built)

			if rolodexResolved != nil {
				indexResolved = rolodexResolved.GetRootIndex()
			}
			if rolodexUnresolved != nil {
				indexUnresolved = rolodexUnresolved.GetRootIndex()
			}

			wg := conc.WaitGroup{}
			wg.Go(func() {
				if v3DocumentModel != nil && control.Err() == nil {
					var drDoc *doctorModel.DrDocument
					if execution.StorageRoot != "" {
						mod.Model.GoLow().StorageRoot = execution.StorageRoot
					}

					buildGraph := false
					useCache := true
					if execution.BuildGraph {
						buildGraph = true
					}
					if execution.BuildDeepGraph {
						useCache = false
					}
					// The deep graph is concurrent unless the walk is synchronous, and
					// ignore-file matching needs a stable path.
					drDoc = doctorModel.NewDrDocumentWithConfig(mod, &doctorModel.DrConfig{
						BuildGraph:         buildGraph,
						UseSchemaCache:     useCache,
						RenderChanges:      execution.RenderChanges,
						DeterministicPaths: true,
						SyncWalk:           execution.BuildDeepGraph,
					})

					execution.DrDocument = drDoc
					drDocument = drDoc
				}
			})
			wg.Go(func() {
				if !execution.SkipResolve && rolodexResolved != nil && control.Err() == nil {
					// we only resolve one.
					resolvedTime := time.Now()
					rolodexResolved.Resolve()
					resolvedTaken := time.Since(resolvedTime).Milliseconds()
					indexConfig.Logger.Debug("resolved model", "ms", resolvedTaken)
				}
			})
			wg.Wait()

			if rolodexUnresolved != nil && rolodexUnresolved.GetRootIndex() != nil {
				execution.CanonicalDocument = rolodexUnresolved.GetRootIndex().GetRootNode()
			}
			if rolodexResolved != nil && rolodexResolved.GetRootIndex() != nil {
				specNodeResolved = rolodexResolved.GetRootIndex().GetRootNode()
				//resolvingErrors = rolodexResolved.GetRootIndex().GetResolver().GetResolvingErrors()
			}
			if rolodexResolved != nil {
				circularReferences = rolodexResolved.GetSafeCircularReferences()
			}

		}
	} else {

		unresRoloConfig := *indexConfig
		resRoloConfig := *indexConfig
		unresRoloConfig.ResolveNestedRefsWithDocumentContext = false

		wg := conc.WaitGroup{}
		var resolvedRolodexErr error
		var unresolvedRolodexErr error

		wg.Go(func() {
			// create an index for the unresolved spec.
			rolodexResolved, resolvedRolodexErr = BuildRolodexFromIndexConfig(&resRoloConfig, execution.RolodexFS)
			if resolvedRolodexErr != nil || rolodexResolved == nil {
				return
			}
			rolodexResolved.SetRootNode(resRoloConfig.SpecInfo.RootNode)

			_ = rolodexResolved.IndexTheRolodex(control.Context())
			if !execution.SkipResolve && control.Err() == nil {
				rolodexResolved.Resolve()
			}
		})

		if _, keepsRolodex := execution.RolodexFS.(index.Rolodexable); keepsRolodex {
			// A file system like this holds the last rolodex it was handed, and indexes the files it opens for that
			// one. Let the resolved rolodex finish with it before the unresolved rolodex takes it over.
			wg.Wait()
		}

		wg.Go(func() {
			unResInfo := specInfoUnresolved
			if unResInfo == nil {
				unResInfo, _ = datamodel.ExtractSpecInfo(*specInfo.SpecBytes)
			}
			rolodexUnresolved, unresolvedRolodexErr = BuildRolodexFromIndexConfig(&unresRoloConfig, execution.RolodexFS)
			if unresolvedRolodexErr != nil || rolodexUnresolved == nil {
				return
			}
			if unResInfo != nil {
				rolodexUnresolved.SetRootNode(unResInfo.RootNode)
				_ = rolodexUnresolved.IndexTheRolodex(control.Context())
			}
		})
		wg.Wait()
		resolvedModelErrors = errors.Join(resolvedModelErrors, resolvedRolodexErr, unresolvedRolodexErr)

		if rolodexResolved != nil {
			indexResolved = rolodexResolved.GetRootIndex()
		}
		if rolodexUnresolved != nil {
			indexUnresolved = rolodexUnresolved.GetRootIndex()
		}

		if rolodexUnresolved != nil && rolodexUnresolved.GetRootIndex() != nil {
			execution.CanonicalDocument = rolodexUnresolved.GetRootIndex().GetRootNode()
		}
		if rolodexResolved != nil && rolodexResolved.GetRootIndex() != nil {
			specNodeResolved = rolodexResolved.GetRootIndex().GetRootNode()
			resolvingErrors = rolodexResolved.GetRootIndex().GetResolver().GetResolvingErrors()
		}
		if rolodexResolved != nil {
			circularReferences = rolodexResolved.GetSafeCircularReferences()
		}
		if cancelled := cancelledPreparation(); cancelled != nil {
			return cancelled
		}
		if IsJSONSchemaFormat(execution.SpecFormat) && indexUnresolved != nil {
			// JSON Schema Doctor models are inseparable from libopenapi's rolodex/index pipeline.
			// The rolodex owns reference discovery, resolution state, origins and circulars; Doctor only models
			// the indexed schema tree so rules can work against the same object graph as OpenAPI schema rules.
			drDoc, buildErr := schemautil.NewDoctorDocumentFromRolodexIndex(indexUnresolved, schemautil.RolodexDoctorBuildConfig{
				BuildGraph:         execution.BuildGraph,
				UseSchemaCache:     !execution.BuildDeepGraph,
				RenderChanges:      execution.RenderChanges,
				DeterministicPaths: true,
				StorageRoot:        execution.StorageRoot,
				Logger:             indexConfig.Logger,
			})
			if buildErr != nil {
				resolvedModelErrors = errors.Join(resolvedModelErrors, buildErr)
			} else {
				execution.DrDocument = drDoc
				drDocument = drDoc
			}
		}
	}

	then := time.Since(nowModel).Milliseconds()
	indexConfig.Logger.Debug("built model", "ms", then)

	prepareIndexes()
	if cancelled := cancelledPreparation(); cancelled != nil {
		return cancelled
	}

	r := utils.UnwrapErrors(resolvedModelErrors)
	for i := range r {
		var m *index.ResolvingError
		if errors.As(r[i], &m) {
			resolvingErrors = append(resolvingErrors, m)
		}
	}

	// re-map resolved index (important, the resolved index is not yet mapped)
	// check references can be resolved correctly and are not infinite loops.
	resolvingRule := &model.Rule{
		Name:         "Check references can be resolved correctly",
		Id:           "resolving-references",
		Description:  "$ref values must be resolvable and locatable within a local or remote document.",
		Given:        "$",
		Resolved:     true,
		Recommended:  true,
		RuleCategory: model.RuleCategories[model.CategorySchemas],
		Type:         "validation",
		Severity:     model.SeverityError,
		Then: model.RuleAction{
			Function: "blank",
		},
		HowToFix: "Ensure that all $ref values are resolvable and locatable within a local or remote document. " + CircularReferencesFix,
	}
	if IsJSONSchemaFormat(execution.SpecFormat) {
		resolvingRule = schemautil.NewReferenceValidationRule()
	}

	// checks if schemas can be programmatically built using libopenapi. If not, they will generally fail
	// any kind of validation or code generation.
	schemaBuildRule := &model.Rule{
		Name:         "Check schemas can be programmatically built",
		Id:           "schema-build-failure",
		Description:  "Schemas must be able to be programmatically built using automation",
		Given:        "$",
		Resolved:     false,
		Recommended:  true,
		RuleCategory: model.RuleCategories[model.CategorySchemas],
		Type:         "validation",
		Severity:     model.SeverityError,
		Then: model.RuleAction{
			Function: "blank",
		},
		HowToFix: "If a schema cannot be built programmatically, it will generally fail in any kind of tools. " +
			"The schema must be fixed, follow the error message to find the specific problem.",
	}

	// checks if an index was created for the document or not (could be parsed)
	indexBuildRule := &model.Rule{
		Name:         "Check that an index can be created from the document",
		Id:           "build-index",
		Description:  "vacuum must be able to index the document, if it cannot then it cannot be linted",
		Given:        "$",
		Resolved:     false,
		Recommended:  true,
		RuleCategory: model.RuleCategories[model.CategoryValidation],
		Type:         "validation",
		Severity:     model.SeverityError,
		Then: model.RuleAction{
			Function: "blank",
		},
		HowToFix: "An index is required to use vacuum. If an index cannot be created then the file cannot be read, or the OpenAPI version is not supported." +
			" Check your version of OpenAPI to start and if that looks correct, check the syntax of the document.",
	}
	if IsJSONSchemaFormat(execution.SpecFormat) {
		indexBuildRule.Name = "Check that an index can be created from the JSON Schema document"
		indexBuildRule.Description = "vacuum must be able to index the JSON Schema document; if it cannot then it cannot be linted"
		indexBuildRule.HowToFix = "An index is required to use vacuum. If an index cannot be created then the JSON Schema document cannot be read. Check the document syntax."
	}

	// add all circular reference errors to the results.
	circularRefRule := &model.Rule{
		Name:         "Circular References",
		Id:           "circular-references",
		Description:  "Circular reference detected",
		Message:      "Circular reference detected",
		Given:        "$",
		Resolved:     false,
		Recommended:  true,
		RuleCategory: model.RuleCategories[model.CategorySchemas],
		Type:         "validation",
		Severity:     model.SeverityWarn,
		Then: model.RuleAction{
			Function: "blank",
		},
		HowToFix: CircularReferencesFix,
	}

	if opts.Contract == model.OpenLintV1Draft {
		resolvingRule.Id = "invalid-ref"
		resolvingRule.Severity = model.SeverityError
	}
	referenceDiagnostics := map[[2]int]bool{}
	// add all resolving errors to the results.
	for _, er := range resolvingErrors {
		if opts.Contract == model.OpenLintV1Draft && er.CircularReference != nil {
			// The resolver has already bounded the cycle. OpenLint treats a
			// reference cycle as a graph edge, not an unresolved reference.
			continue
		}
		if IsJSONSchemaFormat(execution.SpecFormat) && schemautil.IsDynamicScopeResolvingError(er) {
			continue
		}
		res := model.RuleFunctionResult{
			RuleId:    resolvingRule.Id,
			Rule:      resolvingRule,
			StartNode: er.Node,
			EndNode:   vacuumUtils.BuildEndNode(er.Node),
			Message:   er.Error(),
			Path:      er.Path,
		}
		if res.StartNode == nil {
			res.StartNode = utils.CreateStringNode("")
			res.StartNode.Line = 1
			res.StartNode.Column = 1
		}
		if res.EndNode == nil {
			res.EndNode = utils.CreateStringNode("")
			res.EndNode.Line = 1
			res.EndNode.Column = 1
		}
		if opts.Contract == model.OpenLintV1Draft {
			referenceDiagnostics[[2]int{res.StartNode.Line, res.StartNode.Column}] = true
		}
		ruleResults = append(ruleResults, res)
	}

	// deduplicate circular references by Start.Definition before building results.
	// the rolodex already deduplicates by LoopPoint.FullDefinition, but when a custom
	// RolodexFS (like bunkhouse's RevisionFS) is used, the same circular reference
	// can be detected by both the root resolver and per-file resolvers, producing
	// entries with different FullDefinition paths but identical Start.Definition.
	if !execution.SkipCircularCheck && opts.Contract != model.OpenLintV1Draft {
		seen := make(map[string]bool)
		for _, cr := range circularReferences {
			if seen[cr.Start.Definition] {
				continue
			}
			seen[cr.Start.Definition] = true
			res := model.RuleFunctionResult{
				RuleId:    "circular-references",
				Rule:      circularRefRule,
				StartNode: cr.ParentNode,
				EndNode:   vacuumUtils.BuildEndNode(cr.ParentNode),
				Message:   "circular reference detected from " + cr.Start.Definition,
				Path:      cr.GenerateJourneyPath(),
			}
			if res.StartNode == nil {
				res.StartNode = utils.CreateStringNode("")
				res.StartNode.Line = 1
				res.StartNode.Column = 1
			}
			if res.EndNode == nil {
				res.EndNode = utils.CreateStringNode("")
				res.EndNode.Line = 1
				res.EndNode.Column = 1
			}
			ruleResults = append(ruleResults, res)
		}
	}

	if indexResolved != nil {
		for _, er := range indexResolved.GetReferenceIndexErrors() {
			var idxError *index.IndexingError
			if !errors.As(er, &idxError) || idxError == nil {
				// Resolving errors (circular references among them) are reported from
				// resolvingErrors above; only indexing errors carry the node and key node
				// this loop builds a result from.
				continue
			}
			if opts.Contract == model.OpenLintV1Draft && idxError.Node != nil && referenceDiagnostics[[2]int{idxError.Node.Line, idxError.Node.Column}] {
				continue
			}
			if IsJSONSchemaFormat(execution.SpecFormat) && schemautil.IsDynamicScopeIndexingError(idxError) {
				continue
			}
			res := model.RuleFunctionResult{
				RuleId:    resolvingRule.Id,
				Rule:      resolvingRule,
				StartNode: idxError.Node,
				EndNode:   vacuumUtils.BuildEndNode(idxError.KeyNode),
				Message:   idxError.Error(),
				Path:      idxError.Path,
			}
			if res.StartNode == nil {
				res.StartNode = utils.CreateStringNode("")
				res.StartNode.Line = 1
				res.StartNode.Column = 1
			}
			if res.EndNode == nil {
				res.EndNode = utils.CreateStringNode("")
				res.EndNode.Line = 1
				res.EndNode.Column = 1
			}

			ruleResults = append(ruleResults, res)
		}
	}

	// run all rules.
	var errs []error
	var resolvedAliases map[string][]string

	// Ensure CanonicalDocument is set as a fallback
	if execution.CanonicalDocument == nil {
		if indexUnresolved != nil && indexUnresolved.GetRootNode() != nil {
			execution.CanonicalDocument = indexUnresolved.GetRootNode()
		}
	}

	// add dr document build errors to the results.
	if drDocument != nil && !execution.SkipSchemaErrors {
		for _, er := range drDocument.BuildErrors {
			res := model.RuleFunctionResult{
				RuleId:    "schema-build-failure",
				Rule:      schemaBuildRule,
				StartNode: er.SchemaProxy.GoLow().GetKeyNode(),
				EndNode:   vacuumUtils.BuildEndNode(er.SchemaProxy.GoLow().GetKeyNode()),
				Message:   er.Error.Error(),
				Path:      er.DrSchemaProxy.GenerateJSONPath(),
			}
			ruleResults = append(ruleResults, res)
		}
	}

	// if there is no index, report an error.
	if indexUnresolved == nil {
		res := model.RuleFunctionResult{
			RuleId:    "index-failure",
			Rule:      indexBuildRule,
			StartNode: &yaml.Node{Line: 1, Column: 1},
			EndNode:   &yaml.Node{Line: 1, Column: 2},
			Message:   "unable to parse the document, no index was created, check the syntax or version of the document.",
			Path:      "$",
		}
		ruleResults = append(ruleResults, res)
	}

	if execution.RuleSet != nil && indexUnresolved != nil && control.Err() == nil {

		// One-time scan for x-lint-ignore presence. Builds an index of node -> ignored rule IDs
		// so per-result checks are O(1) map lookups instead of JSONPath queries.
		// Returns nil if no x-lint-ignore keys exist (the common case, ~99% of specs).
		ignoreIdx := buildInlineIgnoreIndex(execution.CanonicalDocument)
		specHasInlineIgnores := ignoreIdx != nil

		// Pre-filter rules by spec format once, so we don't spawn goroutines,
		// JSONPath lookups, and per-node format checks for rules that can never
		// match (e.g. 11 oas2-only rules when linting an OAS3 spec).
		specFormat := ""
		if specInfo != nil {
			specFormat = specInfo.SpecFormat
		}
		applicableRules := applicableRulesForFormat(execution.RuleSet, specFormat)
		resolvedAliases = resolveExecutionAliases(execution.RuleSet, specFormat, indexConfig.Logger)

		totalRules := len(applicableRules)
		indexConfig.Logger.Debug("running rules", "total", totalRules, "filtered_from", len(execution.RuleSet.Rules))
		now = time.Now()

		// Shared cache for LocateSchemaPropertyPaths results across OWASP rules.
		// Multiple OWASP rules check the same schemas; the cache avoids redundant
		// LocateModelsByKeyAndValue lookups.
		var schemaPathCache sync.Map
		var ruleJSONPathCache sync.Map
		var messageUpdates *sync.Map
		if execution.DrDocument != nil {
			for _, rule := range applicableRules {
				if strings.Contains(rule.Message, "{{") {
					messageUpdates = &sync.Map{}
					break
				}
			}
		}

		runResults, runIgnored, runFixed, runErrs := runRuleContexts(
			control,
			execution,
			applicableRules,
			docConfigResolved.Logger,
			func(rule *model.Rule) ruleContext {
				ruleResolved := opts.ResolveAllRefs || rule.Resolved
				// Select resolved or unresolved execution inputs per resource type.
				// JSONPath/index/spec info can follow resolved execution without
				// automatically switching the document context unless explicitly enabled.
				// Preserve legacy `resolved: true` behavior by default: resolved rules
				// still evaluate JSONPath, index, and spec info against the resolved tree,
				// but they only receive the resolved Document when execution explicitly
				// opts into that newer context via global resolve-all or nested-doc-context.
				useResolvedDocumentContext := ruleResolved &&
					(opts.ResolveAllRefs || opts.NestedRefsDocContext)
				ruleIndex := indexResolved
				info := specInfo
				ruleDocument := docUnresolved
				ruleSpecNode := specNodeResolved
				if useResolvedDocumentContext {
					ruleDocument = docResolved
				}
				if !ruleResolved {
					info = specInfoUnresolved
					ruleIndex = indexUnresolved
					ruleDocument = docUnresolved
					ruleSpecNode = execution.CanonicalDocument
				}
				if ruleIndex == nil {
					ruleIndex = indexUnresolved
				}
				if info == nil {
					info = specInfoUnresolved
				}
				if ruleDocument == nil {
					ruleDocument = docUnresolved
				}
				if ruleSpecNode == nil {
					ruleSpecNode = execution.CanonicalDocument
				}

				return ruleContext{
					exhaustiveRepairFindings: execution.CaptureRepairSources,
					contract:                 opts.Contract,
					rule:                     rule,
					specNode:                 ruleSpecNode,
					specNodeUnresolved:       execution.CanonicalDocument,
					builtinFunctions:         builtinFunctions,
					specInfo:                 info,
					index:                    ruleIndex,
					indexUnresolved:          indexUnresolved,
					document:                 ruleDocument,
					drDocument:               drDocument,
					customFunctions:          execution.CustomFunctions,
					autoFixFunctions:         execution.AutoFixFunctions,
					panicFunc:                execution.PanicFunction,
					silenceLogs:              execution.SilenceLogs,
					skipDocumentCheck:        execution.SkipDocumentCheck,
					logger:                   docConfigResolved.Logger,
					nodeLookupTimeout:        execution.NodeLookupTimeout,
					ruleTimeout:              execution.Timeout,
					applyAutoFixes:           execution.ApplyAutoFixes,
					resolvedExecution:        ruleResolved,
					fetchConfig:              execution.FetchConfig,
					turboMode:                execution.TurboMode,
					hasInlineIgnores:         specHasInlineIgnores,
					ignoreIndex:              ignoreIdx,
					schemaPathCache:          &schemaPathCache,
					messageUpdates:           messageUpdates,
					ruleJSONPathCache:        &ruleJSONPathCache,
					expandedAliases:          resolvedAliases,
				}
			},
		)
		updateDoctorMessages(execution.DrDocument, messageUpdates)
		ruleResults = append(ruleResults, runResults...)
		ignoredResults = append(ignoredResults, runIgnored...)
		fixedResults = append(fixedResults, runFixed...)
		errs = append(errs, runErrs...)
		then = time.Since(now).Milliseconds()
		indexConfig.Logger.Debug("rules completed", "totalRules", totalRules, "ms", then)
	}

	if indexResolved != nil && rolodexResolved != nil {
		//ruleResults = *removeDuplicates(&ruleResults, execution, indexResolved)

		// Populate Origin for multi-file specs using pointer-based disambiguation
		if len(rolodexResolved.GetIndexes()) > 0 {
			// Build cache from unresolved rolodex if available — its nodeMaps were built before
			// resolution and contain only each file's own nodes (no shared Content pointers).
			cacheRolodex := rolodexResolved
			if rolodexUnresolved != nil && len(rolodexUnresolved.GetIndexes()) > 0 {
				cacheRolodex = rolodexUnresolved
			}
			populateResultOrigins(ruleResults, rolodexResolved, cacheRolodex, execution.SpecFileName)
		}
	}

	pathRolodex := rolodexResolved
	if opts.Contract == model.OpenLintV1Draft {
		if !execution.SkipResolve {
			relocateOpenLintResolvedContainers(ruleResults, rolodexResolved, execution.SpecFileName, opts.ResolveAllRefs)
		}
		// OpenLint findings keep their selected path. Native reference-alias
		// expansion adds use-site paths and can replace the authored location.
		// Reference validation above and external source mapping below still run.
		pathRolodex = nil
	}
	ruleResults = finalizeResultPaths(
		ruleResults,
		specNodeResolved,
		execution.CanonicalDocument,
		execution.SpecFileName,
		pathRolodex,
		resolvedAliases,
		true, execution.CaptureRepairSources,
	)

	then = time.Since(now).Milliseconds()
	indexConfig.Logger.Debug("applied all rules and completed", "ms", then)

	modifiedSpec, marshalErr := runtime.MarshalDocument(execution.CanonicalDocument, len(fixedResults), execution.Spec)
	if marshalErr != nil {
		marshalErr = &RuleExecutionError{Kind: RuleErrorAutoFix, Err: marshalErr}
		errs = append(errs, marshalErr)
	}

	if opts.Contract == model.OpenLintV1Draft {
		kept := ruleResults[:0]
		locations := newOpenLintSourceLocations(openLintSource, execution.SpecFileName, rolodexUnresolved, rolodexResolved)
		locations.setRootResultPaths(openLintSource.RootNode, ruleResults, opts.ResolveAllRefs)
		for _, finding := range ruleResults {
			if err := locations.setResultLocation(&finding); err != nil {
				errs = append(errs, &RuleExecutionError{Kind: RuleErrorFunction, RuleID: finding.RuleId, Err: err})
				continue
			}
			path := openLintPathSegments(finding.Path)
			severity := execution.RuleSet.OpenLintSeverity(finding.RuleId, path, finding.Rule.Severity)
			if severity == "off" {
				continue
			}
			if severity != finding.Rule.Severity {
				rule := *finding.Rule
				rule.Severity = severity
				finding.Rule = &rule
				finding.RuleSeverity = severity
			}
			finding.RangeIsZeroBased = true
			kept = append(kept, finding)
		}
		ruleResults = kept
	}
	result := preparedResult(errs)
	result.Results = ruleResults
	result.IgnoredResults = ignoredResults
	result.FixedResults = fixedResults
	result.ModifiedSpec = modifiedSpec
	return result
}

func rolodexMetrics(rolodex *index.Rolodex) (int, int64) {
	if rolodex == nil {
		return 0, 0
	}
	return rolodex.RolodexTotalFiles(), rolodex.RolodexFileSize()
}

// prebuiltV3Model is a V3 model built right after parsing, so the resolved and unresolved models build at the same
// time. BuildV3Model returns a cached model with no errors on a second call, so the errors of the first call are kept.
type prebuiltV3Model struct {
	model *libopenapi.DocumentModel[v3.Document]
	errs  error
	took  time.Duration // measured in the worker that built it, since the model step only reads the result
	built bool
}

// prebuildV3Model builds doc's V3 model when the later model step would build exactly that: an OpenAPI 3 document
// with no format override, since an override changes the format that BuildV3Model checks.
func prebuildV3Model(doc libopenapi.Document, specFormat string, control *executionControl) prebuiltV3Model {
	if doc == nil || specFormat != "" || !strings.HasPrefix(doc.GetVersion(), "3") || control.Err() != nil {
		return prebuiltV3Model{}
	}
	start := time.Now()
	model, errs := doc.BuildV3Model()
	return prebuiltV3Model{model: model, errs: errs, took: time.Since(start), built: true}
}

// prepareDocumentSchemaValidation is the document schema warm-up; tests replace it to observe its lifetime.
var prepareDocumentSchemaValidation = openapi_functions.PrepareDocumentSchemaValidation

// Only warm the unresolved document for an unconditional root rule. Other selectors
// can match nothing, so leave JSON conversion to the rule if it runs.
func prepareDocumentSchema(execution *RuleSetExecution, opts ExecutionOptions, info *datamodel.SpecInfo) bool {
	if opts.ResolveAllRefs || opts.NestedRefsDocContext || info == nil {
		return false
	}
	format := execution.SpecFormat
	if format == "" {
		format = info.SpecFormat
	}
	return format != "" && ruleSetRunsRootFunction(execution.RuleSet, format, "oasDocumentSchema")
}

func ruleSetRunsRootFunction(rs *rulesets.RuleSet, format, name string) bool {
	if rs == nil {
		return false
	}
	for _, rule := range rs.Rules {
		if rule != nil && rule.Given == "$" && ruleAppliesToFormat(rs, rule, format) && ruleUsesFunction(rule, name) {
			return true
		}
	}
	return false
}

func applySpecFormatOverride(specInfo, specInfoUnresolved *datamodel.SpecInfo, override string) {
	if override == "" {
		return
	}
	if specInfo != nil {
		specInfo.SpecFormat = override
	}
	if specInfoUnresolved != nil {
		specInfoUnresolved.SpecFormat = override
	}
}

// IsJSONSchemaFormat reports whether the format is a supported JSON Schema dialect.
func IsJSONSchemaFormat(format string) bool {
	return format == model.JSONSchema ||
		format == model.JSONSchemaDraft2020 ||
		format == model.JSONSchemaDraft2019 ||
		format == model.JSONSchemaDraft07
}

func runRule(ctx ruleContext) {
	completed := false
	if ctx.applyAutoFixes {
		ctx.autoFixState = &runtime.State{}
	}
	defer func() {
		if completed && !runtime.Commit(ctx.autoFixContext()) && ctx.unfinished != nil {
			*ctx.unfinished = true
		}
		// Auto-fixes edit the node a function was given, so findings move only once they are done.
		locateNamedPaths(ctx)
		runtime.Release(ctx.autoFixContext())
	}()

	// Check for missing auto-fix functions when --fix is enabled
	if ctx.applyAutoFixes && ctx.rule.AutoFixFunction != "" {
		if _, exists := ctx.autoFixFunctions[ctx.rule.AutoFixFunction]; !exists {
			if !ctx.silenceLogs {
				ctx.logger.Warn("Rule uses unknown auto-fix function",
					"ruleId", ctx.rule.Id,
					"autoFixFunction", ctx.rule.AutoFixFunction)
			}
		}
	}

	if ctx.panicFunc != nil || ctx.evidence != nil || ctx.reportFunctionErrors {
		defer func() {
			if r := recover(); r != nil {
				if ctx.reportFunctionErrors || ctx.evidence != nil {
					*ctx.errors = append(*ctx.errors, &RuleExecutionError{Kind: RuleErrorPanic, RuleID: ctx.rule.Id, Err: fmt.Errorf("panicked: %v", r)})
				}
				if ctx.evidence != nil {
					ctx.evidence.Status = "error"
					ctx.evidence.Reason = fmt.Sprintf("rule panicked: %v", r)
				}
				if ctx.panicFunc != nil {
					ctx.panicFunc(r)
				}
			}
		}()
	}

	givenPaths, expandErr := resolveRuleGivenPaths(ctx.rule, ctx.expandedAliases)
	if expandErr != nil {
		ctx.logger.Warn("alias expansion error in rule", "rule", ctx.rule.Id, "error", expandErr)
	}

	var nodes []*yaml.Node
	var err error

	for _, givenPath := range givenPaths {

		if givenPath != "$" {

			// Rule selectors use the safe Spectral dialect while preserving the
			// bounded lookup behavior required for untrusted custom rulesets.
			// A failed lookup must not change the rule's reference-resolution semantics.
			nodes, err = findRuleGivenNodes(ctx.executionContext,
				ctx.specNode, givenPath, ctx.nodeLookupTimeout, ctx.ruleJSONPathCache, ctx.contract)
			// The rule ran out of time, or its run was cancelled, during the lookup.
			if ctx.contextEnded() {
				return
			}

		} else {
			// if we're looking for the root, don't bother looking, we already have it.
			nodes = []*yaml.Node{ctx.specNode}
		}

		if err != nil {
			*ctx.errors = append(*ctx.errors, &RuleLookupError{
				RuleId: ctx.rule.Id,
				Given:  givenPath,
				Err:    err,
			})
			return
		}
		if ctx.evidence != nil {
			selector := SelectorEvidence{Given: givenPath, Matches: len(nodes)}
			if ctx.sampleLimit > 0 {
				for i, node := range nodes {
					if i >= ctx.sampleLimit {
						selector.Truncated = true
						break
					}
					selector.Samples = append(selector.Samples, EvidenceLocation{Line: node.Line, Column: node.Column})
				}
			}
			ctx.evidence.Selectors = append(ctx.evidence.Selectors, selector)
			ctx.evidence.Matches += len(nodes)
		}
		if len(nodes) <= 0 {
			continue
		}

		// check for a single action
		var ruleAction model.RuleAction
		err = mapstructure.Decode(ctx.rule.Then, &ruleAction)

		if err == nil {

			ctx.ruleResults = buildResults(ctx, ruleAction, nodes)

		} else {

			// check for multiple actions.
			var ruleActions []model.RuleAction
			err = mapstructure.Decode(ctx.rule.Then, &ruleActions)

			if err == nil {
				for _, rAction := range ruleActions {
					ctx.ruleResults = buildResults(ctx, rAction, nodes)
				}
			}
		}
	}
	completed = true
}

func resolveRuleGivenPaths(rule *model.Rule, expandedAliases map[string][]string) ([]string, error) {
	givenPaths := resultGivenPaths(rule)
	if len(givenPaths) == 0 || expandedAliases == nil {
		return givenPaths, nil
	}
	expanded, err := rulesets.ExpandRuleGivenPaths(givenPaths, expandedAliases)
	if err != nil {
		return givenPaths, err
	}
	return expanded, nil
}

func buildResults(ctx ruleContext, ruleAction model.RuleAction, nodes []*yaml.Node) *[]model.RuleFunctionResult {

	ruleFunction := lookupRuleFunction(ctx.contract, ctx.builtinFunctions, ctx.customFunctions, ruleAction.Function)

	if ruleFunction != nil {

		rfc := model.RuleFunctionContext{
			ExhaustiveRepairFindings: ctx.exhaustiveRepairFindings,
			Contract:                 ctx.contract,
			ExecutionContext:         ctx.executionContext,
			ExecutionRoot:            ctx.specNode,
			Options:                  ruleAction.FunctionOptions,
			RuleAction:               &ruleAction,
			Rule:                     ctx.rule,
			Given:                    ctx.rule.Given,
			Index:                    ctx.index,
			SpecInfo:                 ctx.specInfo,
			Document:                 ctx.document,
			DrDocument:               ctx.drDocument,
			Logger:                   ctx.logger,
			FetchConfig:              ctx.fetchConfig,
			SchemaPathCache:          ctx.schemaPathCache,
			RuleTimeout:              ctx.ruleTimeout,
		}
		if ctx.contract == model.OpenLintV1Draft {
			rfc.AuthoredRoot = ctx.specNodeUnresolved
		}
		if ctx.reportFunctionErrors {
			rfc.ReportError = func(err error) {
				if err != nil {
					var identified *RuleExecutionError
					if !errors.As(err, &identified) {
						err = &RuleExecutionError{Kind: RuleErrorFunction, RuleID: ctx.rule.Id, Function: ruleAction.Function, Err: err}
					}
					*ctx.errors = append(*ctx.errors, err)
				}
			}
		}
		templated := strings.Contains(ctx.rule.Message, "{{")
		// Keep the function's diagnostic available for {{error}}. The rule is
		// shared by concurrent executions, so clear only this invocation's copy.
		if templated {
			rule := *ctx.rule
			rule.Message = ""
			if ruleAction.Function == "schema" && strings.Contains(ctx.rule.Message, "{{error}}") {
				// The schema function normally prefixes its diagnostic with the
				// rule description. Preserve only the raw diagnostic here because
				// the shared formatter owns expansion of the complete template.
				rule.Message = "{{error}}"
				if options, ok := ruleAction.FunctionOptions.(map[string]interface{}); ok {
					options = maps.Clone(options)
					options["interpolateErrorMessage"] = true
					rfc.Options = options
				}
			}
			rfc.Rule = &rule
		}
		batch := vacuumUtils.IsBatchMode(ruleAction.FunctionOptions)
		isKeyAction := ctx.contract == model.NativeContract && ruleAction.Field == "@key"
		var keySources ruleKeySources
		var messagePaths *vacuumUtils.NodePathIndex
		messageValues := make(map[*yaml.Node]string)
		runRule := func(selected []*yaml.Node) []model.RuleFunctionResult {
			if ctx.contextEnded() {
				return nil
			}
			if ctx.evidence != nil {
				ctx.evidence.Invocations++
			}
			invocation := rfc
			if ctx.contract == model.OpenLintV1Draft && len(selected) == 1 {
				if messagePaths == nil {
					messagePaths = vacuumUtils.NodePathIndexForContext(invocation, ctx.specNode)
				}
				if path, ok := messagePaths.Lookup(selected[0]); ok {
					invocation.Given = path
				}
			}
			if isKeyAction && !batch && len(selected) == 1 {
				node := selected[0]
				invocation.MissingValue = (node.Kind == yaml.MappingNode || node.Kind == yaml.SequenceNode) && len(node.Content) == 0
			}
			results := ruleFunction.RunRule(selected, invocation)
			if ctx.contextEnded() {
				return nil
			}
			if isKeyAction && len(results) > 0 {
				locateKeyResults(results, invocation.KeyTargetPath, ctx.builtinFunctions.FindFunction(ruleAction.Function) == nil)
			}
			if ctx.contract == model.OpenLintV1Draft && ctx.rule.Message == "" && ctx.rule.Description != "" {
				for i := range results {
					results[i].Message = ctx.rule.Description
				}
			}
			if templated {
				if len(results) > 0 && messagePaths == nil && ruleMessageNeedsLocation(ctx.rule.Message) {
					messagePaths = vacuumUtils.NodePathIndexForContext(invocation, ctx.specNode)
				}
				formatRuleMessages(ctx, ruleAction, selected, results, messagePaths, invocation.KeyTargetPath, messageValues)
			}
			return results
		}
		// Calls within one schema action are serial. Keep its compilation cache
		// local so neither later documents nor timed-out workers share its lifetime.
		if ruleAction.Function == "schema" {
			rfc.SchemaValidator = schema_validation.NewSchemaValidatorWithLogger(ctx.logger)
			defer rfc.SchemaValidator.Release()
		}

		if ctx.arazzo != nil {
			rfc.Arazzo = ctx.arazzo
		}
		if ctx.asyncAPI != nil {
			rfc.AsyncAPI = ctx.asyncAPI
		}

		if !ctx.skipDocumentCheck && ctx.specInfo.SpecFormat == "" && ctx.specInfo.Version == "" {
			if !ctx.silenceLogs {
				fmt.Printf("⚠️  Specification version not detected, cannot apply rule `%s`\n", ctx.rule.Id)
			}
			return ctx.ruleResults
		}

		// validate the rule is configured correctly before running it.
		validator := model.ValidateRuleFunctionContextAgainstSchema
		if ctx.reportFunctionErrors {
			validator = validateFunctionSchema
		}
		res, errs := validator(ruleFunction, rfc)
		if ctx.reportFunctionErrors && len(errs) > 0 {
			res = false
			for _, err := range errs {
				*ctx.errors = append(*ctx.errors, &RuleExecutionError{Kind: RuleErrorConfiguration, RuleID: ctx.rule.Id, Function: ruleAction.Function, Err: fmt.Errorf("%s", err)})
			}
		}
		if !res {
			for _, e := range errs {
				*ctx.ruleResults = append(*ctx.ruleResults, model.RuleFunctionResult{
					Message:      e,
					Rule:         ctx.rule,
					StartNode:    &yaml.Node{},
					EndNode:      &yaml.Node{},
					RuleId:       ctx.rule.Id,
					RuleSeverity: ctx.rule.Severity,
					Path:         fmt.Sprint(ctx.rule.Given),
				})
			}
		} else {
			// Filter out ignore nodes to prevent them from being processed by other rules
			filteredNodes := filterIgnoreNodes(nodes)

			if ctx.hasInlineIgnores && ruleAction.Function != "arazzoDocument" {
				filteredNodes = slices.DeleteFunc(filteredNodes, func(node *yaml.Node) bool {
					if !checkInlineIgnore(node, ctx.rule.Id) {
						return false
					}
					*ctx.ignoredResults = append(*ctx.ignoredResults, model.RuleFunctionResult{
						Message:      "Rule ignored due to inline ignore directive",
						RuleId:       ctx.rule.Id,
						RuleSeverity: ctx.rule.Severity,
						Rule:         ctx.rule,
						StartNode:    node,
						EndNode:      node,
					})
					return true
				})
			}
			selectedNodes := slices.Values(filteredNodes)
			if isKeyAction {
				lookup := nativeKeyPathLookup(ctx, rfc)
				rfc.KeyTargetPath = func(target *yaml.Node) (string, bool) { return keySources.path(target, lookup) }
				includeEmpty := ruleAction.Function == "defined" || ruleAction.Function == "truthy" || (ruleFunction.GetCategory() == model.FunctionCategoryCustomJS && !batch)
				selectedNodes = keySources.targets(filteredNodes, includeEmpty, batch, lookup)
				if batch {
					filteredNodes = slices.Collect(selectedNodes)
				}
				selectedAction := ruleAction
				selectedAction.Field = ""
				rfc.RuleAction = &selectedAction
			}
			if batch {
				if len(filteredNodes) > 0 {
					runRuleResults := runRule(filteredNodes)

					// Filter out results that should be ignored due to inline ignore directives
					var filteredResults []model.RuleFunctionResult
					for _, result := range runRuleResults {
						if resultHasInlineIgnore(ctx, result) {
							*ctx.ignoredResults = append(*ctx.ignoredResults, model.RuleFunctionResult{
								Message:       "Rule ignored due to inline ignore directive",
								RuleId:        ctx.rule.Id,
								RuleSeverity:  ctx.rule.Severity,
								Rule:          ctx.rule,
								StartNode:     result.StartNode,
								EndNode:       result.EndNode,
								Path:          result.Path,
								Paths:         result.Paths,
								Origin:        result.Origin,
								SourceContext: result.SourceContext,
							})
						} else {
							filteredResults = append(filteredResults, result)
						}
					}

					// Populate RuleId and RuleSeverity from rule context
					for i := range filteredResults {
						if filteredResults[i].RuleId == "" {
							filteredResults[i].RuleId = ctx.rule.Id
						}
						if filteredResults[i].RuleSeverity == "" {
							filteredResults[i].RuleSeverity = ctx.rule.Severity
						}
						if filteredResults[i].Rule == nil {
							filteredResults[i].Rule = ctx.rule
						}
					}

					// Apply auto-fix if available and enabled
					if ctx.applyAutoFixes && ctx.rule.AutoFixFunction != "" {
						runtime.Apply(ctx.autoFixContext(), filteredResults, &rfc)
					} else {
						*ctx.ruleResults = append(*ctx.ruleResults, filteredResults...)
					}
				}
			} else {
				// DEFAULT: Per-node invocation (original behavior)
				// Iterate through nodes and supply them one at a time so we don't pollute each run
				// (format already checked at rule level)
				for node := range selectedNodes {

					var runRuleResults []model.RuleFunctionResult
					if ctx.contract == model.OpenLintV1Draft {
						targets, err := openLintTargets(ctx, ruleAction, node)
						if ctx.contextEnded() {
							return ctx.ruleResults
						}
						if err != nil {
							*ctx.errors = append(*ctx.errors, err)
							continue
						}
						savedAction := rfc.RuleAction
						selectedAction := *savedAction
						selectedAction.Field = ""
						rfc.RuleAction = &selectedAction
						for _, target := range targets {
							var results []model.RuleFunctionResult
							if target == nil && ruleFunction.GetCategory() == model.FunctionCategoryCustomJS {
								rfc.MissingValue = true
								results = runRule([]*yaml.Node{node})
								rfc.MissingValue = false
							} else {
								results = runRule([]*yaml.Node{target})
							}
							for i := range results {
								if results[i].StartNode == nil {
									results[i].StartNode = node
									results[i].EndNode = vacuumUtils.BuildEndNode(node)
								}
								if target == nil && !resultPathIsNamed(&results[i]) {
									if path, ok := messagePaths.Lookup(node); ok {
										results[i].Path = path
									}
								}
							}
							runRuleResults = append(runRuleResults, results...)
						}
						rfc.RuleAction = savedAction
					} else {
						runRuleResults = runRule([]*yaml.Node{node})
					}

					// Filter out results that should be ignored due to inline ignore directives
					var filteredResults []model.RuleFunctionResult
					for _, result := range runRuleResults {
						if resultHasInlineIgnore(ctx, result) {
							*ctx.ignoredResults = append(*ctx.ignoredResults, model.RuleFunctionResult{
								Message:       "Rule ignored due to inline ignore directive",
								RuleId:        ctx.rule.Id,
								RuleSeverity:  ctx.rule.Severity,
								Rule:          ctx.rule,
								StartNode:     result.StartNode,
								EndNode:       result.EndNode,
								Path:          result.Path,
								Paths:         result.Paths,
								Origin:        result.Origin,
								SourceContext: result.SourceContext,
							})
						} else {
							filteredResults = append(filteredResults, result)
						}
					}

					for i := range filteredResults {
						if filteredResults[i].RuleId == "" {
							filteredResults[i].RuleId = ctx.rule.Id
						}
						if filteredResults[i].RuleSeverity == "" {
							filteredResults[i].RuleSeverity = ctx.rule.Severity
						}
						if filteredResults[i].Rule == nil {
							filteredResults[i].Rule = ctx.rule
						}
					}

					if ctx.applyAutoFixes && ctx.rule.AutoFixFunction != "" {
						runtime.Apply(ctx.autoFixContext(), filteredResults, &rfc)
					} else {
						*ctx.ruleResults = append(*ctx.ruleResults, filteredResults...)
					}
				}
			} // end DEFAULT per-node loop

		}
	} else {
		if ctx.errors != nil {
			*ctx.errors = append(*ctx.errors, &UnknownFunctionError{RuleID: ctx.rule.Id, Function: ruleAction.Function})
		}
	}
	return ctx.ruleResults
}

// buildNodeOwnerCache creates a reverse lookup from yaml.Node pointers to the
// SpecIndex that owns them, eliminating ambiguous hash-based matching when
// multiple files have nodes at the same line/column with the same content.
// It recursively walks all Content children so that any node reachable from
// an index's nodeMap is mapped, not just the top-level entries.
// Child indexes are processed FIRST because the resolved root index's nodeMap
// contains pointers spliced in from child files by the resolver; processing
// children first ensures each node is attributed to its actual source file.
func buildNodeOwnerCache(rolodex *index.Rolodex) map[*yaml.Node]*index.SpecIndex {
	cache := make(map[*yaml.Node]*index.SpecIndex)

	var walkNode func(n *yaml.Node, idx *index.SpecIndex)
	walkNode = func(n *yaml.Node, idx *index.SpecIndex) {
		if n == nil {
			return
		}
		if _, exists := cache[n]; exists {
			return
		}
		cache[n] = idx
		for _, child := range n.Content {
			walkNode(child, idx)
		}
	}

	// Process child indexes first — they own their nodes.
	for _, idx := range rolodex.GetIndexes() {
		for _, colMap := range idx.GetNodeMap() {
			for _, node := range colMap {
				walkNode(node, idx)
			}
		}
	}
	// Process root index last — it gets whatever remains (its own nodes).
	if rootIdx := rolodex.GetRootIndex(); rootIdx != nil {
		for _, colMap := range rootIdx.GetNodeMap() {
			for _, node := range colMap {
				walkNode(node, rootIdx)
			}
		}
	}
	return cache
}

type seenResult struct {
	location string
	message  string
}

func removeDuplicates(results *[]model.RuleFunctionResult, rse *RuleSetExecution, idx *index.SpecIndex) *[]model.RuleFunctionResult {
	seen := make(map[string][]*seenResult)
	var newResults []model.RuleFunctionResult
	for _, result := range *results {
		if result.RuleId == "" && result.Rule != nil && result.Rule.Id != "" {
			result.RuleId = result.Rule.Id
		}
		if r, ok := seen[result.RuleId]; !ok {
			if result.StartNode != nil {
				seen[result.RuleId] = []*seenResult{
					{
						buildLocationString(result.StartNode.Line, result.StartNode.Column),
						result.Message,
					},
				}
				origin := idx.FindNodeOrigin(result.StartNode)
				if origin != nil {
					if filepath.Base(origin.AbsoluteLocation) == "root.yaml" {
						origin.AbsoluteLocation = rse.SpecFileName
					}
					result.Origin = origin
				}
				newResults = append(newResults, result)
			}
		} else {
		stopNowPlease:
			for _, line := range r {
				if result.StartNode == nil {
					if idx.GetLogger() != nil {
						idx.GetLogger().Error("[rule-applicator] start node is nil, no line numbers available", "rule", result.RuleId,
							"message", result.Message)
					}
					continue
				}

				if line.location == buildLocationString(result.StartNode.Line, result.StartNode.Column) &&
					line.message == result.Message {
					break stopNowPlease
				}
				if result.StartNode != nil {
					seen[result.RuleId] = []*seenResult{
						{
							buildLocationString(result.StartNode.Line, result.StartNode.Column),
							result.Message,
						},
					}
					origin := idx.FindNodeOrigin(result.StartNode)
					if origin != nil {
						if filepath.Base(origin.AbsoluteLocation) == "root.yaml" {
							origin.AbsoluteLocation = rse.SpecFileName
						}
						result.Origin = origin
					}
					newResults = append(newResults, result)
				}
			}
		}
	}

	return &newResults
}

// autoFixContext lends the callback runtime only the state for this rule invocation.
func (ctx ruleContext) autoFixContext() runtime.Context {
	return runtime.Context{
		Context: ctx.executionContext, Rule: ctx.rule, Functions: ctx.autoFixFunctions,
		Root: ctx.specNodeUnresolved, Index: ctx.indexUnresolved,
		Results: ctx.ruleResults, FixedResults: ctx.fixedResults, Errors: ctx.errors,
		WrapError: func(err error) error {
			return &RuleExecutionError{Kind: RuleErrorAutoFix, RuleID: ctx.rule.Id, Function: ctx.rule.AutoFixFunction, Err: err}
		},
		BeginSharedWork: ctx.runGuard.beginSharedWork, Gate: ctx.autoFixGate, State: ctx.autoFixState,
		Resolved: ctx.resolvedExecution, SilenceLogs: ctx.silenceLogs, Logger: ctx.logger,
	}
}

// RetainedDocument returns the validated document owned by this result.
// The caller must not release it or use it after ReleaseOwnedResources.
func (r *RuleSetExecutionResult) RetainedDocument() libopenapi.Document {
	if r == nil {
		return nil
	}
	return r.ownedDocument
}
