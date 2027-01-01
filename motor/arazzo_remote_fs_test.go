// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package motor

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/require"
)

const arazzoSourceAPI = "openapi: 3.1.0\ninfo: {title: API, version: '1'}\npaths:\n  /pets:\n    get:\n      operationId: read\n      responses: {'200': {description: OK}}\n"

func lintArazzoSource(t *testing.T, files fs.FS, url, operation, base string) *RuleSetExecutionResult {
	t.Helper()
	result := ApplyRulesToRuleSet(&RuleSetExecution{
		RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{"arazzo-reference": rulesets.GetAllArazzoRules()["arazzo-reference"]}},
		Spec: []byte("arazzo: 1.1.0\ninfo: {title: Flow, version: '1'}\nsourceDescriptions: [{name: other, url: '" + url + "', type: openapi}]\n" +
			"workflows:\n  - workflowId: run\n    steps: [{stepId: call, operationId: $sourceDescriptions.other." + operation + "}]\n"),
		SpecFileName: filepath.Join(t.TempDir(), "flow.yaml"), Base: base, AllowLookup: true, RolodexFS: files, SilenceLogs: true,
	})
	t.Cleanup(result.ReleaseOwnedResources)
	return result
}

// A caller that supplies the files decides which addresses a source description may name. Nothing is fetched behind its
// back.
func TestArazzoSourcesUseSuppliedFilesystem(t *testing.T) {
	for _, relative := range []bool{false, true} {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			_, _ = w.Write([]byte(arazzoSourceAPI))
		}))
		t.Cleanup(server.Close)
		url, base := server.URL+"/api.yaml", ""
		if relative {
			url, base = "api.yaml", server.URL
		}

		files := &askedFS{}
		result := lintArazzoSource(t, files, url, "read", base)
		require.Equal(t, []string{server.URL + "/api.yaml"}, files.asked)
		require.Len(t, result.Errors, 1, "a source that may not be read is reported")
		require.ErrorContains(t, result.Errors[0], "destination is not allowed")

		files = &askedFS{held: map[string]string{server.URL + "/api.yaml": arazzoSourceAPI}}
		result = lintArazzoSource(t, files, url, "read", base)
		require.Empty(t, result.Errors)
		require.Empty(t, result.Results)
		require.Equal(t, 1, result.FilesProcessed)
		result = lintArazzoSource(t, files, url, "missing", base)
		require.Empty(t, result.Errors)
		require.Len(t, result.Results, 1, "the source was read, and has no such operation")

		require.Zero(t, requests.Load())
	}
}

// Without files of its own, a caller still has sources fetched.
func TestArazzoSourcesAreFetchedWithoutASuppliedFilesystem(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(arazzoSourceAPI))
	}))
	t.Cleanup(server.Close)
	result := lintArazzoSource(t, nil, server.URL+"/api.yaml", "read", "")
	require.Empty(t, result.Errors)
	require.Empty(t, result.Results)
	require.Equal(t, int32(1), requests.Load())
}
