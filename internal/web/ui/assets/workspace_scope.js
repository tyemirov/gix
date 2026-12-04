// @ts-check

import {
  checkedRepositories,
  currentRepositoryLaunchMode,
  operationTargetCheckouts,
  operationTargetFolders,
  parentDirectoryPath,
  repositoryTreePathWithin,
  state,
} from "./shared.js";
import { explorerRootPaths } from "./repo_tree.js";

/** @typedef {"checkout" | "checked" | "folder"} WorkspaceScopeMode */
/** @typedef {{mode: WorkspaceScopeMode, targetKind: "checkouts" | "folders", paths: string[]}} WorkspaceTargets */

/** @type {Readonly<Record<WorkspaceScopeMode, string>>} */
const scopeLabels = Object.freeze({
  checkout: "Selected checkout",
  checked: "Checked repositories",
  folder: "Folder and nested checkouts",
});

/** @returns {WorkspaceScopeMode} */
export function currentWorkspaceScopeMode() {
  if (checkedRepositories().length) {
    return "checked";
  }
  return state.selectedCheckoutPath ? "checkout" : "folder";
}

/** @param {WorkspaceScopeMode} mode @returns {WorkspaceTargets} */
export function workspaceTargets(mode) {
  if (mode === "checkout") {
    return {
      mode,
      targetKind: operationTargetCheckouts,
      paths: state.selectedCheckoutPath ? [state.selectedCheckoutPath] : [],
    };
  }
  if (mode === "checked") {
    return { mode, targetKind: operationTargetCheckouts, paths: checkedRepositories().map(({ path }) => path) };
  }
  return { mode, targetKind: operationTargetFolders, paths: folderTargets() };
}

function folderTargets() {
  const roots = explorerRootPaths();
  const folder = state.selectedFolderPath;
  if (!folder) {
    return roots;
  }
  const allowedRoots = state.repositoryScope?.launch_mode === currentRepositoryLaunchMode
    ? roots.map((root) => parentDirectoryPath(root) || root)
    : roots;
  if (!allowedRoots.some((root) => repositoryTreePathWithin(root, folder))) {
    return allowedRoots.filter((root) => repositoryTreePathWithin(folder, root));
  }
  return [folder];
}

/** @param {HTMLSelectElement} select @param {WorkspaceScopeMode} mode */
export function renderWorkspaceScopeChoices(select, mode) {
  if (!select.options.length) {
    for (const [value, label] of Object.entries(scopeLabels)) {
      select.add(new Option(label, value));
    }
  }
  for (const option of select.options) {
    if (Object.hasOwn(scopeLabels, option.value)) {
      option.disabled = !workspaceTargets(readWorkspaceScopeMode(option.value)).paths.length;
    }
  }
  select.value = mode;
}

/** @param {string} value @returns {WorkspaceScopeMode} */
export function readWorkspaceScopeMode(value) {
  if (value === "checkout" || value === "checked" || value === "folder") {
    return value;
  }
  throw new Error("Invalid workspace scope.");
}
