// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/plugin/javascript"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

const sourceMap = `{"version":3,"sources":["mapped-source.ts"],"names":[],"mappings":"AAAA"}`

// functionsFolder lays out a functions folder with files next to it that a function
// must not read. The working directory is the parent, so a path that wrongly starts
// there finds them.
func functionsFolder(t *testing.T) (parent, folder string) {
	t.Helper()
	parent = t.TempDir()
	folder = filepath.Join(parent, "functions")
	for name, content := range map[string]string{
		"functions/lib/text.js":                   `module.exports = require("../words.json").greeting + " " + require("./name.js");`,
		"functions/lib/name.js":                   `module.exports = "world";`,
		"functions/words.json":                    `{"greeting": "hello"}`,
		"functions/inside.map":                    sourceMap,
		"functions/node_modules/pkg/package.json": `{"main": "main.js"}`,
		"functions/node_modules/pkg/main.js":      `module.exports = "from a package";`,
		"outside.json":                            `{"secret": "outside"}`,
		"outside.map":                             sourceMap,
		"functions-private/outside.json":          `{"secret": "outside"}`,
	} {
		path := filepath.Join(parent, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	t.Chdir(parent)
	return parent, folder
}

// evaluate loads a function that reports the value of a JavaScript expression, or
// the error it throws.
func evaluate(t *testing.T, folder, expression string, options any) string {
	t.Helper()
	script := `function getSchema() { return { name: "probe" }; }
function runRule(input) {
	let message;
	try { message = String(` + expression + `); } catch (e) { message = "error: " + e; }
	return [{ message: message, input: Array.isArray(input) ? input[0] : undefined }];
}`
	path := filepath.Join(folder, "probe.js")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o600))
	manager, err := LoadFunctions(folder, true)
	require.NoError(t, err)
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "input"}
	results := manager.GetCustomFunctions()["probe"].RunRule([]*yaml.Node{node}, model.RuleFunctionContext{Options: options})
	require.Len(t, results, 1)
	return results[0].Message
}

func TestFunctionLoadsFilesFromFunctionsFolder(t *testing.T) {
	_, folder := functionsFolder(t)
	for mode, options := range map[string]any{"per node": nil, "batch": map[string]any{"batch": true}} {
		for expression, want := range map[string]string{
			`require("./lib/text.js")`:         "hello world",
			`require("./lib/text")`:            "hello world",
			`require("./words.json").greeting`: "hello",
			`require("pkg")`:                   "from a package",
			`typeof require("util").format`:    "function",
		} {
			t.Run(mode+"/"+expression, func(t *testing.T) {
				require.Equal(t, want, evaluate(t, folder, expression, options))
				// The folder can also be given relative to the working directory.
				require.Equal(t, want, evaluate(t, "functions", expression, options))
			})
		}
	}
}

func TestFunctionLoadsFilesAtTopLevel(t *testing.T) {
	_, folder := functionsFolder(t)
	require.NoError(t, os.WriteFile(filepath.Join(folder, "top.js"), []byte(`const text = require("./lib/text.js");
function getSchema() { return { name: text }; }
function runRule() { return []; }`), 0o600))
	manager, err := LoadFunctions(folder, true)
	require.NoError(t, err)
	require.Contains(t, manager.GetCustomFunctions(), "hello world")
}

func TestFunctionCannotLoadFilesFromElsewhere(t *testing.T) {
	parent, folder := functionsFolder(t)
	absolute, err := json.Marshal(filepath.Join(parent, "outside.json"))
	require.NoError(t, err)
	const refused = "require can only load files from the functions folder"
	for name, tc := range map[string]struct{ expression, want string }{
		"absolute path":     {`JSON.stringify(require(` + string(absolute) + `))`, refused},
		"parent folder":     {`JSON.stringify(require("../outside.json"))`, refused},
		"back out of lib":   {`JSON.stringify(require("./lib/../../outside.json"))`, refused},
		"similar name":      {`JSON.stringify(require("../functions-private/outside.json"))`, refused},
		"missing file":      {`JSON.stringify(require("../nothing-here.json"))`, refused},
		"working directory": {`JSON.stringify(require("./outside.json"))`, "Invalid module"},
	} {
		t.Run(name, func(t *testing.T) {
			message := evaluate(t, folder, tc.expression, nil)
			require.Contains(t, message, tc.want)
			require.NotContains(t, message, "secret")
		})
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(parent, "outside.json"), filepath.Join(folder, "link.json")); err != nil {
			t.Skip("symlinks are not available:", err)
		}
		message := evaluate(t, folder, `JSON.stringify(require("./link.json"))`, nil)
		require.Contains(t, message, "error: ")
		require.NotContains(t, message, "secret")
	})
}

// A module looks for its own modules from where it is, not from the symlink to it.
// That is how pnpm lays out node_modules.
func TestFunctionLoadsFilesThroughSymlinksInTheFolder(t *testing.T) {
	parent, folder := functionsFolder(t)
	store := filepath.Join(folder, "node_modules", ".pnpm", "outer@1.0.0", "node_modules")
	for name, code := range map[string]string{"outer": `module.exports = require("inner") + "!"`, "inner": `module.exports = "inner"`} {
		require.NoError(t, os.MkdirAll(filepath.Join(store, name), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(store, name, "index.js"), []byte(code), 0o600))
	}
	outside := filepath.Join(parent, "elsewhere")
	require.NoError(t, os.MkdirAll(outside, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "index.js"), []byte(`module.exports = "secret"`), 0o600))
	for link, target := range map[string]string{
		"node_modules/outer":  filepath.Join(".pnpm", "outer@1.0.0", "node_modules", "outer"),
		"absolute.js":         filepath.Join(folder, "lib", "text.js"),
		"node_modules/leaves": outside,
	} {
		if err := os.Symlink(target, filepath.Join(folder, link)); err != nil {
			t.Skip("symlinks are not available:", err)
		}
	}
	require.Equal(t, "inner!", evaluate(t, folder, `require("outer")`, nil))
	require.Equal(t, "hello world", evaluate(t, folder, `require("./absolute.js")`, nil))
	require.NotContains(t, evaluate(t, folder, `require("leaves")`, nil), "secret")
}

// These used to end the process: the script runs again when its result is read.
func TestFunctionResultThatThrowsWhenRead(t *testing.T) {
	for _, options := range []any{nil, map[string]any{"batch": true}} {
		for script, want := range map[string]string{
			`return [{ get message() { throw new Error("boom") } }]`: "boom",
			`throw { toString() { throw new Error("boom") } }`:       "boom",
			`return [{ get message() { for (;;); } }]`:               "timed out",
			`throw { toString() { for (;;); } }`:                     "timed out",
			`return Promise.reject({ toString() { for (;;); } })`:    "timed out",
		} {
			function := javascript.NewJSRuleFunction("probe", "function runRule() { "+script+" }")
			nodes := []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "input"}}
			results := function.RunRule(nodes, model.RuleFunctionContext{Options: options, RuleTimeout: 200 * time.Millisecond})
			require.Len(t, results, 1)
			require.Contains(t, results[0].Message, want, script)
		}
	}
}

// A sourceMappingURL comment names a file to read, and eval lets a script write one.
func TestSourceMapsLoadOnlyFromFunctionsFolder(t *testing.T) {
	parent, folder := functionsFolder(t)
	stack := func(path string) string {
		code, err := json.Marshal("throw new Error('x')\n//# sourceMappingURL=" + filepath.ToSlash(path))
		require.NoError(t, err)
		return evaluate(t, folder, `(function () { try { eval(`+string(code)+`) } catch (e) { return e.stack } })()`, nil)
	}
	require.Contains(t, stack("inside.map"), "mapped-source.ts")
	for _, path := range []string{"file://" + filepath.Join(parent, "outside.map"), "../outside.map", "outside.map"} {
		require.NotContains(t, stack(path), "mapped-source.ts", path)
	}
}

func TestFunctionWithoutFolderLoadsNoFiles(t *testing.T) {
	functionsFolder(t)
	function := javascript.NewJSRuleFunction("probe", `function runRule() { return [{ message: JSON.stringify(require("./outside.json")) }]; }`)
	results := function.RunRule([]*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "input"}}, model.RuleFunctionContext{})
	require.Len(t, results, 1)
	require.Contains(t, results[0].Message, "require can only load files from the functions folder")
}
