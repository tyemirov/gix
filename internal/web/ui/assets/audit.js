// @ts-check

import {
  auditChangeKindConvertProtocolValue,
  auditChangeKindDeleteFolderValue,
  auditChangeKindRenameFolderValue,
  auditChangeKindSyncWithRemoteValue,
  auditChangeStatusSkippedValue,
  auditChangeStatusSucceededValue,
  auditQueueSummary,
  auditSyncStrategyRequireCleanValue,
  elements,
  focusedControlKey,
  restoreControlFocus,
  state,
  appendEmptyState,
  appendToken,
  checkedRepositories,
  clearRunnerOutput,
  renderRunError,
  setStatus,
  summarizeAuditSelectionValues,
} from "./shared.js";
import {
  activeRepositoryTreeFolderPath,
  workingFolderRoots,
  revalidateRepositoryTree,
} from "./repo_tree.js";

import { applyAuditBatch, AuditRequestError, inspectRepositories, randomWorkspaceID } from "./workspace_api.js";
import { captureAuditBatch, inspectionScopeKey, newAuditScope, settleAuditBatch } from "./audit_model.js";
import { readAuditDrafts, writeAuditDrafts } from "./audit_storage.js";
import {
  availableAuditRowActions,
  formatAuditChangeKind,
  syncStrategyAllowed,
  syncStrategyOptions,
} from "./audit_actions.js";
import {
  auditColumnFilterValues,
  hideAuditTable,
  renderAuditDirtyFilesCell,
  renderAuditTable,
  renderAuditTableBody,
  setExpandedAuditTable,
} from "./audit_table.js";

/** @type {Map<string, import("./audit_model.js").AuditScopeState>} */
const auditScopes = new Map();
/** @type {import("./audit_model.js").AuditScopeState | null} */
let activeAuditScope = null;
/** @type {import("./audit_model.js").AuditBatch | null} */
let pendingAuditBatch = null;
let auditQueueApplying = false;

function renderAuditTaskState() {
  elements.auditRootsInput.value = workingFolderRoots().join(", ");
  renderAuditSelectionSummary();
}

function renderAuditSelectionSummary() {
  const auditRoots = workingFolderRoots();
  const selectedFolderPath = activeRepositoryTreeFolderPath();
  const checkedRoots = checkedRepositories().map((repository) => repository.path);
  const includeAllEnabled = Boolean(elements.auditIncludeAll?.checked);

  if (checkedRoots.length > 1) {
    elements.auditSelectionBadge.textContent = `${checkedRoots.length} checked repos`;
    elements.auditSelectionSummary.textContent = `Audit ${summarizeAuditSelectionValues(checkedRoots)}.${includeAllEnabled ? " Non-Git folders under those roots will be included." : " Uncheck repositories to narrow the next run."}`;
    return;
  }

  if (checkedRoots.length === 1) {
    elements.auditSelectionBadge.textContent = "Checked repo";
    elements.auditSelectionSummary.textContent = `Audit ${checkedRoots[0]}.${includeAllEnabled ? " Non-Git folders under this root will be included." : " Uncheck the repository to return to folder selection."}`;
    return;
  }

  if (selectedFolderPath) {
    elements.auditSelectionBadge.textContent = "Selected folder";
    elements.auditSelectionSummary.textContent = `Audit ${selectedFolderPath}.${includeAllEnabled ? " Non-Git folders under this root will be included." : " Select another folder when you want to move the audit target."}`;
    return;
  }

  if (auditRoots.length === 0) {
    elements.auditSelectionBadge.textContent = "No target";
    elements.auditSelectionSummary.textContent = "Select a folder in the tree or check repositories to prepare the next audit run.";
    return;
  }

  elements.auditSelectionBadge.textContent = auditRoots.length === 1 ? "1 audit root" : `${auditRoots.length} audit roots`;
  elements.auditSelectionSummary.textContent = `Audit ${summarizeAuditSelectionValues(auditRoots)}.${includeAllEnabled ? " Non-Git folders under those roots will be included." : ""}`;
}

function resolveAuditRoots() {
  return Array.from(new Set(workingFolderRoots()));
}

function currentAuditInspectionRequest() {
  return {
    roots: resolveAuditRoots(),
    include_all: Boolean(elements.auditIncludeAll?.checked),
  };
}

function workspaceDraftKey() {
  const catalog = state.repositoryCatalog;
  return JSON.stringify([catalog?.launch_path, catalog?.explorer_root, catalog?.launch_roots]);
}

/** @param {import("./audit_model.js").AuditScopeState} scope */
function saveDrafts(scope) {
  try {
    writeAuditDrafts(workspaceDraftKey(), inspectionScopeKey(scope.request), scope.drafts);
    scope.storageError = "";
  } catch (error) {
    scope.storageError = "Could not save audit drafts. " + String(error);
  }
}

/** @param {import("./audit_model.js").AuditScope} request */
function activateAuditScope(request) {
  const key = inspectionScopeKey(request);
  let scope = auditScopes.get(key);
  if (!scope) {
    scope = newAuditScope(request);
    try {
      scope.drafts = readAuditDrafts(workspaceDraftKey(), key);
    } catch (error) {
      scope.storageError = "Could not load saved audit drafts. " + String(error);
    }
    auditScopes.set(key, scope);
  }

  if (activeAuditScope !== scope && activeAuditScope?.read && !activeAuditScope.read.background) {
    activeAuditScope.read.controller.abort();
    activeAuditScope.read = null;
  }
  activeAuditScope = scope;
  return scope;
}

/** @param {import("./audit_model.js").AuditDraft} change */
function auditDraftProblem(change) {
  const rows = activeAuditScope?.rows;
  if (rows === null || rows === undefined) {
    return "Waiting for findings to verify this action.";
  }
  const row = rows.find((candidate) => candidate.path === change.path);
  if (!row || !availableAuditRowActions(row).some((action) => auditQueuedChangeMatchesAction(change, action))) {
    return "This action is unavailable in the latest findings.";
  }
  return "";
}

function auditQueuedChangeMatchesAction(change, action) {
  if (change.kind !== action.kind) {
    return false;
  }

  if (change.kind === auditChangeKindConvertProtocolValue) {
    const expectedChange = action.options;
    return change.source_protocol === expectedChange.source_protocol
      && change.target_protocol === expectedChange.target_protocol;
  }

  return true;
}

/** @param {import("./audit_model.js").AuditScopeState} scope */
async function readAuditScope(scope, background = false) {
  scope.read?.controller.abort();
  const read = { controller: new AbortController(), background };
  scope.read = read;
  scope.error = "";
  if (scope === activeAuditScope) {
    renderAuditWorkspace();
  }

  try {
    const rows = await inspectRepositories(scope.request, read.controller.signal);
    if (scope.read !== read) {
      return false;
    }
    scope.rows = rows;
    scope.filters = Object.fromEntries(Object.entries(scope.filters).filter(([column, value]) => {
      const values = auditColumnFilterValues(column, rows);
      return values.length > 1 && values.includes(value);
    }));
    scope.expandedPaths = new Set([...scope.expandedPaths].filter((path) => (
      rows.some((row) => row.path === path && row.dirty_file_entries?.length)
    )));
    return true;
  } catch (error) {
    if (scope.read === read && !read.controller.signal.aborted) {
      scope.error = String(error);
    }
    return false;
  } finally {
    if (scope.read === read) {
      scope.read = null;
      if (scope === activeAuditScope) {
        renderAuditWorkspace();
      }
    }
  }
}

export async function inspectAuditRoots(force = false) {
  renderAuditTaskState();
  const request = currentAuditInspectionRequest();
  if (request.roots.length === 0) {
    cancelAuditReads();
    activeAuditScope = null;
    renderAuditWorkspace();
    return;
  }

  const previous = activeAuditScope;
  const scope = activateAuditScope(request);
  if (force || scope !== previous || (!scope.read && (!scope.rows || scope.error))) {
    await readAuditScope(scope);
  }
}

export function cancelAuditReads() {
  for (const scope of auditScopes.values()) {
    scope.read?.controller.abort();
    scope.read = null;
  }
}

function renderAuditWorkspace() {
  const scope = activeAuditScope;
  if (scope?.rows) {
    renderAuditTable(scope);
    const included = scope.request.include_all ? " including non-Git folders" : "";
    elements.auditResultsScope.textContent = "Inspected " + summarizeAuditSelectionValues(scope.request.roots) + included + ".";
  } else {
    hideAuditTable();
  }
  if (scope?.read) {
    elements.auditInspectionStatus.textContent = scope.rows ? "Updating findings…" : "Inspecting scope…";
    elements.auditInspectionStatus.dataset.state = "loading";
  } else if (scope?.error) {
    elements.auditInspectionStatus.textContent = "Inspection failed. " + scope.error;
    elements.auditInspectionStatus.dataset.state = "failed";
  } else {
    elements.auditInspectionStatus.textContent = scope ? "Findings are current." : "Choose an audit scope.";
    elements.auditInspectionStatus.dataset.state = scope ? "ready" : "idle";
  }
  renderAuditQueue();
}

export function handleAuditResultsClick(event) {
  const eventTarget = event.target;
  if (!(eventTarget instanceof HTMLElement)) {
    return;
  }

  const dirtyFilesToggle = eventTarget.closest("[data-audit-dirty-toggle]");
  if (dirtyFilesToggle instanceof HTMLButtonElement) {
    toggleAuditDirtyFilesExpanded(dirtyFilesToggle);
    return;
  }

  const actionButton = eventTarget.closest("[data-audit-action]");
  if (!(actionButton instanceof HTMLButtonElement)) {
    return;
  }

  const actionKind = actionButton.dataset.auditAction || "";
  const actionPath = actionButton.dataset.auditPath || "";
  if (!actionKind || !actionPath) {
    return;
  }

  const queuedChangeID = actionButton.dataset.auditQueuedChangeId || "";
  if (queuedChangeID) {
    removeQueuedAuditChange(queuedChangeID);
    return;
  }

  const row = activeAuditScope?.rows?.find((candidate) => candidate.path === actionPath);
  if (!row) {
    renderRunError(`Audit row ${actionPath} is no longer available.`);
    return;
  }

  const action = availableAuditRowActions(row).find((candidate) => candidate.kind === actionKind);
  if (!action) {
    renderRunError(`Audit action ${actionKind} is not available for ${actionPath}.`);
    return;
  }

  queueAuditChange(row, action);
}

function toggleAuditDirtyFilesExpanded(button) {
  const scope = activeAuditScope;
  const path = button.dataset.auditDirtyToggle;
  const row = scope?.rows?.find((candidate) => candidate.path === path);
  const cell = button.closest("td");
  if (!row || !cell) {
    return;
  }

  const expanded = !scope.expandedPaths.has(path);
  if (expanded) {
    scope.expandedPaths.add(path);
  } else {
    scope.expandedPaths.delete(path);
  }
  renderAuditDirtyFilesCell(cell, row, expanded);
  setExpandedAuditTable(scope.expandedPaths.size > 0);
}

function queueAuditChange(row, action) {
  const existing = queuedAuditChangeForAction(row.path, action.kind);
  const candidate = {
    ...action.options,
    id: existing?.id ?? randomWorkspaceID(),
    kind: action.kind,
    path: row.path,
    revision: (existing?.revision ?? 0) + 1,
    title: action.label,
    description: action.description,
  };
  activeAuditScope.drafts = existing
    ? activeAuditScope.drafts.map((draft) => draft.id === candidate.id ? candidate : draft)
    : [...activeAuditScope.drafts, candidate];
  saveDrafts(activeAuditScope);
  renderAuditDraftChange();
}

function renderAuditDraftChange() {
  if (activeAuditScope.rows) {
    renderAuditTableBody(activeAuditScope);
  }
  renderAuditQueue();
}

function renderAuditQueue() {
  const drafts = activeAuditScope?.drafts ?? [];
  const shouldShowQueue = Boolean(drafts.length || pendingAuditBatch || activeAuditScope?.storageError);
  elements.auditQueuePanel.hidden = !shouldShowQueue;
  elements.auditQueueSummary.textContent = auditQueueSummary(drafts.length);
  const focusKey = focusedControlKey(elements.auditQueueList);
  elements.auditQueueList.replaceChildren();
  if (!shouldShowQueue) {
    return;
  }

  if (activeAuditScope?.storageError) {
    appendEmptyState(elements.auditQueueList, activeAuditScope.storageError);
  }
  if (drafts.length === 0) {
    appendEmptyState(elements.auditQueueList, "No actions queued for this scope.");
  }
  drafts.forEach((change) => {
    const container = document.createElement("article");
    container.className = "audit-queue-item";

    const heading = document.createElement("div");
    heading.className = "audit-queue-item-heading";

    const title = document.createElement("strong");
    title.textContent = change.title;

    const removeButton = document.createElement("button");
    removeButton.type = "button";
    removeButton.className = "secondary-button audit-queue-remove";
    removeButton.dataset.queueRemoveId = change.id;
    removeButton.dataset.focusKey = change.id + ":remove";
    removeButton.setAttribute("aria-label", "Remove " + change.title + " for " + change.path);
    removeButton.textContent = "Remove";
    heading.append(title, removeButton);

    const description = document.createElement("p");
    description.className = "audit-queue-description";
    description.textContent = change.description;

    const meta = document.createElement("div");
    meta.className = "audit-queue-meta";
    appendToken(meta, change.path, "token-context");
    container.append(heading, description, meta);

    const problem = auditDraftProblem(change);
    const notice = [change.outcome?.detail || change.outcome?.status, problem].filter(Boolean).join(" ");
    if (notice) {
      const issue = document.createElement("p");
      issue.className = "audit-queue-warning";
      issue.textContent = notice;
      container.append(issue);
    }
    const options = renderAuditQueueOptions(change);
    if (options) {
      container.append(options);
    }
    elements.auditQueueList.append(container);
  });

  renderAuditQueueControls();
  restoreControlFocus(elements.auditQueueList, focusKey);
}

function renderAuditQueueControls() {
  elements.auditQueueClear.disabled = !activeAuditScope?.drafts.length || auditQueueApplying;
  elements.auditQueueApply.disabled = auditQueueApplying || (!pendingAuditBatch && !auditQueueCanApply());
  elements.auditQueueApply.textContent = pendingAuditBatch && !auditQueueApplying ? "Retry original batch" : "Apply queue";
}

export function clearAuditQueue() {
  if (!activeAuditScope || auditQueueApplying) {
    return;
  }
  activeAuditScope.drafts = [];
  saveDrafts(activeAuditScope);
  renderAuditDraftChange();
}

export function handleAuditQueueListClick(event) {
  const eventTarget = event.target;
  if (!(eventTarget instanceof HTMLElement)) {
    return;
  }

  const removeButton = eventTarget.closest("[data-queue-remove-id]");
  if (!(removeButton instanceof HTMLButtonElement)) {
    return;
  }

  const changeID = removeButton.dataset.queueRemoveId || "";
  if (!changeID) {
    return;
  }

  removeQueuedAuditChange(changeID);
}

export function handleAuditQueueListChange(event) {
  const eventTarget = event.target;
  if (!(eventTarget instanceof HTMLElement)) {
    return;
  }

  const confirmDeleteCheckbox = eventTarget.closest("[data-queue-confirm-delete]");
  if (confirmDeleteCheckbox instanceof HTMLInputElement) {
    updateAuditQueueOption(confirmDeleteCheckbox.dataset.queueConfirmDelete || "", "confirm_delete", confirmDeleteCheckbox.checked);
    return;
  }

  const includeOwnerCheckbox = eventTarget.closest("[data-queue-include-owner]");
  if (includeOwnerCheckbox instanceof HTMLInputElement) {
    updateAuditQueueOption(includeOwnerCheckbox.dataset.queueIncludeOwner || "", "include_owner", includeOwnerCheckbox.checked);
    return;
  }

  const requireCleanCheckbox = eventTarget.closest("[data-queue-require-clean]");
  if (requireCleanCheckbox instanceof HTMLInputElement) {
    updateAuditQueueOption(requireCleanCheckbox.dataset.queueRequireClean || "", "require_clean", requireCleanCheckbox.checked);
    return;
  }

  const syncStrategySelect = eventTarget.closest("[data-queue-sync-strategy]");
  if (syncStrategySelect instanceof HTMLSelectElement) {
    updateAuditQueueOption(syncStrategySelect.dataset.queueSyncStrategy || "", "sync_strategy", syncStrategySelect.value);
  }
}

function updateAuditQueueOption(changeID, fieldName, fieldValue) {
  const scope = activeAuditScope;
  if (!changeID || !scope) {
    return;
  }
  const previousStorageError = scope.storageError;
  scope.drafts = scope.drafts.map((draft) => draft.id === changeID
    ? { ...draft, [fieldName]: fieldValue, revision: draft.revision + 1 }
    : draft);
  saveDrafts(scope);
  if (scope.storageError !== previousStorageError) {
    renderAuditQueue();
  } else {
    renderAuditQueueControls();
  }
}

function removeQueuedAuditChange(changeID) {
  if (!changeID || !activeAuditScope) {
    return;
  }
  activeAuditScope.drafts = activeAuditScope.drafts.filter((draft) => draft.id !== changeID);
  saveDrafts(activeAuditScope);
  renderAuditDraftChange();
}

export async function applyAuditQueue() {
  if (auditQueueApplying || (!pendingAuditBatch && !auditQueueCanApply())) {
    return;
  }

  const batch = pendingAuditBatch ?? captureAuditBatch(activeAuditScope, randomWorkspaceID());
  pendingAuditBatch = batch;
  auditQueueApplying = true;
  renderAuditQueueControls();
  clearRunnerOutput();
  renderRunError("");
  setStatus("loading");
  const included = batch.scope.request.include_all ? " including non-Git folders" : "";
  elements.auditApplyScope.textContent = "Submitted for " + summarizeAuditSelectionValues(batch.scope.request.roots) + included + ".";

  try {
    const operation = await applyAuditBatch(batch);
    settleAuditBatch(batch, operation.results);
    pendingAuditBatch = null;
    saveDrafts(batch.scope);
    renderAuditApplyResults(operation.results);
    if (operation.results.some((result) => result.status === auditChangeStatusSucceededValue)) {
      void revalidateRepositoryTree();
    }

    const inspected = await readAuditScope(batch.scope, true);
    const messages = operation.results
      .filter((result) => result.status !== auditChangeStatusSucceededValue)
      .map(formatAuditApplyIssue);
    if (inspected) {
      messages.push("Audit refreshed to match the current workspace state.");
    } else if (batch.scope.error) {
      messages.push("Audit refresh failed: " + batch.scope.error);
    }
    renderRunError(messages.join("\n"));
    const failed = operation.results.some((result) => result.status !== auditChangeStatusSucceededValue);
    setStatus(failed || operation.status !== "succeeded" ? "failed" : "succeeded");
  } catch (error) {
    if (error instanceof AuditRequestError && [413, 422].includes(error.status)) {
      pendingAuditBatch = null;
      renderRunError(error.message);
      setStatus("failed");
    } else {
      renderRunError("Apply outcome is unconfirmed. " + String(error));
      setStatus("unconfirmed");
    }
  } finally {
    auditQueueApplying = false;
    renderAuditWorkspace();
  }
}

function renderAuditApplyResults(results) {
  const stdoutSections = [];
  const stderrSections = [];

  results.forEach((result) => {
    const heading = [formatAuditChangeKind(result.kind), result.path].filter(Boolean).join(" · ");

    const stdoutLines = [];
    if (result.message) {
      stdoutLines.push(result.message);
    }
    if (result.stdout) {
      stdoutLines.push(result.stdout.trim());
    }
    if (stdoutLines.length > 0) {
      stdoutSections.push(`${heading}\n${stdoutLines.filter(Boolean).join("\n")}`.trim());
    }

    const stderrLines = [];
    if (result.error) {
      stderrLines.push(result.error);
    }
    if (result.stderr) {
      stderrLines.push(result.stderr.trim());
    }
    if (stderrLines.length > 0) {
      stderrSections.push(`${heading}\n${stderrLines.filter(Boolean).join("\n")}`.trim());
    }
  });

  elements.stdoutOutput.textContent = stdoutSections.join("\n\n");
  elements.stderrOutput.textContent = stderrSections.join("\n\n");
}

function formatAuditApplyIssue(result) {
  if (result.error) {
    return result.error;
  }
  if (result.status === auditChangeStatusSkippedValue) {
    return `${formatAuditChangeKind(result.kind)} skipped for ${result.path}`;
  }
  return `${formatAuditChangeKind(result.kind)} failed for ${result.path}`;
}

function queuedAuditChangeForAction(rowPath, actionKind) {
  return activeAuditScope?.drafts.find((change) => change.path === rowPath && change.kind === actionKind);
}

function renderAuditQueueOptions(change) {
  switch (change.kind) {
    case auditChangeKindDeleteFolderValue:
      return renderDeleteQueueOptions(change);
    case auditChangeKindRenameFolderValue:
      return renderRenameQueueOptions(change);
    case auditChangeKindConvertProtocolValue:
      return renderProtocolQueueOptions(change);
    case auditChangeKindSyncWithRemoteValue:
      return renderSyncQueueOptions(change);
    default:
      return null;
  }
}

function renderDeleteQueueOptions(change) {
  const container = document.createElement("div");
  container.className = "audit-queue-options";

  const warning = document.createElement("p");
  warning.className = "audit-queue-warning";
  warning.textContent = "This permanently removes the folder from disk. Confirm before applying.";

  const label = document.createElement("label");
  label.className = "checkbox-row audit-queue-confirm";

  const checkbox = document.createElement("input");
  checkbox.type = "checkbox";
  checkbox.checked = Boolean(change.confirm_delete);
  checkbox.dataset.queueConfirmDelete = change.id;
  checkbox.dataset.focusKey = change.id + ":confirm-delete";

  const copy = document.createElement("span");
  copy.textContent = "I understand this deletes the folder permanently";

  label.append(checkbox, copy);
  container.append(warning, label);
  return container;
}

function renderRenameQueueOptions(change) {
  const container = document.createElement("div");
  container.className = "audit-queue-options";

  const heading = document.createElement("div");
  heading.className = "audit-queue-options-heading";
  heading.textContent = "Rename options";

  const includeOwnerLabel = document.createElement("label");
  includeOwnerLabel.className = "checkbox-row audit-queue-confirm";

  const includeOwnerCheckbox = document.createElement("input");
  includeOwnerCheckbox.type = "checkbox";
  includeOwnerCheckbox.checked = Boolean(change.include_owner);
  includeOwnerCheckbox.dataset.queueIncludeOwner = change.id;
  includeOwnerCheckbox.dataset.focusKey = change.id + ":include-owner";

  const includeOwnerCopy = document.createElement("span");
  includeOwnerCopy.textContent = "Include the owner in the destination folder name";
  includeOwnerLabel.append(includeOwnerCheckbox, includeOwnerCopy);

  const requireCleanLabel = document.createElement("label");
  requireCleanLabel.className = "checkbox-row audit-queue-confirm";

  const requireCleanCheckbox = document.createElement("input");
  requireCleanCheckbox.type = "checkbox";
  requireCleanCheckbox.checked = Boolean(change.require_clean);
  requireCleanCheckbox.dataset.queueRequireClean = change.id;
  requireCleanCheckbox.dataset.focusKey = change.id + ":require-clean";

  const requireCleanCopy = document.createElement("span");
  requireCleanCopy.textContent = "Require a clean worktree before renaming";
  requireCleanLabel.append(requireCleanCheckbox, requireCleanCopy);

  container.append(heading, includeOwnerLabel, requireCleanLabel);
  return container;
}

function renderProtocolQueueOptions(change) {
  const container = document.createElement("div");
  container.className = "audit-queue-options";

  const heading = document.createElement("div");
  heading.className = "audit-queue-options-heading";
  heading.textContent = "Protocol change";

  const summary = document.createElement("p");
  summary.className = "audit-queue-description";
  summary.textContent = `${String(change.source_protocol || "").toUpperCase()} -> ${String(change.target_protocol || "").toUpperCase()}`;

  container.append(heading, summary);
  return container;
}

function renderSyncQueueOptions(change) {
  const container = document.createElement("div");
  container.className = "audit-queue-options";

  const heading = document.createElement("div");
  heading.className = "audit-queue-options-heading";
  heading.textContent = "Sync options";

  const label = document.createElement("label");
  label.className = "audit-queue-option-row";
  label.textContent = "Dirty-worktree policy";
  label.htmlFor = "sync-policy-" + change.id;

  const select = document.createElement("select");
  select.className = "select-input audit-queue-select";
  select.id = label.htmlFor;
  select.dataset.queueSyncStrategy = change.id;
  select.dataset.focusKey = change.id + ":sync-strategy";

  syncStrategyOptions.forEach((optionValue) => {
    const option = document.createElement("option");
    option.value = optionValue.value;
    option.textContent = optionValue.label;
    select.append(option);
  });

  const syncStrategy = change.sync_strategy || auditSyncStrategyRequireCleanValue;
  if (syncStrategyAllowed(syncStrategy)) {
    select.value = syncStrategy;
  }

  container.append(heading, label, select);
  return container;
}

function auditQueueCanApply() {
  const scope = activeAuditScope;
  if (!scope?.rows || scope.error || scope.read || scope.drafts.length === 0) {
    return false;
  }
  if (inspectionScopeKey(currentAuditInspectionRequest()) !== inspectionScopeKey(scope.request)) {
    return false;
  }
  return scope.drafts.every((change) => !auditDraftProblem(change)
    && (change.kind !== auditChangeKindDeleteFolderValue || Boolean(change.confirm_delete))
    && (change.kind !== auditChangeKindSyncWithRemoteValue || syncStrategyAllowed(change.sync_strategy ?? "")));
}

export function handleAuditResultsHeadChange(event) {
  const eventTarget = event.target;
  if (!(eventTarget instanceof HTMLSelectElement)) {
    return;
  }

  const headerName = eventTarget.dataset.auditColumnFilter || "";
  if (!headerName) {
    return;
  }

  const nextFilters = { ...activeAuditScope.filters };
  if (eventTarget.value) {
    nextFilters[headerName] = eventTarget.value;
  } else {
    delete nextFilters[headerName];
  }
  activeAuditScope.filters = nextFilters;
  renderAuditTableBody(activeAuditScope);
}
