# Local Repository Workspace

`gix web` provides a local workspace for browsing checkouts, reviewing changes, and auditing repositories.

## Launch and scope

```shell
gix web --roots ~/Development
```

The server binds to `127.0.0.1:8080` by default and prints the URL when the listener is ready. Use `--bind` and `--port` to change the address. Use `--roots` to set the workspace roots. The browser shows the launch scope first and adds repositories as Gix discovers them. The filter includes deeper repositories when the full catalog arrives. Keep a non-loopback bind inside a trusted network boundary because it exposes repository actions.

Select a repository to inspect its branch, HEAD, origin, and changed files. Check repositories to build a batch. The checked set stays selected while you browse or filter. Checkout and checked repository operations target the named checkouts directly. Folder operations discover repositories under the selected folders and respect ancestor Git ignore rules. When you launch from inside a checkout without `--roots`, the explorer also shows sibling checkouts.

## Review an operation

Select **Change origin protocol**, choose a direction, and preview the selected scope. Review the current and proposed URL for each checkout. The plan identifies checkouts that can change, those already using the requested protocol, and those that need attention. Confirm to update the planned origin URLs. Each checkout reports its own result.

A new repository found after a folder preview requires a new plan. An origin or checkout that changed after review requires a fresh preview before Gix will apply that change. **Preview failed checkouts** creates a new plan for failed targets. The operation API retains the original results. Conversion changes the configured origin fetch URL and preserves explicit push URLs. The preview identifies origin configuration shared with linked checkouts.

## Audit and review fixes

Select **Audit** to inspect the selected scope. A checkout or checked set uses exactly those checkouts. A folder scope searches recursively and can include non-Git folders. Gix revalidates the explorer and active audit after reconnecting or returning to the view.

Browser audit results use typed inspection rows and dirty-file entries. Each row includes an explicit origin-remote status, which distinguishes a missing `origin` from a non-canonical remote. Its `available_actions` array lists the actions the server offers from the inspection. An empty array means the row offers no actions. A `null` value for `head_tagged` means the inspection could not verify the tag state.

## Review-before-apply queue

Audit row actions never execute immediately. They create typed pending changes that the operator can inspect, edit, remove, clear, or apply as a batch.

The workspace can offer these audit actions.

- Rename a repository folder.
- Fix a canonical remote.
- Switch a remote between SSH and HTTPS.
- Sync a Git branch with the remote through the [sync contract](../README.md#the-sync-flow).
- Update a changelog or commit changes when the audit row makes those actions applicable.
- Delete a folder through the web-only action.

The queue has deterministic conflict rules. Re-queueing the same action for the same path replaces that item. A queued folder deletion is exclusive for its path and cannot coexist with another fix for that path. Repository-state fixes run before rename and deletion actions, so later operations cannot accidentally use an old path.

Gix saves queue drafts in the browser by workspace and scope. Reinspection preserves drafts and marks actions that no longer match the findings. The operator can review or remove those actions. Folder deletion confirmation applies to the current page and requires confirmation again after reload.

Apply queue submits the reviewed options and records the current inspection scope in the workspace. The server validates every item before the first action runs and reports each item as succeeded, skipped, or failed. Cancellation stops dispatch and marks remaining items as skipped. A successful result removes the submitted version of the draft. Newer edits and skipped or failed actions remain for review. Gix then reinspects the submitted scope, even if the operator has selected another scope in the meantime.

## HTTP resources and retries

`GET /api/scope` returns the launch paths and mode. The browser can show that scope while the full catalog loads from `GET /api/repos`.

`GET /api/folders?path=...` lists the immediate child folders with repositories and identifies the repository at that path when present. `GET /api/checkouts?path=...` returns the selected worktree's branch, HEAD, credential-free origin display, and changed files.

The browser reads inspections through `POST /api/audit/inspections`. Set `exact: true` to treat each path in `roots` as one checkout. Folder discovery accepts `include_all`. Inspection failures return a typed error with a code, message, and request identifier.

`GET /api/operation-types` describes the directly available operations and their options. `POST /api/operation-plans` accepts an operation kind, target kind, paths, and options. It returns an opaque plan ID and the exact reviewed targets. `GET /api/operation-plans/{plan_id}` reads that plan during its server session. Plans expire after 30 minutes.

The browser submits `plan_id` or queued audit `changes` to `POST /api/operations` with an `Idempotency-Key` header. The server validates the request and serializes mutations. For queued changes, it checks every resolved path against the workspace roots before execution. Request bodies have a 1 MiB size limit. A successful operation returns `201 Created` and a `Location` header. `GET /api/operations/{operation_id}` returns its recorded status and per-item results. Failed operations return `409`, and canceled operations return `408`, while retaining completed and skipped results.

An unconfirmed apply can retry the original submission with the same key. The server returns its recorded result even if the plan has expired. Reusing the key for different content returns `409` before execution. Concurrent requests with the same key share one execution. A new key requires a new plan after submission. Operation results and keys belong to the running server session.

Web Sync uses the same transactional sync task as the CLI. Web Commit prepares its index before requesting a commit message, commits that exact snapshot, and preserves edits made during the request as pending work. A concurrent checkout or index change rejects the commit. Changelog apply verifies the checked-out branch against the remote's current symbolic `HEAD` and checks the local tag state.

## Folder deletion boundary

Folder deletion is intentionally not a generic CLI command. It is available only from the audit workspace and remains queued until the operator explicitly confirms it. The backend rejects relative paths, requires `confirm_delete`, and rejects filesystem roots. A canceled request cannot start a queued deletion. Treat it as a destructive local operation: confirm the path and remove conflicting pending actions before applying it.

## Related contracts

- [Sync contract](../.mprlab/AGENTS.SYNC.md#sync-branch-selection) defines branch selection and GitHub rejection reporting. I023 records rejected publication results.
- [README](../README.md) documents launch, the command surface, and the operator-facing audit workflow.
- [ARCHITECTURE](../ARCHITECTURE.md) describes the ownership boundary between `cmd/cli` and `internal/web`.
- [CHANGELOG](../CHANGELOG.md) records released behavior changes.
