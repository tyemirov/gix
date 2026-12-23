# gix, a Git/GitHub helper CLI

[![GitHub release](https://img.shields.io/github/release/tyemirov/gix.svg)](https://github.com/tyemirov/gix/releases)

Gix synchronizes Git branches. A branch argument selects the destination. Without that argument on the default branch, sync creates a branch only for uncommitted changes or unpublished local commits.

## Highlights

- Select a branch and commit pending work with one command.
- Pull remote changes, merge pending work into the selected branch, commit the result, and push that branch.
- Commit related file changes with messages from the configured LLM client.
- Reuse discovery, prompting, and logging whether you call a single command or an entire workflow file.

## Quick Start

1. Install the CLI: `go install github.com/tyemirov/gix@latest` with the latest stable Go release.
2. Create the canonical user configuration: `gix init`.
3. Either replace the generated credential placeholders with literal values in `$HOME/.gix/config.yml`, or export `GH_TOKEN`, `GITHUB_PACKAGES_TOKEN`, and `LLM_PROXY_SECRET_KEY` before launching gix. Gix interpolates only its inherited process environment and never loads `.env` files.
4. Attach or verify a workspace: `gix sync https://github.com/OWNER/REPO.git`.
5. Synchronize the repository default branch with `gix sync <default-branch>`.
6. Commit pending work to `feature/my-change` with `gix sync feature/my-change`.
7. Use plain `gix sync` to update the current branch. On the default branch, uncommitted changes or unpublished local commits select a new branch.

## Local Application

Run `make up` to start the local Gix web interface at `http://127.0.0.1:8080/`.
The command waits for the application HTTP response before it returns.
Run `make down` to stop that instance.
Both commands preserve repository files and configuration.

Use these Make variables to select another local instance:

| Variable | Default | Purpose |
| --- | --- | --- |
| `GIX_LOCAL_PORT` | `8080` | Application port on `127.0.0.1`. |
| `GIX_LOCAL_ROOT` | Current repository directory | Repository scope for the web interface. |
| `GIX_LOCAL_CONFIG` | Normal Gix configuration selection | Explicit Gix configuration file. |
| `GIX_LOCAL_STATE_DIR` | `.git/gix-local` | Runtime directory for this instance. |

The commands use the runtime directory to identify the instance.
Repeated calls to `make up` use the same instance when its settings match.
Different settings require `make down` before another start.
An occupied port causes an error without changes to the existing server.
The runtime directory retains diagnostics in `server.log`.

## Release, Publish, Deploy

```bash
make deploy
```

`make deploy` uses the installed `fwd` command for CI, artifact preparation, publication, and deployment.
The optional `release` and `publish` targets stop after their selected phase.
Each target calls the FWD command with the same name: `release`, `publish`, or `deploy`.
Each target supplies the application Git root through `--app-root`.

Use `FWD_EXECUTABLE` to select an installed command by its absolute path.
If the command is unavailable, the target stops with an installation error.
Gateway inventory and private config use `FWD_OPERATOR_ROOT`, which defaults to `$HOME/.config/fwd`.
Install the runtime with the [Gateway installation procedure](https://github.com/MarcoPoloResearchLab/fwd/blob/master/docs/runtime-installation.md).

The [resource manifest](.mprlab/deploy/resources.yml) declares the release policy, five Go platforms, and the Pages site. Gateway calls `gix release next` with the declared policy. The CLI validates that policy and selects the next version without reading MPR Lab repository files.

The manifest separates artifacts, targets, and lifecycle policy.
The `artifacts` catalog declares the Go binaries and the website directory.
The `targets` catalog declares the GitHub release that receives the binaries and the Pages site that serves the website.
The Pages site declares its release snapshot directly. The snapshot binding `website-pages` sets the tag name `mprlab-pages-website-pages-<version>`.
Operations that use polling inherit `lifecycle.defaults.polling`. The Pages status check sets its own limits.

For an established SemVer sequence, the command examines all committed changes after the latest SemVer tag.
The evidence includes commit messages, diff summaries, changelog changes from the release range, and the full text diff in evidence packets with fixed limits.
The model reviews each evidence packet against supported public contracts and can request committed source context.
A separate semantic audit reviews each candidate with the same evidence and retrieved context.
Standard SemVer maps incompatible, additive, and compatible effects to `major`, `minor`, and `patch`.
Commit labels and implementation changes cannot set a higher release level by themselves.

Invalid or unavailable model output stops the release before version selection. A SemVer repository without tags starts at `v1.0.0`. A CalVer repository uses the canonical UTC release timestamp.

An artifact producer can supply different previous and candidate release output identities for the same tagged source commit. Gix binds both SHA-256 identities into deterministic evidence and selects the next patch version without an LLM request. An ordinary SemVer decision with an empty commit range remains invalid.

The manifest selects SemVer with fixed major `1`. Under this policy, incompatible and additive public changes select a minor release. Compatible changes select a patch release. Other callers can select standard SemVer or CalVer.

Gateway owns CI, artifact preparation, release receipts, publication, Pages activation, network retries, and verification. The application must use its published default branch before the production lifecycle starts. The commands consume committed source.

`make release` runs the Gix `make ci` gate and seals the declared artifacts. Gateway stores receipts under the application Git directory in `mprlab-lifecycle`. A retry reuses the receipt for the same application commit.

`make publish` publishes the sealed artifacts and records their immutable identities.
`make deploy` completes all lifecycle phases and verifies the declared Pages site.
Each invocation uses one installed Gateway package and its dependencies.

The Go resource produces `gix-<os>-<arch>.tar.gz` for Linux and macOS on AMD64 and ARM64, plus Windows on AMD64. Each archive contains `gix`, or `gix.exe` for Windows. Gateway embeds the selected release version through the declared `build.version_symbol`.

The Pages resource uses the committed `docs` directory at `https://gix.mprlab.com/`. The directory attributes exclude test code and internal plans from its archive. Gateway generates `CNAME`, `.nojekyll`, and `/.mprlab-release.json`. The marker contains `schema_version`, `source_commit`, and `version`.

Gateway owns the `gh-pages` branch activation, provider status checks, and public marker verification. A successful local test proves the implementation contract. Production verification requires completion of the operator lifecycle command.

## The sync flow

Sync assumes a valid Git repository and a configured, reachable remote with an existing default branch.
The remote is the authority for published history. The local checkout is a replaceable working copy.
File changes are the work. Sync preserves unpublished work, including changes held in local commits, before replacing local state. The [sync contract](.mprlab/AGENTS.SYNC.md#sync-branch-selection) defines the contract. B099 records the explicit-destination contract. I016 defines the file-work model and no-op behavior.

`gix sync` has three forms:

| Command | Meaning |
| --- | --- |
| `gix sync <remote-url>` | Clone into an empty directory or verify the current workspace already points at that remote. |
| `gix sync <branch>` | Use the specified branch, including the default branch. Pull, merge pending changes, commit, and push. |
| `gix sync` | On the default branch, create a branch only for uncommitted changes or unpublished local commits. Otherwise, update the current branch. |

Branch selection has one default-branch rule:

- If the user specifies a branch, use that branch.
- Without a destination on the default branch, create a branch only for uncommitted changes or unpublished local commits.
- Without a branch argument on another branch, use the current branch.

Default-branch status adds no other special behavior. Branch protection does not change the destination.

Sync pulls the latest remote changes, merges pending changes into the selected branch, commits the result, and pushes that branch. The selected branch stays active. `gix sync master`, `gix sync qqq`, and `gix sync wwww` use the same operation with different branch names.

After a successful sync, `REPO_SWITCHED` shows the link to the open pull request for the branch where sync finished, even when nothing changed.
The label is `pull request created` for a new pull request and `pull request` for an existing one.
On the default branch or a branch without a pull request, the link opens the selected remote's repository.
`CLONED` and `ATTACHED` also show the repository link.

GitHub publication is secondary. If GitHub rejects the selected branch, sync keeps the local commits and selected branch.
It reports that the remote did not receive the branch changes and returns a nonzero exit code.
It suggests removal of branch protection or creation of a new pull request.
The rejection does not start rollback.
Sync restores invocation-owned stashes before it reports the publication failure.
It does not print `SYNCED` for this incomplete publication.

Sync reads the push result for the selected branch separately from other refs.
If the branch succeeds but a tag is rejected, sync reports the tag rejection and continues the branch PR operation.
If a later operation fails, sync preserves the published state and reports `SYNC_SWITCH_HANDOFF`.
If GitHub returns an internal GraphQL error during pull request creation, sync checks for a matching open pull request.
Sync reports an existing match. It retries creation once if GitHub confirms that the pull request is absent.

A parent branch does not need separate commits or a pull request before it can receive child work.
A parent can exist only on the remote. Sync merges incoming parent work and preserves unpublished parent commits and pending child files.
If a recorded parent merges, sync resolves its current base and keeps the unmerged child as the destination.
Before review comparison, sync merges the parent remote ref and resolved base into the parent.
A pull request requires file changes against that base.
If a parent push is rejected, sync saves the child work locally and reports `SYNC_PUBLICATION_DEFERRED`.
It defers the child push and pull request until the parent can be published.
The child operation returns a nonzero exit code after it preserves local work and restores invocation-owned stashes.

An explicit target still rejects dirty auto-commit when its current tip matches a merged pull request. The merged commits are already accounted for. Sync preserves the original checkout and pending files. The user decides how to proceed.

Sync gets the default branch name from the selected Git remote's symbolic `HEAD`. Names such as `main`, `master`, `qqq`, and `default` have no special function. Review branches require a GitHub remote. Sync queries GitHub when it needs to resolve or publish a pull request. New pull requests are ready for review.

Tracked files remain authoritative dirty work even when their paths match `.gitignore`. Sync stages those exact tracked paths, while ordinary untracked files continue through Git's normal ignore-respecting behavior; sync never restores a tracked path merely because an ignore rule also matches it.

Strict sync first lists registered worktrees and validates that every live checkout resolves to the caller's common Git directory. It repairs only linked checkouts whose canonical `.git` target is missing, passing those exact paths to Git and then re-listing and revalidating the topology. This reconnects a checkout after its primary repository moves, while a checkout that still belongs to another live common repository is rejected without mutation; copying a primary repository cannot take over the original repository's sibling. Missing Git-prunable registrations remain on the established prune path. Ownership, repair, and validation failures stop with worktree and repository context. Strict sync then builds one preflight plan and refuses to begin while any valid registered worktree contains an operator-owned merge, revert, cherry-pick, rebase, apply-mailbox, bisect, sequencer operation, or unmerged index. It resolves the exact per-worktree Git administrative paths (`MERGE_HEAD`, `REVERT_HEAD`, `CHERRY_PICK_HEAD`, `rebase-merge`, `rebase-apply`, `BISECT_START`, and `sequencer`) instead of resolving ambiguous revisions, so ordinary branches or tags with those names do not impersonate operation state. Present commit markers must contain canonical commit identifiers, administrative directories must have the expected kind, and every inspection failure stops sync. An unmerged index is rejected even when no administrative marker remains, as with a conflicted `git stash apply`. Rejection occurs before fetch, stash, checkout/worktree content changes, index or ref mutation, LLM dispatch, commit, or push and reports the matching explicit recovery action.

A missing explicit branch starts at the current branch's `HEAD`. Pending files and their commits belong to the selected branch. Pull-request metadata retains its recorded review base for later publication. The configured LLM client supplies the Conventional Commit messages.

A historical merged record applies only when its head OID matches the current branch tip without newer local commits. Dirty auto-commit on that merged target is rejected before commit. Sync preserves pending work for the user to resolve.

`--stash` carries pending work without auto-commit and restores the index after synchronization. `--commit` selects auto-commit. `--require-clean` requires a clean worktree. `--title` and `--body` supply metadata when sync creates a pull request.

When a linked worktree holds the target branch, sync removes stale registration and preserves sibling changes before the switch. Sibling adoption can commit locally to release the checkout. Publication occurs through the target push or pull-request creation. Before local mutation, the transaction records the caller and target sibling state. This includes commits, index contents, tracked and untracked files, stashes, and topology.

The transaction journals only the refs and worktrees it changes. A local operation failure before publication restores those refs, exact files, and staged state. It restores only adopted topology and keeps unrelated branch changes. A GitHub push rejection preserves completed local work and does not start rollback. A later local failure cannot undo remote publication. Gix keeps the published checkout and recovery stash and reports `SYNC_SWITCH_HANDOFF`.

If stash restoration or snapshot cleanup fails after a rejected push, Gix keeps the completed commits and recovery snapshots.
It reports both failures through `SYNC_SWITCH_HANDOFF` and returns a nonzero exit code.

Dirty-cluster commit-message requests are also ownership boundaries. Immediately after staging one cluster, Gix verifies that the complete staged path set belongs to that cluster and checkpoints the active checkout, `HEAD`, exact per-worktree index path, cache entries, skip-worktree and assume-unchanged flags, intent-to-add state, and resolve-undo records. Every post-model ownership inspection uses a cancellation-independent bounded context. For the final inspection, Gix first acquires the worktree's canonical `index.lock`, rechecks the checkpoint while normal Git index writers are excluded, copies the validated index into the private locked file, and commits from that copy through `GIT_INDEX_FILE`; the live index is never replaced by the commit. A writer that wins before the lock is detected as drift, while one that arrives after the lock cannot stage into the commit. Either ownership loss stops before commit or push without reset, clean, or restoration across outside state, retains the transaction snapshot, emits one `SYNC_SWITCH_HANDOFF`, and directs the operator to stop the other writer before retrying.

`--stash` is invocation-owned. Gix reapplies it with `--index`, resolves a conflicted apply through the same bounded semantic conflict engine, validates the resulting index, restores the original staged changes on the destination, and drops only that exact stash. After a resolved conflict, unstaged and partly staged files keep that state, and the conflict resolution itself stays unstaged. `SYNCED` is emitted only after restoration and transaction-snapshot cleanup succeed. If a file has no accepted resolution, Gix keeps the updated branch and restores all other files. Only that file stays unmerged. Gix keeps the stash, reports `SYNC_SWITCH_HANDOFF`, and returns a nonzero exit code. The report names each unresolved file, the stash, and the `git stash drop` command. Resolve and stage each file before you drop the stash. A linked-path conflict, a Git failure, a filesystem failure, or a cancellation before publication still returns to the original caller state.

Gix uses native Git before it resolves conflicts. For text conflicts, it preserves unchanged file regions locally and sends each changed region for semantic audit. Identical sides and changes on one side resolve directly. Text conflicts without markers require an explicit source-file or deletion selection. Binary conflicts and structural conflicts with linked rename paths require an explicit Git resolution.

Before source selection, Gix checks new identifiers in a conflicted `ISSUES.md` file. New records with the same identifier and different titles remain separate. Priority and dependency fields do not change the title comparison. The local record keeps its identifier. The incoming record gets the next number above all identifiers in the three tracker versions and adjacent `ARCHIVE.md`. Gix keeps the recurring suffix and updates references in the incoming tracker. An identifier present in BASE keeps its identity through title edits.

Gix constructs a merge plan from exact BASE-to-OURS and BASE-to-THEIRS line changes. Independent changes remain fixed. Each overlapping block requires an explicit decision: select OURS, select THEIRS, or combine both sources. Source selections preserve every byte. A combination can contain compatible requirements from both issue records. Word counts and issue status do not establish authority.

Each decision records which source changes it retains, combines, or supersedes. Every candidate for a two-sided conflict requires a separate semantic audit. The audit uses the original sources and the recorded decisions. The audit evaluates only the merge. Text that is already incorrect in one source does not stop sync. A rejection supplies a reason for repair. A repeated rejected candidate ends the resolution of that file.

When both sides set the same property differently, the later edit decides that property. Gix supplies the edit time of each source change. A committed line has the author time of its commit. Uncommitted work has the modification time of its file, which Gix records before the sync changes the worktree. Every part of the earlier change that the later change does not decide stays. A missing or equal edit time gives no order. Gix restores the recorded modification times of unchanged files after rollback. See [Edit Times](docs/merge-conflicts.md#edit-times).

Read context and edit scope are separate. Small files supply complete source snapshots. Large files supply complete affected issue records or surrounding lines. An ambiguous source location supplies the complete file. The model can request complete file context once. It can also report unresolved intent. These outcomes have distinct errors.

Before staging, Gix parses complete Go, JSON, and YAML files and checks issue identifiers for duplicates. It rejects a syntax error unless a source already fails the same parser. Before commit, Gix requires no unmerged paths and checks the staged index against both merge parents. A path passes when each whitespace error comes from one parent. Syntax and source accounting do not prove semantic correctness.

Each region permits four provider requests across decisions, audits, and context expansion. A provider round with no response stops semantic repair. Unresolved intent, unavailable context, exhausted requests, invalid file syntax, and local failures stop before publication. The existing transaction restores the caller state before publication. After publication, recovery preserves the published state through an explicit handoff.

See [the conflict contract](docs/merge-conflicts.md) for the protocol, acceptance boundaries, and separate live-provider evaluation.

## Discard local file changes

```bash
gix discard path/to/file directory/
gix discard --all
```

`gix discard` restores selected tracked paths in the Git index and worktree to the current `HEAD` commit.
It discards staged and unstaged changes without a commit or a push.
The command keeps existing commits, branch references, unselected changes, and untracked files.
The command also keeps ignored untracked files.
Selected Git index additions absent from `HEAD`, including intent-to-add entries, are removed from the index and worktree.

Use either one or more path selectors or `--all`.
Path selectors are literal file or directory paths relative to the current directory.
`--all` selects the complete containing repository, even from a subdirectory.
A staged rename has separate source and destination paths.
Select both paths to discard the complete rename.

The command requires no Gix configuration or credentials.
It stops before changes when a selector is invalid or a restore would replace untracked or unselected data.
This check includes file aliases on filesystems that ignore letter case or normalize Unicode names.
It also rejects Git operations in progress, index conflicts, selected sparse paths, and changed submodule entries.
Submodule checkouts remain unchanged.
The command rejects `--roots` and `--remote` because it acts on the current repository.

`gix files rm` remains a separate command that purges paths from repository history.
`gix sync` commits and publishes work without a separate save command.

## Other maintenance workflows

### Keep local folders canonical

```shell
gix folder rename --roots ~/Development --yes
```

Automatically rename each repository directory so it matches the canonical GitHub name.

### Ensure remotes point to the canonical URL

```shell
gix remote update-to-canonical --roots ~/Development
```

Preview and apply remote URL fixes across every repository under one or more roots.

### Convert remote protocols in bulk

```shell
gix remote update-protocol --from https --to ssh --roots ~/Development --yes
```

Switch entire directory trees over to the protocol that matches your credential strategy.

### Prune branches from closed pull requests

```shell
gix prs delete --roots ~/Development --limit 100
```

Delete a remote branch when a closed pull request from that repository records its current head commit. Gix preserves the default branch, checked-out branches, and unpublished local work. It reports local branches that Git retains.

### Clear out stale GHCR images

```shell
gix packages delete --keep 3 --roots ~/Development/containers --yes
```

Keep the three newest GitHub Container Registry versions for each discovered package and delete every older version, whether tagged or untagged.

### Inspect repositories or export an audit report

```shell
gix audit --roots ~/Development --all
```

The default terminal table captures default branches, owners, remotes, protocol mismatches, and worktree state for every repository in scope. It reads the active terminal width: a horizontal grid is used when it fits, while narrower terminals use a field/value table so no audit column disappears. Constrained cells use a Unicode-aware `…` instead of wrapping the table. When a terminal-size query is unavailable, `COLUMNS` supplies the table width for captured output. The same responsive renderer is used by table-format `audit report` workflow steps that write to stdout. CSV and HTML retain every full value for automation or review:

```shell
gix audit --roots ~/Development --all --format csv > audit.csv
gix audit --roots ~/Development --all --format html > audit.html
```

### Use the local repository workspace

```shell
gix web --roots ~/Development
```

`gix web` starts a local browser workspace on `127.0.0.1:8080` by default. It prints the URL after the listener binds. Select a checkout to see its branch, origin, and working tree. Check several repositories to review an operation on that batch. **Change origin protocol** previews each current and proposed URL. Select **Audit** to inspect the chosen scope and review queued fixes. Keep the default loopback bind for local use. A non-loopback `--bind` exposes repository actions to the network. See [the web workspace guide](docs/web-audit-workspace.md).

### Draft commit messages and changelog entries

```shell
gix message commit --roots .
gix message changelog --since-tag v1.2.0 --version v1.3.0
```

Use the reusable LLM client (`github.com/tyemirov/utils/llm`) to summarize staged changes or recent history. `gix sync` uses the configured provider order for semantic decisions and audits during strict sync. For semantic resolution, `timeout_seconds` is the request budget for each provider. Each candidate or audit request can use one complete provider round. A provider round with no response stops semantic repair and starts rollback. A transport or authentication error never becomes model feedback. Returned decisions, audit results, or context requests control the next of four bounded requests. Gix reports the active region, strategy, attempt, and deadline.

The generated configuration defaults to Meta Muse through MPR LLM Proxy and declares both available connections:

```yaml
llm:
  openai:
    priority: 2
    model: gpt-5.6-terra
    base_url: "https://api.openai.com/v1"
    credential: "${OPENAI_API_KEY}"
    effort: "high"
  llm_proxy:
    priority: 1
    provider: meta
    model: muse-spark-1.1
    base_url: "https://llm-proxy-api.mprlab.com"
    credential: "${LLM_PROXY_SECRET_KEY}"
  max_completion_tokens: 4800
  effort: "high"
  timeout_seconds: 60
```

Each connection owns its routing data. Direct OpenAI owns its `model`; `llm_proxy` owns the upstream `provider` and `model`. Both connections require a positive, unique `priority`, and the lower number is attempted first. If that request fails, gix tries the next connection and returns the first successful response. Completion-token budgets resolve from the command configuration first, then the selected connection profile, then the top-level `llm.max_completion_tokens`. The top-level value is required and must be positive. The generated configuration declares one 4,800-token global default for both reasoning connections; provider and command values remain optional explicit overrides.

Direct OpenAI treats an exhausted sequence of empty completions as reasoning-budget exhaustion, not as a usable response. It preserves the resolved request and performs one additional bounded retry cycle. This recovery is limited to the typed empty-response condition. Authentication, HTTP, transport, and cancellation failures keep their normal behavior. Configure an explicit direct OpenAI completion budget when it is the backup for large semantic regions.

A connection that does not respond moves behind the other configured connection for the rest of the run. Examples are a refused connection, a request that reaches `timeout_seconds`, and LLM Proxy status `504`. Direct OpenAI first completes its own request retries. Gix writes one notice for that connection to stderr and sends later requests to the other connection first. If that connection fails, gix tries the unresponsive connection again. A successful response restores its configured priority. Any other HTTP error status does not change the order. Each run starts with the configured priorities.

If every configured connection fails, gix reports each attempted connection by name with its contextual error. LLM Proxy HTTP failures preserve a typed status and stable proxy code. They do not expose the raw response body. Transport failures omit the request query, which contains the LLM Proxy credential. Joined failures remain available to programmatic callers through standard Go error traversal.

`llm_proxy.provider` is required. `llm_proxy.model` is optional and uses the selected provider's server-side default when omitted; `openai.model` defaults to `gpt-5.6-terra` when omitted. A connection whose interpolated `credential` is empty is excluded, and at least one connection must have a credential. `--provider` and `--model` override the llm-proxy upstream for one invocation; they do not change connection priority. Endpoints and credentials are configuration-only and have no CLI or late environment-variable-name override.

## Automate sequences with workflows

When you need several operations in one pass, describe them in YAML or JSON and execute them with the workflow runner:

```shell
gix workflow maintenance.yml --roots ~/Development --yes
```

Workflows reuse repository discovery, confirmation prompts, and logging so you can hand teammates a repeatable playbook.
Run `gix workflow` without a file or preset to execute the `workflow` block in the selected `config.yml`.

Repository roots and values rendered from `files[].path` preserve literal spaces, including leading and trailing spaces.

### Workflow output

`gix workflow` emits an initial discovery summary for each repository, then YAML step summaries and a final summary line at the end of the run. The summary includes event counters, per-step outcomes (`STEP_<STEP>_<OUTCOME>`), WARN/ERROR counts, and a human duration. Other commands keep the existing human-readable console logs.

### Embedded workflows

In addition to external YAML/JSON files, you can run bundled presets:

```shell
gix workflow --list-presets
gix workflow license --roots ~/Development --yes
gix workflow folder-rename --var folder_require_clean=true --var folder_include_owner=false --roots ~/Development --yes
gix workflow remote-update-to-canonical --var owner=canonical --roots ~/Development --yes
```

Embedded workflows ship with the binary so you can hand teammates a stable command (for example, `license`, `namespace`, `folder-rename`, `remote-update-to-canonical`, `remote-update-protocol`, `history-remove`, `files-add`, `files-replace`, `release-tag`, or `release-retag`) without distributing a separate configuration file.

### Atomic git helpers

Workflows can now compose individual git/file operations as standalone steps:

- `tasks apply` with `steps: ["files.apply"]` — perform only the file mutation stage (no automatic stage/commit/push); add `safeguards.soft_skip.paths` to insist the file already exists.
- `branch.sync` runs the sync transaction. `branch.switch` prepares a checkout for other workflow steps and supports captured branch or commit restoration.
- `git stage-commit` — run `git add` for templated paths and immediately commit with a templated message (optionally `allow_empty`).
- `git push` — push a templated branch to a templated remote with remote validation (useful when you truly need a push without a PR).
- `pull-request open` — push (warning when no remote) and open a PR in one step, using templated title/body/base/head values.
- `pull-request create` — open a PR without touching remotes.
- Every workflow automatically exposes `.Environment.workflow_run_id` (UTC `YYYYMMDDHHMMSS`) so you can build unique branch names like `automation/{{ .Repository.Name }}-{{ index .Environment "workflow_run_id" }}` without passing extra variables.

Combine these steps to build fully custom git flows without relying on one monolithic `tasks apply`. See `configs/gitignore.yaml` for a concrete example that splits branch creation, file editing, staging, commit, push, and PR creation into discrete workflow steps.

### Workflow variables

Use runtime variables to parameterize presets or external configs:

```shell
gix workflow license --var license_template=mit --var license_branch=chore/license --roots ~/Development --yes
gix workflow namespace --var namespace_old=github.com/old/org --var namespace_new=github.com/new/org --roots ~/Research
```

- `--var key=value` sets a single variable (repeat the flag for multiple values).
- `--var-file path/to/file.yaml` loads variables from a YAML/JSON map.

Variables appear inside task templates via `{{ index .Environment "key" }}` and merge with captured values (`capture_as`), with runtime inputs taking precedence.

#### License preset variables

`gix workflow license` recognizes the following keys (pass via `--var` or `--var-file`):

| Variable | Description |
| --- | --- |
| `license_template` | Embedded template name (`bsl`, `mit`, `polyform-noncommercial`, or `proprietary`). When set, `license_content` is derived. |
| `license_content` | License text (required when no template is set). |
| `license_target` | Relative path for the output file (defaults to `LICENSE`). |
| `license_commercial_target` | Optional commercial-notice path for templates that include one (defaults to `COMMERCIAL_LICENSE.md`). |
| `license_mode` | File handling mode (`overwrite`, `skip-if-exists`, or `append-if-missing`). |
| `license_year` | MIT, PolyForm-notice, or proprietary year override (defaults to the current year). |
| `license_author` | MIT author override (defaults to the repository owner). |
| `license_company` | Proprietary company override (defaults to the repository owner). |
| `license_licensor` | BSL or PolyForm licensor override (defaults to the repository owner). |
| `license_contact` | Commercial-license contact (defaults to `legal@mprlab.com` for templates that use it). |
| `license_project_name` | BSL project name override (defaults to the repository name). |
| `license_repository` | Licensed repository identity override (defaults to `owner/name`). |
| `license_repository_url` | Licensed repository URL override (defaults to its GitHub URL). |
| `license_change_date` | BSL change date (defaults to `2029-01-01`). |
| `license_change_license` | BSL change license (defaults to `Apache License 2.0`). |
| `license_branch` | Branch name template for the license changes. |
| `license_start_point` | Start point for the license branch (defaults to the repository default). |
| `license_remote` | Remote used for pushes (defaults to `origin`). |
| `license_commit_message` | Commit message template. |

#### Namespace preset variables

`gix workflow namespace` recognizes the following keys:

| Variable | Description |
| --- | --- |
| `namespace_old` | Required old module prefix (e.g., `github.com/old/org`). |
| `namespace_new` | Required new module prefix (e.g., `github.com/new/org`). |
| `namespace_branch_prefix` | Optional branch prefix for rewrite branches (defaults to `namespace-rewrite`). |
| `namespace_remote` | Optional push remote (defaults to `origin` when pushing). |
| `namespace_push` | Optional boolean (`true`/`false`) controlling whether rewritten branches push. Defaults to `true`. |
| `namespace_commit_message` | Optional commit message template for the rewrite commit. |

Use the `gix workflow license` preset with the canonical `license_template`
variable (`bsl`, `mit`, `polyform-noncommercial`, or `proprietary`) or
`license_content` plus the `license_*` overrides to distribute license content.
The old `template` variable and `gix repo-license-apply` wrapper have been
removed.

The reviewed personal and MPR Lab fleet policy, legal holds, frozen inventory,
and one-command PR handoff are documented in
[`docs/licensing-rollout.md`](docs/licensing-rollout.md). Run
`make license-rollout-plan` for the read-only drift check. After review,
`make license-rollout-apply` creates the eligible ready-for-review pull requests.
The plan resolves each default branch to one commit, reads its license blobs
from that revision, and pins apply clones to the same commit even if the
remote branch advances before the clone starts.
Apply accepts an already-open deterministic pull request only after its base commit,
single rollout commit, complete changed-file set, and rendered license blobs
match the reviewed plan and a final pull-request snapshot remains unchanged.

### Workflow syntax

Workflows are YAML or JSON files with a top-level `workflow` sequence. Each entry wraps a `step` describing one command path, optional dependencies, and command-specific options.

```yaml
workflow:
 - step:
   name: rename
   command: ["folder", "rename"]
   with:
    require_clean: true
    include_owner: false

 - step:
   name: remotes
   after: ["rename"]
   command: ["remote", "update-to-canonical"]
   with:
    owner: tyemirov

 - step:
   name: protocols
   after: ["remotes"]
   command: ["remote", "update-protocol"]
   with:
    from: https
    to: ssh

 - step:
   name: default-branch
   command: ["default"]
   with:
    targets:
     - remote_name: origin
      # if omitted, source_branch is discovered from remote or local
      target_branch: release
      push_to_remote: true
      delete_source_branch: false

 - step:
   name: audit
   after: ["default-branch"]
   command: ["audit", "report"]
   with:
    output: ./reports/audit.csv
    format: csv
```

- `name` is optional; if omitted a stable name is generated (e.g., `convert-protocol-1`).
- `after` lists step names this step depends on. If omitted, each step depends on the previous step, preserving sequential order.
- `command` selects a built-in workflow command path (see below).
- `with` carries command-specific options.

Run with: `gix workflow path/to/file.yaml --roots ~/Development [-y] [--require-clean]`.

- Repositories run sequentially so each workflow prints as a contiguous block per repo. Pass `--workflow-workers <N>` (or set `workflow_workers`) to allow the orchestrator to process up to `N` repositories in parallel; each repository still executes its steps sequentially.

### Workflow logging

`gix workflow` emits a single header per repository (`-- owner/repo (/path) --`) followed by YAML step summaries so automation can parse results easily. Example:

```
-- tyemirov/scheduler (/tmp/repos/scheduler) --
- stepName: convert-protocol
  outcome: applied
  reason: 'ssh'
- stepName: switch-branch
  outcome: applied
  reason: 'master'
```

Other commands keep the existing human-readable console logs and suppress workflow-internal noise such as `TASK_PLAN`/`TASK_APPLY`.

### Built-in workflow commands

- `remote update-protocol`
 - with: `from: <git|ssh|https>`, `to: <git|ssh|https>` (required, must differ)
- `remote update-to-canonical`
 - with: `owner: <slug>` (optional owner constraint)
- `folder rename`
 - with: `require_clean: <bool>`, `include_owner: <bool>`
 - CLI `--require-clean` provides a default when not specified.
- `default`
 - with: `targets: [{ remote_name, source_branch, target_branch, push_to_remote, delete_source_branch }]`
 - `target_branch` is required. Defaults: `remote_name: origin`, `push_to_remote: true`, and `delete_source_branch: false`. The command detects `source_branch` from remote or local data when you omit it.
- `audit report`
 - with: `output: <path>` (optional), `format: <table|csv|html>` (optional; defaults to `csv`).
- `tasks apply`
 - with: `tasks: [...]` (see below) for fine-grained file changes, commits, PRs, and built-in actions.
- `command run`
 - with: `command: <string|list>` (required), `working_directory: <path>` (optional), `ensure_clean: <bool>` (optional), `safeguards: <map>` (optional)

### Example: Canonicalize after owner rename

This example updates remotes to canonical, renames folders to include owners, switches branch to `master` only when the worktree is clean, and rewrites Go module namespaces from `github.com/temirov` to `github.com/tyemirov`, creating a branch and pushing changes.

```yaml
workflow:
 - step:
   name: remotes
   command: ["remote", "update-to-canonical"]

 - step:
   name: folders
   after: ["remotes"]
   command: ["folder", "rename"]
   with:
    include_owner: true
    require_clean: false

 - step:
   name: protocol-to-git-https
   after: ["folders"]
   command: ["remote", "update-protocol"]
   with:
    from: https
    to: git

 - step:
   name: protocol-to-git-ssh
   after: ["folders"]
   command: ["remote", "update-protocol"]
   with:
    from: ssh
    to: git

 - step:
   name: switch-branch
   after: ["protocol-to-git-https", "protocol-to-git-ssh"]
   command: ["tasks", "apply"]
   with:
    tasks:
     - name: "Switch to master if clean"
      actions:
       - type: branch.switch
        options:
         branch: master
         remote: origin
         create_if_missing: false
      safeguards:
       hard_stop:
        require_clean: true

 - step:
   name: namespace-branch
   after: ["switch-branch"]
   command: ["tasks", "apply"]
   with:
    tasks:
     - name: "Create namespace branch"
      actions:
       - type: branch.switch
        options:
         branch: "automation/ns-rewrite/{{ .Repository.Name }}-{{ index .Environment \"workflow_run_id\" }}"
         remote: origin
         create_if_missing: true
      safeguards:
       hard_stop:
        require_clean: true

 - step:
   name: namespace-rewrite
   after: ["namespace-branch"]
   command: ["tasks", "apply"]
   with:
    tasks:
     - name: "Rewrite module namespace"
      steps:
       - files.apply
      files:
       - path: go.mod
        mode: replace
        replacements:
         - from: github.com/temirov
           to: github.com/tyemirov
       - path: go.sum
        mode: replace
        replacements:
         - from: github.com/temirov
           to: github.com/tyemirov
       - path: "**/*.go"
        mode: replace
        replacements:
         - from: github.com/temirov
           to: github.com/tyemirov

 - step:
   name: namespace-stage-commit
   after: ["namespace-rewrite"]
   command: ["git", "stage-commit"]
   with:
    paths:
     - "."
    commit_message: "refactor: rewrite module namespace after owner rename"

 - step:
   name: namespace-push
   after: ["namespace-stage-commit"]
   command: ["git", "push"]
   with:
    branch: "automation/ns-rewrite/{{ .Repository.Name }}-{{ index .Environment \"workflow_run_id\" }}"
    push_remote: origin

 - step:
   name: namespace-open-pr
   after: ["namespace-push"]
   command: ["pull-request", "open"]
   with:
    branch: "automation/ns-rewrite/{{ .Repository.Name }}-{{ index .Environment \"workflow_run_id\" }}"
    title: "refactor({{ .Repository.Name }}): rewrite module namespace"
    body: |
      Rewrites Go module imports from `github.com/temirov` to `github.com/tyemirov` after the owner rename.
    base: "{{ .Repository.DefaultBranch }}"
    push_remote: origin
```

Notes:

- The namespace rewrite step commits and pushes changes when `push: true` is set.
- Generating the commit message via LLM inside a workflow is not yet supported. You can either supply a static `commit_message` (as above) or generate one per repository using `gix message commit` before running the workflow. See `.mprlab/ISSUES.md` for the improvement request to support LLM in workflows and piping outputs between steps.

### Apply tasks (custom sequences)

The `apply-tasks` operation lets you define repository-local tasks with optional templating and safeguards.

Schema highlights:

- Task: `{ name, ensure_clean, branch, files[], actions[], commit, pull_request, safeguards }`
- Branch: `{ name, start_point, push_remote }` where `name`/`start_point` are Go text/templates rendered with repository data; default `push_remote: origin`.
- Files: `{ path, content, mode: overwrite|skip-if-exists|append-if-missing|replace, permissions, replacements }` with templated `path`/`content`.
  - `mode: overwrite` rewrites the entire file.
  - `mode: skip-if-exists` leaves existing files untouched.
  - `mode: append-if-missing` preserves existing content and appends each missing line from `content`, making it ideal for `.gitignore`-style enforcement.
  - `mode: replace` rewrites matching substrings using `replacements: [{ from, to }]` (templated). File paths accept glob patterns, including recursive `**/*.ext`, so you can update many files with one entry.
- Actions: `{ type, options }` where `type` is one of:
 - `repo.remote.update`, `repo.remote.convert-protocol`, `repo.folder.rename`, `branch.default`, `repo.release.tag`, `audit.report`, `repo.history.purge`, `repo.files.replace`, `repo.namespace.rewrite`
- LLM: optional `{ llm_proxy: { provider, model }, timeout_seconds, max_completion_tokens, effort }` block. When the block is present, `llm_proxy.provider` is required and `llm_proxy.model` is optional. The nested selection overrides only the configured llm-proxy upstream; connection endpoints, credentials, and priority cannot be declared inside workflow tasks.
- Commit: `{ message }` (templated). Gix uses `Apply task` when the commit message is empty.
- Pull request: `{ title, body, base, draft }` (templated; optional).
- Safeguards: `{ hard_stop: {...}, soft_skip: {...} }` blocks that control whether a violation aborts the repository for the rest of the run (`hard_stop`) or skips the current task or action (`soft_skip`). Gix rejects unknown safeguard keys and invalid values before execution.
- Steps: optional ordered list (`branch.prepare`, `files.apply`, `git.stage`, `git.commit`, `git.push`, `pull-request.create`, `actions`) that restricts which internal actions run. When omitted, file-backed tasks run the entire branch/commit/push pipeline by default.
- Execution steps are now explicit actions: `git.branch.prepare` (creates the work branch), `files.apply`, `git.stage`, `git.commit`, `git.push`, and `pull-request.create`. Each action evaluates its own safeguards so workflows fail fast with actionable errors (for example, dirty worktrees or missing remotes).

Example task-only workflow step:

```yaml
- step:
  name: apply-task
  command: ["repo", "tasks", "apply"]
  with:
   tasks:
    - name: "Bump license header"
     ensure_clean: true
     branch:
      name: "chore/{{ .Repository.Name }}/license"
     files:
      - path: "LICENSE"
       content: "Copyright (c) {{ .Repository.Owner }}"
       mode: overwrite
     commit:
      message: "chore: update license"
     safeguards:
      hard_stop:
       require_clean:
        enabled: true
      soft_skip:
       branch_in: [master]
       paths: [".git"]
```

Templating supports Go text/template with `.Task.*`, `.Repository.*`, and `.Environment` fields. Available repository fields include: `Path`, `Owner`, `Name`, `FullName`, `DefaultBranch`, `PathDepth`, `InitialClean`, `HasNestedRepositories`. Capture outputs from LLM actions with `capture_as: <variable>` and reference them in later tasks or workflow steps using `{{ index .Environment "variable" }}`.

### Safeguards

Safeguards gate tasks (and are also used internally by some actions). Supported keys:

- `require_clean.enabled: <bool>` — skip when the worktree is dirty (defaults to true when `require_clean` is declared).
- `require_clean.ignore_dirty_paths: [".DS_Store", ".env.*", "bin/"]` — optional glob/prefix list applied only when `require_clean` is enabled; useful for workflows that add matching entries to `.gitignore`.
- `capture: { name: "<name>", value: branch|commit, overwrite: <bool> }` — record the current branch or HEAD commit into a workflow variable so later steps can restore it. Captured values are also available under `.Environment["Captured.<name>"]` for templating, and `overwrite` defaults to false to preserve the first recorded value during a workflow run.
- `restore: { from: "<name>", value: branch|commit }` — jump back to a previously captured branch/commit. Validation fails if the capture name is missing, and `value` defaults to the original capture kind when omitted.
- `branch: <name>` — require current branch to match exactly.
- `branch_in: [<name>...]` — require current branch to be one of the listed values.
- `paths: [<relative/path>...]` — require listed paths to exist in the repository.

### Execution model and defaults

- Steps form a DAG: `after` defines dependencies; independent steps run in parallel stages; omitted `after` implies sequential chaining.
- Workflow confirmation prompts respect `--yes`.
- `--require-clean` sets the default `require_clean` for rename operations when not specified in `with`.
- Repository discovery honors `--roots` and skips nested repositories by default. Folder renaming includes nested repositories.

## Shared command options

- `--roots <dir>` — target one or more directories. Repeat the flag for additional roots. Nested roots are skipped by default.
- `--yes` (`-y`) — automatically accept confirmation prompts. Use `--yes=no` to disable automatic confirmation explicitly.
- `--config path/to/config.yml` — load the specified configuration file. Gix otherwise checks `/etc/gix/config.yml`, then `$HOME/.gix/config.yml`.
- `--log-level`, `--log-format` — control Zap logging output (structured JSON or console).

Additional shared flags:

- `--remote <name>` — override the remote name used by commands that push or fetch (default `origin`).
- `--version` — print the gix version and exit before loading configuration or running a command. The `--version <v>` option on `gix message changelog` sets the release label. Use `gix version` to print the CLI version.

## Command Reference

Top-level commands and their subcommands. Aliases are shown in parentheses.

- `gix help [command]` or `gix [command] --help`

 - Shows usage, command options, and available subcommands. Help is available before configuration.

- `gix completion <bash|fish|powershell|zsh>`

 - Generates a shell completion script. Run `gix completion <shell> --help` for shell-specific setup.

- `gix version`

 - Prints the gix version without loading configuration. Also available as `gix --version`.

- `gix init [--system] [--force]`

 - Writes the canonical configuration to `$HOME/.gix/config.yml`, or to `/etc/gix/config.yml` with `--system`. Use `--force` to replace an existing generated config.

- `gix discard <path>...` or `gix discard --all`

 - Restores staged and unstaged tracked changes to `HEAD` in the current repository. The command keeps existing commits and untracked files. See [discard local file changes](#discard-local-file-changes).

- `gix web [--bind <host>] [--port <port>] [--roots <dir>...]`

 - Starts a local HTTP server on `127.0.0.1:8080` by default and serves the embedded repository browser and typed operation API.
 - Use `--bind` and `--port` to select a different interface or port. For example, `gix web --bind 0.0.0.0 --port 8081`.
 - Use `--roots` to select the initial repository scope. For example, `gix web --roots ~/Development/fleet`.
 - Select checkouts or a folder to preview origin protocol conversion or audit the scope. The [web workspace guide](docs/web-audit-workspace.md) defines the supported actions and their results.

- `gix audit [--roots <dir>...] [--all] [--format <table|csv|html>]` (alias `a`)

 - Inspects repositories and generates a table, CSV, or HTML report. The default format is `table`. Use `--all` to include directories without Git repositories.
 - Open `gix web` to review and apply remediation.

- `gix workflow [file|preset] [--roots <dir>...] [--require-clean] [-y]` (alias `w`)

 - Run the workflow defined in `config.yml`, a YAML or JSON file, or an embedded preset. Run `gix workflow --list-presets` to see preset names.
 - Use `--require-clean` to require clean worktrees for supported rename operations.

- `gix folder rename [--owner] [--require-clean] [--roots <dir>...] [-y]`
 - Renames repository directories, including nested repositories, to canonical GitHub names. Use `--owner` to include the owner segment and `--require-clean` to require clean worktrees.
- `gix remote update-to-canonical [--owner <slug>] [--roots <dir>...] [-y]` (alias `canonical`)
 - Updates `origin` URLs to the canonical GitHub repository; optional `--owner` constraint.
- `gix remote update-protocol --from <git|ssh|https> --to <git|ssh|https> [--roots <dir>...] [-y]` (alias `convert`)
 - Converts remote protocols in bulk.
- `gix prs delete [--limit <N>] [--remote <name>] [--roots <dir>...] [-y]` (alias `purge`)
 - Checks closed pull requests on the GitHub repository selected by `--remote`. Gix deletes a verified remote head and reports the local branch result separately. `--limit` sets the number of pull requests to inspect.
- `gix packages delete --keep <count> [--package <name>] [--roots <dir>...] [-y]` (alias `prune`)
 - Preserves the newest positive `--keep` count by `created_at` and deletes every older tagged or untagged GHCR version. Equal timestamps are ordered by version ID, newest first. Flag: `--package` optionally overrides the container name.
- `gix files replace --find <string> [--replace <string>] [--pattern <glob>...] [--command "<shell>"] [--require-clean] [--branch <name>] [--require-path <rel>...] [--roots <dir>...] [-y]` (alias `sub`)
 - Performs text substitutions across matched files with optional safeguards.
- `gix files add --template <path> [--content <text>] [--mode overwrite|skip-if-exists|append-if-missing] [--branch <template>] [--remote <name>] [--commit-message <text>] [--roots <dir>...] [-y]` (alias `seed`)
 - Seeds or updates files across repositories, creating branches and pushes when configured.
- `gix workflow license --var license_template=mit --var license_branch=chore/license --roots <dir>... [-y]`
 - Runs the embedded license preset; see “License preset variables” for supported options.
- `gix workflow namespace --var namespace_old=... --var namespace_new=... [--roots <dir>...] [-y]`
 - Runs the embedded namespace rewrite preset; see “Namespace preset variables” for supported options.
- `gix files rm <path>... [--remote <name>] [--push] [--restore] [--push-missing] [--roots <dir>...] [-y]` (alias `purge`)
 - Purges paths from history using git-filter-repo and can publish the rewritten branches and tags. The selected remote must have one effective fetch URL and the same push URL. Gix requests separate atomic pushes for branches and tags. A publication failure reports which groups completed and which ref changes Git confirmed.
- `gix release <tag> [--message <text>] [--remote <name>] [--roots <dir>...] [-y]` (alias `rel`)
 - Creates and pushes an annotated tag for each repository root.
- `gix release next <semver|calver> [--fixed-major <major>] [--format text|json] [--release-timestamp <RFC3339>] [--exclude-tag <tag>...] [--previous-release-output <sha256>] [--candidate-release-output <sha256>]`
 - Selects the next canonical version from the explicit invocation policy. The release output flags require SemVer, different SHA-256 identities, and the latest tag at `HEAD`. `--fixed-major` applies only to SemVer. `--release-timestamp` applies only to CalVer. JSON output records the complete applied policy in `mprlab.version-decision/v2`.
- `gix release retag --map <tag=ref> [--map <tag=ref>...] [--message-template <text>] [--remote <name>] [--roots <dir>...] [-y]` (alias `fix`)
 - Reassigns existing unsigned annotated release tags to verified commits and publishes each update with a lease. The selected remote must resolve to one URL for both fetch and push. Gix uses that destination throughout the operation. For each mapped tag that exists on the remote, Gix requires the local tag to point to the same tag object. Gix validates all mappings before replacement and reports local and remote progress separately. Gix preserves the original tags and reports an error when tag signing is configured or a tag is signed.
- `gix message changelog [--version <v>] [--release-date YYYY-MM-DD] [--since-tag <ref>] [--since-date <ts>] [--max-tokens <N>] [--effort <low|medium|high>] [--provider <provider>] [--model <id>] [--timeout-seconds <N>] [--roots <dir>...]` (alias `section`)
 - Generates a changelog section from git history using the configured LLM.
- `gix message commit [--diff-source staged|worktree] [--max-tokens <N>] [--effort <low|medium|high>] [--provider <provider>] [--model <id>] [--timeout-seconds <N>] [--roots <dir>...]` (alias `msg`)
 - Drafts Conventional Commit subjects and optional bullets using the configured LLM.
- `gix default <target-branch> [--roots <dir>...] [-y]`
 - Gix fetches the existing remote target and current default before it edits workflows. If the target is behind the default, Gix fast-forwards the local and remote target to the published default commit. If the target is ahead or the histories have diverged, Gix keeps the published target history. Gix stops before changing the GitHub default if the clone is shallow, if the local target contains commits outside the selected history, or if it cannot fast-forward the target, commit workflow changes, or push the updates.
 - Gix closes a pull request only when its head repository and head branch match the target repository and branch. Gix changes the base of other pull requests. Gix verifies the fetched remote tips and checks the local source independently before deletion. Git checks the verified remote source commit when applying deletion. Gix keeps the source if the local source is absent, the source tips differ, or the target lacks source changes. The result reports safety and the local and remote deletion outcomes. Git can retain the local source of a squash merge after Gix deletes the verified remote source.
- `gix sync [remote-url|branch] [--remote <name>] [--title <text>] [--body <markdown>] [--stash | --commit] [--require-clean] [--roots <dir>...]` (alias `switch`)
 - Uses the [sync contract](#the-sync-flow). An explicit argument selects the branch. Without an argument on the default branch, sync creates a branch only for uncommitted changes or unpublished local commits. Otherwise, sync updates the current branch. It pulls remote changes, merges pending changes, commits the result, and pushes the selected branch. GitHub push rejection preserves completed local work and returns a nonzero exit code with rejection guidance. I023 records this publication result.
## Release evidence

Gix examines the exact committed range for SemVer successor selection.
It divides all commit messages, diff summaries, changelog changes, and text diffs into evidence packets.
Each initial evidence packet contains at most 32,000 Unicode characters.
Large diff hunks and lines continue in separate fragments with file context and exact source offsets.
Every packet includes the complete catalog of changed paths, including both sides of renames.
For each old and new committed file, the catalog gives presence, line count, Unicode character count, and a conservative maximum size per line.
The catalog shares the packet's size limit; Gix stops if the complete metadata cannot fit.

Each evidence packet receives a candidate decision and a separate semantic audit.
The model can request old or new committed source lines when relationships between files remain unclear.
Requested ranges must fit within the file and collectively fit the remaining context allowance, including formatting overhead.
Paths outside the changed-file catalog can still supply related committed context; omission from the catalog does not establish absence.
Every candidate, audit, and continuation receives all committed source context already retrieved for this release range.
Gix selects the highest audited public contract impact after all evidence packets pass.
A new required input that changes supported consumer behavior remains incompatible, even when the change repairs a defect.

One version decision permits at most 128 model analysis calls and 24,000 Unicode characters of retrieved source context.
Each submitted request contains at most 64,000 Unicode characters of message content.
Connection attempts and transport retries can produce additional provider requests within one analysis call.
Each candidate or audit permits at most two source context rounds.
Every request states the current used and remaining context allowance, remaining context rounds, and remaining analysis calls.
Repeated context in a continuation or audit counts toward the request size but does not consume the context allowance again.
Large releases use multiple requests, so total analysis cost increases with the diff size.
Unresolved impact, exhausted limits, unavailable context, binary changes, and provider failures stop automatic selection.
Gix does not discard later changes to select a version within these limits.

Gix automatically writes successful and failed SemVer analyses under the Git path `gix/release-decisions`.
Each JSON record contains the source commits, evidence fragments, source character counts, model requests, reviewed findings, and final decision or failure.
The record includes tool build information and configured model names without connection credentials.
An evidence storage failure stops version selection.
The command retains the `mprlab.version-decision/v2` standard output contract.
Initial releases, CalVer selections, and same-source artifact successors do not require model analysis.

## Configuration essentials

- Commands that require configuration use an explicit `--config <path>.yml` when supplied. Otherwise, they check `/etc/gix/config.yml` and then `$HOME/.gix/config.yml`.
- If neither discovered file exists, gix offers to create `$HOME/.gix/config.yml`. `--yes` accepts that prompt non-interactively.
- Gix decodes `config.yml` once into the current typed YAML schema and rejects unknown fields. It does not pass a generic YAML map through a second schema decoder.
- `gix init` writes `$HOME/.gix/config.yml`; `gix init --system` writes `/etc/gix/config.yml`. Add `--force` only when you intentionally want to replace an existing generated config.
- Working-directory config files, `.yaml` aliases, `GIX_*` overrides, embedded runtime defaults, and layered configuration merging are not supported.
- `${NAME}` placeholders in YAML values are expanded only from the process environment inherited when gix starts. Substituted text remains literal scalar content, including quotes, backslashes, newlines, colons, and hash characters. Gix never discovers or loads `.env` files; users of dotenv tooling must load those values into the process environment before launching gix.
- Literal values in `config.yml`, including literal credentials, are used as written.
- `github.credential` supplies the concrete token injected into GitHub CLI calls. The `packages delete` operation similarly owns its concrete `base_url` and `credential`; neither integration performs a later environment lookup. Retention is intentionally invocation-owned: every `packages delete` call must provide a positive `--keep` value.
- The `openai` and `llm_proxy` connections store their own routing fields, positive unique `priority`, concrete `base_url`, and interpolated `credential` values in `config.yml`. Lower priority numbers run first; failed requests continue to the next credentialed connection.
- A connection with an empty interpolated credential is inactive. At least one connection credential is required.
- The config controls shared behavior such as `log_level`, `log_format`, `assume_yes`, and `require_clean`.
- The top-level `llm` block controls generated commit-message, changelog, sync, workflow-task, and web LLM clients globally. `openai.model` belongs to the direct connection; `llm_proxy.provider` and `llm_proxy.model` belong to the proxy connection.
- Operation defaults can set recurring values for commands, including `roots`, `remote`, sync pull request `title`/`body`, nested `llm_proxy` provider/model overrides, release remotes, audit options, and workflow defaults.
- `gix workflow` without a positional configuration executes the already-decoded top-level `workflow` block from the selected `config.yml`; it does not reopen that file through a second configuration path.

## Need more depth?

- Detailed architecture, package layout, and command wiring: [ARCHITECTURE.md](ARCHITECTURE.md)
- Local browser audit workspace, queued remediation, and safety contract: [docs/web-audit-workspace.md](docs/web-audit-workspace.md)
- Historical roadmap and design notes: [docs/cli_design.md](docs/cli_design.md)
- Recent changes: [CHANGELOG.md](CHANGELOG.md)

## Prerequisites

- Use the latest stable Go release locally. GitHub Actions selects `stable` with `check-latest: true`.
- Git 2.40+ (history rewrite features rely on modern plumbing commands).
- [`git-filter-repo`](https://github.com/newren/git-filter-repo) installed on your `PATH`. It is required for `gix files rm` and for running the repository integration tests locally (`pip install git-filter-repo` on Linux/macOS, or `brew install git-filter-repo` when using Homebrew).

## Developer notes

- Use the [sync acceptance map](docs/sync-test-contract.md) to find tests for each sync requirement. Run only the tests that the change affects, selected by name.
- Repository services accept domain types from `internal/repos/shared` (paths, owners, remotes, branches); CLI edges construct them so executors run without defensive validation.
- Executor errors surface via the contextual catalog in `internal/repos/errors`, which prints `PLAN-*`, `*-DONE`, and `*-SKIP` banners through the shared reporter.
- Confirmation prompts respect the `[a/N/y]` contract everywhere (uppercase `N` remains the default decline); passing `--yes` (or setting `assume_yes: true` in workflows) flips the shared confirmation policy to auto-accept, and selecting `a`/`all` at a prompt upgrades the remainder of the run to behave as if `--yes` had been provided (uppercase responses continue to work as well).
- Run `make test-gateway FWD_EXECUTABLE=/path/to/runtime/bin/fwd` to validate the manifest with an extracted release.
- The check uses `--qualify-extracted-runtime` to supply local Ansible probes for each planning command.
- Before submitting patches, run `make check-format`, `make lint`, and `make test` (unit tests). Run the integration tests that the change affects by name, for example `make test-slow GO_TEST_FLAGS="-run='TestSyncIntentToAdd' -count=1"`. `make ci` and the complete integration suite run only inside delivery.
    - `mode: append-if-missing` preserves existing content and appends each missing line from `content`, making it ideal for `.gitignore` enforcement.

## Documentation Browser Checks

Run `make test-docs-browser` to verify the real documentation footer at mobile and desktop widths.
The tests use the existing Chrome harness and a digest-verified shared candidate.
See the [shared UI migration](docs/mpr-ui-migration.md) for candidate identity and publication gates.
