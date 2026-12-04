// @ts-check

import { checkoutBranchLabel, splitRepositoryTreePath, workspaceElement } from "./shared.js";
import { inspectCheckout } from "./workspace_api.js";

const heading = workspaceElement("checkout-heading", HTMLHeadingElement);
const pathLabel = workspaceElement("checkout-path", HTMLParagraphElement);
const status = workspaceElement("checkout-status", HTMLParagraphElement);
const details = workspaceElement("checkout-details", HTMLDivElement);
const branch = workspaceElement("checkout-branch", HTMLElement);
const head = workspaceElement("checkout-head", HTMLElement);
const headRow = workspaceElement("checkout-head-row", HTMLDivElement);
const origin = workspaceElement("checkout-origin", HTMLElement);
const fileCount = workspaceElement("checkout-change-count", HTMLSpanElement);
const files = workspaceElement("checkout-changes", HTMLUListElement);

/** @type {AbortController | null} */
let read = null;

export function cancelCheckoutRead() {
  read?.abort();
  read = null;
}

/** @param {string} path */
export async function loadCheckout(path) {
  cancelCheckoutRead();
  const controller = new AbortController();
  read = controller;
  const sameCheckout = pathLabel.textContent === path && !details.hidden;
  heading.textContent = splitRepositoryTreePath(path).at(-1) ?? path;
  pathLabel.textContent = path;
  details.hidden = !sameCheckout;
  status.dataset.state = "loading";
  status.textContent = sameCheckout ? "Updating checkout…" : "Reading checkout…";

  try {
    const checkout = await inspectCheckout(path, controller.signal);
    if (controller.signal.aborted) {
      return;
    }
    branch.textContent = checkoutBranchLabel(checkout.current_branch) || "No branch";
    headRow.hidden = !checkout.head;
    head.textContent = checkout.head ?? "";
    origin.textContent = checkout.origin ?? "No origin configured";
    const count = checkout.changes.length;
    fileCount.dataset.treeStatus = count ? "dirty" : "clean";
    fileCount.textContent = count ? `${count} changed ${count === 1 ? "file" : "files"}` : "Clean";
    const items = document.createDocumentFragment();
    for (const change of checkout.changes) {
      const item = document.createElement("li");
      const changeStatus = document.createElement("code");
      const filename = document.createElement("code");
      changeStatus.className = "file-status";
      changeStatus.dataset.fileStatus = change.status;
      changeStatus.textContent = change.status;
      filename.textContent = change.file;
      item.append(changeStatus, filename);
      items.append(item);
    }
    files.replaceChildren(items);
    files.hidden = !count;
    details.hidden = false;
    status.dataset.state = "ready";
    status.textContent = "";
  } catch (error) {
    if (!controller.signal.aborted) {
      status.dataset.state = "failed";
      status.textContent = `Could not read checkout. ${error.message}`;
    }
  } finally {
    if (read === controller) {
      read = null;
    }
  }
}
