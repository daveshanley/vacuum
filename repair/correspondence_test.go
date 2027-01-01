// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package repair

import (
	"encoding/json"
	"github.com/pb33f/testify/require"
	"testing"
)

func TestTraceChangesPreservesMovedAndNestedSources(t *testing.T) {
	source := []byte("items:\n  - name: first\n    values: [a, a, b]\n  - name: second\n    values: [c, d]\n")
	plan := NewPlan("test.yaml", source)
	plan.Operations = []Operation{{Op: "remove", Path: "/items/0/values/1"}, {Op: "move", From: "/items/1", Path: "/items/0"}, {Op: "add", Path: "/items/0/new", Value: json.RawMessage(`true`)}}
	candidate, err := Apply("test.yaml", source, plan)
	require.NoError(t, err)
	mapping, err := TraceChanges(source, candidate, plan)
	require.NoError(t, err)
	for after, before := range map[string]string{"/items/0/name": "/items/1/name", "/items/1/name": "/items/0/name", "/items/1/values/1": "/items/0/values/2"} {
		origin, ok := mapping.OriginalPointer(after)
		require.True(t, ok, after)
		require.Equal(t, before, origin)
	}
	_, ok := mapping.OriginalPointer("/items/0/new")
	require.False(t, ok, "new fields cannot claim an authored origin")
}

func TestTraceChangesRejectsUnknownSequenceCorrespondence(t *testing.T) {
	source := []byte("items: [a, b]\n")
	mapping, err := TraceChanges(source, []byte("items: [x, a, b]\n"), NewPlan("test.yaml", source))
	require.NoError(t, err)
	_, ok := mapping.OriginalPointer("/items/1")
	require.False(t, ok, "unknown plugin shifts must not borrow another item's identity")
}

// A move to an absent sibling renames a key in place. Everything at or beneath it knows both names; a move
// elsewhere, a reorder and an untouched key are not renames.
func TestTraceChangesReportsKeyRenames(t *testing.T) {
	source := []byte("pet:\n  properties:\n    pet_owner:\n      properties:\n        first_name: {type: string}\n    pet_tag: {type: string}\n    kept: {type: string}\nlist: [a, b]\nother: {}\n")
	plan := NewPlan("test.yaml", source)
	plan.Operations = []Operation{
		{Op: "move", From: "/pet/properties/pet_owner/properties/first_name", Path: "/pet/properties/pet_owner/properties/firstName"},
		{Op: "move", From: "/pet/properties/pet_owner", Path: "/pet/properties/owner"},
		{Op: "move", From: "/pet/properties/owner", Path: "/pet/properties/petOwner"},
		{Op: "move", From: "/pet/properties/pet_tag", Path: "/other/petTag"},
		{Op: "move", From: "/list/1", Path: "/list/0"},
	}
	candidate, err := Apply("test.yaml", source, plan)
	require.NoError(t, err)
	mapping, err := TraceChanges(source, candidate, plan)
	require.NoError(t, err)
	owner, name := KeyRename{Old: "pet_owner", New: "petOwner"}, KeyRename{Old: "first_name", New: "firstName"}
	require.Equal(t, []KeyRename{owner}, mapping.KeyRenames("/pet/properties/petOwner"))
	require.Equal(t, []KeyRename{name, owner}, mapping.KeyRenames("/pet/properties/petOwner/properties/firstName/type"))
	for _, pointer := range []string{"", "/pet", "/pet/properties", "/pet/properties/kept/type", "/other/petTag", "/list/0", "/pet/properties/pet_owner"} {
		require.Empty(t, mapping.KeyRenames(pointer), pointer)
	}
	origin, ok := mapping.OriginalPointer("/pet/properties/petOwner/properties/firstName")
	require.True(t, ok)
	require.Equal(t, "/pet/properties/pet_owner/properties/first_name", origin)

	// A key moved away and back has its authored name again.
	plan.Operations = []Operation{{Op: "move", From: "/pet/properties/kept", Path: "/pet/properties/held"}, {Op: "move", From: "/pet/properties/held", Path: "/pet/properties/kept"}}
	candidate, err = Apply("test.yaml", source, plan)
	require.NoError(t, err)
	mapping, err = TraceChanges(source, candidate, plan)
	require.NoError(t, err)
	require.Empty(t, mapping.KeyRenames("/pet/properties/kept/type"))
}
