package identity

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/shared"
)

// RemoteResolutionDependencies provide collaborators required for remote introspection.
type RemoteResolutionDependencies struct {
	RepositoryManager shared.GitRepositoryManager
	GitExecutor       shared.GitExecutor
	MetadataResolver  shared.GitHubMetadataResolver
}

// RemoteResolutionOptions control remote introspection behaviour.
type RemoteResolutionOptions struct {
	RepositoryPath            string
	RemoteName                string
	ReportedOwnerRepository   string
	ReportedDefaultBranchName string
}

// RemoteResolutionResult exposes canonical remote metadata when available.
type RemoteResolutionResult struct {
	RemoteDetected  bool
	OwnerRepository *shared.OwnerRepository
	DefaultBranch   *shared.BranchName
}

// ResolveRemoteIdentity canonicalises repository owner/name and default branch for the configured remote.
func ResolveRemoteIdentity(
	executionContext context.Context,
	dependencies RemoteResolutionDependencies,
	options RemoteResolutionOptions,
) (RemoteResolutionResult, error) {
	if isNilInterface(dependencies.RepositoryManager) {
		return RemoteResolutionResult{RemoteDetected: false}, nil
	}

	trimmedRemoteName := strings.TrimSpace(options.RemoteName)
	if len(trimmedRemoteName) == 0 {
		return RemoteResolutionResult{}, errors.New("remote identity resolution requires remote name")
	}

	remoteURL, remoteURLError := dependencies.RepositoryManager.GetRemoteURL(executionContext, options.RepositoryPath, trimmedRemoteName)
	if remoteURLError != nil {
		if dependencies.GitExecutor != nil {
			result, listError := dependencies.GitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{Arguments: []string{"remote"}, WorkingDirectory: options.RepositoryPath})
			if listError == nil {
				remoteConfigured := false
				for _, name := range strings.Fields(result.StandardOutput) {
					remoteConfigured = remoteConfigured || name == trimmedRemoteName
				}
				if !remoteConfigured {
					return RemoteResolutionResult{RemoteDetected: false}, nil
				}
			}
		}
		return RemoteResolutionResult{}, fmt.Errorf("read remote %s at %s: %w", trimmedRemoteName, options.RepositoryPath, remoteURLError)
	}

	if strings.TrimSpace(remoteURL) == "" {
		return RemoteResolutionResult{RemoteDetected: false}, nil
	}
	ownerRepositoryCandidate, ownerRepositoryAvailable := ownerRepoFromRemoteURL(remoteURL)
	if !ownerRepositoryAvailable {
		return RemoteResolutionResult{RemoteDetected: true}, nil
	}

	defaultBranchCandidate, defaultBranchAvailable := parseBranchName(options.ReportedDefaultBranchName)

	if dependencies.MetadataResolver != nil && ownerRepositoryAvailable {
		metadata, metadataError := dependencies.MetadataResolver.ResolveRepoMetadata(executionContext, ownerRepositoryCandidate.String())
		if metadataError != nil {
			return RemoteResolutionResult{}, fmt.Errorf("verify remote %s identity %s: %w", trimmedRemoteName, ownerRepositoryCandidate.String(), metadataError)
		}

		canonicalOwner, canonicalOwnerError := shared.NewOwnerRepository(metadata.NameWithOwner)
		if canonicalOwnerError != nil {
			return RemoteResolutionResult{}, fmt.Errorf("verify canonical remote identity: %w", canonicalOwnerError)
		}
		ownerRepositoryCandidate = &canonicalOwner

		if canonicalBranch, canonicalBranchAvailable := parseBranchName(metadata.DefaultBranch); canonicalBranchAvailable {
			defaultBranchCandidate = canonicalBranch
			defaultBranchAvailable = true
		}
	}

	result := RemoteResolutionResult{
		RemoteDetected:  true,
		OwnerRepository: ownerRepositoryCandidate,
	}
	if defaultBranchAvailable {
		result.DefaultBranch = defaultBranchCandidate
	}
	return result, nil
}

func parseBranchName(raw string) (*shared.BranchName, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	branchName, branchError := shared.NewBranchName(trimmed)
	if branchError != nil {
		return nil, false
	}
	return &branchName, true
}

func ownerRepoFromRemoteURL(raw string) (*shared.OwnerRepository, bool) {
	remote, err := gitrepo.ParseRemoteURL(raw)
	if err != nil || !strings.EqualFold(remote.Host, "github.com") {
		return nil, false
	}
	ownerRepository, err := shared.NewOwnerRepository(remote.Owner + "/" + remote.Repository)
	if err != nil {
		return nil, false
	}
	return &ownerRepository, true
}

func isNilInterface(value any) bool {
	if value == nil {
		return true
	}
	reflectedValue := reflect.ValueOf(value)
	switch reflectedValue.Kind() {
	case reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func:
		return reflectedValue.IsNil()
	default:
		return false
	}
}
