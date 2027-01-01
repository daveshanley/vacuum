// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package javascript

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/dop251/goja_nodejs/console"
	"github.com/dop251/goja_nodejs/require"
)

var errOutsideFunctionsFolder = errors.New("require can only load files from the functions folder")

// BuildVM returns a new goja runtime, a VM if you will. Scripts in it can load
// built-in modules with require, but no files.
func BuildVM() *goja.Runtime {
	return buildVM("")
}

// buildVM returns a runtime whose scripts can also load files from folder. Paths
// start at the folder, wherever vacuum was run from, and an empty folder means no
// files at all.
func buildVM(folder string) *goja.Runtime {
	load := folderLoader(folder)
	rt := goja.New()
	rt.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	// By default goja reads the file that a sourceMappingURL comment names, and
	// eval lets a running script name any file.
	rt.SetParserOptions(parser.WithSourceMapLoader(load))
	require.NewRegistry(require.WithLoader(load), require.WithPathResolver(modulePathResolver(folder))).Enable(rt)
	console.Enable(rt)
	return rt
}

// modulePathResolver keeps module paths relative to the functions folder. A symlink
// becomes the path of what it leads to, because a module looks for its own modules
// from there, unless that is outside the folder: then the loader refuses it.
func modulePathResolver(folder string) require.PathResolver {
	return func(base, path string) string {
		joined := filepath.Join(base, filepath.FromSlash(path))
		if folder == "" || !filepath.IsLocal(joined) {
			return joined
		}
		root, err := filepath.EvalSymlinks(folder)
		if err != nil {
			return joined
		}
		target, err := filepath.EvalSymlinks(filepath.Join(root, joined))
		if err != nil {
			return joined
		}
		if inside, err := filepath.Rel(root, target); err == nil && filepath.IsLocal(inside) {
			return inside
		}
		return joined
	}
}

// folderLoader reads files inside folder and nothing else. Opening through the
// folder also refuses a symlink that leads out of it.
func folderLoader(folder string) require.SourceLoader {
	return func(path string) ([]byte, error) {
		if folder == "" || !filepath.IsLocal(path) {
			return nil, errOutsideFunctionsFolder
		}
		file, err := os.OpenInRoot(folder, path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, require.ModuleFileDoesNotExistError
		}
		if err != nil {
			return nil, err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			// require tries a path as a file before it tries it as a directory.
			return nil, require.ModuleFileDoesNotExistError
		}
		return io.ReadAll(file)
	}
}
