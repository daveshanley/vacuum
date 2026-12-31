// Copyright 2020-2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// https://quobix.com/vacuum/ | https://pb33f.io
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonpath/pkg/jsonpath"
	jsonpathConfig "github.com/pb33f/jsonpath/pkg/jsonpath/config"
	"github.com/pb33f/jsonpath/pkg/jsonpath/token"
	openapiUtils "github.com/pb33f/libopenapi/utils"
)

type cachedRuleJSONPath struct {
	path *jsonpath.JSONPath
	err  error
}

// findRuleGivenNodes looks up expression in node. The lookup ends with its own
// timeout or with parent, whichever comes first.
func findRuleGivenNodes(
	parent context.Context,
	node *yaml.Node,
	expression string,
	timeout time.Duration,
	cache *sync.Map,
	contract model.Contract,
) (nodes []*yaml.Node, err error) {
	path, err := compileRuleGivenPath(expression, cache, contract)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			nodes, err = nil, fmt.Errorf("JSONPath query panic: %v", recovered)
		}
	}()
	if parent == nil {
		parent = context.Background()
	}
	// The query stops when time is up. It is not left running in the background.
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	nodes, err = path.QueryContext(ctx, node)
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if err != nil || time.Since(start) > timeout {
		return nil, fmt.Errorf("node lookup timeout exceeded (%v); increase --lookup-timeout to allow more time", timeout)
	}
	return nodes, nil
}

func compileRuleGivenPath(expression string, cache *sync.Map, contract model.Contract) (*jsonpath.JSONPath, error) {
	cleaned := openapiUtils.FixContext(expression)
	cacheKey := struct {
		expression string
		contract   model.Contract
	}{cleaned, contract}
	if cache != nil {
		if cached, ok := cache.Load(cacheKey); ok {
			entry := cached.(cachedRuleJSONPath)
			return entry.path, entry.err
		}
	}

	selector := cleaned
	if contract == model.OpenLintV1Draft {
		selector = openLintLiteralMembers(selector)
	}
	path, err := jsonpath.NewPath(selector,
		jsonpathConfig.WithSpectralCompatibility(),
		jsonpathConfig.WithLazyContextTracking(),
	)
	if cache != nil {
		actual, _ := cache.LoadOrStore(cacheKey, cachedRuleJSONPath{path: path, err: err})
		entry := actual.(cachedRuleJSONPath)
		return entry.path, entry.err
	}
	return path, err
}

// OpenLint accepts slash-prefixed and hyphenated members after a dot. Use
// the parser's literal-member escape outside brackets and filter expressions.
func openLintLiteralMembers(expression string) string {
	if !strings.Contains(expression, "./") && !strings.Contains(expression, "-") {
		return expression
	}
	tokens := token.NewTokenizer(expression, jsonpathConfig.WithSpectralCompatibility()).Tokenize()
	var out strings.Builder
	bracketDepth, offset, copied := 0, 0, 0
	for _, t := range tokens {
		// Token lengths are in bytes and exclude whitespace between tokens.
		for offset < len(expression) && strings.ContainsRune(" \t\r\n", rune(expression[offset])) {
			offset++
		}
		switch t.Token {
		case token.BRACKET_LEFT:
			bracketDepth++
		case token.BRACKET_RIGHT:
			bracketDepth--
		case token.CHILD, token.RECURSIVE:
			start := offset + t.Len
			if bracketDepth != 0 || start >= len(expression) || expression[start] == '`' {
				break
			}
			end := start
			for end < len(expression) && !strings.ContainsRune(".[],^~\"' \t\r\n", rune(expression[end])) {
				end++
			}
			member := expression[start:end]
			if strings.HasPrefix(member, "/") || strings.Contains(member, "-") {
				out.WriteString(expression[copied:start])
				out.WriteByte('`')
				copied = start
			}
		}
		offset += t.Len
	}
	if copied == 0 {
		return expression
	}
	out.WriteString(expression[copied:])
	return out.String()
}
