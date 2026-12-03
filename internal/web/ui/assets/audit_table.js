// @ts-check

import { auditDirtyFilesPreviewLimit, elements, focusedControlKey, restoreControlFocus } from "./shared.js";
import { availableAuditRowActions } from "./audit_actions.js";

const auditColumns = [
  { key: "path", label: "Repo Path", className: "audit-column-path" },
  { key: "final_github_repo", label: "GitHub", className: "audit-column-repository" },
  { key: "origin_remote_status", label: "Origin", className: "audit-column-status" },
  { key: "name_matches", label: "Name", className: "audit-column-status" },
  { key: "remote_default_branch", label: "Remote", className: "audit-column-branch" },
  { key: "local_branch", label: "Local Branch", className: "audit-column-branch" },
  { key: "in_sync", label: "Sync", className: "audit-column-status" },
  { key: "remote_protocol", label: "Protocol", className: "audit-column-status" },
  { key: "origin_matches_canonical", label: "Canonical", className: "audit-column-status" },
  { key: "worktree_dirty", label: "Dirty", className: "audit-column-status" },
  { key: "dirty_files", label: "Dirty Files", className: "audit-column-dirty-files" },
];

/** @param {import("./audit_model.js").AuditScopeState} scope */
export function renderAuditTable(scope) {
  const focusKey = focusedControlKey(elements.auditResultsHead);
  renderAuditTableHead(scope);
  renderAuditTableBody(scope);
  elements.auditResultsPanel.hidden = false;
  restoreControlFocus(elements.auditResultsHead, focusKey);
}

/** @param {import("./audit_model.js").AuditScopeState} scope */
function renderAuditTableHead({ rows, filters }) {
  elements.auditResultsHead.replaceChildren();
  const headerRow = document.createElement("tr");
  headerRow.setAttribute("role", "row");
  auditColumns.forEach(({ key: headerName, label, className }) => {
    const headerCell = document.createElement("th");
    headerCell.scope = "col";
    headerCell.setAttribute("role", "columnheader");
    headerCell.className = className;

    const headerStack = document.createElement("div");
    headerStack.className = "audit-header-stack";

    const headerLabel = document.createElement("span");
    headerLabel.className = "audit-header-label";
    headerLabel.textContent = label;
    headerStack.append(headerLabel);

    const filterControl = renderAuditColumnFilterControl(headerName, label, rows, filters[headerName]);
    if (filterControl) {
      headerStack.append(filterControl);
    }

    headerCell.append(headerStack);
    headerRow.append(headerCell);
  });

  const actionsHeaderCell = document.createElement("th");
  actionsHeaderCell.scope = "col";
  actionsHeaderCell.setAttribute("role", "columnheader");
  actionsHeaderCell.className = "audit-column-actions";
  actionsHeaderCell.textContent = "Actions";
  headerRow.append(actionsHeaderCell);
  elements.auditResultsHead.append(headerRow);
}

/** @param {import("./audit_model.js").AuditScopeState} scope */
export function renderAuditTableBody({ rows, filters, expandedPaths, drafts }) {
  const focusKey = focusedControlKey(elements.auditResultsBody);
  elements.auditResultsBody.replaceChildren();
  const queuedByAction = new Map(drafts.map((draft) => [JSON.stringify([draft.path, draft.kind]), draft.id]));

  const filteredRows = filterTypedAuditRows(rows, filters);
  if (filteredRows.length === 0) {
    const emptyRow = document.createElement("tr");
    const emptyCell = document.createElement("td");
    emptyCell.colSpan = auditColumns.length + 1;
    emptyCell.textContent = rows.length === 0
      ? "No repositories or folders matched the inspected roots."
      : "No audit rows match the current column filters.";
    emptyRow.append(emptyCell);
    elements.auditResultsBody.append(emptyRow);
  } else {
    filteredRows.forEach((row) => {
      const rowElement = document.createElement("tr");
      rowElement.setAttribute("role", "row");
      for (const { key, label, className } of auditColumns) {
        const isRowHeader = key === "path";
        const cell = document.createElement(isRowHeader ? "th" : "td");
        cell.dataset.label = label;
        cell.className = className;
        cell.setAttribute("role", isRowHeader ? "rowheader" : "cell");
        if (isRowHeader) {
          cell.scope = "row";
        }
        if (key === "dirty_files") {
          renderAuditDirtyFilesCell(cell, row, expandedPaths.has(row.path));
        } else {
          cell.textContent = row[key];
        }
        rowElement.append(cell);
      }

      const actionsCell = document.createElement("td");
      actionsCell.className = "audit-actions-cell";
      actionsCell.dataset.label = "Actions";
      actionsCell.setAttribute("role", "cell");
      const actions = availableAuditRowActions(row);
      if (actions.length === 0) {
        const emptyLabel = document.createElement("span");
        emptyLabel.className = "panel-note";
        emptyLabel.textContent = "No actions";
        actionsCell.append(emptyLabel);
      } else {
        const actionsList = document.createElement("div");
        actionsList.className = "audit-actions-list";
        actions.forEach((action) => {
          const button = document.createElement("button");
          button.type = "button";
          const key = JSON.stringify([row.path, action.kind]);
          const queuedChangeID = queuedByAction.get(key);
          button.className = "secondary-button audit-action-button";
          button.dataset.auditAction = action.kind;
          button.dataset.auditPath = row.path;
          button.dataset.focusKey = key;
          button.textContent = action.label;
          if (queuedChangeID) {
            button.classList.add("audit-action-button-queued");
            button.dataset.auditQueuedChangeId = queuedChangeID;
            button.textContent = "Remove " + action.label;
          }
          actionsList.append(button);
        });
        actionsCell.append(actionsList);
      }

      rowElement.append(actionsCell);
      elements.auditResultsBody.append(rowElement);
    });
  }

  elements.auditResultsSummary.textContent = formatAuditResultsSummary(filteredRows.length, rows.length);
  setExpandedAuditTable(expandedPaths.size > 0);
  restoreControlFocus(elements.auditResultsBody, focusKey);
}

export function hideAuditTable() {
  elements.auditResultsPanel.hidden = true;
  elements.auditResultsSummary.textContent = "";
  elements.auditResultsHead.replaceChildren();
  elements.auditResultsBody.replaceChildren();
  setExpandedAuditTable(false);
}

export function setExpandedAuditTable(expanded) {
  elements.auditTableShell.classList.toggle("audit-table-shell-dirty-expanded", expanded);
}

export function renderAuditDirtyFilesCell(cell, row, expanded) {
  const focusKey = focusedControlKey(cell);
  cell.replaceChildren();
  const dirtyFileEntries = row.dirty_file_entries ?? [];
  if (dirtyFileEntries.length === 0) {
    return;
  }

  const visibleEntries = expanded ? dirtyFileEntries : dirtyFileEntries.slice(0, auditDirtyFilesPreviewLimit);

  const shell = document.createElement("div");
  shell.className = "audit-dirty-files-shell";

  const nestedTable = document.createElement("table");
  nestedTable.className = "audit-dirty-files-table";

  const nestedHead = document.createElement("thead");
  const headRow = document.createElement("tr");
  const statusHead = document.createElement("th");
  statusHead.scope = "col";
  statusHead.textContent = "Status";
  const fileHead = document.createElement("th");
  fileHead.scope = "col";
  fileHead.textContent = "File";
  headRow.append(statusHead, fileHead);
  nestedHead.append(headRow);

  const nestedBody = document.createElement("tbody");
  visibleEntries.forEach((dirtyFileEntry) => {
    const entryRow = document.createElement("tr");

    const statusCell = document.createElement("td");
    statusCell.className = "audit-dirty-files-status";
    statusCell.textContent = dirtyFileEntry.status;

    const fileCell = document.createElement("td");
    fileCell.className = "audit-dirty-files-path";
    fileCell.textContent = dirtyFileEntry.file;

    entryRow.append(statusCell, fileCell);
    nestedBody.append(entryRow);
  });

  nestedTable.append(nestedHead, nestedBody);
  shell.append(nestedTable);

  if (dirtyFileEntries.length > auditDirtyFilesPreviewLimit) {
    const summary = document.createElement("p");
    summary.className = "audit-dirty-files-summary";
    summary.textContent = expanded
      ? `Showing all ${dirtyFileEntries.length} dirty files.`
      : `Showing ${visibleEntries.length} of ${dirtyFileEntries.length} dirty files.`;
    shell.append(summary);

    const toggleButton = document.createElement("button");
    toggleButton.type = "button";
    toggleButton.className = "secondary-button audit-dirty-files-toggle";
    toggleButton.dataset.auditDirtyToggle = row.path;
    toggleButton.dataset.focusKey = JSON.stringify([row.path, "dirty-files"]);
    toggleButton.setAttribute("aria-expanded", String(expanded));
    toggleButton.textContent = expanded ? "Show less" : "Show more";
    shell.append(toggleButton);
  }

  cell.append(shell);
  restoreControlFocus(cell, focusKey);
}

function renderAuditColumnFilterControl(headerName, label, rows, value) {
  const optionValues = auditColumnFilterValues(headerName, rows);
  if (optionValues.length <= 1) {
    return null;
  }

  const filterControl = document.createElement("select");
  filterControl.className = "select-input audit-column-filter";
  filterControl.dataset.auditColumnFilter = headerName;
  filterControl.dataset.focusKey = "filter:" + headerName;
  filterControl.setAttribute("aria-label", "Filter by " + label);

  const allOption = document.createElement("option");
  allOption.value = "";
  allOption.textContent = "All";
  filterControl.append(allOption);

  optionValues.forEach((optionValue) => {
    const option = document.createElement("option");
    option.value = optionValue;
    option.textContent = optionValue;
    filterControl.append(option);
  });

  filterControl.value = value || "";
  return filterControl;
}

export function auditColumnFilterValues(headerName, rows) {
  return Array.from(new Set(rows.map((row) => typedAuditColumnValue(row, headerName)).filter(Boolean)))
    .sort((left, right) => left.localeCompare(right, undefined, { numeric: true, sensitivity: "base" }));
}

function filterTypedAuditRows(rows, filters) {
  const activeFilters = Object.entries(filters);
  if (activeFilters.length === 0) {
    return rows;
  }
  return rows.filter((row) => activeFilters.every(([headerName, filterValue]) => typedAuditColumnValue(row, headerName) === filterValue));
}

function typedAuditColumnValue(row, headerName) {
  if (headerName === "dirty_files") {
    return (row.dirty_file_entries ?? []).map(({ status, file }) => status + " " + file).join("; ");
  }
  return row[headerName];
}

function formatAuditResultsSummary(visibleCount, totalCount) {
  if (visibleCount === totalCount) {
    return `${totalCount} ${totalCount === 1 ? "row" : "rows"}`;
  }
  return `${visibleCount} of ${totalCount} ${totalCount === 1 ? "row" : "rows"}`;
}
