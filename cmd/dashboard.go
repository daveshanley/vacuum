// Copyright 2020-2025 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/daveshanley/vacuum/color"
	"github.com/daveshanley/vacuum/logging"
	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/daveshanley/vacuum/tui"
	"github.com/daveshanley/vacuum/utils"
	drModel "github.com/pb33f/doctor/model"
	wcModel "github.com/pb33f/libopenapi/what-changed/model"
	"github.com/spf13/cobra"
)

func GetDashboardCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "dashboard",
		Short:   "Show interactive console dashboard for linting report",
		Long:    "Interactive console dashboard to explore linting report in detail using modern TUI",
		Example: "vacuum dashboard my-awesome-spec.yaml",
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) != 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return []string{"yaml", "yml", "json"}, cobra.ShellCompDirectiveFilterFileExt
		},
		RunE: func(cmd *cobra.Command, args []string) error {

			PrintBanner()

			if len(args) == 0 {
				errText := "please supply an OpenAPI, AsyncAPI or Arazzo specification to generate a report"
				style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
				messageStyle := lipgloss.NewStyle().Padding(1, 1)
				fmt.Println(style.Render(messageStyle.Render(errText)))
				fmt.Println()
				return errors.New(errText)
			}

			baseFlag, _ := cmd.Flags().GetString("base")
			skipCheckFlag, _ := cmd.Flags().GetBool("skip-check")
			timeoutFlag, _ := cmd.Flags().GetInt("timeout")
			lookupTimeoutFlag, _ := cmd.Flags().GetInt("lookup-timeout")
			hardModeFlag, _ := cmd.Flags().GetBool("hard-mode")
			silent, _ := cmd.Flags().GetBool("silent")
			remoteFlag, _ := cmd.Flags().GetBool("remote")
			ignoreFiles, _ := cmd.Flags().GetStringArray("ignore-file")
			ignoreArrayCircleRef, _ := cmd.Flags().GetBool("ignore-array-circle-ref")
			ignorePolymorphCircleRef, _ := cmd.Flags().GetBool("ignore-polymorph-circle-ref")
			functionsFlag, _ := cmd.Flags().GetString("functions")
			rulesetFlag, _ := cmd.Flags().GetString("ruleset")
			certFile, _ := cmd.Flags().GetString("cert-file")
			keyFile, _ := cmd.Flags().GetString("key-file")
			caFile, _ := cmd.Flags().GetString("ca-file")
			insecure, _ := cmd.Flags().GetBool("insecure")
			allowPrivateNetworks, _ := cmd.Flags().GetBool("allow-private-networks")
			allowHTTP, _ := cmd.Flags().GetBool("allow-http")
			fetchTimeout, _ := cmd.Flags().GetInt("fetch-timeout")
			watchFlag, _ := cmd.Flags().GetBool("watch")
			changesFlag, _ := cmd.Flags().GetString("changes")
			originalFlag, _ := cmd.Flags().GetString("original")
			breakingConfigPath, _ := cmd.Flags().GetString("breaking-config")
			warnOnChanges, _ := cmd.Flags().GetBool("warn-on-changes")
			errorOnBreaking, _ := cmd.Flags().GetBool("error-on-breaking")
			turboFlag, _ := cmd.Flags().GetBool("turbo")
			resolveAllRefsFlag, _ := cmd.Flags().GetBool("resolve-all-refs")
			nestedRefsDocContextFlag, _ := cmd.Flags().GetBool("nested-refs-doc-context")
			executionOptions := newMotorExecutionOptions(resolveAllRefsFlag, nestedRefsDocContextFlag, ruleContract(cmd))

			// Load and apply breaking rules config early, before any change comparison
			breakingConfig, breakingConfigErr := utils.LoadBreakingRulesConfig(breakingConfigPath)
			if breakingConfigErr != nil {
				var validationErr *utils.ConfigValidationError
				if errors.As(breakingConfigErr, &validationErr) {
					message := fmt.Sprintf("Breaking config validation error in %s:", validationErr.FilePath)
					style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
					messageStyle := lipgloss.NewStyle().Padding(1, 1)
					fmt.Println(style.Render(messageStyle.Render(message)))
					fmt.Print(validationErr.FormatValidationErrors())
					return breakingConfigErr
				}
				message := fmt.Sprintf("Error loading breaking config: %v", breakingConfigErr)
				style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
				messageStyle := lipgloss.NewStyle().Padding(1, 1)
				fmt.Println(style.Render(messageStyle.Render(message)))
				return breakingConfigErr
			}
			if breakingConfig != nil {
				utils.ApplyBreakingRulesConfig(breakingConfig)
				defer utils.ResetBreakingRulesConfig()
			}

			ignoredItems, err := LoadIgnoreFiles(ignoreFiles, silent, false, false, false)
			if err != nil {
				return err
			}

			// Create HTTP client for URL support (with TLS config)
			httpClientConfig := utils.HTTPClientConfig{
				CertFile: certFile,
				KeyFile:  keyFile,
				CAFile:   caFile,
				Insecure: insecure,
			}
			var httpClient *http.Client
			if utils.ShouldUseCustomHTTPClient(httpClientConfig) {
				httpClient, err = utils.CreateCustomHTTPClient(httpClientConfig)
				if err != nil {
					return fmt.Errorf("failed to create HTTP client: %w", err)
				}
			}

			reportOrSpec, err := LoadFileAsReportOrSpecWithClient(args[0], httpClient)
			if err != nil {
				message := fmt.Sprintf("Failed to load file: %v", err)
				style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
				messageStyle := lipgloss.NewStyle().Padding(1, 1)
				fmt.Println(style.Render(messageStyle.Render(message)))
				fmt.Println()
				return err
			}

			var resultSet *model.RuleResultSet
			var specBytes []byte
			var drDocument *drModel.DrDocument    // To hold DrDocument for change filtering
			var execution *motor.RuleSetExecution // To hold execution template for violation diffing
			displayFileName := reportOrSpec.FileName

			if reportOrSpec.IsReport {
				if !silent {
					message := fmt.Sprintf("loading pre-compiled vacuum report from '%s'", args[0])
					style := createResultBoxStyle(color.RGBBlue, color.RGBDarkBlue)
					messageStyle := lipgloss.NewStyle().Padding(1, 1)
					fmt.Println(style.Render(messageStyle.Render(message)))
					fmt.Println()
				}

				specBytes = reportOrSpec.SpecBytes

				if reportOrSpec.ResultSet != nil && reportOrSpec.ResultSet.Results != nil {
					filteredResults := utils.FilterIgnoredResultsPtrWithOptions(
						reportOrSpec.ResultSet.Results,
						ignoredItems,
						buildIgnoreFilterOptions(specBytes, nil, lookupTimeoutFlag),
					)
					resultSet = model.NewRuleResultSetPointer(filteredResults)
				} else {
					resultSet = model.NewRuleResultSetPointer([]*model.RuleFunctionResult{})
				}
			} else {
				// regular spec file - run linting (same as lint)
				specBytes = reportOrSpec.SpecBytes

				var logger *slog.Logger
				var bufferedLogger *logging.BufferedLogger
				bufferedLogger = logging.NewBufferedLoggerWithLevel(logging.LogLevelError)
				handler := logging.NewBufferedLogHandler(bufferedLogger)
				logger = slog.New(handler)

				defaultRuleSets := rulesets.BuildDefaultRuleSetsWithLogger(logger)
				selectedRS, specFormat, nonOpenAPIDefault := selectDefaultRuleSetForSpec(defaultRuleSets, specBytes, hardModeFlag)
				customFuncs, _ := LoadCustomFunctions(functionsFlag, silent, false)

				if hardModeFlag && !nonOpenAPIDefault {
					MergeOWASPRulesToRuleSet(selectedRS, true)
					if !silent {
						renderHardModeBox(HardModeEnabled, false)
					}
				}

				tempLintFlags := &LintFlags{
					CertFile:             certFile,
					KeyFile:              keyFile,
					CAFile:               caFile,
					Insecure:             insecure,
					AllowPrivateNetworks: allowPrivateNetworks,
					AllowHTTP:            allowHTTP,
					FetchTimeout:         fetchTimeout,
				}
				httpConfig, err := GetHTTPClientConfig(tempLintFlags)
				if err != nil {
					return fmt.Errorf("failed to resolve TLS configuration: %w", err)
				}

				fetchConfig, fetchCfgErr := GetFetchConfig(tempLintFlags)
				if fetchCfgErr != nil {
					return fmt.Errorf("failed to resolve fetch configuration: %w", fetchCfgErr)
				}

				if rulesetFlag != "" {
					httpClient, clientErr := utils.CreateHTTPClientIfNeeded(httpConfig)
					if clientErr != nil {
						return fmt.Errorf("failed to create custom HTTP client: %w", clientErr)
					}

					var rsErr error
					selectedRS, rsErr = BuildRuleSetFromUserSuppliedLocationWithContract(rulesetFlag, defaultRuleSets, remoteFlag, httpClient, ruleContract(cmd))
					if rsErr != nil {
						if !silent {
							message := fmt.Sprintf("Unable to load ruleset '%s': %s", rulesetFlag, rsErr.Error())
							style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
							messageStyle := lipgloss.NewStyle().Padding(1, 1)
							fmt.Println(style.Render(messageStyle.Render(message)))
						}
						return rsErr
					}
					if hardModeFlag {
						if MergeOWASPRulesToRuleSet(selectedRS, true) {
							if !silent {
								renderHardModeBox(HardModeWithCustomRuleset, false)
							}
						}
					}
				}

				if turboFlag {
					rulesets.FilterRulesForTurbo(selectedRS)
				}

				if !silent {
					fmt.Printf(" %svacuuming file '%s' against %d rules: %s%s\n\n",
						color.ASCIIBlue, displayFileName, len(selectedRS.Rules), selectedRS.DocumentationURI, color.ASCIIReset)
				}

				// Resolve base path for this specific file
				resolvedBase, baseErr := ResolveBasePathForFile(args[0], baseFlag)
				if baseErr != nil {
					return fmt.Errorf("failed to resolve base path: %w", baseErr)
				}

				result := motor.ApplyRulesToRuleSetWithOptions(&motor.RuleSetExecution{
					RuleSet:                      selectedRS,
					Spec:                         specBytes,
					SpecFileName:                 displayFileName,
					CustomFunctions:              customFuncs,
					Base:                         resolvedBase,
					AllowLookup:                  remoteFlag,
					SkipDocumentCheck:            skipCheckFlag,
					Logger:                       logger,
					Timeout:                      time.Duration(timeoutFlag) * time.Second,
					NodeLookupTimeout:            time.Duration(lookupTimeoutFlag) * time.Millisecond,
					IgnoreCircularArrayRef:       ignoreArrayCircleRef,
					IgnoreCircularPolymorphicRef: ignorePolymorphCircleRef,
					HTTPClientConfig:             httpConfig,
					FetchConfig:                  fetchConfig,
					TurboMode:                    turboFlag,
					SpecFormat:                   specFormat,
				}, executionOptions)

				if !result.RepairIgnoresApplied {
					result.Results = utils.FilterIgnoredResultsWithOptions(
						result.Results,
						ignoredItems,
						buildIgnoreFilterOptions(specBytes, result, lookupTimeoutFlag),
					)
				}

				// Store DrDocument and execution template for change filtering
				if result.RuleSetExecution != nil {
					drDocument = result.RuleSetExecution.DrDocument
					execution = result.RuleSetExecution
				}

				RenderBufferedLogs(bufferedLogger, false)

				defer result.ReleaseOwnedResources()
				if len(result.Errors) > 0 {
					if !silent {
						// Create error box for each error
						for _, err := range result.Errors {
							message := fmt.Sprintf("Unable to process spec '%s': %s", displayFileName, err.Error())
							style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
							messageStyle := lipgloss.NewStyle().Padding(1, 1)
							fmt.Println(style.Render(messageStyle.Render(message)))
						}
					}
					return NewInputError("linting failed due to %d issues", len(result.Errors))
				}

				resultSet = model.NewRuleResultSet(result.Results)
				resultSet.SortResultsByLineNumber()
			}

			// Apply change-based filtering if --changes or --original is specified
			var changeStats *utils.ChangeStats
			var filterStats *utils.ChangeFilterStats
			if changesFlag != "" || originalFlag != "" {
				var documentChanges *wcModel.DocumentChanges
				var changesErr error

				if originalFlag != "" && execution != nil {
					// Live-spec mode: use violation-set diffing for accurate filtering
					originalLint, lintErr := lintOriginalSpecForDiff(originalFlag, execution, executionOptions)
					if lintErr != nil {
						var fatal *ExitError
						if errors.As(lintErr, &fatal) {
							return lintErr
						}
						if !silent {
							message := fmt.Sprintf("Warning: Failed to lint original spec: %v. Proceeding without change filtering.", lintErr)
							style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
							messageStyle := lipgloss.NewStyle().Padding(1, 1)
							fmt.Println(style.Render(messageStyle.Render(message)))
						}
					} else {
						var originalResults []model.RuleFunctionResult
						if originalLint != nil {
							originalResults = originalLint.results
						}
						resultSet.Results, filterStats = utils.DiffViolationsMixedWithOriginBases(
							originalResults,
							resultSet.Results,
							originalFlag,
							displayFileName,
						)
						if originalLint != nil {
							originalLint.releaseOwnedResources()
						}
					}

					// Still load document changes for change stats and violation injection
					documentChanges, changesErr = generateOriginalDocumentChanges(originalFlag, specBytes, displayFileName)
					if changesErr != nil {
						if !silent {
							message := fmt.Sprintf("Warning: Failed to generate change report: %v. --warn-on-changes/--error-on-breaking will not take effect.", changesErr)
							style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
							messageStyle := lipgloss.NewStyle().Padding(1, 1)
							fmt.Println(style.Render(messageStyle.Render(message)))
						}
					} else if documentChanges != nil {
						changeStats = utils.ExtractChangeStats(documentChanges)
					}
				} else if originalFlag != "" {
					// Precompiled report mode: fall back to area-based filter
					documentChanges, changesErr = generateOriginalDocumentChanges(originalFlag, specBytes, displayFileName)
					if changesErr != nil {
						if !silent {
							message := fmt.Sprintf("Warning: Failed to load changes: %v. Proceeding without change filtering.", changesErr)
							style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
							messageStyle := lipgloss.NewStyle().Padding(1, 1)
							fmt.Println(style.Render(messageStyle.Render(message)))
						}
					} else if documentChanges != nil {
						changeStats = utils.ExtractChangeStats(documentChanges)
						changeFilter := utils.NewChangeFilter(documentChanges, drDocument)
						if changeFilter != nil {
							resultSet.Results, filterStats = changeFilter.FilterResultsWithStats(resultSet.Results)
						}
					}
				} else {
					documentChanges, changesErr = utils.LoadChangeReportFromFile(changesFlag)
					if changesErr != nil {
						if !silent {
							message := fmt.Sprintf("Warning: Failed to load changes: %v. Proceeding without change filtering.", changesErr)
							style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
							messageStyle := lipgloss.NewStyle().Padding(1, 1)
							fmt.Println(style.Render(messageStyle.Render(message)))
						}
					} else if documentChanges != nil {
						changeStats = utils.ExtractChangeStats(documentChanges)
						changeFilter := utils.NewChangeFilter(documentChanges, drDocument)
						if changeFilter != nil {
							resultSet.Results, filterStats = changeFilter.FilterResultsWithStats(resultSet.Results)
						}
					}
				}

				// Inject change violations if requested
				if documentChanges != nil && (warnOnChanges || errorOnBreaking) {
					changeViolations := generateFilteredChangeViolations(documentChanges, utils.ChangeViolationOptions{
						WarnOnChanges:   warnOnChanges,
						ErrorOnBreaking: errorOnBreaking,
					}, ignoredItems, buildIgnoreFilterOptions(specBytes, nil, lookupTimeoutFlag))
					for _, v := range changeViolations {
						if v != nil {
							resultSet.Results = append(resultSet.Results, v)
						}
					}
				}
			}

			if resultSet == nil || len(resultSet.Results) == 0 {
				if !silent {
					renderResultBox(0, 0, 0, 0, 0, false) // Perfect score
				}
				// If not in watch mode, exit early since there's nothing to show
				if !watchFlag {
					return nil
				}
				// In watch mode, continue to dashboard with empty results so user can
				// see violations appear as they edit the file (issue #797)
				resultSet = model.NewRuleResultSetPointer([]*model.RuleFunctionResult{})
			}

			if !silent {
				message := "launching interactive vacuum dashboard..."
				style := createResultBoxStyle(color.RGBBlue, color.RGBDarkBlue)
				messageStyle := lipgloss.NewStyle().Padding(1, 1)
				fmt.Println(style.Render(messageStyle.Render(message)))

				if watchFlag {
					watchMessage := fmt.Sprintf("watching for changes on file '%s'", displayFileName)
					fmt.Println(style.Render(messageStyle.Render(watchMessage)))
				}
			}

			// Load custom functions
			var customFuncs map[string]model.RuleFunction
			if functionsFlag != "" {
				customFuncs, err = LoadCustomFunctions(functionsFlag, silent, false)
				if err != nil && !silent {
					message := fmt.Sprintf("Failed to load custom functions: %v", err)
					style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
					messageStyle := lipgloss.NewStyle().Padding(1, 1)
					fmt.Println(style.Render(messageStyle.Render(message)))
				}
			}

			// Reuse the resolved paths when the dashboard reloads after a spec change.
			watchIgnoreFiles := make([]string, 0, len(ignoreFiles))
			if watchFlag {
				for _, path := range ignoreFiles {
					resolved, resolveErr := ResolveConfigPath(path)
					if resolveErr != nil {
						return resolveErr
					}
					watchIgnoreFiles = append(watchIgnoreFiles, resolved)
				}
			}
			watchConfig := &tui.WatchConfig{
				Enabled:                      watchFlag,
				BaseFlag:                     baseFlag,
				SkipCheckFlag:                skipCheckFlag,
				TimeoutFlag:                  timeoutFlag,
				HardModeFlag:                 hardModeFlag,
				RemoteFlag:                   remoteFlag,
				IgnoreFiles:                  watchIgnoreFiles,
				FunctionsFlag:                functionsFlag,
				RulesetFlag:                  rulesetFlag,
				CertFile:                     certFile,
				KeyFile:                      keyFile,
				CAFile:                       caFile,
				Insecure:                     insecure,
				IgnoreCircularArrayRef:       ignoreArrayCircleRef,
				IgnoreCircularPolymorphicRef: ignorePolymorphCircleRef,
				Silent:                       silent,
				CustomFunctions:              customFuncs,
				OriginalSpecPath:             originalFlag,
				ChangesReportPath:            changesFlag,
			}

			repairDisabled := ""
			if originalFlag != "" || changesFlag != "" {
				repairDisabled = "Open the full dashboard without --original or --changes to review fixes."
			}
			repairs := dashboardRepairConfig(displayFileName, execution, executionOptions, ignoredItems, repairDisabled)
			err = tui.ShowViolationTableView(resultSet.Results, displayFileName, specBytes, watchConfig, changeStats, filterStats, repairs)
			if err != nil {
				if !silent {
					message := fmt.Sprintf("Failed to show dashboard: %v", err)
					style := createResultBoxStyle(color.RGBRed, color.RGBDarkRed)
					messageStyle := lipgloss.NewStyle().Padding(1, 1)
					fmt.Println(style.Render(messageStyle.Render(message)))
				}
				return err
			}

			return nil
		},
	}

	// dashboard flags
	pathArrayFlag(cmd.Flags(), "ignore-file", "Path to ignore file (can be repeated)")
	cmd.Flags().Bool("ignore-array-circle-ref", false, "Ignore circular array references")
	cmd.Flags().Bool("ignore-polymorph-circle-ref", false, "Ignore circular polymorphic references")
	cmd.Flags().BoolP("watch", "W", false, "Watch for file changes and automatically re-lint")

	return cmd
}
