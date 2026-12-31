// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package motor

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// A schema can name an address or a file in $schema and $dynamicRef. Neither is read. What could not be checked because
// of it is reported, and everything else is checked as usual.
func TestSchemaThatNamesAnAddress(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"$schema": "https://json-schema.org/draft/2020-12/schema"}`))
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "private.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"$schema": "https://json-schema.org/draft/2020-12/schema"}`), 0o600))

	for name, tc := range map[string]struct{ version, schema, shown string }{
		"$schema, address":     {"3.1.0", "{$schema: '" + server.URL + "/meta', type: object, properties: {name: {type: string}}}", server.URL + "/meta"},
		"$schema, file":        {"3.1.0", "{$schema: 'file://" + filepath.ToSlash(file) + "', type: object, properties: {name: {type: string}}}", "private.json"},
		"$schema in 3.0":       {"3.0.3", "{$schema: '" + server.URL + "/meta', type: object, properties: {name: {type: string}}}", server.URL + "/meta"},
		"$dynamicRef, address": {"3.1.0", "{type: object, properties: {name: {$dynamicRef: '" + server.URL + "/meta'}}}", server.URL + "/meta"},
		"$dynamicRef, file":    {"3.1.0", "{type: object, properties: {name: {$dynamicRef: 'file://" + filepath.ToSlash(file) + "'}}}", "private.json"},
		"known $schema":        {"3.1.0", "{$schema: 'https://json-schema.org/draft/2020-12/schema', type: object, properties: {name: {type: string}}}", ""},
	} {
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			result := ApplyRulesToRuleSet(&RuleSetExecution{
				RuleSet: rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet(), SilenceLogs: true, AllowLookup: true,
				Spec: []byte("openapi: " + tc.version + `
info: {title: a, version: '1'}
paths:
  /a:
    get:
      parameters:
        - {name: p, in: query, schema: {$ref: '#/components/schemas/Named'}, example: {name: 1}}
      responses:
        '200':
          description: ok
          content:
            application/json: {schema: {$ref: '#/components/schemas/Named'}, example: {name: 1}}
            application/xml: {schema: {$ref: '#/components/schemas/Named'}, example: '<a><name>1</name></a>'}
components:
  schemas:
    Named: ` + strings.TrimSuffix(tc.schema, "}") + `, example: {name: 1}}
    Plain: {type: string, example: 5}`),
			})
			require.Empty(t, result.Errors)
			assert.Zero(t, requests.Load())
			var messages []string
			for _, finding := range result.Results {
				if finding.Rule.Id == "oas3-valid-schema-example" {
					messages = append(messages, finding.Message)
				}
			}
			slices.Sort(messages)
			want := []string{"got number, want string", "got number, want string", "got number, want string", "got number, want string"}
			if tc.shown != "" {
				unread := "example is not checked: its schema uses `" + tc.shown + "`, which is not part of the document"
				want = []string{unread, unread, unread, unread, "got number, want string"}
			}
			assert.Equal(t, want, messages)
		})
	}
}
