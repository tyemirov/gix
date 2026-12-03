// @ts-check

import { elements, state } from "./shared.js";
import {
  cancelRepositoryTreeReads,
  filterRepositoryTree,
  loadInitialState,
  renderRepositoryTree,
  revalidateRepositoryTree,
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
  inspectAuditRoots,
} from "./audit.js";

let openingWorkspace = false;

export function reportBootstrapFailure(error) {
  elements.auditInspectionStatus.textContent = "Could not open the audit workspace. " + String(error);
  elements.auditInspectionStatus.dataset.state = "failed";
}

export function initializeApp() {
  bindEvents();
  setRepositoryTreeScopeChangeHandler(() => { void inspectAuditRoots(); });
  void openWorkspace();
}

async function openWorkspace() {
  if (openingWorkspace) {
    return;
  }
  openingWorkspace = true;
  elements.auditInspectionStatus.textContent = "Loading repository scope…";
  elements.auditInspectionStatus.dataset.state = "loading";
  try {
    await loadInitialState();
    void inspectAuditRoots();
    await renderRepositoryTree();
  } catch (error) {
    reportBootstrapFailure(error);
  } finally {
    openingWorkspace = false;
  }
}

function revalidateWorkspace() {
  if (!state.repositoryCatalog) {
    void openWorkspace();
    return;
  }
  void inspectAuditRoots(true);
  void revalidateRepositoryTree();
}

function bindEvents() {
  elements.repoFilter.addEventListener("input", filterRepositoryTree);
  elements.auditIncludeAll.addEventListener("change", () => {
    if (state.repositoryCatalog) {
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
    cancelAuditReads();
    cancelRepositoryTreeReads();
  });
  window.addEventListener("pageshow", (event) => {
    if (event.persisted) {
      revalidateWorkspace();
    }
  });
}
