// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/repair"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/require"
)

const proposalSource = `{"openapi":"3.0.3","info":{"title":"Test","version":"1","description":"A test API."},"paths":{"/a":{"get":{"description":"Lists every a.","responses":{"200":{"description":"ok"}}}}}}`

func proposalReview(t *testing.T, ctx context.Context) (*FixReview, FixOption) {
	t.Helper()
	builtins := rulesets.GetAllBuiltInRules()
	rules := map[string]*model.Rule{"operation-4xx-response": builtins["operation-4xx-response"], "operation-description": builtins["operation-description"]}
	execution := &motor.RuleSetExecution{Spec: []byte(proposalSource), SpecFileName: "proposal.json", SilenceLogs: true, RuleSet: &rulesets.RuleSet{Rules: rules}}
	review, err := NewFixReview(execution, &motor.ExecutionOptions{Context: ctx})
	require.NoError(t, err)
	options := review.Options()
	require.Len(t, options, 1)
	require.Equal(t, "operation-4xx-response", options[0].Result.RuleId)
	return review, options[0]
}

func TestPreviewProposalsVerifiesSuppliedOperations(t *testing.T) {
	review, option := proposalReview(t, context.Background())
	defer review.Close()
	// No recipe covers this finding, yet it has an authored location to repair.
	require.False(t, option.Available)
	require.Equal(t, "/paths/~1a/get/responses", option.Pointer)
	response := json.RawMessage(`{"description":"The request was not understood."}`)
	proposal := FixProposal{Index: option.Index, Operations: []repair.Operation{{Op: "add", Path: option.Pointer + "/400", Value: response}}}

	preview, err := review.PreviewProposals([]FixProposal{proposal}, FixOutputOptions{})
	require.NoError(t, err)
	defer preview.Close()
	require.Equal(t, 1, preview.Fixed)
	require.Empty(t, preview.Results)
	require.Contains(t, string(preview.Candidate), "The request was not understood.")
	require.Equal(t, 1, preview.Before.Warnings+preview.Before.Errors+preview.Before.Info+preview.Before.Hints)
	require.Equal(t, RepairImpactNoBreaking, preview.Impact.Status)

	overlay, err := review.PreviewProposals([]FixProposal{proposal}, FixOutputOptions{Overlay: true})
	require.NoError(t, err)
	defer overlay.Close()
	require.Contains(t, string(overlay.Overlay), "The request was not understood.")
}

func TestPreviewProposalsKeepsVerificationGates(t *testing.T) {
	review, option := proposalReview(t, context.Background())
	defer review.Close()

	// An edit that leaves the finding in place names the proposal that failed.
	unrelated := FixProposal{Index: option.Index, Operations: []repair.Operation{{Op: "add", Path: "/info/x-note", Value: json.RawMessage(`"n"`)}}}
	preview, err := review.PreviewProposals([]FixProposal{unrelated}, FixOutputOptions{})
	require.Nil(t, preview)
	var selected *FixSelectionError
	require.ErrorAs(t, err, &selected)
	require.Equal(t, []int{option.Index}, selected.Indexes)
	require.ErrorContains(t, err, "target remains")

	// Resolving the finding does not excuse a diagnostic the edit introduces.
	harmful := FixProposal{Index: option.Index, Operations: []repair.Operation{
		{Op: "add", Path: option.Pointer + "/400", Value: json.RawMessage(`{"description":"Bad request."}`)},
		{Op: "remove", Path: "/paths/~1a/get/description"},
	}}
	preview, err = review.PreviewProposals([]FixProposal{harmful}, FixOutputOptions{})
	require.Nil(t, preview)
	require.ErrorContains(t, err, "repair introduces diagnostic operation-description")
}

func TestPreviewProposalsRejectsMalformedProposals(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	review, option := proposalReview(t, ctx)
	value := json.RawMessage(`{"description":"Bad request."}`)
	with := func(operations ...repair.Operation) []FixProposal {
		return []FixProposal{{Index: option.Index, Operations: operations}}
	}
	valid := repair.Operation{Op: "add", Path: option.Pointer + "/400", Value: value}
	for name, check := range map[string]struct {
		proposals []FixProposal
		message   string
	}{
		"none":          {nil, "supply at least one proposal"},
		"negative":      {[]FixProposal{{Index: -1, Operations: []repair.Operation{valid}}}, "invalid or repeated proposal -1"},
		"beyond":        {[]FixProposal{{Index: 1, Operations: []repair.Operation{valid}}}, "invalid or repeated proposal 1"},
		"repeated":      {append(with(valid), with(valid)...), "invalid or repeated proposal 0"},
		"no operations": {with(), "proposal 0 has no operations"},
		"move":          {with(repair.Operation{Op: "move", From: "/info/title", Path: "/info/summary"}), `unsupported proposal operation "move"`},
		"whole root":    {with(repair.Operation{Op: "replace", Path: "", Value: value}), "proposal path must be a JSON Pointer below the document root"},
		"not json":      {with(repair.Operation{Op: "add", Path: option.Pointer + "/400", Value: json.RawMessage(`{`)}), "proposal value must be valid JSON"},
		"no value":      {with(repair.Operation{Op: "replace", Path: option.Pointer + "/200"}), "proposal value must be valid JSON"},
		"missing place": {with(repair.Operation{Op: "remove", Path: "/paths/~1missing"}), ""},
	} {
		preview, err := review.PreviewProposals(check.proposals, FixOutputOptions{})
		require.Nil(t, preview, name)
		require.Error(t, err, name)
		if check.message != "" {
			require.ErrorContains(t, err, check.message, name)
		}
	}

	// A finding vacuum could not place in the source has nothing to edit.
	review.findings[option.Index].Unavailable = "source node not found"
	preview, err := review.PreviewProposals(with(valid), FixOutputOptions{})
	require.Nil(t, preview)
	require.ErrorContains(t, err, "finding has no authored location: source node not found")
	review.findings[option.Index].Unavailable = ""

	// Cancellation and a closed review decline before any candidate is built.
	cancel()
	preview, err = review.PreviewProposals(with(valid), FixOutputOptions{})
	require.Nil(t, preview)
	require.ErrorIs(t, err, context.Canceled)
	review.Close()
	preview, err = review.PreviewProposals(with(valid), FixOutputOptions{})
	require.Nil(t, preview)
	require.ErrorContains(t, err, "fix review is closed")
}
