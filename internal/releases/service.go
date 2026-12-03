package releases

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	repoerrors "github.com/tyemirov/gix/internal/repos/errors"
	"github.com/tyemirov/gix/internal/repos/shared"
)

const (
	repositoryPathRequiredMessageConstant       = "repository path must be provided"
	tagNameRequiredMessageConstant              = "tag name must be provided"
	gitExecutorMissingMessageConstant           = "git executor not configured"
	retagMappingsRequiredMessageConstant        = "retag requires at least one mapping"
	defaultRemoteNameConstant                   = "origin"
	gitTagSubcommandConstant                    = "tag"
	gitTagAnnotatedFlagConstant                 = "-a"
	gitTagMessageFlagConstant                   = "-m"
	gitPushSubcommandConstant                   = "push"
	gitRevParseSubcommandConstant               = "rev-parse"
	gitTerminalPromptEnvironmentNameConstant    = "GIT_TERMINAL_PROMPT"
	gitTerminalPromptEnvironmentDisableConstant = "0"
)

// ErrRepositoryPathRequired indicates the repository path option was empty.
var ErrRepositoryPathRequired = errors.New(repositoryPathRequiredMessageConstant)

// ErrTagNameRequired indicates the tag name option was empty.
var ErrTagNameRequired = errors.New(tagNameRequiredMessageConstant)

// ErrGitExecutorNotConfigured indicates the git executor dependency was missing.
var ErrGitExecutorNotConfigured = errors.New(gitExecutorMissingMessageConstant)

// ErrRetagMappingsRequired indicates no retag mappings were provided.
var ErrRetagMappingsRequired = errors.New(retagMappingsRequiredMessageConstant)

// ServiceDependencies enumerates collaborators required by the release service.
type ServiceDependencies struct {
	GitExecutor shared.GitExecutor
}

// Options configure a release operation.
type Options struct {
	RepositoryPath string
	TagName        string
	Message        string
	RemoteName     string
}

// Result captures the outcome of a release.
type Result struct {
	RepositoryPath string
	TagName        string
	TagCreated     bool
	Published      bool
}

// Service orchestrates tag creation and pushing.
type Service struct {
	executor shared.GitExecutor
}

// RetagMapping describes one tag reassignment.
type RetagMapping struct {
	TagName         string
	TargetReference string
	Message         string
}

// RetagOptions configure a retag operation across a repository.
type RetagOptions struct {
	RepositoryPath string
	RemoteName     string
	Mappings       []RetagMapping
}

// RetagResult captures the outcome for a single tag.
type RetagResult struct {
	TagName           string
	TargetReference   string
	PreviousTagObject string
	LocalUpdated      bool
	Published         bool
}

// NewService constructs a Service from dependencies.
func NewService(dependencies ServiceDependencies) (*Service, error) {
	if dependencies.GitExecutor == nil {
		return nil, ErrGitExecutorNotConfigured
	}
	return &Service{executor: dependencies.GitExecutor}, nil
}

// Release annotates a tag and pushes it to the selected remote.
func (service *Service) Release(executionContext context.Context, options Options) (Result, error) {
	repositoryPath := options.RepositoryPath
	if strings.TrimSpace(repositoryPath) == "" {
		return Result{}, ErrRepositoryPathRequired
	}

	tagName := strings.TrimSpace(options.TagName)
	if len(tagName) == 0 {
		return Result{}, ErrTagNameRequired
	}

	message := strings.TrimSpace(options.Message)
	if len(message) == 0 {
		message = fmt.Sprintf("Release %s", tagName)
	}

	remoteName := strings.TrimSpace(options.RemoteName)
	if len(remoteName) == 0 {
		remoteName = defaultRemoteNameConstant
	}

	environment := map[string]string{gitTerminalPromptEnvironmentNameConstant: gitTerminalPromptEnvironmentDisableConstant}

	annotateCommand := execshell.CommandDetails{
		Arguments:            []string{gitTagSubcommandConstant, gitTagAnnotatedFlagConstant, tagName, gitTagMessageFlagConstant, message},
		WorkingDirectory:     repositoryPath,
		EnvironmentVariables: environment,
	}

	if _, err := service.executor.ExecuteGit(executionContext, annotateCommand); err != nil {
		messageText := formatReleaseTagCreateFailure(tagName, annotateCommand, err)
		detail := fmt.Errorf("%s: %w", messageText, err)
		return Result{}, repoerrors.WrapWithMessage(
			repoerrors.OperationReleaseTag,
			repositoryPath,
			repoerrors.ErrReleaseTagCreateFailed,
			detail,
			messageText,
		)
	}

	pushCommand := execshell.CommandDetails{
		Arguments:            []string{gitPushSubcommandConstant, remoteName, tagName},
		WorkingDirectory:     repositoryPath,
		EnvironmentVariables: environment,
	}

	if _, err := service.executor.ExecuteGit(executionContext, pushCommand); err != nil {
		messageText := formatReleaseTagPushFailure(tagName, remoteName, pushCommand, err)
		detail := fmt.Errorf("%s: %w", messageText, err)
		return Result{RepositoryPath: repositoryPath, TagName: tagName, TagCreated: true}, repoerrors.WrapWithMessage(
			repoerrors.OperationReleaseTag,
			repositoryPath,
			repoerrors.ErrReleaseTagPushFailed,
			detail,
			messageText,
		)
	}

	return Result{RepositoryPath: repositoryPath, TagName: tagName, TagCreated: true, Published: true}, nil
}

// Retag resolves the complete batch before atomically replacing and publishing each tag.
func (service *Service) Retag(ctx context.Context, options RetagOptions) ([]RetagResult, error) {
	path := options.RepositoryPath
	if strings.TrimSpace(path) == "" {
		return nil, ErrRepositoryPathRequired
	}
	if len(options.Mappings) == 0 {
		return nil, ErrRetagMappingsRequired
	}
	remote := strings.TrimSpace(options.RemoteName)
	if remote == "" {
		remote = defaultRemoteNameConstant
	}
	if _, err := shared.NewRemoteName(remote); err != nil {
		return nil, fmt.Errorf("retag remote: %w", err)
	}
	environment := map[string]string{gitTerminalPromptEnvironmentNameConstant: gitTerminalPromptEnvironmentDisableConstant}
	run := func(input []byte, arguments ...string) (string, error) {
		result, err := service.executor.ExecuteGit(ctx, execshell.CommandDetails{Arguments: arguments, WorkingDirectory: path, EnvironmentVariables: environment, StandardInput: input})
		return strings.TrimSuffix(result.StandardOutput, "\n"), err
	}
	signing, signingError := run(nil, "config", "--type=bool", "--get", "tag.gpgSign")
	if signingError != nil {
		var failure execshell.CommandFailedError
		if !errors.As(signingError, &failure) || failure.Result.ExitCode != 1 {
			return nil, fmt.Errorf("inspect effective tag signing configuration: %w", signingError)
		}
	} else if signing == "true" {
		return nil, errors.New("atomic retagging cannot satisfy configured tag signing; original tags are preserved")
	} else if signing != "false" {
		return nil, errors.New("invalid effective tag signing configuration")
	}
	plans := make([]retagPlan, 0, len(options.Mappings))
	seen := make(map[string]struct{}, len(options.Mappings))
	for _, mapping := range options.Mappings {
		name, reference := strings.TrimSpace(mapping.TagName), strings.TrimSpace(mapping.TargetReference)
		if name == "" {
			return nil, ErrTagNameRequired
		}
		if reference == "" {
			return nil, fmt.Errorf("target reference required for tag %s", name)
		}
		if _, exists := seen[name]; exists {
			return nil, fmt.Errorf("duplicate tag %q in retag batch", name)
		}
		seen[name] = struct{}{}
		if _, err := run(nil, "check-ref-format", "refs/tags/"+name); err != nil {
			return nil, fmt.Errorf("validate retag name %q: %w", name, err)
		}
		target, err := run(nil, "rev-parse", "--verify", "--end-of-options", reference+"^{commit}")
		if err != nil {
			return nil, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagResolveFailed, err)
		}
		if !validTagObjectID(target) {
			return nil, fmt.Errorf("retag target %q returned an invalid commit", reference)
		}
		previous, err := run(nil, "show-ref", "--verify", "--hash", "refs/tags/"+name)
		if err != nil {
			var failure execshell.CommandFailedError
			if !errors.As(err, &failure) || failure.Result.ExitCode != 1 {
				return nil, fmt.Errorf("inspect prior tag %q: %w", name, err)
			}
			previous = ""
		} else if !validTagObjectID(previous) {
			return nil, fmt.Errorf("tag %q returned an invalid object", name)
		}
		if previous != "" {
			original, err := run(nil, "cat-file", "-p", previous)
			if err != nil {
				return nil, fmt.Errorf("inspect prior tag signature %q: %w", name, err)
			}
			if strings.Contains(original, "\n-----BEGIN PGP SIGNATURE-----") || strings.Contains(original, "\n-----BEGIN SSH SIGNATURE-----") || strings.Contains(original, "\n-----BEGIN SIGNED MESSAGE-----") {
				return nil, fmt.Errorf("atomic retagging cannot replace signed tag %q; its original object is preserved", name)
			}
		}
		message := strings.TrimSpace(mapping.Message)
		if message == "" {
			message = fmt.Sprintf("Retag %s to %s", name, reference)
		}
		plans = append(plans, retagPlan{name: name, reference: reference, target: target, previous: previous, message: message})
	}
	remoteOutput, err := run(nil, "ls-remote", "--tags", remote)
	if err != nil {
		return nil, fmt.Errorf("inspect remote tags before retag: %w", err)
	}
	remoteTags := make(map[string]string)
	for _, record := range strings.Split(remoteOutput, "\n") {
		if record == "" {
			continue
		}
		fields := strings.Fields(record)
		if len(fields) != 2 || !validTagObjectID(fields[0]) {
			return nil, errors.New("remote returned an invalid tag record")
		}
		remoteTags[fields[1]] = fields[0]
	}
	identity, err := run(nil, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return nil, fmt.Errorf("resolve retag identity: %w", err)
	}
	if identity == "" || strings.ContainsAny(identity, "\r\n") {
		return nil, errors.New("retag identity is empty or malformed")
	}
	results := make([]RetagResult, len(plans))
	for index, plan := range plans {
		results[index] = RetagResult{TagName: plan.name, TargetReference: plan.reference, PreviousTagObject: plan.previous}
	}
	for index, plan := range plans {
		content := fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger %s\n\n%s\n", plan.target, plan.name, identity, plan.message)
		replacement, err := run([]byte(content), "mktag")
		if err != nil {
			return results, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagCreateFailed, err)
		}
		if !validTagObjectID(replacement) {
			return results, errors.New("retag creation returned an invalid object")
		}
		expected := plan.previous
		if expected == "" {
			expected = strings.Repeat("0", len(plan.target))
		}
		if _, err := run(nil, "update-ref", "refs/tags/"+plan.name, replacement, expected); err != nil {
			return results, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagCreateFailed, err)
		}
		results[index].LocalUpdated = true
		remoteRef := "refs/tags/" + plan.name
		if _, err := run(nil, "push", "--force-with-lease="+remoteRef+":"+remoteTags[remoteRef], remote, replacement+":"+remoteRef); err != nil {
			return results, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagPushFailed, fmt.Errorf("local tag %q updated; remote publication failed: %w", plan.name, err))
		}
		results[index].Published = true
	}
	return results, nil
}

type retagPlan struct{ name, reference, target, previous, message string }

func validTagObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, digit := range value {
		if !strings.ContainsRune("0123456789abcdef", digit) {
			return false
		}
	}
	return true
}

func formatReleaseTagCreateFailure(tagName string, command execshell.CommandDetails, err error) string {
	return formatReleaseFailureMessage(fmt.Sprintf("failed to create tag %q", tagName), command, err)
}

func formatReleaseTagPushFailure(tagName string, remoteName string, command execshell.CommandDetails, err error) string {
	return formatReleaseFailureMessage(fmt.Sprintf("failed to push tag %q to %s", tagName, remoteName), command, err)
}

func formatReleaseFailureMessage(prefix string, command execshell.CommandDetails, err error) string {
	commandSummary := formatGitCommand(command)
	details := describeGitFailure(err)
	if len(details) == 0 {
		return fmt.Sprintf("%s: %s", prefix, commandSummary)
	}
	return fmt.Sprintf("%s: %s (%s)", prefix, commandSummary, details)
}

func formatGitCommand(command execshell.CommandDetails) string {
	if len(command.Arguments) == 0 {
		return "git"
	}

	formatted := make([]string, 0, len(command.Arguments)+1)
	formatted = append(formatted, "git")
	for _, argument := range command.Arguments {
		formatted = append(formatted, quoteArgument(argument))
	}

	return strings.Join(formatted, " ")
}

func quoteArgument(argument string) string {
	if len(argument) == 0 {
		return `""`
	}
	if strings.ContainsAny(argument, " \t\"'") {
		return strconv.Quote(argument)
	}
	return argument
}

func describeGitFailure(err error) string {
	if err == nil {
		return ""
	}

	var commandFailed execshell.CommandFailedError
	if errors.As(err, &commandFailed) {
		parts := make([]string, 0, 2)
		if commandFailed.Result.ExitCode != 0 {
			parts = append(parts, fmt.Sprintf("exit code %d", commandFailed.Result.ExitCode))
		}
		if stderr := summarizeStandardError(commandFailed.Result.StandardError); len(stderr) > 0 {
			parts = append(parts, fmt.Sprintf("stderr: %s", stderr))
		}
		return strings.Join(parts, ", ")
	}

	return strings.TrimSpace(err.Error())
}

func summarizeStandardError(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}

	collapsed := strings.Join(strings.Fields(trimmed), " ")
	const maxLength = 200
	if len(collapsed) > maxLength {
		return collapsed[:maxLength]
	}
	return collapsed
}
