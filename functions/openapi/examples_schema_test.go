// Copyright 2023-2024 Princess Beef Heavy Industries, LLC / Dave Shanley
// https://pb33f.io

package openapi

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	drModel "github.com/pb33f/doctor/model"
	drV3 "github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/testify/assert"
)

func TestExamplesSchema(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          type: string
      examples:
        - id: smoked`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)

}

func TestCloneSchemaForExampleValidation_ResolvesSequenceLocalRefs(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Composed:
      allOf:
        - $ref: '#/components/schemas/UserData'
        - type: object
          properties:
            message:
              type: string
      example:
        subscriptionStatus: REFUNDED
        message: ok
    UserData:
      type: object
      properties:
        subscriptionStatus:
          type: string
          enum:
            - REFUNDED`

	ctx, schema := buildExampleSchemaCloneContext(t, yml, "Composed")
	cloned := cloneSchemaForExampleValidation(schema, ctx)
	assert.NotNil(t, cloned)
	if cloned == nil {
		return
	}
	assert.False(t, containsLocalRef(cloned.GoLow().GetRootNode()))
}

func BenchmarkCloneSchemaForExampleValidation_LargeLocalRefClosure(b *testing.B) {
	ctx, schema := buildExampleSchemaCloneContext(b, buildLargeLocalRefExampleDocument(750), "Composed")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if cloned := cloneSchemaForExampleValidation(schema, ctx); cloned == nil {
			b.Fatal("expected cloned schema")
		}
	}
}

func BenchmarkExamplesSchema_ManyNamedExamplesSharedSchema(b *testing.B) {
	ctx, _ := buildExampleSchemaCloneContext(b, buildManyNamedExamplesDocument(20), "Composed")
	def := ExamplesSchema{}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if res := def.RunRule(nil, ctx); len(res) > 0 {
			b.Fatalf("expected no validation results, got %#v", res)
		}
	}
}

func TestExamplesSchema_TrainTravel(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Station:
      type: object
      properties:
        id:
          type: string
          format: uuid
          examples:
            - efdbb9d1-02c2-4bc3-afb7-6788d8782b1e
            - b2e783e1-c824-4d63-b37a-d8d698862f1d`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)

}

func buildExampleSchemaCloneContext(tb testing.TB, yml, schemaName string) (model.RuleFunctionContext, *drV3.Schema) {
	tb.Helper()

	document, err := libopenapi.NewDocument([]byte(yml))
	assert.NoError(tb, err)

	m, modelErrors := document.BuildV3Model()
	assert.Empty(tb, modelErrors)

	drDocument := drModel.NewDrDocument(m)
	rule := buildOpenApiTestRuleAction("$", "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	for _, schema := range drDocument.Schemas {
		if schema.Name == schemaName || schema.GenerateJSONPath() == "$.components.schemas['"+schemaName+"']" {
			return ctx, schema
		}
	}
	tb.Fatalf("schema %q not found", schemaName)
	return model.RuleFunctionContext{}, nil
}

func containsLocalRef(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	if node.Kind == yaml.MappingNode {
		for idx := 0; idx+1 < len(node.Content); idx += 2 {
			key := node.Content[idx]
			value := node.Content[idx+1]
			if key != nil && key.Value == "$ref" && value != nil && strings.HasPrefix(value.Value, "#/") {
				return true
			}
		}
	}
	for _, child := range node.Content {
		if containsLocalRef(child) {
			return true
		}
	}
	return false
}

func buildLargeLocalRefExampleDocument(schemaCount int) string {
	var b strings.Builder
	b.WriteString(`openapi: 3.1
components:
  schemas:
`)
	for i := 0; i < schemaCount; i++ {
		fmt.Fprintf(&b, `    Padding%d:
      type: object
      properties:
        id:
          type: string
        label:
          type: string
`, i)
	}
	b.WriteString(`    Composed:
      allOf:
        - $ref: '#/components/schemas/UserData'
        - type: object
          properties:
            message:
              type: string
      example:
        subscriptionStatus: REFUNDED
        message: ok
    UserData:
      type: object
      properties:
        subscriptionStatus:
          type: string
          enum:
            - REFUNDED
`)
	return b.String()
}

func buildManyNamedExamplesDocument(exampleCount int) string {
	var b strings.Builder
	b.WriteString(`openapi: 3.1
paths:
  /users:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Composed'
              examples:
`)
	for i := 0; i < exampleCount; i++ {
		fmt.Fprintf(&b, `                example%d:
                  value:
                    subscriptionStatus: REFUNDED
                    message: ok
`, i)
	}
	b.WriteString(`components:
  schemas:
    Composed:
      allOf:
        - $ref: '#/components/schemas/UserData'
        - type: object
          properties:
            message:
              type: string
    UserData:
      type: object
      properties:
        subscriptionStatus:
          type: string
          enum:
            - REFUNDED
`)
	return b.String()
}

func TestExamplesSchema_Invalid(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          type: string
      additionalProperties: false
      examples:
        - id: smoked
          name: illegal`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 1)
	assert.Equal(t, "additional properties 'name' not allowed", res[0].Message)
	assert.Equal(t, "$.components.schemas['Herbs'].examples[0]", res[0].Path)

}

func TestExamplesSchema_Valid_OneOf(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          oneOf:
            - type: string
              const: smoked
            - type: integer
              const: 1
      examples:
        - id: smoked`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)

}

func TestExamplesSchema_Valid_OneOf_Int(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          oneOf:
            - type: string
              const: smoked
            - type: integer
              const: 1
      examples:
        - id: 1`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)

}

func TestExamplesSchema_Invalid_OneOf(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          oneOf:
            - type: string
              const: smoked
            - type: integer
              const: 1
      examples:
        - id: eaten`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 2)
	assert.Equal(t, "value must be 'smoked'", res[0].Message)
	assert.Equal(t, "$.components.schemas['Herbs'].examples[0]", res[0].Path)
	assert.Equal(t, "got string, want integer", res[1].Message)
	assert.Equal(t, "$.components.schemas['Herbs'].examples[0]", res[1].Path)

}

func TestExamplesSchema_ExampleProp(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          oneOf:
            - type: string
              const: smoked
            - type: integer
              const: 1
      example:
        id: smoked`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)

}

func TestExamplesSchema_ExampleProp_Failed(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Herbs:
      type: object
      properties:
        id:
          oneOf:
            - type: string
              const: smoked
            - type: integer
              const: 1
      example:
        id: baked`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 2)
	assert.Equal(t, "value must be 'smoked'", res[0].Message)
	assert.Equal(t, "$.components.schemas['Herbs'].example", res[0].Path)
	assert.Equal(t, "got string, want integer", res[1].Message)
	assert.Equal(t, "$.components.schemas['Herbs'].example", res[1].Path)

}

func TestExamplesSchema_Param_Valid(t *testing.T) {
	yml := `openapi: 3.1
components:
  parameters:
    Herbs:
      in: header
      name: herbs
      schema:
        type: object
        properties:
          id:
            type: string
            const: spicy
      examples:
        - id: spicy`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)

}

func TestExamplesSchema_Param_Invalid(t *testing.T) {
	yml := `openapi: 3.1
components:
  parameters:
    Herbs:
      in: header
      name: herbs
      schema:
        type: object
        properties:
          id:
            type: string
            const: spicy
      examples:
        sammich:
          value:
            id: crispy`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 1)
	assert.Equal(t, "value must be 'spicy'", res[0].Message)
	assert.Equal(t, "$.components.parameters['Herbs'].examples['sammich']", res[0].Path)

}

func TestExamplesSchema_Header_Invalid(t *testing.T) {
	yml := `openapi: 3.1
paths:
  /herbs:
    get:
      responses:
        "200":
          headers:
            "Herbs":
              schema:
                type: string
                const: tasty
              examples:
                sammich:
                  value: crispy
                  
      `

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 1)
	assert.Equal(t, "value must be 'tasty'", res[0].Message)
	assert.Equal(t, "$.paths['/herbs'].get.responses['200'].headers['Herbs'].examples['sammich']", res[0].Path)

}

func TestExamplesSchema_MT_Invalid(t *testing.T) {
	yml := `openapi: 3.1
paths:
  /herbs:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: string
                const: tasty
              examples:
                sammich:
                  value: crispy
                  
      `

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 1)
	assert.Equal(t, "value must be 'tasty'", res[0].Message)
	assert.Equal(t, "$.paths['/herbs'].get.responses['200'].content['application/json'].examples['sammich']", res[0].Path)

}

/*
components:
  schemas:
    Test:
      type: array
      description: Test array with numbers
      items:
        type: number
      example:
        - 0 # <- This gives a warning
        - 0
        - 0
*/

func TestExamplesSchema_HandleJSONTime(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    badDate:
      type: string
      description: a bad time.
      format: date-time
      example: 2022-08-07T12:12:00Z`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)
}

// https://github.com/daveshanley/vacuum/issues/615
func TestExamplesSchema_HandleArrays(t *testing.T) {
	yml := `openapi: 3.1.0
components:
  schemas: 
    Test:
      type: array
      description: Test array with numbers
      items:
        type: number
      example:          
        - 0
        - 0
        - 0`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)
}

// TestExamplesSchema_OpenAPI30_Nullable demonstrates that nullable: true works correctly in OpenAPI 3.0
// See https://github.com/daveshanley/vacuum/issues/710
// See https://github.com/daveshanley/vacuum/issues/603
func TestExamplesSchema_OpenAPI30_Nullable(t *testing.T) {
	yml := `openapi: 3.0.0
info:
  title: Test
  version: 1.0.0
components:
  schemas:
    User:
      type: object
      properties:
        name:
          type: string
          nullable: true
      example:
        name: null`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// should pass - nullable: true is valid in OpenAPI 3.0
	assert.Len(t, res, 0)
}

// TestExamplesSchema_OpenAPI31_NullableInvalid demonstrates that nullable: true fails in OpenAPI 3.1
// See https://github.com/daveshanley/vacuum/issues/710
// See https://github.com/daveshanley/vacuum/issues/603
func TestExamplesSchema_OpenAPI31_NullableInvalid(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Test
  version: 1.0.0
components:
  schemas:
    User:
      type: object
      properties:
        name:
          type: string
          nullable: true
      example:
        name: null`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	// nullable is invalid in OpenAPI 3.1+, verify the validator reports a schema compilation failure.
	userSchema := m.Model.Components.Schemas.GetOrZero("User").Schema()
	if assert.NotNil(t, userSchema) && assert.NotNil(t, userSchema.Example) {
		var example any
		_ = userSchema.Example.Decode(&example)

		validator := schema_validation.NewSchemaValidator()
		valid, validationErrors := validator.ValidateSchemaObjectWithVersion(userSchema, example, 3.1)
		assert.False(t, valid)
		if assert.Greater(t, len(validationErrors), 0) {
			assert.Equal(t, "schema compilation failed", validationErrors[0].Message)
			assert.Contains(t, validationErrors[0].Reason, "OpenAPI keyword 'nullable'")
		}
	}

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// examples_schema currently emits only schema validation failures, not schema compile failures.
	assert.Len(t, res, 0)
}

// TestExamplesSchema_OpenAPI31_ProperNullable demonstrates proper nullable syntax in OpenAPI 3.1
// See https://github.com/daveshanley/vacuum/issues/710
// See https://github.com/daveshanley/vacuum/issues/603
func TestExamplesSchema_OpenAPI31_ProperNullable(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Test
  version: 1.0.0
components:
  schemas:
    User:
      type: object
      properties:
        name:
          type: [string, "null"]
      example:
        name: null`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// should pass - type: [string, "null"] is the correct OpenAPI 3.1 syntax
	assert.Len(t, res, 0)
}

// TestExamplesSchema_Issue520_OneOfNonDiscriminant tests the specific issue from #520
// where oneOf validation was not being reported due to non-discriminant alternatives
func TestExamplesSchema_Issue520_OneOfNonDiscriminant(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Issue 520 Test
  version: 1.0.0
components:
  schemas:
    Test:
      type: object
      oneOf:
        - properties:
            pim:
              type: string
        - properties:
            pam:
              type: string
      example:
        pam: nop`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// Should detect oneOf violation - example matches both alternatives
	// The example {pam: "nop"} matches:
	// 1. First alternative (allows objects with "pim" property - no required fields)
	// 2. Second alternative (allows objects with "pam" property - example has "pam")
	// Since oneOf requires exactly one match, this should be invalid
	assert.Len(t, res, 1)
	assert.Contains(t, res[0].Message, "'oneOf' failed")
	assert.Contains(t, res[0].Message, "subschemas 0, 1 matched")
	assert.Equal(t, "$.components.schemas['Test'].example", res[0].Path)
}

func TestExamplesSchema_CustomConfiguration(t *testing.T) {
	// This test demonstrates how to use the new MaxConcurrentValidations and ValidationTimeout
	// configuration fields in RuleFunctionContext for programmatic control
	yml := `openapi: 3.1
components:
  schemas:
    Product:
      type: object
      properties:
        name:
          type: string
        price:
          type: number
      example:
        name: "Widget"
        price: 19.99`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	// Configure custom timeout and concurrency limits
	// These values can be set programmatically to control resource usage
	ctx.MaxConcurrentValidations = 5        // Limit to 5 concurrent validations (default: 10)
	ctx.ValidationTimeout = 5 * time.Second // 5 second timeout (default: 10 seconds)

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// Valid example should pass
	assert.Len(t, res, 0)
}

// TestExamplesSchema_StrictMode_DetectsUndeclaredProperty tests that strict mode
// detects undeclared properties in examples that are technically valid JSON Schema.
func TestExamplesSchema_StrictMode_DetectsUndeclaredProperty(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Pet:
      type: object
      properties:
        name:
          type: string
      example:
        name: "Fluffy"
        extra: "undeclared"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	opts := map[string]string{"strictMode": "true"}
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 1)
	assert.Contains(t, res[0].Message, "undeclared property 'extra'")
}

// TestExamplesSchema_StrictMode_PassesWithDeclaredProperties tests that strict mode
// passes when all properties are declared.
func TestExamplesSchema_StrictMode_PassesWithDeclaredProperties(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Pet:
      type: object
      properties:
        name:
          type: string
        tag:
          type: string
      example:
        name: "Fluffy"
        tag: "cute"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	opts := map[string]string{"strictMode": "true"}
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)
}

// TestExamplesSchema_StrictMode_DisabledByDefault tests that undeclared properties
// are not reported when strict mode is not enabled (default behavior).
func TestExamplesSchema_StrictMode_DisabledByDefault(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Pet:
      type: object
      properties:
        name:
          type: string
      example:
        name: "Fluffy"
        extra: "undeclared"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	// No strictMode option - should NOT report undeclared properties
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 0)
}

// TestExamplesSchema_StrictMode_NestedObjects tests that strict mode detects
// undeclared properties in nested objects.
func TestExamplesSchema_StrictMode_NestedObjects(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    Pet:
      type: object
      properties:
        name:
          type: string
        address:
          type: object
          properties:
            city:
              type: string
      example:
        name: "Fluffy"
        address:
          city: "London"
          unknown: "extra"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	opts := map[string]string{"strictMode": "true"}
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	assert.Len(t, res, 1)
	assert.Contains(t, res[0].Message, "undeclared property 'unknown'")
}

// TestExamplesSchema_StrictMode_ResponseUsesDirectionResponse tests that strict mode
// correctly uses DirectionResponse for response examples (writeOnly properties ignored).
func TestExamplesSchema_StrictMode_ResponseUsesDirectionResponse(t *testing.T) {
	yml := `openapi: 3.1
paths:
  /pets:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  name:
                    type: string
                  password:
                    type: string
                    writeOnly: true
              example:
                name: "Fluffy"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	opts := map[string]string{"strictMode": "true"}
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// Should pass - writeOnly property 'password' is correctly ignored in response
	assert.Len(t, res, 0)
}

// TestExamplesSchema_StrictMode_RequestUsesDirectionRequest tests that strict mode
// correctly uses DirectionRequest for request body examples (readOnly properties ignored).
func TestExamplesSchema_StrictMode_RequestUsesDirectionRequest(t *testing.T) {
	yml := `openapi: 3.1
paths:
  /pets:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: string
                id:
                  type: integer
                  readOnly: true
            example:
              name: "Fluffy"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	opts := map[string]string{"strictMode": "true"}
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// Should pass - readOnly property 'id' is correctly ignored in request
	assert.Len(t, res, 0)
}

// TestExamplesSchema_StrictMode_SkipsNonObjectExamples tests that strict mode
// does not run on array or primitive examples.
func TestExamplesSchema_StrictMode_SkipsNonObjectExamples(t *testing.T) {
	yml := `openapi: 3.1
components:
  schemas:
    StringList:
      type: array
      items:
        type: string
      example:
        - "one"
        - "two"`

	document, err := libopenapi.NewDocument([]byte(yml))
	if err != nil {
		panic(fmt.Sprintf("cannot create new document: %e", err))
	}

	m, _ := document.BuildV3Model()
	path := "$"

	drDocument := drModel.NewDrDocument(m)

	opts := map[string]string{"strictMode": "true"}
	rule := buildOpenApiTestRuleAction(path, "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)

	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	def := ExamplesSchema{}
	res := def.RunRule(nil, ctx)

	// Should pass - array examples are not object maps, so strict validation is skipped
	assert.Len(t, res, 0)
}

func TestExamplesSchema_GetSchema_AdvertisesAssertionOptions(t *testing.T) {
	schema := (ExamplesSchema{}).GetSchema()

	assert.Equal(t, "oasExampleSchema", schema.Name)
	assert.Equal(t, 3, schema.MaxProperties)
	assert.Len(t, schema.Properties, 3)
	assert.Equal(t, "strictMode", schema.Properties[0].Name)
	assert.Equal(t, "formatAssertions", schema.Properties[1].Name)
	assert.Equal(t, "contentAssertions", schema.Properties[2].Name)
}

func TestExamplesSchema_FormatAssertions_Issue930(t *testing.T) {
	yml := `openapi: 3.0.3
info:
  title: Issue 930
  version: 1.0.0
paths: {}
components:
  schemas:
    Registration:
      type: object
      properties:
        registration_date:
          type: string
          format: date-time
          example: nullable datetime
          nullable: true`

	tests := []struct {
		name    string
		opts    map[string]string
		wantLen int
	}{
		{name: "disabled by default", wantLen: 0},
		{name: "explicitly disabled", opts: map[string]string{"formatAssertions": "false"}, wantLen: 0},
		{name: "enabled", opts: map[string]string{"formatAssertions": "true"}, wantLen: 1},
		{name: "malformed value remains disabled", opts: map[string]string{"formatAssertions": "sometimes"}, wantLen: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := runExamplesSchemaRule(t, yml, tt.opts)
			assert.Len(t, res, tt.wantLen)
			if tt.wantLen > 0 {
				assert.Contains(t, strings.ToLower(res[0].Message), "date-time")
			}
		})
	}
}

func TestExamplesSchema_FormatAssertions_ValidDateTime(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Valid date-time
  version: 1.0.0
paths: {}
components:
  schemas:
    Timestamp:
      type: string
      format: date-time
      example: "2026-07-10T12:30:32Z"`

	res := runExamplesSchemaRule(t, yml, map[string]string{"formatAssertions": "true"})
	assert.Len(t, res, 0)
}

func TestExamplesSchema_ContentAssertions(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Content assertions
  version: 1.0.0
paths: {}
components:
  schemas:
    EncodedPayload:
      type: string
      contentEncoding: base64
      example: "not base64!"`

	assert.Len(t, runExamplesSchemaRule(t, yml, nil), 0)
	res := runExamplesSchemaRule(t, yml, map[string]string{"contentAssertions": "true"})
	assert.Len(t, res, 1)
}

func TestExamplesSchema_AssertionOptionsCombineWithStrictMode(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Combined assertions
  version: 1.0.0
paths: {}
components:
  schemas:
    Event:
      type: object
      properties:
        occurredAt:
          type: string
          format: date-time
      example:
        occurredAt: "2026-07-10T12:30:32Z"
        undeclared: true`

	res := runExamplesSchemaRule(t, yml, map[string]string{
		"formatAssertions": "true",
		"strictMode":       "true",
	})
	assert.Len(t, res, 1)
	assert.Contains(t, res[0].Message, "undeclared property 'undeclared'")
}

func runExamplesSchemaRule(t *testing.T, yml string, opts map[string]string) []model.RuleFunctionResult {
	t.Helper()

	document, err := libopenapi.NewDocument([]byte(yml))
	assert.NoError(t, err)
	if err != nil {
		return nil
	}

	m, errs := document.BuildV3Model()
	assert.Nil(t, errs)
	if m == nil {
		return nil
	}

	drDocument := drModel.NewDrDocument(m)
	rule := buildOpenApiTestRuleAction("$", "examples_schema", "", opts)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), opts)
	ctx.Document = document
	ctx.DrDocument = drDocument
	ctx.Rule = &rule

	return (ExamplesSchema{}).RunRule(nil, ctx)
}

func TestIssue976_NotValidationErrorMessage(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    Example:
      type: object
      additionalProperties: false
      properties:
        enabled:
          type: boolean
        reason:
          type: string
      if:
        properties:
          enabled:
            const: true
        required:
          - enabled
      then:
        not:
          required:
            - reason
      example:
        enabled: true
        reason: This should not be present`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: property `reason` must not be present", res[0].Message)
	assert.Equal(t, "$.components.schemas['Example'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_RootNotType(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    NoString:
      not:
        type: string
      example: hello`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: value must not be of type `string`", res[0].Message)
	assert.Equal(t, "$.components.schemas['NoString'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_CombinedConstraints(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    RestrictedRange:
      not:
        minimum: 10
        maximum: 20
      example: 15`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: matches the schema excluded by not", res[0].Message)
	assert.Equal(t, "$.components.schemas['RestrictedRange'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_MixedErrors(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    Mixed:
      type: object
      properties:
        a:
          type: string
        b:
          not:
            type: integer
      example:
        a: 42
        b: 42`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 2)
	var notMsg, strMsg string
	for _, r := range res {
		if strings.Contains(r.Message, "violates `not`") {
			notMsg = r.Message
		} else if strings.Contains(r.Message, "string") {
			strMsg = r.Message
		}
	}
	assert.Equal(t, "example violates `not`: value must not be of type `integer`", notMsg)
	assert.Contains(t, strMsg, "string")
}

func TestIssue976_NotValidationErrorMessage_EmptyConst(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    EmptyConst:
      not:
        type: string
        const: ""
      example: ""`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: matches the schema excluded by not", res[0].Message)
	assert.Equal(t, "$.components.schemas['EmptyConst'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_ObjectAndArrayConst(t *testing.T) {
	ymlObj := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    ObjectConst:
      not:
        const:
          role: admin
      example:
        role: admin`

	resObj := runExamplesSchemaRule(t, ymlObj, nil)
	assert.Len(t, resObj, 1)
	assert.Equal(t, "example violates `not`: matches the schema excluded by not", resObj[0].Message)

	ymlArr := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    ArrayConst:
      not:
        const:
          - 1
          - 2
      example:
        - 1
        - 2`

	resArr := runExamplesSchemaRule(t, ymlArr, nil)
	assert.Len(t, resArr, 1)
	assert.Equal(t, "example violates `not`: matches the schema excluded by not", resArr[0].Message)
}

func TestIssue976_NotValidationErrorMessage_AbsentProperty(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    CheckStatus:
      not:
        properties:
          status:
            const: forbidden
      example: {}`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: matches the schema excluded by not", res[0].Message)
	assert.Equal(t, "$.components.schemas['CheckStatus'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_PresentProperty(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    CheckStatus:
      not:
        properties:
          status:
            const: forbidden
      example:
        status: forbidden`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: property `status` must not be `forbidden`", res[0].Message)
	assert.Equal(t, "$.components.schemas['CheckStatus'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_IncompatibleType(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    CheckMin:
      not:
        minimum: 10
      example: "hello"`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: matches the schema excluded by not", res[0].Message)
	assert.Equal(t, "$.components.schemas['CheckMin'].example", res[0].Path)
}

func TestIssue976_NotValidationErrorMessage_CompatibleType(t *testing.T) {
	yml := `openapi: 3.1.0
info:
  title: Example
  version: 1.0.0
paths: {}
components:
  schemas:
    CheckMin:
      not:
        minimum: 10
      example: 15`

	res := runExamplesSchemaRule(t, yml, nil)
	assert.Len(t, res, 1)
	assert.Equal(t, "example violates `not`: value must not be >= `10`", res[0].Message)
	assert.Equal(t, "$.components.schemas['CheckMin'].example", res[0].Path)
}

// A rule that has run out of time starts no further validation. One that is
// already running cannot be interrupted, and must not share results with the caller.
func TestExamplesSchema_StopsWithItsRule(t *testing.T) {
	var yml strings.Builder
	yml.WriteString("openapi: 3.1.0\npaths: {}\ncomponents:\n  schemas:\n    Slow:\n      type: string\n      pattern: '(?:[ab]?){200}c$'\n      examples:\n")
	text := strings.Repeat("ab", 1<<9)
	for range 30 {
		yml.WriteString("        - " + text + "\n")
	}
	document, err := libopenapi.NewDocument([]byte(yml.String()))
	assert.NoError(t, err)
	m, _ := document.BuildV3Model()
	rule := buildOpenApiTestRuleAction("$", "examples_schema", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	ctx.Document = document
	ctx.DrDocument = drModel.NewDrDocument(m)
	ctx.Rule = &rule
	ctx.ValidationTimeout = time.Minute

	started := time.Now()
	assert.Len(t, ExamplesSchema{}.RunRule(nil, ctx), 30)
	whole := time.Since(started)

	ended, end := context.WithCancel(context.Background())
	end()
	ctx.ExecutionContext = ended
	assert.Empty(t, ExamplesSchema{}.RunRule(nil, ctx))

	idle := runtime.NumGoroutine()
	ended, end = context.WithTimeout(context.Background(), whole/10)
	defer end()
	ctx.ExecutionContext = ended
	started = time.Now()
	found := ExamplesSchema{}.RunRule(nil, ctx)
	assert.Less(t, len(found), 30)
	for runtime.NumGoroutine() > idle && time.Since(started) < whole {
		time.Sleep(time.Millisecond)
	}
	assert.Less(t, time.Since(started), whole/2, "validations are still being started")
}
