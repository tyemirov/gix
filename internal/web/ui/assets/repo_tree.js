// @ts-check

import { Wunderbaum } from "./third_party/wunderbaum/wunderbaum.esm.min.js";
import { loadDirectoryListing, loadRepositoryCatalog, loadRepositoryScope } from "./workspace_api.js";

import {
  currentRepositoryLaunchMode,
  elements,
  repositoryTreeIconMap,
  state,
  appendEmptyState,
  checkedRepositories,
  checkoutBranchLabel,
  joinRepositoryTreePath,
  mergeKnownRepositories,
  normalizeRepositoryTreePath,
  parentDirectoryPath,
  relativeRepositoryTreeSegments,
  repositoryTreePathWithin,
  splitRepositoryTreePath,
  workspaceElement,
} from "./shared.js";

const checkMatching = workspaceElement("repo-check-matching", HTMLButtonElement);

/** @type {any | null} */
let repositoryTreeControl = null;
/** @typedef {{children: Map<string, import("./shared.js").FolderDescriptor>, rootRepositoryPresent?: boolean, generation: number}} DirectorySnapshot */
/** @type {Map<string, DirectorySnapshot>} */
const directoryListings = new Map();
const pendingDirectoryLoads = new Map();
const directoryErrors = new Map();
let directoryGeneration = 0;
/** @type {AbortController | null} */
let catalogController = null;
let catalogError = "";
let treeRenderSequence = 0;
let renderedTreeSource = "";
/** @typedef {"checkout" | "folder" | "checked"} RepositoryTreeIntent */
/** @type {(intent: RepositoryTreeIntent) => void} */
let repositoryTreeScopeChangeHandler = () => {};

/** @param {(intent: RepositoryTreeIntent) => void} handler */
export function setRepositoryTreeScopeChangeHandler(handler) {
  repositoryTreeScopeChangeHandler = handler;
}

/** @param {AbortSignal} signal */
export async function loadInitialRepositoryScope(signal) {
  const scope = await loadRepositoryScope(signal);
  if (signal.aborted) {
    return;
  }

  state.repositoryScope = scope;
  const roots = explorerRootPaths();
  state.selectedFolderPath = roots.length === 1 ? roots[0] : "";
  state.activeRepositoryTreeKey = state.selectedFolderPath ? repositoryTreeFolderKey(state.selectedFolderPath) : "";
}

export function loadRepositoryTreeData() {
  return Promise.all([loadRepositoryTreeDirectories(), loadRepositoryTreeCatalog()]);
}

async function loadRepositoryTreeCatalog() {
  if (catalogController) {
    return;
  }
  const controller = new AbortController();
  const startingGeneration = directoryGeneration;
  catalogController = controller;
  catalogError = "";
  renderRepositoryTreeStatus();
  try {
    const repositories = await loadRepositoryCatalog(controller.signal).catch((error) => {
      if (!controller.signal.aborted) {
        catalogError = `Could not load the full repository catalog. ${error.message}`;
      }
      return null;
    });
    if (!controller.signal.aborted && repositories) {
      await reconcileRepositoryCatalog(repositories, startingGeneration, controller.signal);
    }
  } finally {
    if (catalogController === controller) {
      catalogController = null;
      renderRepositoryTreeStatus();
    }
  }
}

/**
 * @param {import("./shared.js").RepositoryDescriptor[]} repositories
 * @param {number} startingGeneration
 * @param {AbortSignal} signal
 */
async function reconcileRepositoryCatalog(repositories, startingGeneration, signal) {
  const listings = directoryListingsForGeneration(startingGeneration);
  const catalogPaths = new Set(repositories.map((repository) => repository.path));
  const scanRoots = explorerRootPaths();
  const withinScanScope = (path) => scanRoots.some((root) => repositoryTreePathWithin(root, path));
  const catalogOmissions = state.repositories
    .map(({ path }) => path)
    .filter((path) => withinScanScope(path) && !catalogPaths.has(path) && !repositoryPresentInListings(path, listings));
  const pending = pendingOmissionEvidence(catalogOmissions);
  const removals = new Set(catalogOmissions.filter((path) => !pending.paths.has(path)));

  for (const [directory, listing] of directoryListings) {
    if (listing.generation < startingGeneration && withinScanScope(directory)) {
      directoryListings.delete(directory);
    }
  }
  pruneKnownRepositories((path) => removals.has(path));
  const freshEvidence = [...listings];
  const catalogUpdates = repositories.filter(({ path }) => !repositoryPresentInListings(path, listings)
    && freshEvidence.every(([directory, listing]) => !repositoryMissingFromListing(path, directory, listing)));
  mergeKnownRepositories(catalogUpdates);
  await renderRepositoryTree();

  if (pending.reads.size) {
    await Promise.all(pending.reads);
    if (!signal.aborted) {
      const refreshedListings = directoryListingsForGeneration(startingGeneration);
      pruneKnownRepositories((path) => pending.paths.has(path) && !repositoryPresentInListings(path, refreshedListings));
      await renderRepositoryTree();
    }
  }
}

/** @param {number} generation */
function directoryListingsForGeneration(generation) {
  return new Map([...directoryListings].filter(([, listing]) => listing.generation === generation));
}

/** @param {string[]} paths */
function pendingOmissionEvidence(paths) {
  // A pending direct listing can confirm a checkout's presence and keep its check.
  const configured = new Set(configuredLaunchRoots());
  const deferred = new Set();
  const reads = new Set();
  for (const path of paths) {
    const directories = [parentDirectoryPath(path)];
    if (configured.has(path)) {
      directories.push(path);
    }
    for (const directory of directories) {
      const pending = pendingDirectoryLoads.get(directory);
      if (pending) {
        deferred.add(path);
        reads.add(pending.promise);
      }
    }
  }
  return { paths: deferred, reads };
}

export async function renderRepositoryTree() {
  if (!(elements.repoTree instanceof HTMLElement)) {
    return;
  }

  elements.repoTree.classList.remove("wb-skeleton", "wb-initializing");
  elements.repoCount.textContent = String(state.repositories.filter(repositoryVisibleInTree).length);
  renderCheckMatching();

  const treeModel = buildRepositoryTreeModel(state.repositories);
  if (treeModel.length === 0) {
    treeRenderSequence += 1;
    elements.repoTree.innerHTML = "";
    repositoryTreeControl = null;
    renderedTreeSource = "";
    appendEmptyState(elements.repoTree, "No repositories match the current filter.");
    return;
  }

  if (!repositoryTreeControl) {
    elements.repoTree.innerHTML = "";
  }

  const expandedKeys = new Set(repositoryTreeExpandedKeys());
  const source = buildRepositoryTreeSource(treeModel, expandedKeys, new Set(state.checkedRepositoryPaths));
  // Checking a row updates the control in place. Only reload when the tree itself changes.
  const treeSource = JSON.stringify(source, (key, value) => key === "selected" ? undefined : value);
  if (treeSource === renderedTreeSource) {
    return;
  }
  const renderSequence = ++treeRenderSequence;
  renderedTreeSource = treeSource;
  repositoryTreeControl = ensureRepositoryTreeControl();
  await repositoryTreeControl.load(source);
  if (renderSequence === treeRenderSequence) {
    filterRepositoryTree();
    await focusActiveRepositoryTreeNode();
  }
}

export function filterRepositoryTree() {
  applyRepositoryTreeFilter(currentRepositoryTreeQuery());
  renderCheckMatching();
}

export function cancelRepositoryTreeReads() {
  catalogController?.abort();
  catalogController = null;
  cancelDirectoryReads();
}

function cancelDirectoryReads() {
  for (const { controller } of pendingDirectoryLoads.values()) {
    controller.abort();
  }
  pendingDirectoryLoads.clear();
}

export function revalidateRepositoryTree() {
  cancelRepositoryTreeReads();
  directoryGeneration += 1;
  directoryErrors.clear();
  return loadRepositoryTreeData();
}

function renderRepositoryTreeStatus() {
  const errors = [...directoryErrors.values()];
  if (catalogError) {
    errors.unshift(catalogError);
  }
  elements.repoTreeStatus.dataset.state = errors.length > 0 ? "failed" : catalogController ? "loading" : "ready";
  elements.repoTreeStatus.textContent = errors.join("\n") || (catalogController ? "Discovering more repositories…" : "");
}

export function configuredLaunchRoots() {
  return (state.repositoryScope?.launch_roots ?? [])
    .map((rootPath) => normalizeRepositoryTreePath(rootPath))
    .filter(Boolean);
}

export function explorerRootPaths() {
  const launchRoots = configuredLaunchRoots();
  if (launchRoots.length > 0) {
    return launchRoots;
  }
  const explorerRoot = workspaceExplorerRoot();
  return explorerRoot ? [explorerRoot] : [];
}

function workspaceExplorerRoot() {
  return normalizeRepositoryTreePath(state.repositoryScope?.explorer_root || state.repositoryScope?.launch_path || "");
}

function ensureRepositoryTreeControl() {
  if (repositoryTreeControl) {
    return repositoryTreeControl;
  }

  repositoryTreeControl = new Wunderbaum({
    element: elements.repoTree,
    source: [],
    selectMode: "multi",
    debugLevel: 0,
    rowHeightPx: matchMedia("(pointer: coarse)").matches ? 44 : 30,
    emptyChildListExpandable: true,
    checkbox: (event) => Boolean(event.node?.data?.checkout_path),
    iconMap: repositoryTreeIconMap,
    filter: {
      autoApply: true,
      autoExpand: true,
      mode: "hide",
      noData: "No repositories match the current filter.",
    },
    select: (event) => {
      const checkoutPath = event.node.data.checkout_path;
      if (checkoutPath) {
        toggleCheckedRepository(checkoutPath, event.flag);
      }
    },
    click: (event) => {
      const node = event.node;
      if (!node || event.info.region === "checkbox") {
        return;
      }
      if (event.info.region === "expander") {
        setRepositoryTreeFolderCollapsed(repositoryTreeNodeFolderPath(node.data), node.isExpanded());
        return;
      }
      activateRepositoryTreeItem(node);
      return false;
    },
    activate: (event) => {
      state.activeRepositoryTreeKey = event.node.key;
    },
    keydown: ({ event, node, tree }) => {
      const target = node ?? tree.getFocusNode() ?? tree.getActiveNode();
      if (target?.data.kind !== "folder") {
        return;
      }
      if (event.key === "Enter") {
        event.preventDefault();
        activateRepositoryTreeItem(target);
        return false;
      }
      if ((event.key === "ArrowRight" && !target.isExpanded())
          || (event.key === "ArrowLeft" && target.isExpanded())) {
        setRepositoryTreeFolderCollapsed(repositoryTreeNodeFolderPath(target.data), target.isExpanded());
      }
    },
    expand: (event) => {
      if (event.flag && event.node.data?.kind === "folder") {
        void ensureDirectoryFoldersLoaded(repositoryTreeNodeFolderPath(event.node.data));
      }
    },
    render: annotateRepositoryTreeNode,
  });

  return repositoryTreeControl;
}

function activateRepositoryTreeItem(node) {
  const wasActive = node.key === state.activeRepositoryTreeKey;
  state.activeRepositoryTreeKey = node.key;
  void node.setActive(true, { noEvents: true });
  const path = repositoryTreeNodeFolderPath(node.data);
  if (node.data.checkout_path) {
    state.selectedCheckoutPath = node.data.checkout_path;
    repositoryTreeScopeChangeHandler("checkout");
    return;
  }

  const expand = !wasActive || !node.isExpanded();
  setRepositoryTreeFolderCollapsed(path, !expand);
  void node.setExpanded(expand);
  void selectFolderPath(path);
}

function repositoryTreeExpandedKeys() {
  if (!repositoryTreeControl) {
    return [];
  }
  const treeState = repositoryTreeControl.getState({ expandedKeys: true, selectedKeys: false });
  if (!Array.isArray(treeState.expandedKeys)) {
    return [];
  }
  return treeState.expandedKeys.slice();
}

function repositoryTreeExpandedFolderPaths() {
  return repositoryTreeExpandedKeys()
    .map((key) => String(key || ""))
    .filter((key) => key.startsWith("folder:"))
    .map((key) => normalizeRepositoryTreePath(key.slice("folder:".length)))
    .filter(Boolean);
}

function applyRepositoryTreeFilter(query) {
  if (!repositoryTreeControl) {
    return;
  }
  if (!query) {
    repositoryTreeControl.clearFilter();
    return;
  }
  repositoryTreeControl.filterNodes((node) => repositoryTreeNodeMatchesQuery(node, query), {
    autoExpand: true,
    mode: "hide",
    noData: "No repositories match the current filter.",
  });
}

function repositoryTreeNodeMatchesQuery(node, query) {
  const searchText = String(node.data?.search_text || "").toLowerCase();
  if (!searchText.includes(query)) {
    return false;
  }
  return "branch";
}

async function focusActiveRepositoryTreeNode() {
  if (!repositoryTreeControl) {
    return;
  }

  const preferredKeys = [];
  if (state.activeRepositoryTreeKey) {
    preferredKeys.push(state.activeRepositoryTreeKey);
  }
  const selectedFolderPath = normalizeRepositoryTreePath(state.selectedFolderPath || "");
  if (selectedFolderPath) {
    preferredKeys.push(repositoryTreeFolderKey(selectedFolderPath));
  }

  for (const preferredKey of preferredKeys) {
    const activeNode = repositoryTreeControl.findKey(preferredKey);
    if (!activeNode) {
      continue;
    }
    state.activeRepositoryTreeKey = preferredKey;
    await activeNode.setActive(true, { noEvents: true });
    return;
  }
}

async function selectFolderPath(folderPath) {
  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  if (!normalizedFolderPath) {
    return;
  }
  const currentRootPaths = repositoryTreeRootPaths();
  if (configuredLaunchRoots().length === 0
    && currentRootPaths.length === 1
    && currentRootPaths[0] === normalizedFolderPath) {
    const parentPath = parentDirectoryPath(normalizedFolderPath);
    if (parentPath) {
      state.repositoryTreeRootPathsOverride = [parentPath];
    }
  }

  state.selectedFolderPath = normalizedFolderPath;
  state.selectedCheckoutPath = "";
  state.activeRepositoryTreeKey = repositoryTreeFolderKey(normalizedFolderPath);

  repositoryTreeScopeChangeHandler("folder");
  await renderRepositoryTree();
  await loadRepositoryTreeDirectories();
}

function buildRepositoryTreeSource(treeModel, expandedKeys, checkedPaths) {
  return treeModel.map((node) => ({
    key: node.key,
    title: node.title,
    expanded: repositoryTreeShouldExpandFolder(node, expandedKeys),
    unselectable: !node.repository,
    selected: checkedPaths.has(node.repository?.path || ""),
    checkbox: Boolean(node.repository),
    configured_root: Boolean(node.configured_root),
    kind: "folder",
    label: node.title,
    path: node.path,
    absolute_path: node.absolute_path || "",
    checkout_path: node.repository?.path || "",
    current_branch: node.repository?.current_branch,
    repository_dirty: node.repository?.dirty,
    repository_error: node.repository?.error,
    search_text: node.search_text,
    children: buildRepositoryTreeSource(node.children, expandedKeys, checkedPaths),
  }));
}

function buildRepositoryTreeModel(repositories) {
  return buildFolderExplorerTreeModel(repositories, repositoryTreeRootPaths());
}

function defaultRepositoryTreeRootPaths() {
  const launchRoots = configuredLaunchRoots();
  if (launchRoots.length > 1) {
    return launchRoots;
  }

  if (launchRoots.length === 1) {
    const parentRootPath = parentDirectoryPath(launchRoots[0]);
    return parentRootPath ? [parentRootPath] : launchRoots;
  }

  const explorerRoot = workspaceExplorerRoot();
  if (explorerRoot && state.repositoryScope?.launch_mode === currentRepositoryLaunchMode) {
    return [parentDirectoryPath(explorerRoot) || explorerRoot];
  }

  return explorerRoot ? [explorerRoot] : [];
}

function repositoryTreeRootPaths() {
  const overridePaths = (Array.isArray(state.repositoryTreeRootPathsOverride) ? state.repositoryTreeRootPathsOverride : [])
    .map((rootPath) => normalizeRepositoryTreePath(rootPath))
    .filter(Boolean);
  if (overridePaths.length > 0) {
    return overridePaths;
  }
  return defaultRepositoryTreeRootPaths();
}

function buildFolderExplorerTreeModel(repositories, rootPaths) {
  const normalizedRootPaths = rootPaths
    .map((rootPath) => normalizeRepositoryTreePath(rootPath))
    .filter(Boolean);
  if (normalizedRootPaths.length === 0) {
    return [];
  }

  const nodeIndex = new Map();
  const treeModel = [];
  const scopeRoots = explorerRootPaths();

  normalizedRootPaths.forEach((rootPath) => {
    const rootNode = ensureFolderExplorerRootNode(treeModel, nodeIndex, rootPath);
    populateLoadedFolderExplorerChildren(rootNode, nodeIndex);
    if (scopeRoots.length === 1 && parentDirectoryPath(scopeRoots[0]) === rootPath && !nodeIndex.has(scopeRoots[0])) {
      const launchRootNode = ensureFolderExplorerChildNode(rootNode, nodeIndex, scopeRoots[0]);
      populateLoadedFolderExplorerChildren(launchRootNode, nodeIndex);
    }
  });

  repositories.forEach((repository) => {
    if (!repositoryVisibleInTree(repository)) {
      return;
    }

    const repositoryPath = normalizeRepositoryTreePath(repository.path);
    const rootPath = configuredLaunchRootForRepository(repositoryPath, normalizedRootPaths);
    if (!rootPath) {
      return;
    }
    appendFolderExplorerRepository(treeModel, nodeIndex, rootPath, repository);
  });

  sortRepositoryTreeNodes(treeModel);
  return treeModel;
}

function populateLoadedFolderExplorerChildren(parentNode, nodeIndex) {
  directoryFoldersForPath(parentNode.absolute_path || parentNode.path).forEach((folder) => {
    if (!repositoryTreePathRelevantToConfiguredRoots(folder.path)) {
      return;
    }
    const childNode = ensureFolderExplorerChildNode(parentNode, nodeIndex, folder.path);
    populateLoadedFolderExplorerChildren(childNode, nodeIndex);
  });
}

function ensureFolderExplorerRootNode(treeModel, nodeIndex, rootPath) {
  let rootNode = nodeIndex.get(rootPath);
  if (rootNode) {
    return rootNode;
  }

  rootNode = newFolderExplorerNode(rootPath);
  rootNode.configured_root = configuredLaunchRoots().includes(rootPath);
  nodeIndex.set(rootPath, rootNode);
  treeModel.push(rootNode);
  return rootNode;
}

function newFolderExplorerNode(folderPath) {
  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  const folderLabel = configuredLaunchRootLabel(normalizedFolderPath);
  return {
    key: repositoryTreeFolderKey(normalizedFolderPath),
    title: folderLabel,
    path: normalizedFolderPath,
    absolute_path: normalizedFolderPath,
    kind: "folder",
    search_text: `${folderLabel} ${normalizedFolderPath}`.toLowerCase(),
    children: [],
  };
}

function appendFolderExplorerRepository(treeModel, nodeIndex, rootPath, repository) {
  const normalizedRootPath = normalizeRepositoryTreePath(rootPath);
  const repositoryPath = normalizeRepositoryTreePath(repository.path);
  if (!normalizedRootPath || !repositoryPath) {
    return;
  }

  let currentNode = ensureFolderExplorerRootNode(treeModel, nodeIndex, normalizedRootPath);
  if (repositoryPath === normalizedRootPath) {
    attachRepositoryTreeMetadata(currentNode, repository);
    return;
  }

  const relativeSegments = relativeRepositoryTreeSegments(normalizedRootPath, repositoryPath);
  let currentPath = normalizedRootPath;
  relativeSegments.forEach((segment) => {
    currentPath = joinRepositoryTreePath(currentPath, segment);
    currentNode = ensureFolderExplorerChildNode(currentNode, nodeIndex, currentPath);
  });

  attachRepositoryTreeMetadata(currentNode, repository);
}

function ensureFolderExplorerChildNode(parentNode, nodeIndex, folderPath) {
  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  let childNode = nodeIndex.get(normalizedFolderPath);
  if (childNode) {
    return childNode;
  }

  childNode = newFolderExplorerNode(normalizedFolderPath);
  nodeIndex.set(normalizedFolderPath, childNode);
  parentNode.children.push(childNode);
  return childNode;
}

function attachRepositoryTreeMetadata(node, repository) {
  node.repository = repository;
  node.search_text = `${node.title} ${repositorySearchText(repository)}`;
}

function collapsedRepositoryTreeFolderPaths() {
  return new Set((state.collapsedFolderPaths || [])
    .map((folderPath) => normalizeRepositoryTreePath(folderPath))
    .filter(Boolean));
}

function setRepositoryTreeFolderCollapsed(folderPath, collapsed) {
  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  if (!normalizedFolderPath) {
    return;
  }

  if (collapsed) {
    if (collapsedRepositoryTreeFolderPaths().has(normalizedFolderPath)) {
      return;
    }
    state.collapsedFolderPaths = state.collapsedFolderPaths.concat([normalizedFolderPath]);
    return;
  }

  state.collapsedFolderPaths = state.collapsedFolderPaths.filter((path) => normalizeRepositoryTreePath(path) !== normalizedFolderPath);
}

function configuredLaunchRootForRepository(repositoryPath, launchRoots) {
  const matchingRoots = launchRoots.filter((launchRoot) => repositoryTreePathWithin(launchRoot, repositoryPath));
  matchingRoots.sort((left, right) => right.length - left.length);
  return matchingRoots[0] || "";
}

function configuredLaunchRootLabel(launchRoot) {
  const rootSegments = splitRepositoryTreePath(launchRoot);
  if (rootSegments.length > 0) {
    return rootSegments[rootSegments.length - 1];
  }
  return launchRoot || ".";
}

function repositoryVisibleInTree(repository) {
  return Boolean(repository) && repositoryTreePathRelevantToConfiguredRoots(repository.path);
}

function repositoryTreePathRelevantToConfiguredRoots(folderPath) {
  const launchRoots = configuredLaunchRoots();
  if (launchRoots.length === 0) {
    return true;
  }

  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  if (!normalizedFolderPath) {
    return false;
  }

  return launchRoots.some((launchRoot) => (
    repositoryTreePathWithin(normalizedFolderPath, launchRoot)
    || repositoryTreePathWithin(launchRoot, normalizedFolderPath)
  ));
}

function sortRepositoryTreeNodes(nodes) {
  nodes.sort((left, right) => left.title.localeCompare(right.title, undefined, { numeric: true, sensitivity: "base" }));
  nodes.forEach((node) => {
    if (node.children.length > 0) {
      sortRepositoryTreeNodes(node.children);
    }
  });
}

function repositoryTreeFolderKey(folderPath) {
  return `folder:${normalizeRepositoryTreePath(folderPath)}`;
}

function repositorySearchText(repository) {
  return [repository.name, repository.path, repository.current_branch || "", repository.default_branch || ""]
    .join(" ")
    .toLowerCase();
}

function repositoryTreeShouldExpandFolder(node, expandedKeys) {
  const folderPath = normalizeRepositoryTreePath(node.absolute_path || node.path);
  if (folderPath && collapsedRepositoryTreeFolderPaths().has(folderPath)) {
    return false;
  }
  if (expandedKeys.has(node.key)) {
    return true;
  }
  if (!folderPath) {
    return false;
  }
  if (repositoryTreeRootPaths().includes(folderPath) || configuredLaunchRoots().includes(folderPath)) {
    return true;
  }
  const selectedFolderPath = normalizeRepositoryTreePath(state.selectedFolderPath || "");
  return Boolean(selectedFolderPath && repositoryTreePathWithin(folderPath, selectedFolderPath));
}

function annotateRepositoryTreeNode(event) {
  const nodeElement = event.nodeElem;
  const rowElement = nodeElement.closest(".wb-row");
  const titleElement = nodeElement.querySelector(".wb-title");
  const checkboxElement = nodeElement.querySelector(".wb-checkbox");
  const expanderElement = nodeElement.querySelector(".wb-expander");
  const iconElement = nodeElement.querySelector(".wb-icon");
  const label = String(event.node.data?.label || event.node.title || "");
  const data = event.node.data;
  const kind = String(data.kind || "");
  const isCheckout = Boolean(data.checkout_path);
  const absolutePath = String(event.node.data?.absolute_path || "");
  let checkboxSpacer = nodeElement.querySelector(".repo-tree-checkbox-spacer");

  if (rowElement instanceof HTMLElement) {
    rowElement.dataset.repoTreeKind = kind;
    rowElement.dataset.repoTreeKey = String(event.node.key || "");
    rowElement.dataset.repoTreeCheckout = String(isCheckout);
    if (absolutePath) {
      rowElement.dataset.repoTreeAbsolutePath = absolutePath;
    } else {
      delete rowElement.dataset.repoTreeAbsolutePath;
    }
    setCheckoutRowCurrent(rowElement);
  }
  if (titleElement instanceof HTMLElement && label) {
    titleElement.dataset.repoTreeNode = label;
    if (absolutePath) {
      titleElement.dataset.repoTreeAbsolutePath = absolutePath;
    } else {
      delete titleElement.dataset.repoTreeAbsolutePath;
    }
  }
  if (checkboxElement instanceof HTMLElement && label && isCheckout) {
    checkboxElement.dataset.repoTreeCheckbox = label;
    checkboxElement.setAttribute("role", "checkbox");
    checkboxElement.setAttribute("aria-label", `Include ${label} in checked repositories`);
    checkboxElement.setAttribute("aria-checked", String(event.node.isSelected()));
  }
  renderRepositoryTreeRowDetails(nodeElement, isCheckout ? data : null);
  if (expanderElement instanceof HTMLElement && label && kind === "folder") {
    expanderElement.dataset.repoTreeExpander = label;
    expanderElement.setAttribute("aria-label", `Toggle ${label} folder`);
  }
  if (kind === "folder") {
    if (checkboxElement instanceof HTMLElement && checkboxSpacer instanceof HTMLElement) {
      checkboxSpacer.remove();
      checkboxSpacer = null;
    } else if (!(checkboxElement instanceof HTMLElement) && !(checkboxSpacer instanceof HTMLElement) && iconElement instanceof HTMLElement) {
      checkboxSpacer = document.createElement("span");
      checkboxSpacer.className = "repo-tree-checkbox-spacer";
      checkboxSpacer.setAttribute("aria-hidden", "true");
      iconElement.parentNode?.insertBefore(checkboxSpacer, iconElement);
    }
  } else if (checkboxSpacer instanceof HTMLElement) {
    checkboxSpacer.remove();
  }
}

export function renderSelectedCheckoutInTree() {
  for (const item of elements.repoTree.querySelectorAll(".wb-row[data-repo-tree-absolute-path]")) {
    setCheckoutRowCurrent(item);
  }
}

/** @param {HTMLElement} row */
function setCheckoutRowCurrent(row) {
  if (state.selectedCheckoutPath && row.dataset.repoTreeAbsolutePath === state.selectedCheckoutPath) {
    row.setAttribute("aria-current", "true");
  } else {
    row.removeAttribute("aria-current");
  }
}

function renderRepositoryTreeRowDetails(nodeElement, data) {
  let details = nodeElement.querySelector(".repo-tree-meta");
  if (!data) {
    details?.remove();
    return;
  }
  if (!details) {
    details = document.createElement("span");
    details.className = "repo-tree-meta";
    nodeElement.append(details);
  }
  const branch = document.createElement("code");
  branch.className = "repo-row-branch";
  branch.textContent = checkoutBranchLabel(data.current_branch ?? "");
  branch.title = branch.textContent;
  const status = document.createElement("span");
  status.className = "pill";
  status.dataset.treeStatus = data.repository_error ? "error" : data.repository_dirty ? "dirty" : "clean";
  status.textContent = data.repository_error ? "Unavailable" : data.repository_dirty ? "Changes" : "Clean";
  details.replaceChildren(branch, status);
}

export function clearCheckedRepositories() {
  setRepositoryTreeChecks(checkedRepositories(), false);
}

export function checkMatchingRepositories() {
  setRepositoryTreeChecks(matchingRepositories(), true);
}

/** @param {import("./shared.js").RepositoryDescriptor[]} repositories @param {boolean} checked */
function setRepositoryTreeChecks(repositories, checked) {
  const paths = new Set(state.checkedRepositoryPaths);
  for (const { path } of repositories) {
    if (checked) {
      paths.add(path);
    } else {
      paths.delete(path);
    }
  }
  state.checkedRepositoryPaths = Array.from(paths);
  repositoryTreeControl?.runWithDeferredUpdate(() => {
    for (const { path } of repositories) {
      repositoryTreeControl.findKey(repositoryTreeFolderKey(path))?.setSelected(checked, { noEvents: true });
    }
  });
  renderCheckMatching();
  repositoryTreeScopeChangeHandler("checked");
}

function matchingRepositories() {
  const query = currentRepositoryTreeQuery();
  return query ? state.repositories.filter((repository) => (
    repositoryVisibleInTree(repository) && repositorySearchText(repository).includes(query)
  )) : [];
}

function renderCheckMatching() {
  const matches = matchingRepositories();
  const checked = new Set(state.checkedRepositoryPaths);
  checkMatching.hidden = !matches.length;
  checkMatching.disabled = matches.every(({ path }) => checked.has(path));
}

function toggleCheckedRepository(path, checked) {
  const paths = new Set(state.checkedRepositoryPaths);
  if (checked) {
    paths.add(path);
  } else {
    paths.delete(path);
  }
  state.checkedRepositoryPaths = Array.from(paths);

  renderCheckMatching();
  repositoryTreeScopeChangeHandler("checked");
}

function repositoryTreeNodeFolderPath(nodeData) {
  return normalizeRepositoryTreePath(String(nodeData?.absolute_path || nodeData?.path || ""));
}

async function loadRepositoryTreeDirectories() {
  const rootPaths = repositoryTreeRootPaths();
  if (rootPaths.length === 0) {
    return;
  }

  const pathsToLoad = new Set([...rootPaths, ...configuredLaunchRoots()]);
  const selectedFolderPath = normalizeRepositoryTreePath(state.selectedFolderPath || "");
  if (selectedFolderPath) {
    rootPaths.forEach((rootPath) => {
      collectDirectoryPathChain(rootPath, selectedFolderPath).forEach((path) => {
        pathsToLoad.add(path);
      });
    });
  }

  repositoryTreeExpandedFolderPaths().forEach((folderPath) => {
    rootPaths.forEach((rootPath) => {
      collectDirectoryPathChain(rootPath, folderPath).forEach((path) => {
        pathsToLoad.add(path);
      });
    });
  });

  await Promise.all(Array.from(pathsToLoad, (path) => ensureDirectoryFoldersLoaded(path)));
}

async function ensureDirectoryFoldersLoaded(folderPath) {
  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  if (!normalizedFolderPath) {
    return;
  }
  const launchRoots = configuredLaunchRoots();
  if (launchRoots.length > 0 && !launchRoots.some((root) => repositoryTreePathWithin(root, normalizedFolderPath))) {
    return;
  }

  if (directoryListings.get(normalizedFolderPath)?.generation === directoryGeneration) {
    return;
  }

  const pendingLoad = pendingDirectoryLoads.get(normalizedFolderPath);
  if (pendingLoad) {
    await pendingLoad.promise;
    return;
  }

  const controller = new AbortController();
  const promise = (async () => {
    try {
      const { folders, repository: listedRepository } = await loadDirectoryListing(normalizedFolderPath, controller.signal);
      if (controller.signal.aborted) {
        return;
      }

      const refreshListedRepository = launchRoots.includes(normalizedFolderPath);
      const listedRepositories = folders.flatMap((folder) => folder.repository ? [folder.repository] : []);
      if (refreshListedRepository && listedRepository) {
        listedRepositories.push(listedRepository);
      }
      const snapshot = {
        children: new Map(folders.map((folder) => [folder.path, folder])),
        rootRepositoryPresent: refreshListedRepository ? Boolean(listedRepository) : undefined,
        generation: directoryGeneration,
      };
      directoryListings.set(normalizedFolderPath, snapshot);
      pruneKnownRepositories((path) => repositoryMissingFromListing(path, normalizedFolderPath, snapshot));
      mergeKnownRepositories(listedRepositories);
      directoryErrors.delete(normalizedFolderPath);
    } catch (error) {
      if (!controller.signal.aborted) {
        directoryErrors.set(normalizedFolderPath, `Could not browse ${normalizedFolderPath}. ${error.message}`);
      }
      return;
    } finally {
      if (pendingDirectoryLoads.get(normalizedFolderPath)?.controller === controller) {
        pendingDirectoryLoads.delete(normalizedFolderPath);
      }
      renderRepositoryTreeStatus();
    }
    await renderRepositoryTree();
  })();

  pendingDirectoryLoads.set(normalizedFolderPath, { controller, promise });
  await promise;
}

/** @param {(path: string) => boolean} shouldRemove */
function pruneKnownRepositories(shouldRemove) {
  const removedPaths = new Set(state.repositories.filter(({ path }) => shouldRemove(path)).map(({ path }) => path));
  if (!removedPaths.size) {
    return;
  }
  state.repositories = state.repositories.filter(({ path }) => !removedPaths.has(path));
  state.checkedRepositoryPaths = state.checkedRepositoryPaths.filter((path) => !removedPaths.has(path));
  repositoryTreeScopeChangeHandler("checked");
}

/** @param {string} path @param {Map<string, DirectorySnapshot>} listings */
function repositoryPresentInListings(path, listings) {
  return listings.get(path)?.rootRepositoryPresent === true
    || Boolean(listings.get(parentDirectoryPath(path))?.children.get(path)?.repository);
}

/** @param {string} repositoryPath @param {string} directoryPath @param {DirectorySnapshot} listing */
function repositoryMissingFromListing(repositoryPath, directoryPath, listing) {
  if (state.repositoryScope?.external_git_metadata && repositoryPath === workspaceExplorerRoot()) {
    return false;
  }
  if (repositoryPath === directoryPath) {
    return listing.rootRepositoryPresent === false;
  }
  const segments = relativeRepositoryTreeSegments(directoryPath, repositoryPath);
  if (segments.length === 0) {
    return false;
  }
  const child = listing.children.get(joinRepositoryTreePath(directoryPath, segments[0]));
  return !child || (segments.length === 1 && !child.repository);
}

function collectDirectoryPathChain(basePath, targetPath) {
  const normalizedBasePath = normalizeRepositoryTreePath(basePath);
  const normalizedTargetPath = normalizeRepositoryTreePath(targetPath);
  if (!normalizedBasePath || !normalizedTargetPath || !repositoryTreePathWithin(normalizedBasePath, normalizedTargetPath)) {
    return [];
  }

  const chain = [normalizedBasePath];
  if (normalizedBasePath === normalizedTargetPath) {
    return chain;
  }

  const relativeSegments = relativeRepositoryTreeSegments(normalizedBasePath, normalizedTargetPath);
  let currentPath = normalizedBasePath;
  relativeSegments.forEach((segment) => {
    currentPath = joinRepositoryTreePath(currentPath, segment);
    chain.push(currentPath);
  });

  return chain;
}

function directoryFoldersForPath(folderPath) {
  const normalizedFolderPath = normalizeRepositoryTreePath(folderPath);
  if (!normalizedFolderPath) {
    return [];
  }
  return [...(directoryListings.get(normalizedFolderPath)?.children.values() ?? [])];
}

function currentRepositoryTreeQuery() {
  return (elements.repoFilter?.value || "").trim().toLowerCase();
}
