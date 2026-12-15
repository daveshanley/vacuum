// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// The document schema warm-up reads the unresolved SpecInfo, and the caller releases that SpecInfo once the run
// returns. A run cancelled while the warm-up runs must still wait for it, or the release races with the read.
func TestPrepareDocumentSchema_FinishesBeforeACancelledRunReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started, finished atomic.Bool
	original := prepareDocumentSchemaValidation
	prepareDocumentSchemaValidation = func(info *datamodel.SpecInfo) {
		started.Store(true)
		cancel()
		time.Sleep(50 * time.Millisecond)
		original(info)
		finished.Store(true)
	}
	defer func() { prepareDocumentSchemaValidation = original }()

	result := ApplyRulesToRuleSetWithOptions(&RuleSetExecution{
		RuleSet:     rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet(),
		Spec:        []byte("openapi: 3.1.0\ninfo:\n  title: t\n  version: 1.0.0\npaths: {}\n"),
		SilenceLogs: true,
	}, &ExecutionOptions{Context: ctx})

	require.True(t, started.Load(), "the warm-up ran")
	assert.True(t, finished.Load(), "the run returned before the warm-up finished")
	assert.ErrorIs(t, errorsJoined(result.Errors), context.Canceled)
	result.ReleaseOwnedResources()
}

func errorsJoined(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
