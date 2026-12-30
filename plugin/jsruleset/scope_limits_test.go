// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package jsruleset

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

// runCheck runs a rule function written as a JavaScript expression against a small
// document, and returns its findings and the errors it reported.
func runCheck(t *testing.T, function string, timeout time.Duration) ([]model.RuleFunctionResult, []error) {
	t.Helper()
	entry := writeModule(t, t.TempDir(), "rules.cjs", `module.exports={rules:{check:{given:'$',then:{function:`+function+`}}}}`)
	prepared, err := Prepare(context.Background(), entry)
	require.NoError(t, err)
	scope, err := prepared.Open(context.Background(), nil)
	require.NoError(t, err)
	defer scope.Close()
	var document yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("info: {title: ok}"), &document))
	_, err = scope.MatchFormats(context.Background(), &document, "input.yaml")
	require.NoError(t, err)
	var failures []error
	var results []model.RuleFunctionResult
	for _, check := range scope.Functions() {
		results = check.RunRule([]*yaml.Node{document.Content[0]}, model.RuleFunctionContext{
			ExecutionRoot: &document,
			Rule:          &model.Rule{Id: "check", Severity: model.SeverityWarn},
			RuleAction:    &model.RuleAction{Function: "check"},
			RuleTimeout:   timeout,
			ReportError:   func(err error) { failures = append(failures, err) },
		})
	}
	return results, failures
}

// Reading a finding runs any getter on it, after the function itself has returned.
func TestEndlessGetterReportsTimeout(t *testing.T) {
	for name, function := range map[string]string{
		"message":      `()=>[{get message(){while(true){}}}]`,
		"path":         `()=>[{message:'x',get path(){while(true){}}}]`,
		"path segment": `()=>{const path=['info'];Object.defineProperty(path,0,{get(){while(true){}}});return [{message:'x',path}]}`,
		"finding":      `()=>{const all=[1];Object.defineProperty(all,0,{get(){while(true){}}});return all}`,
		"nested value": `()=>[{message:{get text(){while(true){}}}}]`,
	} {
		t.Run(name, func(t *testing.T) {
			started := time.Now()
			results, failures := runCheck(t, function, 50*time.Millisecond)
			require.Less(t, time.Since(started), 3*time.Second)
			require.Empty(t, results)
			require.Len(t, failures, 1)
			require.ErrorIs(t, failures[0], context.DeadlineExceeded)
		})
	}
}

func TestEndlessGetterOnExportsStopsPreparation(t *testing.T) {
	entry := writeModule(t, t.TempDir(), "rules.cjs", `module.exports={rules:{},get __esModule(){while(true){}}}`)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := Prepare(ctx, entry)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// A sourceMappingURL line names a file to read. A script must not be able to make
// vacuum read one, whether the line is in the module or in code it evaluates.
func TestSourceMapsAreNotLoaded(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.map")
	// The map covers the first hundred lines, so it applies wherever the bundler puts the code.
	mappings := strings.Repeat("AAAA;", 100)
	require.NoError(t, os.WriteFile(outside, []byte(`{"version":3,"sources":["mapped-source.ts"],"names":[],"mappings":"`+mappings+`"}`), 0o600))
	line := "//# sourceMappingURL=file://" + filepath.ToSlash(outside)
	code, err := json.Marshal("throw new Error('x')\n" + line)
	require.NoError(t, err)
	evaluated := fmt.Sprintf(`(()=>{try{eval(%s)}catch(e){return e.stack}})()`, code)

	t.Run("last line of the module", func(t *testing.T) {
		// The bundler drops comments, but keeps the same text inside a template string.
		entry := writeModule(t, t.TempDir(), "rules.mjs", "export default {rules:{check:{description:new Error('x').stack,given:'$',then:{function:()=>[]}}}};\n"+
			"export const text = `\n"+line+"?`;")
		prepared, err := Prepare(context.Background(), entry)
		require.NoError(t, err)
		require.Contains(t, string(prepared.Data()), "Error: x")
		require.NotContains(t, string(prepared.Data()), "mapped-source.ts")
	})
	t.Run("evaluated while loading", func(t *testing.T) {
		entry := writeModule(t, t.TempDir(), "rules.cjs", `module.exports={rules:{check:{description:`+evaluated+`,given:'$',then:{function:()=>[]}}}}`)
		prepared, err := Prepare(context.Background(), entry)
		require.NoError(t, err)
		require.Contains(t, string(prepared.Data()), "Error: x")
		require.NotContains(t, string(prepared.Data()), "mapped-source.ts")
	})
	t.Run("evaluated by a function", func(t *testing.T) {
		results, failures := runCheck(t, `()=>[{message:`+evaluated+`}]`, time.Second)
		require.Empty(t, failures)
		require.Len(t, results, 1)
		require.Contains(t, results[0].Message, "Error: x")
		require.NotContains(t, results[0].Message, "mapped-source.ts")
	})
}
