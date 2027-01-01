// Copyright 2023-2025 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package javascript

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/model/reports"
	"github.com/daveshanley/vacuum/plugin/javascript/eventloop"
	"github.com/daveshanley/vacuum/plugin/javascript/eventloop/fetch"
	vacuumUtils "github.com/daveshanley/vacuum/utils"
	"github.com/dop251/goja"
	"github.com/go-viper/mapstructure/v2"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
)

// DefaultRuleTimeout is the default timeout for JavaScript rule execution
const DefaultRuleTimeout = 5 * time.Second

type CoreFunction func(input any, context model.RuleFunctionContext) []model.RuleFunctionResult

type JSEnabledRuleFunction interface {
	RunRule(nodes []*yaml.Node, context model.RuleFunctionContext) []model.RuleFunctionResult
	GetSchema() model.RuleFunctionSchema
	CheckScript() error
	RunScript() error
	RegisterCoreFunction(name string, function CoreFunction)
	GetCategory() string
}

type JSRuleFunction struct {
	ruleName      string
	script        string
	folder        string // where require loads files from; empty for no files
	scriptParsed  bool
	runtime       *goja.Runtime
	coreFunctions map[string]interface{}
	l             sync.Mutex
	ruleTimeout   time.Duration // timeout for async rule execution
}

// SetTimeout sets the timeout for async rule execution.
// If not set, DefaultRuleTimeout (5 seconds) is used.
func (j *JSRuleFunction) SetTimeout(timeout time.Duration) {
	j.ruleTimeout = timeout
}

// getTimeout returns this invocation's timeout: the read-only rule context wins (so concurrent runs
// cannot see each other's value), then any timeout configured on the function, then the default.
func (j *JSRuleFunction) getTimeout(ruleContext model.RuleFunctionContext) time.Duration {
	if ruleContext.RuleTimeout > 0 {
		return ruleContext.RuleTimeout
	}
	if j.ruleTimeout > 0 {
		return j.ruleTimeout
	}
	return DefaultRuleTimeout
}

// invocationContext bounds one invocation by the function's timeout, and ends it
// with the rule that called it.
func (j *JSRuleFunction) invocationContext(ruleContext model.RuleFunctionContext) (context.Context, context.CancelFunc) {
	parent := ruleContext.ExecutionContext
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, j.getTimeout(ruleContext))
}

// createErrorResult creates a single error result with the given message
func (j *JSRuleFunction) createErrorResult(message string, node *yaml.Node, ruleContext model.RuleFunctionContext) []model.RuleFunctionResult {
	if ruleContext.ReportError != nil {
		ruleContext.ReportError(fmt.Errorf("%s", message))
	}
	return []model.RuleFunctionResult{
		{
			Message:   message,
			StartNode: node,
			EndNode:   node,
			Path:      fmt.Sprint(ruleContext.Given),
			Rule:      ruleContext.Rule,
			// The engine may locate the failed input more precisely, such as a selected @key.
			PathFromRuleGiven: true,
		},
	}
}

func populateJSResultDefaults(result *model.RuleFunctionResult, node *yaml.Node, origin *index.NodeOrigin, ruleContext model.RuleFunctionContext) {
	result.StartNode = node
	result.EndNode = node
	result.RepairNode = nil // A core function that was called from the script sets this to its copy of the input.
	result.Origin = origin
	result.Range = reports.Range{
		Start: reports.RangeItem{
			Line: node.Line,
			Char: node.Column,
		},
		End: reports.RangeItem{
			Line: node.Line,
			Char: node.Column,
		},
	}
	path, fromRuleGiven := jsResultPathOrDefault(result.Path, ruleContext.Given)
	result.Path = path
	result.PathFromRuleGiven = fromRuleGiven
	result.NamedPath = ""
	if !fromRuleGiven {
		result.NamedPath = path
	}
	result.Rule = ruleContext.Rule
}

func jsResultPathOrDefault(path string, given interface{}) (string, bool) {
	if strings.TrimSpace(path) != "" {
		return path, false
	}
	return fmt.Sprint(given), true
}

// batchNodeInfo stores node info for batch result mapping (rolodex-aware)
type batchNodeInfo struct {
	node   *yaml.Node
	origin *index.NodeOrigin
}

// NewJSRuleFunction creates a function from a script. The script cannot load files;
// see NewJSRuleFunctionInFolder.
func NewJSRuleFunction(ruleName, script string) JSEnabledRuleFunction {
	return NewJSRuleFunctionInFolder(ruleName, script, "")
}

// NewJSRuleFunctionInFolder creates a function whose script can also use require to
// load .js and .json files from folder and the folders inside it.
func NewJSRuleFunctionInFolder(ruleName, script, folder string) JSEnabledRuleFunction {
	if folder != "" {
		// A later change of working directory must not move the folder.
		if absolute, err := filepath.Abs(folder); err == nil {
			folder = absolute
		}
	}
	return &JSRuleFunction{
		ruleName: ruleName,
		script:   script,
		folder:   folder,
		runtime:  buildVM(folder),
	}
}

func (j *JSRuleFunction) RegisterCoreFunction(name string, function CoreFunction) {
	if j.coreFunctions == nil {
		j.coreFunctions = make(map[string]interface{})
	}
	j.coreFunctions[name] = function
}

func (j *JSRuleFunction) RunScript() error {
	j.l.Lock()
	defer j.l.Unlock()
	return j.runMetadata(j.runScriptUnsafe)
}

func (j *JSRuleFunction) runScriptUnsafe() error {
	_, err := j.runtime.RunString(j.script)
	if err != nil {
		return err
	}
	j.scriptParsed = true
	return nil
}

func (j *JSRuleFunction) GetCategory() string {
	return model.FunctionCategoryCustomJS
}

// runMetadata runs while j.l is held.
func (j *JSRuleFunction) runMetadata(run func() error) error {
	timeout := j.getTimeout(model.RuleFunctionContext{})
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := eventloop.Interruptible(ctx, j.runtime, func() error {
		if err := run(); err != nil {
			// A thrown object's own toString supplies the text, so read it here.
			return fmt.Errorf("%w", err)
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("JavaScript metadata timed out after %s: %w", timeout, err)
	}
	return err
}

func (j *JSRuleFunction) GetSchema() model.RuleFunctionSchema {
	schema, _ := j.GetSchemaWithError()
	if schema.Name == "" {
		schema.Name = j.ruleName
	}
	return schema
}

// GetSchemaWithError evaluates bounded metadata without hiding script failures.
// Strict execution uses this method; GetSchema preserves its legacy fallback.
func (j *JSRuleFunction) GetSchemaWithError() (model.RuleFunctionSchema, error) {
	j.l.Lock()
	defer j.l.Unlock()
	var decoded model.RuleFunctionSchema
	err := j.runMetadata(func() error {
		if !j.scriptParsed {
			if err := j.runScriptUnsafe(); err != nil {
				return err
			}
		}
		schemaFunc, ok := goja.AssertFunction(j.runtime.Get("getSchema"))
		if !ok {
			return fmt.Errorf("getSchema function not found")
		}
		schema, err := schemaFunc(goja.Undefined())
		if err != nil {
			return err
		}
		if err := mapstructure.Decode(schema.Export(), &decoded); err != nil {
			return err
		}
		if decoded.Name == "" {
			return fmt.Errorf("getSchema must return a nonempty name")
		}
		return nil
	})
	return decoded, err
}

func (j *JSRuleFunction) CheckScript() error {
	j.l.Lock()
	defer j.l.Unlock()
	return j.runMetadata(func() error {
		if !j.scriptParsed {
			if err := j.runScriptUnsafe(); err != nil {
				return err
			}
		}
		if _, ok := goja.AssertFunction(j.runtime.Get("runRule")); !ok {
			return fmt.Errorf("runRule function not found")
		}
		return nil
	})
}

func (j *JSRuleFunction) RunRule(nodes []*yaml.Node, ruleContext model.RuleFunctionContext) []model.RuleFunctionResult {
	// check if batch mode is enabled - if so, pass all nodes at once
	if vacuumUtils.IsBatchMode(ruleContext.Options) {
		return j.runBatch(nodes, ruleContext)
	}

	var firstNode *yaml.Node
	if len(nodes) > 0 {
		firstNode = nodes[0]
	}

	// per-node invocation (default behavior)
	// each rule needs its own runtime because these functions may run concurrently.
	// the same runtime would become polluted with a shared state.
	rt := buildVM(j.folder)

	loop := eventloop.New(rt)

	// register fetch() function with configuration from rule context (or secure defaults)
	fetchModule, fetchErr := fetch.NewFetchModuleFromConfig(loop, ruleContext.FetchConfig)
	if fetchErr != nil {
		return j.createErrorResult(
			fmt.Sprintf("Failed to configure fetch() for JavaScript function '%s': %s", j.ruleName, fetchErr.Error()),
			firstNode, ruleContext)
	}
	fetchModule.Register()

	var results []model.RuleFunctionResult
	for _, node := range nodes {
		functionResults, err := j.runNode(rt, loop, node, ruleContext)
		if err != nil {
			return j.createErrorResult(err.Error(), node, ruleContext)
		}
		results = append(results, functionResults...)
	}
	return results
}

// runNode runs the script and its runRule function for one node. Each node gets a
// fresh timeout, which prevents a cumulative timeout across all nodes. Everything
// that can reach JavaScript is inside it: the script's top level, setters and
// getters on its globals, runRule, and reading the results.
func (j *JSRuleFunction) runNode(rt *goja.Runtime, loop *eventloop.EventLoop, node *yaml.Node, ruleContext model.RuleFunctionContext) ([]model.RuleFunctionResult, error) {
	ctx, cancel := j.invocationContext(ruleContext)
	defer cancel()

	var results []model.RuleFunctionResult
	err := eventloop.Interruptible(ctx, rt, func() error {
		enc := decodeNodeForJS(node)

		if err := rt.Set("context", ruleContext); err != nil {
			return fmt.Errorf("Unable to set context in JavaScript function: '%s': %w", j.ruleName, err)
		}

		// A script can throw and still define runRule, so only a stopped script ends here.
		_, _ = rt.RunString(j.script)
		if ctx.Err() != nil {
			return ctx.Err()
		}

		for name, function := range j.coreFunctions {
			if err := rt.Set(fmt.Sprintf("vacuum_%s", name), function); err != nil {
				return fmt.Errorf("Unable to set core vacuum function '%s': '%s': %w", name, j.ruleName, err)
			}
		}

		runRuleFn, ok := goja.AssertFunction(rt.Get("runRule"))
		if !ok {
			return fmt.Errorf("'runRule' is not defined as a JavaScript function: '%s'", j.ruleName)
		}

		runtimeValue := rt.ToValue(enc)
		if ruleContext.MissingValue {
			runtimeValue = goja.Undefined()
		}
		ruleOutput, err := loop.Run(ctx, func(vm *goja.Runtime) (goja.Value, error) {
			return runRuleFn(goja.Undefined(), runtimeValue)
		})
		if err != nil {
			var jsErr *goja.Exception
			if errors.As(err, &jsErr) {
				return fmt.Errorf("Unable to execute JavaScript function: '%s': %s", j.ruleName, jsErr.Value().String())
			}
			return fmt.Errorf("JavaScript function '%s' failed: %w", j.ruleName, err)
		}

		if results, err = j.extractResults(ruleOutput, node, ruleContext); err != nil {
			return fmt.Errorf("Unable to extract results from JavaScript function: '%s': %w", j.ruleName, err)
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("JavaScript function '%s' timed out after %v", j.ruleName, j.getTimeout(ruleContext))
	}
	return results, err
}

// extractResults handles both synchronous values and Promise results
func (j *JSRuleFunction) extractResults(value goja.Value, node *yaml.Node, ruleContext model.RuleFunctionContext) ([]model.RuleFunctionResult, error) {
	exported, err := eventloop.ExtractPromiseValue(value)
	if err != nil {
		return nil, err
	}

	var functionResults []model.RuleFunctionResult
	if err := mapstructure.Decode(exported, &functionResults); err != nil {
		return nil, fmt.Errorf("unable to decode results: %w", err)
	}

	// populate node information for each result
	for i := range functionResults {
		populateJSResultDefaults(&functionResults[i], node, nil, ruleContext)
	}

	return functionResults, nil
}

// runBatch executes the JS function with all nodes at once (batch mode)
func (j *JSRuleFunction) runBatch(nodes []*yaml.Node, ruleContext model.RuleFunctionContext) []model.RuleFunctionResult {
	if len(nodes) == 0 {
		return nil
	}

	rt := buildVM(j.folder)
	loop := eventloop.New(rt)

	// register fetch
	fetchModule, fetchErr := fetch.NewFetchModuleFromConfig(loop, ruleContext.FetchConfig)
	if fetchErr != nil {
		return j.createErrorResult(
			fmt.Sprintf("Failed to configure fetch() for batch: %s", fetchErr.Error()),
			nodes[0], ruleContext)
	}
	fetchModule.Register()

	ctx, cancel := j.invocationContext(ruleContext)
	defer cancel()

	// build batch input with tracking for result mapping
	nodeInfos := make([]batchNodeInfo, len(nodes))
	batchInputs := make([]map[string]interface{}, 0, len(nodes))

	for i, node := range nodes {
		decoded := decodeNodeForJS(node)

		// get origin from index (handles multi-file specs via rolodex)
		var origin *index.NodeOrigin
		if ruleContext.Index != nil {
			origin = ruleContext.Index.FindNodeOrigin(node)
		}

		nodeInfos[i] = batchNodeInfo{node: node, origin: origin}
		batchInputs = append(batchInputs, map[string]interface{}{
			"value": decoded,
			"index": i,
		})
	}

	// Everything that can reach JavaScript stops at the deadline, as in runNode.
	var exported any
	err := eventloop.Interruptible(ctx, rt, func() error {
		// setup runtime and get runRule function
		if err := rt.Set("context", ruleContext); err != nil {
			return fmt.Errorf("Unable to set context in batch: %w", err)
		}

		if _, err := rt.RunString(j.script); err != nil {
			return fmt.Errorf("Unable to run script in batch: %w", err)
		}

		for name, function := range j.coreFunctions {
			if err := rt.Set(fmt.Sprintf("vacuum_%s", name), function); err != nil {
				return fmt.Errorf("Unable to set core vacuum function '%s': '%s': %w", name, j.ruleName, err)
			}
		}

		runRuleFn, ok := goja.AssertFunction(rt.Get("runRule"))
		if !ok {
			return errors.New("'runRule' is not defined as a JavaScript function")
		}

		// single invocation with all inputs
		runtimeValue := rt.ToValue(batchInputs)
		ruleOutput, err := loop.Run(ctx, func(vm *goja.Runtime) (goja.Value, error) {
			return runRuleFn(goja.Undefined(), runtimeValue)
		})
		if err != nil {
			return fmt.Errorf("Batch function failed: %w", err)
		}

		// extract the value, handling Promises
		if exported, err = eventloop.ExtractPromiseValue(ruleOutput); err != nil {
			return fmt.Errorf("Failed to extract batch results: %w", err)
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("Batch function timed out after %v", j.getTimeout(ruleContext))
	}
	if err != nil {
		return j.createErrorResult(err.Error(), nodes[0], ruleContext)
	}
	return j.batchResults(exported, nodeInfos, ruleContext)
}

// batchResults handles exported batch mode results with deterministic `input.index` matching.
// Batch mode requires each result to include the original input object for node mapping.
func (j *JSRuleFunction) batchResults(
	exported any,
	nodeInfos []batchNodeInfo,
	ruleContext model.RuleFunctionContext,
) []model.RuleFunctionResult {
	if len(nodeInfos) == 0 {
		return nil
	}

	// results should be an array of objects with {message, input, ...}
	exportedArr, ok := exported.([]interface{})
	if !ok {
		return j.createErrorResult(
			"Batch function must return an array of results",
			nodeInfos[0].node, ruleContext)
	}

	var functionResults []model.RuleFunctionResult
	for itemIdx, item := range exportedArr {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			functionResults = append(functionResults, j.createErrorResult(fmt.Sprintf("Batch result at position %d is not an object", itemIdx), nodeInfos[0].node, ruleContext)...)
			continue
		}

		// extract index from input object, batch mode requires returning the original input for deterministic node mapping
		nodeIdx := -1 // Invalid by default
		if inputObj, hasInput := itemMap["input"]; hasInput {
			if inputMap, ok := inputObj.(map[string]interface{}); ok {
				switch idx := inputMap["index"].(type) {
				case float64:
					nodeIdx = int(idx)
				case int64:
					nodeIdx = int(idx)
				case int:
					nodeIdx = idx
				}
			}
			delete(itemMap, "input") // Remove before mapstructure decode
		}

		// validate index
		if nodeIdx < 0 || nodeIdx >= len(nodeInfos) {
			functionResults = append(functionResults, j.createErrorResult(fmt.Sprintf("Batch result at position %d missing valid 'input' object with 'index' field (batch mode requires returning the input)", itemIdx), nodeInfos[0].node, ruleContext)...)
			continue
		}

		var result model.RuleFunctionResult
		if err := mapstructure.Decode(itemMap, &result); err != nil {
			functionResults = append(functionResults, j.createErrorResult(fmt.Sprintf("Failed to decode batch result at position %d: %s", itemIdx, err.Error()), nodeInfos[0].node, ruleContext)...)
			continue
		}

		// populate node info from matched nodeInfo (includes origin from rolodex)
		info := nodeInfos[nodeIdx]
		populateJSResultDefaults(&result, info.node, info.origin, ruleContext)

		functionResults = append(functionResults, result)
	}

	return functionResults
}

// decodeNodeForJS converts a YAML node into a JS-friendly value.
func decodeNodeForJS(node *yaml.Node) interface{} {
	var decoded interface{}
	_ = node.Decode(&decoded)
	return decoded
}
