// Copyright 2020-2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// https://quobix.com/vacuum/ | https://pb33f.io
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
)

// RuleTimeoutError reports a rule whose incomplete output was discarded.
type RuleTimeoutError struct {
	RuleId  string
	Timeout time.Duration
}

// Error identifies the rule and the time allowed for it to complete.
func (e *RuleTimeoutError) Error() string {
	return fmt.Sprintf("rule %s timed out after %v; increase --timeout to allow more time", e.RuleId, e.Timeout)
}

type ruleContextBuilder func(rule *model.Rule) ruleContext

type ruleContextOutcome uint8

const (
	ruleContextUnknown ruleContextOutcome = iota
	ruleContextCompleted
	ruleContextTimedOut
	ruleContextCancelled
)

type ruleContextResult struct {
	evidence *RuleEvidence

	index          int
	outcome        ruleContextOutcome
	ruleResults    []model.RuleFunctionResult
	ignoredResults []model.RuleFunctionResult
	fixedResults   []model.RuleFunctionResult
	errors         []error
}

type ruleJob struct {
	index int
	rule  *model.Rule
}

func runRuleContexts(
	control *executionControl,
	execution *RuleSetExecution,
	rules []*model.Rule,
	logger *slog.Logger,
	buildContext ruleContextBuilder,
) ([]model.RuleFunctionResult, []model.RuleFunctionResult, []model.RuleFunctionResult, []error) {
	var ruleResults []model.RuleFunctionResult
	var ignoredResults []model.RuleFunctionResult
	var fixedResults []model.RuleFunctionResult
	var errs []error

	prepareEvidence(control, execution)
	if execution == nil || len(rules) == 0 {
		return ruleResults, ignoredResults, fixedResults, errs
	}
	if execution.Timeout <= 0 {
		execution.Timeout = time.Second * 5
	}
	if execution.NodeLookupTimeout <= 0 {
		execution.NodeLookupTimeout = time.Millisecond * 500
	}

	workerCount := ruleConcurrencyLimit(len(rules), control.MaxRuleConcurrency())
	jobs := make(chan ruleJob)
	completedResults := make(chan ruleContextResult, len(rules))
	var workers sync.WaitGroup

	for i := 0; i < workerCount; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-control.Done():
					return
				case job, ok := <-jobs:
					if !ok {
						return
					}
					// The receive and cancellation may become ready together.
					// Do not start the rule if cancellation already won.
					select {
					case <-control.Done():
						return
					default:
					}
					result := executeRuleContext(control, execution, job.rule, logger, buildContext)
					if result.outcome == ruleContextCancelled {
						return
					}

					result.index = job.index
					completedResults <- result
				}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for i, rule := range rules {
			select {
			case <-control.Done():
				return
			case jobs <- ruleJob{index: i, rule: rule}:
			}
		}
	}()

	go func() {
		workers.Wait()
		close(completedResults)
	}()

	resultsByRule := make([]ruleContextResult, len(rules))
	for result := range completedResults {
		resultsByRule[result.index] = result
	}
	if control.evidence != nil {
		byID := make(map[string]int, len(control.evidence.Rules))
		for i, item := range control.evidence.Rules {
			byID[item.RuleID] = i
		}
		for i, rule := range rules {
			item := RuleEvidence{RuleID: evidenceRuleID(execution, rule), Status: "cancelled", Reason: "execution cancelled", Selectors: []SelectorEvidence{}}
			result := resultsByRule[i]
			if result.evidence != nil {
				item = *result.evidence
			}
			if result.outcome == ruleContextTimedOut {
				item.Status = "timed_out"
				item.Reason = "rule timeout"
			}
			if pos, ok := byID[item.RuleID]; ok {
				control.evidence.Rules[pos] = item
			}
		}
	}
	for _, result := range resultsByRule {
		if result.outcome != ruleContextCompleted && result.outcome != ruleContextTimedOut {
			continue
		}
		ruleResults = append(ruleResults, result.ruleResults...)
		ignoredResults = append(ignoredResults, result.ignoredResults...)
		fixedResults = append(fixedResults, result.fixedResults...)
		errs = append(errs, result.errors...)
	}
	return ruleResults, ignoredResults, fixedResults, errs
}

func ruleConcurrencyLimit(ruleCount, configuredMaximum int) int {
	if ruleCount <= 0 {
		return 0
	}
	if ruleCount < configuredMaximum {
		return ruleCount
	}
	return configuredMaximum
}

func executeRuleContext(
	control *executionControl,
	execution *RuleSetExecution,
	rule *model.Rule,
	logger *slog.Logger,
	buildContext ruleContextBuilder,
) ruleContextResult {
	ctx := buildContext(rule)
	if ctx.logger == nil {
		ctx.logger = logger
	}

	timeoutCtx, ruleCancel := context.WithTimeout(control.Context(), execution.Timeout)
	defer ruleCancel()
	doneChan := make(chan struct{})

	localResults := []model.RuleFunctionResult{}
	localIgnored := []model.RuleFunctionResult{}
	localFixed := []model.RuleFunctionResult{}
	localErrs := []error{}
	localCtx := ctx
	localCtx.reportFunctionErrors = control.reportFunctionErrors
	if control.evidence != nil {
		localCtx.evidence = &RuleEvidence{RuleID: evidenceRuleID(execution, rule), Status: "completed", Resolved: ctx.resolvedExecution, Selectors: []SelectorEvidence{}}
		localCtx.sampleLimit = control.evidence.SampleLimit
	}
	localCtx.ruleResults = &localResults
	localCtx.ignoredResults = &localIgnored
	localCtx.fixedResults = &localFixed
	localCtx.errors = &localErrs
	runGuard := &ruleRunGuard{}
	localCtx.runGuard = runGuard
	localCtx.executionContext = timeoutCtx
	localCtx.autoFixGate = control.AutoFixGate()

	completed := func() ruleContextResult {
		if localCtx.evidence != nil {
			localCtx.evidence.Findings = len(localResults)
			localCtx.evidence.Ignored = len(localIgnored)
			localCtx.evidence.Fixed = len(localFixed)
			if len(localErrs) > 0 {
				localCtx.evidence.Status = "error"
				localCtx.evidence.Reason = localErrs[0].Error()
			}
		}
		return ruleContextResult{
			outcome:        ruleContextCompleted,
			evidence:       localCtx.evidence,
			ruleResults:    localResults,
			ignoredResults: localIgnored,
			fixedResults:   localFixed,
			errors:         localErrs,
		}
	}

	execution.ruleWaitGroup.Add(1)
	execution.activeRuleWorkers.Add(1)
	go func() {
		defer func() {
			// Publish completion only after the worker has released its ownership.
			execution.activeRuleWorkers.Add(-1)
			execution.ruleWaitGroup.Done()
			close(doneChan)
		}()
		runRule(localCtx)
	}()
	select {
	case <-timeoutCtx.Done():
		// Prefer a rule that has already crossed its complete boundary when
		// completion and cancellation become observable together.
		select {
		case <-doneChan:
			return completed()
		default:
		}
		if runGuard.abandon() {
			// Once the bounded auto-fix publication phase starts, wait for it to
			// finish so returned fixed results and ModifiedSpec cannot diverge.
			<-doneChan
			return completed()
		}
		if control.Err() != nil {
			// runRule is not cancellable; it may finish after this call returns.
			// Its output remains isolated in these private local slices.
			return ruleContextResult{outcome: ruleContextCancelled}
		}
		if ctx.logger != nil {
			ctx.logger.Error("Rule timed out, skipping", "rule", rule.Id, "timeout", execution.Timeout)
		}
		// runRule is not cancellable; on timeout its goroutine may finish later,
		// writing only to these orphaned local slices.
		return ruleContextResult{
			outcome: ruleContextTimedOut,
			errors:  []error{&RuleTimeoutError{RuleId: rule.Id, Timeout: execution.Timeout}},
		}
	case <-doneChan:
		return completed()
	}
}

func applicableRulesForFormat(ruleSet *rulesets.RuleSet, format string) []*model.Rule {
	if ruleSet == nil {
		return nil
	}
	applicable := make([]*model.Rule, 0, len(ruleSet.Rules))
	for _, rule := range ruleSet.Rules {
		if rule != nil && ruleAppliesToFormat(ruleSet, rule, format) {
			applicable = append(applicable, rule)
		}
	}
	sort.SliceStable(applicable, func(i, j int) bool {
		return applicable[i].Id < applicable[j].Id
	})
	return applicable
}

// ruleAppliesToFormat reports whether rule runs on a document of format.
func ruleAppliesToFormat(ruleSet *rulesets.RuleSet, rule *model.Rule, format string) bool {
	ruleFormats := applicableRuleFormats(ruleSet, rule)
	if len(ruleFormats) == 0 && ruleSet.Contract != model.OpenLintV1Draft && model.FormatMatches(model.AsyncAPI3, format) {
		return false
	}
	if len(ruleFormats) == 0 || (format == "" && ruleSet.Executable == nil && ruleSet.Contract != model.OpenLintV1Draft) {
		return true
	}
	for _, ruleFormat := range ruleFormats {
		if ruleSet.MatchesFormat(ruleFormat, format) {
			return true
		}
	}
	return false
}

func applicableRuleFormats(ruleSet *rulesets.RuleSet, rule *model.Rule) []string {
	if ruleSet != nil && ruleSet.Contract == model.OpenLintV1Draft {
		return rule.Formats
	}
	if len(rule.Formats) > 0 {
		return rule.Formats
	}
	if ruleSet != nil && len(ruleSet.Formats) > 0 {
		return ruleSet.Formats
	}
	return nil
}

func resolveExecutionAliases(ruleSet *rulesets.RuleSet, format string, logger *slog.Logger) map[string][]string {
	if ruleSet == nil || ruleSet.ParsedAliases == nil {
		return nil
	}
	resolved := rulesets.ResolveAliasesWithMatcher(ruleSet.ParsedAliases, format, ruleSet.MatchesFormat)
	expanded, err := rulesets.ExpandAliasReferences(resolved)
	if err != nil {
		if logger != nil {
			logger.Error("alias expansion error", "error", err)
		}
		return nil
	}
	return expanded
}
