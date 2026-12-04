// @ts-check

import { checkedRepositories, elements, state, workspaceElement } from "./shared.js";
import {
  cancelRepositoryTreeReads,
  checkMatchingRepositories,
  clearCheckedRepositories,
  explorerRootPaths,
  filterRepositoryTree,
  loadInitialRepositoryScope,
  loadRepositoryTreeCatalog,
  loadRepositoryTreeDirectories,
  renderRepositoryTree,
  revalidateRepositoryTree,
  renderSelectedCheckoutInTree,
  setRepositoryTreeScopeChangeHandler,
} from "./repo_tree.js";
import {
  applyAuditQueue,
  cancelAuditReads,
  clearAuditQueue,
  handleAuditQueueListChange,
  handleAuditQueueListClick,
  handleAuditResultsClick,
  handleAuditResultsHeadChange,
  handleAuditScopeModeChange,
  inspectAuditRoots,
  selectAuditScope,
} from "./audit.js";
import { cancelCheckoutRead, loadCheckout } from "./checkout.js";
import {
  cancelOperationReads,
  chooseOperationScope,
  ensureOperationCatalog,
  initializeOperationPlanner,
  operationResumeLabel,
  renderPlanner,
} from "./operation_planner.js";
import { currentWorkspaceScopeMode, workspaceTargets } from "./workspace_scope.js";

/** @typedef {"repositories" | "checkout" | "planner" | "audit"} WorkspaceView */
/** @typedef {import("./workspace_scope.js").WorkspaceScopeMode} WorkspaceScopeMode */

const layout = workspaceElement("workspace-layout", HTMLElement);
const content = workspaceElement("workspace-main", HTMLDivElement);
const locationText = workspaceElement("workspace-location", HTMLParagraphElement);
const repositoriesEntry = workspaceElement("repositories-enter", HTMLButtonElement);
const auditEntry = workspaceElement("audit-enter", HTMLButtonElement);
const folderOperations = workspaceElement("folder-operations", HTMLButtonElement);
const checkoutOperations = workspaceElement("checkout-operations", HTMLButtonElement);
const checkedOperations = workspaceElement("checked-operations", HTMLButtonElement);
const resumeOperation = workspaceElement("operation-resume", HTMLButtonElement);
const checkedBar = workspaceElement("checked-bar", HTMLElement);
const checkedCount = workspaceElement("checked-count", HTMLOutputElement);
const clearChecks = workspaceElement("clear-checked", HTMLButtonElement);
const checkMatching = workspaceElement("repo-check-matching", HTMLButtonElement);
const repoHeading = workspaceElement("repo-heading", HTMLHeadingElement);
const checkoutPanel = workspaceElement("checkout-panel", HTMLElement);
const plannerPanel = workspaceElement("operation-panel", HTMLElement);
const auditHeading = workspaceElement("audit-heading", HTMLHeadingElement);
const checkoutHeading = workspaceElement("checkout-heading", HTMLHeadingElement);
const plannerHeading = workspaceElement("operation-heading", HTMLHeadingElement);

/** @type {WorkspaceView} */
let view = "repositories";

/** @type {AbortController | null} */
let workspaceOpenController = null;

export function reportBootstrapFailure(error) {
  elements.repoTreeStatus.textContent = "Could not open the repository workspace. " + String(error);
  elements.repoTreeStatus.dataset.state = "failed";
}

export function initializeApp() {
  bindEvents();
  initializeOperationPlanner({
    openAudit: openAuditView,
    resultsChanged: renderOperationEntry,
    repositoriesChanged: () => {
      void revalidateRepositoryTree();
      revalidateActiveView();
    },
  });
  setRepositoryTreeScopeChangeHandler((intent) => {
    if (intent === "checkout") {
      showView("checkout");
      void loadCheckout(state.selectedCheckoutPath);
    } else if (intent === "folder" && view === "checkout") {
      showView("repositories");
    } else {
      renderWorkspaceScope();
    }
  });
  void openWorkspace();
}

async function openWorkspace() {
  if (workspaceOpenController) {
    return;
  }
  const controller = new AbortController();
  workspaceOpenController = controller;
  elements.repoTreeStatus.textContent = "Loading repository scope…";
  elements.repoTreeStatus.dataset.state = "loading";
  try {
    await loadInitialRepositoryScope(controller.signal);
    if (controller.signal.aborted) {
      return;
    }
    renderWorkspaceScope();
    await renderRepositoryTree();
    if (controller.signal.aborted) {
      return;
    }
    void loadRepositoryTreeDirectories();
    void loadRepositoryTreeCatalog();
  } catch (error) {
    if (!controller.signal.aborted) {
      reportBootstrapFailure(error);
    }
  } finally {
    if (workspaceOpenController === controller) {
      workspaceOpenController = null;
    }
  }
}

function revalidateWorkspace() {
  if (!state.repositoryScope) {
    void openWorkspace();
    return;
  }
  void revalidateRepositoryTree();
  void loadRepositoryTreeCatalog();
  revalidateActiveView();
}

function revalidateActiveView() {
  if (view === "checkout") {
    void loadCheckout(state.selectedCheckoutPath);
  } else if (view === "planner") {
    void ensureOperationCatalog();
  } else if (view === "audit") {
    void inspectAuditRoots(true);
  }
}

/** @param {WorkspaceView} nextView */
function showView(nextView) {
  if (view === "audit" && nextView !== "audit") {
    cancelAuditReads();
  }
  if (view === "checkout" && nextView !== "checkout") {
    cancelCheckoutRead();
  }
  if (view === "planner" && nextView !== "planner") {
    cancelOperationReads();
  }
  view = nextView;
  layout.dataset.view = nextView;
  content.hidden = nextView === "repositories";
  checkoutPanel.hidden = nextView !== "checkout";
  plannerPanel.hidden = nextView !== "planner";
  elements.auditWorkspace.hidden = nextView !== "audit";
  repositoriesEntry.hidden = nextView === "repositories";
  renderWorkspaceScope(nextView === "audit");
}

function renderWorkspaceScope(forceAudit = false) {
  renderSelectedCheckoutInTree();
  const folder = workspaceTargets("folder");
  locationText.textContent = state.selectedFolderPath || explorerRootPaths().join(" · ");
  const checked = checkedRepositories().length;
  if (checkedBar.hidden !== !checked) {
    checkedBar.hidden = !checked;
  }
  if (checkedCount.value !== `${checked} checked`) {
    checkedCount.value = `${checked} checked`;
  }
  folderOperations.disabled = !folder.paths.length;
  folderOperations.title = folder.paths.join("\n");
  auditEntry.disabled = !state.repositoryScope || view === "audit";
  if (view === "planner") {
    renderPlanner();
  }
  renderOperationEntry();
  void inspectAuditRoots(forceAudit);
}

function renderOperationEntry() {
  const label = operationResumeLabel();
  resumeOperation.hidden = view === "planner" || !label;
  resumeOperation.textContent = label;
}

/** @param {WorkspaceScopeMode} mode */
function openAuditView(mode) {
  selectAuditScope(mode);
  showView("audit");
  auditHeading.focus();
}

/** @param {WorkspaceScopeMode} mode */
function openOperationsView(mode) {
  chooseOperationScope(mode);
  showView("planner");
  plannerHeading.focus();
  void ensureOperationCatalog();
}

function showRepositories() {
  if (view !== "checkout" && state.selectedCheckoutPath) {
    showView("checkout");
    void loadCheckout(state.selectedCheckoutPath);
    checkoutHeading.focus();
    return;
  }
  state.selectedCheckoutPath = "";
  showView("repositories");
  repoHeading.focus();
}

function bindEvents() {
  repositoriesEntry.addEventListener("click", showRepositories);
  auditEntry.addEventListener("click", () => openAuditView(currentWorkspaceScopeMode()));
  folderOperations.addEventListener("click", () => openOperationsView("folder"));
  checkoutOperations.addEventListener("click", () => openOperationsView("checkout"));
  checkedOperations.addEventListener("click", () => openOperationsView("checked"));
  clearChecks.addEventListener("click", () => {
    clearCheckedRepositories();
    repoHeading.focus();
  });
  checkMatching.addEventListener("click", () => {
    checkMatchingRepositories();
    elements.repoFilter.focus();
  });
  resumeOperation.addEventListener("click", () => {
    showView("planner");
    plannerHeading.focus();
    void ensureOperationCatalog();
  });
  elements.repoFilter.addEventListener("input", filterRepositoryTree);
  elements.auditScopeMode.addEventListener("change", handleAuditScopeModeChange);
  elements.auditIncludeAll.addEventListener("change", () => {
    if (state.repositoryScope) {
      void inspectAuditRoots();
    }
  });
  elements.auditResultsHead.addEventListener("change", handleAuditResultsHeadChange);
  elements.auditResultsBody.addEventListener("click", handleAuditResultsClick);
  elements.auditQueueList.addEventListener("click", handleAuditQueueListClick);
  elements.auditQueueList.addEventListener("change", handleAuditQueueListChange);
  elements.auditQueueClear.addEventListener("click", clearAuditQueue);
  elements.auditQueueApply.addEventListener("click", () => { void applyAuditQueue(); });

  window.addEventListener("online", revalidateWorkspace);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") {
      revalidateWorkspace();
    }
  });
  window.addEventListener("pagehide", () => {
    workspaceOpenController?.abort();
    workspaceOpenController = null;
    cancelAuditReads();
    cancelCheckoutRead();
    cancelOperationReads();
    cancelRepositoryTreeReads();
  });
  window.addEventListener("pageshow", (event) => {
    if (event.persisted) {
      revalidateWorkspace();
    }
  });
}
