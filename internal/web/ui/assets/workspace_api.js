// @ts-check

import {
  auditApplyEndpoint,
  auditChangeKindConvertProtocolValue,
  auditInspectEndpoint,
  foldersEndpoint,
  relativeRepositoryTreeSegments,
  repositoriesEndpoint,
} from "./shared.js";
import { hasAuditProtocolTarget, isAuditChangeKind } from "./audit_actions.js";

const jsonMediaType = "application/json";
const idempotencyHeader = "Idempotency-Key";
const resultStatuses = new Set(["succeeded", "failed", "skipped"]);
const operationStatuses = new Set(["succeeded", "failed", "canceled"]);
const inspectionTextFields = [
  "path", "folder_name", "final_github_repo", "origin_remote_status", "name_matches",
  "remote_default_branch", "local_branch", "in_sync", "remote_protocol",
  "origin_matches_canonical", "worktree_dirty", "dirty_files",
];

export class AuditRequestError extends Error {
  /** @param {number} status @param {string} code @param {string} message */
  constructor(status, code, message) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

/** @param {string} endpoint @param {RequestInit} options */
async function loadPayload(endpoint, options) {
  const response = await fetch(endpoint, options);
  const payload = await response.json().catch((error) => {
    const message = response.ok ? "Workspace response was not valid JSON." : `Workspace request failed with HTTP ${response.status}.`;
    throw new Error(message, { cause: error });
  });
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) {
    throw new Error("Invalid workspace response.");
  }
  if (!response.ok && typeof payload.code === "string" && typeof payload.message === "string") {
    throw new AuditRequestError(response.status, payload.code, payload.message);
  }
  return { response, payload };
}

/** @param {string} endpoint @param {RequestInit} options */
async function readPayload(endpoint, options) {
  const { response, payload } = await loadPayload(endpoint, options);
  if (!response.ok) {
    throw new Error("Workspace request failed with HTTP " + response.status + ".");
  }
  return payload;
}

/**
 * @param {import("./audit_model.js").AuditScope} scope
 * @param {AbortSignal} signal
 * @returns {Promise<import("./shared.js").AuditInspectionRow[]>}
 */
export async function inspectRepositories(scope, signal) {
  const payload = await readPayload(auditInspectEndpoint, {
    method: "POST",
    headers: { "Content-Type": jsonMediaType },
    body: JSON.stringify(scope),
    signal,
  });
  if (!Array.isArray(payload.roots) || payload.roots.length !== scope.roots.length
      || payload.roots.some((root, index) => root !== scope.roots[index])) {
    throw new Error("Inspection response does not match the requested scope.");
  }
  const rows = payload.rows === undefined ? [] : payload.rows;
  if (!Array.isArray(rows)) {
    throw new Error("Inspection response has invalid rows.");
  }
  const paths = new Set();
  for (const row of rows) {
    if (!row || inspectionTextFields.some((field) => typeof row[field] !== "string")
        || !row.path || paths.has(row.path)
        || typeof row.is_git_repository !== "boolean"
        || (row.head_tagged !== null && typeof row.head_tagged !== "boolean")) {
      throw new Error("Inspection response has an invalid repository row.");
    }
    paths.add(row.path);
    const files = row.dirty_file_entries === undefined ? [] : row.dirty_file_entries;
    if (!Array.isArray(files) || files.some((file) => (
      !file || typeof file.status !== "string" || typeof file.file !== "string"
    ))) {
      throw new Error("Inspection response has invalid dirty file entries.");
    }
    if (!Array.isArray(row.available_actions)
        || new Set(row.available_actions).size !== row.available_actions.length
        || row.available_actions.some((kind) => typeof kind !== "string" || !isAuditChangeKind(kind))
        || (row.available_actions.includes(auditChangeKindConvertProtocolValue) && !hasAuditProtocolTarget(row.remote_protocol))) {
      throw new Error("Inspection response has invalid available actions.");
    }
  }
  return rows;
}

/** @param {import("./audit_model.js").AuditBatch} batch */
export async function applyAuditBatch(batch) {
  const changes = batch.drafts.map(({ id, kind, path, confirm_delete, include_owner, require_clean,
    source_protocol, target_protocol, sync_strategy }) => ({
    id, kind, path, confirm_delete, include_owner, require_clean,
    source_protocol, target_protocol, sync_strategy,
  }));
  const { payload } = await loadPayload(auditApplyEndpoint, {
    method: "POST",
    headers: { "Content-Type": jsonMediaType, [idempotencyHeader]: batch.key },
    body: JSON.stringify({ changes }),
  });

  if (typeof payload.operation_id !== "string" || !payload.operation_id
      || !operationStatuses.has(payload.status) || !Array.isArray(payload.results)
      || payload.results.length !== changes.length) {
    throw new Error("The server did not acknowledge every submitted action.");
  }
  const expected = new Map(changes.map((change) => [change.id, change]));
  for (const result of payload.results) {
    const change = expected.get(result?.id);
    if (!change || result.kind !== change.kind || result.path !== change.path || !resultStatuses.has(result.status)
        || ["message", "stdout", "stderr", "error"].some((key) => result[key] !== undefined && typeof result[key] !== "string")) {
      throw new Error("The server returned an invalid result for a submitted action.");
    }
    expected.delete(result.id);
  }

  return { id: payload.operation_id, status: payload.status, results: payload.results };
}

/** @param {AbortSignal=} signal */
export async function loadRepositoryCatalog(signal) {
  const payload = await readPayload(repositoriesEndpoint, { signal });
  const repositories = payload.repositories === undefined ? [] : payload.repositories;
  if (!Array.isArray(repositories) || repositories.some((repository) => !isRepositoryDescriptor(repository))) {
    throw new Error("Repository catalog has an invalid repository.");
  }
  if (payload.launch_roots !== undefined && (!Array.isArray(payload.launch_roots)
      || payload.launch_roots.some((path) => typeof path !== "string" || !path))) {
    throw new Error("Repository catalog has invalid launch roots.");
  }
  if (["launch_path", "explorer_root", "launch_mode", "selected_repository_id", "error"]
    .some((field) => payload[field] !== undefined && typeof payload[field] !== "string")) {
    throw new Error("Repository catalog has invalid launch information.");
  }
  return { ...payload, repositories };
}

/** @param {string} path @param {AbortSignal} signal */
export async function loadDirectoryListing(path, signal) {
  const query = new URLSearchParams({ path });
  /** @type {import("./shared.js").DirectoryListing} */
  const payload = await readPayload(foldersEndpoint + "?" + query, { signal });
  if (payload.path !== path) {
    throw new Error("Directory listing does not match the requested path.");
  }
  if (payload.repository !== undefined && (!isRepositoryDescriptor(payload.repository) || payload.repository.path !== path)) {
    throw new Error("Directory listing has an invalid repository for the requested path.");
  }
  const folders = payload.folders === undefined ? [] : payload.folders;
  if (!Array.isArray(folders)) {
    throw new Error("Directory listing has invalid folders.");
  }
  const paths = new Set();
  for (const folder of folders) {
    if (!folder || typeof folder.path !== "string" || !folder.path || paths.has(folder.path)
        || typeof folder.name !== "string" || relativeRepositoryTreeSegments(path, folder.path).length !== 1
        || (folder.repository !== undefined && (!isRepositoryDescriptor(folder.repository) || folder.repository.path !== folder.path))) {
      throw new Error("Directory listing has an invalid child folder.");
    }
    paths.add(folder.path);
  }
  return { folders, repository: payload.repository };
}

/** @param {unknown} repository */
function isRepositoryDescriptor(repository) {
  return repository && typeof repository === "object"
    && "id" in repository && typeof repository.id === "string" && repository.id
    && "path" in repository && typeof repository.path === "string" && repository.path
    && "name" in repository && typeof repository.name === "string"
    && "dirty" in repository && typeof repository.dirty === "boolean"
    && "context_current" in repository && typeof repository.context_current === "boolean"
    && ["current_branch", "default_branch", "error"].every((field) => (
      !(field in repository) || typeof repository[field] === "string"
    ));
}

export function randomWorkspaceID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, "0")).join("");
}
