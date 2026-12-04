// @ts-check

import {
  auditChangeStatusSkippedValue,
  auditChangeStatusSucceededValue,
  operationPlanBlocked,
  operationPlanReady,
  operationPlanSkipped,
  operationTargetCheckouts,
  workspaceElement,
} from "./shared.js";
import {
  applyOperationPlan,
  createOperationPlan,
  loadOperationTypes,
  randomWorkspaceID,
  WorkspaceRequestError,
} from "./workspace_api.js";
import { readWorkspaceScopeMode, renderWorkspaceScopeChoices, workspaceTargets } from "./workspace_scope.js";

/**
 * @typedef {import("./workspace_scope.js").WorkspaceScopeMode} WorkspaceScopeMode
 * @typedef {import("./workspace_api.js").OperationType} OperationType
 * @typedef {import("./workspace_api.js").OperationPlan} OperationPlan
 * @typedef {import("./workspace_api.js").OperationPlanRequest} OperationPlanRequest
 * @typedef {import("./workspace_api.js").OperationResult} OperationResult
 * @typedef {{request: OperationPlanRequest, plan: OperationPlan}} Review
 * @typedef {{review: Review, key: string}} Submission
 * @typedef {(
 *   {phase: "idle"}
 *   | {phase: "planning", request: OperationPlanRequest, controller: AbortController}
 *   | {phase: "rejected", message: string}
 *   | {phase: "review", review: Review}
 *   | {phase: "applying", submission: Submission}
 *   | {phase: "unconfirmed" | "recovery", submission: Submission, message: string}
 *   | {phase: "completed", review: Review, outcome: OperationResult}
 * )} PlannerState
 */

const auditKind = "audit";
const reviewedTargetsValue = "reviewed";
const failedStatus = "failed";
const canceledStatus = "canceled";
const panel = workspaceElement("operation-panel", HTMLElement);
const form = workspaceElement("operation-form", HTMLFormElement);
const operation = workspaceElement("workspace-operation", HTMLSelectElement);
const scope = workspaceElement("operation-scope-mode", HTMLSelectElement);
const parameters = workspaceElement("operation-parameters", HTMLLabelElement);
const transition = workspaceElement("operation-transition", HTMLSelectElement);
const scopePaths = workspaceElement("operation-scope", HTMLUListElement);
const preview = workspaceElement("operation-preview", HTMLButtonElement);
const status = workspaceElement("operation-status", HTMLParagraphElement);
const reviewPanel = workspaceElement("operation-review", HTMLElement);
const reviewHeading = workspaceElement("operation-review-heading", HTMLHeadingElement);
const summary = workspaceElement("operation-summary", HTMLSpanElement);
const targets = workspaceElement("operation-targets", HTMLUListElement);
const apply = workspaceElement("operation-apply", HTMLButtonElement);
const retry = workspaceElement("operation-retry-failed", HTMLButtonElement);

/** @type {OperationType[] | null} */
let types = null;
/** @type {AbortController | null} */
let catalogRead = null;
let catalogError = "";
/** @type {WorkspaceScopeMode} */
let scopeMode = "folder";
/** @type {{paths: string[], label: string} | null} */
let reviewedTargets = null;
let kind = auditKind;
let direction = "";
/** @type {PlannerState} */
let workflow = { phase: "idle" };
/** @type {{openAudit: (mode: WorkspaceScopeMode) => void, resultsChanged: () => void, repositoriesChanged: () => void} | null} */
let handlers = null;

/** @param {NonNullable<typeof handlers>} eventHandlers */
export function initializeOperationPlanner(eventHandlers) {
  handlers = eventHandlers;
  operation.addEventListener("change", () => {
    kind = operation.value;
    direction = "";
    if (kind === auditKind) {
      reviewedTargets = null;
    }
    workflow = { phase: "idle" };
    renderPlanner();
  });
  scope.addEventListener("change", () => {
    scopeMode = readWorkspaceScopeMode(scope.value);
    reviewedTargets = null;
    workflow = { phase: "idle" };
    renderPlanner();
  });
  transition.addEventListener("change", () => {
    direction = transition.value;
    workflow = { phase: "idle" };
    renderPlanner();
  });
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    if (preview.disabled) {
      return;
    }
    if (kind === auditKind) {
      handlers.openAudit(scopeMode);
      return;
    }
    const selected = operationType().protocol_transitions.find(({ from, to }) => transitionValue(from, to) === direction);
    const { paths, targetKind } = draftTargets();
    void previewPlan({
      kind, paths, target_kind: targetKind, source_protocol: selected.from, target_protocol: selected.to,
    });
  });
  apply.addEventListener("click", () => { void submitReview(); });
  retry.addEventListener("click", previewUnfinishedTargets);
}

/** @param {WorkspaceScopeMode} mode */
export function chooseOperationScope(mode) {
  if (workflow.phase !== "applying" && workflow.phase !== "unconfirmed" && workflow.phase !== "recovery") {
    if (workflow.phase === "planning") {
      workflow.controller.abort();
    }
    scopeMode = mode;
    reviewedTargets = null;
    workflow = { phase: "idle" };
  }
  renderPlanner();
}

export function operationResumeLabel() {
  switch (workflow.phase) {
    case "review": return "Operation preview";
    case "applying": return "Operation in progress";
    case "unconfirmed": return "Unconfirmed operation";
    case "recovery": return "Recover operation";
    case "completed": return "Operation results";
    default: return "";
  }
}

export async function ensureOperationCatalog() {
  if (types !== null || catalogRead) {
    return;
  }
  const controller = new AbortController();
  catalogRead = controller;
  catalogError = "";
  renderPlanner();
  try {
    const catalog = await loadOperationTypes(controller.signal);
    if (controller.signal.aborted) {
      return;
    }
    types = catalog;
    const groups = new Map();
    for (const item of catalog) {
      let group = groups.get(item.group);
      if (!group) {
        group = document.createElement("optgroup");
        group.label = item.group;
        groups.set(item.group, group);
        operation.add(group);
      }
      group.append(new Option(item.label, item.kind));
    }
  } catch (error) {
    if (!controller.signal.aborted) {
      catalogError = `Could not load repository operations. ${error.message}`;
    }
  } finally {
    if (catalogRead === controller) {
      catalogRead = null;
      renderPlanner();
    }
  }
}

export function cancelOperationReads() {
  catalogRead?.abort();
  catalogRead = null;
  if (workflow.phase === "planning") {
    workflow.controller.abort();
    workflow = { phase: "idle" };
    renderPlanner();
  }
}

/** @param {OperationPlanRequest} request */
async function previewPlan(request) {
  const controller = new AbortController();
  workflow = { phase: "planning", request, controller };
  renderPlanner();
  try {
    const plan = await createOperationPlan(request, controller.signal);
    if (controller.signal.aborted) {
      return;
    }
    workflow = { phase: "review", review: { request, plan } };
  } catch (error) {
    if (controller.signal.aborted) {
      return;
    }
    workflow = { phase: "rejected", message: `Could not preview the changes. ${error.message}` };
  }
  renderPlanner();
  focusReview(preview);
}

async function submitReview() {
  const previous = workflow.phase;
  if (workflow.phase !== "review" && workflow.phase !== "unconfirmed") {
    return;
  }
  const submission = workflow.phase === "unconfirmed"
    ? workflow.submission
    : { review: workflow.review, key: randomWorkspaceID() };
  workflow = { phase: "applying", submission };
  renderPlanner();
  try {
    const outcome = await applyOperationPlan(submission.review.plan, submission.key);
    workflow = { phase: "completed", review: submission.review, outcome };
    if (outcome.results.some((result) => result.status === auditChangeStatusSucceededValue)) {
      handlers.repositoriesChanged();
    }
  } catch (error) {
    if (error instanceof WorkspaceRequestError && previous === "review" && [404, 413, 422].includes(error.status)) {
      workflow = { phase: "rejected", message: error.message };
    } else if (error instanceof WorkspaceRequestError && previous === "unconfirmed" && error.status === 404) {
      workflow = { phase: "recovery", submission, message: "The original operation is unconfirmed and the server no longer has this plan. Review current origins before applying any further changes." };
    } else {
      workflow = { phase: "unconfirmed", submission, message: `Outcome unconfirmed. Retry the original submission to retrieve its result. ${error.message}` };
    }
  }
  renderPlanner();
  focusReview(apply);
}

/** @param {Extract<PlannerState, {phase: "completed"}>} completed */
function unfinishedPaths({ review, outcome }) {
  const ready = new Set(review.plan.targets.filter((target) => target.status === operationPlanReady).map(({ path }) => path));
  return outcome.results
    .filter(({ path, status }) => status === failedStatus
      || (outcome.status === canceledStatus && status === auditChangeStatusSkippedValue && ready.has(path)))
    .map(({ path }) => path);
}

function previewUnfinishedTargets() {
  let request;
  let paths;
  let label;
  if (workflow.phase === "completed") {
    request = workflow.review.request;
    paths = unfinishedPaths(workflow);
    label = workflow.outcome.status === canceledStatus ? "Unfinished checkouts" : "Failed checkouts";
  } else if (workflow.phase === "recovery") {
    request = workflow.submission.review.request;
    paths = workflow.submission.review.plan.targets.filter((target) => target.status === operationPlanReady).map(({ path }) => path);
    label = "Checkouts in the original plan";
  } else {
    return;
  }
  reviewedTargets = { paths, label };
  void previewPlan({ ...request, target_kind: operationTargetCheckouts, paths });
}

function currentReview() {
  if ("review" in workflow) {
    return workflow.review;
  }
  return "submission" in workflow ? workflow.submission.review : null;
}

function draftTargets() {
  if (reviewedTargets) {
    return { targetKind: operationTargetCheckouts, paths: reviewedTargets.paths };
  }
  return workspaceTargets(scopeMode);
}

function operationType() {
  return types?.find((item) => item.kind === kind);
}

/** @param {string} from @param {string} to */
function transitionValue(from, to) {
  return `${from}:${to}`;
}

/** @param {boolean} locked */
function renderPlannerInputs(locked) {
  operation.value = kind;
  renderWorkspaceScopeChoices(scope, scopeMode);
  const reviewedChoice = Array.from(scope.options).find((option) => option.value === reviewedTargetsValue);
  if (reviewedTargets) {
    if (!reviewedChoice) {
      const option = new Option(reviewedTargets.label, reviewedTargetsValue);
      option.disabled = true;
      scope.add(option);
    }
    scope.value = reviewedTargetsValue;
  } else {
    reviewedChoice?.remove();
  }
  const availableDirections = operationType()?.protocol_transitions ?? [];
  parameters.hidden = kind === auditKind;
  const options = availableDirections.map(({ from, to, label }) => new Option(label, transitionValue(from, to)));
  if (transition.options.length !== options.length
      || options.some((option, index) => transition.options[index].value !== option.value)) {
    transition.replaceChildren(...options);
  }
  direction = options.some(({ value }) => value === direction) ? direction : options[0]?.value ?? "";
  transition.value = direction;
  operation.disabled = scope.disabled = transition.disabled = locked;
}

export function renderPlanner() {
  const locked = ["planning", "applying", "unconfirmed", "recovery"].includes(workflow.phase);
  const audit = kind === auditKind;
  const review = currentReview();
  const paths = draftTargets().paths;
  renderPlannerInputs(locked);
  const displayed = review?.request.paths ?? (workflow.phase === "planning" ? workflow.request.paths : paths);
  const sources = document.createDocumentFragment();
  for (const path of displayed) {
    const item = document.createElement("li");
    item.textContent = path;
    sources.append(item);
  }
  scopePaths.replaceChildren(sources);
  preview.disabled = locked || !paths.length || (!audit && !direction);
  preview.textContent = audit ? "Run audit" : "Preview changes";
  renderPlannerStatus();
  renderReview(review);
  handlers?.resultsChanged();
}

function renderPlannerStatus() {
  status.dataset.state = workflow.phase;
  if ("message" in workflow) {
    status.textContent = workflow.message;
    return;
  }
  switch (workflow.phase) {
    case "planning": status.textContent = "Preparing the checkout preview…"; break;
    case "applying": status.textContent = "Applying the reviewed operation…"; break;
    case "completed":
      status.textContent = workflow.outcome.status === canceledStatus ? "The operation was canceled." : "";
      break;
    default:
      status.textContent = catalogRead ? "Loading repository operations…" : catalogError;
      if (catalogError) {
        status.dataset.state = "failed";
      }
  }
}

/** @param {Review | null} review */
function renderReview(review) {
  reviewPanel.hidden = !review;
  if (!review) {
    return;
  }
  const outcome = workflow.phase === "completed" ? workflow.outcome : null;
  reviewHeading.textContent = outcome ? "Apply results" : "Review checkout changes";
  const rows = review.plan.targets;
  const ready = rows.filter(({ status }) => status === operationPlanReady).length;
  const recovering = workflow.phase === "recovery";
  apply.hidden = Boolean(outcome) || recovering || ready === 0;
  apply.disabled = workflow.phase === "applying";
  apply.textContent = workflow.phase === "unconfirmed" ? "Retry original operation" : "Confirm and apply";
  retry.hidden = !recovering && (workflow.phase !== "completed" || !unfinishedPaths(workflow).length);
  retry.textContent = recovering ? "Preview current origins"
    : outcome?.status === canceledStatus ? "Preview unfinished checkouts" : "Preview failed checkouts";
  const results = new Map(outcome?.results.map((result) => [result.path, result]));
  summary.textContent = outcome ? summarizeRows(outcome.results, [auditChangeStatusSucceededValue, failedStatus, auditChangeStatusSkippedValue])
    : rows.length ? summarizeRows(rows, [operationPlanReady, operationPlanSkipped, operationPlanBlocked]) : "No checkouts found";
  const items = document.createDocumentFragment();
  for (const row of rows) {
    items.append(renderReviewRow(row, results.get(row.path)));
  }
  targets.replaceChildren(items);
}

/** @param {{status: string}[]} rows @param {string[]} statuses */
function summarizeRows(rows, statuses) {
  return statuses.map((key) => ({ key, count: rows.filter(({ status }) => status === key).length }))
    .filter(({ count }) => count)
    .map(({ key, count }) => `${count} ${key}`).join(" · ");
}

/** @param {import("./workspace_api.js").OperationPlanTarget} row @param {import("./shared.js").AuditChangeApplyResult=} result */
function renderReviewRow(row, result) {
  const item = document.createElement("li");
  const path = document.createElement("code");
  const badge = document.createElement("span");
  const head = document.createElement("div");
  item.className = "operation-target";
  item.dataset.operationPath = row.path;
  item.dataset.operationStatus = result?.status ?? row.status;
  path.className = "path-text";
  path.textContent = row.path;
  badge.className = "pill";
  badge.dataset.outcome = item.dataset.operationStatus;
  badge.textContent = item.dataset.operationStatus;
  head.className = "operation-target-heading";
  head.append(path, badge);
  item.append(head);

  if (row.current || row.proposed) {
    const origins = document.createElement("dl");
    origins.className = "origin-comparison";
    for (const [label, url] of [["Current origin", row.current], ["Proposed origin", row.proposed]]) {
      if (!url) {
        continue;
      }
      const term = document.createElement("dt");
      const value = document.createElement("dd");
      term.textContent = label;
      value.textContent = url;
      origins.append(term, value);
    }
    item.append(origins);
  }
  const message = result?.error || result?.message || row.message;
  if (message) {
    const note = document.createElement("p");
    note.className = "panel-note";
    note.textContent = message;
    item.append(note);
  }
  return item;
}

/** @param {HTMLButtonElement} trigger */
function focusReview(trigger) {
  if (!panel.hidden && !reviewPanel.hidden && (document.activeElement === trigger || document.activeElement === document.body)) {
    reviewHeading.focus({ preventScroll: true });
  }
}
