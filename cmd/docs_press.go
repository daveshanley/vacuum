//go:build !js

// Copyright 2025 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	doctorV3 "github.com/pb33f/doctor/model/high/v3"
	press "github.com/pb33f/doctor/printingpress"
	ppconfig "github.com/pb33f/doctor/printingpress/config"
	ppmodel "github.com/pb33f/doctor/printingpress/model"
	ppserve "github.com/pb33f/doctor/printingpress/serve"
	"github.com/pb33f/doctor/terminal"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/bundler"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/libopenapi/index"
	libopenapiutils "github.com/pb33f/libopenapi/utils"
)

type docsTerminal struct {
	stdout  io.Writer
	stderr  io.Writer
	palette terminal.Palette
	mode    terminal.ActivityRenderMode
	logger  *terminal.BuildLoggerSession
}

func newDocsTerminal(stdout, stderr io.Writer, debug bool) *docsTerminal {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	palette := terminal.PaletteForTheme(terminal.ThemeDark)
	mode := terminal.SelectActivityRenderMode(stderr, debug)
	return &docsTerminal{
		stdout:  stdout,
		stderr:  stderr,
		palette: palette,
		mode:    mode,
		logger:  terminal.ConfigureBuildLogger(stderr, palette, mode),
	}
}

func (t *docsTerminal) finish(err error) {
	if t == nil || t.logger == nil {
		return
	}
	t.logger.Finish(err)
}

func (t *docsTerminal) activityRenderer(totalStages int) terminal.ActivityRenderer {
	if t == nil {
		return terminal.NewActivityRenderer(terminal.ActivityRenderModePlain, os.Stderr, terminal.PaletteForTheme(terminal.ThemeDark), totalStages, nil)
	}
	var logger *slog.Logger
	if t.logger != nil {
		logger = t.logger.Logger
	}
	return terminal.NewActivityRenderer(t.mode, t.stderr, t.palette, totalStages, logger)
}

func buildDocsOutputStageCount(opts *docsOptions, diagnostics bool) int {
	if opts == nil {
		return 1
	}
	return terminal.BuildStageCount(terminal.OutputSelection{
		HTML:        !opts.noHTML,
		LLM:         !opts.noLLM,
		JSON:        !opts.noJSON,
		Diagnostics: diagnostics,
	})
}

func runDocsSingle(ctx context.Context, source *docsSource, opts *docsOptions, diagnostics *docsDiagnosticsContext, term *docsTerminal) error {
	buildStart := time.Now()
	outputDir, err := normalizeDocsOutputDir(opts.outputDir)
	if err != nil {
		return err
	}
	guidesDir := docsSingleGuidesDir(source, opts)
	if err := checkDocsOutputOutsideGuides(opts.outputDir, "or pass --no-guides", guidesDir); err != nil {
		return err
	}

	stages := buildDocsOutputStageCount(opts, diagnostics != nil && diagnostics.enabled)
	// An HTML-only build must not link guides to Markdown left by an earlier
	// build, so it reads the model first and removes those files.
	sweepGuideMarkdown := guidesDir != "" && opts.noLLM && !opts.noHTML
	if sweepGuideMarkdown {
		stages++
	}
	renderer := term.activityRenderer(stages)
	defer renderer.Close()

	var lintResults []*doctorRuleResult
	if diagnostics != nil && diagnostics.enabled {
		diagnosticsStart := time.Now()
		renderer.UpdateManual("diagnostics", "linting diagnostics", "running", 0.05, 0, nil)
		lintResults, err = diagnostics.lintSpec(source.specBytes, source.specPath)
		if err != nil {
			renderer.UpdateManual("diagnostics", "diagnostics lint failed", "failed", 0, time.Since(diagnosticsStart), err)
			return fmt.Errorf("diagnostics lint failed: %w", err)
		}
		renderer.UpdateManual("diagnostics", fmt.Sprintf("linted %d diagnostics", len(lintResults)), "completed", 1, time.Since(diagnosticsStart), nil)
	}

	pressSource := prepareDocsPressSource(source, docsBundlingFlags(diagnostics))
	pp, err := press.CreatePrintingPressFromBytes(pressSource.specBytes, &press.PrintingPressConfig{
		Title:                              opts.title,
		BaseURL:                            opts.baseURL,
		BasePath:                           pressSource.basePath,
		SpecPath:                           pressSource.specPath,
		SpecURL:                            pressSource.specURL,
		OutputDir:                          outputDir,
		AssetMode:                          docsAssetMode(opts),
		DeveloperMode:                      diagnostics != nil && diagnostics.enabled,
		ArchiveExportURL:                   docsArchiveExportURLForServe(opts),
		IncludeSpec:                        opts.includeSpec,
		EnableContentPages:                 guidesDir != "",
		GuidesFromDocsOnly:                 true,
		LintResults:                        lintResults,
		Footer:                             buildDocsFooterConfig(opts),
		Theme:                              opts.siteTheme,
		SiteLayouts:                        opts.siteLayouts,
		TryIt:                              opts.tryIt,
		AppURL:                             opts.siteAppURL,
		MaxPatternRepeatBudget:             opts.maxPatternRepeatBudget,
		MaxGeneratedStringBytes:            opts.maxGeneratedStringBytes,
		MaxGeneratedMockBytes:              opts.maxGeneratedMockBytes,
		LLMAggregateSpecSizeThresholdBytes: opts.llmAggregateSpecSizeThresholdBytes,
		LLMMaxAggregateFileBytes:           opts.llmMaxAggregateFileBytes,
		LLMGenerateMonoliths:               opts.llmGenerateMonoliths,
	})
	if err != nil {
		return fmt.Errorf("unable to create printing press: %w", err)
	}

	var htmlStats *press.PressStatistics
	var llmStats *press.PressStatistics
	var site *ppmodel.Site
	// Standalone HTML links to a guide's Markdown only if the file exists.
	if !opts.noLLM {
		llmStats, err = terminal.RunWithActivity(pp, renderer, pp.PrintLLM)
		if err != nil {
			return fmt.Errorf("llm render failed: %w", err)
		}
	}
	if sweepGuideMarkdown {
		site, err = terminal.RunWithActivity(pp, renderer, pp.PressModel)
		if err != nil {
			return fmt.Errorf("model build failed: %w", err)
		}
		if err := removeStaleDocsGuideMarkdown(site); err != nil {
			return fmt.Errorf("unable to remove stale guide markdown: %w", err)
		}
	}
	if !opts.noHTML {
		htmlStats, err = terminal.RunWithActivity(pp, renderer, pp.PrintHTML)
		if err != nil {
			return fmt.Errorf("html render failed: %w", err)
		}
	}
	if !opts.noJSON {
		if htmlStats == nil && llmStats == nil {
			site, err = terminal.RunWithActivity(pp, renderer, pp.PressModel)
			if err != nil {
				return fmt.Errorf("model build failed: %w", err)
			}
		} else {
			site, err = pp.PressModel()
			if err != nil {
				return fmt.Errorf("model build failed: %w", err)
			}
		}
		jsonStart := time.Now()
		renderer.UpdateManual("json", "writing json artifacts", "running", 0.2, 0, nil)
		if err := press.PrintJSONArtifacts(site, ""); err != nil {
			renderer.UpdateManual("json", "json artifact write failed", "failed", 0, time.Since(jsonStart), err)
			return fmt.Errorf("json artifact write failed: %w", err)
		}
		renderer.UpdateManual("json", "json artifacts complete", "completed", 1, time.Since(jsonStart), nil)
	}
	if site == nil {
		site, err = pp.PressModel()
		if err != nil {
			return fmt.Errorf("model build failed: %w", err)
		}
	}

	fileCount, totalBytes, err := terminal.ScanOutputDir(site.OutputDir)
	if err != nil {
		return fmt.Errorf("unable to scan output directory: %w", err)
	}
	renderer.Close()
	terminal.PrintSummary(term.stdout, term.palette, site, htmlStats, llmStats, time.Since(buildStart), fileCount, totalBytes)
	if opts.serve {
		return serveDocsSingle(ctx, source, opts, site, lintResults)
	}
	return nil
}

func docsBundlingFlags(diagnostics *docsDiagnosticsContext) *LintFlags {
	if diagnostics == nil {
		return nil
	}
	return diagnostics.flags
}

func prepareDocsPressSource(source *docsSource, flags *LintFlags) *docsSource {
	if source == nil || len(source.specBytes) == 0 || !docsSourceNeedsBundle(source, flags) {
		return source
	}

	bundled, err := bundler.BundleBytes(source.specBytes, newDocsBundleDocumentConfiguration(source, flags))
	if err != nil && len(bundled) == 0 {
		return source
	}
	if len(bundled) == 0 {
		return source
	}

	prepared := *source
	prepared.specBytes = bundled
	return &prepared
}

func docsSourceNeedsBundle(source *docsSource, flags *LintFlags) bool {
	if source == nil || len(source.specBytes) == 0 {
		return false
	}

	doc, err := libopenapi.NewDocumentWithConfiguration(source.specBytes, newDocsBundleDocumentConfiguration(source, flags))
	if err != nil {
		return false
	}
	_, _ = doc.BuildV3Model()
	rolodex := doc.GetRolodex()
	if rolodex == nil {
		return false
	}
	return docsIndexHasExternalReferences(rolodex.GetRootIndex())
}

func docsIndexHasExternalReferences(idx *index.SpecIndex) bool {
	if idx == nil {
		return false
	}
	for _, ref := range idx.GetAllSequencedReferences() {
		if docsReferenceIsExternal(ref) {
			return true
		}
	}
	return false
}

func docsReferenceIsExternal(ref *index.Reference) bool {
	if ref == nil || ref.IsExtensionRef {
		return false
	}
	return libopenapiutils.IsExternalRef(ref.Definition) || libopenapiutils.IsExternalRef(ref.RawRef)
}

func newDocsBundleDocumentConfiguration(source *docsSource, flags *LintFlags) *datamodel.DocumentConfiguration {
	docConfig := datamodel.NewDocumentConfiguration()
	docConfig.AllowFileReferences = true
	docConfig.AllowRemoteReferences = docsAllowRemoteReferences(flags)
	docConfig.ExtractRefsSequentially = true
	docConfig.ExcludeExtensionRefs = true
	docConfig.Logger = slog.Default()
	if source == nil {
		return docConfig
	}
	docConfig.BasePath = source.basePath
	if source.specPath != "" && !isDocsRemoteInput(source.specPath) {
		docConfig.SpecFilePath = source.specPath
	}
	return docConfig
}

func docsAllowRemoteReferences(flags *LintFlags) bool {
	if flags == nil {
		return true
	}
	return flags.RemoteFlag
}

func runDocsAggregate(ctx context.Context, target press.BuildTarget, opts *docsOptions, fileConfig *ppconfig.File, diagnostics *docsDiagnosticsContext, term *docsTerminal) error {
	scanRoot := target.Root
	buildStart := time.Now()
	scanStages := 1
	if diagnostics != nil && diagnostics.enabled {
		scanStages = 2
	}
	scanRenderer := term.activityRenderer(scanStages)
	defer scanRenderer.Close()

	outputDir, err := normalizeDocsAggregateOutputDir(opts.outputDir)
	if err != nil {
		return err
	}
	if err := checkDocsOutputOutsideGuides(outputDir, "", docsCatalogGuidesDirs(scanRoot, outputDir)...); err != nil {
		return err
	}
	cfg := buildDocsAggregateConfig(scanRoot, outputDir, docsAssetMode(opts), opts, fileConfig)
	applyDocsBuildTarget(cfg, target)
	if diagnostics != nil {
		cfg.EntryConfigFingerprint = diagnostics.fingerprint
	}

	ap, err := press.CreateAggregatePrintingPressFromPath(scanRoot, cfg)
	if err != nil {
		return fmt.Errorf("unable to create aggregate printing press: %w", err)
	}
	catalog, err := runDocsAggregateCatalogStage(scanRenderer, ap)
	if err != nil {
		return fmt.Errorf("catalog discovery failed: %w", err)
	}

	var specLintResults map[string][]*doctorRuleResult
	if diagnostics != nil && diagnostics.enabled {
		specLintResults, err = runDocsAggregateDiagnosticsStage(scanRenderer, diagnostics, catalog)
		if err != nil {
			return fmt.Errorf("catalog diagnostics failed: %w", err)
		}
	}
	scanRenderer.Close()

	poolLogger := slog.Default()
	if term != nil && term.logger != nil && term.logger.Logger != nil {
		poolLogger = term.logger.Logger
	}
	poolRenderer := terminal.NewAggregatePoolRenderer(term.mode, term.stderr, term.palette, poolLogger)
	defer poolRenderer.Close()
	var metricsMonitor *terminal.RuntimeMetricsMonitor
	if opts.metrics {
		metricsMonitor = terminal.StartRuntimeMetricsMonitor(buildStart, terminal.DefaultRuntimeMetricsInterval, poolRenderer.ReportRuntimeMetrics)
		defer metricsMonitor.Close()
	}

	stats, err := ap.PrintSelectedOutputs(press.AggregateRenderOptions{
		HTML: !opts.noHTML,
		LLM:  !opts.noLLM,
		JSON: !opts.noJSON,
		ProgressReporter: press.AggregateProgressReporterFunc(func(update press.AggregateProgressUpdate) {
			poolRenderer.Report(update)
		}),
		DeveloperMode:   diagnostics != nil && diagnostics.enabled,
		SpecLintResults: specLintResults,
	})
	if err != nil {
		return fmt.Errorf("aggregate render failed: %w", err)
	}
	if metricsMonitor != nil {
		metricsMonitor.Close()
	}

	fileCount, totalBytes, err := terminal.ScanOutputDir(catalog.OutputDir)
	if err != nil {
		return fmt.Errorf("unable to scan output directory: %w", err)
	}
	poolRenderer.Close()
	terminal.PrintAggregateSummary(term.stdout, term.palette, catalog, stats, nil, nil, time.Since(buildStart), fileCount, totalBytes)
	if opts.serve {
		return serveDocsDirectory(ctx, opts, catalog.OutputDir, catalog.BaseURL)
	}
	return nil
}

type doctorRuleResult = doctorV3.RuleFunctionResult

func docsAssetMode(opts *docsOptions) string {
	if opts != nil && (opts.publish || opts.serve) {
		return press.HTMLAssetModeServed
	}
	return press.HTMLAssetModePortable
}

func docsArchiveExportURLForServe(opts *docsOptions) string {
	if opts == nil || !opts.serve || opts.disableExport {
		return ""
	}
	return ppserve.ArchiveExportPathForBaseURL(opts.baseURL)
}

func serveDocsSingle(ctx context.Context, source *docsSource, opts *docsOptions, site *ppmodel.Site, lintResults []*doctorRuleResult) error {
	serveOpts := ppserve.Config{
		Dir:           site.OutputDir,
		BaseURL:       site.BaseURL,
		DisableExport: opts.disableExport,
	}
	if !opts.disableExport {
		archiveDirs, err := ppserve.RenderArchiveVariants(ppserve.ArchiveRenderOptions{
			Theme:                              opts.siteTheme,
			SiteLayouts:                        opts.siteLayouts,
			AppURL:                             opts.siteAppURL,
			Title:                              opts.title,
			BasePath:                           source.basePath,
			SpecPath:                           source.specPath,
			SpecURL:                            source.specURL,
			SpecBytes:                          source.specBytes,
			EnableContentPages:                 docsSingleGuidesDir(source, opts) != "",
			GuidesFromDocsOnly:                 true,
			IncludeSpec:                        opts.includeSpec,
			LintResults:                        lintResults,
			Footer:                             buildDocsFooterConfig(opts),
			MaxPatternRepeatBudget:             opts.maxPatternRepeatBudget,
			MaxGeneratedStringBytes:            opts.maxGeneratedStringBytes,
			MaxGeneratedMockBytes:              opts.maxGeneratedMockBytes,
			LLMAggregateSpecSizeThresholdBytes: opts.llmAggregateSpecSizeThresholdBytes,
			LLMMaxAggregateFileBytes:           opts.llmMaxAggregateFileBytes,
			LLMGenerateMonoliths:               opts.llmGenerateMonoliths,
			IncludeLLM:                         !opts.noLLM,
			NoHTML:                             opts.noHTML,
		})
		if err != nil {
			return fmt.Errorf("unable to render served archive export: %w", err)
		}
		defer archiveDirs.Cleanup()
		if archiveDirs != nil {
			serveOpts.ArchiveDir = archiveDirs.Plain
			serveOpts.DiagnosticsArchiveDir = archiveDirs.Diagnostics
			serveOpts.LLMArchiveDir = archiveDirs.LLM
			serveOpts.DiagnosticsLLMArchiveDir = archiveDirs.DiagnosticsLLM
		}
	}
	return serveDocsDirectoryWithConfig(ctx, opts, serveOpts)
}

func serveDocsDirectory(ctx context.Context, opts *docsOptions, outputDir, baseURL string) error {
	return serveDocsDirectoryWithConfig(ctx, opts, ppserve.Config{
		Dir:           outputDir,
		BaseURL:       baseURL,
		DisableExport: opts.disableExport,
	})
}

func serveDocsDirectoryWithConfig(ctx context.Context, opts *docsOptions, serveOpts ppserve.Config) error {
	fmt.Printf("serving http://127.0.0.1:%d from %s\n", opts.port, serveOpts.Dir)
	return serveOpts.ListenAndServe(ctx, fmt.Sprintf(":%d", opts.port))
}

func runDocsAggregateCatalogStage(renderer terminal.ActivityRenderer, ap *press.AggregatePrintingPress) (*ppmodel.CatalogSite, error) {
	start := time.Now()
	renderer.UpdateManual("scan", "discovering specs", "running", 0.05, 0, nil)
	catalog, err := ap.PressModel()
	if err != nil {
		renderer.UpdateManual("scan", "spec discovery failed", "failed", 0, time.Since(start), err)
		return nil, err
	}
	renderer.UpdateManual("scan", fmt.Sprintf("discovered %d services across %d specs", len(catalog.Services), countDocsCatalogSpecs(catalog)), "completed", 1, time.Since(start), nil)
	return catalog, nil
}

func runDocsAggregateDiagnosticsStage(renderer terminal.ActivityRenderer, diagnostics *docsDiagnosticsContext, catalog *ppmodel.CatalogSite) (map[string][]*doctorRuleResult, error) {
	start := time.Now()
	total := len(docsCatalogLintJobs(catalog))
	if total == 0 {
		renderer.UpdateManual("diagnostics", "no specs to lint", "completed", 1, 0, nil)
		return map[string][]*doctorRuleResult{}, nil
	}
	renderer.UpdateManual("diagnostics", fmt.Sprintf("linting %d specs", total), "running", 0.05, 0, nil)
	results, err := diagnostics.lintCatalog(catalog, func(completed, total int, currentSpec string, elapsed time.Duration) {
		if completed == 0 {
			return
		}
		task := fmt.Sprintf("linted %d/%d specs", completed, total)
		if strings.TrimSpace(currentSpec) != "" {
			task = task + " · " + currentSpec
		}
		renderer.UpdateManual("diagnostics", task, "running", float64(completed)/float64(total), elapsed, nil)
	})
	if err != nil {
		renderer.UpdateManual("diagnostics", "diagnostics lint failed", "failed", 0, time.Since(start), err)
		return nil, err
	}
	renderer.UpdateManual("diagnostics", fmt.Sprintf("linted diagnostics for %d specs", total), "completed", 1, time.Since(start), nil)
	return results, nil
}

func countDocsCatalogSpecs(catalog *ppmodel.CatalogSite) int {
	if catalog == nil {
		return 0
	}
	total := 0
	for _, service := range catalog.Services {
		if service == nil {
			continue
		}
		total += service.SpecCount
	}
	return total
}

// docsSingleGuidesDir returns the docs/ folder a single-spec build reads guides
// from, or "" when the build reads none: a remote spec, a saved report,
// --no-guides, or no such folder.
func docsSingleGuidesDir(source *docsSource, opts *docsOptions) string {
	if source == nil || !source.localSpec || (opts != nil && opts.noGuides) {
		return ""
	}
	if source.basePath == "" || strings.Contains(source.basePath, "://") {
		return ""
	}
	return existingDocsGuidesDir(filepath.Dir(source.specPath))
}

// docsCatalogGuidesDirs returns the guides folders of a directory build that
// outputDir could sit inside: docs/ at the scan root, and any docs/ folder on
// the way up from outputDir that has a specification beside it. It reads the
// folders itself because discovery already writes build state to outputDir.
func docsCatalogGuidesDirs(scanRoot, outputDir string) []string {
	dirs := []string{existingDocsGuidesDir(scanRoot)}
	for current := outputDir; current != scanRoot && docsPathWithin(current, scanRoot); {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		if guides := existingDocsGuidesDir(parent); guides != "" && docsPathWithin(current, guides) && docsDirHoldsSpec(parent) {
			dirs = append(dirs, guides)
		}
		current = parent
	}
	return dirs
}

// docsDirHoldsSpec reports whether dir directly holds an OpenAPI or AsyncAPI
// document, by the detection that directory discovery uses.
func docsDirHoldsSpec(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".yaml", ".yml", ".json":
		default:
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		if _, err := press.DetectSpecIdentity(content); err == nil {
			return true
		}
	}
	return false
}

func existingDocsGuidesDir(parent string) string {
	dir := filepath.Join(parent, "docs")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// checkDocsOutputOutsideGuides refuses an output directory that is a guides
// folder or sits inside one. The build would write rendered Markdown over the
// guide sources, and the next build would read its own output as guides.
func checkDocsOutputOutsideGuides(rawOutputDir, alternative string, guidesDirs ...string) error {
	outputDir, err := normalizeDocsAggregateOutputDir(rawOutputDir)
	if err != nil {
		return err
	}
	for _, guidesDir := range guidesDirs {
		if guidesDir == "" || !docsPathWithin(outputDir, guidesDir) {
			continue
		}
		hint := "choose another --output"
		if alternative != "" {
			hint += ", " + alternative
		}
		return fmt.Errorf("output directory %s is inside the guides folder %s, so the build would overwrite the guides: %s", outputDir, guidesDir, hint)
	}
	return nil
}

// docsPathWithin reports whether path is dir or sits inside it. dir exists, so
// links and case-insensitive names are compared as files, not as text.
func docsPathWithin(path, dir string) bool {
	if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
		return true
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for current := path; ; {
		if info, err := os.Stat(current); err == nil && os.SameFile(info, dirInfo) {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		current = parent
	}
}

// removeStaleDocsGuideMarkdown deletes guide Markdown in the output directory
// that differs from what this build would write. Standalone HTML links to a
// guide's Markdown whenever the file exists.
func removeStaleDocsGuideMarkdown(site *ppmodel.Site) error {
	if site == nil {
		return nil
	}
	for _, page := range site.ContentPages {
		if page == nil || page.MarkdownHref == "" {
			continue
		}
		href := filepath.FromSlash(page.MarkdownHref)
		if !filepath.IsLocal(href) {
			continue
		}
		target := filepath.Join(site.OutputDir, href)
		if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
			continue
		}
		current, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if string(current) == page.Markdown {
			continue
		}
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// applyDocsBuildTarget carries what detection decided into the aggregate
// config: the site kind and, for a file in docs mode, the one spec to build.
func applyDocsBuildTarget(cfg *press.AggregatePrintingPressConfig, target press.BuildTarget) {
	if cfg == nil {
		return
	}
	cfg.SiteKind = target.SiteKind
	if len(target.Include) > 0 {
		cfg.Include = append([]string(nil), target.Include...)
	}
}

func buildDocsAggregateConfig(scanRoot, outputDir, assetMode string, opts *docsOptions, fileConfig *ppconfig.File) *press.AggregatePrintingPressConfig {
	catalogTitle := opts.title
	if override := strings.TrimSpace(opts.catalogTitle); override != "" {
		catalogTitle = override
	}
	cfg := &press.AggregatePrintingPressConfig{
		Title:                              catalogTitle,
		Description:                        opts.description,
		ScanRoot:                           scanRoot,
		OutputDir:                          outputDir,
		BaseURL:                            opts.baseURL,
		AssetMode:                          assetMode,
		BuildMode:                          opts.buildMode,
		MaxPools:                           opts.maxPools,
		WorkersPerPool:                     opts.workersPerPool,
		MaxPatternRepeatBudget:             opts.maxPatternRepeatBudget,
		MaxGeneratedStringBytes:            opts.maxGeneratedStringBytes,
		MaxGeneratedMockBytes:              opts.maxGeneratedMockBytes,
		LLMAggregateSpecSizeThresholdBytes: opts.llmAggregateSpecSizeThresholdBytes,
		LLMMaxAggregateFileBytes:           opts.llmMaxAggregateFileBytes,
		LLMGenerateMonoliths:               opts.llmGenerateMonoliths,
		DisableSkippedRendering:            opts.disableSkippedRendering,
		GuidesFromDocsOnly:                 true,
		IncludeSpec:                        opts.includeSpec,
		Footer:                             buildDocsFooterConfig(opts),
		Theme:                              opts.siteTheme,
		SiteLayouts:                        opts.siteLayouts,
		TryIt:                              opts.tryIt,
		AppURL:                             opts.siteAppURL,
	}
	if fileConfig == nil {
		return cfg
	}

	cfg.Brand = fileConfig.SiteBrand()
	cfg.NavPath = fileConfig.Site.Nav
	cfg.URLs = fileConfig.Site.URLs
	cfg.SiteURL = fileConfig.Site.URL
	cfg.Include = append([]string(nil), fileConfig.Scan.Include...)
	cfg.IgnoreRules = append([]string(nil), fileConfig.Scan.IgnoreRules...)
	cfg.NoiseSegments = append([]string(nil), fileConfig.Grouping.NoiseSegments...)
	cfg.ServiceIdentity = press.AggregateServiceIdentityConfig{
		MetadataPointers:           append([]string(nil), fileConfig.Grouping.ServiceIdentity.MetadataPointers...),
		StripPrefixes:              append([]string(nil), fileConfig.Grouping.ServiceIdentity.StripPrefixes...),
		StripSuffixes:              append([]string(nil), fileConfig.Grouping.ServiceIdentity.StripSuffixes...),
		PreferOpenAPISlug:          fileConfig.Grouping.ServiceIdentity.PreferOpenAPISlug,
		MetadataOptionalForOpenAPI: fileConfig.Grouping.ServiceIdentity.MetadataOptionalForOpenAPI,
	}
	cfg.ContractRoles = make([]press.AggregateContractRoleRule, len(fileConfig.Grouping.ContractRoles))
	for i, role := range fileConfig.Grouping.ContractRoles {
		cfg.ContractRoles[i] = press.AggregateContractRoleRule{
			Pattern:    role.Pattern,
			Role:       role.Role,
			ContractID: role.ContractID,
			Default:    role.Default,
		}
	}
	cfg.ServiceOverrides = toDocsAggregateOverrides(fileConfig.Grouping.ServiceOverrides)
	cfg.DisplayNameOverrides = toDocsAggregateOverrides(fileConfig.Grouping.DisplayNameOverrides)
	cfg.VersionOverrides = toDocsAggregateOverrides(fileConfig.Grouping.VersionOverrides)
	cfg.StateNamespace = fileConfig.State.Namespace
	cfg.StateSQLitePath = fileConfig.State.SQLite.Path
	if cfg.MaxPools == 0 {
		cfg.MaxPools = fileConfig.Build.MaxPools
	}
	if cfg.WorkersPerPool == 0 {
		cfg.WorkersPerPool = fileConfig.Build.WorkersPerPool
	}
	if !cfg.DisableSkippedRendering {
		cfg.DisableSkippedRendering = fileConfig.Build.DisableSkippedRendering
	}
	return cfg
}

func toDocsAggregateOverrides(configs []ppconfig.PathOverride) []press.AggregatePathOverride {
	overrides := make([]press.AggregatePathOverride, 0, len(configs))
	for _, override := range configs {
		if override.Pattern == "" || override.Value == "" {
			continue
		}
		overrides = append(overrides, press.AggregatePathOverride{
			Pattern: override.Pattern,
			Value:   override.Value,
		})
	}
	return overrides
}

func buildDocsFooterConfig(opts *docsOptions) *ppmodel.FooterConfig {
	if opts == nil {
		return nil
	}
	footerURL := strings.TrimSpace(opts.footerURL)
	footerLinkTitle := strings.TrimSpace(opts.footerLinkTitle)
	footerContent := strings.TrimSpace(opts.footerContent)
	if !opts.noFooter && footerURL == "" && footerLinkTitle == "" && footerContent == "" {
		return nil
	}
	return &ppmodel.FooterConfig{
		Disabled:  opts.noFooter,
		URL:       footerURL,
		LinkTitle: footerLinkTitle,
		Build:     footerContent,
	}
}

func normalizeDocsOutputDir(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve output directory: %w", err)
	}
	return abs, nil
}

func normalizeDocsAggregateOutputDir(raw string) (string, error) {
	if raw != "" {
		return normalizeDocsOutputDir(raw)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	return filepath.Join(cwd, "api-docs"), nil
}
