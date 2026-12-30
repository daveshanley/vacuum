// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/plugin/javascript"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

const (
	sourceMap = `{"version":3,"sources":["mapped-source.ts"],"names":[],"mappings":"AAAA"}`
	refused   = "require can only load files that are in the functions folder"
)

// functionsFolder lays out a project with a functions folder, and files around it
// that a function must not read. It returns the project folder.
func functionsFolder(t *testing.T) string {
	t.Helper()
	project := t.TempDir()
	for name, content := range map[string]string{
		"functions/lib/text.js":                   `module.exports = require("../words.json").greeting + " " + require("./name.js");`,
		"functions/lib/name.js":                   `module.exports = "world";`,
		"functions/lib/file.js":                   `module.exports = __filename;`,
		"functions/words.json":                    `{"greeting": "hello"}`,
		"functions/both.json":                     `"in functions"`,
		"functions/functions/both.json":           `"in functions/functions"`,
		"functions/inside.map":                    sourceMap,
		"functions/node_modules/pkg/package.json": `{"main": "main.js"}`,
		"functions/node_modules/pkg/main.js":      `module.exports = "from a package";`,
		"outside.json":                            `{"secret": "outside"}`,
		"outside.map":                             sourceMap,
		"functions-private/outside.json":          `{"secret": "outside"}`,
		"node_modules/private/index.js":           `module.exports = "secret";`,
		"elsewhere/empty.txt":                     ``,
	} {
		path := filepath.Join(project, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	return project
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
	require.NoError(t, os.WriteFile(filepath.Join(folder, "probe.js"), []byte(script), 0o600))
	manager, err := LoadFunctions(folder, true)
	require.NoError(t, err)
	return runProbe(t, manager.GetCustomFunctions()["probe"], options)
}

func runProbe(t *testing.T, function model.RuleFunction, options any) string {
	t.Helper()
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "input"}
	results := function.RunRule([]*yaml.Node{node}, model.RuleFunctionContext{Options: options})
	require.Len(t, results, 1)
	return results[0].Message
}

func quoted(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

// Paths have always started at the working directory. Every file in the functions
// folder that could be loaded that way still can be.
func TestFunctionLoadsFilesFromWorkingDirectoryPaths(t *testing.T) {
	project := functionsFolder(t)
	absolute := quoted(t, filepath.Join(project, "functions", "lib", "text"))
	for _, tc := range []struct{ directory, expression, want string }{
		{"", `require("./functions/lib/text.js")`, "hello world"},
		{"", `require("./functions/lib/text")`, "hello world"},
		{"", `require("./functions/words").greeting`, "hello"},
		{"", `require("./functions/lib/../words.json").greeting`, "hello"},
		{"", `require("./functions/lib/file.js")`, "functions/lib/file.js"},
		{"", `require("./functions/both.json")`, "in functions"},
		{"", `require(` + absolute + `)`, "hello world"},
		{"functions", `require("./lib/text.js")`, "hello world"},
		{"functions", `require("./lib/file.js")`, "lib/file.js"},
		{"functions", `require("pkg")`, "from a package"},
		{"functions/lib", `require("./name.js")`, "world"},
		{"functions/lib", `require("../words.json").greeting`, "hello"},
		{"elsewhere", `require("../functions/lib/text.js")`, "hello world"},
		{"elsewhere", `require("../functions/lib/file.js")`, "../functions/lib/file.js"},
	} {
		t.Run(tc.directory+"/"+tc.expression, func(t *testing.T) {
			t.Chdir(filepath.Join(project, filepath.FromSlash(tc.directory)))
			require.Equal(t, tc.want, filepath.ToSlash(evaluate(t, filepath.Join(project, "functions"), tc.expression, nil)))
		})
	}
}

// A path can also start at the functions folder, so a function finds its own files
// wherever vacuum is run from.
func TestFunctionLoadsFilesFromFunctionsFolderPaths(t *testing.T) {
	project := functionsFolder(t)
	folder := filepath.Join(project, "functions")
	for _, directory := range []string{"", "functions", "functions/lib", "elsewhere"} {
		for mode, options := range map[string]any{"per node": nil, "batch": map[string]any{"batch": true}} {
			for expression, want := range map[string]string{
				`require("./lib/text.js")`:         "hello world",
				`require("./lib/text")`:            "hello world",
				`require("./words.json").greeting`: "hello",
				`require("pkg")`:                   "from a package",
				`typeof require("util").format`:    "function",
			} {
				t.Run(directory+"/"+mode+"/"+expression, func(t *testing.T) {
					t.Chdir(filepath.Join(project, filepath.FromSlash(directory)))
					require.Equal(t, want, evaluate(t, folder, expression, options))
					// The folder can also be given relative to the working directory.
					relative, err := filepath.Rel(filepath.Join(project, filepath.FromSlash(directory)), folder)
					require.NoError(t, err)
					require.Equal(t, want, evaluate(t, relative, expression, options))
				})
			}
		}
	}
}

func TestFunctionLoadsFilesAtTopLevel(t *testing.T) {
	project := functionsFolder(t)
	t.Chdir(project)
	for _, path := range []string{"./functions/lib/text.js", "./lib/text.js"} {
		require.NoError(t, os.WriteFile(filepath.Join(project, "functions", "top.js"), []byte(`const text = require("`+path+`");
function getSchema() { return { name: text }; }
function runRule() { return []; }`), 0o600))
		manager, err := LoadFunctions("functions", true)
		require.NoError(t, err)
		require.Contains(t, manager.GetCustomFunctions(), "hello world")
	}
}

func TestFunctionCannotLoadFilesFromElsewhere(t *testing.T) {
	project := functionsFolder(t)
	for name, tc := range map[string]struct{ directory, expression string }{
		"absolute path":           {"", `require(` + quoted(t, filepath.Join(project, "outside.json")) + `)`},
		"absolute path, missing":  {"", `require(` + quoted(t, filepath.Join(project, "nothing-here.json")) + `)`},
		"working directory":       {"", `require("./outside.json")`},
		"missing file":            {"", `require("./nothing-here.json")`},
		"parent folder":           {"functions", `require("../outside.json")`},
		"parent folder, missing":  {"functions", `require("../nothing-here.json")`},
		"out through the folder":  {"", `require("./functions/lib/../../outside.json")`},
		"similar name":            {"", `require("./functions-private/outside.json")`},
		"package in the project":  {"", `require("private")`},
		"package above functions": {"functions/lib", `require("../../node_modules/private")`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(filepath.Join(project, filepath.FromSlash(tc.directory)))
			message := evaluate(t, filepath.Join(project, "functions"), "JSON.stringify("+tc.expression+")", nil)
			require.Contains(t, message, refused)
			require.NotContains(t, message, "secret")
		})
	}
	t.Run("from a module", func(t *testing.T) {
		t.Chdir(project)
		require.NoError(t, os.WriteFile(filepath.Join(project, "functions", "lib", "reach.js"), []byte(`module.exports = JSON.stringify(require("../../outside.json"));`), 0o600))
		message := evaluate(t, "functions", `require("./functions/lib/reach.js")`, nil)
		require.Contains(t, message, refused)
		require.NotContains(t, message, "secret")
	})
}

func TestFunctionFollowsSymlinksInsideFunctionsFolder(t *testing.T) {
	project := functionsFolder(t)
	t.Chdir(project)
	link := func(target, name string) {
		if err := os.Symlink(target, filepath.Join(project, filepath.FromSlash(name))); err != nil {
			t.Skip("symlinks are not available:", err)
		}
	}
	link(filepath.Join(project, "outside.json"), "functions/out.json")
	link(project, "functions/up")
	link(filepath.Join(project, "functions", "words.json"), "functions/in.json")
	link(filepath.Join(project, "functions"), "linked")

	for _, path := range []string{"./functions/out.json", "./out.json", "./functions/up/outside.json", "./up/outside.json"} {
		message := evaluate(t, "functions", `JSON.stringify(require("`+path+`"))`, nil)
		require.Contains(t, message, refused, path)
		require.NotContains(t, message, "secret", path)
	}
	for _, path := range []string{"./functions/in.json", "./in.json", "./linked/words.json", "./functions/up/functions/words.json"} {
		require.Equal(t, "hello", evaluate(t, "functions", `require("`+path+`").greeting`, nil), path)
		// The folder itself can be reached through a symlink.
		require.Equal(t, "hello", evaluate(t, "linked", `require("`+path+`").greeting`, nil), path)
	}
}

// A sourceMappingURL comment names a file to read, and eval lets a script write one.
func TestSourceMapsLoadOnlyFromFunctionsFolder(t *testing.T) {
	project := functionsFolder(t)
	t.Chdir(project)
	stack := func(path string) string {
		code := quoted(t, "throw new Error('x')\n//# sourceMappingURL="+path)
		return evaluate(t, "functions", `(function () { try { eval(`+code+`) } catch (e) { return e.stack } })()`, nil)
	}
	url := func(parts ...string) string {
		return "file://" + filepath.ToSlash(filepath.Join(append([]string{project}, parts...)...))
	}
	for _, path := range []string{"functions/inside.map", "inside.map", url("functions", "inside.map")} {
		require.Contains(t, stack(path), "mapped-source.ts", path)
	}
	for _, path := range []string{"outside.map", "functions/../outside.map", "../outside.map", url("outside.map")} {
		require.NotContains(t, stack(path), "mapped-source.ts", path)
	}
}

// Go code can create a function without saying where it came from. Its files are
// then looked for where they always were, but no further.
func TestFunctionWithoutFolderLoadsFromWorkingDirectory(t *testing.T) {
	project := functionsFolder(t)
	t.Chdir(filepath.Join(project, "functions"))
	load := func(path string) string {
		return runProbe(t, javascript.NewJSRuleFunction("probe", `function runRule() {
	try { return [{ message: JSON.stringify(require("`+path+`")) }]; } catch (e) { return [{ message: "error: " + e }]; }
}`), nil)
	}
	require.Equal(t, `"hello world"`, load("./lib/text.js"))
	require.Contains(t, load("../outside.json"), refused)
}
