// @ts-check

/**
 * @typedef {import("./shared.js").AuditInspectionRow} AuditInspectionRow
 * @typedef {import("./shared.js").AuditQueuedChange} AuditQueuedChange
 * @typedef {import("./shared.js").AuditChangeApplyResult} AuditChangeApplyResult
 * @typedef {{ roots: string[], include_all: boolean, exact?: true }} AuditScope
 * @typedef {AuditQueuedChange & {
 *   title: string,
 *   description: string,
 *   revision: number,
 *   outcome?: { status: "failed" | "skipped", detail?: string },
 * }} AuditDraft
 * @typedef {{
 *   request: AuditScope,
 *   drafts: AuditDraft[],
 *   rows: AuditInspectionRow[] | null,
 *   filters: Record<string, string>,
 *   expandedPaths: Set<string>,
 *   read: { controller: AbortController, background: boolean } | null,
 *   error: string,
 *   storageError: string,
 * }} AuditScopeState
 * @typedef {{ scope: AuditScopeState, key: string, drafts: AuditDraft[] }} AuditBatch
 */

/** @param {AuditScope} request */
export function inspectionScopeKey(request) {
  return JSON.stringify(request.exact ? ["checkouts", request.roots] : [request.roots, request.include_all]);
}

/** @param {AuditScope} request */
export function newAuditScope(request) {
  /** @type {AuditScopeState} */
  const scope = {
    request: { ...request, roots: request.roots.slice() },
    drafts: [],
    rows: null,
    filters: {},
    expandedPaths: new Set(),
    read: null,
    error: "",
    storageError: "",
  };
  return scope;
}

/**
 * @param {AuditScopeState} scope
 * @param {string} key
 */
export function captureAuditBatch(scope, key) {
  return { scope, key, drafts: scope.drafts.map((draft) => ({ ...draft })) };
}

/**
 * @param {AuditBatch} batch
 * @param {AuditChangeApplyResult[]} results
 */
export function settleAuditBatch(batch, results) {
  const revisions = new Map(batch.drafts.map((draft) => [draft.id, draft.revision]));
  const byID = new Map(results.map((result) => [result.id, result]));
  batch.scope.drafts = batch.scope.drafts.flatMap((draft) => {
    const result = byID.get(draft.id);
    if (!result || revisions.get(draft.id) !== draft.revision) {
      return [draft];
    }
    if (result.status === "succeeded") {
      return [];
    }
    return [{
      ...draft,
      confirm_delete: false,
      outcome: { status: result.status, detail: result.error || result.message },
    }];
  });
}
