// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package utils

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi-validator/helpers"
)

var addressNotLoaded = regexp.MustCompile(`failing loading ("(?:[^"\\]|\\.)*")`)

// SchemaAddressNotLoaded returns the address that kept a schema from being used: one that it names in $schema or
// $dynamicRef, and that is not part of its document. Nothing was checked against such a schema. A file is given by its
// name alone, because a relative one is resolved to a place on this machine.
func SchemaAddressNotLoaded(err *errors.ValidationError) (string, bool) {
	if err == nil || len(err.SchemaValidationErrors) > 0 || !strings.Contains(err.Reason, helpers.ErrSchemaNotLoaded.Error()) {
		return "", false
	}
	found := addressNotLoaded.FindStringSubmatch(err.Reason)
	if found == nil {
		return "", false
	}
	address, unquoteErr := strconv.Unquote(found[1])
	if unquoteErr != nil {
		return "", false
	}
	if location, parseErr := url.Parse(address); parseErr == nil && location.Scheme == "file" {
		return path.Base(location.Path), true
	}
	return address, true
}
