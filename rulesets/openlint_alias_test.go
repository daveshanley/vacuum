// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package rulesets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/testify/require"
)

func TestOpenLintRedefinitionUsesSelectorScope(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"base.yaml": `aliases: {Subject: ['$.info']}
rules:
  r: {given: '#Subject', message: inherited, then: {function: truthy}}
  untouched: {given: '#Subject', then: {function: truthy}}
`,
		"middle.yaml": `extends: ./base.yaml
aliases: {Subject: ['$.contact']}
rules:
  r: {given: ['#Subject.title', '$.other'], then: {function: truthy}}
`,
		"rules.yaml": `extends: [./base.yaml, ./middle.yaml]
aliases: {Subject: ['$.license']}
rules: {r: error, untouched: true}
`,
	})
	prepared, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.NoError(t, err)
	for _, view := range []*RuleSet{rs, prepared} {
		require.Equal(t, []string{"$.contact.title", "$.other"}, view.Rules["r"].Given)
		require.Equal(t, "inherited", view.Rules["r"].Message)
		require.Equal(t, "error", view.Rules["r"].Severity)
		require.Equal(t, []string{"$.info"}, view.Rules["untouched"].Given)
	}
}

func TestOpenLintRejectsAliasOutsideDeclarationScope(t *testing.T) {
	for name, data := range map[string]string{
		"parent only": `extends: ./base.yaml
rules: {r: {given: '#Subject', then: {function: truthy}}}`,
		"other override only": `rules: {}
overrides:
  - files: ['api.yaml']
    aliases: {Subject: ['$.contact']}
    rules: {}
  - files: ['api.yaml']
    rules: {r: {given: ['$.info', '#Subject.title'], then: {function: truthy}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			base := "aliases: {Subject: ['$.info']}\nrules: {r: {given: '#Subject', then: {function: falsy}}}"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "base.yaml"), []byte(base), 0600))
			path := filepath.Join(dir, "rules.yaml")
			require.NoError(t, os.WriteFile(path, []byte(data), 0600))
			rs, err := LoadLocalRuleSetWithContract(context.Background(), path, model.OpenLintV1Draft)
			require.NoError(t, err)
			if name == "other override only" {
				_, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
				require.ErrorContains(t, err, "unknown alias: #Subject")
			}
			rs = BuildDefaultRuleSets().GenerateRuleSetFromSuppliedRuleSet(rs)
			require.ErrorContains(t, rs.LoadError(), "unknown alias: #Subject")
		})
	}
}

func TestOpenLintMatchingOverridesShareAliasValues(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{"rules.yaml": `aliases: {Subject: ['$.info'], Other: ['$.old']}
rules:
  retained: {given: '#Subject', then: {function: falsy}}
  changed: {given: '$', then: {function: truthy}}
overrides:
  - files: ['*.yaml']
    aliases: {Subject: ['$.first'], Other: ['$.updated']}
    rules:
      changed: {given: '#Subject', then: {function: truthy}}
  - files: ['api.yaml']
    aliases: {Subject: ['$.last']}
    rules:
      retained: error
      added: {given: '#Other.title', then: {function: truthy}}
  - files: ['other.yaml']
    aliases: {Subject: ['$.unmatched']}
    rules: {}
`})
	for file, expected := range map[string]string{"api.yaml": "$.last", "one.yaml": "$.first", "other.yaml": "$.unmatched"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, file), nil)
			require.NoError(t, err)
			require.Equal(t, []string{expected}, view.Rules["changed"].Given)
			require.Equal(t, []string{"$.info"}, view.Rules["retained"].Given)
			if file == "api.yaml" {
				require.Equal(t, []string{"$.updated.title"}, view.Rules["added"].Given)
			} else {
				require.NotContains(t, view.Rules, "added")
			}
			require.Equal(t, []string{"$.info"}, rs.Rules["retained"].Given)
		})
	}
}

func TestOpenLintOverrideWithoutRulesRebindsOnlyLocalSelectors(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"extended.yaml": `aliases: {Subject: ['$.extended']}
rules:
  local: {given: '#Subject', then: {function: truthy}}
  inherited: {given: '#Subject', then: {function: truthy}}
`,
		"rules.yaml": `aliases: {Subject: ['$.own']}
rules:
  local: {given: '#Subject.title', then: {function: truthy}}
overrides:
  - files: ['*.yaml']
    extends: ./extended.yaml
    aliases: {Subject: ['$.override']}
  - files: ['second.yaml']
    rules: {local: error}
  - files: ['*.yaml#/info']
    rules: {local: off}
`,
	})
	for file, expected := range map[string]string{"first.yaml": "$.override.title", "second.yaml": "$.own.title"} {
		view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, file), nil)
		require.NoError(t, err)
		require.Equal(t, []string{expected}, view.Rules["local"].Given)
		require.Equal(t, []string{"$.extended"}, view.Rules["inherited"].Given)
	}
}

func TestOpenLintOverrideReplacesInheritedProperties(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"old.yaml": `rules:
  r: {given: '$', then: {function: truthy}, severity: off, message: old}
  other: {given: '$', then: {function: truthy}, recommended: false}`,
		"new.yaml": `rules:
  r: {given: '$', then: {function: truthy}, severity: error, message: new}`,
		"rules.yaml": `extends: ./old.yaml
aliases: {Subject: ['$.info']}
rules:
  r: {given: '#Subject.title', then: {function: falsy}}
  other: {given: '#Subject', then: {function: truthy}}
overrides:
  - files: ['api.yaml']
    aliases: {Title: ['#Subject.title']}
    rules: {earlier: {given: '#Title', then: {function: truthy}}}
  - files: ['*.yaml']
    extends: ./new.yaml
    aliases: {Subject: ['$.contact']}`,
	})
	view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.NoError(t, err)
	require.Contains(t, view.Rules, "r")
	require.Equal(t, "error", view.Rules["r"].Severity)
	require.Equal(t, "new", view.Rules["r"].Message)
	require.Equal(t, []string{"$.info.title"}, view.Rules["r"].Given)
	require.Equal(t, "falsy", view.Rules["r"].Then.(map[string]any)["function"])
	require.Contains(t, view.Rules, "other")
	require.Contains(t, view.Rules, "earlier")
	require.Equal(t, []string{"$.contact.title"}, view.Rules["earlier"].Given)
	require.Empty(t, rs.Rules)
}

func TestOpenLintPreparedRulesDoNotLeakAliasesToOriginal(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{"rules.yaml": `aliases: {A: ['$.absent']}
rules: {r: {given: '#A', then: {function: falsy}}}
overrides:
  - files: ['current.yaml']
    extends: []
    aliases: {A: ['$.contact']}`})
	current, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "current.yaml"), nil)
	require.NoError(t, err)
	original, err := current.ForOpenLintDocument(context.Background(), filepath.Join(dir, "original.yaml"), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"$.contact"}, current.Rules["r"].Given)
	require.Equal(t, []string{"$.absent"}, original.Rules["r"].Given)
}

func TestOpenLintOriginalKeepsDeclaredParserSettings(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{"rules.yaml": `rules: {}
parserOptions: {duplicateKeys: off}
overrides:
  - files: ['current.yaml']
    rules: {}
    parserOptions: {duplicateKeys: warn, incompatibleValues: off}
  - files: ['current.yaml']
    rules: {}
    parserOptions: {duplicateKeys: error}`})
	current, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "current.yaml"), nil)
	require.NoError(t, err)
	original, err := current.ForOpenLintDocument(context.Background(), filepath.Join(dir, "original.yaml"), nil)
	require.NoError(t, err)
	require.Equal(t, "error", current.ParserSeverity("duplicateKeys", "warn"))
	require.Equal(t, "off", current.ParserSeverity("incompatibleValues", "error"))
	require.Equal(t, "off", original.ParserSeverity("duplicateKeys", "warn"))
	require.Equal(t, "error", original.ParserSeverity("incompatibleValues", "error"))
}

func TestOpenLintOverrideParentOrder(t *testing.T) {
	for _, firstHasRules := range []bool{false, true} {
		first, second := "", "    rules: {}"
		if firstHasRules {
			first, second = second, first
		}
		rs, dir := loadOpenLintTestSet(t, map[string]string{
			"old.yaml": "rules: {old: {given: '$', then: {function: truthy}}}",
			"a.yaml":   "rules: {r: {given: '$.first', then: {function: truthy}}}",
			"b.yaml":   "rules: {r: {given: '$.last', then: {function: truthy}}}",
			"rules.yaml": fmt.Sprintf(`extends: ./old.yaml
rules: {old: error}
overrides:
  - files: ['*.yaml']
    extends: ./a.yaml
%s
  - files: ['*.yaml']
    extends: ./b.yaml
%s
`, first, second),
		})
		view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
		require.NoError(t, err)
		require.Equal(t, []string{"$.last"}, view.Rules["r"].Given)
		require.NotContains(t, view.Rules, "old")
	}
}

func TestOpenLintOverridesCheckShorthandsInOrder(t *testing.T) {
	for _, name := range []string{"a", "b"} {
		rs, dir := loadOpenLintTestSet(t, map[string]string{
			"a.yaml": "rules: {a: {given: '$', then: {function: truthy}}}",
			"b.yaml": "rules: {b: {given: '$', then: {function: truthy}}}",
			"rules.yaml": fmt.Sprintf(`extends: ./a.yaml
rules: {}
overrides:
  - files: ['*.yaml']
    rules: {%s: error}
  - files: ['*.yaml']
    extends: ./b.yaml`, name),
		})
		view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
		if name == "b" {
			require.ErrorContains(t, err, "is not defined")
			continue
		}
		require.NoError(t, err)
		require.NotContains(t, view.Rules, "a")
		require.Equal(t, "warn", view.Rules["b"].Severity)
	}
}

func TestOpenLintOverridePreparesNestedParents(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"rules.yaml": `rules: {}
overrides:
  - files: ['*.yaml']
    extends: ./middle.yaml`,
		"middle.yaml": `aliases: {A: ['$.info']}
rules: {r: {given: '#A', then: {function: truthy}}}
overrides:
  - files: ['api.yaml']
    extends: ./base.yaml
    aliases: {A: ['$.contact']}
  - files: ['api.yaml#/contact']
    rules: {r: off}`,
		"base.yaml": "rules: {base: {given: '$.license', then: {function: truthy}}}",
	})
	view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"$.contact"}, view.Rules["r"].Given)
	require.Contains(t, view.Rules, "base")
	require.Len(t, view.openLint.pointers, 1)
}

func TestOpenLintReplacementDropsOnlyInheritedPointers(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"parent.yaml": `rules: {r: {given: '$', then: {function: truthy}}}
overrides:
  - files: ['*.yaml#/a']
    rules: {r: off}`,
		"rules.yaml": `rules: {}
overrides:
  - files: ['*.yaml']
    extends: ./parent.yaml
  - files: ['*.yaml#/b']
    rules: {r: hint}
  - files: ['replace.yaml']
    extends: []
  - files: ['*.yaml']
    rules: {r: {given: '$', then: {function: falsy}}}
  - files: ['*.yaml#/c']
    rules: {r: error}`,
	})
	for file, want := range map[string]string{"keep.yaml": "off", "replace.yaml": "warn"} {
		view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, file), nil)
		require.NoError(t, err)
		require.Equal(t, want, view.OpenLintSeverity("r", []string{"a"}, "warn"))
		require.Equal(t, "hint", view.OpenLintSeverity("r", []string{"b"}, "warn"))
		require.Equal(t, "error", view.OpenLintSeverity("r", []string{"c"}, "warn"))
	}
}

func TestOpenLintOverrideRejectsEmptyAliasName(t *testing.T) {
	raw, err := CreateRuleSetFromDataWithContract([]byte(`rules: {}
overrides:
  - files: ['never.yaml']
    rules: {r: {given: '#.title', then: {function: truthy}}}`), model.OpenLintV1Draft)
	require.NoError(t, err)
	rs := BuildDefaultRuleSets().GenerateRuleSetFromSuppliedRuleSet(raw)
	require.ErrorContains(t, rs.LoadError(), "unknown alias")
}

func TestOpenLintOverrideCannotHideInvalidAlias(t *testing.T) {
	raw, err := CreateRuleSetFromDataWithContract([]byte(`rules: {}
overrides:
  - files: ['api.yaml']
    aliases: {A: ['#A']}
    rules: {}
  - files: ['api.yaml']
    aliases: {A: ['$.contact']}
    rules: {}`), model.OpenLintV1Draft)
	require.NoError(t, err)
	rs := BuildDefaultRuleSets().GenerateRuleSetFromSuppliedRuleSet(raw)
	require.ErrorContains(t, rs.LoadError(), "circular")
}

func TestOpenLintCombinedAliasesRejectCycle(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{"rules.yaml": `aliases: {Subject: ['$.info'], Title: ['$.title']}
rules: {}
overrides:
  - files: ['api.yaml']
    aliases: {Subject: ['#Title']}
    rules: {}
  - files: ['*.yaml']
    aliases: {Title: ['#Subject']}
    rules: {}`})
	_, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.ErrorContains(t, err, "circular")
	_, err = rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "other.yaml"), nil)
	require.NoError(t, err)
}

func TestOpenLintValidatesScopedAliasChain(t *testing.T) {
	aliases := map[string]*ParsedAlias{"A0": {Simple: SimpleAlias{"$.info"}}}
	for i := 1; i <= 32; i++ {
		path := []string{fmt.Sprintf("#A%d", i-1)}
		aliases[fmt.Sprintf("A%d", i)] = &ParsedAlias{Targeted: &TargetedAlias{Targets: []AliasTarget{
			{Formats: []string{"oas2"}, Given: path},
			{Formats: []string{"oas3"}, Given: path},
		}}}
	}
	require.NoError(t, validateOpenLintAliases(aliases))
	paths, err := openLintAliases(aliases, map[string]bool{"oas3": true})
	require.NoError(t, err)
	require.Equal(t, []string{"$.info"}, paths["A32"])
}

func TestOpenLintValidatesEveryAliasTarget(t *testing.T) {
	_, err := CreateRuleSetFromDataWithContract([]byte(`aliases:
  Subject:
    targets:
      - {formats: [oas2], given: ['#Missing']}
      - {formats: [oas3], given: ['$.info']}
rules: {}`), model.OpenLintV1Draft)
	require.ErrorContains(t, err, "unknown alias reference: #Missing")
}

func TestOpenLintRawRuleSetCannotHideUnknownAlias(t *testing.T) {
	raw, err := CreateRuleSetFromDataWithContract([]byte(`rules: {r: {given: '#Missing', then: {function: truthy}}}
overrides:
  - files: ['*.yaml']
    rules: {r: {given: '$', then: {function: truthy}}}`), model.OpenLintV1Draft)
	require.NoError(t, err)
	path, err := filepath.Abs("api.yaml")
	require.NoError(t, err)
	_, err = raw.ForOpenLintDocument(context.Background(), path, nil)
	require.ErrorContains(t, err, "unknown alias: #Missing")
}

func TestOpenLintRedefinitionKeepsFunctionBinding(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"base/rules.yaml": `functions: [check]
rules: {r: {given: '$', then: {function: check}}}`,
		"base/functions/check.js": "module.exports = () => [];",
		"rules.yaml": `extends: ./base/rules.yaml
aliases: {Subject: ['$.info']}
rules: {r: {given: '#Subject', then: {function: check}}}`,
	})
	view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"$.info"}, view.Rules["r"].Given)
	action := view.Rules["r"].Then.(map[string]any)
	require.Equal(t, filepath.Join(dir, "base", "functions", "check.js"), action["function"])
	require.Contains(t, view.Executable.Functions(), action["function"])
}

func TestOpenLintOverrideInitializesFunctionsOnce(t *testing.T) {
	rs, dir := loadOpenLintTestSet(t, map[string]string{
		"rules.yaml":         "rules: {}\noverrides: [{files: ['*.yaml'], extends: ./base.yaml}]",
		"base.yaml":          "functions: [check]\nrules: {r: {given: '$', then: {function: check}}}",
		"functions/check.js": "module.exports = () => [];",
	})
	reads := 0
	rs.readLocalFile = func(name string) ([]byte, error) {
		if filepath.Base(name) == "check.js" {
			reads++
		}
		return os.ReadFile(name)
	}
	view, err := rs.ForOpenLintDocument(context.Background(), filepath.Join(dir, "api.yaml"), nil)
	require.NoError(t, err)
	require.Equal(t, 1, reads)
	require.Contains(t, view.Executable.Functions(), view.Rules["r"].Then.(map[string]any)["function"])
}

func BenchmarkOpenLintAliasScope(b *testing.B) {
	for _, count := range []int{1, 32} {
		b.Run(fmt.Sprintf("%d rules", count), func(b *testing.B) {
			data := "aliases: {Subject: ['$.info'], Title: ['#Subject.title']}\nrules:\n"
			for i := range count {
				data += fmt.Sprintf("  r%d: {given: '#Title', then: {function: truthy}}\n", i)
			}
			data += "overrides:\n  - files: ['*.yaml']\n    aliases: {Subject: ['$.contact']}\n    rules: {extra: {given: '#Subject', then: {function: truthy}}}\n"
			raw, err := CreateRuleSetFromDataWithContract([]byte(data), model.OpenLintV1Draft)
			require.NoError(b, err)
			rs := BuildDefaultRuleSets().GenerateRuleSetFromSuppliedRuleSet(raw)
			require.NoError(b, rs.LoadError())
			path, err := filepath.Abs("api.yaml")
			require.NoError(b, err)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				prepared, err := rs.ForOpenLintDocument(context.Background(), path, nil)
				if err != nil || len(prepared.Rules) != count+1 {
					b.Fatalf("prepare document rules: %v", err)
				}
			}
		})
	}
}
