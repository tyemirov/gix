package syncflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/audit"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/githubcli"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/llmclient"
	"github.com/tyemirov/gix/internal/repos/prompt"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/utils/llm"
)

const openFeatureFooPullRequestJSON = `[{"number":7,"url":"https://github.com/owner/project/pull/7","title":"Feature","headRefName":"feature/foo","baseRefName":"master"}]`
const mergedFeatureFooPullRequestJSON = `[{"number":7,"title":"Merged","headRefName":"feature/foo","headRefOid":"` + strictSyncGitTestCommit + `","baseRefName":"master"}]`

func onlyGitHubCommand(t *testing.T, commands []execshell.CommandDetails, action string) execshell.CommandDetails {
	t.Helper()
	var matches []execshell.CommandDetails
	for _, command := range commands {
		if strings.HasPrefix(strings.Join(command.Arguments, " "), action+" ") {
			matches = append(matches, command)
		}
	}
	require.Len(t, matches, 1, "expected one %s operation", action)
	return matches[0]
}

type recordingReporter struct {
	events []shared.Event
}

func (reporter *recordingReporter) Report(event shared.Event) {
	reporter.events = append(reporter.events, event)
}

func (reporter *recordingReporter) Summary() string {
	return ""
}

func (reporter *recordingReporter) SummaryData() shared.SummaryData {
	return shared.SummaryData{}
}

func (reporter *recordingReporter) PrintSummary() {
}

func (reporter *recordingReporter) RecordEvent(string, shared.EventLevel) {
}

func (reporter *recordingReporter) RecordOperationDuration(string, time.Duration) {
}

func (reporter *recordingReporter) RecordStageDuration(string, time.Duration) {
}

type branchCaptureExecutor struct {
	commands []execshell.CommandDetails
}

func (executor *branchCaptureExecutor) ExecuteGit(_ context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, details)
	if len(details.Arguments) == 0 {
		return execshell.ExecutionResult{}, nil
	}
	switch details.Arguments[0] {
	case "symbolic-ref":
		return execshell.ExecutionResult{StandardOutput: "main\n"}, nil
	case "remote":
		return execshell.ExecutionResult{StandardOutput: "origin\n"}, nil
	case "rev-parse":
		if len(details.Arguments) > 2 && details.Arguments[1] == "--abbrev-ref" && details.Arguments[2] == "HEAD" {
			return execshell.ExecutionResult{StandardOutput: "main\n"}, nil
		}
		if len(details.Arguments) > 1 && details.Arguments[1] == "HEAD" {
			return execshell.ExecutionResult{StandardOutput: "abcd1234\n"}, nil
		}
	}
	return execshell.ExecutionResult{}, nil
}

func (executor *branchCaptureExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

type statefulBranchCaptureExecutor struct {
	commands      []execshell.CommandDetails
	currentBranch string
}

func (executor *statefulBranchCaptureExecutor) ExecuteGit(_ context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, details)
	if len(details.Arguments) == 0 {
		return execshell.ExecutionResult{}, nil
	}
	switch details.Arguments[0] {
	case "status":
		return execshell.ExecutionResult{}, nil
	case "symbolic-ref":
		return execshell.ExecutionResult{StandardOutput: executor.currentBranch + "\n"}, nil
	case "remote":
		return execshell.ExecutionResult{StandardOutput: "origin\n"}, nil
	case "rev-parse":
		if len(details.Arguments) > 2 && details.Arguments[1] == "--abbrev-ref" && details.Arguments[2] == "HEAD" {
			return execshell.ExecutionResult{StandardOutput: executor.currentBranch + "\n"}, nil
		}
	case "switch":
		if len(details.Arguments) > 1 {
			executor.currentBranch = details.Arguments[1]
		}
		return execshell.ExecutionResult{}, nil
	}
	return execshell.ExecutionResult{}, nil
}

func (executor *statefulBranchCaptureExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

type strictSyncGitExecutor struct {
	commands          []execshell.CommandDetails
	statusOutput      string
	diffStatOutput    string
	diffOutput        string
	revListOutput     string
	revListOutputs    map[string]string
	referenceCommits  map[string]string
	missingReferences map[string]bool
	commandErrors     map[string]error
	mergeError        error
	unmergedPaths     string
	conflictStages    map[string]string
	showOutputs       map[string]string
	conflictsResolved bool
	mergeAttempted    bool
	configValues      map[string]string
	remoteURL         string
	blockedBranch     string
	blockedWorktree   string
	worktreeRemoved   bool
	currentBranch     string
	stashCommits      []string
	pushOutput        string
	commonDirectory   string
	stagedPaths       []string
}

const (
	strictSyncTestDefaultBranch  = "master"
	strictSyncGitAbbrevRefFlag   = "--abbrev-ref"
	strictSyncGitHeadReference   = "HEAD"
	strictSyncGitTestCommit      = "0123456789abcdef0123456789abcdef01234567"
	strictSyncTestPullRequestURL = "https://github.com/owner/project/pull/10"
)

func (executor *strictSyncGitExecutor) ExecuteGit(_ context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, details)
	if len(details.Arguments) == 0 {
		return execshell.ExecutionResult{}, nil
	}
	if executor.commandErrors != nil {
		if commandErr, exists := executor.commandErrors[strings.Join(details.Arguments, " ")]; exists {
			return execshell.ExecutionResult{}, commandErr
		}
	}
	switch details.Arguments[0] {
	case "symbolic-ref":
		currentBranch := executor.currentBranch
		if currentBranch == "" {
			currentBranch = strictSyncTestDefaultBranch
		}
		return execshell.ExecutionResult{StandardOutput: currentBranch + "\n"}, nil
	case "remote":
		if executor.remoteURL != "" {
			return execshell.ExecutionResult{StandardOutput: executor.remoteURL + "\n"}, nil
		}
		return execshell.ExecutionResult{StandardOutput: "https://github.com/owner/project.git\n"}, nil
	case gitLSRemoteSubcommandConstant:
		if !commandHasArgument(details.Arguments, "--symref") {
			return execshell.ExecutionResult{}, nil
		}
		return execshell.ExecutionResult{StandardOutput: fmt.Sprintf("ref: refs/heads/%s\tHEAD\n%s\tHEAD\n", strictSyncTestDefaultBranch, strictSyncGitTestCommit)}, nil
	case "config":
		reviewBaseKeyIndex := -1
		for argumentIndex, argument := range details.Arguments {
			if strings.HasSuffix(argument, ".gix-review-base") {
				reviewBaseKeyIndex = argumentIndex
				break
			}
		}
		if reviewBaseKeyIndex < 0 {
			return execshell.ExecutionResult{}, nil
		}
		if commandHasArgument(details.Arguments, "--get") {
			configValue, exists := executor.configValues[details.Arguments[reviewBaseKeyIndex]]
			if !exists {
				return execshell.ExecutionResult{}, commandFailedErrorWithExitCode("", 1)
			}
			return execshell.ExecutionResult{StandardOutput: configValue + "\n"}, nil
		}
		if commandHasArgument(details.Arguments, "--unset-all") {
			delete(executor.configValues, details.Arguments[reviewBaseKeyIndex])
			return execshell.ExecutionResult{}, nil
		}
		if reviewBaseKeyIndex+1 < len(details.Arguments) {
			if executor.configValues == nil {
				executor.configValues = map[string]string{}
			}
			executor.configValues[details.Arguments[reviewBaseKeyIndex]] = details.Arguments[reviewBaseKeyIndex+1]
		}
		return execshell.ExecutionResult{}, nil
	case "status":
		if details.WorkingDirectory == executor.blockedWorktree && commandHasArgument(details.Arguments, gitPorcelainBranchFlagConstant) {
			return execshell.ExecutionResult{StandardOutput: fmt.Sprintf("## %s...origin/%s\n M README.md\n", executor.blockedBranch, executor.blockedBranch)}, nil
		}
		if details.WorkingDirectory == executor.blockedWorktree {
			return execshell.ExecutionResult{StandardOutput: testStatusCommandOutput(details.Arguments, "M  README.md\n")}, nil
		}
		return execshell.ExecutionResult{StandardOutput: testStatusCommandOutput(details.Arguments, executor.statusOutput)}, nil
	case gitHashObjectSubcommand:
		var blobs strings.Builder
		for range strings.Fields(string(details.StandardInput)) {
			blobs.WriteString(strictSyncGitTestCommit + "\n")
		}
		return execshell.ExecutionResult{StandardOutput: blobs.String()}, nil
	case "ls-files":
		if commandHasArgument(details.Arguments, gitLsFilesUnmergedFlagConstant) {
			path := details.Arguments[len(details.Arguments)-1]
			return execshell.ExecutionResult{StandardOutput: executor.conflictStages[path]}, nil
		}
		if commandHasArgument(details.Arguments, gitLsFilesStageFlagConstant) {
			return execshell.ExecutionResult{StandardOutput: strictSyncTestIndexOutput(executor.stagedPaths)}, nil
		}
	case "diff":
		if commandHasArgument(details.Arguments, gitDiffNameOnlyFlagConstant) && commandHasArgument(details.Arguments, gitDiffFilterUnmergedFlagConstant) {
			if executor.conflictsResolved || !executor.mergeAttempted {
				return execshell.ExecutionResult{}, nil
			}
			output := executor.unmergedPaths
			if commandHasArgument(details.Arguments, gitNullOutputFlagConstant) {
				output = strings.ReplaceAll(output, "\n", "\x00")
			}
			return execshell.ExecutionResult{StandardOutput: output}, nil
		}
		if commandHasArgument(details.Arguments, gitDiffCachedFlagConstant) &&
			commandHasArgument(details.Arguments, gitDiffNameOnlyFlagConstant) &&
			commandHasArgument(details.Arguments, gitNullOutputFlagConstant) {
			return execshell.ExecutionResult{StandardOutput: strictSyncTestStagedPathOutput(details.Arguments, executor.stagedPaths)}, nil
		}
		if commandHasArgument(details.Arguments, "--stat") {
			output := executor.diffStatOutput
			if output == "" {
				output = " README.md | 1 +\n"
			}
			return execshell.ExecutionResult{StandardOutput: output}, nil
		}
		output := executor.diffOutput
		if output == "" {
			output = "diff --git a/README.md b/README.md\n+sync work\n"
		}
		return execshell.ExecutionResult{StandardOutput: output}, nil
	case "rev-parse":
		if len(details.Arguments) > 1 && details.Arguments[1] == gitCommonDirectoryFlagConstant {
			if executor.commonDirectory == "" {
				executor.commonDirectory = filepath.Join(details.WorkingDirectory, ".git")
			}
			return execshell.ExecutionResult{StandardOutput: executor.commonDirectory + "\n"}, nil
		}
		if len(details.Arguments) > 2 && details.Arguments[1] == strictSyncGitAbbrevRefFlag && details.Arguments[2] == strictSyncGitHeadReference {
			currentBranch := executor.currentBranch
			if currentBranch == "" {
				currentBranch = strictSyncTestDefaultBranch
			}
			return execshell.ExecutionResult{StandardOutput: currentBranch + "\n"}, nil
		}
		if len(details.Arguments) > 2 && details.Arguments[1] == gitPathFlagConstant {
			return execshell.ExecutionResult{StandardOutput: filepath.Join(details.WorkingDirectory, ".git", details.Arguments[2]) + "\n"}, nil
		}
		if strings.Join(details.Arguments, " ") == "rev-parse --verify refs/stash" {
			if len(executor.stashCommits) == 0 {
				return execshell.ExecutionResult{}, commandFailedErrorWithExitCode("", 1)
			}
			return execshell.ExecutionResult{StandardOutput: executor.stashCommits[0] + "\n"}, nil
		}
		if strings.Join(details.Arguments, " ") == "rev-parse --verify HEAD" {
			return execshell.ExecutionResult{StandardOutput: strictSyncGitTestCommit + "\n"}, nil
		}
		if len(details.Arguments) > 2 && details.Arguments[1] == "--verify" {
			reference := details.Arguments[2]
			if executor.missingReferences[reference] {
				return execshell.ExecutionResult{}, commandFailedError("fatal: Needed a single revision")
			}
			commitID := executor.referenceCommits[reference]
			if commitID == "" {
				commitID = strictSyncGitTestCommit
			}
			return execshell.ExecutionResult{StandardOutput: commitID + "\n"}, nil
		}
	case "rev-list":
		output := executor.revListOutputs[strings.Join(details.Arguments, " ")]
		if output == "" {
			output = executor.revListOutput
		}
		if output == "" {
			output = "0\n"
		}
		return execshell.ExecutionResult{StandardOutput: output}, nil
	case "for-each-ref":
		currentBranch := executor.currentBranch
		if currentBranch == "" {
			currentBranch = strictSyncTestDefaultBranch
		}
		return execshell.ExecutionResult{StandardOutput: fmt.Sprintf("refs/heads/%s %s\n", currentBranch, strictSyncGitTestCommit)}, nil
	case "push":
		output := executor.pushOutput
		if output == "" {
			output = " \trefs/heads/feature/foo:refs/heads/feature/foo\t0000000..1111111\n"
		}
		return execshell.ExecutionResult{StandardOutput: output}, nil
	case "merge":
		executor.mergeAttempted = true
		if executor.mergeError != nil {
			return execshell.ExecutionResult{}, executor.mergeError
		}
	case "show":
		if commandHasArgument(details.Arguments, "--format=%P") {
			return execshell.ExecutionResult{StandardOutput: strictSyncGitTestCommit + " " + strictSyncGitTestCommit + "\n"}, nil
		}
		return execshell.ExecutionResult{StandardOutput: executor.showOutputs[strings.Join(details.Arguments[1:], " ")]}, nil
	case "add":
		executor.stagedPaths = strictSyncTestAddedPaths(details.Arguments, executor.statusOutput)
		if len(details.Arguments) > 2 && details.Arguments[1] == gitPathspecSeparatorConstant {
			executor.conflictsResolved = true
		}
	case "commit":
		executor.stagedPaths = nil
	case "reset":
		executor.stagedPaths = nil
	case "rm":
		if commandHasArgument(details.Arguments, gitPathspecSeparatorConstant) {
			executor.conflictsResolved = true
			_ = os.Remove(filepath.Join(details.WorkingDirectory, details.Arguments[len(details.Arguments)-1]))
		}
	case "switch":
		if len(details.Arguments) > 2 && details.Arguments[1] == gitSwitchNoGuessFlagConstant && details.Arguments[2] == executor.blockedBranch && !executor.worktreeRemoved {
			return execshell.ExecutionResult{}, commandFailedError(fmt.Sprintf("fatal: %q is already used by worktree at %q", executor.blockedBranch, executor.blockedWorktree))
		}
		if len(details.Arguments) > 2 && details.Arguments[1] == gitCreateBranchFlagConstant {
			executor.currentBranch = details.Arguments[2]
			if executor.missingReferences != nil {
				delete(executor.missingReferences, "refs/heads/"+details.Arguments[2])
			}
		}
	case "worktree":
		if len(details.Arguments) > 2 && details.Arguments[1] == gitWorktreeListSubcommandConstant {
			currentBranch := executor.currentBranch
			if currentBranch == "" {
				currentBranch = strictSyncTestDefaultBranch
			}
			output := fmt.Sprintf("worktree %s\nHEAD %s\nbranch refs/heads/%s\n", details.WorkingDirectory, strictSyncGitTestCommit, currentBranch)
			if executor.blockedWorktree != "" {
				output += fmt.Sprintf("\nworktree %s\nHEAD %s\nbranch refs/heads/%s\n", executor.blockedWorktree, strictSyncGitTestCommit, executor.blockedBranch)
			}
			return execshell.ExecutionResult{StandardOutput: strings.ReplaceAll(output, "\n", "\x00")}, nil
		}
		if len(details.Arguments) > 2 && details.Arguments[1] == gitWorktreeRemoveSubcommandConstant {
			executor.worktreeRemoved = true
		}
	case "stash":
		if len(details.Arguments) > 1 && details.Arguments[1] == gitStashPushSubcommandConstant {
			stashCommit := fmt.Sprintf("%040x", len(executor.stashCommits)+1)
			executor.stashCommits = append([]string{stashCommit}, executor.stashCommits...)
			return execshell.ExecutionResult{}, nil
		}
		if len(details.Arguments) > 1 && details.Arguments[1] == gitStashListSubcommandConstant {
			return execshell.ExecutionResult{StandardOutput: strings.Join(executor.stashCommits, "\n") + "\n"}, nil
		}
		if len(details.Arguments) > 2 && details.Arguments[1] == gitStashDropSubcommandConstant {
			var stashIndex int
			if _, scanErr := fmt.Sscanf(details.Arguments[2], "stash@{%d}", &stashIndex); scanErr == nil && stashIndex >= 0 && stashIndex < len(executor.stashCommits) {
				executor.stashCommits = append(executor.stashCommits[:stashIndex], executor.stashCommits[stashIndex+1:]...)
			}
			return execshell.ExecutionResult{}, nil
		}
	}
	return execshell.ExecutionResult{}, nil
}

func strictSyncTestAddedPaths(arguments []string, statusOutput string) []string {
	for argumentIndex := range arguments {
		if arguments[argumentIndex] != gitPathspecSeparatorConstant {
			continue
		}
		return append([]string(nil), arguments[argumentIndex+1:]...)
	}
	paths := make([]string, 0)
	for _, statusEntry := range strings.Split(strings.TrimSpace(statusOutput), "\n") {
		paths = append(paths, syncStatusEntryPaths(statusEntry)...)
	}
	return paths
}

func strictSyncTestStagedPathOutput(arguments []string, stagedPaths []string) string {
	pathspecs := []string(nil)
	for argumentIndex := range arguments {
		if arguments[argumentIndex] != gitPathspecSeparatorConstant {
			continue
		}
		pathspecs = arguments[argumentIndex+1:]
		break
	}
	selectedPaths := make([]string, 0, len(stagedPaths))
	for pathIndex := range stagedPaths {
		if len(pathspecs) == 0 || strictSyncTestPathMatchesAnyPathspec(stagedPaths[pathIndex], pathspecs) {
			selectedPaths = append(selectedPaths, stagedPaths[pathIndex])
		}
	}
	if len(selectedPaths) == 0 {
		return ""
	}
	return strings.Join(selectedPaths, "\x00") + "\x00"
}

func strictSyncTestPathMatchesAnyPathspec(path string, pathspecs []string) bool {
	normalizedPath := strings.TrimSuffix(filepath.ToSlash(path), "/")
	for pathspecIndex := range pathspecs {
		normalizedPathspec := strings.TrimSuffix(filepath.ToSlash(pathspecs[pathspecIndex]), "/")
		if normalizedPath == normalizedPathspec || strings.HasPrefix(normalizedPath, normalizedPathspec+"/") {
			return true
		}
	}
	return false
}

func strictSyncTestIndexOutput(stagedPaths []string) string {
	if len(stagedPaths) == 0 {
		return ""
	}
	records := make([]string, 0, len(stagedPaths))
	for pathIndex := range stagedPaths {
		records = append(records, fmt.Sprintf("100644 %s 0\t%s", strictSyncGitTestCommit, stagedPaths[pathIndex]))
	}
	return strings.Join(records, "\x00") + "\x00"
}

func testStatusCommandOutput(arguments []string, output string) string {
	if !commandHasArgument(arguments, "-z") || output == "" {
		return output
	}
	trimmedOutput := strings.TrimSuffix(output, "\n")
	return strings.ReplaceAll(trimmedOutput, "\n", "\x00") + "\x00"
}

func (executor *strictSyncGitExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func (executor *strictSyncGitExecutor) prepareStrictSyncDirtyCluster(ctx context.Context, repositoryPath string, cluster syncCommitCluster) (strictSyncDirtyClusterCheckpoint, bool, error) {
	if err := stageStrictSyncDirtyCluster(ctx, executor, repositoryPath, cluster); err != nil {
		return strictSyncDirtyClusterCheckpoint{}, false, err
	}
	checkpoint, err := captureStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath)
	return checkpoint, true, err
}

func (executor *strictSyncGitExecutor) commitStrictSyncDirtyCluster(ctx context.Context, repositoryPath string, clusterRoot string, message string, expected strictSyncDirtyClusterCheckpoint) error {
	if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, clusterRoot, expected); ownershipErr != nil {
		return ownershipErr
	}
	return executeGit(ctx, executor, repositoryPath, []string{gitCommitSubcommandConstant, gitCommitMessageFlagConstant, message})
}

type strictSyncGitHubExecutor struct {
	snapshotCommands   []execshell.CommandDetails
	protectionCommands []execshell.CommandDetails
	output             string
	outputs            []string
	commands           []execshell.CommandDetails
}

func (executor *strictSyncGitHubExecutor) ExecuteGit(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func (executor *strictSyncGitHubExecutor) ExecuteGitHubCLI(_ context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if len(details.Arguments) > 1 && details.Arguments[0] == "api" && strings.Contains(details.Arguments[1], "/branches/") {
		executor.protectionCommands = append(executor.protectionCommands, details)
		return execshell.ExecutionResult{StandardOutput: `{"protected":false}`}, nil
	}
	if commandHasArgument(details.Arguments, "list") && !commandHasArgument(details.Arguments, "--head") {
		executor.snapshotCommands = append(executor.snapshotCommands, details)
		return execshell.ExecutionResult{StandardOutput: "[]"}, nil
	}
	executor.commands = append(executor.commands, details)
	outputIndex := len(executor.commands) - 1
	if outputIndex < len(executor.outputs) {
		return execshell.ExecutionResult{StandardOutput: executor.outputs[outputIndex]}, nil
	}
	if len(details.Arguments) > 1 && details.Arguments[0] == "pr" && details.Arguments[1] == "create" {
		return execshell.ExecutionResult{StandardOutput: strictSyncTestPullRequestURL + "\n"}, nil
	}
	if executor.output == "" && commandHasArgument(details.Arguments, "list") {
		return execshell.ExecutionResult{StandardOutput: "[]"}, nil
	}
	return execshell.ExecutionResult{StandardOutput: executor.output}, nil
}

type strictSyncPrompter struct {
	result  shared.ConfirmationResult
	err     error
	prompts []string
}

func (prompter *strictSyncPrompter) Confirm(prompt string) (shared.ConfirmationResult, error) {
	prompter.prompts = append(prompter.prompts, prompt)
	if prompter.err != nil {
		return shared.ConfirmationResult{}, prompter.err
	}
	return prompter.result, nil
}

type strictSyncChatClient struct {
	response  string
	responses []string
	requests  []llm.ChatRequest
}

func (client *strictSyncChatClient) Chat(_ context.Context, request llm.ChatRequest) (string, error) {
	client.requests = append(client.requests, request)
	responseIndex := len(client.requests) - 1
	if responseIndex < len(client.responses) {
		return client.responses[responseIndex], nil
	}
	if client.response == "" {
		return "feat: sync dirty work", nil
	}
	return client.response, nil
}

func TestHandleBranchSwitchActionUsesRepositoryDefault(t *testing.T) {
	executor := &stubGitExecutor{
		responses: []stubGitResponse{
			{result: execShellOutput("origin\n")},
		},
	}
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor: executor,
		Logger:      zap.NewNop(),
		Output:      io.Discard,
		Errors:      io.Discard,
		Reporter:    reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			RemoteDefaultBranch: "main",
		},
	}

	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.GreaterOrEqual(t, len(executor.recorded), 3)
	require.Equal(t, []string{"switch", "main"}, executor.recorded[2].Arguments)
	require.Len(t, reporter.events, 1)
	require.Equal(t, branchResolutionSourceRemoteDefault, reporter.events[0].Details["source"])
}

func TestHandleBranchSyncActionRejectsObsoleteBaseBranchOption(t *testing.T) {
	executor := &stubGitExecutor{}
	environment := &workflow.Environment{GitExecutor: executor}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	executionErr := handleBranchSyncAction(context.Background(), environment, repository, map[string]any{
		taskOptionBranchName:         "feature/review",
		taskOptionObsoleteBaseBranch: "develop",
	})

	require.EqualError(t, executionErr, `branch.sync option "base_branch" is obsolete; remove it`)
	require.Empty(t, executor.recorded)
}

func TestHandleBranchSwitchActionUsesConfiguredFallback(t *testing.T) {
	executor := &stubGitExecutor{
		responses: []stubGitResponse{
			{result: execShellOutput("origin\n")},
		},
	}
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor: executor,
		Logger:      zap.NewNop(),
		Output:      io.Discard,
		Errors:      io.Discard,
		Reporter:    reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			RemoteDefaultBranch: "",
		},
	}

	parameters := map[string]any{
		taskOptionBranchRemote:            shared.OriginRemoteNameConstant,
		taskOptionConfiguredDefaultBranch: "develop",
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.GreaterOrEqual(t, len(executor.recorded), 3)
	require.Equal(t, []string{"switch", "develop"}, executor.recorded[2].Arguments)
	require.Len(t, reporter.events, 1)
	require.Equal(t, branchResolutionSourceConfigured, reporter.events[0].Details["source"])
}

func TestHandleBranchSwitchActionErrorsWhenBranchCannotBeResolved(t *testing.T) {
	executor := &stubGitExecutor{
		responses: []stubGitResponse{
			{result: execShellOutput("origin\n")},
		},
	}
	environment := &workflow.Environment{
		GitExecutor: executor,
		Logger:      zap.NewNop(),
		Output:      io.Discard,
		Errors:      io.Discard,
	}
	repository := &workflow.RepositoryState{
		Path:       "/tmp/project",
		Inspection: audit.RepositoryInspection{},
	}

	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
	}

	require.Error(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
}

func execShellOutput(output string) execshell.ExecutionResult {
	return execshell.ExecutionResult{StandardOutput: output}
}

func TestResolveStrictSyncRemoteDefaultBranch(t *testing.T) {
	testCases := []struct {
		name          string
		response      stubGitResponse
		expected      string
		expectedError string
	}{
		{
			name:     "symbolic remote head",
			response: stubGitResponse{result: execShellOutput("ref: refs/heads/main\tHEAD\n0123456789abcdef\tHEAD\n")},
			expected: "main",
		},
		{
			name:          "missing symbolic remote head",
			response:      stubGitResponse{result: execShellOutput("0123456789abcdef\tHEAD\n")},
			expectedError: `remote "origin" did not report a default branch`,
		},
		{
			name:          "remote query failure",
			response:      stubGitResponse{err: errors.New("remote unavailable")},
			expectedError: `resolve default branch for remote "origin": remote unavailable`,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			executor := &stubGitExecutor{responses: []stubGitResponse{testCase.response}}

			branch, branchErr := gitrepo.ResolveRemoteDefaultBranch(context.Background(), executor, "/tmp/project", "origin")

			require.Equal(t, testCase.expected, branch)
			if testCase.expectedError == "" {
				require.NoError(t, branchErr)
			} else {
				require.EqualError(t, branchErr, testCase.expectedError)
			}
			require.Equal(t, []string{"ls-remote", "--symref", "origin", "HEAD"}, executor.recorded[0].Arguments)
		})
	}
}

func TestFetchStrictSyncRemoteDefaultBranch(t *testing.T) {
	testCases := []struct {
		name          string
		response      stubGitResponse
		expectedError string
	}{
		{name: "fetches remote default branch", response: stubGitResponse{}},
		{
			name:          "reports fetch failure",
			response:      stubGitResponse{err: errors.New("remote unavailable")},
			expectedError: `fetch default branch "main" from remote "origin": remote unavailable`,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			executor := &stubGitExecutor{responses: []stubGitResponse{testCase.response}}

			fetchErr := fetchStrictSyncRemoteDefaultBranch(context.Background(), executor, "/tmp/project", "origin", "main")

			if testCase.expectedError == "" {
				require.NoError(t, fetchErr)
			} else {
				require.EqualError(t, fetchErr, testCase.expectedError)
			}
			require.Equal(t, []string{
				"fetch",
				"--no-tags",
				"origin",
				"+refs/heads/main:refs/remotes/origin/main",
			}, executor.recorded[0].Arguments)
		})
	}
}

func TestHandleBranchSwitchActionRefreshesBranch(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", "")
	gitManager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerError)
	reporter := &recordingReporter{}
	buffer := &strings.Builder{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            buffer,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
	}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionBranchRemote:   shared.OriginRemoteNameConstant,
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.Len(t, executor.recorded, 10)
	require.Equal(t, []string{"status", "--porcelain=v1", "-z"}, executor.recorded[0].Arguments)
	require.Equal(t, []string{"remote"}, executor.recorded[1].Arguments)
	require.Equal(t, []string{"fetch", "--prune", "origin"}, executor.recorded[2].Arguments)
	require.Equal(t, []string{"switch", "feature/foo"}, executor.recorded[3].Arguments)
	require.Equal(t, []string{"pull", "--ff-only"}, executor.recorded[4].Arguments)
	require.Equal(t, []string{"config", "--get", "branch.feature/foo.remote"}, executor.recorded[5].Arguments)
	require.Equal(t, []string{"status", "--porcelain=v1", "-z"}, executor.recorded[6].Arguments)
	require.Equal(t, []string{"fetch", "--prune"}, executor.recorded[7].Arguments)
	require.Equal(t, []string{"checkout", "feature/foo"}, executor.recorded[8].Arguments)
	require.Equal(t, []string{"pull", "--ff-only"}, executor.recorded[9].Arguments)
	require.Contains(t, buffer.String(), "REFRESHED: /tmp/project (feature/foo)")
	require.Len(t, reporter.events, 1)
	require.Equal(t, "true", reporter.events[0].Details["refresh"])
	require.Equal(t, "true", reporter.events[0].Details["require_clean"])
}

func TestBranchSyncAlwaysUsesTransactionalMergeAndPublication(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	const openURL = "https://github.com/owner/renamed/pull/7"
	githubExecutor := &strictSyncGitHubExecutor{output: `[
		{"number":8,"url":"https://github.com/owner/renamed/pull/8","headRefName":"feature/foo","baseRefName":"master","isCrossRepository":true},
		{"number":7,"url":"` + openURL + `","headRefName":"feature/foo","baseRefName":"master","isCrossRepository":false}
	]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	buffer := &strings.Builder{}
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            buffer,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "fetch --prune origin")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "switch --no-guess feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "reset --hard origin/feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "pull --rebase")
	require.Contains(t, buffer.String(), "SYNCED: /tmp/project (feature/foo)")
	require.NotEmpty(t, reporter.events)
	completed := reporter.events[len(reporter.events)-1]
	require.Equal(t, shared.EventCodeRepoSwitched, completed.Code)
	require.Contains(t, completed.Message, "→ feature/foo (pull request): "+openURL)
	require.Equal(t, openURL, completed.Details["pull_request_url"])
	require.Equal(t, "false", completed.Details["created"])
	require.Len(t, githubExecutor.commands, 1)
	require.Contains(t, githubExecutor.commands[0].Arguments, "list")
}

func TestBranchSyncRejectsReviewForNonGitHubRemoteBeforeChangingTarget(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		branch string
		status string
		ahead  string
	}{
		{name: "explicit review", branch: "feature/review"},
		{name: "generated review for pending files", status: "?? new.txt\n"},
		{name: "generated review for unpublished commits", ahead: "1\n"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			gitExecutor := &strictSyncGitExecutor{
				remoteURL:     "https://git.example.test/owner/project.git",
				statusOutput:  scenario.status,
				revListOutput: scenario.ahead,
			}
			gitManager, err := gitrepo.NewRepositoryManager(gitExecutor)
			require.NoError(t, err)
			environment := &workflow.Environment{GitExecutor: gitExecutor, RepositoryManager: gitManager}
			repository := &workflow.RepositoryState{Path: "/tmp/project"}
			parameters := map[string]any{
				taskOptionBranchName:   scenario.branch,
				taskOptionBranchRemote: "upstream",
			}

			err = handleBranchSyncAction(context.Background(), environment, repository, parameters)
			require.ErrorContains(t, err, strictSyncMissingRepositoryMessage)
			commands := recordedGitCommands(gitExecutor.commands)
			require.Contains(t, commands, "ls-remote --symref upstream HEAD")
			require.Contains(t, commands, "remote get-url upstream")
			for _, mutation := range []string{"switch ", "stash push --include-untracked --message " + strictSyncInvocationStashMessage, "add --", "commit -m ", "merge --", "push upstream "} {
				require.NotContains(t, commands, mutation)
			}
		})
	}
}

func TestBranchSyncSelectsLiveBranchAfterWorkflowCheckout(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{currentBranch: "feature/foo"}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	buffer := &strings.Builder{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            buffer,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "fetch --prune origin")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "pull --rebase")
	require.Contains(t, buffer.String(), "SYNCED: /tmp/project (feature/foo)")
	require.Len(t, githubExecutor.commands, 1)
	require.Contains(t, githubExecutor.commands[0].Arguments, "list")
}

func TestHandleBranchSyncActionStrictPRBranchUsesOpenPullRequestBase(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[{"number":665,"url":"https://github.com/owner/project/pull/665","title":"Feature","headRefName":"feature/foo","baseRefName":"tyemirov/bugfix/B012-parent"}]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	buffer := &strings.Builder{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            buffer,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/tyemirov/bugfix/B012-parent")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
	require.Len(t, githubExecutor.commands, 1)
	require.False(t, commandHasArgument(githubExecutor.commands[0].Arguments, "--base"))
	require.Contains(t, githubExecutor.commands[0].Arguments, "--head")
	require.Contains(t, githubExecutor.commands[0].Arguments, "feature/foo")
	require.Contains(t, buffer.String(), "SYNCED: /tmp/project (feature/foo)")
}

func TestHandleBranchSyncActionStrictPRBranchPushesLocalAheadOpenPullRequest(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		revListOutput: "2\n",
		currentBranch: "feature/foo",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[{"number":7,"url":"https://github.com/owner/project/pull/7","title":"Open","headRefName":"feature/foo","baseRefName":"master"}]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "merge --no-edit origin/feature/foo")
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "push origin feature/foo")
	require.NotContains(t, recordedCommands, "reset --hard origin/feature/foo")
	require.Len(t, githubExecutor.commands, 1)
	require.Contains(t, strings.Join(githubExecutor.commands[0].Arguments, " "), "--state open")
}

func TestHandleBranchSyncActionStrictPRBranchRejectsOpenPullRequestWithoutBase(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[{"number":665,"url":"https://github.com/owner/project/pull/665","title":"Feature","headRefName":"feature/foo"}]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.Error(t, syncError)
	require.Contains(t, syncError.Error(), `open pull request for branch "feature/foo" did not report a base branch`)
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
}

func TestHandleBranchSyncActionStrictPRBranchAutoCommitsDirtySameBranch(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "reset")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "add --force --all -- README.md")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "commit -m feat: sync dirty work")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "reset --hard origin/feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
	require.Len(t, chatClient.requests, 1)
}

func TestHandleBranchSyncActionStrictPRBranchStagesTrackedPathsMatchedByIgnoreRules(t *testing.T) {
	const commitMessage = "fix: update environment inventory"
	gitExecutor := &strictSyncGitExecutor{
		statusOutput: strings.Join([]string{
			" M configs/.env.hecateapi.example",
			" M configs/runtime.yml",
			"!! configs/.env.local",
		}, "\n") + "\n",
		revListOutput: "1\n",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{response: commitMessage}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "add --force --all -- configs/.env.hecateapi.example configs/runtime.yml")
	require.Contains(t, recordedCommands, "commit -m "+commitMessage)
	require.Contains(t, recordedCommands, "push origin feature/foo")
	require.NotContains(t, recordedCommands, "check-ignore --stdin")
	require.NotContains(t, recordedCommands, "restore --staged --worktree")
	require.NotContains(t, recordedCommands, "add --all -- configs/.env.local")
	require.Len(t, chatClient.requests, 1)
}

func TestHandleBranchSyncActionStrictPRBranchTreatsIgnoredOnlyStatusAsClean(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput: strings.Join([]string{
			"!! python/llm_proxy_client/__pycache__/client.cpython-313.pyc",
			"!! python/tests/__pycache__/test_client.cpython-313-pytest-9.0.3.pyc",
		}, "\n") + "\n",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[{"number":8,"url":"https://github.com/owner/project/pull/8","title":"Generated","headRefName":"gix/sync-dirty-work","baseRefName":"master"}]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "master",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.NotContains(t, recordedCommands, "check-ignore --stdin")
	require.Contains(t, recordedCommands, "switch --no-guess master")
	require.Contains(t, recordedCommands, "merge --ff-only origin/master")
	require.NotContains(t, recordedCommands, "push origin master")
	require.NotContains(t, recordedCommands, "switch -c gix/sync-dirty-work")
	require.NotContains(t, recordedCommands, "add --all")
	require.NotContains(t, recordedCommands, "commit -m")
	require.Len(t, chatClient.requests, 0)
}

func TestHandleBranchSyncActionStrictPRBranchAdoptsDirtySiblingWorktree(t *testing.T) {
	blockedWorktree := filepath.Join(t.TempDir(), "project-feature")
	require.NoError(t, os.MkdirAll(blockedWorktree, 0o755))
	gitExecutor := &strictSyncGitExecutor{
		blockedBranch:   "feature/foo",
		blockedWorktree: blockedWorktree,
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{response: "fix: adopt sibling worktree"}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "worktree list --porcelain -z")
	require.Contains(t, recordedCommands, "status --porcelain --branch")
	require.Contains(t, recordedCommands, "add --all")
	require.Contains(t, recordedCommands, "commit -m fix: adopt sibling worktree")
	require.NotContains(t, recordedCommands, "push --set-upstream origin feature/foo")
	worktreeRemoveCommand := "worktree remove " + blockedWorktree
	require.Contains(t, recordedCommands, worktreeRemoveCommand)
	require.Contains(t, recordedCommands, "worktree prune")
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "push origin feature/foo")
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, worktreeRemoveCommand), recordedGitCommandLastIndex(gitExecutor.commands, "switch --no-guess feature/foo"))
	require.GreaterOrEqual(t, recordedGitCommandCount(gitExecutor.commands, "fetch --prune origin"), 2)
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "worktree prune"), recordedGitCommandLastIndex(gitExecutor.commands, "fetch --prune origin"))
	require.Less(t, recordedGitCommandLastIndex(gitExecutor.commands, "fetch --prune origin"), recordedGitCommandLastIndex(gitExecutor.commands, "switch --no-guess feature/foo"))
	require.Len(t, chatClient.requests, 1)
	require.True(t, gitExecutor.worktreeRemoved)
}

func TestHandleBranchSyncActionStrictPRBranchRequireCleanRejectsDirtyWorktree(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{statusOutput: " M README.md\n"}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.Error(t, syncError)
	require.Contains(t, syncError.Error(), "worktree is dirty")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "commit -m")
	require.Len(t, chatClient.requests, 0)
}

func TestHandleBranchSyncActionStrictPRBranchSyncsWithoutPullRequest(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.NoError(t, syncError)
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push -u origin feature/foo")
}

func TestHandleBranchSyncActionStrictPRBranchPromptsToSyncMasterWhenPullRequestMerged(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{outputs: []string{
		`[]`,
		mergedFeatureFooPullRequestJSON,
	}}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	output := &strings.Builder{}
	prompter := &strictSyncPrompter{result: shared.ConfirmationResult{Confirmed: true}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            output,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
		Prompter:          prompter,
		PromptState:       prompt.NewSessionState(false),
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "switch --no-guess master")
	require.Contains(t, recordedCommands, "merge --ff-only origin/master")
	require.NotContains(t, recordedCommands, "push origin master")
	require.NotContains(t, recordedCommands, "push origin feature/foo")
	require.Equal(t, "SYNCED: /tmp/project (master)\n", output.String())
	require.Equal(t, []string{`Pull request for branch "feature/foo" into master is already merged. Sync master instead? [a/N/y] `}, prompter.prompts)
	require.Len(t, githubExecutor.commands, 2)
	require.Contains(t, strings.Join(githubExecutor.commands[0].Arguments, " "), "--state open")
	require.Contains(t, strings.Join(githubExecutor.commands[1].Arguments, " "), "--state merged")
}

func TestHandleBranchSyncActionStrictPRBranchPromptsToSyncMasterWhenMergedPullRequestRemotePruned(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		missingReferences: map[string]bool{
			"origin/feature/foo": true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: mergedFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	output := &strings.Builder{}
	prompter := &strictSyncPrompter{result: shared.ConfirmationResult{Confirmed: true}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            output,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
		Prompter:          prompter,
		PromptState:       prompt.NewSessionState(false),
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "switch --no-guess master")
	require.Contains(t, recordedCommands, "merge --ff-only origin/master")
	require.NotContains(t, recordedCommands, "push origin master")
	require.NotContains(t, recordedCommands, "push origin feature/foo")
	require.Equal(t, "SYNCED: /tmp/project (master)\n", output.String())
	require.Equal(t, []string{`Pull request for branch "feature/foo" into master is already merged. Sync master instead? [a/N/y] `}, prompter.prompts)
	require.Len(t, githubExecutor.commands, 1)
	require.Contains(t, strings.Join(githubExecutor.commands[0].Arguments, " "), "--state merged")
}

func TestHandleBranchSyncActionStrictPRBranchKeepsMissingPullRequestErrorWhenMergedSyncDeclined(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{outputs: []string{
		`[]`,
		mergedFeatureFooPullRequestJSON,
	}}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	prompter := &strictSyncPrompter{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
		Prompter:          prompter,
		PromptState:       prompt.NewSessionState(false),
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.Error(t, syncError)
	require.Contains(t, syncError.Error(), "does not have an open pull request")
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.NotContains(t, recordedCommands, "switch --no-guess master")
	require.NotContains(t, recordedCommands, "reset --hard origin/master")
	require.Len(t, prompter.prompts, 1)
}

func TestHandleBranchSyncActionStrictPRBranchAssumeYesSyncsMasterForMergedPullRequest(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{outputs: []string{
		`[]`,
		mergedFeatureFooPullRequestJSON,
	}}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
		PromptState:       prompt.NewSessionState(true),
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --ff-only origin/master")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "push origin master")
}

func TestResolveMergedPullRequestBaseTargetPrefersActiveOpenPullRequest(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	githubExecutor := &strictSyncGitHubExecutor{output: `[{"number":8,"url":"https://github.com/owner/project/pull/8","title":"Active parent","headRefName":"feature/parent","baseRefName":"master"}]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:  gitExecutor,
		GitHubClient: githubClient,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	targetBranch, targetErr := resolveMergedPullRequestBaseTarget(
		context.Background(),
		environment,
		repository,
		"owner/project",
		shared.OriginRemoteNameConstant,
		"feature/parent",
		strictSyncTestDefaultBranch,
		map[string]struct{}{"feature/child": {}},
	)

	require.NoError(t, targetErr)
	require.Equal(t, "feature/parent", targetBranch.SyncedBranch)
	require.Equal(t, "https://github.com/owner/project/pull/8", targetBranch.Publication.pullRequestURL)
	require.Len(t, githubExecutor.commands, 1)
	require.Equal(t, string(githubcli.PullRequestStateOpen), githubCommandOption(githubExecutor.commands[0].Arguments, "--state"))
}

func TestResolveMergedPullRequestBaseTargetRejectsMergedReviewCycle(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{}
	githubExecutor := &strictSyncGitHubExecutor{outputs: []string{
		`[]`,
		`[{"number":8,"title":"Cyclic parent","headRefName":"feature/parent","headRefOid":"` + strictSyncGitTestCommit + `","baseRefName":"feature/child"}]`,
	}}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:  gitExecutor,
		GitHubClient: githubClient,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	_, targetErr := resolveMergedPullRequestBaseTarget(
		context.Background(),
		environment,
		repository,
		"owner/project",
		shared.OriginRemoteNameConstant,
		"feature/parent",
		strictSyncTestDefaultBranch,
		map[string]struct{}{"feature/child": {}},
	)

	require.EqualError(t, targetErr, `cannot resolve stacked pull-request chain: review base cycle at branch "feature/child"`)
	require.Len(t, githubExecutor.commands, 2)
}

func TestResolveMergedPullRequestBaseTargetStopsAtAdvancedMergedParent(t *testing.T) {
	const currentParentCommit = "1111111111111111111111111111111111111111"
	const historicalParentCommit = "2222222222222222222222222222222222222222"
	gitExecutor := &strictSyncGitExecutor{referenceCommits: map[string]string{
		"origin/feature/parent":                              currentParentCommit,
		"refs/heads/feature/parent":                          currentParentCommit,
		historicalParentCommit + gitCommitPeelSuffixConstant: historicalParentCommit,
	}}
	githubExecutor := &strictSyncGitHubExecutor{outputs: []string{
		`[]`,
		`[{"number":8,"title":"Historical parent","headRefName":"feature/parent","headRefOid":"` + historicalParentCommit + `","baseRefName":"master"}]`,
	}}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:  gitExecutor,
		GitHubClient: githubClient,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	targetBranch, targetErr := resolveMergedPullRequestBaseTarget(
		context.Background(),
		environment,
		repository,
		"owner/project",
		shared.OriginRemoteNameConstant,
		"feature/parent",
		strictSyncTestDefaultBranch,
		map[string]struct{}{"feature/child": {}},
	)

	require.NoError(t, targetErr)
	require.Equal(t, "feature/parent", targetBranch.SyncedBranch)
	require.Len(t, githubExecutor.commands, 2)
}

func TestMergedPullRequestForCurrentBranchTipSelectsMatchingHistoricalRecord(t *testing.T) {
	const currentCommit = "1111111111111111111111111111111111111111"
	const staleCommit = "2222222222222222222222222222222222222222"
	gitExecutor := &strictSyncGitExecutor{referenceCommits: map[string]string{
		"origin/feature/reused":     currentCommit,
		"refs/heads/feature/reused": currentCommit,
	}}
	githubExecutor := &strictSyncGitHubExecutor{output: `[
		{"number":7,"title":"Stale review","headRefName":"feature/reused","headRefOid":"` + staleCommit + `","baseRefName":"feature/parent"},
		{"number":9,"title":"Current review","headRefName":"feature/reused","headRefOid":"` + currentCommit + `","baseRefName":"master"}
	]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:  gitExecutor,
		GitHubClient: githubClient,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	pullRequest, pullRequestErr := mergedPullRequestForCurrentBranchTip(
		context.Background(),
		environment,
		repository,
		"owner/project",
		shared.OriginRemoteNameConstant,
		"feature/reused",
	)

	require.NoError(t, pullRequestErr)
	require.NotNil(t, pullRequest)
	require.Equal(t, 9, pullRequest.Number)
}

func TestCurrentStrictSyncBranchTip(t *testing.T) {
	const remoteCommit = "1111111111111111111111111111111111111111"
	const localCommit = "2222222222222222222222222222222222222222"
	testCases := []struct {
		name              string
		referenceCommits  map[string]string
		missingReferences map[string]bool
		localAheadCount   string
		expected          strictSyncBranchTip
	}{
		{
			name: "matching local and remote",
			referenceCommits: map[string]string{
				"origin/feature/review":     remoteCommit,
				"refs/heads/feature/review": remoteCommit,
			},
			expected: strictSyncBranchTip{CommitID: remoteCommit, Exists: true, RemoteExists: true},
		},
		{
			name: "local commits beyond remote",
			referenceCommits: map[string]string{
				"origin/feature/review":     remoteCommit,
				"refs/heads/feature/review": localCommit,
			},
			localAheadCount: "1\n",
			expected: strictSyncBranchTip{
				CommitID:            remoteCommit,
				Exists:              true,
				RemoteExists:        true,
				HasLocalOnlyCommits: true,
			},
		},
		{
			name: "only remote survives",
			referenceCommits: map[string]string{
				"origin/feature/review": remoteCommit,
			},
			missingReferences: map[string]bool{"refs/heads/feature/review": true},
			expected:          strictSyncBranchTip{CommitID: remoteCommit, Exists: true, RemoteExists: true},
		},
		{
			name: "only local survives",
			referenceCommits: map[string]string{
				"refs/heads/feature/review": localCommit,
			},
			missingReferences: map[string]bool{"origin/feature/review": true},
			expected:          strictSyncBranchTip{CommitID: localCommit, Exists: true},
		},
		{
			name: "no branch ref survives",
			missingReferences: map[string]bool{
				"origin/feature/review":     true,
				"refs/heads/feature/review": true,
			},
			expected: strictSyncBranchTip{},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			gitExecutor := &strictSyncGitExecutor{
				referenceCommits:  testCase.referenceCommits,
				missingReferences: testCase.missingReferences,
				revListOutput:     testCase.localAheadCount,
			}

			branchTip, branchTipErr := currentStrictSyncBranchTip(
				context.Background(),
				gitExecutor,
				"/tmp/project",
				shared.OriginRemoteNameConstant,
				"feature/review",
			)

			require.NoError(t, branchTipErr)
			require.Equal(t, testCase.expected, branchTip)
		})
	}
}

func TestHandleBranchSyncActionStrictPRBranchCommitFlagUsesDirtySyncCommitWithRequireClean(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{response: "fix: describe dirty sync"}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:    "feature/foo",
		taskOptionBranchRemote:  shared.OriginRemoteNameConstant,
		taskOptionRequireClean:  true,
		taskOptionCommitChanges: true,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "add --force --all -- README.md")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "commit -m fix: describe dirty sync")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "reset --hard origin/feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
	require.Len(t, chatClient.requests, 1)
}

func TestHandleBranchSyncActionStrictPRBranchCreatesMissingRemoteBranchAndPullRequest(t *testing.T) {
	pullRequestBody := "## Summary\n- Updates README rendering from the branch diff."
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		missingReferences: map[string]bool{
			"origin/feature/foo":     true,
			"refs/heads/feature/foo": true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"docs: update readme", pullRequestBody}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:    "feature/foo",
		taskOptionBranchRemote:  shared.OriginRemoteNameConstant,
		taskOptionRequireClean:  true,
		taskOptionCommitChanges: true,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "switch -c feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "switch -c feature/foo origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "add --force --all -- README.md")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "commit -m docs: update readme")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push -u origin feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "diff --stat origin/master...feature/foo")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "diff --unified=3 origin/master...feature/foo")
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "diff --stat origin/master...feature/foo"), recordedGitCommandIndex(gitExecutor.commands, "push -u origin feature/foo"))

	require.Contains(t, recordedGitCommands(githubExecutor.commands), "--state merged")
	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", "feature/foo", "--title", "feature/foo", "--body", pullRequestBody}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
	require.Len(t, chatClient.requests, 2)
	require.Contains(t, chatClient.requests[1].Messages[1].Content, "Comparison range: origin/master...feature/foo")
	require.Contains(t, chatClient.requests[1].Messages[1].Content, "README.md | 1 +")
	require.Contains(t, chatClient.requests[1].Messages[1].Content, "diff --git a/README.md b/README.md")
}

func TestHandleBranchSyncActionStrictPRBranchPushesLocalAheadMissingRemoteBranchAndCreatesPullRequest(t *testing.T) {
	pullRequestBody := "## Summary\n- Publishes local commits."
	gitExecutor := &strictSyncGitExecutor{
		missingReferences: map[string]bool{
			"origin/feature/foo": true,
		},
		revListOutput: "2\n",
		currentBranch: "feature/foo",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{pullRequestBody}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "switch --no-guess feature/foo")
	require.NotContains(t, recordedCommands, "switch -c feature/foo origin/master")
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "push -u origin feature/foo")

	require.Contains(t, recordedGitCommands(githubExecutor.commands), "--state merged")
	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", "feature/foo", "--title", "feature/foo", "--body", pullRequestBody}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
	require.Len(t, chatClient.requests, 1)
	require.Contains(t, chatClient.requests[0].Messages[1].Content, "Comparison range: origin/master...feature/foo")
}

func TestHandleBranchSyncActionStrictPRBranchPublishesEmptyLocalMissingRemoteBranch(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		missingReferences: map[string]bool{
			"origin/feature/foo": true,
		},
		revListOutput: "0\n",
		currentBranch: "feature/foo",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/foo",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.NoError(t, syncError)
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "rev-list --count origin/master..feature/foo")
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "push -u origin feature/foo")
	require.Len(t, githubExecutor.commands, 1)
	require.Contains(t, strings.Join(githubExecutor.commands[0].Arguments, " "), "--state merged")
}

func TestHandleBranchSyncActionStrictPRBranchUsesExplicitPullRequestMetadata(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		missingReferences: map[string]bool{
			"origin/feature/foo":     true,
			"refs/heads/feature/foo": true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{response: "docs: explain sync"}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:       "feature/foo",
		taskOptionBranchRemote:     shared.OriginRemoteNameConstant,
		taskOptionRequireClean:     true,
		taskOptionCommitChanges:    true,
		taskOptionPullRequestTitle: "docs: explain sync",
		taskOptionPullRequestBody:  "Explain the reviewer-facing reason.",
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "switch -c feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "switch -c feature/foo origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "commit -m docs: explain sync")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push -u origin feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "diff --stat origin/master...feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "diff --unified=3 origin/master...feature/foo")

	require.Contains(t, recordedGitCommands(githubExecutor.commands), "--state merged")
	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", "feature/foo", "--title", "docs: explain sync", "--body", "Explain the reviewer-facing reason."}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
	require.Len(t, chatClient.requests, 1)
}

func TestHandleBranchSyncActionStrictPRBranchCreatesGeneratedBranchFromCurrentDirtyMaster(t *testing.T) {
	generatedBranchName := "gix/cancel-upstream-request-on-downstream-timeout"
	pullRequestBody := "## Summary\n- Updates README content from the dirty master branch."
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		missingReferences: map[string]bool{
			"origin/" + generatedBranchName:     true,
			"refs/heads/" + generatedBranchName: true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"fix: cancel upstream request on downstream timeout", "docs: update readme", pullRequestBody}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.NotEqual(t, -1, recordedGitCommandIndex(gitExecutor.commands, "switch -c "+generatedBranchName))
	require.Equal(t, -1, recordedGitCommandIndex(gitExecutor.commands, "switch -c "+generatedBranchName+" origin/master"))
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), strictSyncInvocationStashMessage)
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "add --force --all -- README.md")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "commit -m docs: update readme")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push -u origin "+generatedBranchName)
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "diff --stat origin/master..."+generatedBranchName)
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "diff --unified=3 origin/master..."+generatedBranchName)
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "diff --stat origin/master..."+generatedBranchName), recordedGitCommandIndex(gitExecutor.commands, "push -u origin "+generatedBranchName))

	require.Contains(t, recordedGitCommands(githubExecutor.commands), "--state merged")
	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", generatedBranchName, "--title", generatedBranchName, "--body", pullRequestBody}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
	require.Len(t, chatClient.requests, 3)
	require.Contains(t, chatClient.requests[0].Messages[1].Content, "Diff source: ALL")
	require.Contains(t, chatClient.requests[2].Messages[1].Content, "Comparison range: origin/master..."+generatedBranchName)
	require.Contains(t, chatClient.requests[2].Messages[1].Content, "README.md | 1 +")
	require.Contains(t, chatClient.requests[2].Messages[1].Content, "diff --git a/README.md b/README.md")
}

func TestHandleBranchSyncActionStrictPRBranchResolvesGeneratedCurrentDirtyMasterMergeConflict(t *testing.T) {
	generatedBranchName := "gix/support-agentic-model-and-reasoning-effort-settings"
	pullRequestBody := "## Summary\n- Preserves local settings work and remote issue numbering."
	baseRegion := "# ISSUES\n\n- [x] [I002] Collapse execution card details.\n"
	oursRegion := "# ISSUES\n\n- [x] [I010] Configure agentic model and effort from settings.\n"
	theirsRegion := "# ISSUES\n\n- [x] [I003] Add clear search field.\n"
	resolvedRegion := oursRegion + "- [x] [I003] Add clear search field.\n"
	resolvedContent := "stable preface\n" + resolvedRegion + "stable epilogue\n"
	repositoryPath := t.TempDir()
	require.NoError(
		t,
		os.WriteFile(
			filepath.Join(repositoryPath, "README.md"),
			[]byte(
				"stable preface\n<<<<<<< HEAD\n"+
					oursRegion+
					"||||||| parent of HEAD\n"+
					baseRegion+
					"=======\n"+
					theirsRegion+
					">>>>>>> origin/master\nstable epilogue\n",
			),
			0o644,
		),
	)
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		mergeError:    commandFailedError("CONFLICT (content): Merge conflict in README.md"),
		unmergedPaths: "README.md\n",
		conflictStages: map[string]string{
			"README.md": "100644 aaaaaaa 1\tREADME.md\n100644 bbbbbbb 2\tREADME.md\n100644 ccccccc 3\tREADME.md\n",
		},
		showOutputs: map[string]string{
			":1:README.md": baseRegion,
			":2:README.md": oursRegion,
			":3:README.md": theirsRegion,
		},
		missingReferences: map[string]bool{
			"origin/" + generatedBranchName:     true,
			"refs/heads/" + generatedBranchName: true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	resolvedRegionResponse := `{"status":"resolved","decisions":[{"id":"conflict-1","action":"combine","reason":"Keep both additions.","content":"- [x] [I010] Configure agentic model and effort from settings.\n- [x] [I003] Add clear search field.\n"}]}`
	chatClient := &strictSyncChatClient{responses: []string{
		"fix: support agentic model and reasoning effort settings",
		"docs: update issue notes",
		resolvedRegionResponse,
		`{"status":"approved"}`,
		pullRequestBody,
	}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: repositoryPath,
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "diff --name-only --diff-filter=U -z")
	require.Contains(t, recordedCommands, "ls-files -u -- README.md")
	require.Contains(t, recordedCommands, "show :1:README.md")
	require.Contains(t, recordedCommands, "show :2:README.md")
	require.Contains(t, recordedCommands, "show :3:README.md")
	require.Contains(t, recordedCommands, "checkout --conflict=diff3 -- README.md")
	require.Contains(t, recordedCommands, "add -- README.md")
	require.Contains(t, recordedCommands, "commit --no-edit")
	require.Contains(t, recordedCommands, "push -u origin "+generatedBranchName)
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "merge --no-edit origin/master"), recordedGitCommandIndex(gitExecutor.commands, "add -- README.md"))
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "add -- README.md"), recordedGitCommandIndex(gitExecutor.commands, "commit --no-edit"))
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "commit --no-edit"), recordedGitCommandIndex(gitExecutor.commands, "push -u origin "+generatedBranchName))
	resolvedBytes, resolvedReadErr := os.ReadFile(filepath.Join(repositoryPath, "README.md"))
	require.NoError(t, resolvedReadErr)
	require.Equal(t, resolvedContent, string(resolvedBytes))
	require.Len(t, chatClient.requests, 5)
	require.Contains(t, chatClient.requests[2].Messages[1].Content, mergePlanInputMarker)
	require.Contains(t, chatClient.requests[3].Messages[0].Content, "recorded change disposition")

}

func TestHandleBranchSyncActionStrictPRBranchResolvesGeneratedCurrentDirtyMasterDeletionConflict(t *testing.T) {
	generatedBranchName := "gix/remove-obsolete-readme-after-conflict"
	pullRequestBody := "## Summary\n- Keeps the local deletion while merging the current base."
	repositoryPath := t.TempDir()
	readmePath := filepath.Join(repositoryPath, "README.md")
	require.NoError(t, os.WriteFile(readmePath, []byte("remote version left in conflict\n"), 0o644))
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		mergeError:    commandFailedError("CONFLICT (modify/delete): README.md deleted in HEAD and modified in origin/master"),
		unmergedPaths: "README.md\n",
		conflictStages: map[string]string{
			"README.md": "100644 aaaaaaa 1\tREADME.md\n100644 ccccccc 3\tREADME.md\n",
		},
		showOutputs: map[string]string{
			":1:README.md": "base version\n",
			":3:README.md": "remote version\n",
		},
		missingReferences: map[string]bool{
			"origin/" + generatedBranchName:     true,
			"refs/heads/" + generatedBranchName: true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"fix: remove obsolete readme after conflict", "docs: remove obsolete readme", mergeConflictSelectOurs, pullRequestBody}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: repositoryPath,
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "ls-files -u -- README.md")
	require.Contains(t, recordedCommands, "show :1:README.md")
	require.NotContains(t, recordedCommands, "show :2:README.md")
	require.Contains(t, recordedCommands, "show :3:README.md")
	require.Contains(t, recordedCommands, "rm -f -- README.md")
	require.NotContains(t, recordedCommands, "add -- README.md")
	require.Contains(t, recordedCommands, "commit --no-edit")
	require.Contains(t, recordedCommands, "push -u origin "+generatedBranchName)
	require.Less(t, recordedGitCommandIndex(gitExecutor.commands, "rm -f -- README.md"), recordedGitCommandIndex(gitExecutor.commands, "commit --no-edit"))
	_, readErr := os.Stat(readmePath)
	require.True(t, os.IsNotExist(readErr))
	require.Len(t, chatClient.requests, 4)
	require.Contains(t, chatClient.requests[3].Messages[1].Content, "Comparison range: origin/master..."+generatedBranchName)

	require.Contains(t, recordedGitCommands(githubExecutor.commands), "--state merged")
	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", generatedBranchName, "--title", generatedBranchName, "--body", pullRequestBody}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
}

func TestHandleBranchSyncActionStrictPRBranchCreatesGeneratedBranchFromCurrentDirtyMasterWhenLocalBaseAhead(t *testing.T) {
	generatedBranchName := "gix/cancel-upstream-request-on-downstream-timeout"
	pullRequestBody := "## Summary\n- Preserves local master commits and dirty README work."
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		missingReferences: map[string]bool{
			"origin/" + generatedBranchName:     true,
			"refs/heads/" + generatedBranchName: true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"fix: cancel upstream request on downstream timeout", "docs: update readme", pullRequestBody}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)

	require.NoError(t, syncError)
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.NotContains(t, recordedCommands, "rev-list --count origin/master..master")
	require.Contains(t, recordedCommands, "switch -c "+generatedBranchName)
	require.Contains(t, recordedCommands, "add --force --all -- README.md")
	require.Contains(t, recordedCommands, "commit -m docs: update readme")
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "push -u origin "+generatedBranchName)

	require.Contains(t, recordedGitCommands(githubExecutor.commands), "--state merged")
	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", generatedBranchName, "--title", generatedBranchName, "--body", pullRequestBody}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
	require.Len(t, chatClient.requests, 3)
}

func TestHandleBranchSyncActionStrictPRBranchSkipsStaleGeneratedRemoteBranchForCurrentDirtyMaster(t *testing.T) {
	generatedBranchName := "gix/cancel-upstream-request-on-downstream-timeout"
	collisionBranchName := generatedBranchName + "-2"
	pullRequestBody := "## Summary\n- Updates README content without reusing the stale branch."
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		missingReferences: map[string]bool{
			"origin/" + collisionBranchName:     true,
			"refs/heads/" + collisionBranchName: true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: `[]`}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"fix: cancel upstream request on downstream timeout", "docs: update readme", pullRequestBody}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	require.Equal(t, -1, recordedGitCommandIndex(gitExecutor.commands, "switch -c "+generatedBranchName+" origin/master"))
	require.NotEqual(t, -1, recordedGitCommandIndex(gitExecutor.commands, "switch -c "+collisionBranchName))
	require.Equal(t, -1, recordedGitCommandIndex(gitExecutor.commands, "switch -c "+collisionBranchName+" origin/master"))
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "push -u origin "+collisionBranchName)

	require.Equal(t, []string{"pr", "create", "--repo", "owner/project", "--base", "master", "--head", collisionBranchName, "--title", collisionBranchName, "--body", pullRequestBody}, onlyGitHubCommand(t, githubExecutor.commands, "pr create").Arguments)
	require.Len(t, chatClient.requests, 3)
	require.Contains(t, chatClient.requests[0].Messages[1].Content, "Diff source: ALL")
	require.Contains(t, chatClient.requests[2].Messages[1].Content, "Comparison range: origin/master..."+collisionBranchName)
}

func TestHandleBranchSyncActionStrictPRBranchCommitsDirtyWorkToExplicitMaster(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"docs: preserve dirty work on explicit master"}}
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature/source-work",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "master",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	require.NoError(t, handleBranchSyncAction(context.Background(), environment, repository, parameters))
	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.Contains(t, recordedCommands, "stash push --include-untracked")
	require.Contains(t, recordedCommands, "switch --no-guess master")
	require.Contains(t, recordedCommands, "stash apply --index")
	require.Contains(t, recordedCommands, "stash drop")
	require.Contains(t, recordedCommands, "commit -m docs: preserve dirty work on explicit master")
	require.Contains(t, recordedCommands, "merge --no-edit origin/master")
	require.Contains(t, recordedCommands, "push origin master")
	require.NotEmpty(t, reporter.events)
	completed := reporter.events[len(reporter.events)-1]
	require.Equal(t, "https://github.com/owner/project", completed.Details["repository_url"])
	require.NotContains(t, completed.Details, "pull_request_url")
	require.Equal(t, "false", completed.Details["created"])
	require.NotContains(t, recordedCommands, "switch -c gix/")
	require.Empty(t, githubExecutor.commands)
	require.Empty(t, githubExecutor.protectionCommands)
	require.Len(t, chatClient.requests, 1)
}

func TestGeneratedSyncBranchNameLimitsSemanticSlug(t *testing.T) {
	longSemanticSubject := "fix: cancel upstream request on downstream timeout while preserving router context propagation"
	gitExecutor := &strictSyncGitExecutor{statusOutput: " M README.md\n"}
	chatClient := &strictSyncChatClient{response: longSemanticSubject}

	branchName, branchNameErr := generatedSyncBranchName(context.Background(), gitExecutor, "/tmp/project", worktreeAdoptionCommitMessageOptions{Client: chatClient})

	require.NoError(t, branchNameErr)
	require.Equal(t, "gix/cancel-upstream-request-on-downstream-timeout-while", branchName)
	_, semanticSlug, found := strings.Cut(branchName, "/")
	require.True(t, found)
	require.LessOrEqual(t, len(semanticSlug), strictSyncGeneratedSemanticSlugLimit)
	collisionBranchName := generatedSyncBranchCandidateName(branchName, 1)
	require.Equal(t, "gix/cancel-upstream-request-on-downstream-timeout-while-2", collisionBranchName)
	_, collisionSemanticSlug, collisionFound := strings.Cut(collisionBranchName, "/")
	require.True(t, collisionFound)
	require.LessOrEqual(t, len(collisionSemanticSlug), strictSyncGeneratedSemanticSlugLimit)
}

func TestHandleBranchSyncActionStrictPRBranchDoesNotPushWhenPullRequestBodyGenerationFails(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  " M README.md\n",
		revListOutput: "1\n",
		missingReferences: map[string]bool{
			"origin/feature/foo":     true,
			"refs/heads/feature/foo": true,
		},
	}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	chatClient := &strictSyncChatClient{responses: []string{"docs: update readme", ""}}
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:    "feature/foo",
		taskOptionBranchRemote:  shared.OriginRemoteNameConstant,
		taskOptionRequireClean:  true,
		taskOptionCommitChanges: true,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: chatClient,
		},
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.Error(t, syncError)
	require.Contains(t, syncError.Error(), "empty_response")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "switch -c feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "switch -c feature/foo origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "diff --stat origin/master...feature/foo")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "push -u origin feature/foo")
	require.Len(t, githubExecutor.commands, 1)
	require.Contains(t, strings.Join(githubExecutor.commands[0].Arguments, " "), "--state merged")
	require.Len(t, chatClient.requests, 2)
}

func TestHandleBranchSyncActionStrictPRBranchStopsBeforePushOnMergeConflict(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{mergeError: commandFailedError("CONFLICT (content): Merge conflict in README.md")}
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)
	githubExecutor := &strictSyncGitHubExecutor{output: openFeatureFooPullRequestJSON}
	githubClient, githubClientError := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientError)
	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		RepositoryManager: gitManager,
		GitHubClient:      githubClient,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          &recordingReporter{},
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "master",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/foo",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: true,
	}

	syncError := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.Error(t, syncError)
	require.Contains(t, syncError.Error(), "stopped with conflicts")
	require.Contains(t, syncError.Error(), "CONFLICT")
	require.Contains(t, recordedGitCommands(gitExecutor.commands), "merge --no-edit origin/master")
	require.NotContains(t, recordedGitCommands(gitExecutor.commands), "push origin feature/foo")
}

func recordedGitCommands(commands []execshell.CommandDetails) string {
	lines := make([]string, 0, len(commands))
	for _, command := range commands {
		lines = append(lines, strings.Join(normalizedRecordedGitArguments(command.Arguments), " "))
	}
	return strings.Join(lines, "\n")
}

func recordedGitCommandIndex(commands []execshell.CommandDetails, target string) int {
	for commandIndex := range commands {
		if strings.Join(normalizedRecordedGitArguments(commands[commandIndex].Arguments), " ") == target {
			return commandIndex
		}
	}
	return -1
}

func recordedGitCommandLastIndex(commands []execshell.CommandDetails, target string) int {
	for commandIndex := len(commands) - 1; commandIndex >= 0; commandIndex-- {
		if strings.Join(normalizedRecordedGitArguments(commands[commandIndex].Arguments), " ") == target {
			return commandIndex
		}
	}
	return -1
}

func recordedGitCommandCount(commands []execshell.CommandDetails, target string) int {
	count := 0
	for commandIndex := range commands {
		if strings.Join(normalizedRecordedGitArguments(commands[commandIndex].Arguments), " ") == target {
			count++
		}
	}
	return count
}

func normalizedRecordedGitArguments(arguments []string) []string {
	if len(arguments) == 0 || arguments[0] != gitPushSubcommand {
		return arguments
	}
	normalized := make([]string, 0, len(arguments))
	for argumentIndex := range arguments {
		if arguments[argumentIndex] == gitPorcelainFlagConstant {
			continue
		}
		normalized = append(normalized, arguments[argumentIndex])
	}
	return normalized
}

func commandHasArgument(arguments []string, target string) bool {
	for argumentIndex := range arguments {
		if arguments[argumentIndex] == target {
			return true
		}
	}
	return false
}

func TestStrictSyncPushUpdatedRemote(testInstance *testing.T) {
	testCases := []struct {
		Name            string
		Output          string
		ExpectedUpdated bool
		ExpectedError   string
	}{
		{
			Name:            "FastForward",
			Output:          "To origin\n \trefs/heads/feature:refs/heads/feature\t1111111..2222222\nDone\n",
			ExpectedUpdated: true,
		},
		{
			Name:            "NewBranch",
			Output:          "*\trefs/heads/feature:refs/heads/feature\t[new branch]\n",
			ExpectedUpdated: true,
		},
		{
			Name:   "UpToDate",
			Output: "=\trefs/heads/feature:refs/heads/feature\t[up to date]\n",
		},
		{
			Name:          "MissingStatus",
			Output:        "Everything up-to-date\n",
			ExpectedError: strictSyncPushStatusMissingMessage,
		},
		{
			Name:          "UnknownStatus",
			Output:        "?\trefs/heads/feature:refs/heads/feature\tunknown\n",
			ExpectedError: "unknown porcelain status",
		},
	}

	for testCaseIndex := range testCases {
		testCase := testCases[testCaseIndex]
		testInstance.Run(testCase.Name, func(testInstance *testing.T) {
			updated, parseErr := strictSyncPushUpdatedRemote(testCase.Output)
			require.Equal(testInstance, testCase.ExpectedUpdated, updated)
			if testCase.ExpectedError == "" {
				require.NoError(testInstance, parseErr)
			} else {
				require.ErrorContains(testInstance, parseErr, testCase.ExpectedError)
			}
		})
	}
}

func TestCreatePullRequestMarksStrictSyncPublished(testInstance *testing.T) {
	for _, testCase := range []struct {
		name     string
		output   string
		expected strictSyncReviewPublication
	}{
		{
			name:   "valid_url",
			output: strictSyncTestPullRequestURL + "\n",
			expected: strictSyncReviewPublication{
				status:         strictSyncPullRequestCreated,
				pullRequestURL: strictSyncTestPullRequestURL,
			},
		},
		{name: "invalid_url", output: "unexpected output\n", expected: strictSyncReviewPublication{status: strictSyncBranchPublished}},
	} {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			githubExecutor := &strictSyncGitHubExecutor{outputs: []string{testCase.output}}
			githubClient, githubClientErr := githubcli.NewClient(githubExecutor)
			require.NoError(testInstance, githubClientErr)
			transaction := &strictSyncTransaction{}
			ctx := withStrictSyncTransaction(context.Background(), transaction)
			environment := &workflow.Environment{GitHubClient: githubClient}

			publication, createErr := createPullRequest(ctx, environment, nil, githubcli.PullRequestCreateOptions{
				Repository: "owner/project",
				Base:       strictSyncTestDefaultBranch,
				Head:       "feature/review",
				Title:      "Review",
				Body:       "Body",
			})

			if testCase.expected.pullRequestURL == "" {
				require.ErrorAs(testInstance, createErr, new(githubcli.ResponseDecodingError))
			} else {
				require.NoError(testInstance, createErr)
			}
			require.Equal(testInstance, testCase.expected, publication)
			require.True(testInstance, transaction.published)
			require.Len(testInstance, githubExecutor.commands, 1)
		})
	}
}

func TestHandleBranchSwitchActionConfiguresTrackingRemoteWhenMissing(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", "")
	executor.configError = commandFailedErrorWithExitCode("error: key does not contain a section", 1)
	gitManager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerError)
	reporter := &recordingReporter{}
	buffer := &strings.Builder{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            buffer,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionBranchRemote:   shared.OriginRemoteNameConstant,
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.Contains(t, buffer.String(), "REFRESHED: /tmp/project (feature/foo)")
	setUpstreamCommand := []string{"branch", "--set-upstream-to=origin/feature/foo", "feature/foo"}
	found := false
	for _, recorded := range executor.recorded {
		if len(recorded.Arguments) != len(setUpstreamCommand) {
			continue
		}
		match := true
		for index := range setUpstreamCommand {
			if recorded.Arguments[index] != setUpstreamCommand[index] {
				match = false
				break
			}
		}
		if match {
			found = true
			break
		}
	}
	require.True(t, found, "expected branch --set-upstream-to to be invoked")
	require.Len(t, reporter.events, 1)
	require.Equal(t, shared.EventCodeRepoSwitched, reporter.events[0].Code)
}

func TestHandleBranchSwitchActionWarnsWhenRemoteBranchMissing(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", "")
	executor.configError = commandFailedErrorWithExitCode("error: key does not contain a section", 1)
	executor.revParseError = commandFailedError("fatal: ambiguous argument 'origin/feature/foo': unknown revision or path not in the working tree")
	gitManager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerError)
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionBranchRemote:   shared.OriginRemoteNameConstant,
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.Len(t, reporter.events, 2)
	require.Equal(t, shared.EventCodeTaskSkip, reporter.events[0].Code)
	require.Equal(t, "origin/feature/foo", reporter.events[0].Details["remote_candidate"])
	require.Equal(t, shared.EventCodeRepoSwitched, reporter.events[1].Code)
}

func TestHandleBranchSwitchActionSkipsRefreshWhenDirty(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", " M dirty.txt\n")
	repoManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)

	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: repoManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
	}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
	}

	err := handleBranchSwitchAction(context.Background(), environment, repository, parameters)
	require.NoError(t, err)
	require.Len(t, executor.recorded, 5)
	require.Equal(t, []string{"status", "--porcelain=v1", "-z"}, executor.recorded[0].Arguments)
	require.Equal(t, []string{"remote"}, executor.recorded[1].Arguments)
	require.Equal(t, []string{"fetch", "--prune", "origin"}, executor.recorded[2].Arguments)
	require.Equal(t, []string{"switch", "feature/foo"}, executor.recorded[3].Arguments)
	require.Equal(t, []string{"pull", "--ff-only"}, executor.recorded[4].Arguments)
	require.Len(t, reporter.events, 2)
	require.Equal(t, shared.EventCodeTaskSkip, reporter.events[0].Code)
	require.Contains(t, reporter.events[0].Message, "refresh skipped (dirty worktree)")
	require.Equal(t, "M dirty.txt", reporter.events[0].Details["status"])
	require.Equal(t, shared.EventCodeRepoSwitched, reporter.events[1].Code)
}

func TestHandleBranchSwitchActionRefreshesWithUntrackedChanges(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", "?? notes.tmp\n")
	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)
	reporter := &recordingReporter{}
	buffer := &strings.Builder{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            buffer,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.Contains(t, buffer.String(), "REFRESHED: /tmp/project (feature/foo)")
	require.Len(t, reporter.events, 2)
	require.Equal(t, shared.EventCodeRepoDirty, reporter.events[0].Code)
	require.Contains(t, reporter.events[0].Message, "notes.tmp")
	require.Equal(t, "notes.tmp", reporter.events[0].Details["paths"])
	require.Equal(t, shared.EventCodeRepoSwitched, reporter.events[1].Code)
}

func TestHandleBranchSwitchActionStashesDoesNotPopWhenOnlyUntrackedChangesPresent(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", "?? notes.tmp\n")
	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionBranchRemote:   shared.OriginRemoteNameConstant,
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
		taskOptionStashChanges:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	for _, recorded := range executor.recorded {
		require.NotEqual(t, []string{"stash", "pop"}, recorded.Arguments)
	}
}

func TestHandleBranchSwitchActionStashesTrackedChangesOnceWhenUntrackedPresent(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", " M tracked.txt\n?? notes.tmp\n")
	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionBranchRemote:   shared.OriginRemoteNameConstant,
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
		taskOptionStashChanges:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	stashPushCount := 0
	stashPopCount := 0
	for _, recorded := range executor.recorded {
		if len(recorded.Arguments) < 2 || recorded.Arguments[0] != "stash" {
			continue
		}
		switch recorded.Arguments[1] {
		case "push":
			stashPushCount++
		case "pop":
			stashPopCount++
		}
	}
	require.Equal(t, 1, stashPushCount)
	require.Equal(t, 1, stashPopCount)
}

func TestHandleBranchSwitchActionStashesTrackedChangesAroundSwitch(t *testing.T) {
	executor := newScriptedGitExecutor("origin\n", " M tracked.txt\n")
	gitManager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerError)
	reporter := &recordingReporter{}
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
	}

	parameters := map[string]any{
		taskOptionBranchName:     "feature/foo",
		taskOptionBranchRemote:   shared.OriginRemoteNameConstant,
		taskOptionRefreshEnabled: true,
		taskOptionRequireClean:   true,
		taskOptionStashChanges:   true,
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))

	findCommandIndex := func(target ...string) int {
		for idx, recorded := range executor.recorded {
			if len(recorded.Arguments) != len(target) {
				continue
			}
			match := true
			for i := range recorded.Arguments {
				if recorded.Arguments[i] != target[i] {
					match = false
					break
				}
			}
			if match {
				return idx
			}
		}
		return -1
	}

	stashPushIndex := findCommandIndex("stash", "push")
	switchIndex := findCommandIndex("switch", "feature/foo")
	stashPopIndex := findCommandIndex("stash", "pop")

	require.NotEqual(t, -1, stashPushIndex)
	require.NotEqual(t, -1, switchIndex)
	require.NotEqual(t, -1, stashPopIndex)
	require.Less(t, stashPushIndex, switchIndex)
	require.Less(t, switchIndex, stashPopIndex)
}

func TestHandleBranchSwitchActionCapturesBranch(t *testing.T) {
	executor := &branchCaptureExecutor{}
	reporter := &recordingReporter{}
	variableName, nameErr := workflow.NewVariableName("initial_branch")
	require.NoError(t, nameErr)

	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)

	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
		Variables:         workflow.NewVariableStore(),
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/gitignore",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		"capture": map[string]any{
			"name":  "initial_branch",
			"value": "branch",
		},
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	value, exists := environment.Variables.Get(variableName)
	require.True(t, exists)
	require.Equal(t, "main", value)
	capturedVariableName, capturedNameErr := workflow.NewVariableName("Captured.initial_branch")
	require.NoError(t, capturedNameErr)
	capturedValue, capturedExists := environment.Variables.Get(capturedVariableName)
	require.True(t, capturedExists)
	require.Equal(t, "main", capturedValue)
	kind, kindExists := environment.CaptureKindForVariable(variableName)
	require.True(t, kindExists)
	require.Equal(t, workflow.CaptureKindBranch, kind)
}

func TestHandleBranchSwitchActionCapturesOriginalBranchBeforeSwitch(t *testing.T) {
	executor := &statefulBranchCaptureExecutor{currentBranch: "feature/local-work"}
	reporter := &recordingReporter{}
	variableName, nameErr := workflow.NewVariableName("initial_branch")
	require.NoError(t, nameErr)

	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)

	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
		Variables:         workflow.NewVariableStore(),
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			RemoteDefaultBranch: "master",
		},
	}
	parameters := map[string]any{
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		"capture": map[string]any{
			"name":  "initial_branch",
			"value": "branch",
		},
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	value, exists := environment.Variables.Get(variableName)
	require.True(t, exists)
	require.Equal(t, "feature/local-work", value)
	require.Equal(t, "master", executor.currentBranch)
}

func TestHandleBranchSwitchActionCapturesCommit(t *testing.T) {
	executor := &branchCaptureExecutor{}
	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Variables:         workflow.NewVariableStore(),
	}
	repository := &workflow.RepositoryState{Path: "/tmp/project"}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/gitignore",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		"capture": map[string]any{
			"name":  "initial_commit",
			"value": "commit",
		},
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	name, _ := workflow.NewVariableName("initial_commit")
	value, exists := environment.Variables.Get(name)
	require.True(t, exists)
	require.Equal(t, "abcd1234", value)
	capturedVariableName, capturedNameErr := workflow.NewVariableName("Captured.initial_commit")
	require.NoError(t, capturedNameErr)
	capturedValue, capturedExists := environment.Variables.Get(capturedVariableName)
	require.True(t, capturedExists)
	require.Equal(t, "abcd1234", capturedValue)
	kind, kindExists := environment.CaptureKindForVariable(name)
	require.True(t, kindExists)
	require.Equal(t, workflow.CaptureKindCommit, kind)
}

func TestHandleBranchSwitchActionCaptureRespectsOverwrite(t *testing.T) {
	executor := &branchCaptureExecutor{}
	reporter := &recordingReporter{}
	variableName, nameErr := workflow.NewVariableName("initial_branch")
	require.NoError(t, nameErr)
	capturedVariableName, capturedNameErr := workflow.NewVariableName("Captured.initial_branch")
	require.NoError(t, capturedNameErr)

	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)

	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Reporter:          reporter,
		Variables:         workflow.NewVariableStore(),
	}
	environment.StoreCaptureValue(variableName, "preserved", true)
	repository := &workflow.RepositoryState{Path: "/tmp/project"}
	parameters := map[string]any{
		taskOptionBranchName:   "feature/gitignore",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		"capture": map[string]any{
			"name":      "initial_branch",
			"value":     "branch",
			"overwrite": false,
		},
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	value, exists := environment.Variables.Get(variableName)
	require.True(t, exists)
	require.Equal(t, "preserved", value)
	sharedValue, sharedExists := environment.Variables.Get(capturedVariableName)
	require.True(t, sharedExists)
	require.Equal(t, "preserved", sharedValue)
}

func TestHandleBranchSwitchActionRestoresBranch(t *testing.T) {
	executor := &branchCaptureExecutor{}
	variableName, _ := workflow.NewVariableName("initial_branch")
	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Variables:         workflow.NewVariableStore(),
	}
	environment.Variables.Set(variableName, "develop")
	environment.RecordCaptureKind(variableName, workflow.CaptureKindBranch)
	repository := &workflow.RepositoryState{Path: "/tmp/project"}
	parameters := map[string]any{
		"restore": map[string]any{
			"from": "initial_branch",
		},
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	require.True(t, len(executor.commands) >= 3)
	foundSwitch := false
	for _, command := range executor.commands {
		if len(command.Arguments) >= 2 && command.Arguments[0] == "switch" && command.Arguments[1] == "develop" {
			foundSwitch = true
			break
		}
	}
	require.True(t, foundSwitch)
}

func TestHandleBranchSwitchActionRestoresCommit(t *testing.T) {
	executor := &branchCaptureExecutor{}
	variableName, _ := workflow.NewVariableName("initial_commit")
	gitManager, managerErr := gitrepo.NewRepositoryManager(executor)
	require.NoError(t, managerErr)
	environment := &workflow.Environment{
		GitExecutor:       executor,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
		Variables:         workflow.NewVariableStore(),
	}
	environment.Variables.Set(variableName, "deadbeef")
	environment.RecordCaptureKind(variableName, workflow.CaptureKindCommit)
	repository := &workflow.RepositoryState{Path: "/tmp/project"}
	parameters := map[string]any{
		"restore": map[string]any{
			"from":  "initial_commit",
			"value": "commit",
		},
	}

	require.NoError(t, handleBranchSwitchAction(context.Background(), environment, repository, parameters))
	foundCheckout := false
	for _, command := range executor.commands {
		if len(command.Arguments) >= 2 && command.Arguments[0] == "checkout" && command.Arguments[1] == "deadbeef" {
			foundCheckout = true
			break
		}
	}
	require.True(t, foundCheckout)
}

func TestHandleBranchSyncAction_RollbackAndSanitizationOnPRDescriptionFailure(t *testing.T) {
	gitExecutor := &strictSyncGitExecutor{
		statusOutput:  "",
		revListOutput: "1\n",
		currentBranch: "feature",
		diffOutput:    "1 file changed\n",
	}
	githubExecutor := &strictSyncGitHubExecutor{output: "[]"}
	githubClient, githubClientErr := githubcli.NewClient(githubExecutor)
	require.NoError(t, githubClientErr)
	gitManager, managerError := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, managerError)

	failingChatClient := &mockFailingChatClient{
		err: errors.New("llm proxy error: Post https://proxy.llm.internal/v2/chat?key=secret-proxy-key-12345: 500 Internal Server Error"),
	}

	environment := &workflow.Environment{
		GitExecutor:       gitExecutor,
		GitHubClient:      githubClient,
		RepositoryManager: gitManager,
		Logger:            zap.NewNop(),
		Output:            io.Discard,
		Errors:            io.Discard,
	}
	repository := &workflow.RepositoryState{
		Path: "/tmp/project",
		Inspection: audit.RepositoryInspection{
			LocalBranch:         "feature",
			FinalOwnerRepo:      "owner/project",
			RemoteDefaultBranch: strictSyncTestDefaultBranch,
		},
	}
	parameters := map[string]any{
		taskOptionBranchName:   "feature",
		taskOptionBranchRemote: shared.OriginRemoteNameConstant,
		taskOptionRequireClean: false,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptions{
			Client: failingChatClient,
			ConnectionProfiles: llmclient.ConnectionProfiles{
				LLMProxy: llmclient.LLMProxyConnectionProfile{
					Credential: "proxy-secret-token-67890",
				},
			},
		},
	}

	syncErr := handleBranchSyncAction(context.Background(), environment, repository, parameters)
	require.Error(t, syncErr)
	assert.Contains(t, syncErr.Error(), "strict sync pull request description.llm:")
	assert.NotContains(t, syncErr.Error(), "secret-proxy-key-12345")
	assert.NotContains(t, syncErr.Error(), "proxy-secret-token-67890")
	assert.Contains(t, syncErr.Error(), "key=[REDACTED]")

	recordedCommands := recordedGitCommands(gitExecutor.commands)
	require.NotContains(t, recordedCommands, "push origin feature")
	githubCommands := recordedGitCommands(githubExecutor.commands)
	require.NotContains(t, githubCommands, "pr create")
}
