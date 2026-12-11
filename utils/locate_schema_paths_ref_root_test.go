// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/daveshanley/vacuum/model"
	drModel "github.com/pb33f/doctor/model"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// The `filter` property is reached only through a $ref to a file whose schema starts on line 1. doctor does not
// index a model reached through a $ref, and the root schema of every other file is also on line 1, so a lookup by the
// filter schema's `type` node used to return a schema from another file. The located path must stay on the filter.
func TestLocateSchemaPropertyPaths_RefRootSchemaStaysInItsFile(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"search_request.yaml": "type: object\nproperties:\n  filter:\n    $ref: filter.yaml\n",
		"filter.yaml":         "type: object\nproperties:\n  not:\n    $ref: filter.yaml\n",
		"bad_request.yaml":    "type: object\nproperties:\n  message:\n    type: string\n",
	}
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	spec := []byte("openapi: 3.0.3\ninfo:\n  title: refs\n  version: 1.0.0\npaths:\n  /search:\n    post:\n" +
		"      requestBody:\n        content:\n          application/json:\n            schema:\n" +
		"              $ref: search_request.yaml\n      responses:\n        '400':\n          description: bad\n" +
		"          content:\n            application/json:\n              schema:\n                $ref: bad_request.yaml\n")
	want := "$.paths['/search'].post.requestBody.content['application/json'].schema.properties['filter']"

	for i := 0; i < 20; i++ {
		config := datamodel.NewDocumentConfiguration()
		config.BasePath = dir
		config.AllowFileReferences = true
		document, err := libopenapi.NewDocumentWithConfiguration(spec, config)
		require.NoError(t, err)
		v3Model, err := document.BuildV3Model()
		require.NoError(t, err)
		drDocument := drModel.NewDrDocumentWithConfig(v3Model, &drModel.DrConfig{
			UseSchemaCache:     true,
			DeterministicPaths: true,
		})
		ctx := model.RuleFunctionContext{DrDocument: drDocument, Index: v3Model.Index}

		var found bool
		for _, mediaType := range drDocument.MediaTypes {
			if mediaType.GenerateJSONPath() != "$.paths['/search'].post.requestBody.content['application/json']" {
				continue
			}
			filter := mediaType.SchemaProxy.Schema.PropertiesForRead().GetOrZero("filter").SchemaForRead()
			require.NotNil(t, filter)
			lowType := filter.Value.GoLow().Type
			primary, all := LocateSchemaPropertyPaths(ctx, filter, lowType.KeyNode, lowType.ValueNode)
			assert.Equal(t, want, primary, "iteration %d", i)
			for _, path := range all {
				assert.NotContains(t, path, "responses", "iteration %d", i)
			}
			found = true
		}
		require.True(t, found)
	}
}
