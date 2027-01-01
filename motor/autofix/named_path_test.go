// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/plugin/javascript"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

// A repair targets the node the rule selected, even when the finding is shown at a path its function named, in
// this file or another.
func TestPluginRepairTargetsTheGivenNodeOfAFindingWithANamedPath(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pet.yaml"), []byte("type: object\ndescription: a pet\n"), 0o600))
	spec := []byte("openapi: 3.1.0\ninfo:\n  title: Bad\n  version: 1.0.0\npaths: {}\ncomponents:\n  schemas:\n    Pet:\n      $ref: ./pet.yaml\n")
	path := filepath.Join(dir, "root.yaml")
	require.NoError(t, os.WriteFile(path, spec, 0o600))
	for _, named := range []string{"$.info.version", "$.components.schemas.Pet.description"} {
		for _, resolved := range []bool{true, false} {
			t.Run(named+" "+strconv.FormatBool(resolved), func(t *testing.T) {
				function := javascript.NewJSRuleFunction("titleIsFixed", `
function getSchema() { return { name: "titleIsFixed" }; }
function runRule(input) {
  return input === "Fixed" ? [] : [{ message: "bad title", path: "`+named+`" }];
}`)
				rule := &model.Rule{Id: "plugin", Given: "$.info.title", Resolved: resolved, Severity: "warn", AutoFixFunction: "fix", Then: &model.RuleAction{Function: "titleIsFixed"}}
				e := &motor.RuleSetExecution{
					Spec: spec, SpecFileName: path, Base: dir, AllowLookup: true, SilenceLogs: true, ApplyAutoFixes: true,
					RuleSet:         &rulesets.RuleSet{Rules: map[string]*model.Rule{"plugin": rule}},
					CustomFunctions: map[string]model.RuleFunction{"titleIsFixed": function},
					AutoFixFunctions: map[string]model.AutoFixFunction{"fix": func(n, _ *yaml.Node, _ *model.RuleFunctionContext) (*yaml.Node, error) {
						n.Value = "Fixed"
						return n, nil
					}},
				}
				_, result := RunRepairs(e, nil, nil, true)
				defer result.ReleaseOwnedResources()
				require.Empty(t, result.Errors)
				require.Empty(t, result.RepairWarnings)
				require.Len(t, result.FixedResults, 1)
				require.Empty(t, result.Results)
				require.Contains(t, string(result.ModifiedSpec), "title: Fixed")
			})
		}
	}
}

// The two titles share a line, a column and a value, so only the file tells them apart.
func TestRepairFindingsKeepsTheFileOfTheGivenNodeOfAFindingWithANamedPath(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pet.yaml"), []byte("type: object\nx-info:\n  title: Bad\n"), 0o600))
	spec := []byte("openapi: 3.1.0\ninfo:\n  title: Bad\n  version: 1.0.0\npaths: {}\ncomponents:\n  schemas:\n    Pet:\n      $ref: ./pet.yaml\n")
	path := filepath.Join(dir, "root.yaml")
	require.NoError(t, os.WriteFile(path, spec, 0o600))
	for given, pointer := range map[string]string{
		"$.info.title": "/info/title",
		"$.components.schemas.Pet['x-info'].title": "",
	} {
		t.Run(given, func(t *testing.T) {
			function := javascript.NewJSRuleFunction("badTitle", `
function runRule() { return [{ message: "bad title", path: "$.info.version" }]; }`)
			rule := &model.Rule{Id: "plugin", Given: given, Resolved: true, Severity: "warn", Then: &model.RuleAction{Function: "badTitle"}}
			result := motor.ApplyRulesToRuleSet(&motor.RuleSetExecution{
				Spec: spec, SpecFileName: path, Base: dir, AllowLookup: true, SilenceLogs: true,
				RuleSet:         &rulesets.RuleSet{Rules: map[string]*model.Rule{"plugin": rule}},
				CustomFunctions: map[string]model.RuleFunction{"badTitle": function},
			})
			defer result.ReleaseOwnedResources()
			require.Empty(t, result.Errors)
			require.Len(t, result.Results, 1)
			require.Equal(t, 4, result.Results[0].StartNode.Line)
			findings, err := repairFindings(context.Background(), result.RuleSetExecution, result.Index, result.Results)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			require.Equal(t, pointer, findings[0].Pointer)
			require.Equal(t, pointer == "", findings[0].Unavailable != "")
		})
	}
}
