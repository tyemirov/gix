package syncflow

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
	flagutils "github.com/tyemirov/gix/internal/utils/flags"
	rootutils "github.com/tyemirov/gix/internal/utils/roots"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/gix/pkg/taskrunner"
)

const (
	commandUseNameConstant         = "sync"
	commandUsageTemplateConstant   = commandUseNameConstant + " [remote-url|branch]"
	commandExampleTemplateConstant = `  gix sync
  gix sync trunk
  gix sync feature/new-branch
  gix sync https://github.com/OWNER/REPO.git`
	commandShortDescriptionConstant = "Pull and push a branch, commit pending work, and open pull requests when needed"
	commandLongDescriptionConstant  = "Pass a remote URL to clone into the current directory when it is empty or to verify the current repository's origin.\n\n" +
		"sync synchronizes a Git branch with its remote. " +
		"When a branch is specified, sync uses that branch. Without a branch argument on the default branch, sync creates a new branch only when there are uncommitted changes or unpublished local commits. Otherwise, sync updates the current branch. " +
		"Branch names and default-branch status add no other special behavior. Sync pulls the latest remote changes, merges pending work into the selected branch, commits the result, and pushes that branch. The selected branch stays active. " +
		"A GitHub push rejection preserves the local commits and selected branch. Sync reports the rejection, suggests removing branch protection or opening a new pull request, and returns a nonzero exit code. " +
		"A missing explicit branch starts at the current HEAD. Pull-request metadata resolves merged parents to their current base for later publication. A rejected parent push preserves child work locally and defers child publication. " +
		"Dirty work is clustered and described with the configured LLM provider. Each dirty-cluster request checkpoints the active checkout, HEAD, staged paths, and exact semantic index state, including ownership flags and intent-to-add entries, before waiting for the model. After the model returns, Gix holds the exact worktree index lock while rechecking ownership and commits only a private copy of that validated index. A concurrent checkout or index change stops before commit and preserves the outside state plus transaction snapshots under SYNC_SWITCH_HANDOFF; stop the other writer before retrying. Dirty auto-commit is rejected on a known-merged branch; use --stash to preserve that work through the merged handoff before creating a new review branch. " +
		"Before fetch or content, index, ref, or checkout mutation, strict sync validates live worktree ownership, repairs only missing canonical Git links, then resolves exact per-worktree administrative paths and rejects operator-owned merge, revert, cherry-pick, rebase, apply-mailbox, bisect, sequencer, or unmerged-index state; ordinary refs with administrative names do not count. " +
		"The strict-sync transaction snapshots the caller and target sibling checkout, commit, index, tracked files, untracked files, stashes, and topology, then journals only refs and worktrees it mutates. A local operation failure before publication restores that owned state without rewinding unrelated refs. A GitHub push rejection does not start rollback. An actual remote ref update or pull-request creation marks publication, after which failure preserves the published recovery state and reports a handoff. Invocation-owned stashes are restored with their index and validated before SYNCED is reported. " +
		"When a strict-sync merge conflicts, sync constructs unchanged regions and independent line changes locally. Identical sides and changes on one side resolve directly. A text conflict without markers requires an explicit OURS or THEIRS file selection. Binary and linked-path conflicts require explicit Git resolution. Overlapping changes require JSON decisions that select exact source bytes or combine compatible changes. Every two-sided candidate requires a separate semantic audit. The audit evaluates only defects that the merge creates. Read context includes complete small files, affected issue records, or surrounding source lines. The model can request complete file context or report unresolved intent. Each region permits four provider requests across decisions, audits, and context expansion. Repeated rejected candidates and provider failures stop semantic repair. Complete Go, JSON, and YAML files pass syntax checks before staging, unless a source already fails the same check. Issue trackers reject duplicate identifiers that the merge introduces. The existing transaction restores local state before publication when resolution of a merge fails. When only files from --stash stay unresolved, sync keeps the updated branch, every other restored file, and the stash, then reports SYNC_SWITCH_HANDOFF with a nonzero exit code. " +
		"Sync never rebases or force-pushes. When sync creates a pull request, the body is generated from the branch diff unless --body or sync.pull_request.body supplies explicit text; title defaults to the branch unless --title or sync.pull_request.title supplies it."
	missingBranchMessageConstant            = "unable to determine branch; provide a branch argument or configure a default branch"
	syncCreatedSuffixConstant               = " (created)"
	stashFlagNameConstant                   = "stash"
	stashFlagDescriptionConstant            = "Stash local changes before syncing"
	commitFlagNameConstant                  = "commit"
	commitFlagDescriptionConstant           = "Commit local changes before syncing (default dirty-sync behavior)"
	requireCleanFlagNameConstant            = "require-clean"
	requireCleanFlagDescriptionConstant     = "Require a clean worktree instead of auto-committing dirty work"
	pullRequestTitleFlagNameConstant        = taskOptionPullRequestTitle
	pullRequestTitleFlagDescriptionConstant = "Set the title for a sync-created pull request"
	pullRequestBodyFlagNameConstant         = taskOptionPullRequestBody
	pullRequestBodyFlagDescriptionConstant  = "Set the body for a sync-created pull request"
	conflictingRecoveryFlagsMessageConstant = "use at most one of --stash or --commit"
	remoteTargetExtraArgsMessage            = "remote sync target does not accept repository root arguments"
	remoteTargetDirtyDirectoryMessage       = "remote sync target requires an empty directory when cloning"
	remoteTargetMismatchTemplate            = "workspace origin %q does not match requested remote %q"
	remoteTargetClonedTemplate              = "CLONED: %s\n"
	remoteTargetAttachedTemplate            = "ATTACHED: %s\n"
)

// LoggerProvider yields a zap logger instance.
type LoggerProvider func() *zap.Logger

// CommandBuilder assembles the sync command.
type CommandBuilder struct {
	LoggerProvider               LoggerProvider
	GitExecutor                  shared.GitExecutor
	HumanReadableLoggingProvider func() bool
	ConfigurationProvider        func() CommandConfiguration
	Discoverer                   shared.RepositoryDiscoverer
	GitManager                   shared.GitRepositoryManager
	GitHubResolver               shared.GitHubMetadataResolver
	FileSystem                   shared.FileSystem
	PrompterFactory              func(*cobra.Command) shared.ConfirmationPrompter
	TaskRunnerFactory            func(workflow.Dependencies) TaskRunnerExecutor
}

// Build constructs the sync command.
func (builder *CommandBuilder) Build() (*cobra.Command, error) {
	command := &cobra.Command{
		Use:     commandUsageTemplateConstant,
		Short:   commandShortDescriptionConstant,
		Long:    commandLongDescriptionConstant,
		RunE:    builder.run,
		Args:    cobra.ArbitraryArgs,
		Example: commandExampleTemplateConstant,
	}

	flagutils.AddToggleFlag(command.Flags(), nil, stashFlagNameConstant, "", false, stashFlagDescriptionConstant)
	flagutils.AddToggleFlag(command.Flags(), nil, commitFlagNameConstant, "", false, commitFlagDescriptionConstant)
	flagutils.AddToggleFlag(command.Flags(), nil, requireCleanFlagNameConstant, "", false, requireCleanFlagDescriptionConstant)
	command.Flags().String(pullRequestTitleFlagNameConstant, "", pullRequestTitleFlagDescriptionConstant)
	command.Flags().String(pullRequestBodyFlagNameConstant, "", pullRequestBodyFlagDescriptionConstant)

	return command, nil
}

func (builder *CommandBuilder) run(command *cobra.Command, arguments []string) error {
	configuration := builder.resolveConfiguration()

	executionFlags, executionFlagsAvailable := flagutils.ResolveExecutionFlags(command)

	explicitBranch, configuredFallbackBranch, remainingArgs := builder.resolveBranchName(arguments, configuration)

	stashRequested := configuration.StashChanges
	commitRequested := configuration.CommitChanges
	requireClean := configuration.RequireClean
	pullRequestTitle := strings.TrimSpace(configuration.PullRequest.Title)
	pullRequestBody := strings.TrimSpace(configuration.PullRequest.Body)

	if command != nil {
		if flagValue, err := command.Flags().GetBool(stashFlagNameConstant); err == nil && command.Flags().Changed(stashFlagNameConstant) {
			stashRequested = flagValue
		}
		if flagValue, err := command.Flags().GetBool(commitFlagNameConstant); err == nil && command.Flags().Changed(commitFlagNameConstant) {
			commitRequested = flagValue
		}
		if flagValue, err := command.Flags().GetBool(requireCleanFlagNameConstant); err == nil && command.Flags().Changed(requireCleanFlagNameConstant) {
			requireClean = flagValue
		}
		if flagValue, err := command.Flags().GetString(pullRequestTitleFlagNameConstant); err == nil && command.Flags().Changed(pullRequestTitleFlagNameConstant) {
			pullRequestTitle = strings.TrimSpace(flagValue)
		}
		if flagValue, err := command.Flags().GetString(pullRequestBodyFlagNameConstant); err == nil && command.Flags().Changed(pullRequestBodyFlagNameConstant) {
			pullRequestBody = strings.TrimSpace(flagValue)
		}
	}

	if stashRequested && commitRequested {
		return errors.New(conflictingRecoveryFlagsMessageConstant)
	}

	remoteName := strings.TrimSpace(configuration.RemoteName)
	if executionFlagsAvailable && executionFlags.RemoteSet {
		overridden := strings.TrimSpace(executionFlags.Remote)
		if len(overridden) > 0 {
			remoteName = overridden
		}
	}

	dependencyResult, dependencyError := taskrunner.BuildDependencies(
		taskrunner.DependenciesConfig{
			LoggerProvider:               builder.LoggerProvider,
			HumanReadableLoggingProvider: builder.HumanReadableLoggingProvider,
			RepositoryDiscoverer:         builder.Discoverer,
			GitExecutor:                  builder.GitExecutor,
			GitRepositoryManager:         builder.GitManager,
			GitHubResolver:               builder.GitHubResolver,
			FileSystem:                   builder.FileSystem,
			PrompterFactory:              builder.PrompterFactory,
		},
		taskrunner.DependenciesOptions{
			Command: command,
			Output:  command.OutOrStdout(),
			Errors:  command.ErrOrStderr(),
		},
	)
	if dependencyError != nil {
		return dependencyError
	}
	dependencyResult.Workflow.SuppressOperationFailureOutput = true

	if remoteURL, remoteTarget := resolveRemoteTarget(command, dependencyResult.GitExecutor, explicitBranch); remoteTarget {
		if len(remainingArgs) > 0 {
			return errors.New(remoteTargetExtraArgsMessage)
		}
		return syncRemoteTarget(command, dependencyResult.GitExecutor, remoteURL)
	}

	repositoryRoots, rootsError := rootutils.Resolve(command, remainingArgs, configuration.RepositoryRoots)
	if rootsError != nil {
		return rootsError
	}

	taskRunner := resolveTaskRunner(builder.TaskRunnerFactory, dependencyResult.Workflow)

	taskBranchLabel := strings.TrimSpace(explicitBranch)
	if len(taskBranchLabel) == 0 {
		taskBranchLabel = strings.TrimSpace(configuredFallbackBranch)
	}
	taskName := fmt.Sprintf("Sync %s", taskBranchLabel)
	if len(taskBranchLabel) == 0 {
		taskName = "Sync current branch"
	}

	taskDefinition := NewSyncTask(taskName, SyncTaskOptions{
		Branch: explicitBranch, ConfiguredBranch: configuredFallbackBranch, Remote: remoteName,
		RequireClean: requireClean, Stash: stashRequested, Commit: commitRequested,
		CommitMessage: configuration.CommitMessage,
		NoticeWriter:  command.ErrOrStderr(),
		PullRequest:   PullRequestConfiguration{Title: pullRequestTitle, Body: pullRequestBody},
	})

	assumeYes := false
	if executionFlagsAvailable {
		assumeYes = executionFlags.AssumeYes
	}
	runtimeOptions := workflow.RuntimeOptions{
		AssumeYes: assumeYes,
	}

	_, runErr := taskRunner.Run(
		command.Context(),
		repositoryRoots,
		[]workflow.TaskDefinition{taskDefinition},
		runtimeOptions,
	)
	return runErr
}

func (builder *CommandBuilder) resolveConfiguration() CommandConfiguration {
	if builder.ConfigurationProvider == nil {
		return DefaultCommandConfiguration()
	}
	return builder.ConfigurationProvider().Sanitize()
}

func (builder *CommandBuilder) resolveBranchName(arguments []string, configuration CommandConfiguration) (string, string, []string) {
	remaining := arguments
	if len(remaining) > 0 {
		branch := strings.TrimSpace(remaining[0])
		return branch, strings.TrimSpace(configuration.DefaultBranch), remaining[1:]
	}

	return "", strings.TrimSpace(configuration.DefaultBranch), remaining
}

func resolveRemoteTarget(command *cobra.Command, executor shared.GitExecutor, target string) (string, bool) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", false
	}
	if remoteURL, ok := remoteURLFromExplicitTarget(trimmed); ok {
		return remoteURL, true
	}
	if ownerRepositoryURL, ok := remoteURLFromOwnerRepository(trimmed); ok && !commandDirectoryIsGitWorktree(command, executor) {
		return ownerRepositoryURL, true
	}
	return "", false
}

func remoteURLFromExplicitTarget(target string) (string, bool) {
	lowered := strings.ToLower(strings.TrimSpace(target))
	switch {
	case strings.HasPrefix(lowered, "https://"):
		return target, true
	case strings.HasPrefix(lowered, "http://"):
		return target, true
	case strings.HasPrefix(lowered, "ssh://"):
		return target, true
	case strings.HasPrefix(lowered, "git@"):
		return target, true
	case strings.HasSuffix(lowered, ".git") && strings.Contains(lowered, "/"):
		return target, true
	default:
		return "", false
	}
}

func remoteURLFromOwnerRepository(target string) (string, bool) {
	if branchLikeTarget(target) {
		return "", false
	}
	ownerRepository, err := shared.NewOwnerRepository(target)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("https://github.com/%s.git", ownerRepository.String()), true
}

func branchLikeTarget(target string) bool {
	segments := strings.Split(strings.TrimSpace(target), "/")
	if len(segments) < 2 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(segments[0])) {
	case "feature", "improvement", "bugfix", "maintenance", "blocked", "chore", "fix", "hotfix", "release", "dependabot", "renovate":
		return true
	default:
		return false
	}
}

func commandDirectoryIsGitWorktree(command *cobra.Command, executor shared.GitExecutor) bool {
	workingDirectory, err := os.Getwd()
	if err != nil {
		return false
	}
	if executor == nil {
		return false
	}
	result, executionErr := executor.ExecuteGit(command.Context(), execshellDetails([]string{"rev-parse", "--is-inside-work-tree"}, workingDirectory))
	return executionErr == nil && strings.TrimSpace(result.StandardOutput) == "true"
}

func syncRemoteTarget(command *cobra.Command, executor shared.GitExecutor, remoteURL string) error {
	if executor == nil {
		return ErrGitExecutorNotConfigured
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return err
	}
	root, worktreeErr := executor.ExecuteGit(command.Context(), execshellDetails([]string{"rev-parse", "--show-toplevel"}, workingDirectory))
	if worktreeErr == nil {
		originResult, originErr := executor.ExecuteGit(command.Context(), execshellDetails([]string{"remote", "get-url", defaultRemoteNameConstant}, workingDirectory))
		if originErr != nil {
			return originErr
		}
		originURL := strings.TrimSpace(originResult.StandardOutput)
		if normalizeRemoteURL(originURL) != normalizeRemoteURL(remoteURL) {
			return fmt.Errorf(remoteTargetMismatchTemplate, originURL, remoteURL)
		}
		repositoryURL, linkErr := syncRepositoryURL(originURL, strings.TrimRight(root.StandardOutput, "\r\n"))
		if linkErr != nil {
			return linkErr
		}
		fmt.Fprintf(command.OutOrStdout(), remoteTargetAttachedTemplate, repositoryURL)
		return nil
	}

	entries, readErr := os.ReadDir(workingDirectory)
	if readErr != nil {
		return readErr
	}
	if len(entries) > 0 {
		return errors.New(remoteTargetDirtyDirectoryMessage)
	}
	repositoryURL, linkErr := syncRepositoryURL(remoteURL, workingDirectory)
	if linkErr != nil {
		return linkErr
	}
	if _, cloneErr := executor.ExecuteGit(command.Context(), execshellDetails([]string{"clone", remoteURL, "."}, workingDirectory)); cloneErr != nil {
		return cloneErr
	}
	fmt.Fprintf(command.OutOrStdout(), remoteTargetClonedTemplate, repositoryURL)
	return nil
}

// The SCP separator follows the complete host, including any bracketed IPv6 address.
var syncSCPRemote = regexp.MustCompile(`^(?:[^@/:]+@)?(\[[^]/]+\]|[^@/:]+):(.*)$`)

// Git decodes valid percent escapes in file URLs and treats other path characters literally.
var syncFileURLTokens = regexp.MustCompile(`%[[:xdigit:]]{2}|[%?#]`)

// syncRepositoryURL converts the selected Git transport to a link suitable for display.
func syncRepositoryURL(remote, directory string) (string, error) {
	remote = strings.TrimSpace(remote)
	if !strings.Contains(remote, "://") {
		scp := syncSCPRemote.FindStringSubmatch(remote)
		if scp == nil || filepath.VolumeName(remote) != "" {
			if !filepath.IsAbs(remote) {
				remote = filepath.Join(directory, remote)
			}
			return syncLocalRepositoryURL(filepath.ToSlash(remote)), nil
		}
		return (&url.URL{Scheme: "https", Host: scp[1], Path: syncRepositoryWebPath(scp[2])}).String(), nil
	}
	if strings.HasPrefix(remote, "file://") {
		remote = syncFileURLTokens.ReplaceAllStringFunc(remote, func(token string) string {
			if len(token) == 1 {
				return url.PathEscape(token)
			}
			return token
		})
	}
	link, err := url.Parse(remote)
	if err != nil {
		return "", errors.New("invalid repository link")
	}
	link.User = nil
	link.RawQuery = ""
	link.ForceQuery = false
	link.Fragment = ""
	if link.Scheme != "file" {
		if link.Scheme == "ssh" || link.Scheme == "git" {
			link.Scheme = "https"
			link.Host = strings.TrimSuffix(link.Host, ":"+link.Port())
		}
		link.Path = syncRepositoryWebPath(link.Path)
	}
	return link.String(), nil
}

func syncRepositoryWebPath(path string) string {
	return strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
}

func syncLocalRepositoryURL(slashPath string) string {
	var host string
	if networkPath, networkShare := strings.CutPrefix(slashPath, "//"); networkShare {
		host, slashPath, _ = strings.Cut(networkPath, "/")
	}
	return (&url.URL{Scheme: "file", Host: host, Path: "/" + strings.TrimPrefix(slashPath, "/")}).String()
}

func normalizeRemoteURL(raw string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), ".git")
	trimmed = strings.TrimPrefix(trimmed, "ssh://git@github.com/")
	trimmed = strings.TrimPrefix(trimmed, "git@github.com:")
	trimmed = strings.TrimPrefix(trimmed, "https://github.com/")
	trimmed = strings.TrimPrefix(trimmed, "http://github.com/")
	return strings.ToLower(strings.Trim(trimmed, "/"))
}

func execshellDetails(arguments []string, workingDirectory string) execshell.CommandDetails {
	return execshell.CommandDetails{
		Arguments:        arguments,
		WorkingDirectory: workingDirectory,
		EnvironmentVariables: map[string]string{
			gitTerminalPromptEnvironmentNameConstant: gitTerminalPromptEnvironmentDisableValue,
		},
	}
}
