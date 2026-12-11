package cmd

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/motor"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

func TestGetSpectralReportCommand(t *testing.T) {
	cmd := GetSpectralReportCommand()
	b := bytes.NewBufferString("")
	reportFile := filepath.Join(t.TempDir(), "spectral-report.json")
	cmd.SetOut(b)
	cmd.SetArgs([]string{
		"--no-style",
		"../model/test_files/petstorev3.json",
		reportFile,
	})
	cmdErr := cmd.Execute()
	outBytes, err := io.ReadAll(b)

	assert.NoError(t, cmdErr)
	assert.NoError(t, err)
	assert.NotNil(t, outBytes)
	requireSingleGeneratedFile(t, reportFile)
}

func TestGetSpectralReportCommand_CustomName(t *testing.T) {
	cmd := GetSpectralReportCommand()
	b := bytes.NewBufferString("")
	reportFile := filepath.Join(t.TempDir(), "blue-shoes.json")
	cmd.SetOut(b)
	cmd.SetArgs([]string{
		"--no-style",
		"../model/test_files/petstorev3.json",
		reportFile,
	})
	cmdErr := cmd.Execute()
	outBytes, err := io.ReadAll(b)

	assert.NoError(t, cmdErr)
	assert.NoError(t, err)
	assert.NotNil(t, outBytes)
	requireSingleGeneratedFile(t, reportFile)
}

func TestGetSpectralReportCommand_StdInOut(t *testing.T) {
	cmd := GetSpectralReportCommand()
	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{"-i", "-o"})
	cmd.SetIn(strings.NewReader("openapi: 3.1.0"))
	cmdErr := cmd.Execute()
	outBytes, err := io.ReadAll(b)

	assert.NoError(t, cmdErr)
	assert.NoError(t, err)
	assert.NotNil(t, outBytes)
}

func TestGetSpectralReportCommand_StdInOutNoPretty(t *testing.T) {
	cmd := GetSpectralReportCommand()
	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{"-i", "-o", "-n"})
	cmd.SetIn(strings.NewReader("openapi: 3.1.0"))
	cmdErr := cmd.Execute()
	outBytes, err := io.ReadAll(b)

	assert.NoError(t, cmdErr)
	assert.NoError(t, err)
	assert.NotNil(t, outBytes)
}

func TestGetSpectralReportCommand_CustomRuleset(t *testing.T) {
	cmd := GetSpectralReportCommand()
	// global flag exists on root only.
	cmd.PersistentFlags().StringP("ruleset", "r", "", "")

	b := bytes.NewBufferString("")
	reportFile := filepath.Join(t.TempDir(), "blue-shoes.json")
	cmd.SetOut(b)
	cmd.SetArgs([]string{
		"--no-style",
		"-r",
		"../rulesets/examples/norules-ruleset.yaml",
		"../model/test_files/petstorev3.json",
		reportFile,
	})
	cmdErr := cmd.Execute()
	outBytes, err := io.ReadAll(b)

	assert.NoError(t, cmdErr)
	assert.NoError(t, err)
	assert.NotNil(t, outBytes)
	requireSingleGeneratedFile(t, reportFile)
}

func TestGetSpectralReportCommand_BadRuleset(t *testing.T) {
	cmd := GetSpectralReportCommand()
	// global flag exists on root only.
	cmd.PersistentFlags().StringP("ruleset", "r", "", "")

	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	reportFile := filepath.Join(t.TempDir(), "bad-ruleset.json")
	cmd.SetArgs([]string{
		"-r",
		"I do not exist",
		"../model/test_files/petstorev3.json",
		reportFile,
	})
	cmdErr := cmd.Execute()
	assert.Error(t, cmdErr)
}

func TestGetSpectralReportCommand_BadWrite(t *testing.T) {
	cmd := GetSpectralReportCommand()
	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{
		"../model/test_files/petstorev3.json",
		"/cant-write-here/ok/no.json",
	})
	cmdErr := cmd.Execute()
	assert.Error(t, cmdErr)
}

func TestGetSpectralReportCommand_WrongFile(t *testing.T) {
	cmd := GetSpectralReportCommand()
	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{
		"../rulesets/examples/all-ruleset.yaml",
	})
	cmdErr := cmd.Execute()
	require.Error(t, cmdErr)
	var exitErr *ExitError
	require.ErrorAs(t, cmdErr, &exitErr)
	assert.Equal(t, ExitCodeInputError, exitErr.Code)
}

func TestGetSpectralReportCommand_BadRuleset_WrongFile(t *testing.T) {
	cmd := GetSpectralReportCommand()
	// global flag exists on root only.
	cmd.PersistentFlags().StringP("ruleset", "r", "", "")

	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	reportFile := filepath.Join(t.TempDir(), "wrong-ruleset.json")
	cmd.SetArgs([]string{
		"-r",
		"../model/test_files/petstorev3.json",
		"../model/test_files/petstorev3.json",
		reportFile,
	})
	cmdErr := cmd.Execute()
	assert.Error(t, cmdErr)
}

func TestGetSpectralReportCommand_BadInput(t *testing.T) {
	cmd := GetSpectralReportCommand()
	// global flag exists on root only.
	cmd.PersistentFlags().StringP("ruleset", "r", "", "")

	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{
		"I do not exist",
	})
	cmdErr := cmd.Execute()
	assert.Error(t, cmdErr)
}

func TestGetSpectralReportCommand_NoArgs(t *testing.T) {
	cmd := GetSpectralReportCommand()
	// global flag exists on root only.
	cmd.PersistentFlags().StringP("ruleset", "r", "", "")

	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{})
	cmdErr := cmd.Execute()
	assert.Error(t, cmdErr)
}

func TestWriteExecutionErrors_NamesTimedOutRule(t *testing.T) {
	var stderr bytes.Buffer
	writeExecutionErrors(&stderr, "api.yaml", []error{
		&motor.RuleTimeoutError{RuleId: "camel-case-properties", Timeout: time.Second},
		nil,
		errors.New("lookup failed"),
	})

	assert.Equal(t,
		"Warning: api.yaml: rule camel-case-properties timed out after 1s; increase --timeout to allow more time\n"+
			"Warning: api.yaml: lookup failed\n",
		stderr.String())
}

func TestWriteExecutionErrors_NoErrorsWritesNothing(t *testing.T) {
	var stderr bytes.Buffer
	writeExecutionErrors(&stderr, "api.yaml", nil)
	assert.Empty(t, stderr.String())
}

func TestGetSpectralReportCommand_StdOutCleanRunHasNoWarnings(t *testing.T) {
	cmd := GetSpectralReportCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"-o", "../model/test_files/burgershop.openapi.yaml"})

	require.NoError(t, cmd.Execute())
	assert.Empty(t, stderr.String())
}
