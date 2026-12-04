package protocol

import (
	"errors"
	"strings"

	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/remotes"
	"github.com/tyemirov/gix/internal/repos/shared"
)

// ErrUnsupportedOrigin indicates an origin that cannot be displayed or converted as a GitHub URL.
var ErrUnsupportedOrigin = errors.New("origin does not use a supported GitHub SSH or HTTPS URL")

// OriginPreview describes the effective URL and its conversion for one checkout.
type OriginPreview struct {
	Current string
	Target  string
	Options Options
}

// PreviewOrigin derives a conversion using the same protocol detection and target URL builder as Execute.
func PreviewOrigin(path shared.RepositoryPath, currentURL string, from, to shared.RemoteProtocol) (OriginPreview, error) {
	owner, ok := githubOriginOwner(currentURL)
	if !ok {
		return OriginPreview{}, ErrUnsupportedOrigin
	}
	preview := OriginPreview{Current: currentURL}
	if detectProtocol(currentURL) != from {
		return preview, nil
	}
	target, err := remotes.BuildRemoteURL(to, owner.String())
	if err != nil {
		return OriginPreview{}, err
	}
	preview.Target = target
	preview.Options = Options{
		RepositoryPath: path, OriginOwnerRepository: &owner,
		CurrentProtocol: from, TargetProtocol: to, ConfirmationPolicy: shared.ConfirmationPolicyFromBool(true),
	}
	return preview, nil
}

// DisplayOrigin returns a credential-free label for a configured origin.
func DisplayOrigin(currentURL string) string {
	if currentURL == "" {
		return ""
	}
	if _, ok := githubOriginOwner(currentURL); ok {
		return currentURL
	}
	return "Configured (URL hidden)"
}

func githubOriginOwner(currentURL string) (shared.OwnerRepository, bool) {
	if detectProtocol(currentURL) == shared.RemoteProtocolOther {
		return shared.OwnerRepository{}, false
	}
	parsed, err := gitrepo.ParseRemoteURL(currentURL)
	if err != nil || !strings.EqualFold(parsed.Host, "github.com") {
		return shared.OwnerRepository{}, false
	}
	owner, err := shared.NewOwnerSlug(parsed.Owner)
	if err != nil || owner.String() != parsed.Owner {
		return shared.OwnerRepository{}, false
	}
	repository, err := shared.NewRepositoryName(parsed.Repository)
	if err != nil || repository.String() != parsed.Repository {
		return shared.OwnerRepository{}, false
	}
	return shared.NewOwnerRepositoryFromParts(owner, repository), true
}
