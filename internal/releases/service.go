package releases

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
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
	gitNoReplaceObjectsEnvironmentNameConstant  = "GIT_NO_REPLACE_OBJECTS"
	gitTagRefPrefixConstant                     = "refs/tags/"
	retagMappingPadding                         = " \t\r\n\v\f"
	gitConfigCountEnvironmentName               = "GIT_CONFIG_COUNT"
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
	environment := map[string]string{
		gitTerminalPromptEnvironmentNameConstant:   gitTerminalPromptEnvironmentDisableConstant,
		gitNoReplaceObjectsEnvironmentNameConstant: "1",
	}
	runGit := func(details execshell.CommandDetails) (string, error) {
		details.WorkingDirectory = path
		result, err := service.executor.ExecuteGit(ctx, details)
		return strings.TrimSuffix(result.StandardOutput, "\n"), err
	}
	run := func(input []byte, arguments ...string) (string, error) {
		return runGit(execshell.CommandDetails{Arguments: arguments, EnvironmentVariables: environment, StandardInput: input})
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
		name, reference := strings.Trim(mapping.TagName, retagMappingPadding), strings.Trim(mapping.TargetReference, retagMappingPadding)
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
		tagRef := gitTagRefPrefixConstant + name
		if _, err := run(nil, "check-ref-format", tagRef); err != nil {
			return nil, fmt.Errorf("validate retag name %q: %w", name, err)
		}
		target, err := run(nil, "rev-parse", "--verify", "--end-of-options", reference+"^{commit}")
		if err != nil {
			return nil, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagResolveFailed, err)
		}
		if !validTagObjectID(target) {
			return nil, fmt.Errorf("retag target %q returned an invalid commit", reference)
		}
		if _, err := run(nil, "symbolic-ref", "--quiet", "--no-recurse", tagRef); err == nil {
			return nil, fmt.Errorf("retag requires a direct local ref for symbolic tag %q", name)
		} else {
			var failure execshell.CommandFailedError
			if !errors.As(err, &failure) || failure.Result.ExitCode != 1 {
				return nil, fmt.Errorf("inspect local tag %q for symbolic references: %w", name, err)
			}
		}
		previous, err := run(nil, "show-ref", "--verify", "--hash", tagRef)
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
	var endpoints [2]string
	// Use Git's generic command logging to keep the effective URLs private.
	for index, arguments := range [][]string{{"--no-pager", "remote", "get-url", "--all", remote}, {"--no-pager", "remote", "get-url", "--push", "--all", remote}} {
		endpoint, err := run(nil, arguments...)
		if err != nil {
			return nil, fmt.Errorf("inspect retag remote %q endpoints: %w", remote, err)
		}
		if endpoint == "" || strings.ContainsRune(endpoint, '\n') {
			return nil, fmt.Errorf("retag remote %q requires exactly one fetch and one push endpoint", remote)
		}
		endpoints[index] = endpoint
	}
	if endpoints[0] != endpoints[1] {
		return nil, fmt.Errorf("retag remote %q has different fetch and push endpoints", remote)
	}
	pin, err := pinRetagRemote(endpoints[0], environment)
	if err != nil {
		return nil, fmt.Errorf("bind retag remote %q: %w", remote, err)
	}
	runPinned := func(arguments ...string) (string, error) {
		return runGit(execshell.CommandDetails{
			Arguments:               arguments,
			EnvironmentVariables:    pin.environment,
			FailureOutputRedactions: []string{endpoints[0]},
		})
	}
	remoteOutput, err := runPinned("ls-remote", "--tags", pin.name)
	if err != nil {
		return nil, fmt.Errorf("inspect remote tags before retag: %w", err)
	}
	remoteTags := make(map[string]string)
	for _, record := range strings.Split(remoteOutput, "\n") {
		if record == "" {
			continue
		}
		objectID, tagRef, separated := strings.Cut(record, "\t")
		if !separated || !validTagObjectID(objectID) || !strings.HasPrefix(tagRef, gitTagRefPrefixConstant) || tagRef == gitTagRefPrefixConstant || strings.ContainsAny(tagRef, "\t\x00") {
			return nil, errors.New("remote returned an invalid tag record")
		}
		remoteTags[tagRef] = objectID
	}
	for _, plan := range plans {
		advertised := remoteTags[gitTagRefPrefixConstant+plan.name]
		if advertised != "" && advertised != plan.previous {
			return nil, fmt.Errorf("remote tag %q on %q requires a matching inspected local object (remote %s, local %q)", plan.name, remote, advertised, plan.previous)
		}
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
		tagRef := gitTagRefPrefixConstant + plan.name
		if _, err := run(nil, "update-ref", "--no-deref", tagRef, replacement, expected); err != nil {
			return results, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagCreateFailed, err)
		}
		results[index].LocalUpdated = true
		if _, err := runPinned("push", "--no-follow-tags", "--force-with-lease="+tagRef+":"+remoteTags[tagRef], pin.name, replacement+":"+tagRef); err != nil {
			return results, repoerrors.Wrap(repoerrors.OperationReleaseTag, path, repoerrors.ErrReleaseTagPushFailed, fmt.Errorf("local tag %q updated; remote publication failed: %w", plan.name, err))
		}
		results[index].Published = true
	}
	return results, nil
}

type retagPlan struct{ name, reference, target, previous, message string }

type retagRemotePin struct {
	name        string
	environment map[string]string
}

func pinRetagRemote(endpoint string, baseEnvironment map[string]string) (retagRemotePin, error) {
	name := "gix-retag-" + rand.Text()
	// Git expands insteadOf once. Resolving a unique alias avoids expanding the effective URL again.
	alias := "gix-retag-pin://" + rand.Text()
	settings := [...]struct{ key, value string }{
		{key: "remote." + name + ".url", value: alias},
		{key: "remote." + name + ".pushurl", value: alias},
		{key: "url." + endpoint + ".insteadOf", value: alias},
	}
	configCount := 0
	if configured := os.Getenv(gitConfigCountEnvironmentName); configured != "" {
		var err error
		configCount, err = strconv.Atoi(configured)
		if err != nil || configCount < 0 || configCount+len(settings) < configCount {
			return retagRemotePin{}, errors.New("invalid inherited Git configuration count")
		}
	}
	environment := maps.Clone(baseEnvironment)
	environment[gitConfigCountEnvironmentName] = strconv.Itoa(configCount + len(settings))
	for offset, setting := range settings {
		index := configCount + offset
		environment[fmt.Sprintf("GIT_CONFIG_KEY_%d", index)] = setting.key
		environment[fmt.Sprintf("GIT_CONFIG_VALUE_%d", index)] = setting.value
	}
	return retagRemotePin{name: name, environment: environment}, nil
}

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
