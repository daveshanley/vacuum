// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package repair

import (
	"strings"
	"testing"

	"github.com/pb33f/testify/require"
)

func TestRenameDataPathTellsNamesFromData(t *testing.T) {
	for pointer, data := range map[string]bool{
		"/paths/~1pets/get/responses/default/content/application~1json/schema":  false,
		"/paths/~1pets/get/responses/200/content/application~1json/example/id":  true,
		"/paths/~1pets/get/responses/200/content/application~1json/examples/a":  true,
		"/components/schemas/Pet/properties/example":                            false,
		"/components/schemas/Pet/properties/example/default":                    true,
		"/components/schemas/Pet/properties/properties/example":                 true,
		"/components/schemas/Pet/properties/x-thing/properties/name":            false,
		"/components/schemas/Pet/x-thing/properties/name":                       true,
		"/components/schemas/default/properties/enum/items":                     false,
		"/components/schemas/Pet/enum/0":                                        true,
		"/components/parameters/default/schema":                                 false,
		"/servers/0/variables/region/default":                                   true,
		"/components/schemas/Pet/properties/name":                               false,
		"/paths/~1example/get/responses/200/headers/default/schema/const/value": true,
	} {
		parts, err := tokens(pointer)
		require.NoError(t, err)
		require.Equal(t, data, renameDataPath(parts), pointer)
	}
}

// A rename in YAML keeps the order, the comments and the quoting of everything it touches, and reaches the data a
// reference carries the schema to: here a response named default, and a list of the schema.
func TestReviewedPropertyRenameThroughReferencesKeepsTheDocument(t *testing.T) {
	source := `openapi: 3.1.0
paths:
  /stations:
    get:
      responses:
        default:
          content:
            application/json:
              schema:
                type: array
                items:
                  $ref: '#/components/schemas/Station'
              example:
                - id: a1 # first
                  country_code: DE
                  example: kept
                - country_code: 'FR'
                  id: b2
components:
  schemas:
    Station:
      type: object
      required:
        - id
        - country_code
      properties:
        id:
          type: string
        country_code:
          type: string
          description: 'Keep quotes'
        example:
          type: string
`
	plan, err := ReviewedPlan("source", []byte(source), []Finding{{RuleID: "camel-case-properties", Pointer: "/components/schemas/Station/properties/country_code"}})
	require.NoError(t, err)
	require.Empty(t, plan.Declined)
	got, err := Apply("source", []byte(source), plan)
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(source, "country_code", "countryCode"), string(got))
}

// Properties may be called schema and example. Together they are a map of names, not a value and its description,
// so a rename inside one leaves the other alone.
func TestReviewedPropertyRenameDoesNotReadAMapOfNamesAsData(t *testing.T) {
	source := `components:
  schemas:
    Thing:
      type: object
      properties:
        schema:
          type: object
          properties:
            some_key:
              type: string
        example:
          type: object
          some_key: kept
`
	plan, err := ReviewedPlan("source", []byte(source), []Finding{{RuleID: "camel-case-properties", Pointer: "/components/schemas/Thing/properties/schema/properties/some_key"}})
	require.NoError(t, err)
	require.Empty(t, plan.Declined)
	got, err := Apply("source", []byte(source), plan)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(source, "some_key:\n", "someKey:\n", 1), string(got))
}
