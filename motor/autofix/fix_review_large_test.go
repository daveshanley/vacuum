// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/require"
)

// largeReviewContract writes a contract of n paths in which every path, and the schemas it uses, has findings
// that recipes can fix. A linked contract refers to its schemas. One that is not linked holds no references, which
// is what the recipes that rename a path need.
func largeReviewContract(n int, linked bool) []byte {
	var b strings.Builder
	b.WriteString("openapi: 3.1.0\ninfo:\n  title: Large\n  version: 1.0.0\nservers:\n  - url: https://api.example.com/\npaths:\n")
	for i := 0; i < n; i++ {
		slash := ""
		if i%5 == 0 {
			slash = "/"
		}
		fmt.Fprintf(&b, "  /orderItems%d/{item_id}%s:\n    get:\n      operationId: get item %d\n      tags: [orders, orders]\n", i, slash, i)
		b.WriteString("      parameters:\n        - name: item_id\n          in: path\n          schema:\n            type: string\n            format: uuid\n")
		b.WriteString("      responses:\n        '200':\n          description: ok\n          content:\n            application/json:\n              schema:\n")
		if linked {
			fmt.Fprintf(&b, "                $ref: '#/components/schemas/OrderItem%d'\n", i)
		} else {
			b.WriteString("                type: object\n                properties:\n                  line_total:\n                    type: integer\n                    format: int32\n")
		}
	}
	b.WriteString("components:\n  schemas:\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "    OrderItem%d:\n      type: object\n      required: [order_id, order_id]\n      properties:\n", i)
		b.WriteString("        order_id:\n          type: string\n          format: uuid\n")
		b.WriteString("        item_state:\n          type: string\n          enum: [open, closed, open]\n")
		b.WriteString("        line_count:\n          type: integer\n          format: int32\n")
		b.WriteString("      example:\n        order_id: 550e8400-e29b-41d4-a716-446655440000\n        item_state: open\n        line_count: 1\n")
		if i%10 == 0 {
			fmt.Fprintf(&b, "    Spare%d:\n      type: string\n      format: date\n", i)
		}
	}
	return []byte(b.String())
}

func largeReviewExecution(n int, linked bool) *motor.RuleSetExecution {
	rules := rulesets.BuildDefaultRuleSets().GenerateOpenAPIDefaultRuleSet()
	return &motor.RuleSetExecution{SpecFileName: "large.yaml", SilenceLogs: true, Spec: largeReviewContract(n, linked), RuleSet: rules}
}

var largeReviewKinds = []struct {
	name   string
	linked bool
}{{"linked", true}, {"not linked", false}}

// A review must do about the same work for each path of a contract, however many paths there are. The test counts
// allocations, not time, so a busy machine cannot fail it.
func TestNewFixReviewGrowsWithTheContract(t *testing.T) {
	const small, times = 40, 4
	for _, kind := range largeReviewKinds {
		t.Run(kind.name, func(t *testing.T) {
			review := func(n int) (allocations uint64, available int) {
				execution := largeReviewExecution(n, kind.linked)
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				review, err := NewFixReview(execution, nil)
				runtime.ReadMemStats(&after)
				require.NoError(t, err)
				defer review.Close()
				for _, option := range review.Options() {
					if option.Available {
						available++
					}
				}
				return after.Mallocs - before.Mallocs, available
			}
			review(1) // Fills what the linter keeps for the whole process.
			smallWork, smallFixes := review(small)
			largeWork, largeFixes := review(small * times)
			t.Logf("%d paths: %d allocations, %d fixes; %d paths: %d allocations, %d fixes",
				small, smallWork, smallFixes, small*times, largeWork, largeFixes)
			require.Greater(t, largeFixes, smallFixes*(times-1), "the paths of a large contract must keep their fixes")
			require.Less(t, largeWork, smallWork*times*3/2, "the work for each path grows with the contract")
		})
	}
}

// Checking a fix must also cost about the same for each path. The contract has an error in every path that the
// check finds both before and after the fix.
func TestPreviewGrowsWithTheContract(t *testing.T) {
	const small, times = 100, 4
	preview := func(n int) uint64 {
		execution := largeReviewExecution(n, true)
		execution.Spec = bytes.ReplaceAll(execution.Spec, []byte("      operationId:"), []byte("      unknown: true\n      operationId:"))
		review, err := NewFixReview(execution, nil)
		require.NoError(t, err)
		defer review.Close()
		choices := availableFixes(review, "camel-case-properties")
		require.Len(t, choices, n*3)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		preview, err := review.Preview(choices)
		runtime.ReadMemStats(&after)
		require.NoError(t, err)
		defer preview.Close()
		require.Equal(t, n*3, preview.Fixed)
		return after.Mallocs - before.Mallocs
	}
	preview(1) // Fills what the linter keeps for the whole process.
	smallWork, largeWork := preview(small), preview(small*times)
	t.Logf("%d paths: %d allocations; %d paths: %d allocations", small, smallWork, small*times, largeWork)
	require.Less(t, largeWork, smallWork*times*3/2, "the work for each path grows with the contract")
}

// The validator attaches all of a document's errors to each of them. Each is one defect all the same.
func TestRepairIntegrityCountsEachSchemaErrorOnce(t *testing.T) {
	const operation = "    get:\n      unknown: true\n      responses:\n        '200':\n          description: ok\n"
	execution := largeReviewExecution(1, true)
	execution.Spec = []byte("openapi: 3.0.3\ninfo:\n  title: Errors\n  version: 1.0.0\npaths:\n  /a:\n" + operation + "  /b:\n" + operation + "  /c:\n" + operation)
	result := motor.ApplyRulesToRuleSetWithOptions(repairExecution(execution, execution.Spec), &motor.ExecutionOptions{ReportFunctionErrors: true})
	defer result.ReleaseOwnedResources()
	defects, err := repairIntegrityDefects(result)
	require.NoError(t, err)
	var places []string
	for _, defect := range defects {
		require.Equal(t, "schema", defect.kind)
		places = append(places, defect.pointer)
	}
	require.ElementsMatch(t, []string{"/paths/~1a/get", "/paths/~1b/get", "/paths/~1c/get"}, places)
}

func availableFixes(review *FixReview, rule string) []FixChoice {
	var choices []FixChoice
	for _, option := range review.Options() {
		if option.Available && !option.NeedsValue && option.Result.RuleId == rule {
			choices = append(choices, FixChoice{Index: option.Index})
		}
	}
	return choices
}

// A context can end at any stage of a review. Each time, the review must stop at once, say so, and leave nothing running.
func TestNewFixReviewStopsWhenItsContextEnds(t *testing.T) {
	// The stages are named by a function that is on the stack while they run.
	for _, stage := range []string{"motor.ApplyRulesToRuleSetWithOptions", "repair.BuiltinPlan", "repair.ReviewedPlan"} {
		t.Run(stage, func(t *testing.T) {
			execution := largeReviewExecution(600, true)
			before := runtime.NumGoroutine()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finished := make(chan struct{})
			ended := make(chan time.Time, 1)
			go func() {
				defer close(ended)
				stacks := make([]byte, 1<<20)
				for {
					select {
					case <-finished:
						return
					case <-time.After(time.Millisecond):
					}
					if strings.Contains(string(stacks[:runtime.Stack(stacks, true)]), "vacuum/"+stage) {
						ended <- time.Now()
						cancel()
						return
					}
				}
			}()
			review, err := NewFixReview(execution, &motor.ExecutionOptions{Context: ctx})
			returned := time.Now()
			close(finished)
			end, reached := <-ended
			require.True(t, reached, "the review never reached this stage")
			require.ErrorIs(t, err, context.Canceled)
			require.Nil(t, review)
			require.Less(t, returned.Sub(end), 2*time.Second)
			// Rules that were running when the context ended may need a moment to notice.
			for limit := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before && time.Now().Before(limit); {
				time.Sleep(time.Millisecond)
			}
			require.LessOrEqual(t, runtime.NumGoroutine(), before, "the review left goroutines behind")
		})
	}
}

// A time limit in the options counts as the end of the context.
func TestNewFixReviewStopsAtItsRunTimeout(t *testing.T) {
	review, err := NewFixReview(largeReviewExecution(600, true), &motor.ExecutionOptions{RunTimeout: 20 * time.Millisecond})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, review)
}

func BenchmarkNewFixReview(b *testing.B) {
	for _, kind := range largeReviewKinds {
		for _, n := range []int{300, 600, 1000} {
			b.Run(fmt.Sprintf("%s/%d paths", kind.name, n), func(b *testing.B) {
				execution := largeReviewExecution(n, kind.linked)
				b.ReportAllocs()
				for b.Loop() {
					review, err := NewFixReview(execution, nil)
					if err != nil {
						b.Fatal(err)
					}
					review.Close()
				}
				b.ReportMetric(float64(b.Elapsed().Microseconds())/float64(b.N)/float64(n), "µs/path")
			})
		}
	}
}

func BenchmarkFixReviewPreview(b *testing.B) {
	for _, n := range []int{300, 600, 1000} {
		b.Run(fmt.Sprintf("%d paths", n), func(b *testing.B) {
			review, err := NewFixReview(largeReviewExecution(n, true), nil)
			if err != nil {
				b.Fatal(err)
			}
			defer review.Close()
			choices := availableFixes(review, "camel-case-properties")
			b.ReportAllocs()
			for b.Loop() {
				preview, err := review.Preview(choices)
				if err != nil {
					b.Fatal(err)
				}
				preview.Close()
			}
			b.ReportMetric(float64(b.Elapsed().Microseconds())/float64(b.N)/float64(n), "µs/path")
		})
	}
}
