package history

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/tyemirov/gix/internal/execshell"
	repoerrors "github.com/tyemirov/gix/internal/repos/errors"
	"github.com/tyemirov/gix/internal/repos/shared"
)

const (
	gitIgnoreFileName              = ".gitignore"
	gitCommitMessage               = "chore: ignore purged paths"
	skipMessageTemplate            = "HISTORY-SKIP: %s (no matching history for %s)\n"
	successMessageTemplate         = "HISTORY-PURGE: %s removed=%s remote=%s push=%t restore=%t push_missing=%t\n"
	pathsRequiredErrorMessage      = "history purge requires at least one path"
	gitFilterRepoSubcommand        = "filter-repo"
	gitRemoteSubcommand            = "remote"
	gitRemoteAddSubcommand         = "add"
	gitPushSubcommand              = "push"
	gitForceFlag                   = "--force"
	gitAtomicFlag                  = "--atomic"
	gitNoFollowTagsFlag            = "--no-follow-tags"
	gitPorcelainFlag               = "--porcelain"
	gitAllFlag                     = "--all"
	gitTagsFlag                    = "--tags"
	gitFetchSubcommand             = "fetch"
	gitPruneFlag                   = "--prune"
	gitForEachRefSubcommand        = "for-each-ref"
	gitFormatFlag                  = "--format=%(refname)"
	gitUpstreamFormatFlag          = "--format=%(upstream:short)"
	gitRefsHeadsPrefix             = "refs/heads/"
	gitRefsRemotesPrefix           = "refs/remotes/"
	gitUpdateRefSubcommand         = "update-ref"
	gitDeleteFlag                  = "-d"
	gitReflogExpireSubcommand      = "reflog"
	gitReflogExpireCommand         = "expire"
	gitReflogExpireNowFlag         = "--expire=now"
	gitReflogExpireUnreachableFlag = "--expire-unreachable=now"
	gitReflogExpireAllFlag         = "--all"
	gitGCSubcommand                = "gc"
	gitGCPruneNowFlag              = "--prune=now"
	gitGCAggressiveFlag            = "--aggressive"
	gitShowRefSubcommand           = "show-ref"
	gitQuietFlag                   = "--quiet"
	gitBranchSubcommand            = "branch"
	gitSetUpstreamFlag             = "--set-upstream-to"
	gitRevParseSubcommand          = "rev-parse"
	gitRevParseUpstreamArg         = "--abbrev-ref"
	gitRevParseSymbolicArg         = "--symbolic-full-name"
	gitRevParseUpstreamReference   = "@{u}"
)

// Dependencies captures collaborators required to purge repository history.
type Dependencies struct {
	GitExecutor       shared.GitExecutor
	RepositoryManager shared.GitRepositoryManager
	FileSystem        shared.FileSystem
	Output            io.Writer
}

// PublicationError records the confirmed remote updates before publication stopped.
type PublicationError struct {
	RemoteName        string
	BranchesPublished bool
	TagsPublished     bool
	// ConfirmedChangedRefs lists destination refs Git reported as changed by the push.
	ConfirmedChangedRefs []string
	Cause                error
	unconfirmedGroup     string
}

// Error describes the completed publication steps and the remaining failure.
func (failure PublicationError) Error() string {
	status := fmt.Sprintf("history publication remote=%s branches_published=%t tags_published=%t confirmed_changed_refs=%q", failure.RemoteName, failure.BranchesPublished, failure.TagsPublished, failure.ConfirmedChangedRefs)
	if failure.unconfirmedGroup != "" {
		status += fmt.Sprintf(". Git did not confirm the remote outcome for the %s group", failure.unconfirmedGroup)
	}
	return fmt.Sprintf("%s: %v", status, failure.Cause)
}

// Unwrap exposes the failed publication boundary.
func (failure PublicationError) Unwrap() error { return failure.Cause }

// Executor orchestrates history removal using git-filter-repo.
type Executor struct {
	dependencies Dependencies
}

// NewExecutor constructs an Executor using the provided dependencies.
func NewExecutor(dependencies Dependencies) Executor {
	return Executor{dependencies: dependencies}
}

// Execute rewrites repository history according to the provided options.
func (executor Executor) Execute(ctx context.Context, options Options) (resultErr error) {
	if executor.dependencies.GitExecutor == nil || executor.dependencies.RepositoryManager == nil || executor.dependencies.FileSystem == nil {
		return repoerrors.Wrap(
			repoerrors.OperationHistoryPurge,
			options.repositoryPathString(),
			repoerrors.ErrExecutorDependenciesMissing,
			errors.New("history purge requires git executor, repository manager, and filesystem"),
		)
	}

	repositoryPath := options.repositoryPathString()
	paths := options.pathStrings()
	requestedRemote := ""
	if options.remoteName != nil {
		requestedRemote = options.remoteName.String()
	}
	remoteName, savedRemoteURL, remoteError := executor.prepareRemote(ctx, repositoryPath, requestedRemote)
	if remoteError != nil {
		return repoerrors.Wrap(repoerrors.OperationHistoryPurge, repositoryPath, repoerrors.ErrHistoryRestoreFailed, remoteError)
	}
	joinedPaths := strings.Join(paths, ",")

	if len(strings.TrimSpace(remoteName)) > 0 {
		if err := executor.fetchRemoteRefs(ctx, repositoryPath, remoteName); err != nil {
			return repoerrors.Wrap(
				repoerrors.OperationHistoryPurge,
				repositoryPath,
				repoerrors.ErrFetchFailed,
				err,
			)
		}
	}

	if err := executor.ensureGitIgnore(ctx, repositoryPath, paths); err != nil {
		return repoerrors.Wrap(
			repoerrors.OperationHistoryPurge,
			repositoryPath,
			repoerrors.ErrHistoryGitIgnoreUpdateFailed,
			err,
		)
	}

	hasHistory, historyError := executor.pathsInHistory(ctx, repositoryPath, paths)
	if historyError != nil {
		return repoerrors.Wrap(
			repoerrors.OperationHistoryPurge,
			repositoryPath,
			repoerrors.ErrHistoryInspectionFailed,
			historyError,
		)
	}
	if !hasHistory {
		executor.printf(skipMessageTemplate, repositoryPath, joinedPaths)
		return nil
	}

	remoteRestored := false
	defer func() {
		if remoteRestored {
			return
		}
		cleanupContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if restoreError := executor.restoreRemote(cleanupContext, repositoryPath, remoteName, savedRemoteURL); restoreError != nil {
			resultErr = errors.Join(resultErr, repoerrors.Wrap(repoerrors.OperationHistoryPurge, repositoryPath, repoerrors.ErrHistoryRestoreFailed, restoreError))
		}
	}()
	if err := executor.runFilterRepo(ctx, repositoryPath, paths); err != nil {
		return repoerrors.Wrap(
			repoerrors.OperationHistoryPurge,
			repositoryPath,
			repoerrors.ErrHistoryRewriteFailed,
			err,
		)
	}

	if err := executor.restoreRemote(ctx, repositoryPath, remoteName, savedRemoteURL); err != nil {
		return repoerrors.Wrap(repoerrors.OperationHistoryPurge, repositoryPath, repoerrors.ErrHistoryRestoreFailed, err)
	}
	remoteRestored = true
	if err := executor.cleanupFilterRepo(ctx, repositoryPath); err != nil {
		return repoerrors.Wrap(
			repoerrors.OperationHistoryPurge,
			repositoryPath,
			repoerrors.ErrHistoryRewriteFailed,
			err,
		)
	}

	if options.push && len(strings.TrimSpace(remoteName)) > 0 {
		if err := executor.forcePush(ctx, repositoryPath, remoteName, savedRemoteURL); err != nil {
			return repoerrors.Wrap(
				repoerrors.OperationHistoryPurge,
				repositoryPath,
				repoerrors.ErrHistoryPushFailed,
				err,
			)
		}
	}

	if options.restore && len(strings.TrimSpace(remoteName)) > 0 {
		if err := executor.restoreUpstreams(ctx, repositoryPath, remoteName, savedRemoteURL, options.pushMissing); err != nil {
			return repoerrors.Wrap(
				repoerrors.OperationHistoryPurge,
				repositoryPath,
				repoerrors.ErrHistoryRestoreFailed,
				err,
			)
		}
	}

	executor.printf(successMessageTemplate, repositoryPath, joinedPaths, remoteName, options.push, options.restore, options.pushMissing)
	return nil
}

func (executor Executor) ensureGitIgnore(ctx context.Context, repositoryPath string, paths []string) error {
	filePath := filepath.Join(repositoryPath, gitIgnoreFileName)
	existingContent, readError := executor.dependencies.FileSystem.ReadFile(filePath)
	if readError != nil && !errors.Is(readError, fs.ErrNotExist) {
		return readError
	}

	lineSet := map[string]struct{}{}
	orderedLines := make([]string, 0)
	updated := false

	if len(existingContent) > 0 {
		for _, line := range strings.Split(string(existingContent), "\n") {
			trimmed := strings.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			if _, exists := lineSet[trimmed]; exists {
				continue
			}
			lineSet[trimmed] = struct{}{}
			orderedLines = append(orderedLines, trimmed)
		}
	}

	for _, pathEntry := range paths {
		if _, exists := lineSet[pathEntry]; exists {
			continue
		}
		lineSet[pathEntry] = struct{}{}
		orderedLines = append(orderedLines, pathEntry)
		updated = true
	}

	if !updated {
		return nil
	}

	contents := strings.Join(orderedLines, "\n") + "\n"

	if writeError := executor.dependencies.FileSystem.WriteFile(filePath, []byte(contents), 0o644); writeError != nil {
		return writeError
	}

	if _, err := executor.executeGit(ctx, repositoryPath, "add", gitIgnoreFileName); err != nil {
		return err
	}
	_, commitError := executor.executeGit(ctx, repositoryPath, "commit", "-m", gitCommitMessage)
	return commitError
}

func (executor Executor) pathsInHistory(ctx context.Context, repositoryPath string, paths []string) (bool, error) {
	for _, pathEntry := range paths {
		result, err := executor.executeGit(ctx, repositoryPath, "rev-list", "--all", "--", pathEntry)
		if err == nil {
			if len(strings.TrimSpace(result.StandardOutput)) > 0 {
				return true, nil
			}
			continue
		}
		return false, err
	}
	return false, nil
}

func (executor Executor) runFilterRepo(ctx context.Context, repositoryPath string, paths []string) error {
	commandArguments := []string{gitFilterRepoSubcommand}
	for _, pathEntry := range paths {
		commandArguments = append(commandArguments, "--path", pathEntry)
	}
	commandArguments = append(commandArguments, "--invert-paths", "--prune-empty", "always", "--force")
	_, err := executor.executeGit(ctx, repositoryPath, commandArguments...)
	return err
}

func (executor Executor) cleanupFilterRepo(ctx context.Context, repositoryPath string) error {
	listResult, err := executor.executeGit(ctx, repositoryPath, gitForEachRefSubcommand, gitFormatFlag, "refs/filter-repo/")
	if err != nil {
		return err
	}
	refLines := strings.Split(strings.TrimSpace(listResult.StandardOutput), "\n")
	for _, ref := range refLines {
		trimmed := strings.TrimSpace(ref)
		if len(trimmed) == 0 {
			continue
		}
		if _, updateErr := executor.executeGit(ctx, repositoryPath, gitUpdateRefSubcommand, gitDeleteFlag, trimmed); updateErr != nil {
			return updateErr
		}
	}
	return executor.postRewriteHousekeeping(ctx, repositoryPath)
}

func (executor Executor) postRewriteHousekeeping(ctx context.Context, repositoryPath string) error {
	if _, err := executor.executeGit(ctx, repositoryPath, gitReflogExpireSubcommand, gitReflogExpireCommand, gitReflogExpireNowFlag, gitReflogExpireUnreachableFlag, gitReflogExpireAllFlag); err != nil {
		return err
	}
	if _, err := executor.executeGit(ctx, repositoryPath, gitGCSubcommand, gitGCPruneNowFlag, gitGCAggressiveFlag); err != nil {
		return err
	}
	return nil
}

func (executor Executor) fetchRemoteRefs(ctx context.Context, repositoryPath string, remoteName string) error {
	_, err := executor.executeGit(ctx, repositoryPath, gitFetchSubcommand, gitPruneFlag, gitTagsFlag, remoteName)
	return err
}

func (executor Executor) restoreRemote(ctx context.Context, repositoryPath string, remoteName string, remoteURL string) error {
	remoteList, err := executor.executeGit(ctx, repositoryPath, gitRemoteSubcommand)
	if err != nil {
		return fmt.Errorf("inspect remotes after history rewrite: %w", err)
	}
	for _, existing := range strings.Fields(remoteList.StandardOutput) {
		if existing == remoteName {
			currentURL, err := executor.dependencies.RepositoryManager.GetRemoteURL(ctx, repositoryPath, remoteName)
			if err != nil {
				return fmt.Errorf("verify restored remote %q: %w", remoteName, err)
			}
			if currentURL != remoteURL {
				return fmt.Errorf("remote %q changed during history rewrite; preserve its current configuration", remoteName)
			}
			return executor.verifyRemoteDestinations(ctx, repositoryPath, remoteName, remoteURL)
		}
	}
	if _, err := executor.executeGit(ctx, repositoryPath, gitRemoteSubcommand, gitRemoteAddSubcommand, remoteName, remoteURL); err != nil {
		return fmt.Errorf("restore remote %q after history rewrite; local rewritten commits remain available: %w", remoteName, err)
	}
	return executor.verifyRemoteDestinations(ctx, repositoryPath, remoteName, remoteURL)
}

func (executor Executor) forcePush(ctx context.Context, repositoryPath string, remoteName string, expectedURL string) error {
	result := PublicationError{RemoteName: remoteName}
	for _, group := range []struct {
		name, flag string
		published  *bool
	}{
		{name: "branch", flag: gitAllFlag, published: &result.BranchesPublished},
		{name: "tag", flag: gitTagsFlag, published: &result.TagsPublished},
	} {
		if err := executor.verifyRemoteDestinations(ctx, repositoryPath, remoteName, expectedURL); err != nil {
			result.Cause = err
			return result
		}
		pushResult, err := executor.dependencies.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments:            []string{gitPushSubcommand, gitForceFlag, gitAtomicFlag, gitNoFollowTagsFlag, gitPorcelainFlag, group.flag, remoteName},
			WorkingDirectory:     repositoryPath,
			EnvironmentVariables: map[string]string{"LC_ALL": "C"},
		})
		var commandFailure execshell.CommandFailedError
		if errors.As(err, &commandFailure) {
			pushResult = commandFailure.Result
		}
		changedRefs, failureExplained := parseRefPushStatus(pushResult.StandardOutput)
		result.ConfirmedChangedRefs = append(result.ConfirmedChangedRefs, changedRefs...)
		if err != nil {
			result.Cause = err
			if !failureExplained {
				result.unconfirmedGroup = group.name
			}
			return result
		}
		*group.published = true
	}
	return nil
}

func parseRefPushStatus(output string) (changedRefs []string, failureExplained bool) {
	const refPrefix = "refs/"
	var rejected, incomplete bool
	for output != "" {
		line, rest, terminated := strings.Cut(output, "\n")
		if !terminated {
			incomplete = true
			break
		}
		output = rest
		line = strings.TrimSuffix(line, "\r")
		if line == "" || line == "Done" || strings.HasPrefix(line, "To ") {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 || fields[2] == "" {
			incomplete = true
			continue
		}
		_, destination, found := strings.Cut(fields[1], ":")
		if !found || !strings.HasPrefix(destination, refPrefix) || destination == refPrefix || strings.ContainsAny(destination, "\x00\r :") {
			incomplete = true
			continue
		}
		switch fields[0] {
		case " ", "+", "*", "-":
			changedRefs = append(changedRefs, destination)
		case "=":
		case "!":
			reason, _, _ := strings.Cut(fields[2], " (")
			if reason == "[rejected]" || reason == "[remote rejected]" {
				rejected = true
			} else {
				incomplete = true
			}
		default:
			incomplete = true
		}
	}
	return changedRefs, rejected && !incomplete
}

func (executor Executor) verifyRemoteDestinations(ctx context.Context, repositoryPath string, remoteName string, expectedURL string) error {
	for _, arguments := range [][]string{{"remote", "get-url", "--all", remoteName}, {"remote", "get-url", "--push", "--all", remoteName}} {
		result, err := executor.executeGit(ctx, repositoryPath, arguments...)
		if err != nil {
			return fmt.Errorf("inspect history remote %q endpoints: %w", remoteName, err)
		}
		endpoints := strings.Split(strings.TrimSuffix(result.StandardOutput, "\n"), "\n")
		if len(endpoints) != 1 || endpoints[0] == "" {
			return fmt.Errorf("history remote %q requires exactly one fetch and one push endpoint", remoteName)
		}
		if endpoints[0] != expectedURL {
			return fmt.Errorf("history remote %q has an unsupported distinct or changed endpoint; preserve its configuration", remoteName)
		}
	}
	return nil
}

func (executor Executor) restoreUpstreams(ctx context.Context, repositoryPath string, remoteName string, expectedURL string, pushMissing bool) error {
	if _, err := executor.executeGit(ctx, repositoryPath, gitFetchSubcommand, gitPruneFlag, remoteName); err != nil {
		return err
	}

	listResult, err := executor.executeGit(ctx, repositoryPath, gitForEachRefSubcommand, gitFormatFlag, gitRefsHeadsPrefix)
	if err != nil {
		return err
	}

	branches := strings.Split(strings.TrimSpace(listResult.StandardOutput), "\n")
	for _, branchRef := range branches {
		branch := strings.TrimPrefix(strings.TrimSpace(branchRef), gitRefsHeadsPrefix)
		if len(branch) == 0 {
			continue
		}
		if err := executor.attachUpstream(ctx, repositoryPath, branch, remoteName, expectedURL, pushMissing); err != nil {
			return err
		}
	}
	return nil
}

func (executor Executor) attachUpstream(ctx context.Context, repositoryPath string, branch string, remoteName string, expectedURL string, pushMissing bool) error {
	upstreamResult, err := executor.executeGit(ctx, repositoryPath, gitForEachRefSubcommand, gitUpstreamFormatFlag, gitRefsHeadsPrefix+branch)
	if err != nil {
		return err
	}
	currentUpstream := strings.TrimSpace(upstreamResult.StandardOutput)
	desiredUpstream := fmt.Sprintf("%s/%s", remoteName, branch)

	remoteExists, remoteError := executor.remoteBranchExists(ctx, repositoryPath, remoteName, branch)
	if remoteError != nil {
		return remoteError
	}
	if remoteExists {
		if currentUpstream == desiredUpstream {
			return nil
		}
		_, setError := executor.executeGit(ctx, repositoryPath, gitBranchSubcommand, gitSetUpstreamFlag+"="+desiredUpstream, branch)
		return setError
	}

	if !pushMissing {
		return nil
	}
	if err := executor.verifyRemoteDestinations(ctx, repositoryPath, remoteName, expectedURL); err != nil {
		return err
	}
	_, pushErr := executor.executeGit(ctx, repositoryPath, gitPushSubcommand, "-u", remoteName, fmt.Sprintf("%s:%s", branch, branch))
	return pushErr
}

func (executor Executor) remoteBranchExists(ctx context.Context, repositoryPath string, remoteName string, branch string) (bool, error) {
	ref := fmt.Sprintf("%s%s/%s", gitRefsRemotesPrefix, remoteName, branch)
	_, err := executor.executeGit(ctx, repositoryPath, gitShowRefSubcommand, gitQuietFlag, ref)
	var commandFailed execshell.CommandFailedError
	if errors.As(err, &commandFailed) && commandFailed.Result.ExitCode == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect restored remote branch %q: %w", ref, err)
	}
	return true, nil
}

func (executor Executor) prepareRemote(ctx context.Context, repositoryPath string, requestedRemote string) (string, string, error) {
	selectedRemote := requestedRemote
	if len(strings.TrimSpace(selectedRemote)) == 0 {
		selectedRemote = executor.detectRemote(ctx, repositoryPath)
	}
	if len(strings.TrimSpace(selectedRemote)) == 0 {
		selectedRemote = shared.OriginRemoteNameConstant
	}

	remoteURL, err := executor.dependencies.RepositoryManager.GetRemoteURL(ctx, repositoryPath, selectedRemote)
	if err != nil {
		return "", "", fmt.Errorf("resolve history remote %q: %w", selectedRemote, err)
	}
	if remoteURL == "" {
		return "", "", errors.New("history remote URL is empty")
	}
	if err := executor.verifyRemoteDestinations(ctx, repositoryPath, selectedRemote, remoteURL); err != nil {
		return "", "", err
	}
	return selectedRemote, remoteURL, nil
}

func (executor Executor) detectRemote(ctx context.Context, repositoryPath string) string {
	result, err := executor.executeGit(ctx, repositoryPath, gitRevParseSubcommand, gitRevParseUpstreamArg, gitRevParseSymbolicArg, gitRevParseUpstreamReference)
	if err != nil {
		return ""
	}
	trimmed := strings.TrimSpace(result.StandardOutput)
	if len(trimmed) == 0 || !strings.Contains(trimmed, "/") {
		return ""
	}
	return strings.Split(trimmed, "/")[0]
}

func (executor Executor) executeGit(ctx context.Context, repositoryPath string, arguments ...string) (execshell.ExecutionResult, error) {
	details := execshell.CommandDetails{
		Arguments:        arguments,
		WorkingDirectory: repositoryPath,
	}
	return executor.dependencies.GitExecutor.ExecuteGit(ctx, details)
}

func (executor Executor) printf(format string, values ...any) {
	if executor.dependencies.Output == nil {
		return
	}
	fmt.Fprintf(executor.dependencies.Output, format, values...)
}
