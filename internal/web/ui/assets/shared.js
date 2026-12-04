// @ts-check

/**
 * @typedef {{
 *   launch_path?: string,
 *   launch_roots?: string[],
 *   explorer_root?: string,
 *   launch_mode?: string,
 *   external_git_metadata?: boolean,
 * }} RepositoryScope
 */

/**
 * @typedef {RepositoryScope & {
 *   selected_repository_id?: string,
 *   repositories?: RepositoryDescriptor[],
 *   error?: string,
 * }} RepositoryCatalog
 */

/**
 * @typedef {{
 *   id: string,
 *   name: string,
 *   path: string,
 *   current_branch?: string,
 *   default_branch?: string,
 *   dirty: boolean,
 *   context_current: boolean,
 *   error?: string,
 * }} RepositoryDescriptor
 */

/**
 * @typedef {{
 *   name: string,
 *   path: string,
 *   repository?: RepositoryDescriptor,
 * }} FolderDescriptor
 */

/**
 * @typedef {{
 *   path?: string,
 *   folders?: FolderDescriptor[],
 *   repository?: RepositoryDescriptor,
 *   error?: string,
 * }} DirectoryListing
 */

/**
 * @typedef {{
 *   status: string,
 *   file: string,
 * }} AuditDirtyFileEntry
 */

/**
 * @typedef {{
 *   path: string,
 *   folder_name: string,
 *   is_git_repository: boolean,
 *   final_github_repo: string,
 *   origin_remote_status: string,
 *   name_matches: string,
 *   remote_default_branch: string,
 *   local_branch: string,
 *   head_tagged: boolean | null,
 *   in_sync: string,
 *   remote_protocol: string,
 *   origin_matches_canonical: string,
 *   worktree_dirty: string,
 *   dirty_files: string,
 *   dirty_file_entries?: AuditDirtyFileEntry[],
 *   available_actions: string[],
 * }} AuditInspectionRow
 */

/**
 * @typedef {{
 *   id: string,
 *   kind: string,
 *   path: string,
 *   include_owner?: boolean,
 *   require_clean?: boolean,
 *   source_protocol?: string,
 *   target_protocol?: string,
 *   sync_strategy?: string,
 *   confirm_delete?: boolean,
 * }} AuditQueuedChange
 */

/**
 * @typedef {{
 *   id: string,
 *   kind: string,
 *   path: string,
 *   status: string,
 *   message?: string,
 *   stdout?: string,
 *   stderr?: string,
 *   error?: string,
 * }} AuditChangeApplyResult
 */

/**
 * @typedef {{
 *   key: string,
 *   title: string,
 *   path: string,
 *   absolute_path?: string,
 *   configured_root?: boolean,
 *   kind: "folder",
 *   search_text: string,
 *   repository?: RepositoryDescriptor,
 *   children: RepoTreeNodeModel[],
 * }} RepoTreeNodeModel
 */

export const repositoryScopeEndpoint = "/api/scope";
export const repositoriesEndpoint = "/api/repos";
export const foldersEndpoint = "/api/folders";
export const auditInspectEndpoint = "/api/audit/inspections";
export const operationsEndpoint = "/api/operations";
export const operationTypesEndpoint = "/api/operation-types";
export const operationPlansEndpoint = "/api/operation-plans";
export const checkoutDetailsEndpoint = "/api/checkouts";
export const currentRepositoryLaunchMode = "current_repo";
export const configuredRootsLaunchMode = "configured_roots";
export const auditChangeKindRenameFolderValue = "rename_folder";
export const auditChangeKindUpdateCanonicalValue = "update_remote_canonical";
export const auditChangeKindConvertProtocolValue = "convert_protocol";
export const auditChangeKindSyncWithRemoteValue = "sync_with_remote";
export const auditChangeKindUpdateChangelogValue = "update_changelog";
export const auditChangeKindCommitChangesValue = "commit_changes";
export const auditChangeKindDeleteFolderValue = "delete_folder";
export const auditSyncStrategyRequireCleanValue = "require_clean";
export const auditSyncStrategyStashChangesValue = "stash_changes";
export const auditSyncStrategyCommitChangesValue = "commit_changes";
export const auditChangeStatusSucceededValue = "succeeded";
export const auditChangeStatusSkippedValue = "skipped";
export const operationPlanReady = "ready";
export const operationPlanSkipped = "skipped";
export const operationPlanBlocked = "blocked";
export const operationTargetCheckouts = "checkouts";
export const operationTargetFolders = "folders";
export const auditDirtyFilesPreviewLimit = 3;
export const repositoryTreeIconMap = Object.freeze({
  expanderCollapsed: "repo-tree-expander-icon repo-tree-expander-collapsed",
  expanderExpanded: "repo-tree-expander-icon repo-tree-expander-expanded",
  checkUnchecked: "repo-tree-checkbox-icon repo-tree-checkbox-unchecked",
  checkChecked: "repo-tree-checkbox-icon repo-tree-checkbox-checked",
  checkUnknown: "repo-tree-checkbox-icon repo-tree-checkbox-partial",
  folder: "repo-tree-node-icon repo-tree-folder-icon",
  folderOpen: "repo-tree-node-icon repo-tree-folder-open-icon",
  doc: "repo-tree-node-icon repo-tree-repository-icon",
  loading: "repo-tree-node-icon repo-tree-loading-icon",
  error: "repo-tree-node-icon repo-tree-error-icon",
});

export const state = {
  /** @type {RepositoryScope | null} */
  repositoryScope: null,
  /** @type {RepositoryDescriptor[]} */
  repositories: [],
  /** @type {string[]} */
  checkedRepositoryPaths: [],
  /** @type {string} */
  activeRepositoryTreeKey: "",
  /** @type {string} */
  selectedFolderPath: "",
  /** @type {string} */
  selectedCheckoutPath: "",
  /** @type {string[]} */
  collapsedFolderPaths: [],
  /** @type {string[]} */
  repositoryTreeRootPathsOverride: [],
};

export const elements = {
  repoCount: document.querySelector("#repo-count"),
  repoFilter: document.querySelector("#repo-filter"),
  repoTree: document.querySelector("#repo-tree"),
  repoTreeStatus: document.querySelector("#repo-tree-status"),
  auditWorkspace: document.getElementById("audit-workspace"),
  auditScopeMode: /** @type {HTMLSelectElement} */ (document.getElementById("audit-scope-mode")),
  auditSelectionBadge: document.querySelector("#audit-selection-badge"),
  auditSelectionSummary: document.querySelector("#audit-selection-summary"),
  auditRootsInput: document.querySelector("#audit-roots-input"),
  auditIncludeAll: document.querySelector("#audit-include-all"),
  auditInspectionStatus: document.querySelector("#audit-inspection-status"),
  auditApplyScope: document.querySelector("#audit-apply-scope"),
  auditResultsScope: document.querySelector("#audit-results-scope"),
  runError: document.querySelector("#run-error"),
  auditResultsPanel: document.querySelector("#audit-results-panel"),
  auditResultsSummary: document.querySelector("#audit-results-summary"),
  auditTableShell: document.querySelector(".audit-table-shell"),
  auditResultsHead: document.querySelector("#audit-results-head"),
  auditResultsBody: document.querySelector("#audit-results-body"),
  auditQueuePanel: document.querySelector("#audit-queue-panel"),
  auditQueueSummary: document.querySelector("#audit-queue-summary"),
  auditQueueList: document.querySelector("#audit-queue-list"),
  auditQueueClear: document.querySelector("#audit-queue-clear"),
  auditQueueApply: document.querySelector("#audit-queue-apply"),
  auditRunnerPanel: document.querySelector("#audit-runner-panel"),
  runStatus: document.querySelector("#run-status"),
  stdoutOutput: document.querySelector("#stdout-output"),
  stderrOutput: document.querySelector("#stderr-output"),
};

/**
 * @template {HTMLElement} T
 * @param {string} id
 * @param {{new(): T}} type
 * @returns {T}
 */
export function workspaceElement(id, type) {
  const element = document.getElementById(id);
  if (!(element instanceof type)) {
    throw new Error(`Workspace is missing #${id}.`);
  }
  return element;
}

/** @param {RepositoryDescriptor[]} repositories */
export function mergeKnownRepositories(repositories) {
  const repositoriesByPath = new Map(state.repositories.map((repository) => [repository.path, repository]));
  const currentRepositoryPath = state.repositoryScope?.launch_mode === currentRepositoryLaunchMode
    ? state.repositoryScope.explorer_root : undefined;
  for (const repository of repositories) {
    repositoriesByPath.set(repository.path, {
      ...repository,
      context_current: repository.path === currentRepositoryPath,
    });
  }
  state.repositories = [...repositoriesByPath.values()].sort(compareRepositories);
}

export function checkedRepositories() {
  const paths = new Set(state.checkedRepositoryPaths);
  return state.repositories.filter(({ path }) => paths.has(path));
}

/** @param {string} branch */
export function checkoutBranchLabel(branch) {
  return branch === "HEAD" ? "Detached HEAD" : branch;
}

export function compareRepositories(left, right) {
  if (left.context_current !== right.context_current) {
    return left.context_current ? -1 : 1;
  }
  return left.name.localeCompare(right.name) || left.path.localeCompare(right.path);
}

function repositoryTreePathSeparator(path) {
  return /^(?:[A-Za-z]:\\|\\\\)/.test(path) ? "\\" : "/";
}

export function normalizeRepositoryTreePath(path) {
  // Repository identity comes from the server. Preserve roots and every path byte.
  return typeof path === "string" ? path : "";
}

export function splitRepositoryTreePath(path) {
  return path.split(repositoryTreePathSeparator(path)).filter(Boolean);
}

function repositoryTreePathPrefix(path) {
  const separator = repositoryTreePathSeparator(path);
  return path.endsWith(separator) ? path : path + separator;
}

export function repositoryTreePathWithin(parent, candidate) {
  return Boolean(parent && candidate && (parent === candidate || candidate.startsWith(repositoryTreePathPrefix(parent))));
}

export function relativeRepositoryTreeSegments(parent, candidate) {
  if (parent === candidate || !repositoryTreePathWithin(parent, candidate)) {
    return [];
  }
  return candidate.slice(repositoryTreePathPrefix(parent).length).split(repositoryTreePathSeparator(parent));
}

export function joinRepositoryTreePath(parent, segment) {
  return repositoryTreePathPrefix(parent) + segment;
}

export function parentDirectoryPath(path) {
  if (path === "/" || /^[A-Za-z]:[\\/]$/.test(path) || /^\\\\[^\\]+\\[^\\]+\\?$/.test(path)) {
    return "";
  }
  const separator = repositoryTreePathSeparator(path);
  const separatorIndex = path.lastIndexOf(separator);
  if (separatorIndex < 0) {
    return "";
  }
  if (separatorIndex === 0 || /^[A-Za-z]:$/.test(path.slice(0, separatorIndex))) {
    return path.slice(0, separatorIndex + 1);
  }
  return path.slice(0, separatorIndex);
}

export function focusedControlKey(root) {
  const focused = document.activeElement;
  return focused instanceof HTMLElement && root.contains(focused) ? focused.dataset.focusKey : undefined;
}

export function restoreControlFocus(root, key) {
  if (key) {
    const replacement = Array.from(root.querySelectorAll("[data-focus-key]")).find((node) => node.dataset.focusKey === key);
    replacement?.focus({ preventScroll: true });
  }
}

export function appendEmptyState(container, text) {
  const emptyState = document.createElement("div");
  emptyState.className = "empty-state";
  emptyState.textContent = text;
  container.append(emptyState);
}

export function appendToken(container, text, className) {
  const token = document.createElement("span");
  token.className = `context-token ${className}`;
  token.textContent = text;
  container.append(token);
}

export function auditQueueSummary(count) {
  return `${count} queued ${count === 1 ? "action" : "actions"}`;
}

export function summarizeAuditSelectionValues(values) {
  if (values.length <= 3) {
    return values.join(", ");
  }
  return `${values.slice(0, 3).join(", ")}, and ${values.length - 3} more`;
}

export function clearRunnerOutput() {
  elements.stdoutOutput.textContent = "";
  elements.stderrOutput.textContent = "";
}

export function renderRunError(value) {
  elements.runError.textContent = value;
}

export function setStatus(status) {
  elements.auditRunnerPanel.hidden = status === "idle";
  elements.runStatus.textContent = status;
  elements.runStatus.className = "status-pill";

  if (status === "running" || status === "loading") {
    elements.runStatus.classList.add("status-running");
    return;
  }
  if (status === "succeeded") {
    elements.runStatus.classList.add("status-succeeded");
    return;
  }
  if (status === "failed" || status === "unconfirmed") {
    elements.runStatus.classList.add("status-failed");
    return;
  }
  elements.runStatus.classList.add("status-idle");
}
