// @ts-check

import {
  auditChangeKindConvertProtocolValue,
  auditChangeStatusSkippedValue,
  auditInspectEndpoint,
  checkoutDetailsEndpoint,
  foldersEndpoint,
  operationPlanBlocked,
  operationPlanReady,
  operationPlanSkipped,
  operationPlansEndpoint,
  operationTargetCheckouts,
  operationTypesEndpoint,
  operationsEndpoint,
  relativeRepositoryTreeSegments,
  repositoriesEndpoint,
  repositoryScopeEndpoint,
} from "./shared.js";
import { hasAuditProtocolTarget, isAuditChangeKind } from "./audit_actions.js";

const jsonMediaType = "application/json";
const idempotencyHeader = "Idempotency-Key";
const resultStatuses = new Set(["succeeded", "failed", "skipped"]);
const operationStatuses = new Set(["succeeded", "failed", "canceled"]);
const planStatuses = new Set([operationPlanReady, operationPlanSkipped, operationPlanBlocked]);
const inspectionTextFields = [
  "path", "folder_name", "final_github_repo", "origin_remote_status", "name_matches",
  "remote_default_branch", "local_branch", "in_sync", "remote_protocol",
  "origin_matches_canonical", "worktree_dirty", "dirty_files",
];

/**
 * @typedef {{from: string, to: string, label: string}} ProtocolTransition
 * @typedef {{kind: string, label: string, group: string, protocol_transitions: ProtocolTransition[]}} OperationType
 * @typedef {{
 *   kind: string, target_kind: "checkouts" | "folders", paths: string[],
 *   source_protocol: string, target_protocol: string,
 * }} OperationPlanRequest
 * @typedef {{
 *   path: string, status: "ready" | "skipped" | "blocked", current?: string, proposed?: string, message?: string,
 * }} OperationPlanTarget
 * @typedef {{id: string, kind: string, targets: OperationPlanTarget[]}} OperationPlan
 * @typedef {{id: string, status: string, results: import("./shared.js").AuditChangeApplyResult[]}} OperationResult
 * @typedef {{
 *   path: string, current_branch: string, head?: string, origin?: string,
 *   changes: import("./shared.js").AuditDirtyFileEntry[],
 * }} CheckoutDetails
 */

export class WorkspaceRequestError extends Error {
  /** @param {number} status @param {string} code @param {string} message */
  constructor(status, code, message) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

/** @param {string} endpoint @param {RequestInit} options */
async function loadPayload(endpoint, options) {
  const response = await fetch(endpoint, { cache: "no-store", ...options });
  const payload = await response.json().catch((error) => {
    const message = response.ok ? "Workspace response was not valid JSON." : `Workspace request failed with HTTP ${response.status}.`;
    throw new Error(message, { cause: error });
  });
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) {
    throw new Error("Invalid workspace response.");
  }
  if (!response.ok && typeof payload.code === "string" && typeof payload.message === "string") {
    throw new WorkspaceRequestError(response.status, payload.code, payload.message);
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
        || !row.path || paths.has(row.path) || (scope.exact && !scope.roots.includes(row.path))
        || typeof row.is_git_repository !== "boolean"
        || (row.head_tagged !== null && typeof row.head_tagged !== "boolean")) {
      throw new Error("Inspection response has an invalid repository row.");
    }
    paths.add(row.path);
    const files = row.dirty_file_entries === undefined ? [] : row.dirty_file_entries;
    if (!Array.isArray(files) || files.some((file) => !isChangedFile(file))) {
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

/** @param {unknown} file */
function isChangedFile(file) {
  return file !== null && typeof file === "object"
    && "status" in file && typeof file.status === "string"
    && "file" in file && typeof file.file === "string";
}

/** @param {string} path @param {AbortSignal} signal @returns {Promise<CheckoutDetails>} */
export async function inspectCheckout(path, signal) {
  const payload = await readPayload(checkoutDetailsEndpoint + "?" + new URLSearchParams({ path }), { signal });
  if (payload.path !== path || typeof payload.current_branch !== "string"
      || ["head", "origin"].some((field) => payload[field] !== undefined && typeof payload[field] !== "string")
      || !Array.isArray(payload.changes) || payload.changes.some((file) => !isChangedFile(file))) {
    throw new Error("Checkout details do not match the requested checkout.");
  }
  return payload;
}

/** @param {AbortSignal} signal @returns {Promise<OperationType[]>} */
export async function loadOperationTypes(signal) {
  const { operations } = await readPayload(operationTypesEndpoint, { signal });
  if (!Array.isArray(operations) || operations.some((operation) => (
    !operation || typeof operation.kind !== "string" || !operation.kind
    || typeof operation.label !== "string" || typeof operation.group !== "string"
  )) || new Set(operations.map((operation) => operation.kind)).size !== operations.length) {
    throw new Error("Operation catalog is invalid.");
  }

  const supported = operations.filter((operation) => operation.kind === auditChangeKindConvertProtocolValue);
  for (const operation of supported) {
    const transitions = operation.protocol_transitions;
    if (!Array.isArray(transitions) || !transitions.length || transitions.some((transition) => (
      !transition || !["ssh", "https"].includes(transition.from) || !["ssh", "https"].includes(transition.to)
      || transition.from === transition.to || typeof transition.label !== "string" || !transition.label
    )) || new Set(transitions.map((transition) => `${transition.from}:${transition.to}`)).size !== transitions.length) {
      throw new Error("Operation catalog has invalid protocol transitions.");
    }
  }
  return supported;
}

/** @param {OperationPlanRequest} request @param {AbortSignal} signal @returns {Promise<OperationPlan>} */
export async function createOperationPlan(request, signal) {
  const payload = await readPayload(operationPlansEndpoint, {
    method: "POST",
    headers: { "Content-Type": jsonMediaType },
    body: JSON.stringify(request),
    signal,
  });
  if (!payload.id || typeof payload.id !== "string" || payload.kind !== request.kind || !Array.isArray(payload.targets)) {
    throw new Error("Operation preview is invalid.");
  }
  const paths = new Set();
  for (const target of payload.targets) {
    if (!target || typeof target.path !== "string" || !target.path || paths.has(target.path)
        || (request.target_kind === operationTargetCheckouts && !request.paths.includes(target.path))
        || !planStatuses.has(target.status)
        || ["current", "proposed", "message"].some((field) => target[field] !== undefined && typeof target[field] !== "string")
        || (target.status === operationPlanReady && (!target.current || !target.proposed))) {
      throw new Error("Operation preview contains an invalid checkout.");
    }
    paths.add(target.path);
  }
  return payload;
}

/** @param {import("./audit_model.js").AuditBatch} batch */
export async function applyAuditBatch(batch) {
  const changes = batch.drafts.map(({ id, kind, path, confirm_delete, include_owner, require_clean,
    source_protocol, target_protocol, sync_strategy }) => ({
    id, kind, path, confirm_delete, include_owner, require_clean,
    source_protocol, target_protocol, sync_strategy,
  }));
  const payload = await submitOperation({ changes }, batch.key);
  return parseOperationResult(payload, changes, "id");
}

/** @param {OperationPlan} plan @param {string} key */
export async function applyOperationPlan(plan, key) {
  const payload = await submitOperation({ plan_id: plan.id }, key);
  const targets = plan.targets.map((target) => ({ ...target, kind: plan.kind }));
  return parseOperationResult(payload, targets, "path");
}

/** @param {object} body @param {string} key */
async function submitOperation(body, key) {
  const { payload } = await loadPayload(operationsEndpoint, {
    method: "POST",
    headers: { "Content-Type": jsonMediaType, [idempotencyHeader]: key },
    body: JSON.stringify(body),
  });
  return payload;
}

/**
 * @param {any} payload
 * @param {{path: string, kind: string, id?: string, status?: string}[]} changes
 * @param {"id" | "path"} by
 * @returns {OperationResult}
 */
function parseOperationResult(payload, changes, by) {
  if (typeof payload.operation_id !== "string" || !payload.operation_id
      || !operationStatuses.has(payload.status) || !Array.isArray(payload.results)
      || payload.results.length !== changes.length) {
    throw new Error("The server did not acknowledge every submitted action.");
  }
  const expected = new Map(changes.map((change) => [change[by], change]));
  const ids = new Set();
  for (const result of payload.results) {
    const change = expected.get(result?.[by]);
    if (!change || typeof result.id !== "string" || !result.id || ids.has(result.id)
        || result.kind !== change.kind || result.path !== change.path || !resultStatuses.has(result.status)
        || (change.status && change.status !== operationPlanReady && result.status !== auditChangeStatusSkippedValue)
        || ["message", "stdout", "stderr", "error"].some((key) => result[key] !== undefined && typeof result[key] !== "string")) {
      throw new Error("The server returned an invalid result for a submitted action.");
    }
    ids.add(result.id);
    expected.delete(result[by]);
  }

  return { id: payload.operation_id, status: payload.status, results: payload.results };
}

/** @param {AbortSignal=} signal */
export async function loadRepositoryScope(signal) {
  const payload = await readPayload(repositoryScopeEndpoint, { signal });
  if (payload.launch_roots !== undefined && (!Array.isArray(payload.launch_roots)
      || payload.launch_roots.some((path) => typeof path !== "string" || !path))) {
    throw new Error("Workspace scope has invalid launch roots.");
  }
  if (["launch_path", "explorer_root", "launch_mode"]
    .some((field) => payload[field] !== undefined && typeof payload[field] !== "string")
      || (payload.external_git_metadata !== undefined && typeof payload.external_git_metadata !== "boolean")
      || !(payload.explorer_root || payload.launch_path || payload.launch_roots?.length)) {
    throw new Error("Workspace scope has invalid launch information.");
  }
  return /** @type {import("./shared.js").RepositoryScope} */ (payload);
}

/** @param {AbortSignal=} signal */
export async function loadRepositoryCatalog(signal) {
  /** @type {import("./shared.js").RepositoryCatalog} */
  const payload = await readPayload(repositoriesEndpoint, { signal });
  if (payload.error !== undefined && typeof payload.error !== "string") {
    throw new Error("Repository catalog has an invalid error.");
  }
  if (payload.error) {
    throw new Error(payload.error);
  }
  const repositories = payload.repositories === undefined ? [] : payload.repositories;
  if (!Array.isArray(repositories) || repositories.some((repository) => !isRepositoryDescriptor(repository))) {
    throw new Error("Repository catalog has an invalid repository.");
  }
  return repositories;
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
