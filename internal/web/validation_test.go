package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAuditChangeBatchRejectsDeletionOverlapAndPathAliases(t *testing.T) {
	root := t.TempDir()
	repository := filepath.Join(root, "repository")
	child := filepath.Join(repository, "nested")
	require.NoError(t, os.MkdirAll(child, 0o755))
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(repository, alias))
	for _, scenario := range []struct {
		name    string
		changes []AuditQueuedChange
	}{
		{
			name: "delete ancestor",
			changes: []AuditQueuedChange{
				{ID: "commit", Kind: AuditChangeKindCommitChanges, Path: child},
				{ID: "delete", Kind: AuditChangeKindDeleteFolder, Path: repository, ConfirmDelete: true},
			},
		},
		{
			name: "alias same operation",
			changes: []AuditQueuedChange{
				{ID: "commit", Kind: AuditChangeKindCommitChanges, Path: repository},
				{ID: "alias", Kind: AuditChangeKindCommitChanges, Path: alias},
			},
		},
		{
			name: "alias ancestor delete",
			changes: []AuditQueuedChange{
				{ID: "commit", Kind: AuditChangeKindCommitChanges, Path: filepath.Join(alias, "nested")},
				{ID: "delete", Kind: AuditChangeKindDeleteFolder, Path: repository, ConfirmDelete: true},
			},
		},
		{
			name: "overlapping deletions",
			changes: []AuditQueuedChange{
				{ID: "nested", Kind: AuditChangeKindDeleteFolder, Path: child, ConfirmDelete: true},
				{ID: "delete", Kind: AuditChangeKindDeleteFolder, Path: repository, ConfirmDelete: true},
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
				t.Fatal("conflicting batch reached a mutation")
				return AuditChangeApplyResponse{}
			})
			body, err := json.Marshal(AuditChangeApplyRequest{Changes: scenario.changes})
			require.NoError(t, err)
			response := operationRequest(server, context.Background(), scenario.name, string(body))
			require.Equal(t, http.StatusUnprocessableEntity, response.Code, response.Body.String())
			require.Empty(t, server.operations.byKey)
			require.Empty(t, server.operations.byID)
		})
	}
}

func TestAuditChangeValidationPreservesSymlinkDeletionTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	require.NoError(t, os.Mkdir(target, 0o755))
	link := filepath.Join(root, "selected-link")
	require.NoError(t, os.Symlink(target, link))
	server := operationTestServer(t, func(_ context.Context, request AuditChangeApplyRequest) AuditChangeApplyResponse {
		require.Len(t, request.Changes, 1)
		require.Equal(t, link, request.Changes[0].Path)
		return AuditChangeApplyResponse{}
	})
	body, err := json.Marshal(AuditChangeApplyRequest{
		Changes: []AuditQueuedChange{{ID: "link", Kind: AuditChangeKindDeleteFolder, Path: link, ConfirmDelete: true}},
	})
	require.NoError(t, err)
	response := operationRequest(server, t.Context(), "delete-link", string(body))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
}
