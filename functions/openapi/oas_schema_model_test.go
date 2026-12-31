// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// https://quobix.com/vacuum/ | https://pb33f.io
// SPDX-License-Identifier: MIT

package openapi

import (
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/doctor/model/high/v3"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/assert"
)

type placeLocator map[[2]int]v3.Foundational

func (p placeLocator) LocateModel(node *yaml.Node) ([]v3.Foundational, error) {
	if located := p[[2]int{node.Line, node.Column}]; located != nil {
		return []v3.Foundational{located}, nil
	}
	return nil, nil
}

// A contract on one line has every model on line 1, so the line alone cannot say which one a result belongs to.
func TestAddResultToModel_AsksForThePlace(t *testing.T) {
	first, second := &v3.Schema{}, &v3.Schema{}
	places := placeLocator{{1, 10}: first, {1, 200}: second}

	addResultToModel(&model.RuleFunctionResult{Message: "wrong", StartNode: &yaml.Node{Line: 1, Column: 200}, Rule: &model.Rule{}}, places)
	assert.Empty(t, first.GetRuleFunctionResults())
	assert.Len(t, second.GetRuleFunctionResults(), 1)

	addResultToModel(nil, places)
	addResultToModel(&model.RuleFunctionResult{}, places)
	addResultToModel(&model.RuleFunctionResult{StartNode: &yaml.Node{Column: 10}, Rule: &model.Rule{}}, places)
	assert.Len(t, first.GetRuleFunctionResults(), 1, "a node without a line is on the first")
}
