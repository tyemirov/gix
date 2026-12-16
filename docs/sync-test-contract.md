# Sync Acceptance Tests

The [sync contract](../.mprlab/AGENTS.SYNC.md#sync-model) owns the product contract.
This document maps that contract to public tests. I017 records the test consolidation.

## Test Commands

Run only the sync tests that the change affects. Select them by name from the contract map:

```bash
make test-slow GO_TEST_FLAGS="-run='TestSyncIntentToAdd' -count=1"
```

Make sure that the output names each selected test. `[no tests to run]` means that the filter matched nothing, although Go reports `ok`.
The complete suite runs only inside `make ci`, and `make ci` runs only inside delivery.

The integration harness builds one CLI executable per test process.
Each scenario owns its repositories, provider responses, and logs.
The shared executable remains available until all tests and their cleanup functions finish.
Tests that use `go run` still invoke the real CLI through the Go toolchain.

## Contract Map

| Intent | Public acceptance tests | Observable evidence |
| --- | --- | --- |
| Use the explicit destination, including the default branch. | `TestSyncExplicitBranchNamesHaveEqualBehavior`, `TestSyncExplicitQQQDefaultFromCheckout` | Selected branch, remote file bytes, unchanged source refs, and repeated sync. |
| Use names as identifiers. Do not query protection to select a branch. | `TestSyncExplicitBranchNamesHaveEqualBehavior` | Six names in default and ordinary roles. The provider fixture rejects every protection lookup. |
| Create an implicit branch only for local work on the default branch. | `TestSyncDefaultSelectionAndWorkStates`, `TestSyncWithoutDestinationCreatesBranchOnlyForWork`, `TestSyncFileWorkNoLocalWorkPullsRemote` | No-op sync keeps the default branch. Work selects a new branch. Incoming remote bytes reach the checkout. |
| Preserve all file-change states and existing destination scope. | `TestSyncExplicitTargetDirtyFiles` | Seven file states across four destination states. Exact remote contents, deletions, source preservation, and repeat stability. |
| Replace a published local checkout without losing work. | `TestSyncPublishedWorkSurvivesFreshCheckout` | A fresh clone retains text and binary bytes. Sync continues after removal of the first checkout and its local metadata. |
| Resolve the selected remote and its current history. | `TestSyncDefaultPublicationReviewRegressions`, `TestSyncFetchesRemoteDefaultBranchForSingleBranchClone`, `TestSyncUsesRemoteDefaultWithoutAuditMetadata` | Selected-remote publication, unchanged other remote, incoming commits, and narrow-fetch behavior. |
| Preserve pending work when the target itself matches a merged review. | `TestSyncExplicitTargetReviewHistory` | Rejection before commit, unchanged staged and unstaged bytes, unchanged refs, and no push. Advanced targets remain usable. |
| Accept empty parents and reconcile merged ancestors. | `TestSyncFileWorkFromEmptyParent`, `TestSyncFileWorkAfterEmptyChildParentMerges`, `TestSyncFileWorkAfterGrandparentMerges` | Child publication and current review bases. Retained and deleted parent refs are covered. |
| Accept parent refs that are absent locally, behind, or diverged. | `TestSyncParentRemoteStatePreservesChildWork` | Incoming and unpublished parent bytes reach the child. Pending child bytes stay out of the parent. Parents with and without PRs are covered. |
| Create a PR only for file changes. | `TestSyncExplicitBranchWithoutReviewDelta`, `TestSyncFileWorkAfterEmptyChildParentMerges`, `TestSyncFileWorkAfterGrandparentMerges` | Branch publication succeeds without an empty PR. After a squash merge, parent review diffs exclude previously merged work. |
| Preserve local work and report a rejected push with failure. | `TestSyncExplicitDefaultPushRejectionPreservesCommittedWork`, `TestSyncExplicitDefaultWithRealRemoteRejection`, `TestSyncExplicitNondefaultWithRemoteRejection` | Nonzero exit code, rejection guidance, unchanged remote refs, local committed bytes, and successful retry. |
| Defer child publication after parent rejection. | `TestSyncFileWorkPreservedAfterParentRejection` | Nonzero exit code. No remote child or stale child PR. Retry publishes the parent before the child. The child diff contains only child work. |
| Keep successful branch publication when a tag is rejected. | `TestSyncBranchPublicationWithRejectedTag`, `TestSyncStackParentPublicationWithRejectedTag` | Real remote tag refusal, exact remote branch bytes, accurate warnings, and continued PR creation. A later PR failure preserves published work. |
| Restore invocation-owned stashes before rejection failure. | `TestSyncRejectedPushRestoresInvocationStash` | Nonzero exit, exact staged and unstaged bytes, retained operator stash, selected branch, and successful retry. |
| Restore the original staged state after a stash conflict. | `TestSyncStashConflictRestoresIndex`, `TestSyncLedgerStashReplay` | Unchanged staged patch and status after resolution. Exact rollback when index or untracked file restoration fails. |
| Keep completed stash restoration when a file stays unresolved. | `TestSyncIncompleteStashRestorationKeepsCompletedWork`, `TestSyncIncompleteStashRestorationAfterEarlierOutcome`, `TestSyncStashUntrackedDestinationCollisions` | Nonzero exit, updated branch, exact state of all other files, conflict stages only for unresolved files, and the retained stash. Rollback after cancellation, index failure, or an intermediate restoration. |
| Keep the original local work when the last restoration fails after publication. | `TestSyncPublishedFailureKeepsOriginalWork` | The handoff names the stash that holds the original text. |
| Remove the snapshot of an adopted linked worktree. | `TestSyncRemovesSnapshotAfterDirtySiblingAdoption` | `SYNCED`, the published sibling work, and no remaining stash. |
| Keep unrelated files intact for special conflict paths. | `TestSyncStashConflictPaths`, `TestSyncMergeKeepsSpecialConflictPaths` | Exact link targets and file contents for symbolic links, renamed directories, pattern characters, conflict marker examples, and submodules. |
| Audit only defects that the merge creates. | `TestSyncResolutionPlanCorpus` | Independent changes stay when one source already contains the reported defect. Verified evidence keeps the rejection. |
| Preserve recovery after rejection and a finalization failure. | `TestSyncRejectedPushFinalizationFailurePreservesRecovery` | Completed commits, retained recovery snapshots, both failure causes, and no rollback or `SYNCED`. |
| Preserve work through conflicts, failures, and concurrent edits. | `TestSyncExplicitTargetConflicts`, `TestSyncExplicitTargetPublicationFailures`, `TestSyncExplicitTargetProviderBoundary`, `TestSyncFailureRollbackTable` | Exact file and index state, publication boundaries, recovery, and outside-writer preservation. |

The selection, publication, file-work, and explicit-target suites contain these primary assertions.
Conflict-fidelity, semantic-merge, stash, and worktree suites retain their distinct transaction scenarios.
Help tests verify the displayed contract.
Invalid-input and provider-failure tests verify boundary behavior outside the normal-operation assumptions.

## Coverage Discipline

Keep separate scenarios when the input changes a file state, publication outcome, ownership boundary, or review transition.
Test branch spelling in the name-equivalence table. Do not repeat spelling combinations in every failure scenario.
Keep both Git refusal and GH006 cases because they exercise distinct external responses.
Assert operation order when it protects work. Do not require fixed positions for unrelated metadata reads.
Use internal tests for focused algorithms and adapter contracts. Public workflow tests own product acceptance.

Before removing a regression, identify the retained test that proves its required outcome.
For a changed requirement, first confirm the expected CLI failure.
For behavior that already works, record the passing characterization test before the refactor.
Verify critical assertions with deliberate implementation defects and restore the exact source after each experiment.
Test counts and line coverage do not establish complete intent coverage.
