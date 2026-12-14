// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package openapi

import (
	"testing"

	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

func TestPrepareDocumentSchemaValidation_IgnoresUnknownDocuments(t *testing.T) {
	assert.NotPanics(t, func() { PrepareDocumentSchemaValidation(nil) })
	assert.NotPanics(t, func() { PrepareDocumentSchemaValidation(&datamodel.SpecInfo{}) })
}

func TestPrepareDocumentSchemaValidation_FillsTheSchemaCache(t *testing.T) {
	info, err := datamodel.ExtractSpecInfo([]byte("openapi: 3.1.0\ninfo:\n  title: prepare\n  version: 1.0.0\npaths: {}\n"))
	require.NoError(t, err)

	oasSchemaCache.Delete(info.VersionNumeric)
	PrepareDocumentSchemaValidation(info)

	cached, ok := oasSchemaCache.Load(info.VersionNumeric)
	assert.True(t, ok)
	assert.NotNil(t, cached)
}
