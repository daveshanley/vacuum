package model

import (
	"github.com/daveshanley/vacuum/model/reports"
	"github.com/pb33f/jsonpath/pkg/jsonpath"
	"github.com/pb33f/libopenapi/datamodel"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// RuleResultsForCategory boils down result statistics for a linting category
type RuleResultsForCategory struct {
	RuleResults []*RuleCategoryResult
	Category    *RuleCategory
}

// RuleCategoryResult contains metrics for a rule scored as part of a category.
type RuleCategoryResult struct {
	Rule      *Rule
	Results   []*RuleFunctionResult
	Seen      int
	Health    int
	Errors    int
	Warnings  int
	Info      int
	Hints     int
	Truncated bool
}

// Len returns the length of the results
func (rr *RuleResultsForCategory) Len() int { return len(rr.RuleResults) }

// Less determines which result has the lower severity (errors bubble to top)
func (rr *RuleResultsForCategory) Less(i, j int) bool {
	return rr.RuleResults[i].Rule.GetSeverityAsIntValue() < rr.RuleResults[j].Rule.GetSeverityAsIntValue()
}

// Swap will re-sort a result if it's in the wrong order.
func (rr *RuleResultsForCategory) Swap(i, j int) {
	rr.RuleResults[i], rr.RuleResults[j] = rr.RuleResults[j], rr.RuleResults[i]
}

// NewRuleResultSet will encapsulate a set of results into a set, that can then be queried.
// the function will create pointers to results, instead of copying them again.
func NewRuleResultSet(results []RuleFunctionResult) *RuleResultSet {
	// use pointers for speed down the road, we don't need to keep copying this data.
	var pointerResults []*RuleFunctionResult
	for _, res := range results {
		n := res
		pointerResults = append(pointerResults, &n)
	}

	rrs := &RuleResultSet{
		Results:     pointerResults,
		categoryMap: make(map[*RuleCategory][]*RuleFunctionResult),
	}
	rrs.ErrorCount = getCount(rrs, SeverityError)
	rrs.WarnCount = getCount(rrs, SeverityWarn)
	rrs.InfoCount = getCount(rrs, SeverityInfo)
	rrs.HintCount = getCount(rrs, SeverityHint)
	rrs.countsComputed = true
	return rrs
}

// AddFixedResults adds fixed results from execution result to the RuleResultSet
func (rr *RuleResultSet) AddFixedResults(fixedResults []RuleFunctionResult) {
	for i := range fixedResults {
		rr.FixedResults = append(rr.FixedResults, &fixedResults[i])
	}
}

// the function will create pointers to results, instead of copying them again.
func NewRuleResultSetPointer(results []*RuleFunctionResult) *RuleResultSet {
	// use pointers for speed down the road, we don't need to keep copying this data.
	var pointerResults []*RuleFunctionResult
	for _, res := range results {
		n := res
		pointerResults = append(pointerResults, n)

	}
	return &RuleResultSet{
		Results:     pointerResults,
		categoryMap: make(map[*RuleCategory][]*RuleFunctionResult),
	}
}

var paramRegex = regexp.MustCompile(`(\w+)\['([\w{}/:_-]+)'`)
var indexRegex = regexp.MustCompile(`(\w+)\[(\d+)]`)

// appendSpectralPathSegment appends one dot-separated JSONPath segment to path, splitting `name['key']` and `name[0]`
// into two segments, and `name['key']['key']` into one for the name and one for each bracket. Most segments have no
// bracket, so the regular expressions only run when they can match: paramRegex needs "['" and indexRegex needs '['
// followed by a digit.
func appendSpectralPathSegment(path []string, segment string) []string {
	bracket := strings.IndexByte(segment, '[')
	if bracket < 0 {
		return append(path, segment)
	}
	if name := segment[:bracket]; strings.Count(segment[bracket:], "[") > 1 && !strings.ContainsAny(name, `'"]`) {
		if keys := splitBrackets(segment[bracket:]); len(keys) > 1 {
			if name != "" && name != "$" {
				path = append(path, name)
			}
			return append(path, keys...)
		}
	}
	if strings.Contains(segment[bracket:], "['") {
		if p := paramRegex.FindStringSubmatch(segment); len(p) == 3 {
			return append(path, p[1], p[2])
		}
	}
	if hasIndexBracket(segment[bracket:]) {
		if i := indexRegex.FindStringSubmatch(segment); len(i) == 3 {
			return append(path, i[1], i[2])
		}
	}
	return append(path, segment)
}

// splitBrackets returns the key or index in each bracket of a run such as `['key'][0]`. Anything that is neither, such
// as a filter, ends the run and is returned whole so that no part of the path is lost.
func splitBrackets(run string) []string {
	var keys []string
	for strings.HasPrefix(run, "[") {
		key, rest, ok := cutBracket(run)
		if !ok {
			return append(keys, run)
		}
		keys = append(keys, key)
		run = rest
	}
	return keys
}

// cutBracket splits the quoted key or the index in the bracket that opens run from what follows that bracket.
func cutBracket(run string) (key, rest string, ok bool) {
	if len(run) < 3 {
		return "", "", false
	}
	quote := run[1]
	if quote != '\'' && quote != '"' {
		end := strings.IndexByte(run, ']')
		if end < 2 || strings.Trim(run[1:end], "0123456789") != "" {
			return "", "", false
		}
		return run[1:end], run[end+1:], true
	}
	for k := 2; k+1 < len(run); k++ {
		if run[k] == '\\' {
			k++
			continue
		}
		if run[k] == quote && run[k+1] == ']' {
			return unquotePathKey(run[1 : k+1]), run[k+2:], true
		}
	}
	return "", "", false
}

func unquotePathKey(quoted string) string {
	key := quoted[1 : len(quoted)-1]
	if !strings.Contains(key, `\`) {
		return key
	}
	if quoted[0] == '\'' {
		return strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(key)
	}
	if unquoted, err := strconv.Unquote(quoted); err == nil {
		return unquoted
	}
	return key
}

// hasIndexBracket reports whether s contains '[' followed by an ASCII digit.
func hasIndexBracket(s string) bool {
	for k := 0; k+1 < len(s); k++ {
		if s[k] == '[' && s[k+1] >= '0' && s[k+1] <= '9' {
			return true
		}
	}
	return false
}

// GenerateSpectralReport will return a Spectral compatible report structure, easily serializable
func (rr *RuleResultSet) GenerateSpectralReport(source string) []reports.SpectralReport {

	report := make([]reports.SpectralReport, 0, len(rr.Results))
	for _, result := range rr.Results {

		sev := 1
		switch result.Rule.Severity {
		case SeverityError:
			sev = 0
		case SeverityInfo:
			sev = 2
		case SeverityHint:
			sev = 3
		}

		sLine := 0
		sChar := 0
		eLine := 0
		eChar := 0
		if result.StartNode != nil {
			sLine = result.StartNode.Line
			sChar = result.StartNode.Column
		}
		if result.EndNode != nil {
			eLine = result.EndNode.Line
			eChar = result.EndNode.Column
		}
		if result.Origin != nil {
			sLine = result.Origin.Line
			sChar = result.Origin.Column
			eLine = result.Origin.Line
			eChar = result.Origin.Column
		}

		resultRange := reports.Range{
			Start: reports.RangeItem{
				Line: sLine,
				Char: sChar,
			},
			End: reports.RangeItem{
				Line: eLine,
				Char: eChar,
			},
		}
		var path []string
		if result.RangeIsZeroBased {
			resultRange = result.Range
		}
		if result.RangeIsZeroBased || result.KeyTarget {
			path = make([]string, 0)
			parsed, pathErr := jsonpath.NewPath(result.Path)
			if pathErr == nil && parsed.IsSingular() {
				segments, err := parsed.GetSegmentInfo()
				if err == nil {
					for _, segment := range segments {
						switch segment.Kind {
						case jsonpath.SegmentKindMemberName:
							path = append(path, segment.Key)
						case jsonpath.SegmentKindArrayIndex:
							path = append(path, strconv.FormatInt(segment.Index, 10))
						}
					}
				}
			} else if result.Path != "" && result.Path != "$" {
				path = append(path, result.Path)
			}

		} else {
			// check for double dots in the path, and collapse them.
			// https://github.com/daveshanley/vacuum/issues/583
			if strings.Contains(result.Path, "..") {
				result.Path = strings.ReplaceAll(result.Path, "..", ".")
			}
			pathArr := strings.Split(result.Path, ".")
			for _, pItem := range pathArr {
				if pItem != "$" {

					path = appendSpectralPathSegment(path, pItem)
				}
			}

		}

		resultSource := source
		if result.Origin != nil && result.Origin.AbsoluteLocation != "" {
			resultSource = result.Origin.AbsoluteLocation
		}

		report = append(report, reports.SpectralReport{
			Code:     result.Rule.Id,
			Path:     path,
			Message:  result.Message,
			Severity: sev,
			Range:    resultRange,
			Source:   resultSource,
		})
	}
	return report
}

// computeCountsIfNeeded computes all three severity counts in a single pass
// and sets countsComputed to true so subsequent calls return cached values.
func (rr *RuleResultSet) computeCountsIfNeeded() {
	if rr.countsComputed {
		return
	}
	rr.ErrorCount = getCount(rr, SeverityError)
	rr.WarnCount = getCount(rr, SeverityWarn)
	rr.InfoCount = getCount(rr, SeverityInfo)
	rr.HintCount = getCount(rr, SeverityHint)
	rr.countsComputed = true
}

// GetErrorCount will return the number of errors returned by the rule results.
func (rr *RuleResultSet) GetErrorCount() int {
	rr.computeCountsIfNeeded()
	return rr.ErrorCount
}

// GetHintCount will return the number of hints returned by the rule results.
func (rr *RuleResultSet) GetHintCount() int {
	rr.computeCountsIfNeeded()
	return rr.HintCount
}

func (rr *RuleResultSet) ResetCounts() {
	rr.ErrorCount = 0
	rr.WarnCount = 0
	rr.InfoCount = 0
	rr.HintCount = 0
	rr.countsComputed = false
}

// ResetCategoryCache clears the cached category results. This must be called after
// modifying Results to ensure GetResultsByRuleCategory returns fresh data.
func (rr *RuleResultSet) ResetCategoryCache() {
	rr.categoryMap = make(map[*RuleCategory][]*RuleFunctionResult)
}

// GetWarnCount will return the number of warnings returned by the rule results.
func (rr *RuleResultSet) GetWarnCount() int {
	rr.computeCountsIfNeeded()
	return rr.WarnCount
}

// GetInfoCount will return the number of info results returned by the rule results.
func (rr *RuleResultSet) GetInfoCount() int {
	rr.computeCountsIfNeeded()
	return rr.InfoCount
}

// GetResultsByRuleCategory will return results filtered by the supplied category
func (rr *RuleResultSet) GetResultsByRuleCategory(category string) []*RuleFunctionResult {

	// check for seen state.
	if RuleCategories[category] != nil && rr.categoryMap[RuleCategories[category]] != nil {
		return rr.categoryMap[RuleCategories[category]]
	}

	var results []*RuleFunctionResult
	for _, result := range rr.Results {
		if result.Rule != nil && result.Rule.RuleCategory != nil {

			// if the category is 'all' then, dump in the lot, regardless.
			if category == CategoryAll {
				results = append(results, result)
				continue
			}

			if result.Rule.RuleCategory.Id == category {
				results = append(results, result)
			}
		}
	}
	if RuleCategories[category] != nil && len(results) > 0 {
		rr.categoryMap[RuleCategories[category]] = results
	}
	return results
}

// GetErrorsByRuleCategory will return all results with an error level severity from rule category.
func (rr *RuleResultSet) GetErrorsByRuleCategory(category string) []*RuleFunctionResult {
	var filtered []*RuleFunctionResult
	allCats := rr.GetResultsByRuleCategory(category)
	for _, cat := range allCats {
		switch cat.Rule.Severity {
		case SeverityError:
			filtered = append(filtered, cat)
		}
	}
	return filtered
}

// GetWarningsByRuleCategory will return all results with a warning level severity from rule category.
func (rr *RuleResultSet) GetWarningsByRuleCategory(category string) []*RuleFunctionResult {
	var filtered []*RuleFunctionResult
	allCats := rr.GetResultsByRuleCategory(category)
	for _, cat := range allCats {
		switch cat.Rule.Severity {
		case SeverityWarn:
			filtered = append(filtered, cat)
		}
		// by default rules with no severity, are warnings.
		if cat.Rule.Severity == "" {
			filtered = append(filtered, cat)
		}
	}
	return filtered
}

// GetInfoByRuleCategory will return all results with an info level severity from rule category.
func (rr *RuleResultSet) GetInfoByRuleCategory(category string) []*RuleFunctionResult {
	var filtered []*RuleFunctionResult
	allCats := rr.GetResultsByRuleCategory(category)
	for _, cat := range allCats {
		switch cat.Rule.Severity {
		case SeverityInfo:
			filtered = append(filtered, cat)
		}
	}
	return filtered
}

// GetHintByRuleCategory will return all results with hint level severity from rule category.
func (rr *RuleResultSet) GetHintByRuleCategory(category string) []*RuleFunctionResult {
	var filtered []*RuleFunctionResult
	allCats := rr.GetResultsByRuleCategory(category)
	for _, cat := range allCats {
		switch cat.Rule.Severity {
		case SeverityHint:
			filtered = append(filtered, cat)
		}
	}
	return filtered
}

// GetRuleResultsForCategory will return all rules that returned results during linting, complete with pre
// compiled statistics for easy indexing.
func (rr *RuleResultSet) GetRuleResultsForCategory(category string) *RuleResultsForCategory {
	cat := RuleCategories[category]

	rrfc := RuleResultsForCategory{}
	catResults := rr.GetResultsByRuleCategory(category)
	if cat == nil {
		cat = ruleCategoryFromResults(category, catResults)
	}
	if cat == nil {
		return nil
	}
	rrfc.Category = cat

	seenRules := make(map[*Rule]bool)
	seenRuleMap := make(map[string]*RuleCategoryResult)

	for _, res := range catResults {
		var rcr *RuleCategoryResult
		if !seenRules[res.Rule] {
			rcr = &RuleCategoryResult{
				Rule: res.Rule,
			}
			rrfc.RuleResults = append(rrfc.RuleResults, rcr)
			seenRuleMap[res.Rule.Id] = rcr
			seenRules[res.Rule] = true
		} else {
			rcr = seenRuleMap[res.Rule.Id]
		}
		rcr.Results = append(rcr.Results, res)
		rcr.Seen = rcr.Seen + 1
	}
	return &rrfc
}

func ruleCategoryFromResults(category string, results []*RuleFunctionResult) *RuleCategory {
	var categories []*RuleCategory
	for _, result := range results {
		if result == nil || result.Rule == nil || result.Rule.RuleCategory == nil {
			continue
		}
		if result.Rule.RuleCategory.Id == category {
			categories = append(categories, result.Rule.RuleCategory)
		}
	}
	if len(categories) == 0 {
		return nil
	}
	sort.Slice(categories, func(i, j int) bool {
		return ruleCategoryMetadataKey(categories[i]) < ruleCategoryMetadataKey(categories[j])
	})
	return categories[0]
}

func ruleCategoryMetadataKey(category *RuleCategory) string {
	if category == nil {
		return ""
	}
	return category.Id + "\x00" + category.Name + "\x00" + category.Description
}

// GetResultsForCategoryWithLimit is identical to GetRuleResultsForCategory, except for the fact that there
// will be a limit on the number of results returned, defined by the limit arg. This is used by the HTML report
// to stop gigantic files from being created, iterating through all the results.
func (rr *RuleResultSet) GetResultsForCategoryWithLimit(category string, limit int) *RuleResultsForCategory {
	rrfc := rr.GetRuleResultsForCategory(category)
	if rrfc == nil {
		return nil
	}
	for x, catResult := range rrfc.RuleResults {
		if len(catResult.Results) > limit {
			rrfc.RuleResults[x].Results = rrfc.RuleResults[x].Results[:limit]
			rrfc.RuleResults[x].Truncated = true
		}
	}
	return rrfc
}

func getCount(rr *RuleResultSet, severity string) int {
	c := 0
	for _, res := range rr.Results {
		if res.Rule != nil {
			if res.Rule.Severity == severity {
				c++
			}
			// if there is no severity, mark it as a warning by default.
			if res.Rule.Severity == "" && severity == SeverityWarn {
				c++
			}
		}
	}
	return c
}

// CalculateCategoryHealth checks how many errors and warnings a category has generated and determine
// a value between 0 and 100, 0 being errors fired, 100 being no warnings and no errors.
func (rr *RuleResultSet) CalculateCategoryHealth(category string) int {

	errs := rr.GetErrorsByRuleCategory(category)
	warnings := rr.GetWarningsByRuleCategory(category)
	info := rr.GetInfoByRuleCategory(category)

	errorCount := len(errs)
	warningCount := len(warnings)
	infoCount := len(info)

	totalScore := 0.0
	totalScore += float64(errorCount) * 10.0
	totalScore += float64(warningCount) * 0.5
	totalScore += float64(infoCount) * 0.01

	health := 100.0
	if totalScore >= 100 {
		health = 0
	} else {
		health = health - math.RoundToEven(totalScore)
	}

	return int(health)
}

// PrepareForSerialization will create a new Range for start and end nodes as well as pre-render code.
// When saving a vacuum report, this will be required, so the report can be re-constructed later without
// the original spec being required.
func (rr *RuleResultSet) PrepareForSerialization(info *datamodel.SpecInfo) {

	var wg sync.WaitGroup
	if rr == nil || info == nil {
		return
	}
	wg.Add(len(rr.Results))

	data := strings.Split(string(*info.SpecBytes), "\n")

	var prep = func(result *RuleFunctionResult, wg *sync.WaitGroup, data []string) {

		var start, end reports.RangeItem

		if result.StartNode != nil {
			start = reports.RangeItem{
				Line: result.StartNode.Line,
				Char: result.StartNode.Column,
			}
		}
		if result.EndNode != nil {
			end = reports.RangeItem{
				Line: result.EndNode.Line,
				Char: result.EndNode.Column,
			}
		}

		result.Range = reports.Range{
			Start: start,
			End:   end,
		}
		if result.Rule != nil {
			result.RuleId = result.Rule.Id
			result.RuleSeverity = result.Rule.Severity
		}
		wg.Done()
	}

	for _, res := range rr.Results {
		go prep(res, &wg, data)
	}

	wg.Wait()
}

// SortResultsByLineNumber will re-order the results by line number. This is a destructive sort,
// Once the results are sorted, they are permanently sorted.
func (rr *RuleResultSet) SortResultsByLineNumber() []*RuleFunctionResult {
	sort.Sort(rr)
	return rr.Results
}

// Len returns the length of the results
func (rr *RuleResultSet) Len() int { return len(rr.Results) }

// Less determines which result has the lower line number
func (rr *RuleResultSet) Less(i, j int) bool {
	if rr.Results[i].StartNode != nil && rr.Results[j].StartNode != nil {
		if rr.Results[i].StartNode.Line < rr.Results[j].StartNode.Line {
			return true
		}
		if rr.Results[i].StartNode.Line > rr.Results[j].StartNode.Line {
			return false
		}
		return rr.Results[i].RuleId < rr.Results[j].RuleId
	}
	return false
}

// Swap will re-sort a result if it's in the wrong order.
func (rr *RuleResultSet) Swap(i, j int) { rr.Results[i], rr.Results[j] = rr.Results[j], rr.Results[i] }
