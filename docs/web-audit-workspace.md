# Local Web Audit Workspace

`gix web` provides a local browser workspace for inspecting a repository fleet and reviewing audit remediation before it changes a repository.

## Launch and scope

```shell
gix web --roots ~/Development
```

The server binds to `127.0.0.1:8080` by default and prints the URL when the listener is ready. Use `--bind` and `--port` to change the address. Use `--roots` to set the initial repository explorer and audit scope. The browser shows loading status while Gix discovers repositories. Keep a non-loopback bind inside a trusted network boundary because it exposes repository actions.

The explorer exposes folders and top-level Git repositories. Gix inspects the initial scope when the workspace opens. Selecting a folder, checking repositories, or changing the inclusion option inspects the new scope. The findings identify the inspected roots and show loading or failure status. Gix revalidates the findings and explorer when the browser reconnects or the operator returns to the view.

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

The browser reads `GET /api/folders?path=...` for the configured roots and folders within them. The response lists immediate child folders that contain repositories and includes a `repository` descriptor when the requested directory itself is a Git repository.

The browser reads inspections through `POST /api/audit/inspections`. Inspection failures return a typed error with a code, message, and request identifier. Failed worktree or remote reads stop the inspection with repository context.

The browser creates a mutation operation with `POST /api/audit/operations` and an `Idempotency-Key` header. The server validates the complete request before execution and serializes mutation operations. Request bodies have a 1 MiB size limit.

A successful operation returns `201 Created` and a `Location` header. `GET /api/audit/operations/{operation_id}` returns its recorded status and per-item results. Failed operations return `409`, and canceled operations return `408`, while retaining completed and skipped item results. Repeating a key with the same normalized request returns the recorded outcome. Reusing a key for different content returns `409` before execution. Concurrent requests with the same key share one execution.

An unconfirmed apply shows **Retry original batch**. The page resubmits the original actions with the same idempotency key. The server returns its recorded outcome when it has one. Operation results and keys belong to the running server session. A restart clears that registry. Review the current findings after a restart before submitting a new mutation operation.

Web Sync uses the same transactional sync task as the CLI. Web Commit prepares its index before requesting a commit message, commits that exact snapshot, and preserves edits made during the request as pending work. A concurrent checkout or index change rejects the commit. Changelog apply verifies the checked-out branch against the remote's current symbolic `HEAD` and checks the local tag state.

## Folder deletion boundary

Folder deletion is intentionally not a generic CLI command. It is available only from the audit workspace and remains queued until the operator explicitly confirms it. The backend rejects relative paths, requires `confirm_delete`, and rejects filesystem roots. A canceled request cannot start a queued deletion. Treat it as a destructive local operation: confirm the path and remove conflicting pending actions before applying it.

## Related contracts

- [Sync contract](../.mprlab/AGENTS.SYNC.md#sync-branch-selection) defines branch selection and GitHub rejection reporting. I023 records rejected publication results.
- [README](../README.md) documents launch, the command surface, and the operator-facing audit workflow.
- [ARCHITECTURE](../ARCHITECTURE.md) describes the ownership boundary between `cmd/cli` and `internal/web`.
- [CHANGELOG](../CHANGELOG.md) records released behavior changes.
