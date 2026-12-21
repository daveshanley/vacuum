// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/daveshanley/vacuum/utils"
	vacuumreport "github.com/daveshanley/vacuum/vacuum-report"
	"github.com/pb33f/testify/require"
	"github.com/spf13/cobra"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpectralReportSourceByContract(t *testing.T) {
	const spec = "openapi: 3.0.3\ninfo: {title: Example, version: '1'}\npaths: {}\n"
	const rules = "rules: {r: {given: '$.info', then: {field: description, function: truthy}}}"
	for _, tc := range []struct {
		name                      string
		openLint, absolute, stdin bool
	}{
		{name: "native relative"},
		{name: "native absolute", absolute: true},
		{name: "OpenLint relative", openLint: true},
		{name: "OpenLint absolute", openLint: true, absolute: true},
		{name: "native stdin", stdin: true},
		{name: "OpenLint stdin", openLint: true, stdin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("rules.yaml", []byte(rules), 0600))
			require.NoError(t, os.WriteFile("api.yaml", []byte(spec), 0600))
			abs, err := filepath.Abs("api.yaml")
			require.NoError(t, err)
			cmd := GetSpectralReportCommand()
			cmd.PersistentFlags().Bool("openlint", false, "")
			cmd.PersistentFlags().StringP("ruleset", "r", "", "")
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			args := []string{"-r", "rules.yaml"}
			want := "api.yaml"
			if tc.openLint {
				args = append(args, "--openlint")
				want = abs
			}
			switch {
			case tc.stdin:
				cmd.SetIn(strings.NewReader(spec))
				args = append(args, "--stdin")
				want = "stdin"
			case tc.absolute:
				args = append(args, abs)
			default:
				args = append(args, "api.yaml")
			}
			cmd.SetArgs(args)
			require.NoError(t, cmd.Execute())
			data, err := os.ReadFile("vacuum-spectral-report.json")
			require.NoError(t, err)
			var results []struct{ Source string }
			require.NoError(t, json.Unmarshal(data, &results))
			require.Len(t, results, 1)
			require.Equal(t, want, results[0].Source)
		})
	}
}

func TestOpenLintOriginalAppliesOverridesToIdenticalFilesByName(t *testing.T) {
	t.Chdir(t.TempDir())
	spec := []byte("openapi: 3.0.3\ninfo: {title: Test, version: '1'}\npaths: {}\n")
	for _, file := range []string{"original.yaml", "current.yaml"} {
		require.NoError(t, os.WriteFile(file, spec, 0600))
	}
	require.NoError(t, os.WriteFile("base.yaml", []byte(`aliases: {A: ['$.absent']}
rules: {r: {given: '#A', then: {function: falsy}}}
overrides:
  - files: ['current.yaml']
    extends: []
    aliases: {A: ['$.info.title']}`), 0600))
	require.NoError(t, os.WriteFile("rules.yaml", []byte("extends: ./base.yaml\nrules: {}"), 0600))
	cmd := GetSpectralReportCommand()
	cmd.PersistentFlags().Bool("openlint", false, "")
	cmd.PersistentFlags().StringP("ruleset", "r", "", "")
	cmd.PersistentFlags().String("original", "", "")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--openlint", "-r", "rules.yaml", "--original", "original.yaml", "current.yaml", "out.json"})
	require.NoError(t, cmd.Execute())
	data, err := os.ReadFile("out.json")
	require.NoError(t, err)
	var findings []struct {
		Code string
		Path []string
	}
	require.NoError(t, json.Unmarshal(data, &findings))
	require.Len(t, findings, 1)
	require.Equal(t, "r", findings[0].Code)
	require.Equal(t, []string{"info", "title"}, findings[0].Path)
}

func TestOpenLintIncompleteExecutionIsNotClean(t *testing.T) {
	for _, err := range []error{
		&motor.RuleExecutionError{Kind: motor.RuleErrorFunction, Err: errors.New("function failed")},
		&motor.RuleExecutionError{Kind: motor.RuleErrorPanic, Err: errors.New("panic")},
		&motor.RuleTimeoutError{RuleId: "r"}, context.DeadlineExceeded, context.Canceled, errors.New("invalid field selector"),
	} {
		result := &motor.RuleSetExecutionResult{RuleSetExecution: &motor.RuleSetExecution{RuleSet: &rulesets.RuleSet{Contract: model.OpenLintV1Draft}}, Errors: []error{err}}
		require.ErrorIs(t, ruleSetConfigurationError(result), err)
	}
}

func TestOpenLintSpectralReportRejectsMalformedSelectors(t *testing.T) {
	for _, rule := range []string{
		`rules: {r: {given: '$[', then: {function: undefined}}}`,
		`rules: {r: {given: '$', then: {field: '$[', function: undefined}}}`,
	} {
		dir := t.TempDir()
		input := filepath.Join(dir, "input.yaml")
		rules := filepath.Join(dir, "rules.yaml")
		output := filepath.Join(dir, "report.json")
		require.NoError(t, os.WriteFile(input, []byte("x: hello\n"), 0600))
		require.NoError(t, os.WriteFile(rules, []byte(rule), 0600))
		cmd := GetSpectralReportCommand()
		cmd.PersistentFlags().Bool("openlint", false, "")
		cmd.PersistentFlags().StringP("ruleset", "r", "", "")
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--openlint", "-r", rules, input, output})
		require.Error(t, cmd.Execute())
		_, err := os.Stat(output)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}

func TestOpenLintRequiresExplicitRuleset(t *testing.T) {
	command := &cobra.Command{Use: "lint"}
	command.Flags().Bool("openlint", true, "")
	command.Flags().String("ruleset", "", "")
	require.ErrorContains(t, validateOpenLintCommand(command), "requires --ruleset")
	require.NoError(t, command.Flags().Set("ruleset", "rules.yaml"))
	require.NoError(t, validateOpenLintCommand(command))
	require.NoError(t, command.Flags().Set("ruleset", ""))
	require.NoError(t, command.Flags().Set("openlint", "false"))
	require.NoError(t, validateOpenLintCommand(command))
}

// Existing consumers can use loader functions as callbacks without opting in.
var (
	_ func([]byte) (*rulesets.RuleSet, error)                                                = rulesets.CreateRuleSetFromData
	_ func([]byte) (*rulesets.RuleSet, error)                                                = rulesets.CreateRuleSetUsingJSON
	_ func(context.Context, string) (*rulesets.RuleSet, error)                               = rulesets.LoadLocalRuleSet
	_ func(context.Context, string, func(string) ([]byte, error)) (*rulesets.RuleSet, error) = rulesets.LoadLocalRuleSetWithReader
	_ func(context.Context, string, *http.Client) (*rulesets.RuleSet, error)                 = rulesets.DownloadRemoteRuleSet
	_ func(string, rulesets.RuleSets, bool, *http.Client) (*rulesets.RuleSet, error)         = BuildRuleSetFromUserSuppliedLocation
)

func TestNativeBuildResultsKeepsConfigurationErrorsInExecution(t *testing.T) {
	dir := t.TempDir()
	rules := filepath.Join(dir, "rules.mjs")
	require.NoError(t, os.WriteFile(rules, []byte(`export default {rules:{r:{given:'',then:{function:'truthy'}}}};`), 0600))
	spec := []byte("openapi: 3.0.3\ninfo: {title: test, version: '1'}\npaths: {}\n")
	results, execution, err := BuildResults(true, false, rules, spec, nil, "", false, 5*time.Second, 5*time.Second, utils.HTTPClientConfig{}, nil, model.IgnoredItems{}, nil)
	require.NoError(t, err)
	require.NotNil(t, results)
	require.NotNil(t, execution)
	defer execution.ReleaseOwnedResources()
	require.NotEmpty(t, execution.Errors)
	require.Contains(t, execution.Errors[0].Error(), "empty selector")
}

// The expected report comes from OpenLint CLI 1.2.0 with @openlint/ruleset-openapi
// 0.1.0. Compare the entire diagnostic, including the authored source range.
func TestOpenLintPackagedOpenAPIPetstore(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.yaml")
	report := filepath.Join(dir, "report.json")
	spec := filepath.Join(dir, "petstore.yaml")
	require.NoError(t, os.WriteFile(spec, []byte(`openapi: 3.0.3
info: {title: Petstore, version: '1'}
servers: [{url: https://example.org}]
paths:
  /pets:
    get:
      operationId: getPets
      description: ''
      responses:
        '404':
          description: No pets
components:
  schemas:
    Unused:
      type: string
`), 0600))
	require.NoError(t, os.WriteFile(policy, []byte("extends: [openlint:openapi]\n"), 0600))
	command := GetRootCommand()
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	command.SetArgs([]string{"lint", "--openlint", "--no-update-check", "-r", policy, "--format", "json", "--output", report, "--min-score", "0", spec})
	require.NoError(t, command.Execute())
	read := func(path string) []vacuumreport.Diagnostic {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var rows []vacuumreport.Diagnostic
		require.NoError(t, json.Unmarshal(data, &rows))
		return rows
	}
	expected := read("test_data/openlint-petstore-v3.json")
	for i := range expected {
		expected[i].Source = spec
	}
	require.ElementsMatch(t, expected, read(report))
}
