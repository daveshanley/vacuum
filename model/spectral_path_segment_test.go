// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package model

import (
	"testing"

	"github.com/pb33f/testify/assert"
)

// appendSpectralPathSegment must split segments exactly as running both regular expressions on every segment did.
func TestAppendSpectralPathSegment_MatchesRegexSplitting(t *testing.T) {
	reference := func(path []string, pItem string) []string {
		p := paramRegex.FindStringSubmatch(pItem)
		i := indexRegex.FindStringSubmatch(pItem)
		if len(p) == 3 {
			return append(path, p[1], p[2])
		}
		if len(i) == 3 {
			return append(path, i[1], i[2])
		}
		return append(path, pItem)
	}
	for _, segment := range []string{
		"paths", "get", "responses['200']", "paths['/v1/pets/{id}']", "parameters[0]", "allOf[12]",
		"items[x]", "content['application/json']", "a[", "[0]", "['x']", "x['a b']", "x['a'][0]", "x[0]['a']",
		"schemas['Pet-2']", "name[ 1]", "examples['ü']", "", "properties['a.b']",
	} {
		assert.Equal(t, reference(nil, segment), appendSpectralPathSegment(nil, segment), segment)
	}
}
