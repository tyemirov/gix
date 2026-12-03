// @ts-check

import {
  auditChangeKindCommitChangesValue,
  auditChangeKindConvertProtocolValue,
  auditChangeKindDeleteFolderValue,
  auditChangeKindRenameFolderValue,
  auditChangeKindSyncWithRemoteValue,
  auditChangeKindUpdateCanonicalValue,
  auditChangeKindUpdateChangelogValue,
  auditSyncStrategyCommitChangesValue,
  auditSyncStrategyRequireCleanValue,
  auditSyncStrategyStashChangesValue,
} from "./shared.js";

/**
 * @typedef {import("./shared.js").AuditInspectionRow} AuditInspectionRow
 * @typedef {Partial<import("./shared.js").AuditQueuedChange>} AuditChangeOptions
 * @typedef {{
 *   title: string,
 *   label?: (row: AuditInspectionRow) => string,
 *   describe: (row: AuditInspectionRow) => string,
 *   options?: (row: AuditInspectionRow) => AuditChangeOptions,
 * }} AuditActionDefinition
 */

const protocolTargets = new Map([["ssh", "https"], ["https", "ssh"]]);

export const syncStrategyOptions = [
  { value: auditSyncStrategyRequireCleanValue, label: "Require clean worktree" },
  { value: auditSyncStrategyStashChangesValue, label: "Stash tracked changes" },
  { value: auditSyncStrategyCommitChangesValue, label: "Commit tracked changes" },
];

/** @type {Record<string, AuditActionDefinition>} */
const auditActions = {
  [auditChangeKindRenameFolderValue]: {
    title: "Rename folder",
    describe: (row) => knownAuditValue(row.final_github_repo)
      ? `Rename the folder to match ${row.final_github_repo}.`
      : "Rename the folder to match the audited repository name.",
    options: () => ({ require_clean: true }),
  },
  [auditChangeKindUpdateCanonicalValue]: {
    title: "Fix canonical remote",
    describe: (row) => knownAuditValue(row.final_github_repo)
      ? `Update origin to the canonical repository ${row.final_github_repo}.`
      : "Update origin to the canonical repository.",
  },
  [auditChangeKindConvertProtocolValue]: {
    title: "Switch remote protocol",
    label: (row) => `Switch to ${protocolTargets.get(row.remote_protocol).toUpperCase()}`,
    describe: (row) => `Convert origin from ${row.remote_protocol.toUpperCase()} to ${protocolTargets.get(row.remote_protocol).toUpperCase()}.`,
    options: (row) => ({ source_protocol: row.remote_protocol, target_protocol: protocolTargets.get(row.remote_protocol) }),
  },
  [auditChangeKindSyncWithRemoteValue]: {
    title: "Sync with remote",
    describe: (row) => `Refresh the local repository state against ${row.remote_default_branch} using a reviewed dirty-worktree policy.`,
    options: () => ({ sync_strategy: auditSyncStrategyRequireCleanValue }),
  },
  [auditChangeKindUpdateChangelogValue]: {
    title: "Update changelog",
    describe: () => "Generate the next changelog section from recent changes and insert it into CHANGELOG.md.",
  },
  [auditChangeKindCommitChangesValue]: {
    title: "Commit changes",
    describe: () => "Generate a commit message from the pending changes and commit the full worktree.",
  },
  [auditChangeKindDeleteFolderValue]: {
    title: "Delete folder",
    describe: (row) => `Delete ${row.path} from disk after explicit confirmation.`,
    options: () => ({ confirm_delete: false }),
  },
};

/** @param {string} value */
function knownAuditValue(value) {
  return value !== "" && value !== "n/a";
}

/** @param {AuditInspectionRow} row */
export function availableAuditRowActions(row) {
  return row.available_actions.map((kind) => {
    const definition = auditActions[kind];
    const label = definition.label ? definition.label(row) : definition.title;
    return {
      kind,
      label,
      description: definition.describe(row),
      options: definition.options ? definition.options(row) : {},
    };
  });
}

/** @param {string} kind */
export function isAuditChangeKind(kind) {
  return Object.hasOwn(auditActions, kind);
}

/** @param {string} protocol */
export function hasAuditProtocolTarget(protocol) {
  return protocolTargets.has(protocol);
}

/** @param {string} kind */
export function formatAuditChangeKind(kind) {
  return auditActions[kind].title;
}

/** @param {string} syncStrategy */
export function syncStrategyAllowed(syncStrategy) {
  return syncStrategyOptions.some(({ value }) => value === syncStrategy);
}
