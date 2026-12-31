// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package model

import (
	"testing"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/assert"
)

// A segment with one bracket must split exactly as running both regular expressions on every segment did.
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
		"items[x]", "content['application/json']", "a[", "[0]", "['x']", "x['a b']",
		"schemas['Pet-2']", "name[ 1]", "examples['ü']", "", "properties['a.b']",
	} {
		assert.Equal(t, reference(nil, segment), appendSpectralPathSegment(nil, segment), segment)
	}
}

func TestAppendSpectralPathSegment_KeepsEveryBracket(t *testing.T) {
	for segment, expected := range map[string][]string{
		"paths['/b']['post']":              {"paths", "/b", "post"},
		"paths['/b']['post']['responses']": {"paths", "/b", "post", "responses"},
		`paths["/b"]["post"]`:              {"paths", "/b", "post"},
		"x['a'][0]":                        {"x", "a", "0"},
		"x[0]['a']":                        {"x", "0", "a"},
		"x[0][1]":                          {"x", "0", "1"},
		"$['paths']['/b']['post']":         {"paths", "/b", "post"},
		"['/b']['post']":                   {"/b", "post"},
		"x-tags['a']['b']":                 {"x-tags", "a", "b"},
		"paths['/a b']['x[0]']":            {"paths", "/a b", "x[0]"},
		`paths["/it's"]['post']`:           {"paths", "/it's", "post"},
		`paths['/it\'s']['post']`:          {"paths", "/it's", "post"},
		"paths['/b']['post']~":             {"paths", "/b", "post"},
		"paths['/b'][*]":                   {"paths", "/b", "[*]"},
		"paths['/b']['post'][?(@":          {"paths", "/b", "post", "[?(@"},
		"paths['/b']['post":                {"paths", "/b", "['post"},
	} {
		assert.Equal(t, expected, appendSpectralPathSegment(nil, segment), segment)
	}
}

func TestSpectralReportKeepsConsecutiveBracketSegments(t *testing.T) {
	result := RuleFunctionResult{
		Rule:      &Rule{Id: "r", Severity: SeverityWarn},
		Path:      "$.paths['/b']['post'].responses['201']",
		StartNode: &yaml.Node{Line: 2, Column: 3}, EndNode: &yaml.Node{Line: 2, Column: 8},
	}
	report := NewRuleResultSet([]RuleFunctionResult{result}).GenerateSpectralReport("api.yaml")
	assert.Equal(t, []string{"paths", "/b", "post", "responses", "201"}, report[0].Path)
}
