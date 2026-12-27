package openapi

import (
	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
	"github.com/pb33f/testify/assert"
	"testing"
)

func TestFormDataConsumeCheck_GetSchema(t *testing.T) {
	def := FormDataConsumeCheck{}
	assert.Equal(t, "oasOpFormDataConsumeCheck", def.GetSchema().Name)
}

func TestFormDataConsumeCheck_RunRule(t *testing.T) {
	def := FormDataConsumeCheck{}
	res := def.RunRule(nil, model.RuleFunctionContext{})
	assert.Len(t, res, 0)
}

func TestFormDataConsumeCheck_RunRule_SuccessCheck(t *testing.T) {

	yml := `swagger: 2.0
paths:
  /survey:
    post:
      consumes:
        - application/x-www-form-urlencoded
      parameters:
        - in: formData
          name: name
          type: string
          description: A person's name.
        - in: formData
          name: fav_number
          type: number
          description: A person's favorite number.`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	assert.Len(t, res, 0)

}

func TestFormDataConsumeCheck_RunRule_SuccessCheck_MultipleConsumes(t *testing.T) {

	yml := `swagger: 2.0
paths:
  /survey:
    post:
      consumes:
        - application/x-www-form-urlencoded
        - multipart/form-data
      parameters:
        - in: formData
          name: name
          type: string
          description: A person's name.
        - in: formData
          name: fav_number
          type: number
          description: A person's favorite number.`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	assert.Len(t, res, 0)

}

func TestFormDataConsumeCheck_RunRule_TopSuccessCheck(t *testing.T) {

	yml := `swagger: 2.0
paths:
  /survey:
    parameters:
      - in: formData
        name: name
        type: string
        description: A person's name.
      - in: formData
        name: fav_number
        type: number
        description: A person's favorite number
    post:
      consumes:
        - application/x-www-form-urlencoded`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	assert.Len(t, res, 0)

}

func TestFormDataConsumeCheck_RunRule_TopFailCheck(t *testing.T) {

	yml := `swagger: 2.0
paths:
  /survey:
    parameters:
      - in: formData
        name: name
        type: string
        description: A person's name.
      - in: formData
        name: fav_number
        type: number
        description: A person's favorite number
    post:
      consumes:
        - chicken-soup/and-cake`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	assert.Len(t, res, 2)

}

func TestFormDataConsumeCheck_RunRule_FailCheck(t *testing.T) {

	yml := `swagger: 2.0
paths:
  /survey:
    post:
      consumes:
        - pizza/fish
      parameters:
        - in: formData
          name: name
          type: string
          description: A person's name.
        - in: formData
          name: fav_number
          type: number
          description: A person's favorite number.`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	assert.Len(t, res, 2)

}

func TestFormDataConsumeCheck_RunRule_FailNoConsumesCheck(t *testing.T) {

	yml := `swagger: 2.0
paths:
  /survey:
    post:
      parameters:
        - in: formData
          name: name
          type: string
          description: A person's name.
        - in: formData
          name: fav_number
          type: number
          description: A person's favorite number.`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	assert.Len(t, res, 4)

}

func TestFormDataConsumeCheck_RunRule_GlobalConsumes(t *testing.T) {

	yml := `swagger: "2.0"
consumes:
  - multipart/form-data
paths:
  /survey:
    post:
      parameters:
        - in: formData
          name: name
          type: string
    put:
      consumes:
        - application/json
      parameters:
        - in: formData
          name: name
          type: string`

	path := "$"

	var rootNode yaml.Node
	mErr := yaml.Unmarshal([]byte(yml), &rootNode)
	assert.NoError(t, mErr)

	rule := buildOpenApiTestRuleAction(path, "formData_consume_check", "", nil)
	ctx := buildOpenApiTestContext(model.CastToRuleAction(rule.Then), nil)
	config := index.CreateOpenAPIIndexConfig()
	ctx.Index = index.NewSpecIndexWithConfig(&rootNode, config)

	def := FormDataConsumeCheck{}
	res := def.RunRule(rootNode.Content, ctx)

	// post inherits the document level consumes, put overrides it with an unsuitable one.
	assert.Len(t, res, 1)
	assert.Equal(t, "$.paths['/survey'].put.parameters", res[0].Path)
}
