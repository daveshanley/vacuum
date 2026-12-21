// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package rulesets

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/pb33f/testify/require"
)

func TestOpenLintRedefinitionUsesSelectorScope(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"base.yaml": `aliases: {Subject: ['$.info']}
rules:
  r: {given: '#Subject', message: inherited, then: {function: truthy}}
  untouched: {given: '#Subject', then: {function: truthy}}
`,
		"middle.yaml": `extends: ./base.yaml
aliases: {Subject: ['$.contact']}
rules:
  r: {given: ['#Subject.title', '$.other'], then: {function: truthy}}
`,
		"rules.yaml": `extends: [./base.yaml, ./middle.yaml]
aliases: {Subject: ['$.license']}
rules: {r: error, untouched: true}
`,
	})
	prepared, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.NoError(t, err)
	for _, view := range []*RuleSet{rs, prepared} {
		require.Equal(t, []string{"$.contact.title", "$.other"}, view.Rules["r"].Given)
		require.Equal(t, "inherited", view.Rules["r"].Message)
		require.Equal(t, "error", view.Rules["r"].Severity)
		require.Equal(t, []string{"$.info"}, view.Rules["untouched"].Given)
	}
}
