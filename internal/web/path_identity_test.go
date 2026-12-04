package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWebHTTPPreservesLiteralRepositoryPaths(t *testing.T) {
	selected := filepath.Join(t.TempDir(), " repository ")
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		return AuditChangeApplyResponse{}
	})
	server.options.browseDirs = func(_ context.Context, path string) DirectoryListing {
		return DirectoryListing{Path: path, Repository: &RepositoryDescriptor{
			ID: "repository", Name: filepath.Base(path), Path: path,
		}}
	}
	server.options.inspectAudit = func(_ context.Context, request AuditInspectionRequest) AuditInspectionResponse {
		return AuditInspectionResponse{Roots: request.Roots, Rows: []AuditInspectionRow{{Path: request.Roots[0], AvailableActions: []AuditChangeKind{}}}}
	}
	listener := httptest.NewServer(server.Handler())
	defer listener.Close()
	response, err := listener.Client().Get(listener.URL + "/api/folders?path=" + url.QueryEscape(selected))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	var listing DirectoryListing
	require.NoError(t, json.NewDecoder(response.Body).Decode(&listing))
	require.Equal(t, selected, listing.Path)
	require.NotNil(t, listing.Repository)
	require.Equal(t, selected, listing.Repository.Path)
	body, err := json.Marshal(AuditInspectionRequest{Roots: []string{selected}})
	require.NoError(t, err)
	inspectionResponse, err := listener.Client().Post(listener.URL+"/api/audit/inspections", "application/json", strings.NewReader(string(body)))
	require.NoError(t, err)
	defer inspectionResponse.Body.Close()
	require.Equal(t, http.StatusOK, inspectionResponse.StatusCode)
	var inspection AuditInspectionResponse
	require.NoError(t, json.NewDecoder(inspectionResponse.Body).Decode(&inspection))
	require.Equal(t, []string{selected}, inspection.Roots)
	require.Equal(t, selected, inspection.Rows[0].Path)
}
