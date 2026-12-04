package web

import (
	"context"
	"net"

	"github.com/tyemirov/gix/internal/repos/shared"
)

// DirectoryBrowser reads a directory listing for one absolute path.
type DirectoryBrowser func(context.Context, string) DirectoryListing

// AuditInspector resolves typed audit rows for explicit roots.
type AuditInspector func(context.Context, AuditInspectionRequest) AuditInspectionResponse

// AuditChangeExecutor applies a validated batch of queued audit changes.
type AuditChangeExecutor func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse

// AuditPathTarget keeps the selected path and the physical path affected by the audit.
// For deletion, PhysicalPath resolves the parent directory and keeps the selected entry name.
type AuditPathTarget struct {
	Path         string
	PhysicalPath string
	Kind         AuditChangeKind
}

// AuditPathAuthorizer authorizes the physical targets before their batch is dispatched.
type AuditPathAuthorizer func(context.Context, []AuditPathTarget) error

// ServerOptions configures the local web server.
type ServerOptions struct {
	Address             string
	LoadRepositoryScope func(context.Context) (RepositoryScope, error)
	LoadRepositories    func(context.Context) RepositoryCatalog
	BrowseDirectories   DirectoryBrowser
	InspectAudit        AuditInspector
	ApplyAuditChanges   AuditChangeExecutor
	AuthorizeAuditPaths AuditPathAuthorizer
	PlanOperation       func(context.Context, OperationPlanRequest) ([]OperationPlanTarget, error)
	InspectCheckout     func(context.Context, string) (CheckoutDetails, error)
	// OnListening receives the address bound by ListenAndServeContext before it serves requests.
	OnListening func(net.Addr) error
}

// RepositoryScope identifies the starting paths for the explorer and audit.
type RepositoryScope struct {
	LaunchPath          string   `json:"launch_path,omitempty"`
	LaunchRoots         []string `json:"launch_roots,omitempty"`
	ExplorerRoot        string   `json:"explorer_root,omitempty"`
	LaunchMode          string   `json:"launch_mode,omitempty"`
	ExternalGitMetadata bool     `json:"external_git_metadata,omitempty"`
}

// RepositoryCatalog describes the repositories visible within the web interface's launch scope.
type RepositoryCatalog struct {
	RepositoryScope
	SelectedRepositoryID string                 `json:"selected_repository_id,omitempty"`
	Repositories         []RepositoryDescriptor `json:"repositories,omitempty"`
	Error                string                 `json:"error,omitempty"`
}

// RepositoryDescriptor captures one repository in the web interface explorer.
type RepositoryDescriptor struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Path           string `json:"path"`
	CurrentBranch  string `json:"current_branch,omitempty"`
	DefaultBranch  string `json:"default_branch,omitempty"`
	Dirty          bool   `json:"dirty"`
	ContextCurrent bool   `json:"context_current"`
	Error          string `json:"error,omitempty"`
}

// DirectoryListing describes one browsable path and its immediate child folders.
type DirectoryListing struct {
	Path       string                `json:"path,omitempty"`
	Folders    []FolderDescriptor    `json:"folders,omitempty"`
	Repository *RepositoryDescriptor `json:"repository,omitempty"`
	Error      string                `json:"error,omitempty"`
}

// FolderDescriptor captures one immediate child folder entry.
type FolderDescriptor struct {
	Name       string                `json:"name"`
	Path       string                `json:"path"`
	Repository *RepositoryDescriptor `json:"repository,omitempty"`
}

// AuditInspectionRequest captures web-driven audit inputs.
type AuditInspectionRequest struct {
	Roots      []string `json:"roots"`
	IncludeAll bool     `json:"include_all"`
	Exact      bool     `json:"exact,omitempty"`
}

// CheckoutDetails describes the current local state of one checkout.
type CheckoutDetails struct {
	Path          string                `json:"path"`
	CurrentBranch string                `json:"current_branch"`
	Head          string                `json:"head,omitempty"`
	Origin        string                `json:"origin,omitempty"`
	Changes       []AuditDirtyFileEntry `json:"changes"`
}

// OperationTargetKind determines whether to use exact checkouts or discover under folders.
type OperationTargetKind string

const (
	OperationTargetCheckouts OperationTargetKind = "checkouts"
	OperationTargetFolders   OperationTargetKind = "folders"
)

// OperationPlanRequest selects an operation and the paths to review.
type OperationPlanRequest struct {
	Kind           AuditChangeKind       `json:"kind"`
	TargetKind     OperationTargetKind   `json:"target_kind"`
	Paths          []string              `json:"paths"`
	SourceProtocol shared.RemoteProtocol `json:"source_protocol"`
	TargetProtocol shared.RemoteProtocol `json:"target_protocol"`
}

// OperationPlanStatus describes whether a planned target can be changed.
type OperationPlanStatus string

const (
	OperationPlanReady   OperationPlanStatus = "ready"
	OperationPlanSkipped OperationPlanStatus = "skipped"
	OperationPlanBlocked OperationPlanStatus = "blocked"
)

// OperationPlanTarget is one checkout's preview. Apply captures the reviewed change and its preconditions.
type OperationPlanTarget struct {
	Path     string                      `json:"path"`
	Status   OperationPlanStatus         `json:"status"`
	Current  string                      `json:"current,omitempty"`
	Proposed string                      `json:"proposed,omitempty"`
	Message  string                      `json:"message,omitempty"`
	Apply    func(context.Context) error `json:"-"`
}

// AuditInspectionResponse returns typed audit rows to the browser.
type AuditInspectionResponse struct {
	Roots []string             `json:"roots,omitempty"`
	Rows  []AuditInspectionRow `json:"rows,omitempty"`
	Error string               `json:"error,omitempty"`
}

// AuditDirtyFileEntry captures one dirty worktree file status line.
type AuditDirtyFileEntry struct {
	Status string `json:"status"`
	File   string `json:"file"`
}

// AuditInspectionRow captures one typed audit result row.
type AuditInspectionRow struct {
	Path                   string                `json:"path"`
	FolderName             string                `json:"folder_name"`
	IsGitRepository        bool                  `json:"is_git_repository"`
	FinalGitHubRepository  string                `json:"final_github_repo"`
	OriginRemoteStatus     string                `json:"origin_remote_status"`
	NameMatches            string                `json:"name_matches"`
	RemoteDefaultBranch    string                `json:"remote_default_branch"`
	LocalBranch            string                `json:"local_branch"`
	HeadTagged             *bool                 `json:"head_tagged"`
	InSync                 string                `json:"in_sync"`
	RemoteProtocol         string                `json:"remote_protocol"`
	OriginMatchesCanonical string                `json:"origin_matches_canonical"`
	WorktreeDirty          string                `json:"worktree_dirty"`
	DirtyFiles             string                `json:"dirty_files"`
	DirtyFileEntries       []AuditDirtyFileEntry `json:"dirty_file_entries,omitempty"`
	AvailableActions       []AuditChangeKind     `json:"available_actions"`
}

// AuditChangeKind identifies one queued audit remediation.
type AuditChangeKind string

const (
	AuditChangeKindRenameFolder          AuditChangeKind = "rename_folder"
	AuditChangeKindUpdateCanonical       AuditChangeKind = "update_remote_canonical"
	AuditChangeKindConvertProtocol       AuditChangeKind = "convert_protocol"
	AuditChangeKindSyncWithRemote        AuditChangeKind = "sync_with_remote"
	AuditChangeKindUpdateChangelog       AuditChangeKind = "update_changelog"
	AuditChangeKindCommitChanges         AuditChangeKind = "commit_changes"
	AuditChangeKindDeleteFolder          AuditChangeKind = "delete_folder"
	AuditChangeSyncStrategyRequireClean  string          = "require_clean"
	AuditChangeSyncStrategyStashChanges  string          = "stash_changes"
	AuditChangeSyncStrategyCommitChanges string          = "commit_changes"
)

// AuditQueuedChange captures one queued audit remediation from the browser.
type AuditQueuedChange struct {
	ID             string          `json:"id"`
	Kind           AuditChangeKind `json:"kind"`
	Path           string          `json:"path"`
	IncludeOwner   bool            `json:"include_owner,omitempty"`
	RequireClean   bool            `json:"require_clean,omitempty"`
	SourceProtocol string          `json:"source_protocol,omitempty"`
	TargetProtocol string          `json:"target_protocol,omitempty"`
	SyncStrategy   string          `json:"sync_strategy,omitempty"`
	ConfirmDelete  bool            `json:"confirm_delete,omitempty"`
	deletion       *auditDeletion
	checkout       *auditCheckout
}

// AuditChangeApplyRequest captures one queued apply request.
type AuditChangeApplyRequest struct {
	Changes []AuditQueuedChange `json:"changes"`
}

// AuditChangeApplyResult reports the result of one queued change.
type AuditChangeApplyResult struct {
	ID      string          `json:"id"`
	Kind    AuditChangeKind `json:"kind"`
	Path    string          `json:"path"`
	Status  string          `json:"status"`
	Message string          `json:"message,omitempty"`
	Stdout  string          `json:"stdout,omitempty"`
	Stderr  string          `json:"stderr,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// AuditChangeApplyResponse returns per-change execution results.
type AuditChangeApplyResponse struct {
	OperationID string                   `json:"operation_id,omitempty"`
	Status      string                   `json:"status,omitempty"`
	Results     []AuditChangeApplyResult `json:"results,omitempty"`
	Error       string                   `json:"error,omitempty"`
}
