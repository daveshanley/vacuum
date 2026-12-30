// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package javascript

import (
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/dop251/goja_nodejs/console"
	"github.com/dop251/goja_nodejs/require"
)

// The error is the same whether or not the file exists, so a script cannot use it
// to find out what is outside the folder.
var errNotInFunctionsFolder = errors.New("require can only load files that are in the functions folder")

// BuildVM returns a new goja runtime, a VM if you will. Scripts in it can use
// require to load files from the working directory and the folders inside it.
func BuildVM() *goja.Runtime {
	return buildVM(".")
}

// buildVM returns a runtime whose scripts can use require to load files from folder.
func buildVM(folder string) *goja.Runtime {
	files := functionsFolder(folder)
	rt := goja.New()
	rt.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	// By default goja reads the file that a sourceMappingURL comment names, and
	// eval lets a running script name any file.
	rt.SetParserOptions(parser.WithSourceMapLoader(files.loadSourceMap))
	require.NewRegistry(require.WithLoader(files.load), require.WithPathResolver(files.resolve)).Enable(rt)
	console.Enable(rt)
	return rt
}

// functionsFolder is the folder that scripts can load files from.
type functionsFolder string

// resolve turns the path given to require into a file path. A path starts at the
// working directory, or at the module that asks for it. When that leads to nothing
// in the functions folder, it starts at the functions folder instead, so a function
// can find its own files wherever vacuum is run from.
//
// It only chooses between the two. load decides what may be read.
func (f functionsFolder) resolve(base, path string) string {
	if filepath.IsAbs(path) {
		return require.DefaultPathResolver("", path)
	}
	resolved := require.DefaultPathResolver(base, path)
	if f.holds(resolved) {
		return resolved
	}
	folder := string(f)
	// Scripts see this path, so keep it relative like any other.
	if dir, err := os.Getwd(); err == nil {
		if relative, err := filepath.Rel(dir, folder); err == nil {
			folder = relative
		}
	}
	if inFolder := require.DefaultPathResolver(filepath.Join(folder, base), path); f.holds(inFolder) {
		return inFolder
	}
	return resolved
}

// holds reports whether require would find something for path in the folder. It adds
// the same extensions that require does.
func (f functionsFolder) holds(path string) bool {
	for _, extension := range []string{"", ".js", ".json"} {
		if _, inside := f.locate(path + extension); inside {
			if _, err := os.Stat(path + extension); err == nil {
				return true
			}
		}
	}
	return false
}

// locate returns the name of a file relative to the folder, and whether it is in the
// folder at all once symlinks are followed. The file need not exist.
func (f functionsFolder) locate(path string) (name string, inside bool) {
	folder, err := os.Stat(string(f))
	if err != nil {
		return "", false
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", false
	}
	// Comparing files rather than names allows for a folder that is itself reached
	// through a symlink, and for file systems that ignore case.
	for dir := realPath(path); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, folder) {
			return filepath.Join(".", name), true
		}
		if dir == filepath.Dir(dir) {
			return "", false
		}
		name = filepath.Join(filepath.Base(dir), name)
	}
}

// realPath follows the symlinks in as much of an absolute path as exists.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(realPath(parent), filepath.Base(path))
}

// load reads a file that is in the folder. Opening it through the folder means a
// symlink that appears after the check cannot lead out either.
func (f functionsFolder) load(path string) ([]byte, error) {
	name, inside := f.locate(path)
	if !inside {
		return nil, errNotInFunctionsFolder
	}
	file, err := os.OpenInRoot(string(f), name)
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

// loadSourceMap reads the file that a sourceMappingURL comment names.
func (f functionsFolder) loadSourceMap(location string) ([]byte, error) {
	source, err := url.Parse(location)
	if err != nil {
		return nil, err
	}
	if source.Scheme != "" && source.Scheme != "file" {
		return nil, errNotInFunctionsFolder
	}
	return f.load(f.resolve(".", source.Path))
}
