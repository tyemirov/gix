package web

import (
	"context"
	"encoding/json"
	"errors"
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
		{
			name: "same deletion through an intermediate symlink",
			changes: []AuditQueuedChange{
				{ID: "direct", Kind: AuditChangeKindDeleteFolder, Path: child, ConfirmDelete: true},
				{ID: "alias", Kind: AuditChangeKindDeleteFolder, Path: filepath.Join(alias, "nested"), ConfirmDelete: true},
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
		require.Len(t, request.Changes, 2)
		require.Equal(t, link, request.Changes[0].Path)
		require.Equal(t, target, request.Changes[1].Path)
		return AuditChangeApplyResponse{}
	})
	body, err := json.Marshal(AuditChangeApplyRequest{
		Changes: []AuditQueuedChange{
			{ID: "link", Kind: AuditChangeKindDeleteFolder, Path: link, ConfirmDelete: true},
			{ID: "target", Kind: AuditChangeKindCommitChanges, Path: target},
		},
	})
	require.NoError(t, err)
	response := operationRequest(server, t.Context(), "delete-link", string(body))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
}

func TestAuditChangeBatchUsesDirectoryIdentityForDeletionOverlap(t *testing.T) {
	root := t.TempDir()
	deletion := filepath.Join(root, "Parent")
	require.NoError(t, os.MkdirAll(filepath.Join(deletion, "nested"), 0o755))
	otherSpelling := filepath.Join(root, "parent")
	pendingChange := filepath.Join(otherSpelling, "nested")
	_, statError := os.Stat(otherSpelling)
	status := http.StatusUnprocessableEntity
	if errors.Is(statError, os.ErrNotExist) {
		// A case-sensitive volume gives the two spellings different directory entries.
		require.NoError(t, os.MkdirAll(pendingChange, 0o755))
		status = http.StatusCreated
	} else {
		require.NoError(t, statError)
	}

	var dispatched bool
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		dispatched = true
		return AuditChangeApplyResponse{}
	})
	body, err := json.Marshal(AuditChangeApplyRequest{Changes: []AuditQueuedChange{
		{ID: "commit", Kind: AuditChangeKindCommitChanges, Path: pendingChange},
		{ID: "delete", Kind: AuditChangeKindDeleteFolder, Path: deletion, ConfirmDelete: true},
	}})
	require.NoError(t, err)
	response := operationRequest(server, t.Context(), "case-spellings", string(body))
	require.Equal(t, status, response.Code, response.Body.String())
	require.Equal(t, status == http.StatusCreated, dispatched)
}
