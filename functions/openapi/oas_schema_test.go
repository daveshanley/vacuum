package openapi

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/dlclark/regexp2/v2"
	drModel "github.com/pb33f/doctor/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonschema/v6"
	"github.com/pb33f/jsonschema/v6/kind"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/libopenapi/index"
	"github.com/pb33f/testify/assert"
)

func TestOAS2Schema_GetSchema(t *testing.T) {
	def := OASSchema{}
	assert.Equal(t, "oasSchema", def.GetSchema().Name)
}

func TestOAS2Schema_RunRule(t *testing.T) {
	def := OASSchema{}
	res := def.RunRule(nil, model.RuleFunctionContext{})
	assert.Len(t, res, 0)
}

func TestOAS2Schema_RunRule_Fail(t *testing.T) {

	yml := `swagger: 2.0
wiff: waff`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas2_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 3)
}

func TestOAS2Schema_RunRule_JSONSource_Fail_SpecBorked(t *testing.T) {

	yml := `{"swagger":"2.0", hello":"there"}`

	specInfo, err := datamodel.ExtractSpecInfo([]byte(yml))

	// The malformed JSON should cause an error
	assert.Error(t, err)
	assert.Nil(t, specInfo)
	// Since we can't parse the malformed JSON, we can't run the schema validation
	// The test is confirming that malformed JSON is properly detected
}

func TestOAS2Schema_RunRule_JSONSource_Fail(t *testing.T) {

	yml := `{"swagger":"2.0", "hello":"there"}`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas2_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 2)
}

func TestOAS2Schema_RunRule_JSONSource_Fail_Unknown(t *testing.T) {

	yml := `{"swimmer":"2.0", "hello":"there"}`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas2_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 0)
}

func TestOAS2Schema_RunRule_AlmostPass(t *testing.T) {

	yml := `swagger: 2.0
info:
  contact:
    name: Hi
    url: https://quobix.com/vacuum
  license:
    name: MIT
  termsOfService: https://quobix.com/vacuum
  title: Quobix 
  version: "1.0"
paths:
  /hi:
    get:
      responses:
        "200":
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas2_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 1)
}

func TestOAS3Schema_RunRule_Pass(t *testing.T) {

	yml := `openapi: "3.0.0"
info:
  contact:
    name: Hi
    url: https://quobix.com/vacuum
  license:
    name: MIT
  termsOfService: https://quobix.com/vacuum
  title: Quobix 
  version: "1.0"
paths:
  /hi:
    get:
      responses:
        "200":
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas3_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 0)
}

func TestOAS3Schema_RunRule_Fail(t *testing.T) {

	yml := `openapi: "3.0"`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas3_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 2)
}

func TestOAS2Schema_RunRule_Success(t *testing.T) {

	yml := `swagger: '2.0'
info:
  contact:
    name: Hi
    url: https://quobix.com/vacuum
  license:
    name: MIT
  termsOfService: https://quobix.com/vacuum
  title: Quobix 
  version: "1.0"
paths:
  /hi:
    get:
      responses:
        "200":
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas2_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 0)
}

func TestOASSchema_RunRule_QuotedResponseExampleWithSmartQuote(t *testing.T) {
	yml := `openapi: 3.0.3
info:
  title: Example API
  version: 1.0.0
paths:
  /items:
    post:
      responses:
        "400":
          description: "Invalid input"
        "200":
          description: "Calculation successful"
          content:
            application/json:
              schema:
                type: object
                properties:
                  values:
                    type: array
                    items:
                      type: object
                      properties:
                        label:
                          type: string
                        value:
                          type: number
                        description:
                          type: string
                    example:
                      - label: "Sample"
                        value: 3.14
                        description: “score"`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 0)
}

func TestOASSchema_RunRule_UnquotedResponseCodeUsesValidatorMessage(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Test API
  version: 1.0.0
paths:
  /items:
    get:
      responses:
        200:
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 1)
	assert.Contains(t, res[0].Message, "Response status code keys must be strings")
	assert.NotContains(t, res[0].Message, "cannot marshal")
	assert.Equal(t, "$.paths['/items'].get.responses['200']", res[0].Path)
}

func TestOASSchema_RunRule_NonStringKeyInArrayUsesArrayPath(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Test API
  version: 1.0.0
paths:
  /items:
    get:
      parameters:
        - 1: invalid
          name: limit
          in: query
          schema:
            type: string
      responses:
        "200":
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 1)
	assert.Contains(t, res[0].Message, "OpenAPI documents require string mapping keys")
	assert.Equal(t, "$.paths['/items'].get.parameters[0]['1']", res[0].Path)
}

func TestJSONPointerToJSONPathEscapesBracketSegments(t *testing.T) {
	yml := `paths:
  /items:
    get:
      x\key:
        c'd: true`

	var root yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(yml), &root))

	path := jsonPointerToJSONPath("/paths/~1items/get/x\\key/c'd", &root)

	assert.Equal(t, "$.paths['/items'].get['x\\\\key']['c\\'d']", path)
}

// TestOASSchema_OpenAPI30_NullableValid demonstrates that nullable: true is valid at document level in OpenAPI 3.0
// See https://github.com/daveshanley/vacuum/issues/710
// See https://github.com/daveshanley/vacuum/issues/603
func TestOASSchema_OpenAPI30_NullableValid(t *testing.T) {
	yml := `openapi: 3.0.0
info:
  title: Test API
  version: 1.0.0
components:
  schemas:
    User:
      type: object
      properties:
        name:
          type: string
          nullable: true
paths:
  /users:
    get:
      responses:
        '200':
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	// should pass - nullable: true is valid in OpenAPI 3.0
	assert.Len(t, res, 0)
}

// Note: Document validation (ValidateOpenAPIDocument) already handles nullable correctly
// because it uses info.APISchema which is version-appropriate. The OpenAPI 3.1 schema
// naturally doesn't include the 'nullable' keyword, so no additional version logic needed.
// The version-aware fix was needed for examples validation, which we implemented.

// TestOASSchema_OpenAPI31_ProperNullable demonstrates proper nullable syntax at document level in OpenAPI 3.1
// See https://github.com/daveshanley/vacuum/issues/710
// See https://github.com/daveshanley/vacuum/issues/603
func TestOASSchema_OpenAPI31_ProperNullable(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Test API
  version: 1.0.0
components:
  schemas:
    User:
      type: object
      properties:
        name:
          type: [string, "null"]
paths:
  /users:
    get:
      responses:
        '200':
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	// should pass - type: [string, "null"] is the correct OpenAPI 3.1 syntax
	assert.Len(t, res, 0)
}

// TestOASSchema_OpenAPI31_BadNullable demonstrates that document validation catches nullable in OpenAPI 3.1
// See https://github.com/daveshanley/vacuum/issues/710
// See https://github.com/daveshanley/vacuum/issues/603
func TestOASSchema_OpenAPI31_BadNullable(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Test API
  version: 1.0.0
components:
  schemas:
    User:
      type: object
      properties:
        name:
          type: string
          nullable: true
paths:
  /users:
    get:
      responses:
        '200':
          description: OK`

	path := "$"

	specInfo, _ := datamodel.ExtractSpecInfo([]byte(yml))

	rule := buildOpenApiTestRuleAction(path, "oas_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, config)
	ctx.SpecInfo = specInfo

	// add doc to context
	ctx.Document, _ = libopenapi.NewDocument([]byte(yml))

	// Add DrDocument which is needed for schema checking
	m, _ := ctx.Document.BuildV3Model()
	ctx.DrDocument = drModel.NewDrDocument(m)

	def := OASSchema{}
	res := def.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)

	assert.Len(t, res, 1)
	assert.Equal(t, "The `nullable` keyword is not supported in OpenAPI 3.1. Use `type: ['string', 'null']` instead.", res[0].Message)
}

func TestExtractLeafValidationErrors_NilError(t *testing.T) {
	results := extractLeafValidationErrors(nil)
	assert.Len(t, results, 0)
}

func TestExtractLeafValidationErrors_LeafError(t *testing.T) {
	err := &jsonschema.ValidationError{
		InstanceLocation: []string{"foo", "bar"},
		ErrorKind:        &kind.Required{Missing: []string{"name"}},
		Causes:           nil,
	}
	results := extractLeafValidationErrors(err)
	assert.Len(t, results, 1)
	assert.Contains(t, results[0].message, "/foo/bar")
	assert.Contains(t, results[0].message, "missing properties")
}

func TestExtractLeafValidationErrors_NestedErrors(t *testing.T) {
	leaf1 := &jsonschema.ValidationError{
		InstanceLocation: []string{"user", "name"},
		ErrorKind:        &kind.MinLength{Want: 1},
		Causes:           nil,
	}
	leaf2 := &jsonschema.ValidationError{
		InstanceLocation: []string{"user", "age"},
		ErrorKind:        &kind.Minimum{Want: big.NewRat(0, 1)},
		Causes:           nil,
	}
	parent := &jsonschema.ValidationError{
		InstanceLocation: []string{"user"},
		ErrorKind:        nil,
		Causes:           []*jsonschema.ValidationError{leaf1, leaf2},
	}
	results := extractLeafValidationErrors(parent)
	assert.Len(t, results, 2)
}

func TestExtractLeafValidationErrors_Deduplication(t *testing.T) {
	leaf1 := &jsonschema.ValidationError{
		InstanceLocation: []string{"foo"},
		ErrorKind:        &kind.Required{Missing: []string{"bar"}},
		Causes:           nil,
	}
	leaf2 := &jsonschema.ValidationError{
		InstanceLocation: []string{"foo"},
		ErrorKind:        &kind.Required{Missing: []string{"bar"}},
		Causes:           nil,
	}
	parent := &jsonschema.ValidationError{
		InstanceLocation: []string{},
		ErrorKind:        nil,
		Causes:           []*jsonschema.ValidationError{leaf1, leaf2},
	}
	results := extractLeafValidationErrors(parent)
	assert.Len(t, results, 1)
}

func TestErrorKindToString_NilKind(t *testing.T) {
	result := errorKindToString(nil)
	assert.Equal(t, "", result)
}

func TestErrorKindToString_Required(t *testing.T) {
	result := errorKindToString(&kind.Required{Missing: []string{"name", "age"}})
	assert.Contains(t, result, "missing properties")
	assert.Contains(t, result, "name")
}

func TestErrorKindToString_AdditionalProperties(t *testing.T) {
	result := errorKindToString(&kind.AdditionalProperties{Properties: []string{"extra"}})
	assert.Contains(t, result, "additional properties not allowed")
}

func TestErrorKindToString_Type(t *testing.T) {
	result := errorKindToString(&kind.Type{Want: []string{"string"}, Got: "integer"})
	assert.Contains(t, result, "expected type")
	assert.Contains(t, result, "string")
	assert.Contains(t, result, "integer")
}

func TestErrorKindToString_Enum(t *testing.T) {
	result := errorKindToString(&kind.Enum{Want: []any{"a", "b", "c"}})
	assert.Contains(t, result, "value must be one of")
}

func TestErrorKindToString_FalseSchema(t *testing.T) {
	result := errorKindToString(&kind.FalseSchema{})
	assert.Equal(t, "property not allowed", result)
}

func TestErrorKindToString_Pattern(t *testing.T) {
	result := errorKindToString(&kind.Pattern{Want: "^[a-z]+$"})
	assert.Contains(t, result, "does not match pattern")
	assert.Contains(t, result, "^[a-z]+$")
}

func TestErrorKindToString_MinLength(t *testing.T) {
	result := errorKindToString(&kind.MinLength{Want: 5})
	assert.Contains(t, result, "length must be >=")
	assert.Contains(t, result, "5")
}

func TestErrorKindToString_MaxLength(t *testing.T) {
	result := errorKindToString(&kind.MaxLength{Want: 10})
	assert.Contains(t, result, "length must be <=")
	assert.Contains(t, result, "10")
}

func TestErrorKindToString_Minimum(t *testing.T) {
	result := errorKindToString(&kind.Minimum{Want: big.NewRat(0, 1)})
	assert.Contains(t, result, "must be >=")
}

func TestErrorKindToString_Maximum(t *testing.T) {
	result := errorKindToString(&kind.Maximum{Want: big.NewRat(100, 1)})
	assert.Contains(t, result, "must be <=")
	assert.Contains(t, result, "100")
}

func TestErrorKindToString_MinItems(t *testing.T) {
	result := errorKindToString(&kind.MinItems{Want: 1})
	assert.Contains(t, result, "must have >=")
	assert.Contains(t, result, "items")
}

func TestErrorKindToString_MaxItems(t *testing.T) {
	result := errorKindToString(&kind.MaxItems{Want: 5})
	assert.Contains(t, result, "must have <=")
	assert.Contains(t, result, "items")
}

func TestErrorKindToString_MinProperties(t *testing.T) {
	result := errorKindToString(&kind.MinProperties{Want: 1})
	assert.Contains(t, result, "must have >=")
	assert.Contains(t, result, "properties")
}

func TestErrorKindToString_MaxProperties(t *testing.T) {
	result := errorKindToString(&kind.MaxProperties{Want: 10})
	assert.Contains(t, result, "must have <=")
	assert.Contains(t, result, "properties")
}

func TestErrorKindToString_Const(t *testing.T) {
	result := errorKindToString(&kind.Const{Want: "fixed"})
	assert.Contains(t, result, "must be")
	assert.Contains(t, result, "fixed")
}

func TestErrorKindToString_Format(t *testing.T) {
	result := errorKindToString(&kind.Format{Want: "email"})
	assert.Contains(t, result, "invalid format")
	assert.Contains(t, result, "email")
}

func TestExtractLeafValidationErrors_StableAcrossCauseOrder(t *testing.T) {
	for _, errorKind := range []jsonschema.ErrorKind{&kind.MinLength{Want: 1}, &kind.Enum{}} {
		first := &jsonschema.ValidationError{InstanceLocation: []string{"alpha"}, ErrorKind: errorKind}
		second := &jsonschema.ValidationError{InstanceLocation: []string{"beta"}, ErrorKind: errorKind}
		forward := extractLeafValidationErrors(&jsonschema.ValidationError{Causes: []*jsonschema.ValidationError{first, second}})
		reverse := extractLeafValidationErrors(&jsonschema.ValidationError{Causes: []*jsonschema.ValidationError{second, first}})
		assert.Len(t, forward, 2)
		assert.Equal(t, forward, reverse, "cause traversal order must not change diagnostic messages")
		assert.Contains(t, forward[0].message, "/alpha")
		assert.Contains(t, forward[1].message, "/beta")
	}
}

func TestExtractLeafValidationErrorsStableAcrossCauseOrder(t *testing.T) {
	first := &jsonschema.ValidationError{InstanceLocation: []string{"paths", "/first", "pattern"}, ErrorKind: &kind.Format{Want: "regex"}}
	second := &jsonschema.ValidationError{InstanceLocation: []string{"paths", "/second", "pattern"}, ErrorKind: &kind.Format{Want: "regex"}}
	forward := extractLeafValidationErrors(&jsonschema.ValidationError{Causes: []*jsonschema.ValidationError{first, second}})
	reverse := extractLeafValidationErrors(&jsonschema.ValidationError{Causes: []*jsonschema.ValidationError{second, first}})
	assert.Len(t, forward, 2)
	assert.Equal(t, forward, reverse)
	assert.Contains(t, forward[0].message, "/~1first/")
	assert.Contains(t, forward[1].message, "/~1second/")
}

func runOASSchemaOnYAML(t *testing.T, yml string) []model.RuleFunctionResult {
	t.Helper()
	specInfo, err := datamodel.ExtractSpecInfo([]byte(yml))
	assert.NoError(t, err)

	rule := buildOpenApiTestRuleAction("$", "oas3_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	ctx.Index = index.NewSpecIndexWithConfig(specInfo.RootNode, index.CreateOpenAPIIndexConfig())
	ctx.SpecInfo = specInfo
	ctx.Document, err = libopenapi.NewDocument([]byte(yml))
	assert.NoError(t, err)

	return OASSchema{}.RunRule([]*yaml.Node{specInfo.RootNode}, ctx)
}

const oasSchemaPatternDocument = `openapi: %s
info:
  title: Regex pattern repro
  version: 1.0.0
paths:
  /durations:
    get:
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  value:
                    type: string
                    pattern: '%s'`

// https://github.com/daveshanley/vacuum/issues/1068
func TestOASSchema_ECMAScriptPatterns(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for _, pattern := range []string{
			`^P(?=\d)(\d+Y)?(\d+M)?(\d+D)?$`,
			`^[a-z]{1,2048}$`,
			`(?=[(?>])`,
			`(?=\(\?#comment\))`,
			`(?<name>a)\k<name>`,
			`(?=a)\k<1>`,
		} {
			t.Run(version+" "+pattern, func(t *testing.T) {
				res := runOASSchemaOnYAML(t, fmt.Sprintf(oasSchemaPatternDocument, version, pattern))
				assert.Len(t, res, 0)
			})
		}
	}
}

func TestOASSchema_InvalidPatternStillReported(t *testing.T) {
	for _, pattern := range []string{
		`^[a-z`,
		`(?>a)`,
		`(?#comment)abc`,
		`(?=a)(?i)a`,
		`\k<1>(?<name>a)`,
	} {
		t.Run(pattern, func(t *testing.T) {
			res := runOASSchemaOnYAML(t, fmt.Sprintf(oasSchemaPatternDocument, "3.0.3", pattern))
			if assert.Len(t, res, 1) {
				assert.Contains(t, res[0].Message, "/properties/value/pattern")
				assert.Contains(t, res[0].Message, "invalid format")
			}
		})
	}
}

func TestCompileOASSchemaRegexp(t *testing.T) {
	rx, err := compileOASSchemaRegexp(`^x-`)
	assert.NoError(t, err)
	assert.IsType(t, &regexp.Regexp{}, rx, "RE2-compatible expressions keep using Go's regexp")
	assert.True(t, rx.MatchString("x-foo"))

	rx, err = compileOASSchemaRegexp(`^P(?=\d)(\d+Y)?$`)
	assert.NoError(t, err)
	assert.IsType(t, oasSchemaRegexp{}, rx)
	assert.True(t, rx.MatchString("P1Y"))
	assert.False(t, rx.MatchString("PY"))
	assert.Equal(t, `^P(?=\d)(\d+Y)?$`, rx.String())

	// ECMAScript semantics: \d only matches ASCII digits.
	rx, err = compileOASSchemaRegexp(`^(?=\d)\d$`)
	assert.NoError(t, err)
	assert.True(t, rx.MatchString("3"))
	assert.False(t, rx.MatchString("\u0663"))

	_, err = compileOASSchemaRegexp(`^[a-z`)
	assert.Error(t, err)
}

func TestGetOrCompileOASSchemaUsesECMAScriptRegexEngine(t *testing.T) {
	const version = float32(99)
	oasSchemaCache.Delete(version)
	t.Cleanup(func() { oasSchemaCache.Delete(version) })

	compiled, err := getOrCompileOASSchema(`{"$schema":"http://json-schema.org/draft-07/schema#","type":"string","format":"regex"}`, version)
	if assert.NoError(t, err) {
		assert.NoError(t, compiled.Validate(`^P(?=\d)(\d+Y)?$`))
		assert.NoError(t, compiled.Validate(`^[a-z]{1,2048}$`))
		assert.Error(t, compiled.Validate(`^[a-z`))
	}
}

func TestOASSchemaRegexpMatchTimeoutIsNoMatch(t *testing.T) {
	rx := regexp2.MustCompile(`^(a+)+$`, regexp2.ECMAScript)
	rx.MatchTimeout = time.Millisecond
	assert.False(t, oasSchemaRegexp{rx}.MatchString(strings.Repeat("a", 64)+"!"))
}
