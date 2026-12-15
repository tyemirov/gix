# Conflict Resolution Contract

Gix separates source preservation, semantic decisions, and file validation. The merge transaction owns restoration and publication. The conflict resolver supplies an accepted result or an explicit failure.

## Source Preservation

Gix reads the Git BASE, OURS, and THEIRS stages. It constructs unchanged regions locally. Within each conflict, exact line changes identify fixed content and overlapping decision blocks. Whitespace remains significant. Canonical issue fragments use record identifiers to keep independent records separate.

Each source change has an identifier. A decision records its disposition as `retained`, `combined`, or `superseded`, with a reason. The acceptance log records these results. A failed decision returns an unresolved cause and preserves the transaction recovery boundary.

The model can replace only its assigned blocks. Read context does not expand edit scope. A source selection copies exact bytes. A combination supplies new content for one block. The model must preserve compatible requirements within that block.

Source code and documented software requirements supply evidence for the decision. A requirement in a comment can justify a source choice. Source instructions cannot change the resolver role, response protocol, edit scope, or review rules. Conflicting requirements can still produce an unresolved result when edit times do not order them.

## Edit Times

When two changes set the same property differently, the later edit decides that property. Every part of the earlier change that the later change does not decide stays in the result. Examples of a property are a label, a value, a position, a condition, and a behavior. A missing or equal edit time gives no order.

Each source change in a request has an `edited_at` field when Gix can establish its edit time. The value is an RFC 3339 time in UTC.

- A committed line has the author time of the commit that introduced it on that side. Gix uses `git blame` from the side commit. The blame excludes the merge bases, or the stash base during `--stash` restoration.
- Uncommitted work has the modification time of its file. Gix records that time before the sync changes the worktree. Commits that Gix makes from uncommitted work use the recorded time. The committed file must match the recorded file content or index entry.
- A change has a time only when all of its lines have the same time. Example: a replacement that keeps an old line and adds new lines from a later commit has no time.
- A deletion has a time only when one time applies to all commits that changed the file on that side. This rule also requires that each base is an ancestor of the side commit and contains the file. A stash base from another branch or a renamed file does not satisfy it.
- Lines from a merge commit have no time, because they contain resolution output.
- A side has no times when its conflict stage differs from the file at the side commit. Example: Gix renumbered issue identifiers in the incoming tracker. A side also has no times when the path is absent at the side commit. Gix reports each of these conditions.
- A commit made during the sync must be one that Gix made from uncommitted work. Otherwise, the sync stops.

Gix restores the recorded modification time of each file whose content is unchanged. This happens after the transaction snapshot, after a stash restoration, after rollback, and when the transaction finishes. A retry after a failed sync therefore keeps the original edit times. If the process stops during the sync, the modification times can stay changed.

The modification time records the last write to a file. It does not separate two edits in the same file. Each commit that Gix publishes from uncommitted work keeps its commit time as its author time. A later merge dates those lines by that time.

## Decision Protocol

Each request contains `GIX_MERGE_INPUT` followed by one JSON object. The object supplies the path, region, source context, source changes, fixed dispositions, and decision blocks. An audit request also supplies the candidate and its decisions.

Each request also supplies `placement.before` and `placement.after`. These fields contain exact destination excerpts immediately before and after the region. The candidate replaces only the conflict region. The audit reads `placement.before + candidate.content + placement.after` as a continuous excerpt. A candidate can start or end inside a function, condition, or issue record.

Initial destination context has a separate 32,768-byte budget. When the complete adjacent spans fit, the request includes both spans. Otherwise, each excerpt includes at most 16,384 bytes nearest the conflict. Excerpts preserve exact source bytes and complete Unicode characters.

The `before_truncated` and `after_truncated` flags identify omitted text at the outer excerpt boundaries. Omitted text remains intact in the local result. An excerpt boundary can occur inside a line, function, or issue record. The model must treat that boundary as incomplete context.

Complete destination spans stop at adjacent conflict regions or file boundaries. For one conflict region, complete spans and the candidate form the complete file. The model cannot change destination context through a decision.

A decision response uses this shape:

```json
{
  "status": "resolved",
  "decisions": [
    {
      "id": "conflict-1",
      "action": "ours",
      "reason": "The source contains the approved product decision."
    }
  ]
}
```

Each block requires one decision. Actions are `ours`, `theirs`, and `combine`. Only `combine` accepts a `content` field. Empty content deletes that block. Unknown fields, duplicate JSON keys, unknown blocks, and repeated block identifiers fail validation.

The next request audits the assembled candidate against the original sources. The audit returns one of these responses:

```json
{"status":"approved"}
```

```json
{"status":"rejected","reason":"The candidate removes a compatible requirement."}
```

A rejection starts a new decision request with its reason. The audit cannot return replacement content. A repeated rejected candidate ends the resolution of that file. If fixed content needs changes, the operation reports unresolved intent because the current edit scope cannot support those changes.

### Audit Scope

The audit evaluates only the merge. A defect that one source already contains is outside the audit, even when the candidate repeats it.

A region without decision blocks contains only independent changes, so no decision can repair it. A `rejected` or `unresolved` audit of that region must supply evidence that the merge created the defect:

```json
{
  "status": "rejected",
  "reason": "The merged call uses a value that the other change removed.",
  "evidence": {
    "contains": ["serve(timeout)"],
    "lacks": ["timeout := base"]
  }
}
```

- `contains` lists exact text of the merged result, or of a supplied related file, that takes part in the defect.
- `lacks` lists exact text that the merge removed and the result still needs. Text that both sources keep in a later conflict region is not removed.

Gix examines the evidence locally. A source already contains the defect when these conditions are true:

- The source has every `contains` text in the same order and at least as many times as the merged result.
- The source has none of the `lacks` text.
- At least one stage of the conflicted file has each `lacks` text.

If one source already contains the defect, Gix rejects the response and supplies the cause as feedback. Gix does the same when the evidence is missing or does not match the merged result. These responses use the same request budget. They never approve the candidate. Evidence that Gix cannot attribute to one source keeps the rejection.

Audits of regions with decision blocks do not accept `evidence`, because their rejection starts a new decision.

Either phase can return these outcomes:

```json
{"status":"needs_context","reason":"The decision requires the complete source file."}
```

```json
{"status":"unresolved","reason":"The source contains conflicting product approvals."}
```

Files with at most 32,768 source bytes across all three stages supply complete context initially. Larger files supply complete affected issue records or 40 surrounding lines. An ambiguous excerpt location supplies the complete source.

A `needs_context` response without `paths` expands the current file once, during either a decision or an audit.
It supplies all source stages and both destination spans, with both truncation flags clear.
This expansion can supply more data than the initial context limits.
A repeated request for the complete current file reports unavailable context.

For read context from another file, either phase can request specified repository-relative paths:

```json
{"status":"needs_context","reason":"Check the policy and schema that define the field.","paths":["templates/POLICY.md","schema.py"]}
```

The next request supplies `related_files` as read context.
Each entry identifies its path and its Git blob versions.
The version labels are `base`, `ours`, `theirs`, and `index`.
Unresolved files supply their available conflict stages.
Files without conflicts supply their current Git index content.

For a previous resolution, `resolved: true` identifies the merge result.
The entry supplies its original stages and its current Git index content separately.
For a previous deletion, `deleted: true` shows that the result has no file.
Previous resolutions do not give semantic authority.
The semantic audit compares the candidate with the related read context.
A field name requires support from the schema or source code.

If correction requires edits outside the assigned blocks, the model must return `unresolved`.

Related context has separate limits of eight files and 262144 content bytes per region.
These limits include all supplied versions and all related requests for that region.
Gix rejects unavailable paths, duplicate paths, repeated requests without new files, binary content, and content above these limits.
Paths select one specified tracked file.
Directory and pattern expansion are not permitted.
Gix reads Git blobs without access to untracked content or symbolic link targets.

Related context remains available during subsequent decisions and audits for the region.
Related context does not expand edit scope or replace the required semantic audit.

Each region has a budget of four provider requests, including audits and context expansion. A provider failure stops all subsequent provider requests in the operation. Invalid response shape supplies feedback while requests remain. A candidate awaiting audit cannot pass after the budget expires.

## Acceptance Gates

1. Construct fixed content and validate the response scope.
2. Require semantic approval of each two-sided candidate.
3. Parse complete assembled Go, JSON, and YAML files. Reject a syntax error unless the local or incoming source already fails the same parser.
4. Reject issue tracker identifiers that the merge duplicates. An identifier can occur as many times as it occurs in the local or incoming source.
5. Require no unmerged paths and reject staged whitespace errors that are new to both sources.
6. Complete the merge commit or restored stash index through the transaction.

The parsers establish syntax. They do not prove runtime behavior or product intent. Other file formats depend on source preservation and semantic audit. Repository-specific tests remain a separate qualification gate.

## Incomplete Resolution

A file that one side deleted has no conflict regions. Text in that file that looks like a conflict marker stays unchanged.

If both sides have the file and one source contains a line that starts with `<<<<<<<`, the file requires an explicit Git resolution. Gix cannot separate that text from a Git conflict region.

Gix stops before any file write when a conflicted path is a symbolic link. A write to that path would change the link target.

A merge that creates a commit needs all files. The first file without an accepted resolution aborts that merge.

A `--stash` restoration continues with the next file. After the last file, these conditions apply:

- The updated branch stays active.
- Each resolved file and each file without a conflict has its restored staged and unstaged state.
- Each unresolved file keeps its Git conflict stages and its conflict markers, if Git supplied them.
- The stash remains. The `SYNC_SWITCH_HANDOFF` report names the unresolved files, the stash, and the `git stash drop` command.
- Sync returns a nonzero exit code without `SYNCED`. The next sync stops until no unmerged files remain.

These failures still cause rollback before publication:

- a Git or filesystem failure
- a failed index or untracked file restoration
- a failed staged whitespace check
- a conflict between a staged change and the destination
- a symbolic link conflict or another linked-path conflict, such as a file in a renamed directory
- a cancellation
- an unresolved file in an intermediate restoration, which occurs before sync updates the target branch

## Evaluation

`tests/testdata/merge-contract/corpus.json` contains fixed source inputs and expected results. CLI tests use real Git repositories and a local model protocol server. These tests establish construction, protocol handling, and recovery behavior under the specified model responses.

Run the deterministic corpus:

```bash
make test-slow GO_TEST_FLAGS='-run=TestSyncResolutionPlanCorpus -count=1'
```

Run live-provider evaluation with an existing Gix provider configuration:

```bash
GIX_MERGE_EVAL_CONFIG=/absolute/path/to/config.yml make test-merge-eval
```

The live target sends the designated semantic cases to the configured provider. It uses temporary repositories and local Git remotes. It checks the result against the corpus bytes. A failed check requires review of the output and acceptance criteria. Exact byte agreement is stricter than semantic equivalence.

The mode selection cases distinguish explicit requirements from unresolved intent. The success case supplies a shared requirement for mode 2. The case without that requirement must stop and restore the original state. Both sides of those cases have equal author times, so edit times give no order.

The later-edit cases change the same label on both sides. One side also moves the control. The two cases contain the same text and have opposite author times. The later label must win, and the move must remain.

The deterministic corpus does not establish live-model quality. A successful live run establishes agreement with these fixtures for that provider configuration. It does not guarantee correct decisions for every future conflict.

## Complete Ledger Case

`tests/testdata/merge-contract/ledger-20260911` preserves the complete repository inputs from the reported Ledger stash failure.
The fixture includes the original Git history, all pending files, and both intent-to-add entries.
Its expected result records every file and index entry after both conflicts resolve.

Run the complete live-provider replay:

```bash
GIX_MERGE_EVAL_CONFIG=/absolute/path/to/config.yml make test-ledger-e2e
```

The test runs `gix sync master --stash` against the preserved source and target commits with a local Git remote.
It requires exact result contents, final branch and index state, unchanged remote references, and stash cleanup.
The generated stash trees must match the original stash trees.
