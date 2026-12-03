// @ts-check

import { isAuditChangeKind } from "./audit_actions.js";

const storagePrefix = "gix.audit.drafts.v1.";

/**
 * @param {string} workspaceKey
 * @param {string} scopeKey
 * @returns {import("./audit_model.js").AuditDraft[]}
 */
export function readAuditDrafts(workspaceKey, scopeKey) {
  const raw = localStorage.getItem(storagePrefix + JSON.stringify([workspaceKey, scopeKey]));
  if (raw === null) {
    return [];
  }

  const drafts = JSON.parse(raw);
  if (!Array.isArray(drafts) || drafts.some((draft) => (
    !draft || typeof draft.kind !== "string" || !isAuditChangeKind(draft.kind) || typeof draft.id !== "string" || !draft.id
    || typeof draft.path !== "string" || !draft.path || !Number.isSafeInteger(draft.revision) || draft.revision < 1
    || typeof draft.title !== "string" || typeof draft.description !== "string"
    || ["require_clean", "include_owner"].some((field) => draft[field] !== undefined && typeof draft[field] !== "boolean")
    || ["source_protocol", "target_protocol", "sync_strategy"].some((field) => draft[field] !== undefined && typeof draft[field] !== "string")
    || (draft.outcome !== undefined && (!draft.outcome || !["failed", "skipped"].includes(draft.outcome.status)))
  )) || new Set(drafts.map((draft) => draft.id)).size !== drafts.length) {
    throw new Error("Saved audit drafts are invalid.");
  }
  return drafts.map((draft) => ({ ...draft, confirm_delete: false }));
}

/**
 * @param {string} workspaceKey
 * @param {string} scopeKey
 * @param {import("./audit_model.js").AuditDraft[]} drafts
 */
export function writeAuditDrafts(workspaceKey, scopeKey, drafts) {
  const key = storagePrefix + JSON.stringify([workspaceKey, scopeKey]);
  if (drafts.length === 0) {
    localStorage.removeItem(key);
    return;
  }
  localStorage.setItem(key, JSON.stringify(drafts.map((draft) => ({
    ...draft,
    confirm_delete: false,
    outcome: draft.outcome ? { status: draft.outcome.status } : undefined,
  }))));
}
