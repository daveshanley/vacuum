// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package repair

import (
	"encoding/json"
	"testing"

	"github.com/pb33f/testify/require"
)

// An example that passed its check covers a finding in its own place, around it, or below it, and no other.
func TestValidateReviewedExamplesCoversTargets(t *testing.T) {
	source := []byte("openapi: 3.1.0\ncomponents:\n  schemas:\n    Pet:\n      type: object\n      example:\n        name: Rex\n    Pets:\n      type: array\n")
	for pointer, covered := range map[string]bool{
		"":                                     true,
		"/components/schemas/Pet":              true,
		"/components/schemas/Pet/example":      true,
		"/components/schemas/Pet/example/name": true,
		"/components/schemas/Pets":             false,
		"/components/schemas/Pet/examples":     false,
		"/components/schemas/Pet/type":         false,
	} {
		t.Run(pointer, func(t *testing.T) {
			err := ValidateReviewedExamples(source, Plan{
				Targets:    []Target{{RuleID: "oas3-missing-example", Pointer: pointer}},
				Operations: []Operation{{Op: "add", Path: "/components/schemas/Pet/example", Value: json.RawMessage(`{"name":"Rex"}`)}},
			})
			if covered {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "cannot be validated")
			}
		})
	}
}
