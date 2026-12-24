// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package cmd

import (
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/utils"
	wcModel "github.com/pb33f/libopenapi/what-changed/model"
)

func buildIgnoreFilterOptions(
	specBytes []byte,
	executionResult *motor.RuleSetExecutionResult,
	lookupTimeoutFlag int,
) utils.IgnoreMatcherOptions {
	options := utils.IgnoreMatcherOptions{
		SpecBytes:     specBytes,
		LookupTimeout: time.Duration(lookupTimeoutFlag) * time.Millisecond,
	}
	if executionResult != nil && executionResult.RuleSetExecution != nil {
		options.RootNode = executionResult.RuleSetExecution.CanonicalDocument
	}
	return options
}

func generateFilteredChangeViolations(
	changes *wcModel.DocumentChanges,
	opts utils.ChangeViolationOptions,
	ignored model.IgnoredItems,
	filterOptions utils.IgnoreMatcherOptions,
) []*model.RuleFunctionResult {
	results := utils.GenerateChangeViolations(changes, opts)
	breakingPaths := ignored[utils.RuleIDBreakingChange]
	changePaths := ignored[utils.RuleIDAPIChange]
	if len(results) == 0 || (len(breakingPaths) == 0 && len(changePaths) == 0) {
		return results
	}
	return utils.FilterIgnoredResultsPtrWithOptions(results, model.IgnoredItems{
		utils.RuleIDBreakingChange: breakingPaths,
		utils.RuleIDAPIChange:      changePaths,
	}, filterOptions)
}
