package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/audit"
	"github.com/tyemirov/gix/internal/web"
)

func TestWebAuditInspectionPublishesActionOffers(t *testing.T) {
	dirtyRepository := audit.RepositoryInspection{
		Path: filepath.Join(t.TempDir(), "example"), FolderName: "example", DesiredFolderName: "example",
		IsGitRepository: true, WorktreeDirtyFiles: []string{" M README.md"},
		OriginRemoteStatus: audit.OriginRemoteStatusConfigured, OriginMatchesCanonical: audit.TernaryValueYes,
		RemoteDefaultBranch: "main", LocalBranch: "main", RemoteProtocol: audit.RemoteProtocolSSH,
		InSyncStatus: audit.TernaryValueNo, HeadTagStatus: audit.TernaryValueNo,
	}
	withoutDefault := dirtyRepository
	withoutDefault.RemoteDefaultBranch = ""
	tagged := dirtyRepository
	tagged.HeadTagStatus = audit.TernaryValueYes
	unknownTag := dirtyRepository
	unknownTag.HeadTagStatus = audit.TernaryValueNotApplicable
	unknownOrigin := dirtyRepository
	unknownOrigin.OriginRemoteStatus = audit.OriginRemoteStatusNotApplicable

	for _, scenario := range []struct {
		name       string
		inspection audit.RepositoryInspection
		want       []web.AuditChangeKind
	}{
		{"dirty default branch", dirtyRepository, []web.AuditChangeKind{
			web.AuditChangeKindConvertProtocol, web.AuditChangeKindSyncWithRemote,
			web.AuditChangeKindUpdateChangelog, web.AuditChangeKindCommitChanges,
		}},
		{"unverified default branch", withoutDefault, []web.AuditChangeKind{
			web.AuditChangeKindConvertProtocol, web.AuditChangeKindCommitChanges,
		}},
		{"tagged head", tagged, []web.AuditChangeKind{
			web.AuditChangeKindConvertProtocol, web.AuditChangeKindSyncWithRemote, web.AuditChangeKindCommitChanges,
		}},
		{"unverified tag state", unknownTag, []web.AuditChangeKind{
			web.AuditChangeKindConvertProtocol, web.AuditChangeKindSyncWithRemote, web.AuditChangeKindCommitChanges,
		}},
		{"unverified remote", unknownOrigin, []web.AuditChangeKind{web.AuditChangeKindCommitChanges}},
		{"ordinary folder", audit.RepositoryInspection{Path: dirtyRepository.Path}, []web.AuditChangeKind{
			web.AuditChangeKindDeleteFolder,
		}},
		{"filesystem root", audit.RepositoryInspection{Path: filepath.VolumeName(dirtyRepository.Path) + string(filepath.Separator)}, []web.AuditChangeKind{}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			encoded, err := json.Marshal(mapAuditInspectionRow(scenario.inspection))
			require.NoError(t, err)
			var response struct {
				AvailableActions []web.AuditChangeKind `json:"available_actions"`
				HeadTagged       *bool                 `json:"head_tagged"`
			}
			require.NoError(t, json.Unmarshal(encoded, &response))
			require.Equal(t, scenario.want, response.AvailableActions)
			if scenario.inspection.HeadTagStatus == audit.TernaryValueYes || scenario.inspection.HeadTagStatus == audit.TernaryValueNo {
				require.NotNil(t, response.HeadTagged)
				require.Equal(t, scenario.inspection.HeadTagStatus == audit.TernaryValueYes, *response.HeadTagged)
			} else {
				require.Nil(t, response.HeadTagged)
			}
		})
	}
}
