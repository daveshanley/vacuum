//go:build !js

// Copyright 2025 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	ppconfig "github.com/pb33f/doctor/printingpress/config"
	ppmodel "github.com/pb33f/doctor/printingpress/model"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

func TestDocsCommandKeepsLiveProgressFlags(t *testing.T) {
	cmd := GetDocsCommand()

	assert.Nil(t, cmd.Flags().Lookup("theme"))
	assert.NotNil(t, cmd.Flags().Lookup("metrics"))
	includeSpec := cmd.Flags().Lookup("include-spec")
	require.NotNil(t, includeSpec)
	assert.Contains(t, cmd.Short, "Ship")
	assert.Contains(t, cmd.Short, "OpenAPI and AsyncAPI")
	assert.Contains(t, cmd.Long, "source API contract is not shipped")
	assert.Contains(t, includeSpec.Usage, "source OpenAPI or AsyncAPI contract")
}

func TestDocsSiteConfig(t *testing.T) {
	cmd := GetDocsCommand()
	file := &ppconfig.File{Site: ppconfig.SiteConfig{
		TryIt: true,
		Mode:  "docs", Theme: "simple", Nav: "guides/nav.yaml",
		Layouts: "layouts", AppURL: "https://app.example.org",
		URLs: "file", URL: "https://docs.example.org",
	}}
	opts := &docsOptions{}
	applyDocsConfigToOptions(cmd, opts, file)
	cfg := buildDocsAggregateConfig("/apis", "/site", "hosted", opts, file)
	assert.Equal(t, "docs", opts.mode)
	assert.Equal(t, "simple", cfg.Theme)
	assert.Equal(t, "guides/nav.yaml", cfg.NavPath)
	assert.Equal(t, "file", cfg.URLs)
	assert.Equal(t, "https://docs.example.org", cfg.SiteURL)
	assert.Equal(t, "layouts", cfg.SiteLayouts)
	assert.True(t, cfg.TryIt)
	assert.True(t, cfg.GuidesFromDocsOnly)
	assert.Equal(t, "https://app.example.org", cfg.AppURL)

	require.NoError(t, cmd.Flags().Set("try-it", "false"))
	opts.tryIt = false
	require.NoError(t, cmd.Flags().Set("site-theme", "pb33f"))
	opts.siteTheme = "pb33f"
	applyDocsConfigToOptions(cmd, opts, file)
	assert.False(t, opts.tryIt)
	assert.Equal(t, "pb33f", opts.siteTheme)
}

func TestApplyDocsConfigIncludesSpec(t *testing.T) {
	cmd := GetDocsCommand()
	opts := &docsOptions{}

	applyDocsConfigToOptions(cmd, opts, &ppconfig.File{IncludeSpec: true})

	assert.True(t, opts.includeSpec)
}

func TestApplyDocsConfigIncludeSpecCanBeDisabledByFlag(t *testing.T) {
	cmd := GetDocsCommand()
	require.NoError(t, cmd.Flags().Set("include-spec", "false"))
	opts := &docsOptions{}

	applyDocsConfigToOptions(cmd, opts, &ppconfig.File{IncludeSpec: true})

	assert.False(t, opts.includeSpec)
}

func TestBuildDocsAggregateConfigIncludesSpec(t *testing.T) {
	cfg := buildDocsAggregateConfig("/apis", "/output", "hosted", &docsOptions{includeSpec: true}, nil)

	assert.True(t, cfg.IncludeSpec)
}

func TestApplyDocsConfigDescriptionDoesNotDependOnTitle(t *testing.T) {
	cmd := GetDocsCommand()
	require.NoError(t, cmd.Flags().Set("title", "CLI Title"))

	opts := &docsOptions{title: "CLI Title"}
	applyDocsConfigToOptions(cmd, opts, &ppconfig.File{
		Title:       "Config Title",
		Description: "Config description",
	})

	assert.Equal(t, "CLI Title", opts.title)
	assert.Equal(t, "Config description", opts.description)
}

func TestResolveDocsInputUsesConfigScanRoot(t *testing.T) {
	input, err := resolveDocsInput("", &ppconfig.File{
		Scan: ppconfig.ScanConfig{Root: "/tmp/apis"},
	})

	require.NoError(t, err)
	assert.Equal(t, "/tmp/apis", input)
}

func TestResolveDocsInputRequiresInput(t *testing.T) {
	_, err := resolveDocsInput("", nil)

	require.Error(t, err)
	assert.ErrorContains(t, err, "Supply an OpenAPI or AsyncAPI spec path, URL, or directory to ship world-class")
	assert.ErrorContains(t, err, "vacuum docs ./openapi.yaml")
	assert.ErrorContains(t, err, "vacuum docs ./asyncapi.yaml")
	assert.ErrorContains(t, err, "--docs-config printing-press.yaml")
}

func TestDetectDocsBuildTarget(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "openapi.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte("openapi: 3.1.0\n"), 0o644))

	target, path, err := detectDocsBuildTarget("https://example.com/openapi.yaml", "")
	require.NoError(t, err)
	assert.False(t, target.Directory)
	assert.Equal(t, "https://example.com/openapi.yaml", path)

	target, path, err = detectDocsBuildTarget(dir, "")
	require.NoError(t, err)
	assert.True(t, target.Directory)
	assert.Equal(t, dir, path)

	target, path, err = detectDocsBuildTarget(specPath, "")
	require.NoError(t, err)
	assert.False(t, target.Directory)
	assert.Equal(t, specPath, path)

	// Adding a guide must not move the operation URLs of a single-spec build.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "guide.md"), []byte("# Guide\n"), 0o644))
	target, path, err = detectDocsBuildTarget(specPath, "")
	require.NoError(t, err)
	assert.False(t, target.Directory)
	assert.Equal(t, specPath, path)

	target, path, err = detectDocsBuildTarget(specPath, "docs")
	require.NoError(t, err)
	assert.True(t, target.Directory)
	assert.Equal(t, dir, path)
	assert.Equal(t, []string{"openapi.yaml"}, target.Include)
	assert.Equal(t, ppmodel.SiteKindDocs, target.SiteKind)

	_, _, err = detectDocsBuildTarget(filepath.Join(dir, "missing.yaml"), "")
	assert.ErrorContains(t, err, "inspect input path")
	_, _, err = detectDocsBuildTarget(dir, "api")
	assert.ErrorContains(t, err, "needs a specification file")
	_, _, err = detectDocsBuildTarget(dir, "bogus")
	assert.ErrorContains(t, err, "unknown build mode")
}

func TestDocsDiagnosticsFingerprintIncludesRuleContents(t *testing.T) {
	flags := &LintFlags{RemoteFlag: true, TimeoutFlag: 5, LookupTimeoutFlag: 500}
	first := docsDiagnosticsFingerprint(true, flags, docsFingerprintRuleSet("same id", "first message"))
	second := docsDiagnosticsFingerprint(true, flags, docsFingerprintRuleSet("same id", "second message"))

	assert.NotEqual(t, first, second)
}

func TestDocsCatalogLintJobsCollectsEntries(t *testing.T) {
	catalog := &ppmodel.CatalogSite{
		ScanRoot: "/repo/apis",
		Services: []*ppmodel.CatalogService{
			{
				Versions: []*ppmodel.CatalogVersion{
					{
						Entries: []*ppmodel.CatalogSpecEntry{
							{RelativePath: "users/openapi.yaml"},
							{RelativePath: ""},
							nil,
						},
					},
					nil,
				},
			},
			nil,
		},
	}

	jobs := docsCatalogLintJobs(catalog)

	require.Len(t, jobs, 1)
	assert.Equal(t, "users/openapi.yaml", jobs[0].relativePath)
	assert.Equal(t, filepath.Join("/repo/apis", "users", "openapi.yaml"), jobs[0].absPath)
}

func TestDocsDiagnosticsLintCatalogConvertsResults(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "apis"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "one.yaml"), []byte(docsDiagnosticsSpec("First API")), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "apis", "two.yaml"), []byte(docsDiagnosticsSpec("Second API")), 0o644))

	rulesetPath := filepath.Join(root, "ruleset.yaml")
	require.NoError(t, os.WriteFile(rulesetPath, []byte(docsDiagnosticsRuleset()), 0o644))

	flags := &LintFlags{
		RulesetFlag:       rulesetPath,
		RemoteFlag:        true,
		TimeoutFlag:       5,
		LookupTimeoutFlag: 500,
		SilentFlag:        true,
		NoStyleFlag:       true,
		PipelineOutput:    true,
	}
	httpClientConfig, err := GetHTTPClientConfig(flags)
	require.NoError(t, err)
	fetchConfig, err := GetFetchConfig(flags)
	require.NoError(t, err)
	diagnostics, err := newDocsDiagnosticsContext(flags, httpClientConfig, fetchConfig, true)
	require.NoError(t, err)

	var progressCalls atomic.Int32
	results, err := diagnostics.lintCatalog(&ppmodel.CatalogSite{
		ScanRoot: root,
		Services: []*ppmodel.CatalogService{
			{
				Versions: []*ppmodel.CatalogVersion{
					{
						Entries: []*ppmodel.CatalogSpecEntry{
							{RelativePath: "one.yaml"},
							{RelativePath: "apis/two.yaml"},
						},
					},
				},
			},
		},
	}, func(completed, total int, currentSpec string, elapsed time.Duration) {
		if completed > 0 {
			progressCalls.Add(1)
		}
	})

	require.NoError(t, err)
	assert.GreaterOrEqual(t, progressCalls.Load(), int32(2))
	require.Len(t, results, 2)
	for _, path := range []string{"one.yaml", "apis/two.yaml"} {
		require.NotEmpty(t, results[path])
		assert.Equal(t, "check-title", results[path][0].RuleId)
		require.NotNil(t, results[path][0].Rule)
		assert.Equal(t, "check-title", results[path][0].Rule.Id)
	}
}

func TestDocsServeStopsWithCommand(t *testing.T) {
	spec := filepath.Join(t.TempDir(), "openapi.yaml")
	require.NoError(t, os.WriteFile(spec, []byte(docsDiagnosticsSpec("Notes")), 0o644))
	for _, mode := range []string{"api", "docs"} {
		t.Run(mode, func(t *testing.T) {
			cmd := GetDocsCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"--mode", mode, "--output", t.TempDir(), "--no-diagnostics", "--serve", "--port", "0", spec})
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			done := make(chan error, 1)
			go func() { done <- cmd.ExecuteContext(ctx) }()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("docs preview ignored command cancellation")
			}
		})
	}
}

func TestRunDocsSingleGeneratesHTMLAndDiagnostics(t *testing.T) {
	root := t.TempDir()
	specPath := filepath.Join(root, "openapi.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(docsDiagnosticsSpec("First API")), 0o644))
	rulesetPath := filepath.Join(root, "ruleset.yaml")
	require.NoError(t, os.WriteFile(rulesetPath, []byte(docsDiagnosticsRuleset()), 0o644))
	specBytes, err := os.ReadFile(specPath)
	require.NoError(t, err)

	flags := &LintFlags{
		RulesetFlag:       rulesetPath,
		RemoteFlag:        true,
		TimeoutFlag:       5,
		LookupTimeoutFlag: 500,
		SilentFlag:        true,
		NoStyleFlag:       true,
		PipelineOutput:    true,
	}
	httpClientConfig, err := GetHTTPClientConfig(flags)
	require.NoError(t, err)
	fetchConfig, err := GetFetchConfig(flags)
	require.NoError(t, err)
	source := &docsSource{specBytes: specBytes, basePath: root, specPath: specPath}

	// diagnostics enabled -> a diagnostics page is written alongside the docs.
	withDiagnostics, err := newDocsDiagnosticsContext(flags, httpClientConfig, fetchConfig, true)
	require.NoError(t, err)
	outOn := filepath.Join(root, "out-on")
	term := newDocsTerminal(io.Discard, io.Discard, false)
	defer term.finish(nil)

	require.NoError(t, runDocsSingle(t.Context(), source, &docsOptions{outputDir: outOn, noLLM: true, noJSON: true, noLogo: true}, withDiagnostics, term))
	assert.FileExists(t, filepath.Join(outOn, "index.html"))
	assert.FileExists(t, filepath.Join(outOn, "static", "printing-press.css"))
	assert.FileExists(t, filepath.Join(outOn, "diagnostics.html"))
	assert.NoFileExists(t, filepath.Join(outOn, "spec", filepath.Base(specPath)))

	// diagnostics disabled -> docs render but no diagnostics page.
	withoutDiagnostics, err := newDocsDiagnosticsContext(flags, httpClientConfig, fetchConfig, false)
	require.NoError(t, err)
	outOff := filepath.Join(root, "out-off")
	require.NoError(t, runDocsSingle(t.Context(), source, &docsOptions{outputDir: outOff, noLLM: true, noJSON: true, noLogo: true, includeSpec: true}, withoutDiagnostics, term))
	assert.FileExists(t, filepath.Join(outOff, "index.html"))
	assert.FileExists(t, filepath.Join(outOff, "spec", filepath.Base(specPath)))
	assert.NoFileExists(t, filepath.Join(outOff, "diagnostics.html"))
}

func TestRunDocsSingleLinksGuideMarkdownOnFirstBuild(t *testing.T) {
	root := t.TempDir()
	spec := []byte(docsDiagnosticsSpec("Notes"))
	specPath := filepath.Join(root, "openapi.yaml")
	require.NoError(t, os.WriteFile(specPath, spec, 0o644))
	source, err := loadDocsSource(specPath, &docsOptions{}, nil)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(root, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "setup.md"), []byte("# Setup\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.md"), []byte("# Unrelated notes\n"), 0o644))

	for _, htmlOnly := range []bool{false, true} {
		out := t.TempDir()
		term := newDocsTerminal(io.Discard, io.Discard, false)
		opts := &docsOptions{outputDir: out, noLLM: htmlOnly, noJSON: true, noLogo: true, publish: true}
		err := runDocsSingle(t.Context(), source, opts, nil, term)
		term.finish(err)
		require.NoError(t, err)
		assert.NoFileExists(t, filepath.Join(out, "notes.html"))
		assert.NoFileExists(t, filepath.Join(out, "notes.md"))
		guide, err := os.ReadFile(filepath.Join(out, "setup.html"))
		require.NoError(t, err)
		assert.Equal(t, !htmlOnly, bytes.Contains(guide, []byte(`href="setup.md"`)), "first build, HTML only = %t", htmlOnly)
		if htmlOnly {
			assert.NoFileExists(t, filepath.Join(out, "setup.md"))
		} else {
			assert.FileExists(t, filepath.Join(out, "setup.md"))
		}
	}
}

// writeDocsGuideFixture writes a spec with one guide under docs/ and returns
// the spec path and the guide path.
func writeDocsGuideFixture(t *testing.T, root, guide string) (string, string) {
	t.Helper()
	specPath := filepath.Join(root, "openapi.yaml")
	guidePath := filepath.Join(root, "docs", "setup.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(guidePath), 0o755))
	require.NoError(t, os.WriteFile(specPath, []byte(docsDiagnosticsSpec("Notes")), 0o644))
	require.NoError(t, os.WriteFile(guidePath, []byte(guide), 0o644))
	return specPath, guidePath
}

func TestRunDocsSingleRefusesOutputInsideGuides(t *testing.T) {
	root := t.TempDir()
	guide := "---\ntitle: Setup guide\n---\n# Setup\n"
	specPath, guidePath := writeDocsGuideFixture(t, root, guide)
	source, err := loadDocsSource(specPath, &docsOptions{}, nil)
	require.NoError(t, err)
	term := newDocsTerminal(io.Discard, io.Discard, false)
	defer term.finish(nil)

	for _, out := range []string{filepath.Join(root, "docs"), filepath.Join(root, "docs", "site")} {
		err := runDocsSingle(t.Context(), source, &docsOptions{outputDir: out, noJSON: true, noLogo: true}, nil, term)
		assert.ErrorContains(t, err, "inside the guides folder")
		assert.ErrorContains(t, err, "--no-guides")
	}
	assert.NoFileExists(t, filepath.Join(root, "docs", "index.html"))
	written, err := os.ReadFile(guidePath)
	require.NoError(t, err)
	assert.Equal(t, guide, string(written))

	// Without guides the same folder is only an output directory.
	out := filepath.Join(root, "docs")
	require.NoError(t, runDocsSingle(t.Context(), source, &docsOptions{outputDir: out, noJSON: true, noLogo: true, noGuides: true}, nil, term))
	assert.FileExists(t, filepath.Join(out, "index.html"))
	assert.NoFileExists(t, filepath.Join(out, "setup.html"))
	written, err = os.ReadFile(guidePath)
	require.NoError(t, err)
	assert.Equal(t, guide, string(written))
}

func TestRunDocsAggregateRefusesOutputInsideGuides(t *testing.T) {
	root := t.TempDir()
	service := filepath.Join(root, "apis", "notes")
	_, serviceGuide := writeDocsGuideFixture(t, service, "# Service setup\n")
	rootGuide := filepath.Join(root, "docs", "welcome.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(rootGuide), 0o755))
	require.NoError(t, os.WriteFile(rootGuide, []byte("# Welcome\n"), 0o644))
	target, _, err := detectDocsBuildTarget(root, "")
	require.NoError(t, err)
	term := newDocsTerminal(io.Discard, io.Discard, false)
	defer term.finish(nil)

	for _, guides := range []string{filepath.Dir(rootGuide), filepath.Dir(serviceGuide)} {
		opts := &docsOptions{outputDir: filepath.Join(guides, "site"), noLLM: true, noJSON: true, noLogo: true}
		err := runDocsAggregate(t.Context(), target, opts, nil, nil, term)
		assert.ErrorContains(t, err, "inside the guides folder "+guides)
		assert.NoDirExists(t, filepath.Join(guides, "site"))
	}
}

func TestDocsNoGuides(t *testing.T) {
	root := t.TempDir()
	specPath, _ := writeDocsGuideFixture(t, root, "# Setup\n")
	source, err := loadDocsSource(specPath, &docsOptions{}, nil)
	require.NoError(t, err)
	term := newDocsTerminal(io.Discard, io.Discard, false)
	defer term.finish(nil)

	for _, noGuides := range []bool{false, true} {
		out := t.TempDir()
		opts := &docsOptions{outputDir: out, noJSON: true, noLogo: true, noGuides: noGuides}
		require.NoError(t, runDocsSingle(t.Context(), source, opts, nil, term))
		if noGuides {
			assert.NoFileExists(t, filepath.Join(out, "setup.html"))
			assert.NoFileExists(t, filepath.Join(out, "setup.md"))
		} else {
			assert.FileExists(t, filepath.Join(out, "setup.html"))
			assert.FileExists(t, filepath.Join(out, "setup.md"))
		}
	}

	err = runDocs(GetDocsCommand(), root, &docsOptions{outputDir: t.TempDir(), noLogo: true, noGuides: true})
	assert.ErrorContains(t, err, "--no-guides works with a single specification")
}

func TestRunDocsSingleRemovesStaleGuideMarkdown(t *testing.T) {
	root := t.TempDir()
	specPath, guidePath := writeDocsGuideFixture(t, root, "# Setup\n\nOld text.\n")
	source, err := loadDocsSource(specPath, &docsOptions{}, nil)
	require.NoError(t, err)
	term := newDocsTerminal(io.Discard, io.Discard, false)
	defer term.finish(nil)
	out := t.TempDir()
	build := func(noLLM bool) string {
		opts := &docsOptions{outputDir: out, noLLM: noLLM, noJSON: true, noLogo: true, publish: true}
		require.NoError(t, runDocsSingle(t.Context(), source, opts, nil, term))
		page, err := os.ReadFile(filepath.Join(out, "setup.html"))
		require.NoError(t, err)
		return string(page)
	}

	assert.Contains(t, build(false), `href="setup.md"`)

	// Markdown that still matches the guide is kept and linked.
	assert.Contains(t, build(true), `href="setup.md"`)
	assert.FileExists(t, filepath.Join(out, "setup.md"))

	require.NoError(t, os.WriteFile(guidePath, []byte("# Setup\n\nNew text.\n"), 0o644))
	page := build(true)
	assert.Contains(t, page, "New text.")
	assert.NotContains(t, page, `href="setup.md"`)
	assert.NoFileExists(t, filepath.Join(out, "setup.md"))
}

func TestPrepareDocsPressSourceBundlesExplodedSpecBeforeDoctor(t *testing.T) {
	root := t.TempDir()
	specPath := writeDocsExplodedSpecFixture(t, root)
	specBytes, err := os.ReadFile(specPath)
	require.NoError(t, err)

	source := &docsSource{
		specBytes: specBytes,
		basePath:  root,
		specPath:  specPath,
	}
	prepared := prepareDocsPressSource(source, &LintFlags{RemoteFlag: true})

	require.NotSame(t, source, prepared)
	rendered := string(prepared.specBytes)
	assert.NotContains(t, rendered, "./paths/pets.yaml")
	assert.NotContains(t, rendered, "../schemas/pet.yaml")
	assert.Contains(t, rendered, "listPets")
	assert.Contains(t, rendered, "Pet:")

	out := filepath.Join(root, "out")
	term := newDocsTerminal(io.Discard, io.Discard, false)
	defer term.finish(nil)

	require.NoError(t, runDocsSingle(t.Context(), source, &docsOptions{outputDir: out, noLLM: true, noJSON: true, noLogo: true}, nil, term))
	assert.FileExists(t, filepath.Join(out, "index.html"))
}

func TestPrepareDocsPressSourceLeavesSingleFileLocalRefsAlone(t *testing.T) {
	source := &docsSource{specBytes: []byte(`openapi: 3.1.0
info:
  title: Local Refs API
  version: 1.0.0
paths:
  /pets:
    get:
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Pet'
components:
  schemas:
    Pet:
      type: object
`)}

	prepared := prepareDocsPressSource(source, &LintFlags{RemoteFlag: true})

	require.Same(t, source, prepared)
}

func TestPrepareDocsPressSourceIgnoresExtensionRefs(t *testing.T) {
	source := &docsSource{specBytes: []byte(`openapi: 3.1.0
info:
  title: Extension Refs API
  version: 1.0.0
x-docs:
  $ref: ./metadata.yaml
paths: {}
`)}

	prepared := prepareDocsPressSource(source, &LintFlags{RemoteFlag: true})

	require.Same(t, source, prepared)
}

func writeDocsExplodedSpecFixture(t *testing.T, root string) string {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(root, "paths"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "schemas"), 0o755))

	specPath := filepath.Join(root, "openapi.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(`openapi: 3.1.0
info:
  title: Exploded Docs API
  version: 1.0.0
paths:
  /pets:
    $ref: './paths/pets.yaml'
components:
  schemas:
    Pet:
      $ref: './schemas/pet.yaml'
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(root, "paths", "pets.yaml"), []byte(`get:
  operationId: listPets
  summary: List pets
  responses:
    '200':
      description: OK
      content:
        application/json:
          schema:
            type: array
            items:
              $ref: '../schemas/pet.yaml'
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(root, "schemas", "pet.yaml"), []byte(`type: object
required:
  - id
properties:
  id:
    type: string
`), 0o644))

	return specPath
}

func docsFingerprintRuleSet(id, message string) *rulesets.RuleSet {
	return &rulesets.RuleSet{
		Rules: map[string]*model.Rule{
			id: {
				Id:       id,
				Message:  message,
				Given:    "$.info",
				Severity: model.SeverityWarn,
				Then: map[string]any{
					"field":    "title",
					"function": "truthy",
				},
			},
		},
	}
}

func docsDiagnosticsSpec(title string) string {
	return `openapi: 3.1.0
info:
  title: ` + title + `
  version: 1.0.0
paths: {}
`
}

func docsDiagnosticsRuleset() string {
	return `extends: [[vacuum:oas, off]]
rules:
  check-title:
    description: Check the title value
    severity: warn
    message: title does not match
    given: $.info
    then:
      field: title
      function: pattern
      functionOptions:
        match: this specific thing
`
}
