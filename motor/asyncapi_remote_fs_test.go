// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package motor

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/pb33f/libopenapi/index"
	"github.com/pb33f/testify/require"
)

const remoteOperations = "channels: {c: {}}\noperations:\n  send:\n    action: send\n    channel: {$ref: '#/channels/c'}\n    security: [{type: bogus}]\n"

// askedFS records what it is asked for. It has the remote files it is given and refuses the rest.
type askedFS struct {
	lock  sync.Mutex
	asked []string
	held  map[string]string
}

func (f *askedFS) Open(name string) (fs.File, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.asked = append(f.asked, name)
	if !strings.Contains(name, "://") {
		return fstest.MapFS{}.Open(name)
	}
	if content, ok := f.held[name]; ok {
		return heldFile(content)
	}
	return nil, errors.New("destination is not allowed")
}

// askedRolodexFS is one that the rolodex takes as it is.
type askedRolodexFS struct{ askedFS }

func (f *askedRolodexFS) GetFiles() map[string]index.RolodexFile { return nil }

func heldFile(content string) (fs.File, error) {
	return fstest.MapFS{"held.yaml": &fstest.MapFile{Data: []byte(content)}}.Open("held.yaml")
}

func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	requests := new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(remoteOperations))
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func lintAsyncAPIReference(t *testing.T, files fs.FS, reference, base string) *RuleSetExecutionResult {
	t.Helper()
	execution := &RuleSetExecution{
		RuleSet: asyncAPIReferenceRuleSet(), Spec: []byte("asyncapi: 3.1.0\nchannels: {c: {}}\noperations: {send: {$ref: '" + reference + "'}}\n"),
		SpecFileName: filepath.Join(t.TempDir(), "entry.yaml"), Base: base, AllowLookup: true, RolodexFS: files,
	}
	result := ApplyRulesToRuleSet(execution)
	t.Cleanup(result.ReleaseOwnedResources)
	return result
}

// A caller that supplies the files decides which addresses may be read. Nothing is fetched behind its back.
func TestAsyncAPIRemoteReferencesUseSuppliedFilesystem(t *testing.T) {
	for name, supply := range map[string]func(held map[string]string) (fs.FS, *askedFS){
		"plain": func(held map[string]string) (fs.FS, *askedFS) { f := &askedFS{held: held}; return f, f },
		"rolodex": func(held map[string]string) (fs.FS, *askedFS) {
			f := &askedRolodexFS{askedFS{held: held}}
			return f, &f.askedFS
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, relative := range []bool{false, true} {
				server, requests := countingServer(t)
				location, reference, base := server.URL+"/remote.yaml", server.URL+"/remote.yaml#/operations/send", ""
				if relative {
					reference, base = "remote.yaml#/operations/send", server.URL
				}

				files, seen := supply(nil)
				result := lintAsyncAPIReference(t, files, reference, base)
				require.Zero(t, requests.Load())
				require.Contains(t, seen.asked, location)
				var messages []string
				for _, found := range result.Results {
					messages = append(messages, found.Message)
				}
				require.Contains(t, strings.Join(messages, "\n"), "remote.yaml", "the reference is reported")

				files, _ = supply(map[string]string{location: remoteOperations})
				result = lintAsyncAPIReference(t, files, reference, base)
				require.Zero(t, requests.Load())
				require.Len(t, result.Results, 1)
				require.Contains(t, result.Results[0].Message, "supported string `type`")
			}
		})
	}
}

// Without files of its own, a caller still has remote references fetched.
func TestAsyncAPIRemoteReferencesAreFetchedWithoutASuppliedFilesystem(t *testing.T) {
	server, requests := countingServer(t)
	result := lintAsyncAPIReference(t, nil, server.URL+"/remote.yaml#/operations/send", "")
	require.NotZero(t, requests.Load())
	require.Len(t, result.Results, 1)
	require.Contains(t, result.Results[0].Message, "supported string `type`")
}
