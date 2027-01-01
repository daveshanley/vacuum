// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package jsruleset

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

// runCheck runs one function against a small document and returns what it reported.
func runCheck(t *testing.T, code string, timeout time.Duration) ([]model.RuleFunctionResult, []error) {
	t.Helper()
	dir := t.TempDir()
	function := writeModule(t, dir, "check.js", code)
	prepared, err := PrepareFunctions(context.Background(), filepath.Join(dir, "rules.yaml"), map[string]string{"check": function}, os.ReadFile)
	require.NoError(t, err)
	var document yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("info: {title: ok}"), &document))
	scope, err := prepared.Open(context.Background(), nil)
	require.NoError(t, err)
	defer scope.Close()
	_, err = scope.MatchFormats(context.Background(), &document, "document.yaml")
	require.NoError(t, err)

	var results []model.RuleFunctionResult
	var failures []error
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		results = scope.Functions()["check"].RunRule([]*yaml.Node{document.Content[0]}, model.RuleFunctionContext{
			ExecutionRoot: &document,
			Rule:          &model.Rule{Id: "check", Severity: model.SeverityWarn},
			RuleAction:    &model.RuleAction{Function: "check"},
			RuleTimeout:   timeout,
			ReportError:   func(err error) { failures = append(failures, err) },
		})
		// Whoever receives the error reads it after the deadline has gone.
		for _, failure := range failures {
			_ = failure.Error()
		}
	}()
	select {
	case panicked := <-done:
		require.Nil(t, panicked, "a script must not panic its caller")
	case <-time.After(10 * time.Second):
		t.Fatal("JavaScript was still running long after its deadline")
	}
	return results, failures
}

// Each function reaches an endless loop from a different place that vacuum reads.
func TestRunRuleStopsScriptReachedWhileReadingFindings(t *testing.T) {
	for name, code := range map[string]string{
		"finding":           `module.exports = () => { const all = []; Object.defineProperty(all, 0, { get() { while (true) {} } }); return all; };`,
		"message":           `module.exports = () => [{ get message() { while (true) {} } }];`,
		"path":              `module.exports = () => [{ message: "found", get path() { while (true) {} } }];`,
		"path segment":      `module.exports = () => { const path = []; Object.defineProperty(path, 0, { get() { while (true) {} } }); return [{ message: "found", path }]; };`,
		"error description": `module.exports = () => { throw { toString() { while (true) {} } }; };`,
		"rejection":         `module.exports = () => Promise.reject({ get message() { while (true) {} } });`,
	} {
		t.Run(name, func(t *testing.T) {
			results, failures := runCheck(t, code, 50*time.Millisecond)
			require.Empty(t, results)
			require.Len(t, failures, 1)
			require.ErrorIs(t, failures[0], context.DeadlineExceeded)
		})
	}
}

func TestRunRuleReportsWhatReadingFindingsThrows(t *testing.T) {
	for name, test := range map[string]struct{ code, want string }{
		"message":           {`module.exports = () => [{ get message() { throw Error("no message") } }];`, "no message"},
		"path":              {`module.exports = () => [{ message: "found", get path() { throw Error("no path") } }];`, "no path"},
		"error description": {`module.exports = () => { throw { toString() { throw Error("again") } }; };`, "cannot be described"},
		"hole in path":      {`module.exports = () => [{ message: "found", path: new Array(4294967295) }];`, "path segments must be strings or integer indices"},
	} {
		t.Run(name, func(t *testing.T) {
			results, failures := runCheck(t, test.code, time.Minute)
			require.Empty(t, results)
			require.Len(t, failures, 1)
			require.ErrorContains(t, failures[0], test.want)
		})
	}
}

// A source map renames the file in a stack trace, which shows whether it was read.
func TestRulesetReadsNoSourceMap(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.map")
	require.NoError(t, os.WriteFile(outside, []byte(`{"version":3,"sources":["read-from-outside.js"],"names":[],"mappings":"AAAA"}`), 0o600))
	comment := "//# sourceMappingURL=" + filepath.ToSlash(outside)
	stack := `const stack = () => { try { null.x } catch (e) { return e.stack } };`
	for name, code := range map[string]string{
		"eval":            `module.exports = () => [{ message: eval("(() => { try { null.x } catch (e) { return e.stack } })()\n` + comment + `") }];`,
		"function":        `module.exports = () => [{ message: new Function("try { null.x } catch (e) { return e.stack }\n` + comment + `")() }];`,
		"trailing":        stack + `module.exports = () => [{ message: stack() }];` + "\n" + comment,
		"license comment": stack + `module.exports = () => [{ message: stack() }];` + "\n/*!\n" + comment + "?*/",
	} {
		t.Run(name, func(t *testing.T) {
			results, failures := runCheck(t, code, time.Minute)
			require.Empty(t, failures)
			require.Len(t, results, 1)
			require.Contains(t, results[0].Message, "TypeError")
			require.False(t, strings.Contains(results[0].Message, "read-from-outside.js"), results[0].Message)
		})
	}
}
