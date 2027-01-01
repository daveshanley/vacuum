// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package motor

import (
	"io/fs"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/libopenapi/index"
	"github.com/pb33f/testify/require"
)

// assigningFS is a caller's file system that indexes a file when it is first opened, for the rolodex it was
// handed. Opening is safe for concurrent use, but SetRolodex and SetLogger only assign, as in index.LocalFS.
type assigningFS struct {
	base    string
	sources fstest.MapFS
	rolodex *index.Rolodex
	logger  *slog.Logger
	files   sync.Map
	served  sync.Map // the rolodexes that files were indexed for
	opening sync.Mutex
	open    int  // files that are being opened
	early   bool // a rolodex was handed over while the one before it was still opening files
}

func (a *assigningFS) SetRolodex(r *index.Rolodex) {
	a.opening.Lock()
	a.early = a.early || a.open > 0
	a.opening.Unlock()
	a.rolodex = r
	a.files.Clear()
}
func (a *assigningFS) SetLogger(logger *slog.Logger) { a.logger = logger }

func (a *assigningFS) GetFiles() map[string]index.RolodexFile { return nil }

func (a *assigningFS) Open(name string) (fs.File, error) {
	a.opening.Lock()
	a.open++
	a.opening.Unlock()
	defer func() {
		a.opening.Lock()
		a.open--
		a.opening.Unlock()
	}()
	time.Sleep(20 * time.Millisecond) // long enough for the other rolodex, if it is not waiting
	a.logger.Debug("opening", "name", name)
	name = filepath.Base(name)
	if file, ok := a.files.Load(name); ok {
		return file.(*lazyFile), nil
	}
	data, err := a.sources.ReadFile(name)
	if err != nil {
		return nil, err
	}
	file := &lazyFile{name: name, fullPath: filepath.Join(a.base, name), data: data}
	node, err := file.GetContentAsYAMLNode()
	if err != nil {
		return nil, err
	}
	cfg := *a.rolodex.GetConfig()
	cfg.SpecAbsolutePath = file.fullPath
	cfg.AvoidBuildIndex = true
	cfg.SpecInfo = nil
	cfg.SkipExternalRefResolution = true // files may refer to each other, so index this one before following on
	cfg.Rolodex = nil
	file.idx = index.NewSpecIndexWithConfig(node, &cfg)
	index.NewResolver(file.idx)
	file.idx.BuildIndex()
	cfg.Rolodex = a.rolodex
	file.idx.SetRolodex(a.rolodex)
	cfg.SkipExternalRefResolution = false
	if first, loaded := a.files.LoadOrStore(name, file); loaded {
		return first.(*lazyFile), nil
	}
	a.rolodex.AddIndex(file.idx)
	a.served.Store(a.rolodex, true)
	return file, nil
}

// The rolodexes of the resolved and the unresolved document were built at the same time, and both
// handed themselves to the one file system.
func TestRolodexesShareSuppliedFilesystem(t *testing.T) {
	base := t.TempDir()
	for name, tc := range map[string]struct {
		format  string
		options *ExecutionOptions
	}{
		"json schema": {format: model.JSONSchemaDraft2020, options: &ExecutionOptions{}},
		"openlint":    {options: &ExecutionOptions{Contract: model.OpenLintV1Draft}},
	} {
		t.Run(name, func(t *testing.T) {
			files := &assigningFS{base: base, sources: fstest.MapFS{
				"owner.yaml": &fstest.MapFile{Data: []byte("type: object\ndescription: an owner\nproperties: {name: {$ref: './name.yaml'}}\n")},
				"name.yaml":  &fstest.MapFile{Data: []byte("type: string\ndescription: a name\n")},
			}}
			result := ApplyRulesToRuleSetWithOptions(&RuleSetExecution{
				Spec:         []byte("$schema: https://json-schema.org/draft/2020-12/schema\ntype: object\nproperties: {owner: {$ref: './owner.yaml'}}\n"),
				SpecFileName: filepath.Join(base, "root.yaml"), Base: base, AllowLookup: true, RolodexFS: files,
				SkipDocumentCheck: true, SpecFormat: tc.format, SilenceLogs: true,
				RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{}},
			}, tc.options)
			defer result.ReleaseOwnedResources()
			require.False(t, files.early, "both rolodexes worked with it at once")
			require.Empty(t, result.Errors)
			for name, idx := range map[string]*index.SpecIndex{
				"resolved": result.RuleSetExecution.IndexResolved, "unresolved": result.RuleSetExecution.IndexUnresolved,
			} {
				require.NotNil(t, idx, name)
				require.Empty(t, idx.GetReferenceIndexErrors(), name)
				rolodex := idx.GetRolodex()
				_, served := files.served.Load(rolodex)
				require.True(t, served, "the file system never worked for the %s rolodex", name)
				var located []string
				for _, file := range rolodex.GetIndexes() {
					require.Same(t, rolodex, file.GetRolodex(), name)
					located = append(located, filepath.Base(file.GetSpecAbsolutePath()))
				}
				require.ElementsMatch(t, []string{"owner.yaml", "name.yaml"}, located, name)
			}
		})
	}
}
