// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"context"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/require"
)

// Properties that are renamed and given an example in one selection: the two fixes are for the same place, and
// the plan has room for one of them.
const clashSource = `openapi: 3.1.0
info:
  title: Clash
  version: 1.0.0
  description: A contract whose fixes clash.
paths:
  /things:
    get:
      operationId: listThings
      description: Lists things.
      responses:
        '200':
          description: The things.
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Thing'
components:
  schemas:
    Thing:
      type: object
      description: A thing.
      properties:
        has_wheels:
          type: boolean
          description: Whether it has wheels.
        has_doors:
          type: boolean
          description: Whether it has doors.
`

func clashReview(t *testing.T) (*FixReview, []FixChoice) {
	t.Helper()
	builtins := rulesets.GetAllBuiltInRules()
	rules := map[string]*model.Rule{"camel-case-properties": builtins["camel-case-properties"], "oas3-missing-example": builtins["oas3-missing-example"]}
	execution := &motor.RuleSetExecution{Spec: []byte(clashSource), SpecFileName: "clash.yaml", SilenceLogs: true, RuleSet: &rulesets.RuleSet{Rules: rules}}
	review, err := NewFixReview(execution, &motor.ExecutionOptions{Context: context.Background()})
	require.NoError(t, err)
	var choices []FixChoice
	for _, option := range review.Options() {
		if option.Available {
			choices = append(choices, FixChoice{Index: option.Index})
		}
	}
	return review, choices
}

func TestPreviewNamesEveryFixThatClashes(t *testing.T) {
	review, choices := clashReview(t)
	defer review.Close()
	options := review.Options()
	renames, examples := 0, 0
	for _, choice := range choices {
		switch options[choice.Index].Result.RuleId {
		case "camel-case-properties":
			renames++
		case "oas3-missing-example":
			examples++
		}
	}
	require.Equal(t, 2, renames)
	require.GreaterOrEqual(t, examples, 2)

	_, err := review.Preview(choices)
	var selected *FixSelectionError
	require.ErrorAs(t, err, &selected)
	require.ErrorContains(t, err, "selected fix cannot be applied together")
	// The plan has a place for the examples and none for the renames. Both renames are named at once, not only
	// the first.
	apart := make(map[int]bool)
	var places []string
	for _, index := range selected.Indexes {
		require.Equal(t, "camel-case-properties", options[index].Result.RuleId)
		apart[index] = true
		places = append(places, options[index].Pointer)
	}
	require.ElementsMatch(t, []string{"/components/schemas/Thing/properties/has_wheels", "/components/schemas/Thing/properties/has_doors"}, places)

	// Without them the rest verifies in one more pass.
	var rest []FixChoice
	for _, choice := range choices {
		if !apart[choice.Index] {
			rest = append(rest, choice)
		}
	}
	preview, err := review.Preview(rest)
	require.NoError(t, err)
	defer preview.Close()
	require.Contains(t, string(preview.Candidate), "example")
	require.Contains(t, string(preview.Candidate), "has_wheels")
}

func TestCandidateIsThePreviewsDocumentWithoutALint(t *testing.T) {
	review, choices := clashReview(t)
	defer review.Close()
	options := review.Options()
	var renames []FixChoice
	for _, choice := range choices {
		if options[choice.Index].Result.RuleId == "camel-case-properties" {
			renames = append(renames, choice)
		}
	}
	preview, err := review.Preview(renames)
	require.NoError(t, err)
	defer preview.Close()
	candidate, err := review.Candidate(renames)
	require.NoError(t, err)
	require.Equal(t, string(preview.Candidate), string(candidate))

	// One fix alone is the part of the selection it makes.
	one, err := review.Candidate(renames[:1])
	require.NoError(t, err)
	require.NotEqual(t, string(candidate), string(one))
	require.NotEqual(t, clashSource, string(one))

	// It refuses what a preview refuses to plan, and nothing once the review is closed.
	_, err = review.Candidate(nil)
	require.Error(t, err)
	_, err = review.Candidate(choices)
	var selected *FixSelectionError
	require.ErrorAs(t, err, &selected)
	review.Close()
	_, err = review.Candidate(renames)
	require.ErrorContains(t, err, "closed")
}

// Two findings can be at one place. Leaving out one of them would only make the other clash the next time.
func TestPreviewNamesEveryFindingOfAFixThatClashes(t *testing.T) {
	review, choices := clashReview(t)
	defer review.Close()
	var want []int
	for _, choice := range choices {
		if option := review.choices[choice.Index]; option.Result.RuleId == "camel-case-properties" {
			again := len(review.choices)
			option.Index = again
			review.choices = append(review.choices, option)
			review.findings = append(review.findings, review.findings[choice.Index])
			choices = append(choices, FixChoice{Index: again})
			want = append(want, choice.Index, again)
		}
	}
	require.Len(t, want, 4)
	_, err := review.Preview(choices)
	var selected *FixSelectionError
	require.ErrorAs(t, err, &selected)
	require.ElementsMatch(t, want, selected.Indexes)
}
