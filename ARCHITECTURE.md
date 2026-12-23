# gix Architecture

## Overview

gix is a Go command-line application built with Cobra and a strict YAML configuration loader. The binary exposed by `main.go` delegates all setup to `cmd/cli`, which wires logging, configuration, and command registration before executing user-facing operations. Domain logic lives in `internal` packages, each focused on a cohesive maintenance capability. Shared libraries that may be reused by external programs are published under `pkg/`.

```
.
├── main.go          # binary entrypoint
├── cmd/cli          # Cobra application, command registration, configuration bootstrap
├── internal         # feature domains (audit, repos, branches, etc.)
├── pkg              # reusable libraries (task runner adapter)
├── docs             # design notes and developer references
└── tests            # behavior-driven integration tests
```

## Execution Flow

1. The binary entrypoint (`main.go`) invokes `cli.Execute`, which builds the Cobra root command through `cmd/cli/application_bootstrap.go` (composition/flags) and `cmd/cli/application_commands.go` (command registration) after loading config from `cmd/cli/application_config.go`.
2. `cmd/cli` discovers one canonical `config.yml`, decodes it once into the exact typed YAML schema, expands `${NAME}` placeholders in the decoded string values through `internal/utils/configuration_loader.go`, and prepares a structured Zap logger.
3. Each namespace (`audit`, `repo`, `branch`, `commit`, `workflow`, etc.) registers subcommands via `registerCommands`, reusing shared task-runner wiring provided by `pkg/taskrunner`.
4. Domain services resolve their collaborators through `internal/repos/dependencies`, which supplies defaults for repository discovery, filesystem access, Git execution, and GitHub metadata unless tests inject fakes.
5. Commands perform work through `internal/...` packages (for example, `internal/repos/rename.Run`), returning contextual errors that bubble back to Cobra for consistent exit handling.

### Local Discard

`gix discard` is a local CLI operation in `cmd/cli/discard.go`.
The command does not load application configuration or execute a workflow.
It uses the shared Git executor to inspect the current commit, Git index, and worktree.
It validates every path selector before one Git restore operation.
The restore keeps existing commits and branch references.
The history purge operation remains separate in `internal/repos/history`.

## Workflow Execution Outcomes

Workflow orchestration (`internal/workflow`) now splits planning, runner orchestration, and reporting and returns an `ExecutionOutcome` to every caller. The outcome captures:

- Temporal data (start, end, duration) plus the number of repositories inspected.
- Stage outcomes that list the operations executed in each DAG stage and their elapsed time. Stages are also recorded via the structured reporter’s `RecordStageDuration` API so summary data includes per-stage timings.
- Operation outcomes/failures, which the CLI surfaces as needed while still emitting the structured reporter summary to stderr.
- Snapshot of reporter summary data (`shared.SummaryData`) so automation layers (e.g., `pkg/taskrunner`, CLI commands, integration tests) can make decisions without re-parsing logs.

CLI builders run their workflows through `pkg/taskrunner`, which adapts the outcome: commands other than `gix workflow` drop the metrics, while the `workflow` command prints a stage-by-stage summary (duration and operation list) after the reporter writes its structured log. The summary data now also includes per-step outcome counts derived from `WORKFLOW_STEP_SUMMARY` events.

## Release And Pages Deployment

The `make release`, `make publish`, and `make deploy` targets delegate to the installed `fwd` command. The selected manifest declares SemVer with fixed major `1`, five Go build platforms, a GitHub release target, and the Pages site with its release snapshot. Gateway supplies the typed release policy to `gix release next`. Gix does not read MPR Lab repository files. The version decision records the complete applied policy in contract v2. Gix uses resolved commit IDs for all SemVer evidence. Gix divides complete commit messages, diff summaries, and range-scoped changelog changes into bounded evidence packets.

The LLM creates one public-contract candidate for each evidence packet. A second model call audits the candidate against the same packet. Standard SemVer maps incompatible, additive, and compatible public effects to `major`, `minor`, and `patch`. The fixed-major Gix policy maps incompatible and additive effects to `minor` and compatible effects to `patch`. The first packet also contains the bounded diff excerpt. Commit labels are evidence only. Internal source structure, package paths, release code, and build metadata cannot set a higher release level without a supported public contract change.

An artifact producer can supply two different release output identities when the latest SemVer tag identifies the source commit. Gix validates both SHA-256 identities and records their transition as deterministic decision evidence. This path selects one patch successor without an LLM request. The normal empty-range decision remains invalid.

Invalid or unavailable model output stops version selection. Gateway owns the application CI gate, sealed receipts, artifact publication, deployment, and provider verification. Its resource adapters consume only the selected manifest and committed source.

The Go resource declares `github.com/tyemirov/gix/internal/version.linkedVersion` as its version symbol. Gateway embeds the selected version and creates one archive for each platform. The Windows archive contains `gix.exe`.

The Pages resource selects the committed `docs` directory. Directory attributes exclude test code and internal plans. Gateway generates the domain file, Jekyll bypass, and release marker. It owns activation of `gh-pages`, network retries, provider status checks, and public marker verification.

Application receipts use the Gateway `mprlab-lifecycle` contract. The application retains its release policy and artifact declarations. The local release scripts and their separate receipt contract are removed.

## Sync Contract

Sync assumes a valid Git repository and a configured, reachable remote with an existing default branch.
The remote is the authority for published history. The local checkout is a replaceable working copy.
File changes are the work. Sync preserves unpublished work, including changes held in local commits, before replacing local state.

The [sync contract](.mprlab/AGENTS.SYNC.md#sync-branch-selection) owns branch selection and GitHub publication outcomes.

- When the user specifies a branch, use that branch.
- Without a destination on the default branch, create a branch only for uncommitted changes or unpublished local commits.
- Without a branch argument on another branch, use the current branch.

Default-branch status adds no other special behavior. Branch names are identifiers. Sync pulls remote changes, merges pending work, commits the result, and pushes the selected branch.

GitHub publication is secondary. A rejected push preserves completed local work and the selected branch.
The command reports the rejection and suggests removal of branch protection or creation of a new pull request.
It restores invocation-owned stashes and completes local cleanup before it returns a nonzero exit code without `SYNCED`.
The rejection does not start rollback or count as successful remote publication.
If restoration or cleanup fails, Gix keeps completed commits and recovery snapshots and reports both failures through `SYNC_SWITCH_HANDOFF`.
I023 records the publication result and acceptance tests.

The CLI and the web audit workspace construct the same `branch.sync` task. This task always uses the strict sync transaction. Workflows use `branch.switch` for checkout preparation and capture or restore steps.

The stack planner resolves merged review bases for children without a pull request. Empty parents remain valid Git destinations.
Parent publication returns its outcome to the caller. A rejected prerequisite defers dependent publication while the selected child retains local work.
Pull request creation requires a file diff. Commit ancestry alone does not establish review work.

## Strict-Sync Conflict Resolution

`internal/branches/syncflow/merge_conflict_resolution.go` owns the operation-scoped merge transaction after Git reports unmerged paths. Marker-bearing files are first rendered through Git's diff3 conflict form, then parsed into ordered non-conflicting regions and explicit BASE/OURS/THEIRS conflict regions. Non-conflicting bytes remain local throughout resolution.

Before strict sync starts its own transaction, `strict_sync_preflight.go` lists the registered topology and resolves each live worktree's common Git directory. A worktree that already resolves to another live common repository is foreign-owned, so sync rejects it without rewriting either repository. Only a linked checkout whose canonical `.git` target is missing is passed explicitly to `git worktree repair`; strict sync then re-lists and revalidates the repaired topology. This reconnects existing linked checkouts after the primary repository moves without letting a copied primary repository take over a live sibling that still belongs to the original. A missing checkout remains prunable, and repair never removes a live directory. Ownership, repair, and validation failures stop with worktree and repository context. Preflight then resolves the exact per-worktree paths for `MERGE_HEAD`, `REVERT_HEAD`, `CHERRY_PICK_HEAD`, `rebase-merge`, `rebase-apply`, `BISECT_START`, and `sequencer`. Absence is the only idle administrative state. Present commit files must contain canonical commit identifiers, administrative directories must have the expected filesystem kind, and path, read, or validation failures stop sync. The same preflight inspects each index for unmerged entries, catching operator-owned conflicts such as a failed stash apply even when no administrative marker exists. This exact-path contract ignores ordinary branches or tags with marker-like names while detecting operator-owned merge, revert, cherry-pick, rebase, apply-mailbox, bisect, multi-command sequencer, and unmerged-index state in both the caller and adoptable siblings. After ownership-aware registration repair, preflight finishes before fetch, LLM access, or content, index, ref, checkout, or topology mutation and returns explicit recovery guidance.

Merged-review handoff is derived from forge state rather than local stack metadata alone. After the open pull-request lookup is empty, sync reads the selected branch's merged pull request without assuming its base, then follows each merged parent to its actual base. A surviving branch is considered merged only when the pull request's recorded head OID matches the fetched remote tip and the local branch has no local-only commits; a reused or advanced head remains active review work instead of inheriting historical merged state. When neither local nor remote ref survives, the immutable pull-request head OID remains the historical identity for continued traversal. An active open parent takes precedence over historical merged records; otherwise traversal continues even when matching merged remote refs still exist. The configured base or first parent with no later matching merged pull request becomes the single prompted handoff target. A visited-branch set rejects review-base cycles before checkout mutation, and dirty branches perform the merged-state lookup before commit generation.

The preflight plan identifies the caller and target sibling that need snapshots. `strict_sync_transaction.go` captures each touched checkout and commit. Its Git stash preserves the exact index, tracked contents, and untracked contents. The transaction owns a snapshot only after Git returns its backup object. An earlier failure finalizes previous snapshots without resetting unowned work.

The transaction journals only refs and worktrees it changes. Each successful Git command updates the expected ref value. Sibling adoption commits locally and defers publication to the target push. A local operation failure before publication starts bounded rollback with a cancellation-independent context. Rollback clears Gix-owned conflict and index state. It restores journaled refs only when they still match the expected value. It recreates adopted worktrees, restores mutated snapshots with `--index`, and removes only owned stashes.

Rollback does not change unrelated refs or worktrees. An unexpected ref change stops cleanup before outside work is overwritten. Completed restoration reports `SYNC_SWITCH_ROLLBACK`. Failed restoration retains recovery objects under `SYNC_SWITCH_HANDOFF`. A GitHub push rejection does not start this rollback.

Dirty commits establish checkout and index ownership before they prepare each file group.
Gix holds the canonical index lock and prepares the selected changes in a private index.
It records the expected index contents from that private result, then verifies that the live checkout and index remain unchanged.
Gix replaces the live index with the prepared index and checks it against the recorded expectation.
An outside reset, partial index change, or unrelated staged file cannot become the accepted checkpoint.
A group whose contents already match the destination needs no commit or model request.

Each model request describes only its selected diff source.
An empty staged or worktree diff returns `ErrNoChanges`, even when unrelated pending files exist.
The internal `all` source retains complete pending status for branch-name generation.
Binary changes and empty-file additions remain valid changes.

The checkpoint includes the active checkout, `HEAD`, index path, semantic index entries, intent-to-add state, and resolve-undo records.
Sync retains literal filename bytes from Git status and passes paths with literal pathspec semantics. The web commit action prepares one private index before it requests a commit message. It commits that snapshot after checking checkout and index ownership. Changes made to worktree files during the provider request remain in the worktree.
Gix verifies this checkpoint after the model request through a bounded context that remains available after cancellation.
Before commit, Gix holds the canonical index lock, checks ownership, and commits the verified index through `GIT_INDEX_FILE`.
Ownership loss retains outside work and transaction snapshots and emits `SYNC_SWITCH_HANDOFF`.
Gix then stops before commit, push, reset, clean, or rollback.

Strict-sync pushes request Git's porcelain status. An actual remote ref creation, update, or deletion marks the Git publication boundary. An up-to-date push does not change the remote. A GitHub push rejection preserves completed local work and does not start rollback. A malformed successful response cannot prove whether the remote changed. It enters the published handoff contract. Successful pull-request creation also marks publication.

After publication, a local operation failure preserves the checkout and any owned recovery stash. The transaction removes internal snapshots when safe, reports `SYNC_SWITCH_HANDOFF`, and withholds `SYNCED`. This local failure path does not apply to a GitHub push rejection alone.

`strict_sync_stash.go` restores an explicit `--stash` by exact object identifier with `--index`. An unmerged apply uses the bounded semantic resolver with commit completion disabled. Git does not restore the index after an unmerged apply, and it leaves cleanly merged paths staged. After resolution, `strict_sync_stash_projection.go` verifies the remaining untracked files, applies the original staged changes to the destination tree, and restores the resulting index. Success requires a validated apply, removal of the exact stash, and transaction finalization.

During stash restoration, `merge_conflict_resolution.go` records each file without an accepted resolution and continues with the next file. After a provider failure, it makes no more provider requests. One `git reset` then restores the index for all other paths and keeps the unmerged entries of the recorded files. `restoreStrictSyncStash` returns `strictSyncStashConflictError` only after that restoration completes. If the last restoration returns this error, the transaction removes its internal snapshots, keeps the stash, and reports `SYNC_SWITCH_HANDOFF`. If the last restoration fails after publication or with this error, the transaction compares the caller snapshot with the remaining stash. It keeps and reports the snapshot when the two differ. After a rejected push, it keeps all snapshots. An intermediate restoration, an operation failure, or a cancellation uses the normal rollback or publication boundary.

Gix resolves identical sides and changes on one side directly. Text conflicts without markers require an explicit file selection from BASE, OURS, and THEIRS. The model returns `GIX_MERGE_SELECT_OURS` or `GIX_MERGE_SELECT_THEIRS`. Gix applies that exact source file or its deletion. Binary conflicts stop with an explicit error before model access.

Symbolic link conflicts, single-stage conflicts, and base-only conflicts require an explicit Git resolution of linked paths. The transaction restores the local state before publication.

`merge_conflict_issue_collisions.go` separates independent new records before conflict-region parsing. In `ISSUES.md`, a shared identifier absent from BASE denotes separate records when their titles differ. The title comparison excludes priority and dependency fields. Gix keeps the local identifier and assigns the incoming record the next number in its section. Allocation includes all three tracker versions and adjacent `ARCHIVE.md`. The recurring suffix stays present. Gix updates identifier references throughout the incoming tracker and runs `git merge-file --diff3` with that version. Existing BASE identifiers keep their identity through title edits.

`merge_conflict_plan.go` constructs the current merge plan. Exact line changes define the edit scope. Identical and unilateral changes become fixed pieces. Overlapping changes become numbered decision blocks. Canonical issue fragments use identifiers to preserve independent records and their source order. Conflicting record order uses line-based decision blocks.

The model returns strict JSON decisions for those blocks. OURS and THEIRS copy exact source bytes. A combined block supplies explicit content, including an empty string for deletion. Gix constructs fixed pieces locally and records each change disposition. Unknown blocks, duplicate decisions, source rewrites, and conflict markers fail at the response boundary.

`merge_conflict_plan_resolution.go` separates decisions from semantic audits. Every candidate requires approval against the original source context. Rejection returns a reason, then a new decision request. Repeated rejected content stops early. An audit cannot alter fixed content. If fixed changes need a wider edit scope, the resolver reports unresolved intent. For a region without decision blocks, `merge_conflict_evidence.go` first verifies that the merge created the reported defect.

`merge_conflict_context.go` supplies complete small files and contextual source excerpts from large files. Issue excerpts include complete affected records. Missing or ambiguous excerpt locations supply the complete source.

Initial destination excerpts have a separate 32,768-byte budget. Larger spans supply at most 16,384 bytes per boundary, with exact Unicode text and explicit truncation flags. Omitted text remains intact in the local result. A model context request expands all three source files and both destination spans once. The four-request budget includes context expansion and audits.

`merge_conflict_validation.go` checks complete assembled files before staging. Go, JSON, and YAML use their parsers. A syntax error passes when one source already fails the same parser. Issue trackers reject duplicate identifiers. The local checks establish syntax, source accounting, and edit scope. The semantic audit establishes the model's assessment of intent. The [conflict contract](docs/merge-conflicts.md) defines the separate test gates.

Each candidate or audit request uses one provider round. Each provider has one configured request timeout. A provider round with no response stops semantic repair. Transport and authentication failures never become model feedback. Provider clients own separate typed request retries. Direct OpenAI empty-response recovery stays inside its provider request. The LLM Proxy client preserves sanitized typed HTTP status and stable error-code data. Its HTTP boundary removes the credential query from transport errors. One `ConnectionSession` per command run is shared by all LLM clients of that run. It moves a connection that did not respond behind the other connection.

Gix creates the merge commit only after every reconstructed file is staged and Git reports no unmerged paths. Gix first checks the complete staged index for new whitespace errors. If that check fails, Gix checks each staged path against both merge parents. A path passes when each whitespace error comes from one parent. A whitespace error that is new to both parents causes rollback. Candidate rejection reaches rollback after the semantic ladder is exhausted. Provider-round failure, caller cancellation, and unrecoverable Git or filesystem failure immediately enter the same recovery boundary. No additional safe candidate is possible after these failures. The merge abort and local-state restoration use bounded cleanup contexts before publication. Post-publication failures preserve forward recovery state instead of reporting a remote rollback.

## Workflow Task Operations

Declarative repository tasks are layered across dedicated modules inside `internal/workflow`:

- `task_parser.go` converts YAML/JSON options into strongly typed `TaskDefinition` values (files, actions, commit metadata, pull request templates, safeguards, and optional LLM configuration).
- `task_plan.go` renders templates against repository + environment data, plans file writes/actions, and records the resulting DAG as `taskPlan` instances that report intent through the structured reporter.
- `task_execute.go` applies the plan: it evaluates safeguards, guards against dirty worktrees (respecting per-task overrides), manages branch checkout/push lifecycles, executes task actions, and emits structured events only (no `fmt.Fprintf` calls).
- `task_operation.go` stitches the lifecycle together so the workflow executor can run the parsed tasks across every discovered repository.

This separation keeps parsing/templating logic pure, isolates Git/GitHub side effects, and guarantees that every user-facing log flows through `shared.StructuredReporter`, which now also records per-stage durations for telemetry and CLI summaries. Audit-mode consumers (for example `gix audit`) set `Dependencies.DisableWorkflowLogging` so the executor instantiates reporters that write to `io.Discard`, preserving the selected raw audit report output for integration tests.

### Workflow Runtime Variables

`gix workflow` (and embedded presets such as `license` or `namespace`) accept runtime variables via `--var key=value`, `--var-file path.yaml`, and configuration defaults. The CLI normalizes keys, merges them (configuration → var-files → CLI flags), and passes the resulting map through `workflow.RuntimeOptions`. The executor seeds those variables into `Environment.Variables` before any task plans execute, marking them as user-provided so downstream actions (for example, LLM `capture_as`) cannot overwrite them. Captured values can still populate new keys or override previously captured ones, but seeded entries always win, ensuring preset templates always honor operator-specified values.

## Command Surface

The Cobra application (split across `cmd/cli/application_bootstrap.go`, `cmd/cli/application_commands.go`, and `cmd/cli/application_config.go`) initialises the root command and nests feature namespaces below it (`audit`, `repo`, `branch`, `commit`, `workflow`, and others). Each namespace hosts subcommands that ultimately depend on injected services from `internal/...` packages. Commands share common flag parsing helpers (`internal/utils/flags`), prompt utilities, and the central dependency builder from `pkg/taskrunner`.

- `cmd/cli/repos` registers multi-command groups such as `folder rename`, `remote update-to-canonical`, `prs delete`, and `files rm/replace/add` (history purge plus file seeding).
- `cmd/cli/repos/release` contains the `release` tagging workflow.
- `cmd/cli/changelog`, `cmd/cli/commit`, and `cmd/cli/workflow` expose focused entrypoints for changelog generation, AI-assisted commit messaging, and workflow execution.
- `cmd/cli/default_configuration.go` houses the embedded default YAML used by `gix init`.
- `cmd/cli/workflow/presets` embeds reusable workflows (for example, license distribution and namespace rewrite) so direct commands and the `workflow` command share identical task graphs.
- `internal/licenses` owns the canonical embedded license bundles. The reviewed fleet boundary lives in `configs/licensing/fleet.json`, while `scripts/licensing/license_rollout.py` verifies live GitHub drift, resolves each default branch to one immutable commit, pins every isolated sparse clone to that inspected commit, and validates any deterministic rollout draft against the same base, one canonical commit, and the exact rendered bundle before `configs/license-rollout.yaml` creates or skips pull requests.

All commands accept shared flags for log level, log format, previews, repository roots, and confirmation prompts. Validation occurs in Cobra `PreRunE` functions, aligning with the confident-programming rules in `.mprlab/POLICY.md`.

## Domain Packages

Each feature area resides in `internal/<domain>` and exposes structs with methods instead of package-level functions. The primary packages are:

- `internal/audit`: Repository discovery, metadata reconciliation, terminal-width-responsive table reporting (with Unicode-aware truncation and a field/value layout when a grid cannot fit), CSV/HTML full-value export, and CLI integration (`internal/audit/cli`).
- `internal/branches`: Branch maintenance commands (`sync`, `refresh`, default promotion) and supporting adapters.
- `internal/changelog`, `internal/commitmsg`: Generators that transform Git history and staged changes into formatted text.
- `internal/repos`: Subpackages for repository workflows:
  - `dependencies`: Dependency resolution for discovery, filesystem, Git, and GitHub integrations.
  - `discovery`: Filesystem scanning for Git repositories.
  - `filesystem`: Filesystem abstractions used by rename/history flows.
  - `history`: Wrapper around git-filter-repo operations for `rm`.
  - `prompt`: End-user confirmation and message formatting.
  - `protocol`, `remotes`, `rename`: Operations that update remotes, protocols, and directory names.
  - `shared`: Shared interfaces (Git executor, GitHub resolver, repository manager).
- `internal/packages`: GitHub Packages retention workflow including GHCR API clients.
- `internal/releases`: Annotated tag creation and push orchestration used by `release`.
- `internal/web`: Embedded repository browser, typed audit API, and reviewed operation execution.
- `internal/workflow`: YAML/JSON workflow runner, step registry, and execution environment.
- `internal/execshell`, `internal/gitrepo`, `internal/githubcli`: Adapters for running Git commands, interacting with repositories, and resolving metadata through the GitHub CLI.
- `internal/utils`: Logging factories, command flag helpers, filesystem path utilities, and repository root deduplication.
- `internal/ghcr`, `internal/version`, `internal/migrate`: Specialized helpers for GHCR interactions, version embedding, and repository migration flows.

External integrations (for example, Git/GitHub shells and GHCR APIs) are isolated behind interfaces, enabling injection of fakes or mocks in tests.

## Workflow Runner and Step Registration

The workflow command consumes declarative YAML or JSON plans describing ordered actions. `internal/workflow` resolves steps into concrete executors registered through `internal/repos/dependencies` and other domain services. Discovery of repositories, confirmation prompts, and logging contexts are reused across steps to minimise duplicate code.

- Workflow steps call domain executors such as `folder rename`, `remote update-protocol`, `tasks apply`, and audit report generation.
- Additional utilities (for example, template rendering or safeguards) live alongside the executors so they can be reused across CLI and workflow entrypoints.
Each workflow step enforces previews and respects the global confirmation strategy. Discovery and prompting are shared with direct CLI invocations so adopters can migrate between ad-hoc and scripted automation without rewriting plumbing.

## Configuration and Logging

Configuration is decoded from exactly one `config.yml`. The search order is:

1. Explicit `--config` path, if provided.
2. `/etc/gix/config.yml`.
3. `$HOME/.gix/config.yml`.

When neither discovered file exists, gix offers to create `$HOME/.gix/config.yml`. `gix init` performs that user-level initialization directly; `gix init --system` writes `/etc/gix/config.yml`. Gix does not discover working-directory files, merge layers, accept `.yaml` aliases, or bind `GIX_*` environment overrides.

The loader uses one strict YAML decode into the typed application configuration and rejects unknown fields. It then expands `${NAME}` placeholders in decoded string values from the process environment inherited when gix starts. Substituted text remains literal content even when it contains YAML-significant quotes, backslashes, newlines, colons, or hash characters. The loader never reparses a generic YAML map through a second schema system, and it never searches for or parses `.env` files; literal configuration values pass through unchanged. The top-level `llm` block defines complete `openai` and `llm_proxy` connection profiles shared by message, changelog, sync, workflow-task, and web helpers. Each profile owns its routing fields, endpoint, credential, and positive unique priority. Lower priority numbers run first, request failures continue to the next credentialed connection, and the first successful response wins. Completion-token budgets resolve through one strict chain: an operation command value overrides the selected provider profile, and a missing provider value inherits top-level `llm.max_completion_tokens`. The global value is required and positive; `gix init` writes 4,800 as the single generated default, and code contains no numeric completion-token policy. Request builders leave an absent command budget unset so the selected connection retains its resolved value. After direct OpenAI exhausts its normal retries with the typed empty-response error, its adapter repeats the same resolved request for one recovery cycle. Authentication, HTTP, transport, and cancellation errors bypass recovery; a failed recovery joins its cause with the original empty-response exhaustion. When every connection fails, the workflow boundary preserves the complete joined ordinary error so each connection name and transport cause remain visible; typed repository `OperationError` joins still split into their independently coded structured events. Standard Go error traversal remains available through the returned joined cause. An empty interpolated credential disables that connection, but at least one connection must remain active. Operation-specific selections can override `llm_proxy.provider` and `llm_proxy.model`; endpoints, credentials, and connection priority stay in the top-level profiles. Logging relies on Uber's Zap; format is configurable (structured JSON or console) through a flag or configuration.

The `workflow` command is special-cased: without a positional configuration, it executes the typed top-level `workflow` block produced by that single application-config decode rather than reopening the selected file. It uses a YAML formatter that emits machine-friendly step summaries (one per repository) and prints a final end-of-run summary line. Non-workflow commands continue to use the existing human-readable console logging format.

## Local Web Workspace

`gix web` starts the local browser workspace. `cmd/cli` supplies repository discovery, checkout details, audit inspection, and operation implementations. `internal/web` owns the embedded UI and HTTP resources. The CLI announces the URL after the listener binds. The browser renders folder listings while the full catalog loads. Selecting a checkout reads its local state. Entering Audit starts inspection. The default bind is `127.0.0.1:8080`. Keep a non-loopback bind inside a trusted network boundary because it exposes the workspace's repository actions.

The operation planner resolves folder discovery into a fixed list of exact checkouts. An explicit checkout selection verifies each root directly. The origin protocol planner derives each proposed URL through the same protocol package used by the CLI and audit. It records the checkout identity and origin configuration in the server. Apply checks these values before invoking the conversion. Audit remediation uses the exact-checkout workflow entry point and refreshes the same checkout after each action.

The HTTP server serializes reviewed plans and audit remediation batches through the same operation service. It records each checkout result and replays requests with the same idempotency key and content. Operation records last for the server process. Cancellation stops dispatch of pending items. See [the local web workspace guide](docs/web-audit-workspace.md) for routes and action requirements.

## Workflow configuration example

The example below matches the configuration used in the documentation tests. It demonstrates how CLI defaults and workflow steps can share anchored maps so one file drives both direct commands and declarative workflows.

```yaml
# config.yml
common:
  log_level: error
  log_format: structured

github:
  credential: "${GH_TOKEN}"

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

operations:
  - command: ["audit"]
    with: &audit_defaults
      roots:
        - ~/Development
      debug: false

  - command: ["packages", "delete"]
    with: &packages_retention_defaults
      # Retention is explicit at invocation time: gix packages delete --keep 3
      # package: my-image  # Optional override; defaults to the repository name
      base_url: "https://api.github.com"
      credential: "${GITHUB_PACKAGES_TOKEN}"
      roots:
        - ~/Development

  - command: ["prs", "delete"]
    with: &branch_cleanup_defaults
      remote: origin
      limit: 100
      roots:
        - ~/Development

  - command: ["remote", "update-to-canonical"]
    with: &repo_remotes_defaults
      assume_yes: true
      owner: canonical
      roots:
        - ~/Development

  - command: ["remote", "update-protocol"]
    with: &repo_protocol_defaults
      assume_yes: true
      roots:
        - ~/Development
      from: https
      to: git

  - command: ["folder", "rename"]
    with: &repo_rename_defaults
      assume_yes: true
      require_clean: true
      include_owner: false
      roots:
        - ~/Development

  - command: ["workflow"]
    with: &workflow_command_defaults
      roots:
        - ~/Development
      assume_yes: false

  - command: ["default"]
    with: &branch_default_defaults
      debug: false
      roots:
        - ~/Development

workflow:
  - step:
      command: ["remote", "update-protocol"]
      with:
        <<: *repo_protocol_defaults

  - step:
      command: ["remote", "update-to-canonical"]
      with:
        <<: *repo_remotes_defaults

  - step:
      command: ["folder", "rename"]
      with:
        <<: *repo_rename_defaults

  - step:
      command: ["default"]
      with:
        <<: *branch_default_defaults
        targets:
          - remote_name: origin
            target_branch: release
            push_to_remote: true
            delete_source_branch: false

  - step:
      command: ["audit", "report"]
      with:
        output: ./reports/audit-latest.csv
        format: csv
```

Package retention is supplied at the command boundary, for example `gix packages delete --keep 3`. Gix first snapshots and validates every package-version page, then preserves the newest requested count by `created_at` and deletes all older tagged or untagged versions.

## Reusable Packages

`github.com/tyemirov/utils/llm` contains reusable client abstractions for LLM-backed features such as commit message and changelog generators. The package exposes an interface-based design so that other programs can reuse the same client without duplicating API plumbing. `pkg/taskrunner` hosts the shared workflow dependency resolver and task-runner adapter used by CLI commands and tests to consistently wire Git, GitHub, filesystem, and confirmation collaborators.

## Testing Strategy

Domain packages rely on table-driven unit tests using injected fakes for Git, GitHub, and filesystem interactions. Integration coverage lives under `tests/`, where high-level flows execute through the public CLI surfaces to ensure behavior matches the documented commands. Most tests use only temporary directories from `t.TempDir`. Sync and audit tests also create folders in the home directory, such as `gix-sync-merged-branch-*`, and remove them when the test ends. A stopped run leaves these folders.

The complete integration suite runs only inside `make ci`, and `make ci` runs only inside delivery.
During development, use `make test-slow` with a `-run` filter that selects the affected tests.
The `test-slow` target runs at most four tests at the same time.
Test groups for sync, audit, discard, default-branch, and workflow commands use separate repositories, request logs, configurations, and local provider fixtures.
They can run at the same time. All other tests run one after another before this group starts.
Live provider evaluation remains a separate qualification step.

Documentation tests in `docs/readme_config_test.go` ensure the workflow configuration referenced above stays in sync with the executable configuration loader.
