package audit

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tyemirov/gix/internal/repos/shared"
)

const (
	githubHostConstant                 = "github.com"
	gitSuffixConstant                  = ".git"
	repositoryOwnerSeparatorConstant   = "/"
	refsHeadsPrefixConstant            = "refs/heads/"
	upstreamReferenceCommandArgument   = "@{u}"
	gitFetchSubcommandConstant         = "fetch"
	gitQuietFlagConstant               = "-q"
	gitNoTagsFlagConstant              = "--no-tags"
	gitNoRecurseSubmodulesFlagConstant = "--no-recurse-submodules"
	gitRevParseSubcommandConstant      = "rev-parse"
	gitAbbrevRefFlagConstant           = "--abbrev-ref"
	gitSymbolicFullNameFlagConstant    = "--symbolic-full-name"
	gitSymbolicRefSubcommandConstant   = "symbolic-ref"
	gitTagSubcommandConstant           = "tag"
	gitPointsAtFlagConstant            = "--points-at"
	gitHeadReferenceConstant           = "HEAD"
	gitLSRemoteSubcommandConstant      = "ls-remote"
	gitSymrefFlagConstant              = "--symref"
	gitReferenceSeparator              = "\t"
)

var (
	errInvalidOriginRemote = errors.New("invalid origin remote URL")
	errNonGitHubOrigin     = errors.New("origin is outside GitHub")
	scpRemotePattern       = regexp.MustCompile(`^(?:([^@:/\s]+)@)?(\[[^\]\s]+\]|[^:/@\s]+):(.+)$`)
)

func parseGitHubOrigin(remote string) (string, RemoteProtocolType, error) {
	path, protocol, err := gitHubOriginPath(strings.TrimSpace(remote))
	if err != nil {
		return "", RemoteProtocolOther, err
	}
	project := strings.TrimSuffix(path, gitSuffixConstant)
	ownerRepo, err := shared.NewOwnerRepository(project)
	if err != nil {
		return "", RemoteProtocolOther, err
	}
	if ownerRepo.String() != project {
		return "", RemoteProtocolOther, errInvalidOriginRemote
	}
	return project, protocol, nil
}

func gitHubOriginPath(remote string) (string, RemoteProtocolType, error) {
	prefix, path, hasColon := strings.Cut(remote, ":")
	if !hasColon || strings.Contains(prefix, "/") || filepath.VolumeName(remote) != "" {
		return "", RemoteProtocolOther, errNonGitHubOrigin
	}
	if strings.HasPrefix(path, "//") && !strings.Contains(prefix, "@") {
		parsed, err := url.Parse(remote)
		if err != nil || parsed.Scheme == "" {
			return "", RemoteProtocolOther, errInvalidOriginRemote
		}
		if parsed.Scheme == "file" && parsed.Path != "" {
			return "", RemoteProtocolOther, errNonGitHubOrigin
		}
		if parsed.Scheme == "file" || parsed.Hostname() == "" {
			return "", RemoteProtocolOther, errInvalidOriginRemote
		}
		if !strings.EqualFold(parsed.Hostname(), githubHostConstant) {
			return "", RemoteProtocolOther, errNonGitHubOrigin
		}
		if !strings.EqualFold(parsed.Host, githubHostConstant) || parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(remote, "#") {
			return "", RemoteProtocolOther, errInvalidOriginRemote
		}
		project := strings.TrimPrefix(parsed.EscapedPath(), "/")
		switch {
		case parsed.Scheme == "https" && parsed.User == nil:
			return project, RemoteProtocolHTTPS, nil
		case parsed.Scheme == "ssh" && parsed.User.String() == "git":
			return project, RemoteProtocolSSH, nil
		}
	} else if matches := scpRemotePattern.FindStringSubmatch(remote); matches != nil {
		if !strings.EqualFold(matches[2], githubHostConstant) {
			return "", RemoteProtocolOther, errNonGitHubOrigin
		}
		if matches[1] == "git" {
			return matches[3], RemoteProtocolSSH, nil
		}
	}
	return "", RemoteProtocolOther, errInvalidOriginRemote
}

func finalRepositoryName(ownerRepo string) string {
	segments := strings.Split(ownerRepo, repositoryOwnerSeparatorConstant)
	if len(segments) == 0 {
		return ""
	}
	return segments[len(segments)-1]
}

func ownerRepoCaseInsensitiveEqual(first string, second string) bool {
	return strings.EqualFold(first, second)
}

func sanitizeBranchName(branch string) string {
	trimmed := strings.TrimSpace(branch)
	if trimmed == gitHeadReferenceConstant {
		return "DETACHED"
	}
	return trimmed
}

func remoteFetchArguments(branch string) []string {
	return []string{
		gitFetchSubcommandConstant,
		gitQuietFlagConstant,
		gitNoTagsFlagConstant,
		gitNoRecurseSubmodulesFlagConstant,
		shared.OriginRemoteNameConstant,
		branch,
	}
}

func upstreamReferenceArguments() []string {
	return []string{
		gitRevParseSubcommandConstant,
		gitAbbrevRefFlagConstant,
		gitSymbolicFullNameFlagConstant,
		upstreamReferenceCommandArgument,
	}
}

func headRevisionArguments() []string {
	return []string{
		gitRevParseSubcommandConstant,
		gitHeadReferenceConstant,
	}
}

func revisionArguments(reference string) []string {
	return []string{
		gitRevParseSubcommandConstant,
		reference,
	}
}

func fallbackRemoteRevisionReferences(branch string) []string {
	return []string{
		fmt.Sprintf("refs/remotes/%s/%s", shared.OriginRemoteNameConstant, branch),
		fmt.Sprintf("%s/%s", shared.OriginRemoteNameConstant, branch),
	}
}

func remoteHeadSymbolicRefArguments() []string {
	return []string{
		gitSymbolicRefSubcommandConstant,
		fmt.Sprintf("refs/remotes/%s/%s", shared.OriginRemoteNameConstant, gitHeadReferenceConstant),
	}
}
