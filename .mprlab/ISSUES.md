# ISSUES

Entries record newly discovered requests or changes.

Read `AGENTS.md`, `.mprlab/POLICY.md`, and relevant stack guides before implementing changes.

Format: `- [ ] [B042] (P1) {I007} Title`

- `[ ]` open, `[-]` taken, `[!]` blocked, `[x]` closed.
- Blocked issues (`[!]`) must include a `Blocked:` line in the body.

## BugFixes

- [x] [B140] (P1) Wait only once for an LLM connection that does not respond.
  Evidence:
  On December 22, 2026, LLM Proxy accepted connections and sent no response, while its `/healthz` endpoint returned `200`.
  Each `gix sync` LLM request waited for the full 60-second timeout before direct OpenAI received it. Gix did not report the change of connection.
  When both connections failed, the commit-message error showed the LLM Proxy credential in the request URL.
  Requirements:
  - Move a connection that does not respond behind the other connection for the rest of the run.
  - Share this state between all LLM clients of one run, and start each run with the configured priorities.
  - Try the unresponsive connection again when the other connection fails.
  - Report the first such move of each connection on stderr.
  - Remove the credential from LLM Proxy transport errors in every command.
  Validation:
  `TestSyncWaitsOnceForUnresponsiveLLMConnection` sent three LLM Proxy requests before the code change and one request after it.
  `TestMessageCommitOmitsProxyCredentialFromTransportFailure` found the credential in the output before the code change and passed after it.
  Unit tests cover failure classification, priority restoration, cancellation, concurrent requests, and notices.
  Resolution:
  All LLM clients of one run share one `ConnectionSession`. The LLM Proxy HTTP boundary removes the credential from transport errors.

- [-] [B139] (P1) {B117} Keep the complete integration suite inside delivery and inside its time limit.
  Evidence:
  On December 15, 2026, `make deploy` stopped because the integration suite reached the 10-minute limit of Go. No test assertion failed.
  About four minutes went to tests that ran one after another before the parallel tests started.
  `make test` also ran the complete suite, so each local `make test` and each pull request started it.
  Requirements:
  - Run the complete integration suite only inside `make ci`, and run `make ci` only inside delivery.
  - Run only unit tests in `make test` and in the pull-request workflow.
  - Run tests with separate fixtures at the same time, with the limit of four tests.
  - Keep all scenarios, assertions, and test deadlines.
  Validation:
  The changed tests run by name. The next authorized `make deploy` measures the time of the complete suite.

- [x] [B138] (P1) Correct the defects that the review of B135, B136, and B137 found.
  Evidence:
  The code review on December 15, 2026, reproduced these failures with real Git repositories:
  - A symbolic link whose name on disk differs only in case passed the link check, and Gix changed its target file.
  - A conflict marker example that both sources contain became a conflict region, and the model output replaced it.
  - A failure after publication dropped the only stash with the original local text.
  - Whitespace errors inherited from both sources in one file rolled back the complete sync.
  - Cleanup of an adopted linked worktree failed because adoption had removed its directory.
  - A conflict in a JSON file with comments stayed unresolved because the sources already failed the JSON parser.
  Requirements:
  - Examine the file system entry of each conflicted path.
  - Require an explicit Git resolution when a source of a two-sided conflict contains a conflict start marker.
  - Keep and report the caller snapshot when it differs from the remaining stash.
  - Reject only whitespace errors that are new to both sources.
  - Remove each internal snapshot through the caller repository.
  - Reject evidence for removed text that both sources keep in a later conflict region.
  - Report an issue renumbering only after the tracker has an accepted resolution.
  - Reject a syntax error only when each source passes the same parser.
  Validation:
  Each new regression case failed before the code change and passed after it.
  Resolution:
  The resolver, the evidence check, the syntax check, and the transaction cleanup now meet these requirements.

- [x] [B137] (P1) Protect unrelated files during conflict resolution.
  Evidence:
  The independent review of B136 on December 15, 2026, found two data loss cases that existed before B136.
  Gix wrote the resolution of a symbolic link conflict through the link and into its target file.
  Gix used a conflicted path as a Git pattern. A resolved deletion of `[id].tsx` also deleted pending edits in `i.tsx`.
  Requirements:
  - Stop before any file write when a conflicted path is a symbolic link.
  - Check out, examine, stage, and delete only the exact conflicted path.
  - Keep conflict marker examples in a file that one side deleted.
  Validation:
  The symbolic link, pattern, and marker example cases in `TestSyncStashConflictPaths` failed before the code change and passed after it.
  `TestSyncMergeKeepsSpecialConflictPaths` covers symbolic links and marker examples in merge commits.
  Resolution:
  The resolver examines all conflicted paths before the first model request. Its Git commands use literal paths.

- [x] [B136] (P1) Keep completed work when a stash restoration stays incomplete.
  Evidence:
  `gix sync master --stash` in mpr-ui stopped on one unresolved policy file on December 15, 2026.
  Gix rolled back the updated branch and 11 files without a conflict. `git stash`, `git pull`, and `git stash pop` kept them.
  Requirements:
  - Keep the updated branch, all other restored files, and the stash when a file has no accepted resolution.
  - Keep the Git conflict stages only for unresolved files, and keep the staged and unstaged state of all others.
  - Report the unresolved files and the stash through `SYNC_SWITCH_HANDOFF` with a nonzero exit code.
  - Roll back after an operation failure, a cancellation, or an incomplete intermediate restoration.
  Validation:
  All five initial CLI handoff cases failed before the code change.
  The final cases also cover cancellation, binary conflicts, sparse checkouts, rejected pushes, and earlier publication.
  Resolution:
  Stash restoration continues after an unresolved file and then restores the index for all other paths.
  Gix also keeps the caller snapshot if an earlier restoration in the same sync already resolved conflicts.

- [x] [B135] (P1) Limit the semantic audit to defects that the merge creates.
  Evidence:
  The same mpr-ui sync rejected a merge of independent changes in `.mprlab/POLICY.md`.
  The reported contradiction was between two texts that were both in the stash. No decision could repair it.
  Requirements:
  - Exclude defects that one source already contains from the audit.
  - Require evidence for a rejection of independent changes, and verify it against both sources.
  - Keep a rejection when the evidence does not identify one source. Never change a rejection into an approval.
  Validation:
  The new corpus case reproduced the rejection before the code change.
  The conflict corpus and the evidence unit tests passed. The live provider evaluation did not run.
  Resolution:
  The audit instructions now exclude existing defects. Gix returns incorrect evidence as feedback within the current request budget.

- [x] [B134] (P1) Use the FWD target-based manifest contract.
  Evidence:
  `make deploy` stopped on December 15, 2026, before CI. FWD v9.3.43 rejected the Gix manifest structure.
  FWD removed the `publications` catalog and the `publication` reference. A Pages site now requires its own `snapshot`.
  Requirements:
  - Declare the GitHub release and the Pages snapshot under `targets`.
  - Keep the `website-pages` binding, the release asset names, and the execution policy.
  - Replace YAML aliases with `lifecycle.defaults.polling`, because the FWD converter rejects aliases.
  - Align the deployment guide with the current Governor template.
  Validation:
  `make test-gateway` first reproduced the three structure errors for `release`, `publish`, and `deploy`.
  The FWD converter reported an equivalent result for all compared fields. The new manifest has the same content as its candidate.
  `make test-gateway` then passed with a copy of the FWD v9.3.43 runtime outside its installation.
  Production delivery remains a separate operator action.
  Resolution:
  The manifest uses the `artifacts` and `targets` catalogs.
  The operations, policy, results, and state keys are unchanged.

- [x] [B133] (P1) Restore the original Git index after a resolved stash conflict.
  Evidence:
  `gix sync master --stash` in PoodleScanner staged nine files that were unstaged before the sync on December 15, 2026.
  `.mprlab/ISSUES.md` had one conflict. Git does not restore the Git index when `git stash apply --index` conflicts.
  Gix restored the index only when an untracked file became a tracked path at the destination.
  A partly staged file became fully staged, so its staged selection was lost.
  The Ledger replay recorded this incorrect index as its expected result.
  Requirements:
  - Restore staged changes, unstaged changes, and intent-to-add entries after each resolved stash conflict.
  - Keep the conflict resolution in the worktree as an unstaged change.
  - Verify restored untracked files before Gix drops the stash.
  - Report a stash conflict as a stash restoration instead of a merge.
  Validation:
  The first five new CLI cases reproduced the incorrect index or the missing rollback before the code change.
  All seven final cases passed. They cover each pending file state, a file deleted at the destination, a staged change conflict, and both restoration failures.
  The expected Ledger index now comes from the target commit and the two intent-to-add entries. The Ledger replay passed.
  The first complete CI run failed because two existing stash cases also expected staged results.
  These cases now require the original status and the destination index content.
  `make ci` and `git diff --check` passed on December 15, 2026, after that correction.
  Resolution:
  After conflict resolution, Gix verifies the remaining untracked files and applies the original staged changes to the destination tree.
  Gix then restores that tree to the Git index.
  A modified file that the destination deleted becomes an untracked file when the resolution keeps it.
  A staged change that conflicts with the destination still causes rollback.

- [x] [B131] (P2) Keep Git index data during stash restoration.
  Evidence:
  The review of B130 found two restoration errors and a slow path scan.
  The Git index did not keep `skip-worktree` flags after an untracked file became a tracked path.
  With `diff.context=0`, a staged change between unchanged lines caused rollback.
  Requirements:
  - Keep sparse checkout data during Git index restoration.
  - Use fixed context for the patch.
  - Replace the Cartesian path scan with indexed prefix checks.
  Validation:
  Three new CLI cases reproduced the restoration errors before the code changes.
  The tests verify ordinary sparse checkout, a sparse index, and `diff.context=0`.
  The isolated benchmark uses 5,000 tracked paths and 40,000 untracked paths without collisions.
  The benchmark time decreased from 2.89 seconds to 4.1 milliseconds after the scan change.

  All 18 collision CLI cases and the focused path tests passed.
  `make ci` and `git diff --check` passed on November 11, 2026.
  The full CLI suite passed in 214.805 seconds.
  Governor and changed-prose checks passed.
  Resolution:
  `git read-tree -m` keeps sparse checkout data during Git index restoration.
  Stash patches use `--unified=3`.
  Path ancestors use a hash map. A sorted path list supplies prefix checks.

- [x] [B130] (P1) Restore untracked files that the destination tracks.
  Evidence:
  Hecate rejected `gix sync master --stash` because `master` contained three tracked paths with the same names as local untracked files.
  Git returned `already exists, no checkout` without an unmerged index.
  Requirements:
  - Merge these file contents through the existing conflict resolver.
  - Keep staged changes, unstaged changes, intent-to-add entries, and unrelated untracked files.
  - Keep the initial Git stash available until restoration succeeds.
  - Reject file and directory conflicts before restoration.
  Validation:
  The compiled CLI test first reproduced the reported error.
  All 15 new scenarios passed with the required file contents and unchanged remote references.
  The Ledger replay and existing intent-to-add tests passed.
  The focused Go tests and licensing tests passed.
  The separate code review found no remaining blockers.

  Final `make ci`, `make build`, and `git diff --check` passed on November 11, 2026.
  The complete CLI suite passed in 262.109 seconds.
  Governor and changed-prose checks passed.
  Resolution:
  `--stash` uses temporary Git objects to merge untracked files at destination tracked paths.
  The Git index keeps staged and unstaged changes separate.
  File and directory conflicts fail before file restoration.
  Symbolic link conflicts require an explicit Git resolution before the text resolver reads file contents.
  The event contracts for `SYNCED`, `SYNC_SWITCH_ROLLBACK`, and `SYNC_SWITCH_HANDOFF` are unchanged.

- [x] [B129] (P1) Use the Gateway v9 manifest contract.
  Evidence:
  Gateway v9 rejected the Gix manifest before deployment.
  The manifest used the obsolete root fields `resources`, `ci`, `defaults`, `operations`, `environment_file`, `inputs`, and `hosts`.
  B128 corrected only the lifecycle command names.
  Requirements:
  - Declare artifacts, publications, targets, and lifecycle policy through the current contract.
  - Preserve the release policy, five binary platforms, Pages destination, private inputs, and timeout values.
  - Validate the manifest through the installed Gateway decoder.
  Validation:
  All three lifecycle plan tests reproduced the reported rejection before the correction.
  All three plans execute the injected Ansible runner through Gateway v9 after the correction.
  The runner stops before production operations.
  The `make test-gateway` target uses the installed Gateway v9 package for these tests.
  The GitHub CI token cannot read the private Gateway release repository.
  The standard CI suite does not require that private package.

  GitHub CI passed after the test target correction on November 8, 2026.
  The changed prose has no mechanical language findings.
  Governor accepted the manifest structure but reported guide differences and absent local `up` and `down` targets.

- [x] [B128] (P1) Use the current Gateway lifecycle commands.
  Evidence:
  `make deploy` called `mprlab-gateway app-deploy`.
  Installed Gateway v9.0.0 rejected that command before deployment.
  Requirements:
  - Call Gateway `release`, `publish`, and `deploy` from the corresponding Make targets.
  - Preserve application root selection, executable selection, diagnostics, and command failures.
  - Reject the retired `app-*` command names in the integration fixture.
  Validation:
  All three lifecycle target tests failed with the reported command error before the Makefile correction.
  All three target groups and the Pages archive test passed after the correction.
  The tests verify executable selection, paths with spaces, diagnostics, and failure propagation.
  The deployment dry run selected `mprlab-gateway deploy --app-root`.
  Final `make ci` passed on November 7, 2026.
  Its integration suite completed in 199.617 seconds.

  The changed prose has no mechanical language findings.
  No production lifecycle operation ran.
  Resolution:
  Each lifecycle Make target now calls the Gateway v9 command with the same name.
  The fixture rejects the retired `app-*` command names.

- [x] [B127] (P1) Supply related source context during merge review.
  Evidence:
  Smith sync resolved a policy conflict, then stopped because the test review could not read that policy.
  Full-file expansion supplied only the three versions of the test file.
  Requirements:
  - Accept individual tracked file paths in a `needs_context` response.
  - Read related content from Git blobs.
  - Supply original conflict stages and previous merge results as separate read context.
  - Keep each previous resolution subject to review.
  - Keep the current edit scope, semantic audit, request budget, and rollback behavior.
  - Limit related context to eight files and 262144 content bytes per region.
  - Reject unavailable paths, repeated requests, binary content, and context above the limits.
  Validation:
  The three compiled CLI cases failed before implementation because the protocol rejected `paths`.
  The literal filename case failed before the parser correction.
  All 28 new CLI scenarios and the existing destination-context cases passed.
  Final `make ci` passed on November 6, 2026.
  Its integration suite completed in 207.766 seconds.

  `make build` and the local executable version command passed.
  The changed prose has no mechanical language findings.
  Resolution:
  Both model phases can request individual tracked files as read context.
  The resolver supplies Git blob versions and previous conflict stages without access to untracked files or symbolic link targets.
  The resolver preserves the edit scope, semantic audit, request budget, and rollback contract.
  Related context has a limit of eight files and 262144 content bytes per region.

- [x] [B126] (P1) Show correct pull request results after sync.
  Evidence:
  Gateway sync showed `(created)` for a branch with no file changes against `master`.
  The branch contained more commits, but its files were the same as the review base.
  GitHub had no pull request for that branch.
  Requirements:
  - Show a new pull request only after the GitHub command completes without an error.
  - Show the reason when an empty review diff prevents a pull request.
  - Record the branch publication result and the pull request result.
  - Continue child publication after empty parent publication completes without an error.
  - Show rejected pushes as failures.
  Validation:
  - Do CLI tests of new, local, remote, and equivalent branches.
  - Do tests of sync retries, new pull requests, empty parents, and rejected pushes.
  - Complete `make ci` and the architect review.
  Resolution:
  Sync records distinct results for unpublished branches, branch publication, and a new pull request.
  The completion message identifies pull request creation only after the GitHub command completes without an error.
  An empty review diff produces a reason after branch publication completes without an error.
  Completed validation:
  All seven empty-review CLI cases failed before the correction.
  The corrected cases, sync retries, incoming duplicate work, empty parents, and rejected pushes passed.
  The architect review found no source defects.

  The complete `make ci` passed on November 3, 2026.
  Its integration suite completed in 510.649 seconds.
  The changed prose passed its language review.
  The Governor check found existing differences in two unchanged guides and missing `make up` and `make down` targets.

- [x] [B125] (P1) Remove live dependencies from audit browser startup.
  Goal:
  Start the audit workspace without an external network connection and make browser CI deterministic.
  Evidence:
  The embedded page loads Wunderbaum code and styles from a CDN.
  The documentation browser test downloads shared assets during each run.
  Requirements:
  - Serve pinned tree assets from the embedded application.
  - Preserve the third-party licenses and source identities.
  - Use pinned fixtures for documentation browser checks.
  - Reject unexpected external browser dependencies.
  - Keep the existing browser deadlines and behavior assertions.
  Deliverables:
  The embedded workspace uses pinned Wunderbaum 0.14.1 code and styles with its license and provenance.
  Documentation browser tests use exact shared UI fixtures and reject unexpected external requests.
  The browser harness blocks external hostname resolution.
  CI includes fixture changes in both event filters.
  Validation:
  The denied-network regression failed before the asset change and recorded both CDN requests.
  The complete audit browser group passed without external dependencies.
  Denied-proxy documentation checks passed, including unknown-request rejection.
  The compiled binary served the local module, stylesheet, and license through HTTP.
  The complete local `make ci` passed, including the 253.169-second integration suite.
  GitHub CI passed for the parent and child source commits.
  The Governor check, whitespace check, and changed-prose review passed.
  Independent review found no remaining source defects.

- [x] [B124] (P1) Prevent blocked output capture in CLI tests.
  Evidence:
  The release CI command stopped after ten minutes in `TestApplicationConfigurationCliFlagOverridesScopes`.
  The test wrote debug output into a pipe before it read the output.
  Requirements:
  - Preserve the configuration selection checks.
  - Capture debug output without a pipe capacity limit.
  - Keep the current CI and Go test deadlines.
  Resolution:
  The test uses explicit input and output streams.
  The stderr capture helper uses a temporary file with automatic cleanup.
  Two scenarios verify root help and debug output larger than 250 KiB.
  Validation:
  The original test reproduced the blocked write with a 20-second diagnostic deadline.
  The changed test reproduced the blocked write before the capture helper correction.
  The configuration tests completed in 0.309 seconds after the correction.
  Independent review found no implementation defects in the capture correction.
  The complete `make ci` command failed after 230.867 seconds in the CLI package.
  Six browser tests stopped at their navigation or visibility deadlines.
  The documentation test could not download the pinned `mpr-ui.js` asset from GitHub.
  The documentation check and one browser test reproduced their failures in separate commands.
  A direct asset request also stopped before a connection was established.
  The earlier run did not establish the browser timeout cause.
  That Governor check could not retrieve the issue format from `issues-api.mprlab.com` because the request timed out.
  B125 removed the live asset dependencies that caused the remaining browser timeouts.
  The complete local `make ci` and both GitHub CI runs passed after the corrections.
  The current Governor check passed with its required external input.
  The correction preserves the existing CI and browser deadlines.

- [x] [B123] (P0) Examine the full release diff before version selection.
  Evidence:
  Gix supplies only the first 60,000 characters of the release diff to the model.
  A public contract change after that limit is absent from the supplied diff.
  Requirements:
  - Include each release change in evidence requests with fixed limits.
  - Keep file and diff context when a large change requires separate requests.
  - Limit source context requests to the exact release commits.
  - Stop version selection when evidence or a public contract impact remains unknown.
  - Stop version selection when the full analysis exceeds its request limit.
  - Select the highest public contract impact from all reviewed evidence.
  - Write the decision, source range, evidence, and failure reason in the Git directory.
  - Keep the current CLI version decision output contract.
  Validation:
  - Verify a public contract change after a large unrelated diff through the CLI.
  - Verify bounded Unicode fragments and source context across files.
  - Verify unresolved evidence, request limits, and provider failures.
  - Verify evidence records for successful and failed decisions.
  - Run the complete repository CI command.
  Resolution:
  Gix now includes all text diff fragments in evidence packets with fixed size limits.
  Candidate decisions and semantic audits can retrieve source context from the exact old and new commits.
  Unknown impact, binary evidence, invalid context, and exhausted limits stop version selection.
  JSON records preserve evidence, responses, findings, source identities, and successful or failed decisions.
  Evidence storage remains available after analysis cancellation.
  The CLI output contract remains unchanged.

  The large diff regression first selected a patch instead of the required major version.
  The corrected CLI regression and focused algorithm tests passed.
  Independent review found no remaining defects after the boundary corrections.
  The final `make ci` command passed. Its CLI suite completed in 203.855 seconds.

  Changed prose passed the language checker. Existing README findings and Governor drift remain unchanged.
  Files:
  - `.mprlab/ISSUES.md`, `.mprlab/TERMINOLOGY.md`, and `README.md`.
  - `cmd/cli/repos/release/next.go`, `evidence_record.go`, and `next_test.go`.
  - `internal/semverdecision/generator.go`, `generator_test.go`, `evidence.go`, and `context.go`.
  - `tests/release_evidence_integration_test.go` and `tests/release_version_integration_test.go`.

- [x] [B117] (P1) Complete CI before the test deadline.
  Evidence:
  The release CI command stopped at the ten-minute Go test deadline on 2026-09-12.
  It passed 150 test groups and skipped two live evaluators before the final group started.
  The Ledger replay and destination context tests passed.
  Requirements:
  - Keep all current test scenarios and their assertions.
  - Run sync tests with separate repositories and provider fixtures at the same time.
  - Run at most four integration tests at the same time.
  - Preserve the current test deadlines and plain `make ci` command.
  Validation:
  - Verify the final test separately before the test refactor.
  - Run the complete CI command.
  - Verify all regular CLI groups, including the complete Ledger replay.
  Resolution:
  - Enabled parallel execution for 87 sync test groups with separate fixtures.
  - The `test-slow` and `test-sync` targets limit execution to four active tests.
  - Preserved all test assertions, fixtures, and deadlines.
  - The final test passed separately in 0.49 seconds before the change.
  - Plain `make ci` passed. Its integration suite completed in 262.765 seconds.
  - All 151 regular CLI groups passed, including the complete Ledger replay and five destination context cases.
  - The new result contains every completed case from the failed release log and the previously unfinished final group.
  - Five focused groups passed with shuffled execution and the race detector.

- [x] [B116] (P2) Bound destination context in conflict requests.
  Evidence:
  A two-line conflict after 1 MB of unchanged text increased the first request from 6,571 to 1,117,622 bytes.
  A test provider with a 64 KiB input limit accepted the base and rejected the branch.
  Requirements:
  - Bound the initial destination context and preserve exact bytes next to each conflict.
  - Identify each omitted outer boundary without changing the local file result.
  - Expand destination context only after an explicit model context request.
  - Preserve the complete Ledger resolution and transaction recovery behavior.
  Validation:
  - Reproduce the failure through the CLI with a capped provider.
  - Verify large fixed spans before and after a conflict, including Unicode text.
  - Verify context expansion during decisions and semantic review.
  - Run the complete Ledger case with the configured live provider.
  Resolution:
  - Added a CLI regression that first failed with HTTP 413 from the capped provider.
  - Initial destination context now uses at most 32,768 bytes, with exact Unicode excerpts and explicit truncation flags.
  - An explicit context request expands both destination spans and all source stages during decisions or review.
  - Five new CLI cases passed. Initial requests stayed below 47 KB with a 64 KiB provider limit.
  - All 23 deterministic corpus cases and the complete Ledger CLI replay passed.
  - The complete Ledger case passed with the live provider in 142.35 seconds.
  - The original Ledger checkout still matches all 110 input files, index entries, status, and its source commit.
  - Validation passed formatting, static analysis, package tests, licensing tests, and `make build`.
  - The full CI command reached 350 seconds after 102 CLI groups completed. A bounded continuation completed the remaining 51 groups.
  - All 151 regular CLI groups passed. The default test command skipped both live evaluators.

- [x] [B115] (P1) Distinguish software requirements from resolver instructions.
  Evidence:
  The live mode selection test rejected a shared deployment requirement on 2026-09-12.
  The model interpreted the source-data rule as a prohibition on evidence from comments.
  Requirements:
  - Use documented software requirements as evidence for conflict decisions.
  - Reject source instructions that change the resolver protocol, edit scope, or review rules.
  - Keep an unresolved result when the evidence cannot establish intent.
  Validation:
  - Verify the documented mode requirement with the configured live provider.
  - Verify refusal and rollback when that requirement is absent.
  Resolution:
  Shared prompts use documented software requirements as evidence and reject instructions that change the resolver rules.
  Live tests confirm required mode selection, unresolved intent, and rejection of source instructions.
  All seven live cases pass. The complete local suite passes in bounded runs.

- [x] [B114] (P1) Review conflict candidates with their destination context.
  Evidence:
  Ledger sync rejected a health function on 2026-09-11 because the audit treated a conflict fragment as a complete function.
  The success response and closing brace remained in the fixed text after the conflict.
  Requirements:
  - Supply the exact fixed text before and after each conflict region.
  - Define candidate content as the replacement for that region only.
  - Keep the model edit scope within the assigned decision blocks.
  Validation:
  - Verify the Ledger case through the CLI with both source orientations.
  - Verify distinct destination context for multiple conflict regions.
  - Preserve rollback after a semantic rejection.
  - Verify an explicit mode requirement and an unresolved mode selection with the live provider.
  Resolution:
  Each request supplies exact fixed text before and after its conflict region. The candidate remains a region replacement.
  Six CLI cases verify both source orientations, multiple regions, stash restoration, and rejection rollback.
  The reduced Ledger case passes with the configured live provider. All 23 deterministic corpus cases pass.
  The full CI command reached its 350-second limit without test failures. A second run completed the remaining CLI tests.

- [x] [B111] (P1) Preserve significant whitespace during conflict decisions.
  Evidence:
  The validator accepted Python calls moved outside a condition through indentation changes.
  Requirements:
  - Preserve source whitespace during exact construction.
  - Require semantic review for combined content.
  - Verify the condition remains effective in the accepted corpus result.
  Resolution:
  Exact source selections preserve whitespace. Every two-sided candidate receives an audit of its original context.
  The Python corpus result keeps both calls inside the condition.


- [x] [B112] (P1) Keep each semantic source alternative available.
  Evidence:
  The validator excluded `Allow uploads.` when the other source said `Allow uploads only for admins.`
  Requirements:
  - Use explicit semantic decisions between alternatives.
  - Keep word counts outside the acceptance rules.
  Resolution:
  Both source alternatives remain available. The corpus selects the shorter policy after a separate audit.


- [x] [B113] (P1) Combine compatible requirements in one issue.
  Evidence:
  One source required encrypted exports. The other source required signed exports.
  The source-selection contract rejected the result that contained both requirements.
  Requirements:
  - Allow a reviewed combination of both requirements.
  - Keep independent issue records and their identifiers.
  Resolution:
  A combined issue retains encryption and signature requirements. Independent records remain fixed.


- [x] [B110] (P1) Keep issue records beside a changed base record.
  Evidence:
  Ledger `gix sync master --stash` rejected the I027 conflict after four semantic attempts on 2026-09-11.
  The conflict included new I027 records, independent I026, and a change to the I025 dependencies.
  Gix used token edits because the conflict had a base record.
  The required result contains one current I027, I026, and the changed I025 record.
  Requirements:
  - Use source selection for related new issues before adjacent base records.
  - Keep base records in their original sequence.
  - If only one side changes a base record, keep that change.
  - If both sides have the same result, keep one copy.
  - Use the existing merge rules for base record deletions and incompatible edits.
  - Keep independent issues and the text outside each conflict.
  Validation:
  The CLI regression first failed because Gix used token edits instead of issue source selection.
  Initial `make ci` passed.
  Five new CLI cases passed with the original Ledger conflict text.
  The cases cover both branch directions, `--stash`, an invalid selection, and restoration after four rejected selections.
  The complete conflict-fidelity suite and 11 focused issue-analysis cases passed.
  `make build` passed. The corrected executable is `bin/gix`.
  Final `make ci` passed. The complete integration suite required 532.714 seconds.
  The new prose passed the language check. `git diff --check` passed.
  The Governor check reports differences in four unchanged guidance files.

- [x] [B109] (P1) Configure the Git author for the Pages archive test.
  Goal:
  Run the Pages archive test without a host Git identity.
  Requirements:
  Configure the author in the test repository before the commit.
  Set `user.useConfigOnly` to require an explicit Git identity.
  Validation:
  PR #454 failed because the test commit had no author identity.
  The focused test reproduced this failure with automatic identity detection disabled.
  After the change, both lifecycle tests passed with the same restriction.
  `make ci` passed on 2026-09-11. The integration suite completed in 420.254 seconds.
  The changed prose passed the language check. `git diff --check` passed.

- [x] [B108] (P1) Keep files added with `git add -N` during sync.
  Evidence:
  The new files in Ledger had `git add -N` entries.
  `gix sync master --stash` failed during its first `git stash`.
  Requirements:
  Keep file contents, staged changes, and existing stashes.
  Restore the `git add -N` entries after `--stash` and after a local failure.
  Changes:
  Gix records the new paths separately and uses a private `index` for `git stash`.
  Gix restores the entries after it restores the stash.
  Validation:
  The CLI regression first failed with the reported Git error.
  Seven CLI cases passed after the correction.
  These cases cover file publication, stash restoration, and failures during snapshot creation, stash creation, and branch selection.
  A missing file causes an error before stash creation. The original state stays intact.
  Ignored files stay intact when a later commit fails.
  The cases include empty files, literal paths, staged changes, unstaged changes, and untracked files.
  Initial `make ci` reported `context canceled` in an existing browser test.
  Final `make ci` passed. The complete integration suite required 576.160 seconds.
  `make build` and `git diff --check` passed.
  The new prose has no mechanical language findings.
  The Governor check reports differences in four unchanged guidance files.
  Review correction:
  Five additional CLI cases first failed because sync deleted ignored file contents or removed an existing user stash.
  Gix now adds intent-to-add files to the private index before stash creation.
  The snapshot contains the ignored file contents, including empty files.
  After stash application, Gix resets only those index entries and adds them with `git add -N -f`.
  All 13 intent-to-add CLI cases passed after the correction.
  The cases verify file contents, index entries, existing stashes, and unrelated ignored files.
  The cases include failure during the second stash push and an ignored file as the only change.
  Initial and final `make ci` runs reached the integration package limit of ten minutes without an assertion failure.
  `make test-slow GO_TEST_FLAGS=-timeout=20m` passed in 594.965 seconds.
  The larger package limit did not change individual CLI timeouts or test assertions.
  `make ci GO_TEST_FLAGS=-timeout=20m` passed. Its integration suite required 640.478 seconds.
  The added prose has no mechanical language findings. `git diff --check` passed.

- [x] [B107] (P2) Follow merged PR chains after unchanged merge commits.
  Evidence:
  Gix stopped at the merged B068 branch in `mpr-ui` instead of the final branch in the PR chain.
  PR #214 was merged. Its remote tip had a later merge commit with the same file contents as the PR head.
  B048 compared commit IDs and stopped at this tip.
  Requirements:
  Accept a later remote tip when it contains the merged PR head and has the same file contents.
  Stop at branches with new file changes or unpublished local commits.
  Keep one prompt for the final destination.
  Validation:
  The CLI regression first stopped at the middle branch for both the default branch and an open parent PR.
  Five CLI cases passed after the correction.
  These cases verify both destinations, new remote work, new local work, and a failed Git comparison.
  Existing merged branch tests passed.
  Baseline and final `make ci` passed on 2026-09-09.
  `make build` and `git diff --check` passed.


- [x] [B103] (P2) Accept remote-only parents without a pull request.
  Evidence:
  Child sync requires a local parent ref even when the parent exists remotely.
  Requirements:
  Resolve and synchronize parent work from the remote. Preserve the child destination and pending files.
  Validation:
  The CLI regression first failed with an unknown local parent revision.
  Corrected cases publish exact child bytes with and without a parent PR.
  Final `make ci` passed on 2026-09-08.

- [x] [B104] (P2) Synchronize resolved parent bases before review comparison.
  Evidence:
  A parent can retain old ancestry after its grandparent merges and cause an empty parent PR.
  Requirements:
  Synchronize the parent against its resolved base before evaluating its file diff.
  Validation:
  CLI regressions first included grandparent work in the parent review diff.
  Corrected cases exclude the merged work, with and without separate parent changes.
  Final `make ci` passed on 2026-09-08.

- [x] [B105] (P2) Report publication of each pushed ref accurately.
  Evidence:
  A rejected followed tag can hide a successful branch push and suppress its PR.
  Requirements:
  Classify the requested branch result separately. Report rejected extra refs without denying completed branch publication.
  Validation:
  Real tag rejection first suppressed branch PR creation and caused false publication reports.
  Corrected cases retain new, updated, and unchanged branch publication. Parent publication continues the child operation.
  A later PR failure retains remote branch bytes and reports recovery without rollback.
  Final `make ci` passed on 2026-09-08.

- [x] [B106] (P2) Synchronize parents that are behind their remote.
  Evidence:
  The parent prerequisite rejects incoming remote commits and asks for a separate sync command.
  Requirements:
  Integrate incoming parent work during child sync. Preserve unpublished parent and child work.
  Validation:
  CLI regressions first rejected parents with incoming or divergent remote history.
  Corrected cases retain incoming parent bytes, unpublished parent bytes, and staged, unstaged, and untracked child work.
  Final `make ci` passed on 2026-09-08.

- [x] [B100] (P2) Accept parents without separate file work.
  Evidence:
  An explicit child from a parent without additional commits fails before sync saves pending file changes.
  Requirements:
  Accept the parent and publish the child work without an empty parent pull request.
  Validation:
  The CLI regression failed before the correction and then published the exact child file contents.
  Final `make ci` passed on 2026-09-08.

- [x] [B101] (P2) Reconcile merged review bases for unmerged children.
  Evidence:
  A child without a pull request fails after its recorded parent merges.
  Requirements:
  Resolve the current review base and preserve the unmerged child as the destination.
  Validation:
  CLI regressions failed for retained and deleted parent refs before the correction.
  Corrected cases preserve new and existing children, with clean and dirty worktrees.
  A separate failing test exposed an empty child PR after a parent squash merge. File-diff gating prevents that PR.
  A nested CLI regression first failed after a grandparent merge. The corrected flow updates the parent review base and publishes both branches.
  Final `make ci` passed on 2026-09-08.

- [x] [B102] (P2) Defer child publication after parent push rejection.
  Evidence:
  A rejected parent push can cause a stale child review or a missing-base rollback.
  Requirements:
  Preserve the selected child and its committed file work. Defer its push and pull request until parent publication succeeds.
  Validation:
  Real Git refusals reproduced stale child publication and missing-base rollback before the correction.
  Corrected cases save clean and dirty children locally, with or without a remote parent ref.
  Retry publishes the parent before the child. The child review contains only its file changes.
  Final `make ci` passed on 2026-09-08.

- [x] [B099] (P1) Enforce the confirmed sync contract.
  Goal:
  The user confirmed that explicit branch names select the same synchronization operation.
  Default-branch status has one branch-selection function, defined in the policy.
  Evidence:
  FamilyHome reported `GH006` after GitHub rejected a push to `main`.
  Gix restored pending files and returned failure.
  The former rejection regression required an error and rollback, which contradicted the confirmed contract.
  The `qqq` success fixtures accept the push and do not enforce GitHub status checks.
  Requirements:
  - Assume a valid Git repository and a configured, reachable remote with an existing default branch.
  - Use the specified branch when the command has a branch argument.
  - Without a branch argument on the default branch, create a new branch.
  - Without a branch argument on another branch, use the current branch.
  - Pull remote changes, merge pending changes, commit the result, and push the selected branch.
  - Keep that branch active without an exception for its name or default status.
  - Preserve the merged-target rejection and pending work defined by B098.
  - If GitHub rejects the push, preserve completed local work and report the rejection.
  - Suggest removal of branch protection or creation of a new pull request.
  - Return exit code `0` for completed synchronization with only a GitHub push rejection.
  - Verify branch selection, commit contents, remote results, and rejection guidance through the compiled CLI.
  Acceptance cases:
  - Run explicit sync for `main`, `master`, `qqq`, and `wwww` with each name as default and non-default.
  - Verify incoming remote work and pending local work in the resulting commit on the specified branch.
  - Without an argument on the default branch, verify new branch creation with clean and dirty worktrees.
  - Without an argument on another branch, verify that sync uses the current branch.
  - Verify that a current merged destination rejects dirty work and preserves its original state.
  - Make the push return rejection, then verify preserved local commits, unchanged remote refs, both suggestions, and exit code `0`.
  - Do not use a mocked protection field as evidence that a push was rejected.
  - Verify that each affected test fails when a deliberate defect replaces the destination or restores rollback after push rejection.
  - Keep help-text validation separate from behavioral acceptance evidence.
  Documentation:
  Current policy, user documentation, and CLI help record these requirements.
  B097 and I014 remain historical records. Their rejected-push and protection-routing descriptions do not control the current contract.
  Validation:
  The revised CLI help test failed before its help-text correction.
  The corrected help test and command-usage test passed.
  The changed prose has no new mechanical language findings.
  The Governor check reports the same four managed-document differences as before this update.
  Live verification:
  The installed Gix `v1.10.1` ran `gix sync qqq --roots .` in a new private GitHub repository.
  The repository default branch was `qqq`. The command returned exit code `0` and kept `qqq` active.
  GitHub reported one new commit with the exact contents of the previously uncommitted `acceptance.txt` file.
  The GitHub commit and Contents APIs matched local `HEAD` and the expected file bytes. The checkout was clean.
  Repository: https://github.com/tyemirov/gix-sync-qqq-acceptance-20260908-082718
  Commit: `5d0a63afc43b1e97b3e2c6fee36b411093a434df`
  This live case verifies accepted publication. It does not verify the rejected-push contract.
  Implementation:
  Sync no longer queries branch protection to select a branch.
  An explicit default target merges and publishes without default-specific review routing or snapshot replacement.
  Without a destination on the default branch, sync creates a new branch for clean and dirty worktrees.
  Generated names also account for remote branches omitted by a narrow fetch configuration.
  A branch with no review delta can be synchronized and published without an empty pull request.
  Push refusal preserves completed local commits and reports `SYNC_PUSH_REJECTED` with both publication suggestions.
  This applies to default and non-default names, including refusal after a concurrent remote push.
  Behavioral evidence:
  The first acceptance run failed for five default names after push rejection and for two clean no-destination cases.
  Real Git rejection tests verify local commit contents, incoming remote data, unchanged remote refs, and successful publication on retry.
  Cross-branch rejection tests verify the selected default branch, preserved source refs, committed pending data, and an empty stash list.
  Tests also verify empty destinations, both branch roles, fresh generated names, and the existing merged-target exception.
  A deliberate explicit-target defect changed `qqq` to a generated branch. The acceptance test failed on that branch mismatch.
  A deliberate fatal-push defect restored rollback. The rejection acceptance test failed on exit code `1`.
  Both deliberate defects were removed before final validation.
  Corrected-build live verification:
  The source build ran `gix sync qqq --roots .` in the same private acceptance repository.
  It returned exit code `0`, kept `qqq` active, and left a clean checkout.
  GitHub reported commit `9f11c1ff859e4e64fbae0e8e49d739c0019d57b0` with the exact `corrected-build.txt` contents.
  The commit API, Contents API, remote ref, and local `HEAD` agreed.
  Final validation:
  Full `make ci` passed, including format, lint, fast tests, licensing tests, and the complete integration suite.
  Changed prose has no new mechanical language findings. The four known Governor differences remain unchanged.
  The source build passed live acceptance. The installed executable was not replaced.
  I016 refines the no-destination rule to prevent branch creation when there is no work to publish.

- [x] [B098] (P1) Preserve rejection of an explicit merged target.
  Evidence:
  The compiled CLI rejects `gix sync b2` from dirty branch `b1` when the current `b2` tip has a merged pull request.
  It reports `cannot commit uncommitted changes on merged branch "b2"` and restores `b1`.
  A newer local or remote commit on `b2` lets the same command complete.
  Resolution:
  The user confirmed that this rejection is required because the merged work is already accounted for.
  No production fix is required. The user decides how to proceed with the pending work.
  The prior test incorrectly required publication for this case.
  The revised test requires rejection and preservation of the original branch, refs, index, pending files, and stashes.
  It also requires no LLM request, push, or new pull request.

- [x] [B097] (P1) Keep commits on the explicit sync branch.
  Goal:
  An explicit default target stays active and publishes directly, regardless of its name or protection state.
  Evidence:
  `gix sync main` in FamilyHome created a review branch while `main` was the protected default.
  The explicit branch contract did not change in the user requirements.
  Investigation:
  Commit `e3770be` implemented the binding explicit target on 2026-07-16.
  The 2026-09-07 report showed a `GH006` rejection and asked about branch-name independence.
  The agent treated the request for fixes as permission to change the explicit target contract.
  Commit `acfdbf6` made branch protection override the explicit target and replaced the binding help text.
  Commit `655d4ac` changed the help regression and added tests that expected the generated branch.
  Existing explicit `master` tests supplied an unprotected response, so those tests did not detect the override.
  PR #449 passed hosted CI and merged as `03cd1f3`.
  Release `v1.10.0` contains the override. The FamilyHome command used that installed version.
  Requirements:
  - Keep explicit `main`, `master`, and other branch targets active after direct publication.
  - Create a default review branch only when the command has no branch argument.
  - Stop after a rejected direct push without a generated review branch or pull request.
  - Keep branch names free of special behavior.
  Validation:
  The compiled CLI regression failed before the production change because protected explicit defaults selected generated review branches.
  The focused CLI suite passed after the correction, including direct push rejection and implicit review behavior.
  Final `make ci` passed. The complete integration suite passed in 375.653 seconds.
  `make build` and `git diff --check` passed.
  The changed prose adds no mechanical language findings.
  Governor reports four managed-document differences, including the repository-specific policy.
  Resolution:
  Explicit targets receive commits without a branch protection override.
  The policy and CLI help preserve the explicit branch target.
  The corrected executable is `bin/gix`. The installed executable remains `v1.10.0`.
  Additional coverage:
  Six compiled CLI scenarios create a local Git remote with `qqq` as its default branch.
  Each scenario runs `gix sync qqq` from the checkout with controlled GitHub and LLM responses.
  The scenarios start on `qqq`, `main`, or `master`, with each protection state.
  Each scenario verifies direct publication, both commit histories, pending files, and unchanged unrelated branches.
  A second sync keeps the published commit without another push or LLM request.
  All six focused scenarios passed, including all 12 sync commands.
  Final `make ci` passed. The complete integration suite passed in 430.819 seconds.


- [x] [B096] (P1) Let release CI complete under the test time limits.
  Goal:
  Release preparation uses the same CI gate as the `make ci` command.
  Evidence:
  The release command sent `SIGKILL` to CI after 350 seconds. The last successful integration suite required 363.431 seconds.
  Requirements:
  - Remove the separate release deadline for CI.
  - Keep the complete CI gate and the test time limits.
  - Report the CI duration and exit status when CI fails.
  - Stop before version selection, artifact preparation, or release metadata changes when CI fails.
  - Keep the source commit, tags, and previous receipt after a CI failure.
  Validation:
  The public Make regression failed before the production change.
  The injected deadline stopped CI before successful completion.
  The failure, timeout, and signal cases lacked CI duration and exit status in their diagnostics.
  All four public Make scenarios passed after the correction.
  Successful CI completed release preparation in the local test repository.
  Failed CI kept the source commit, tags, and previous receipt unchanged.
  The focused release suite and shell syntax check passed.
  The final `make ci` check passed. Its integration suite required 461.977 seconds.
  Resolution:
  Release preparation runs `make ci` directly and reports its duration and exit status.
  The complete CI gate and test time limits remain in effect.
  The changed prose has no new mechanical language findings.
  The Governor check reports four existing managed-document differences.

- [x] [B092] (P1) Complete default branch sync after a squash merge.
  Goal:
  Sync does not create another review for commits that a merged pull request already contains.
  Requirements:
  - Confirm the merged review against the selected remote and default branch.
  - Keep local commits that the merged review does not contain.
  Validation:
  The compiled CLI test showed an empty review after a squash merge.
  Eight squash-merge scenarios passed after the correction. The tests kept newer local commits and covered retained and pruned review branches.
  The final `make ci` check passed.

- [x] [B093] (P2) Use the selected remote for publication policy.
  Goal:
  Branch protection and pull requests use the repository for the selected remote.
  Validation:
  The compiled CLI tests showed incorrect publication with opposite protection policies on `origin` and `upstream`.
  All four remote-policy scenarios passed after the correction.
  The final `make ci` check passed.

- [x] [B094] (P2) Keep one review for each default branch commit.
  Goal:
  The next default branch sync keeps the existing review and its committed file changes.
  Validation:
  The compiled CLI test showed a second review after the first sync committed pending file changes.
  The CLI tests also passed with a restricted fetch configuration.
  Both tests for review selection passed after the correction.
  The final `make ci` check passed.

- [x] [B095] (P2) Keep branch updates free of unpublished merge commits.
  Goal:
  A default branch with no local commits uses a fast-forward update.
  Validation:
  The compiled CLI tests showed unpublished merge commits with `merge.ff=false` under both protection policies.
  Both tests with `merge.ff=false` passed after the correction.
  The final `make ci` check passed.

- [x] [B091] (P1) Preserve independent issues with the same identifier.
  Goal:
  Sync keeps both requests when branches independently assign the same new issue identifier.
  Evidence:
  The review reproduced a successful sync that kept an SSO request and removed an independent CSV request.
  Both branches used I002, which was absent from BASE.
  Requirements:
  - Treat different titles as separate identities for a new shared identifier in `ISSUES.md`.
  - Exclude priority and dependency fields from the title comparison.
  - Keep the local identifier and assign the incoming request a new section number.
  - Reserve identifiers from all three tracker versions and adjacent `ARCHIVE.md`.
  - Keep recurring suffixes and update incoming tracker references.
  - Keep existing BASE identities through title edits.
  Validation:
  The compiled CLI regression failed before the production change.
  All nine new regression scenarios passed after the correction.
  The full 42-scenario conflict table passed in 67.286 seconds.
  Initial `make ci` passed lint and fast tests, then reached the 350-second limit during integration tests.
  The first final CI run reached the same command limit without a reported test failure.
  The complete integration suite then passed in 302.273 seconds through `make test-slow`.
  `make build` passed and produced the corrected `bin/gix` executable.
  The final `make ci` rerun passed on the unchanged production code and tests.
  Resolution:
  Gix preserves both independent records and updates incoming identifier references before source selection.
  The changed prose has no new mechanical language findings.
  The Governor check reports four existing managed-document differences.

- [x] [B090] (P1) Resolve issue conflicts through source selection.
  Goal:
  Gix constructs the selected issue records from their original bytes.
  Evidence:
  Gix v1.9.1 rejected the Social Threader I002 conflict through four semantic attempts on 2026-09-04.
  Both complete source records were available locally.
  The previous regression supplied an exact transcription of the selected record.
  Expected result:
  The model selects the current source record once.
  Gix keeps the selected record, including punctuation and whitespace.
  Actual result:
  Gix requires an exact model transcription and rejects each returned correction in the reported run.
  Requirements:
  - Replace issue transcription with a source selection key for each identifier.
  - Construct each selected record from its original bytes.
  - Keep independent issue records in canonical order.
  - Reject unknown keys, duplicate identifiers, missing selections, and rewritten records.
  - Keep bounded repair and exact rollback.
  Validation:
  - Exercise the exact I002 source records through the compiled CLI.
  - Verify dirty default-branch sync and rollback of uncommitted edits.
  - Verify source selections in both directions and exact whitespace.
  - Run focused integration tests and `make ci`.
  Validation evidence:
  Both I002 fixtures match the current Social Threader source bytes.
  The new source-selection regression failed before the source change.
  The focused integration suite passed in 44.993 seconds.
  Dirty sync completed with one source selection and the exact closed record.
  Invalid selections restored the original uncommitted edit and left the test remote unchanged.
  Initial `make ci` passed lint and fast tests, then reached the 350-second limit during integration tests.
  Resolution:
  Issue audits now select source records through explicit keys.
  Gix constructs each record from the original bytes.
  The existing event codes remain unchanged.
  Final `make ci` passed. The complete integration suite passed in 279.775 seconds.
  `make build` and `git diff --check` passed.
  The changed documentation has no new mechanical language findings.
  Existing documents retain 407 findings. The Governor check reports eight existing managed-document differences.
  The change remains local on `tyemirov/bugfix/issue-source-selection`.
  The corrected executable is `bin/gix`. The installed executable remains v1.9.1.

- [x] [B089] (P1) Stop unresolved rename conflicts before publication.
  Goal:
  Gix preserves one coherent rename decision for linked conflict paths.
  Evidence:
  Both branches rename `original.txt` to different destinations.
  The compiled CLI at `2574301` retains and pushes both destinations without a model request.
  Requirements:
  - Reject structural conflicts that cannot be resolved from one path.
  - Require an explicit Git resolution for linked paths.
  - Restore the checkout and preserve the remote when resolution stops.
  Validation:
  - Reproduce a rename/rename conflict through the compiled CLI.
  - Verify zero model requests and exact rollback.
  Resolution on 2026-09-04:
  The resolver rejects single-stage and base-only conflicts before path-local resolution.
  These conflicts require an explicit Git resolution of linked paths.
  Two compiled CLI cases verify both conflict path orders.
  Both cases preserve the remote, restore the original checkout, and make zero model requests.
  Final validation:
  `make ci` passed. The complete integration suite passed in 262.429 seconds.
  `make build` and `git diff --check` passed.
  The documentation check reports no new mechanical findings and 404 existing findings.
  The Governor check still reports eight existing managed-document differences.
  The change remains local and the corrected executable is `bin/gix`.


- [x] [B088] (P1) Preserve compatible edits inside code spans.
  Goal:
  Gix preserves independent edits within a backtick code span.
  Evidence:
  The compiled CLI at `2574301` rejects a valid combined code-span correction through four attempts.
  An approval instead accepts the local code span and loses the incoming addition.
  Requirements:
  - Compare fine-grained tokens inside code spans.
  - Keep code tokens distinct from prose tokens.
  - Preserve compatible additions and deletions in both conflict directions.
  Validation:
  - Verify valid corrections and candidate approvals through the compiled CLI.
  - Reject a correction that loses an addition or restores a deletion.
  - Preserve the expected result of the original coarse-region stash fixture.
  Resolution on 2026-09-04:
  Each token now retains its source text and code-delimiter context.
  Code tokens stay distinct from prose tokens while preserving fine-grained edits within code spans.
  Five compiled CLI cases verify approvals, valid corrections, both deletion directions, and rejection of lost edits.
  The original coarse-region stash fixture and large deletion tests pass with their expected content unchanged.
  Final validation:
  `make ci` passed. The complete integration suite passed in 262.429 seconds.
  `make build` and `git diff --check` passed.
  The documentation check reports no new mechanical findings and 404 existing findings.
  The Governor check still reports eight existing managed-document differences.
  The change remains local and the corrected executable is `bin/gix`.


- [x] [B087] (P1) Validate punctuation in insertion conflict results.
  Goal:
  Gix preserves meaningful punctuation when it validates a semantic correction.
  Evidence:
  The compiled CLI reproduced this defect at commit `6205e07` on 2026-09-04.
  Both branches insert one statement between the same unchanged lines.
  The local statement is `return enabled;`. The incoming statement is `return !enabled;`.
  A controlled local model response returns `return &&enabled;`.
  Gix accepts this invented operator after one request and pushes the result to the local test remote.
  Expected result:
  Validation rejects the invented operator.
  Actual result:
  `validateMergeConflictOverlappingInsertions` compares only word tokens and ignores all punctuation.
  Requirements:
  - Validate meaningful punctuation and whitespace against the conflict alternatives.
  - Preserve the distinction between operators and document punctuation.
  Validation:
  - Exercise operator changes through the compiled CLI with controlled model responses.
  - Verify rejection of invented operators before a merge commit or push.
  - Verify valid conflict alternatives and exact rollback after rejected results.
  Resolution on 2026-09-04:
  Insertion validation now compares exact source bytes, including punctuation and whitespace.
  The compiled CLI rejects invented operators and spacing, accepts valid alternatives, and restores the checkout after bounded rejection.
  Final validation:
  All 21 compiled CLI regression cases passed.
  `make ci` passed on 2026-09-04. The complete integration suite passed in 303.063 seconds.
  The source change remains local on `tyemirov/bugfix/merge-conflict-fidelity`.


- [x] [B086] (P0) Validate deletion intent for every conflict size.
  Goal:
  Gix preserves each compatible deletion intent at every conflict size.
  Evidence:
  The compiled CLI reproduced this defect at commit `6205e07` on 2026-09-04.
  BASE is `alpha beta gamma`. OURS is `alpha gamma`. THEIRS is `alpha beta gamma delta`.
  Each version ends with a newline.
  Gix derives the compatible result `alpha gamma delta`.
  A controlled local model response returns THEIRS and restores the deleted `beta` token.
  Gix accepts that response after one request and pushes it to the local test remote.
  Expected result:
  The result preserves the deletion of `beta` and the addition of `delta`.
  Actual result:
  `mergeConflictMissingRegionReplacementIntents` requires deletion proof only when a token matrix exceeds its size limit.
  The small-matrix path skips empty replacements.
  Requirements:
  - Apply the same deletion-intent contract to both token algorithms.
  - Reject a result that restores a compatible deletion.
  Validation:
  - Exercise small and large deletion conflicts through the compiled CLI.
  - Return a result that restores deleted content before the valid correction.
  - Verify rejection, bounded repair, and preservation of both compatible changes.
  Resolution on 2026-09-04:
  Both token algorithms now require deletion proof.
  Copies of both source variants cannot bypass that check.
  Source containment proves replacement text separately from deletion intent.
  Backtick code spans stay in one token to prevent prose changes inside code.
  The original coarse-region stash fixture passes with its expected document unchanged.
  Compiled CLI tests cover small and large deletions, repair, and exact rollback.
  Final validation:
  All 21 compiled CLI regression cases passed.
  `make ci` passed on 2026-09-04. The complete integration suite passed in 303.063 seconds.
  The source change remains local on `tyemirov/bugfix/merge-conflict-fidelity`.


- [x] [B085] (P0) Resolve conflicts without markers from both sides.
  Goal:
  Gix resolves a file deletion and a concurrent file edit from explicit conflict evidence.
  Evidence:
  The compiled CLI reproduced this defect at commit `6205e07` on 2026-09-04.
  BASE contains `original`. The local branch deletes the file.
  The incoming branch replaces its contents with `incoming valuable edit`.
  Git reports a modify/delete conflict and leaves the incoming file in the checkout.
  Gix deletes that file, makes zero model requests, and pushes the deletion to the local test remote.
  Expected result:
  Gix evaluates both the deletion and the incoming edit before it selects a result.
  Actual result:
  `resolveMarkerFreeConflictFile` selects OURS whenever a conflict has no text markers.
  Absence of conflict markers is not proof of a completed conflict decision.
  Requirements:
  - Classify conflicts from Git stage presence and content.
  - Resolve changes on both sides through an explicit conflict contract.
  - Preserve rollback when that contract cannot establish a valid result.
  Validation:
  - Exercise modify/delete conflicts in both directions through the compiled CLI.
  - Exercise binary conflicts and explicit file deletion results.
  - Verify both conflict intents before a merge commit or push.
  Resolution on 2026-09-04:
  Git stage presence and content now establish identical or unilateral changes.
  Other text conflicts without markers require an explicit OURS or THEIRS selection.
  The selected file keeps its exact contents or its deletion.
  Empty files remain distinct from deleted files.
  Binary conflicts stop before model access and restore the local state before publication.
  Provider failures stop semantic repair immediately.
  Compiled CLI tests cover both conflict directions, both choices, rejected choices, provider failure, and rollback.
  Final validation:
  All 21 compiled CLI regression cases passed.
  `make ci` passed on 2026-09-04. The complete integration suite passed in 303.063 seconds.
  The source change remains local on `tyemirov/bugfix/merge-conflict-fidelity`.


- [x] [B084] (P1) Accept one coherent result for related insertions.
  Goal:
  Gix resolves related insertions without duplicate obsolete content.
  Evidence:
  Gix v1.9.0 rejected the Social Threader I002 conflict on 2026-09-04.
  The compiled CLI reproduced the failure at commit `6205e07` with the exact three file versions.
  The common ancestor has no I002 entry. OURS adds the original open entry.
  THEIRS adds the closed entry with approved requirement changes and resolution evidence.
  A controlled local model response returns the complete closed entry.
  Gix rejects that response four times and restores the original local commit.
  Native `git pull --no-rebase` also reports a conflict for these same committed changes.
  Expected result:
  Gix accepts one coherent current entry that preserves the approved requirements and resolution evidence.
  Actual result:
  The empty-BASE validator accepts only exact concatenation when neither word sequence contains the other.
  Both accepted concatenations duplicate I002 and preserve obsolete requirements.
  Requirements:
  - Distinguish independent additions from related versions of the same content.
  - Validate a coherent replacement alternative for related insertions.
  - Preserve all independent additions and bounded rollback for unresolved intent.
  Validation:
  - Reproduce the exact I002 versions through the compiled CLI.
  - Verify one I002 entry with the approved requirements and resolution evidence.
  - Verify independent additions, conflicting requirements, and exact rollback after rejected results.
  Resolution on 2026-09-04:
  Complete issue records now use their canonical identifiers as keys.
  Each identifier appears once with an exact source alternative.
  The exact Social Threader I002 regression accepts the closed entry and preserves independent additions.
  Duplicate records, missing independent records, and invented requirements fail validation.
  Final validation:
  All 21 compiled CLI regression cases passed.
  `make ci` passed on 2026-09-04. The complete integration suite passed in 303.063 seconds.
  The source change remains local on `tyemirov/bugfix/merge-conflict-fidelity`.
  `make build` and `git diff --check` also passed.
  The changed documentation has no new mechanical language findings.
  The checked documents retain 404 existing findings.
  The Governor check reports eight existing managed-document differences.
  The corrected local binary is `bin/gix`. The installed binary remains v1.9.0.


- [x] [B083] (P1) Ignore all repositories in an ignored repository.
  Goal:
  Repository discovery ignores each repository in an ignored repository.
  Expected result:
  An ignored source checkout and all repositories in it stay outside the sync operation.
  Actual result:
  Gix v1.9.0 selects a dependency in an ignored FamilyHome build directory.
  Strict sync then reports that the dependency path is absent from Git worktree metadata.
  Requirements:
  - Apply each repository exclusion to all repositories in that directory.
  - Keep repositories outside the ignored directory in the discovery result.
  - Use the same discovery result for audit and workflow commands.
  Validation:
  - Reproduce the failure through the compiled CLI with real Git repositories.
  - Verify ordinary repositories, Git submodules, and a second dependency level.
  - Verify a separate repository with a similar directory name.
  - Run focused tests and final CI validation.
  Initial validation:
  Lint and fast tests passed. The initial integration suite reached the required 350-second limit.
  Implementation:
  The discovery filter now removes each ignored repository and all repositories in that directory.
  A compiled CLI test reproduced the original failure in audit and workflow commands.
  All four regression scenarios passed after the correction.
  The test covers ordinary repositories, Git submodules, a second dependency level, and a separate repository with a similar name.
  The change adds no events or public fields.
  Final validation:
  `make ci`, `make build`, and `git diff --check` passed on 2026-09-04.
  The complete integration suite passed in 296.582 seconds.
  The new binary reported one repository for the cleaned FamilyHome directory.
  The language checker reported no new findings in the changed documentation.
  Existing documentation has 292 mechanical findings. The Governor check reports existing managed-document differences.
  The change remains local. The installed Gix binary remains v1.9.0.

- [x] [B082] (P0) Validate large replacement conflicts.
  Reported on 2026-09-01 during a Ledger sync with Gix v1.7.9.
  Expected result:
  Gix validates each semantic result against both replacement intents.
  Actual result:
  The token-diff matrix exceeds its fixed cell limit for the conflict region.
  Gix rejects each semantic result because the replacement-intent proof is unavailable.
  Requirements:
  - Use exact token edits that have a fixed matrix limit and a linear-memory path.
  - Preserve deterministic replacement-intent validation for both conflict sides.
  - Preserve rollback when a semantic result loses a replacement intent.
  Validation:
  - Reproduce a large concurrent deletion and insertion through the compiled CLI.
  - Verify that Gix derives and validates the result without a proof-unavailable error.
  - Verify that the merged file preserves the deletion and the insertion.
  - Run focused tests and complete CI.
  Resolution:
  Gix now keeps the exact matrix algorithm for conflict regions within the fixed memory limit.
  Larger conflict regions use an exact divide-and-conquer longest-common-subsequence algorithm.
  The large algorithm uses linear memory and cannot reject a result because of the old matrix size limit.
  Prefix and suffix anchors keep complete leading and trailing insertions together before recursive alignment.
  Gix removed the obsolete proof-unavailable result for an unavailable token diff.
  A compiled CLI regression deletes 180 resolved entries while the incoming branch adds one entry.
  The regression verifies one successful semantic audit, the complete deletion, the insertion, and the pushed merge.
  `make test-fast`, `make test-slow`, and `make ci` passed on 2026-09-01.
  This change did not install, release, commit, push, or retry Gix against the live Ledger repository.
  Review follow-up on 2026-09-01:
  A semantic result can keep content that one side deletes because empty token replacements do not have proof.
  Follow-up requirements:
  - For each linear-memory conflict region, prove each deletion intent against the semantic result token edits.
  - Require removal of the complete non-whitespace common-base token range.
  - Permit an incompatible replacement alternative under the existing conflict contract.
  - Reject a lossy result before a merge commit or push.
  Follow-up validation:
  - Return the incoming side as the first semantic result in the large-region regression.
  - Verify rejection of the result because it loses the local deletion intent.
  - Return the valid correction and verify the successful merge and push.
  Follow-up resolution:
  Gix now requires deletion-intent proof when either conflict side uses the linear-memory token path.
  The proof compares the semantic result token edits with each non-whitespace deletion range.
  The result must remove the complete range or preserve an incompatible replacement alternative.
  Complete disjoint side variants continue to prove both side results.
  Small matrix conflicts keep their existing validation contract.
  The compiled CLI regression first returns the lossy incoming side.
  It verifies rejection and confirms that the remote branch is unchanged before the repair request.
  The next result preserves the deletion and insertion, completes the merge, and pushes once.
  A focused guard verifies a partial deletion and an incompatible replacement alternative.
  `make test-fast`, `make test-slow`, and `make ci` passed for the review follow-up on 2026-09-01.
  This follow-up did not install, release, commit, push, or retry Gix against the live Ledger repository.

- [x] [B081] (P0) Journal remote branch creation during strict sync.
  Reported on 2026-09-01 after a real Ledger sync with Gix v1.7.8.
  Expected result:
  Gix creates a missing local tracking branch as a transaction-owned ref mutation.
  Actual result:
  Git creates the local branch during a plain switch when one matching remote branch exists.
  Gix classifies this branch as an outside ref change and emits `SYNC_SWITCH_HANDOFF`.
  Requirements:
  - Disable implicit remote branch creation during the first switch.
  - Create the remote tracking branch only through an explicit journaled command.
  - Preserve detection of a real concurrent ref change.
  Validation:
  - Reproduce a remote-only branch through the compiled CLI.
  - Verify that the first switch cannot guess a remote branch.
  - Verify explicit creation of the local tracking branch.
  - Verify successful sync without `SYNC_SWITCH_HANDOFF`.
  - Run focused tests and complete CI.
  Resolution:
  Gix now disables Git branch guessing during the first switch.
  A missing local branch uses only the explicit journaled tracking-branch command.
  The transaction records the missing ref before Git creates it.
  It then records the created ref before the next mutation.
  A compiled CLI regression reproduces the remote-only branch and verifies `SYNCED` without `SYNC_SWITCH_HANDOFF`.
  `make test-fast`, `make test-slow`, `make ci`, and `git diff --check` passed on 2026-09-01.
  This change did not install, release, commit, push, or retry Gix against the live Ledger repository.
  Review follow-up on 2026-09-01:
  - The journal accepts any branch OID that exists after `switch -c` returns.
  - A concurrent writer can advance the new branch before the journal reads it.
  - The next reset, merge, or push can overwrite or publish that outside change.
  Follow-up requirements:
  - Resolve the exact permitted branch-creation commit before `switch -c`.
  - Reject each different post-command branch state as ownership loss.
  - Preserve the outside branch, commit, index, files, and remote ref.
  - Emit one `SYNC_SWITCH_HANDOFF` before reset, merge, or push.
  Follow-up validation:
  - Advance the remote-only local branch after `switch -c` and before journal completion.
  - Verify exact outside-state preservation through the compiled CLI.
  - Keep the successful remote-only branch regression.
  - Run focused tests and complete CI.
  Follow-up resolution:
  The journal now resolves the permitted `switch -c` start commit before Git runs the command.
  Journal completion accepts only that exact branch OID and existence state.
  A different post-command state marks ownership loss before another mutation.
  The compiled CLI regression advances the new branch before journal completion.
  It verifies preservation of the outside commit, index, files, and remote ref.
  It also verifies one `SYNC_SWITCH_HANDOFF` and no reset, merge, or push.
  `make test-fast`, `make test-slow`, `make ci`, and `git diff --check` passed for the review follow-up on 2026-09-01.
  This follow-up did not install, release, commit, push, or retry Gix against the live Ledger repository.

- [x] [B080] (P0) Merge overlapping concurrent insertions without duplicate content.
  Reported on 2026-08-31 during a real B512 sync with Gix v1.7.6.
  Expected result:
  Gix merges the resolved B512 record with the unchanged review-base record.
  Gix keeps one B512 record and preserves the resolution.
  Actual result:
  Gix classifies the complete records as strictly additive because their common Git base is empty.
  The semantic audit removes the duplicate record, but exact additive validation rejects the correction four times.
  Gix then rolls back the merge without a push.
  Requirements:
  - Treat insertions as one overlap when all smaller-side word tokens occur in order in the larger insertion.
  - Keep exact ordering validation for disjoint concurrent insertions.
  - Select the side with the complete word-token sequence when one sequence contains the other.
  - Select OURS when both word-token sequences are identical.
  - Validate the candidate against one exact complete word-token sequence.
  - Reject missing, reordered, added, or duplicated word tokens.
  - Keep semantic audit, bounded attempts, and exact rollback behavior.
  Validation:
  - Reproduce the B512 empty-base record conflict through the compiled CLI.
  - Verify a repair request follows a duplicated B512 audit correction.
  - Verify the neighboring-gap case accepts `foo X bar Y` without duplication.
  - Verify punctuation ties preserve the shared word sequence.
  - Verify preservation of the resolved state and resolution text.
  - Verify exact ordering for disjoint concurrent insertions.
  - Run focused tests and complete CI.
  Initial resolution:
  The first implementation aligned full tokens and checked each insertion gap independently.
  It passed the initial B512 regression but did not meet the whole-sequence contract.
  Review follow-up on 2026-08-31:
  Independent gap checks can reject one valid aligned result and accept duplicated common content.
  Full-token LCS ties can also select punctuation instead of the shared word sequence.
  Follow-up requirements:
  - Select overlap from the side word-token sequences without punctuation tie effects.
  - Use the longer complete word sequence when one sequence contains the other.
  - Use the local side when both complete word sequences are identical.
  - Validate the candidate against one complete word-token sequence.
  - Reject missing, reordered, added, or duplicated word tokens.
  Follow-up validation:
  - Accept `foo X bar Y` for local `foo bar` and incoming `foo X bar Y`.
  - Reject `foo X bar foo bar Y` for the same conflict.
  - Classify `foo:` and `:foo` as overlapping insertions.
  - Keep the B512 compiled CLI regression and disjoint insertion coverage.
  - Run focused tests and complete CI.
  Follow-up resolution:
  Gix now finds insertion overlaps from side word-token sequences instead of full-token LCS alignment.
  It selects the complete sequence side, or OURS when both word sequences are identical.
  One whole-sequence comparison rejects missing, reordered, added, and duplicated word tokens.
  Disjoint concurrent insertions retain exact ordering validation.
  The compiled CLI regression rejects a duplicated B512 repair and then keeps one resolved record.
  `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-31.
  This change did not install, release, commit, push, or retry Gix against the live gateway.

- [x] [B079] (P1) Add missing gix LoopAware telemetry.
  Goal:
  The published gix site reports activity to its current production LoopAware site.
  Requirements:
  - Add the current gix LoopAware pixel to `docs/index.html`.
  - Require exactly one current gix site identity in the published page.
  - Reject each different LoopAware site identity in the published page.
  Validation:
  - Run the focused documentation package test before and after the page change.
  - Run `make ci` after the last source change.
  - Run the language checker and `git diff --check`.
  Resolution:
  - Added the current gix LoopAware pixel to the published Pages artifact.
  - Added a documentation package test for the exact current site identity.
  - The focused test and `make ci` passed.
  - Changed files: `.mprlab/ISSUES.md`, `CHANGELOG.md`, `docs/index.html`, and `docs/readme_config_test.go`.
  - Event contracts: none.

- [x] [B078] (P0) Keep the default branch terminal during sync.
  Reported on 2026-08-22 during a real `QwenOC` sync with Gix v1.7.5.
  Expected result:
  Gix treats the remote default branch as terminal and commits dirty work to an explicit default target.
  Actual result:
  Historical `branch.master.gix-review-base` config makes Gix classify the default branch as a merged review branch.
  Gix rejects dirty work and recommends `--stash`.
  Requirements:
  - Treat the remote default branch as terminal before review-chain planning.
  - Remove obsolete review-base config when sync resolves its target as the default branch.
  - Remove obsolete review-base config after default promotion.
  - Remove obsolete review-base config when default skips an already-default repository.
  - Preserve review-base config for non-default review branches.
  Validation:
  - Reproduce the historical merged pull request with the current default branch at its exact former head.
  - Verify that explicit dirty sync commits and pushes the default branch.
  - Verify that sync removes the obsolete review-base config without a pull request lookup.
  - Verify review-base removal after default promotion and during an already-default skip.
  - Run focused tests and complete CI.
  Resolution:
  Gix now treats the remote default branch as terminal before review-chain planning.
  One Git config owner reads, records, and removes each review base.
  Sync and default reconciliation remove all obsolete review-base values for the default branch.
  Non-default review branches retain their recorded review bases.
  Compiled CLI tests reproduce the historical merged head, dirty sync, default promotion, and already-default skip.
  The focused tests, `make test-fast`, and full `make ci` passed on 2026-08-22.
  Review follow-up on 2026-08-22:
  An unscoped read can find a review base in global or included config.
  The local removal then fails because the local config has no matching value.
  Case-insensitive default matching can remove metadata from a case-distinct non-default branch.
  Follow-up requirements:
  - Use the physical local config for each review-base read, write, and removal.
  - Ignore review-base values from global and included config.
  - Compare the target and resolved default branches with exact Git branch case.
  - Preserve non-default metadata when case differs and migration stops before promotion.
  Follow-up validation:
  - Verify that an included review base does not block an already-default command.
  - Verify that an included review base remains unchanged.
  - Verify that `Master` does not authorize cleanup for `master`.
  - Verify that failed migration preserves the case-distinct `master` review base.
  - Run focused tests and complete CI.
  Follow-up resolution:
  Review-base operations now use the physical local config without includes.
  Global and included values cannot enter local review-base reconciliation.
  Default reconciliation now compares branch names with exact case.
  The included-config regression preserves its inherited value and completes the already-default command.
  The case-distinct regression rejects the dirty migration and preserves `branch.master.gix-review-base`.
  The focused tests, `make test-fast`, and full `make ci` passed on 2026-08-22.

- [x] [B077] (P0) Retain a semantic correction for its next audit.
  Reported on 2026-08-21 during a real `download_your_data` strict stash sync with Gix v1.7.4.
  Expected result:
  The next semantic audit examines the exact correction that did not have local replacement-intent proof.
  Actual result:
  Gix discards the correction and audits the original derived candidate again.
  The model cannot revise or approve its prior semantic result.
  Requirements:
  - Retain a structurally valid correction when local replacement-intent validation cannot prove its content.
  - Label that correction separately from a locally validated candidate.
  - Send the exact correction and its proof warning to the next semantic audit.
  - Reject an approval sentinel for a correction without replacement-intent proof.
  - Accept only a later locally valid corrected result.
  - Accept a locally valid correction immediately.
  - Reject conflict markers, invalid envelopes, exact BASE content, and lossy additive content.
  - Preserve provider failure behavior, the four-attempt bound, and exact rollback.
  Validation:
  - Replay the four reported `download_your_data` conflict regions through the compiled CLI.
  - Return an equivalent region-four correction that uses different words.
  - Verify that the next request contains the exact correction and its proof warning.
  - Repair that correction and preserve the exact resolved file and stash inventory.
  - Verify hard rejection, bounded exhaustion, and provider failure behavior.
  - Run focused tests and complete CI.
  Resolution:
  Gix now retains a structurally valid semantic correction when deterministic replacement-intent validation cannot prove it.
  The next repair request contains the exact correction, a separate candidate label, and the proof warning.
  An approval sentinel cannot accept a correction without replacement-intent proof.
  A later locally valid correction completes immediately.
  The compiled four-region replay returns an equivalent region-four correction, verifies the next request, and repairs the exact file.
  The alias-collision replay rejects a lossy correction and approval before it accepts a locally valid correction.
  Both compiled replays preserve the resolved file and stash inventory.
  Existing tests preserve hard validation, the four-attempt bound, immediate provider failure, and exact rollback.
  Focused tests and full `make ci` passed on 2026-08-21.
  Review follow-up on 2026-08-21:
  The compiled alias-collision replay returned a locally valid correction before it returned an approval sentinel.
  The replay did not verify approval rejection for a correction without replacement-intent proof.
  Follow-up requirements:
  - Return an approval sentinel while the semantic correction does not have replacement-intent proof.
  - Verify approval rejection through the compiled CLI.
  - Return a locally valid correction after the approval rejection.
  Follow-up resolution:
  The compiled replay now returns a lossy correction, an approval sentinel, and a locally valid correction in that order.
  Gix rejects the approval on the second request and accepts the valid correction on the third request.
  The replay verifies the rejection message, exact resolved file, and stash inventory.
  The focused replay and full `make ci` passed on 2026-08-21.

- [x] [B076] (P0) Accept a valid correction from semantic audit.
  Reported on 2026-08-21 during a real `download_your_data` strict stash sync.
  Expected result:
  The first locally valid semantic audit result completes the conflict region.
  Actual result:
  Gix requires a later approval sentinel after a valid correction.
  Gix discards the correction when it arrives on the final attempt.
  Requirements:
  - Use the current candidate when the auditor returns the approval sentinel.
  - Use corrected content when the auditor returns a locally valid content envelope.
  - Retry semantic audit only when the audit result is invalid.
  - Preserve the four-attempt bound and provider failure behavior.
  - Preserve exact rollback when no valid semantic result exists.
  Validation:
  - Verify generated and derived candidates with approval and correction audit results.
  - Verify recovery from one invalid audit result and exhaustion after four invalid results.
  - Replay the four reported `download_your_data` conflict regions through the compiled CLI.
  - Return two invalid region-four corrections before one valid correction.
  - Complete the sync without a separate approval request for the valid correction.
  - Replay the reported `llm-proxy` replacement and deletion conflicts through the compiled CLI.
  - Preserve the exact resolved file and stash inventory.
  - Run focused tests and complete CI.
  Resolution:
  Gix now uses the first valid result while semantic audit is active.
  The approval sentinel selects the current candidate.
  A locally valid content envelope selects its corrected content.
  Only an invalid audit result consumes another bounded attempt.
  A table-driven test covers generated and derived candidates, both valid result forms,
  invalid-result recovery, and bounded exhaustion.
  The compiled `download_your_data` replay failed on `v1.7.3` before the source code change.
  It now rejects two invalid region-four corrections and accepts the third valid correction.
  The compiled `llm-proxy` replay accepts its replacement and deletion corrections in one audit request each.
  Both replays preserve their exact file, Git, and stash contracts.
  Focused tests and full `make ci` passed on 2026-08-21.

- [x] [B075] (P0) Allow an audited semantic candidate to delete one conflict region.
  Reported on 2026-08-21 while replaying the exact `llm-proxy` lifecycle conflict.
  Expected result:
  Gix can select the incoming deletion of an obsolete schema assertion.
  Actual result:
  Gix uses an empty candidate string to mean that no candidate exists.
  A newline candidate completes audit but leaves an extra byte in the merged file.
  Requirements:
  - Track candidate availability separately from candidate content.
  - Accept adjacent content sentinels as an empty replacement region.
  - Send an empty locally validated candidate through semantic audit.
  - Preserve the exact merged file bytes after region deletion.
  - Preserve empty provider-response rejection and bounded audit attempts.
  Validation:
  - Reproduce both conflict regions from the reported `llm-proxy` commits.
  - Select `TestOperationalRepositoryOwnsVersionlessLifecycle` in the first region.
  - Delete the obsolete schema-version assertion in the second region.
  - Verify the exact incoming file, merge parents, push, and clean status.
  - Run focused tests and complete CI.
  Resolution:
  Gix now tracks candidate availability separately from candidate content.
  Adjacent content sentinels represent an empty conflict region.
  Gix sends an empty locally validated candidate through semantic audit.
  The compiled CLI replay selects `TestOperationalRepositoryOwnsVersionlessLifecycle` and deletes the obsolete assertion.
  The result matches the exact incoming file and has the correct merge parents.
  The replay pushes the result and leaves a clean status.
  A raw empty provider response remains invalid.
  Focused tests and `make ci` passed on 2026-08-21.

- [x] [B074] (P0) Allow semantic choice between replacement alternatives.
  Reported on 2026-08-21 after `gix sync` exhausted four semantic candidates.
  Expected result:
  Gix lets semantic audit select one alternative when both sides replace the same base tokens differently.
  Actual result:
  Gix requires the exact replacement from each alternative before semantic audit.
  The model alternates between valid alternatives until all attempts stop.
  Requirements:
  - Require exact replacement intent only for compatible edits.
  - Require one replacement alternative before semantic audit.
  - Do not require all mutually exclusive alternatives in one candidate.
  - Preserve both concurrent insertions at the same position.
  - Preserve non-overlapping replacement intent.
  - Preserve BASE-only rejection, bounded attempts, and exact rollback.
  - Report audit exhaustion without a malformed nil error.
  Validation:
  - Reproduce the `SchemaV4`, `SchemaV5`, and `Versionless` conflict through the compiled CLI.
  - Accept one replacement alternative before semantic audit.
  - Reject a candidate that preserves neither replacement alternative.
  - Reject a candidate that loses an independent replacement.
  - Exhaust unapproved audit corrections with an actionable error.
  - Run focused tests and complete CI.
  Resolution:
  Gix now identifies conflicting non-insertion token edits as replacement alternatives.
  Local validation requires one alternative, every compatible edit, and all concurrent insertions.
  The semantic candidate and audit prompts apply the same symmetric contract to both sides.
  The compiled CLI reproduces the `SchemaV4`, `SchemaV5`, and `Versionless` conflict.
  It accepts `Versionless` with the independent `strict` edit, completes audit, commits the merge, and pushes a clean result.
  Focused rollback regressions reject candidates that preserve neither alternative or truncate independent content.
  Bounded audit exhaustion reports unapproved corrections without a malformed nil error.
  Focused tests and `make ci` passed on 2026-08-21.
  Exact-scenario follow-up on 2026-08-21:
  The reported `download_your_data` region still rejects a candidate that contains the complete upstream region.
  Token-level edit context misclassifies unchanged common fragments inside the complete match.
  Follow-up requirements:
  - Accept a complete normalized side-region match before fragment checks.
  - Preserve rejection when only an unrelated replacement fragment exists.
  - Pass the four-region compiled strict-stash replay.
  Follow-up resolution:
  Gix now accepts a complete normalized side region before fragment validation.
  It also integrates compatible opposite-side edits into that complete region.
  The four-region compiled strict-stash replay matches the reported `download_your_data` conflict.
  The replay preserves the exact combined document and the original stash inventory.
  The unrelated-fragment regression still rejects a lossy candidate before semantic audit.
  Focused tests and `make ci` passed on 2026-08-21.
  Acceptance regression failure on 2026-08-21:
  The fixture used the reported conflict regions, but its model stub returned the prepared result.
  The regression validated an ideal candidate instead of candidate generation.
  Additional requirements:
  - Cover conflicting replacement alternatives through one general contract.
  - Cover compatible edits inside a coarse conflict region.
  - Cover deletion as a valid replacement alternative.
  - Do not return a prepared result during semantic candidate generation.
  - Require each derivable conflict region to start with semantic audit.
  - Cover the reported conflict structures through the compiled CLI.
  - Keep the acceptance tests failing until Gix derives the candidates.
  Additional validation:
  - Confirm that the idealized regression passes before the test refactor.
  - Confirm that each refactored regression fails on an unexpected semantic candidate request.
  Regression refactor on 2026-08-21:
  The prepared-candidate replay passed before the refactor.
  The new strategy guard fails for all four generalized replacement forms.
  Both compiled CLI regressions fail on the first unexpected semantic candidate request.
  This test-only step does not include a production implementation change.
  Final resolution on 2026-08-21:
  Gix now calculates each side's token edits once.
  Each token edit keeps its original base range.
  Compatible edits and same-position insertions produce one deterministic candidate.
  Conflicting replacements use the local alternative plus each compatible incoming edit.
  Local validation accepts an exact whitespace-normalized derived candidate.
  This candidate combines one complete variant with all compatible opposite token edits.
  Gix sends every derived candidate directly to semantic audit.
  The `llm-proxy` lifecycle and `download_your_data` stash compiled replays now pass.
  Full `make ci` passed on 2026-08-21.
  Review follow-up on 2026-08-21:
  The old edit rule combined independent replacements across unchanged whitespace.
  This rule made a compatible insertion conflict with the combined replacement.
  BASE `foo bar`, OURS `FOO BAR`, and THEIRS `foo, bar` then produced `FOO BAR`.
  The result lost the incoming comma before semantic audit.
  Follow-up requirements:
  - Keep each original token edit boundary during compatibility checks.
  - Keep each original token edit boundary during replacement intent validation.
  - Preserve an insertion inside unchanged whitespace that separates independent edits.
  - Reject a derived candidate that omits the insertion.
  - Keep the two reported compiled CLI replays valid.
  Follow-up resolution:
  Gix now keeps each original token edit boundary for compatibility and intent validation.
  Region validation calculates both edit sets once and uses them for all local checks.
  An exact derived candidate contains one complete variant and all compatible opposite edits.
  The `foo bar` regression now derives `FOO, BAR`.
  A candidate without the comma fails local validation.
  The `llm-proxy` lifecycle and `download_your_data` stash compiled replays passed.
  Focused tests passed on 2026-08-21.
  Full `make ci` passed on 2026-08-21.

- [x] [B073] (P0) Ignore whitespace when validating merge replacement intent.
  Reported on 2026-08-20 after `gix sync master --stash` rejected four semantic candidates.
  Expected result:
  Gix accepts a candidate when it keeps each replacement's non-whitespace content in the correct order.
  Actual result:
  Gix uses a raw substring comparison. A different line wrap causes a false missing-intent error.
  Requirements:
  - Compare replacement intent without whitespace.
  - Preserve the exact non-whitespace content and order.
  - Report all missing OURS and THEIRS replacement content in one error.
  - Preserve additive validation, semantic audit, bounded attempts, and exact rollback.
  Validation:
  - Reproduce a multiline stash conflict through the compiled CLI.
  - Return a valid semantic candidate that changes only line wrapping.
  - Verify that local validation accepts the candidate before semantic audit.
  - Verify that one-sided loss reports all missing replacement content.
  - Run focused tests and complete CI.
  Resolution:
  Gix now removes Unicode whitespace from each replacement and candidate before comparison.
  It reports every missing OURS and THEIRS replacement fragment in one error.
  The compiled CLI regression reproduces a multiline `--stash` conflict.
  It accepts the reflowed candidate, completes semantic audit, and finalizes the exact invocation stash.
  Focused tests and `make ci` passed on 2026-08-20.
  Review finding on 2026-08-20:
  A candidate can use an unrelated normalized match from a different location.
  This match can hide the loss of an edited occurrence.
  Follow-up requirements:
  - Require a new occurrence or an edit context match for each replacement intent.
  - Reject an unrelated normalized match before semantic audit.
  - Cover the failure through the compiled CLI.
  Follow-up resolution:
  Gix now requires the necessary normalized occurrence count or a matching edit context.
  An unrelated occurrence cannot satisfy this validation.
  The focused test covers occurrence counting and edit context matching.
  The compiled CLI rejects the lossy alias candidate before audit.
  It preserves the lossless stash candidate and completes strict sync.
  Focused tests and `make ci` passed on 2026-08-20.

- [x] [B072] (P0) Stop semantic repair after a provider request failure.
  Reported on 2026-08-20 after a strict-sync conflict request failed.
  Expected result:
  A failed provider round stops semantic repair and starts exact rollback.
  Actual result:
  Gix sent the request error as model feedback and repeated the complete provider round four times.
  Requirements:
  - Separate provider request failure from candidate rejection.
  - Use validation feedback only for returned candidates.
  - Stop semantic repair when the complete provider order returns no response.
  - Keep request retries in a separate typed provider policy.
  - Preserve typed LLM Proxy HTTP status without the raw response body.
  - Preserve exact pre-publication rollback.
  Validation:
  - Add compiled CLI coverage for an LLM Proxy `403` and OpenAI empty-response exhaustion.
  - Verify one provider round and bounded request counts.
  - Verify no validation-guided repair starts.
  - Run focused tests and complete CI.
  Resolution:
  Gix now stops semantic repair after one failed provider round.
  Only a returned candidate rejection supplies validation feedback for another attempt.
  LLM Proxy `v0.4.0` preserves a typed HTTP status without the raw response body.
  The repository and hosted CI now use Go `1.26.5`, as required by the client.
  Compiled CLI coverage verifies one proxy request, two OpenAI requests, and exact rollback.
  `make test-fast`, `make test-slow`, `make ci`, and `git diff --check` passed on 2026-08-20.
  Review finding:
  Gix classified a returned marker-bearing candidate as a provider failure.
  Follow-up resolution:
  Gix now keeps marker-bearing candidates in the bounded validation-guided repair loop.
  The compiled CLI test verifies marker feedback, a corrected candidate, semantic approval, and four bounded requests.
  Follow-up validation:
  `make test-fast` and all four bounded `make test-slow` shards passed.
  `make ci` passed formatting, lint, fast Go tests, and licensing tests.
  The unsharded integration package then reached the 350-second command limit while its tests continued to pass.

- [x] [B071] (P1) Delete the safe source branch after default migration.
  Reported on 2026-08-20 after `gix default master` ran for `tyemirov/QwenOC`.
  Expected result:
  The direct command deletes the local and remote source branches after all safety gates pass.
  Actual result:
  The command reports `safe_to_delete=true` but does not request source branch deletion.
  GitHub keeps the source branch and offers a pull request for its obsolete merge commit.
  Requirements:
  - Make the direct `gix default` command request source branch deletion.
  - Verify that the target contains the source changes before deletion.
  - Accept an ancestor source or equal source and target file content.
  - Retain a source branch that contains changes absent from the target branch.
  - Keep `delete_source_branch` as the explicit reusable workflow option.
  - Report both the safety result and the deletion result.
  Validation:
  - Reproduce the merged `main` and `master` branch graph through the compiled CLI.
  - Verify that the command deletes local and remote `main` when both branches have equal file content.
  - Reproduce source changes that are absent from the target branch.
  - Verify that the command retains the source branch and reports `source_deleted=false`.
  - Run focused tests and complete CI.
  Resolution:
  - The direct command requests source branch deletion.
  - The safety gate accepts an ancestor source or equal branch file content.
  - The safety gate retains a source branch with changes absent from the target branch.
  - The result reports `safe_to_delete` and `source_deleted` independently.
  - Compiled CLI tests reproduce equal merged branches and divergent branches.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-20.
  Review finding:
  The source safety gate reads local branch refs.
  A stale checkout can hide remote source commits and permit unsafe remote deletion.
  Additional requirements:
  - Fetch the authoritative remote source and target refs before the safety check.
  - Compare the fetched remote commits instead of local branch commits.
  - Make remote source deletion conditional on the verified source commit.
  - Retain the remote source branch when its commit changes before deletion.
  Additional validation:
  - Reproduce a remote source commit that is absent from the stale local source branch.
  - Verify that the compiled CLI retains the remote source branch.
  - Verify that the deletion command includes the verified remote source commit.
  Follow-up resolution:
  - Gix fetches the authoritative remote source and target refs before the safety check.
  - Gix compares the fetched commit identities and file content.
  - The delete request includes the verified remote source commit.
  - Git rejects deletion when the remote source commit changes.
  - A failed remote deletion retains the local source branch.
  - Compiled CLI tests cover a stale checkout and a concurrent remote source change.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-20.

- [x] [B070] (P1) Treat an absent Pages site as a valid migration state.
  Reported on 2026-08-20 after `gix default master` ran for `tyemirov/QwenOC`.
  Expected result:
  The command treats an absent Pages site as a valid state and completes without a Pages warning.
  Actual result:
  The Pages endpoint returns `404` when the repository has no Pages site.
  Gix reports `PAGES-SKIP` because the GitHub adapter treats this state as an operation error.
  Gix also treats all Pages operation and response errors as noncritical warnings.
  Requirements:
  - Map a Pages endpoint `404` response to the disabled Pages state.
  - Reject empty, `null`, malformed, or unsupported successful Pages responses.
  - Stop migration when Gix cannot determine the Pages state.
  - Do not change the default branch after a genuine Pages state error.
  - Remove the obsolete `PAGES-SKIP` warning path.
  Validation:
  - Reproduce an absent Pages site through the GitHub adapter.
  - Run the compiled CLI command `gix default master` with that response.
  - Verify that the command changes the default branch without a Pages warning.
  - Reproduce a genuine Pages lookup failure through the compiled CLI.
  - Verify that the command fails before the default branch changes.
  - Run focused tests and complete CI.
  Resolution:
  - The GitHub adapter maps a Pages endpoint `404` response to the disabled Pages state.
  - The adapter rejects invalid successful Pages responses.
  - Default migration stops when a Pages operation or response error occurs.
  - The service no longer emits `PAGES-SKIP` for an unknown Pages state.
  - Adapter, service, and compiled CLI tests cover absent Pages sites and genuine lookup failures.
  - `make test-fast` and `make test-slow` passed on 2026-08-20.
  - Final `make ci` passed on 2026-08-20.

- [x] [B069] (P1) Close the obsolete pull request from the target branch.
  Reported on 2026-08-16 after `gix sync` created a `master` pull request against `main`.
  Expected result:
  `gix default master` closes the obsolete pull request after `master` becomes the default branch.
  Actual result:
  The command tries to change the pull request base from `main` to `master`.
  GitHub rejects the `master` to `master` pull request because the two branches have no different commits.
  Gix reports `PR-RETARGET-SKIP` and keeps `safe_to_delete=false`.
  Requirements:
  - Identify each open pull request whose head is the new default branch.
  - Close each obsolete pull request from the new default branch.
  - Do not try to change the base of that pull request to its head branch.
  - Keep other pull requests on the current retarget flow.
  - If closure fails, keep the pull request as a source-branch deletion blocker and report the exact warning.
  Validation:
  - Create an open `master` to `main` pull request.
  - Run the compiled CLI command `gix default master`.
  - Verify that the command closes the obsolete pull request.
  - Verify that the command does not change the base of the obsolete pull request.
  - Verify that successful closure removes that pull request from the source-branch safety gate.
  - Run focused tests and complete CI.
  Resolution:
  - Default migration closes each open pull request whose head is the new default branch.
  - Other pull requests keep the base-change flow.
  - A close failure reports `PR-CLOSE-SKIP` and keeps the pull request as a safety blocker.
  - The compiled CLI regression verifies closure, no base change, remote state, and `safe_to_delete=true`.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-16.
  Review finding:
  A pull request from another repository can use the same head branch name as the new default branch.
  The `headRefName` field does not include the head repository identity.
  A branch-only match can close an unrelated contributor pull request.
  Additional requirements:
  - Retain `headRepository.nameWithOwner` from `gh pr list`.
  - Close the pull request only when its head branch and head repository match the target repository.
  - Change the base of a same-named pull request from another repository.
  Additional validation:
  - Create a pull request from another repository with the new default branch name.
  - Run the compiled CLI command `gix default master`.
  - Verify that the command changes the base of that pull request.
  - Verify that the command does not close that pull request.
  Follow-up resolution:
  - The GitHub client retains `headRepository.nameWithOwner` for each listed pull request.
  - Default migration closes a target-named pull request only when its head repository matches the target repository.
  - Pull requests from other repositories keep the base-change flow and remain safety blockers.
  - Service tests and compiled CLI tests verify both repository identities.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-16.

- [x] [B068] (P1) Reject a dirty default-branch promotion before mutation.
  Reported on 2026-08-16 after `gix default master` ran from a dirty `main` branch.
  Expected result:
  The command rejects the dirty worktree before it creates a branch, changes the checkout, pushes a branch, or updates GitHub.
  Actual result:
  `BranchMigrationOperation.Execute` creates the target branch and checks it out.
  The operation also pushed `origin/master` at the `main` commit before the clean-worktree check.
  `Service.Execute` then rejects the dirty worktree and leaves the earlier mutations in place.
  Requirements:
  - Make sure that the worktree is clean before target branch creation, checkout, or remote push.
  - Run all nonmutating preflight checks before the first mutation.
  - If preflight fails, preserve the starting checkout, local refs, remote refs, worktree contents, and index.
  - Do not change workflows, Pages settings, the GitHub default branch, or pull requests after a dirty-worktree rejection.
  Validation:
  - Create a dirty `main` branch with no local or remote `master` branch.
  - Run the compiled CLI command `gix default master`.
  - Verify that the command fails with the clean-worktree error.
  - Verify that `main` stays active and that local and remote `master` refs remain absent.
  - Verify that the worktree contents and index stay unchanged.
  - Verify that Git and GitHub logs contain no mutating command.
  Resolution:
  - `migrate.Service` now owns target branch creation, checkout, and remote publication.
  - Option validation, the clean-worktree check, and credential validation complete before target preparation.
  - A service test verifies that dirty-worktree preflight runs only `git status`.
  - A compiled CLI regression covers staged, unstaged, and untracked changes with no local or remote `master` branch.
  - The regression verifies exact preservation of the checkout, commit, index, repository refs, remote refs, file contents, workflow, and GitHub state.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-16.

- [x] [B067] (P1) Use the repository default branch during strict sync.
  Reported on 2026-08-15 after `gix sync master` ran from a dirty `main` branch.
  Expected result:
  `gix sync master` treats `master` as an ordinary target when the repository default branch is `main`.
  Actual result:
  Sync treats `master` as the base branch, compares `main` with absent `origin/master`, and restores `main` without creating `master`.
  Review finding on 2026-08-15:
  Audit can report the local branch as `RemoteDefaultBranch` when metadata and the remote-tracking symbolic `HEAD` are absent.
  Strict sync trusts this value and can push an ordinary branch without a pull request.
  Review findings on 2026-08-16:
  A task-defined strict sync can contain the obsolete `base_branch` option.
  The action gives no error and uses the remote default branch.
  A single-branch clone can exclude the remote default branch from its fetch refspec.
  Strict sync resolves that default branch but does not create its remote-tracking ref.
  Requirements:
  - Resolve strict sync behavior from the repository default branch.
  - Do not use a branch name to select default-branch behavior.
  - Treat `main`, `master`, and all other branch names as ordinary names.
  - Get the strict-sync default-branch identity from the remote symbolic `HEAD`.
  - Do not use audit fallback data to select default-branch behavior.
  - Reject the obsolete `base_branch` task option.
  - Fetch the resolved remote default branch into its remote-tracking ref.
  - Create a missing ordinary target from the current checkout when dirty work exists.
  - Commit the dirty work to the requested target and push that target.
  - Open the target pull request against the repository default branch.
  - Preserve rollback before publication and handoff after publication.
  Validation:
  - Reproduce dirty default branch `main` with no local or remote `master`.
  - Verify that sync creates and pushes `master` with the committed dirty work.
  - Verify that sync opens the `master` pull request against `main`.
  - Verify that sync does not compare `main` against absent `origin/master`.
  - Exchange the `main` and `master` roles and verify the same behavior.
  - Make metadata lookup fail on a dirty remote-backed ordinary branch.
  - Remove the remote-tracking symbolic `HEAD` before inspection.
  - Verify that sync opens a pull request against the remote default branch.
  - Run a task-defined strict sync with the obsolete `base_branch` option.
  - Verify that the action rejects the option before Git or GitHub mutation.
  - Clone only a nondefault branch from a repository whose default branch is different.
  - Verify that strict sync fetches and uses the remote default branch.
  - Preserve direct synchronization when the requested branch is the repository default branch.
  - Run focused tests and complete CI.
  Resolution:
  - Strict sync resolves the default branch from the remote symbolic `HEAD` after fetch.
  - Strict sync does not use audit fallback data to select default-branch behavior.
  - A remote that does not report a default branch stops sync before commit generation or publication.
  - Strict sync has no independent base-branch option or named branch default.
  - Default-branch promotion requires an explicit target branch.
  - Production Go logic has no `main` or `master` branch-name literals.
  - Compiled CLI tests exchange `main` and `master` as the default and target branches.
  - A compiled CLI regression makes metadata lookup fail while audit reports an ordinary local branch.
  - The regression updates and pushes that branch and opens its pull request against the remote default branch.
  - Focused tests and `make ci` passed on 2026-08-16.
  - The `branch.sync` action rejects `base_branch` before it runs a Git or GitHub operation.
  - Strict sync explicitly fetches the resolved default branch into its remote-tracking ref.
  - The explicit fetch does not change the configured fetch refspec.
  - Compiled CLI tests cover obsolete task configuration and a single-branch feature clone.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-16.

- [x] [B066] (P1) Stop repository cleanup after an operator interrupt.
  Reported on 2026-08-13 after an interrupt to `gix prs delete`.
  Expected result:
  An operator interrupt stops repository dispatch. The CLI exits without a repeated operation failure list.
  Actual result:
  The runner starts cleanup for queued repositories with a canceled context. It reports one failure for each repository and prints the list twice.
  Requirements:
  - Stop repository dispatch when the caller context is canceled.
  - Do not record cancellation as a repository failure.
  - Do not write shell execution errors for caller cancellation.
  - Exit with the standard interrupt status and no cancellation error text.
  - Preserve completed repository results and genuine operation failures.
  - Preserve a runner failure when cancellation and command completion occur at the same time.
  - Preserve an operation failure when a peer operation cancels the shared context.
  - Preserve operation outcomes completed before stage cancellation.
  Validation:
  - Add compiled CLI coverage that interrupts branch cleanup during `git ls-remote`.
  - Verify the CLI starts no queued repository after cancellation.
  - Verify stderr has no internal cancellation failure.
  - Add focused coverage for simultaneous cancellation and completion failures.
  - Add focused coverage for a partially completed canceled stage.
  - Run focused tests and complete CI.
  Resolution:
  - The workflow starts no queued repository operation after caller cancellation.
  - Shell execution returns caller cancellation without an error log.
  - The CLI exits with status 130 and no cancellation error text.
  - Compiled CLI coverage interrupts branch cleanup during `git ls-remote`.
  - Focused tests and `make ci` passed on 2026-08-13.
  - Shell execution preserves completed results and errors during simultaneous cancellation.
  - Workflow stages suppress only errors that match the context cancellation cause.
  - Partially completed stages retain completed operations in the public execution outcome.
  - Focused cancellation tests and `make ci` passed on 2026-08-13.

- [x] [B065] (P0) Keep required repair inputs on the patch line.
  Reported on 2026-08-12 after B063 and B064 were published as `v1.5.0` instead of `v1.4.1`.
  Expected result:
  A compatible release repair increments the patch version under the fixed `v1` policy.
  Actual result:
  The model treated required CLI inputs for the repair as optional public functionality and selected a minor release.
  Requirements:
  - Classify a required repair input by the restored operation, not by its new interface shape.
  - Keep optional new user functionality on the minor line.
  - Preserve incompatible and additive public contract classification.
  Validation:
  - Reproduce the B063 release-input repair from `v1.4.0`.
  - Verify `gix release next semver --fixed-major 1` selects `v1.4.1`.
  - Run focused tests and complete CI.

  Resolution:
  - The version decision now keeps required repair inputs in the compatible repair.
  - The compiled CLI test reproduced `v1.5.0` and now selects `v1.4.1`.
  - `make test-slow`, `make format`, and `make ci` passed on 2026-08-12.

- [x] [B064] (P1) Fetch a deleted pull request head before chain validation.
  Reported on 2026-08-11 during review of merged pull request chain handling.
  Observation:
  - GitHub can retain a merged pull request after branch deletion.
  - A repository can lack the final pull request head commit.
  - The ancestry check then fails before sync reaches the next merged base.
  Requirements:
  - Fetch the exact GitHub pull request head when the recorded commit is absent.
  - Verify the fetched commit against the GitHub head identity.
  - Preserve exact matching for an existing remote branch.
  - Preserve the branch reuse guard for local commits.
  - Fail with operation context when the head is unavailable or different.
  Validation:
  - Add compiled CLI coverage with a deleted branch and an absent local head commit.
  - Prove that sync follows the merged chain to `master`.
  - Run focused tests and complete CI.

  Resolution:
  - Sync now resolves the recorded head commit before the ancestry check.
  - If the commit is absent, sync fetches `refs/pull/<number>/head` without tags.
  - Sync verifies `FETCH_HEAD` against the GitHub head identity before chain traversal.
  - Compiled CLI coverage proves that sync fetches an absent head and reaches `master`.
  - `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-11.

- [x] [B063] (P0) An artifact successor rejects an empty SemVer range.
  Goal:
  Select one patch successor when a release system changes sealed outputs for
  the same source commit.

  Evidence:
  - Gateway published one LoopAware release from the current application commit.
  - Current release behavior produced different sealed output identities.
  - `gix release next semver` rejected the empty commit range.

  Requirements:
  - Accept exact previous and candidate output identities at the CLI boundary.
  - Require both identities and require different SHA-256 values.
  - Permit the output transition only when the latest SemVer tag identifies `HEAD`.
  - Select a patch successor without an LLM request.
  - Keep ordinary empty-range selection invalid.

  Deliverables:
  - Add one typed output-transition input to `gix release next semver`.
  - Record deterministic transition evidence in version decision contract v2.
  - Add compiled CLI coverage for the same-commit successor.

  Validation:
  - Prove the transition selects the next patch version.
  - Prove invalid transitions fail before an LLM request.
  - Run focused release tests and complete CI.

  Resolution:
  - Added paired canonical release output inputs for SemVer decisions.
  - Bound same-commit patch selection to deterministic transition evidence.
  - Preserved rejection of ordinary empty SemVer ranges.
  - Passed focused release tests and `make ci`.

  Review follow-up:
  Transition input could select an initial SemVer release when no eligible tag existed.

  Follow-up resolution:
  Transition mode now rejects an untagged, excluded-tag, or fixed-major history before initial version selection.
  Unit coverage verifies all three cases. The compiled CLI verifies the untagged case.
  `make test-fast`, `make test-slow`, and `make ci` passed on 2026-08-11.

- [ ] [B020] (P0) Investigate missing GitHub PR for branch after gix sync operation.
  Goal:
  Explain why `gh pr view -w` reports no pull requests for `gix/publish-seo-resource-hub-45-resource-pages-sitemap-and` in the SummerCan repository.
  Make sure that the correct pull request exists or can be created.
  Requirements:
  - Do not force-push, delete, or rename the branch without confirmation from the code owner.
  - Preserve all existing commits on this branch.
  - Use only standard Git and GitHub CLI operations available to the team.
  - Keep changes in the scope of this pull request association issue.
  Deliverables:
  - Give a diagnosis that explains why `gh pr view` cannot find the pull request.
  - Include an absent branch, a different fork, and a closed pull request in the diagnosis when applicable.
  - Give instructions to associate the existing branch with its pull request or create the correct pull request.
  - Update internal documentation for similar `gh pr view` failures when applicable.
  Validation:
  - From the affected branch, run `gh pr view` without extra flags and get the expected pull request details.
  - Verify that the GitHub web UI shows the correct head branch and base branch.
  - Verify that the documented steps explain or resolve the reported failure.
- [x] [B032] (P1) Fit the terminal audit report to the active terminal width.
  Reported on 2026-07-24.
  Observation:
  The default `gix audit` table takes every cell's natural display width.
  As a result, long repository paths and remote values make the output wider than the terminal.
  Requirements:
  - Resolve the active terminal width at the table-output boundary.
  - Keep the exact CSV and HTML export contracts unchanged.
  - Keep every audit field available.
  - When a horizontal grid cannot fit, render a bounded field/value table.
  - Do not silently drop columns.
  - Truncate constrained table cells with a visible ellipsis and preserve Unicode display-width alignment.
  Deliverables:
  - A responsive terminal audit renderer that never emits a table line wider than the active terminal width.
  - Public CLI regression coverage for a constrained terminal width and unchanged CSV/HTML output.
  - Updated operator documentation describing the responsive table behavior and full-fidelity export formats.
  Validation:
  - Run the compiled `gix audit` command with a constrained terminal width.
  - Verify that each table line stays within that width and shows each audit field label.
  - Existing table, CSV, HTML, delimiter-escaping, and wide-Unicode CLI contracts remain covered.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  The table renderer now reads the terminal size from stdout.
  It uses `COLUMNS` when captured output has no size query.
  It keeps a bounded horizontal grid where practical and uses a field/value layout below that threshold.
  CSV and HTML remain full-value exports.
  Public CLI coverage verifies compact and truncated horizontal layouts with display-width bounds and Unicode ellipses.
  `make format`, `make lint`, `make test`, and `make ci` passed on 2026-07-24.
- [x] [B033] (P1) Preserve audit table width handling in workflows.
  Reported on 2026-07-24.
  Observation:
  `gix workflow` wraps stdout so progress is flushed immediately.
  A table-format `audit report` step received that wrapper instead of stdout.
  The terminal-width detection stopped before it could use the terminal size or `COLUMNS`.
  As a result, workflow tables could exceed the available width.
  Requirements:
  - Preserve the stdout identity required by terminal-width detection through the workflow output wrapper.
  - Keep CSV and HTML output contracts unchanged.
  Deliverables:
  - Table-format workflow audit output that respects the active terminal width and `COLUMNS` when terminal-size inspection is unavailable.
  - Public CLI regression coverage for the wrapped workflow path.
  Validation:
  - A `gix workflow` audit report with `COLUMNS=40` renders every table line within 40 display columns.
  - Run `make ci` and `git diff --check`.
  Resolution:
  The flushing writer now exposes its underlying output for terminal-width detection, while retaining its flushing behavior. The workflow audit integration scenario verifies ellipsis and display-width bounds at 40 columns. README operator guidance now states that stdout workflow audit tables use the responsive renderer. `make ci` passed on 2026-07-24.
- [x] [B034] (P2) {M015} Reject fractional LLM Proxy request timeouts before conversion.
  Found on 2026-07-25 during review of the LLM Proxy client upgrade.
  Observation:
  Workflow LLM configuration accepts floating-point `timeout_seconds`, while the v0.2.46 request contract accepts only positive whole seconds.
  Integer division silently shortens values such as 1.9 seconds and changes sub-second values to zero.
  The client rejects these values only when it builds a request.
  Requirements:
  - Reject fractional `timeout_seconds` at the workflow configuration boundary with a contextual error.
  - Keep omitted or zero timeout values on the established default-timeout path.
  - Add regression coverage for sub-second and larger fractional values.
  Validation:
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  Workflow LLM configuration now rejects fractional `timeout_seconds` before constructing a client, while omitted and zero values retain the default-timeout path. Regression coverage verifies both sub-second and larger fractional values. `make format`, `make test`, `make lint`, and `make ci` passed on 2026-07-25.
- [x] [B035] (P1) Remove adopted sibling worktrees with read-only generated caches.
  Found on 2026-07-27 while `gix sync tyemirov/B096-sqlite-execution-engine` adopted a linked B096 worktree.
  Observation:
  Git can deregister a linked worktree and then fail to delete it.
  This failure occurs when an ignored generated directory lacks owner write permission, such as a read-only Go module cache.
  The partial removal leaves an orphaned directory and blocks the requested sync.
  Requirements:
  - Before removal, restore owner write and execute permission on directories under the validated non-main sibling worktree.
  - Limit the permission change to that exact worktree.
  - Do not follow symlinks, alter file permissions, use `sudo`, or widen cleanup beyond the worktree Gix already selected for adoption.
  - Preserve contextual failure errors if the filesystem still prevents removal.
  Validation:
  - Add public CLI coverage that adopts a sibling worktree with a read-only ignored cache.
  - Verify complete removal and a successful switch.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  Gix now prepares the validated non-main sibling worktree before `git worktree remove`.
  A non-symlink directory walk adds only owner write and execute bits.
  Files and symlink targets remain untouched.
  The public CLI regression creates a read-only ignored Go-style cache.
  It confirms full sibling removal and activation of the requested branch.
  `make format`, `make test`, `make lint`, `make ci`, and `git diff --check` passed on 2026-07-27.
- [x] [B036] (P0) Preserve dirty tracked files that match ignore rules during sync.
  Reported on 2026-07-27 after plain `gix sync` removed a valid edit to tracked `configs/.env.hecateapi.example` before rejecting an empty local branch.
  Observation:
  Sync classifies tracked paths that also match `.gitignore` as disposable generated files and runs `git restore --staged --worktree` on them before branch and pull-request validation. A tracked file remains repository-owned regardless of a matching ignore rule, so this path can destroy uncommitted user work even when sync ultimately fails.
  Requirements:
  - Treat every tracked modification, deletion, rename, and staged change reported by Git as authoritative dirty work, regardless of `.gitignore`.
  - Never restore or otherwise discard dirty tracked paths as part of sync.
  - Keep genuinely ignored untracked files outside the dirty-work commit flow through Git's canonical status behavior.
  - Remove the obsolete tracked-ignore filtering and restore contract instead of retaining a compatibility path.
  Validation:
  - Add public CLI coverage for a local branch with no commits beyond `origin/master` and no pull request.
  - Add a dirty tracked example environment file that matches `.gitignore`.
  - Run plain `gix sync` and verify that it commits, pushes, and opens the pull request.
  - Verify that the file contents do not change.
  - Preserve coverage that genuinely ignored untracked files are not staged.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  Sync now derives tracked and untracked path sets directly from Git status entries.
  Exact tracked paths use force staging, so matching ignore rules cannot block their changes.
  Untracked paths retain normal ignore-respecting staging.
  The cached-ignore inspection and tracked-path restore code were removed.
  Public CLI coverage reproduces the reported empty local branch with dirty `configs/.env.hecateapi.example`.
  It verifies that sync commits and pushes the file into a new pull request.
  The coverage retains ignored-untracked exclusion.
  `make format`, `make test`, `make lint`, and `make ci` passed on 2026-07-27.
- [x] [B038] (P0) Roll back rejected sync merges before returning control.
  Reported on 2026-07-28 after a clean `gix sync tyemirov/bugfix/B184-catalog-tile-final-font-fit` attempted to merge its open pull request base.
  The command rejected a lossy AI resolution and left two unmerged paths with staged base branch changes.
  Observation:
  Strict sync intentionally leaves a merge active when automatic conflict resolution is rejected, canceled, or times out.
  As a result, a command can fail and transfer its Git transaction plus a dirty index to the operator.
  Requirements:
  - Treat a merge started by strict sync as operation-owned until it is committed or rolled back.
  - When automatic resolution fails, run the canonical Git merge abort with a bounded cleanup context.
  - Keep the cleanup context usable after cancellation.
  - After successful rollback, leave the selected branch at its exact pre-merge commit.
  - Restore the pre-merge worktree state, report the rollback truthfully, and never push.
  - If rollback fails, preserve the exact failure and emit a manual handoff.
  - Distinguish the resolution failure from the rollback failure.
  - Keep the strict lossy-resolution rejection and PR-base synchronization contracts.
  - Do not add a compatibility path or silently accept model output.
  Validation:
  - Add public CLI coverage for a clean remote-backed pull-request branch with a conflicting remote review base.
  - Return a lossy AI resolution and verify that the command fails with a rollback event.
  - Verify that the target commit and contents remain unchanged.
  - Verify that no `MERGE_HEAD`, dirty status, or push exists.
  - Cover rollback under a canceled caller context and rollback-failure handoff through focused guardrail tests.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  Strict sync now aborts every merge whose observed conflicts cannot be resolved automatically.
  The abort uses a 30-second cleanup context that is separate from the canceled resolution context.
  Successful cleanup reports `AI_MERGE_ROLLBACK`.
  An abort failure retains both errors and reports `AI_MERGE_HANDOFF`.
  Public CLI coverage reproduces a clean pushed pull request branch with a conflicting review base.
  A lossy response leaves the exact target commit and contents, no `MERGE_HEAD`, an empty status, and no push.
  Existing lossy, timeout, and modify/delete scenarios prove the same rollback boundary.
  Focused tests cover cancellation-independent cleanup and rollback failure.
  `make format`, `make test`, `make lint`, `make ci`, and `git diff --check` passed on 2026-07-28.
  Review follow-up:
  The compiled CLI now converts Ctrl-C into caller-context cancellation.
  When cancellation prevents the first conflict query, strict sync inspects `MERGE_HEAD` through the separate cleanup context.
  Strict sync then aborts the merge.
  Public CLI coverage interrupts immediately after Git creates the conflicted index.
  It proves exact branch and content restoration, no `MERGE_HEAD`, clean status, no LLM request, and no push.
- [x] [B039] (P1) Pin license rollout clones to their inspected commits.
  Reported on 2026-07-28 during review of F011.
  Observation:
  The read-only plan verified license blobs through a repository default branch name.
  Apply later cloned that moving branch tip.
  As a result, a branch advance could change the files used as the mutation base after planning passed.
  Requirements:
  - Resolve one immutable commit for every non-empty default branch and inspect license blobs through that commit.
  - Reset each sparse clone to the corresponding inspected commit before any workflow mutation.
  - Prevent the workflow's initial fetch from fast-forwarding the pinned local default branch.
  - Fail closed when the inspected commit cannot be fetched.
  Validation:
  - Advance a Git-backed default branch after inspection.
  - Verify that clone preparation leaves `HEAD` and `LICENSE` at the inspected commit.
  - Verify the same result after the workflow-equivalent fetch and pull sequence.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  Live inventory now carries the exact default-branch commit used for root license-blob inspection. Apply fetches that SHA, resets the sparse clone to it, and removes the local default branch's moving upstream before Gix runs. Focused licensing coverage passes with a real branch-advance regression.
- [x] [B040] (P2) Validate existing license rollout pull requests before skipping them.
  Reported on 2026-07-28 during review of F011.
  Observation:
  Apply treated each open draft on the deterministic rollout branch as completed without proof of its base, history, or changed files.
  As a result, a stale or modified draft could bypass cloning and count as a successful reviewed rollout.
  Requirements:
  - Require the draft to use the reviewed base branch and exact inspected base commit.
  - Require the deterministic same-repository head branch and one canonical rollout commit.
  - Compare the complete changed-file set with the bundle from the reviewed profile.
  - Compare the resulting root license blobs with that bundle.
  - Reject aliases and unrelated changes.
  - Read the pull request again after validation.
  - Fail closed if its state, base, head, or changed-file count moved during inspection.
  Validation:
  - Accept a matching draft.
  - Reject incorrect base names or commits, noncanonical history, and extra or modified files.
  - Reject a head revision that moves during validation.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make license-rollout-plan`, and `git diff --check`.
  Resolution:
  Existing and new rollout pull requests now pass the same immutable-base, single-commit, changed-path, blob, root-bundle, and final-snapshot validation.
  Their URLs count as prepared only after this validation.
  Focused licensing coverage exercises every rejection boundary.
  `make format`, `make test`, `make lint`, `make ci`, `make license-rollout-plan`, and `git diff --check` passed on 2026-07-28.
  The live plan reverified 103 repositories, 97 eligible rollouts, and six review holds without mutation.
- [x] [B041] (P0) Resolve AI merge conflicts by semantic region instead of full-file reproduction.
  Reported on 2026-07-28 after `gix sync bugfix/B038-rollback-failed-ai-merge` encountered additive conflicts in `.mprlab/ISSUES.md` and `CHANGELOG.md`, received an AI response, and rejected it for not preserving non-conflicting content.
  Observation:
  The merge resolver sends complete BASE, OURS, and THEIRS files to the model and requires another complete file as output.
  The reported conflict repeats approximately 145,000 input characters.
  It asks the model to reproduce approximately 50,000 characters under an 8,192-token output limit.
  Only one inserted issue region conflicts.
  The byte-preservation guard correctly rejects truncation, but the full-file contract makes a clean semantic resolution unreliable.
  Requirements:
  - Parse every marker-bearing worktree file into exact non-conflicting regions and explicit OURS, BASE, and THEIRS conflict regions.
  - Reconstruct complete files locally, directly accepting only byte-identical, unilateral, and marker-free current-stage cases because they contain no two-sided semantic choice.
  - Require semantic LLM audit for every marker-bearing region changed by both sides, including append-only issue/changelog insertions.
  - Derive lossless concurrent-insertion and non-overlapping-token candidates locally, but treat them only as proposals that the model must approve or correct.
  - For an overlapping semantic region without a safe local candidate, send only one region at a time.
  - Require a locally validated candidate and an explicit semantic audit.
  - Send each rejection to a bounded repair attempt.
  - Give each semantic attempt enough time to exhaust the configured provider order.
  - Do not share one deadline across all files, regions, providers, and repairs.
  - Reject obvious one-sided loss and require both BASE-to-OURS and BASE-to-THEIRS replacement intent before semantic audit.
  - Roll back through the B038 operation-owned merge boundary only after all bounded semantic strategies stop.
  - Also roll back when cancellation or an unrecoverable Git or filesystem failure prevents more resolution.
  - Remove the obsolete full-file response contract.
  - Do not retain a compatibility path.
  Validation:
  - Add public CLI coverage for a clean pull-request branch with large issue and changelog files.
  - Insert different review-base entries at the same anchors.
  - Do one region-scoped semantic audit for each conflict.
  - Exclude untouched file tails from both requests.
  - Include every local and incoming entry exactly once.
  - Preserve untouched content byte-for-byte.
  - Push the merge commit and leave no conflict or dirty state.
  - Prove a rejected one-sided semantic candidate receives exact validator feedback, is repaired, passes an explicit audit, and commits without rollback.
  - Cover deterministic/token strategy selection plus lossy-response exhaustion, per-attempt timeout exhaustion, cancellation, marker-free modify/delete, cached-diff validation, and rollback-failure handoff.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Initial implementation:
  Marker-bearing conflicts use Git diff3 regions and region-scoped LLM requests.
  Required response sentinels preserve boundary whitespace.
  Gix reconstructs untouched bytes locally, and empty-BASE concurrent insertions require both complete sides.
  Marker-free deletion semantics and the operation-owned rollback boundary remain strict.
  Public CLI coverage reproduces the large issue and changelog case.
  It verifies a clean pushed merge that contains every entry exactly once.
  Follow-up reported on 2026-07-28:
  A single rejected region candidate still reaches rollback immediately.
  The conflict can have a deterministic high-fidelity resolution, or the model can repair its candidate from exact validation feedback.
  Rollback is recovery from exhausted resolution, not a primary conflict-resolution strategy.
  Intermediate implementation:
  Strict sync now exhausts a fidelity-first ladder.
  It reconstructs untouched bytes locally.
  It resolves authoritative identical, unilateral, append-only issue or changelog, and marker-free current-stage cases without an LLM.
  It derives bounded non-overlapping token candidates for audit.
  Each semantic candidate must preserve both replacement intents and receive explicit auditor approval.
  Rejections feed up to four repair or audit attempts.
  Each attempt gives every configured provider one request with sufficient time.
  Git cached-diff validation gates the merge commit.
  Rollback is reachable only after strategy exhaustion, caller cancellation, or unrecoverable local failure.
  Public CLI coverage proves that the reported large additive case makes zero LLM calls and pushes a clean exact merge.
  An initially one-sided candidate is repaired and audited without rollback.
  Exhaustion, timeout, cancellation, marker-free deletion, index validation, and rollback-failure coverage remain green.
  `make format`, `make test`, `make lint`, `make ci`, and `git diff --check` passed on 2026-07-28.
  Correction reported on 2026-07-29:
  A minimum number of LLM calls is not an objective.
  For many two-sided conflicts, the model is the best owner of semantic resolution.
  Deterministic reconstruction must protect exact content and provide high-fidelity candidates.
  The LLM remains the semantic decision-maker, and rollback remains the lowest-priority recovery strategy.
  Resolution:
  Strict sync now reconstructs untouched file bytes locally.
  It directly accepts only identical, unilateral, and marker-free current-stage decisions.
  Each marker-bearing region changed by both sides enters semantic LLM review.
  Concurrent insertions and compatible token edits provide lossless local candidates for the auditor.
  Overlapping regions start with model generation.
  The model can approve or correct a candidate.
  Additive and replacement-intent validation prevents either side from disappearing.
  Exact rejection feedback drives up to four repair or audit attempts with the complete provider order.
  Git cached-diff validation gates the merge commit.
  Rollback remains final recovery after strategy exhaustion, cancellation, or unrecoverable local failure.
  Public CLI coverage proves that the reported large issue and changelog case does exactly two region-only audits.
  The requests do not expose either stable file tail.
  The result preserves each entry once, pushes the merge commit, and leaves a clean worktree.
  Repair, exhaustion, timeout, cancellation, marker-free deletion, index validation, and rollback-failure coverage are green.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
- [x] [B042] (P0) Restore the starting checkout when an explicit target sync fails.
  Reported on 2026-07-29 after `gix sync bugfix/B038-rollback-failed-ai-merge` ran from B041.
  The command adopted and removed the linked B038 worktree before conflict resolution failed.
  Observation:
  B038 restores the selected target branch to its pre-merge commit.
  The wider strict-sync operation still leaves that target active and keeps an adopted sibling worktree removed.
  As a result, a failed command can change the caller branch and valid worktree topology after a successful merge abort.
  Requirements:
  - Snapshot the starting checkout and every valid registered worktree before strict sync mutates branches or adopts a sibling.
  - On failure, restore the starting named or detached checkout.
  - Then reattach detached main worktrees or recreate removed linked worktrees at their original paths.
  - Run checkout and worktree cleanup through a bounded context that remains usable after caller cancellation.
  - Restore a user stash only after cleanup returns to the starting checkout.
  - Preserve the original sync error.
  - Emit an explicit rollback event after successful restoration.
  - If restoration fails, emit a distinct manual handoff that retains the cleanup error.
  - Keep successful explicit-target behavior unchanged: the requested branch remains active only after the complete sync succeeds.
  - Treat filesystem-identical path aliases, including macOS `/var` and `/private/var` spellings, as the same worktree.
  Validation:
  - Add public CLI coverage with a source branch in the current checkout and a target branch in a linked sibling.
  - Exhaust a semantic merge on the target.
  - Restore the exact source commit and files.
  - Recreate the clean target sibling at its original path and commit.
  - Leave no `MERGE_HEAD` and do no push.
  - Add a focused filesystem-identity guardrail and preserve every existing strict-sync/worktree-adoption scenario.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Strict sync now snapshots the caller checkout and valid registered worktrees before target switching or sibling adoption.
  After a later failure, cancellation-independent bounded cleanup restores the starting named branch or detached commit.
  It then reattaches a detached main worktree or recreates removed linked worktrees at their original paths.
  It restores a caller stash last.
  The original sync failure remains primary.
  Successful cleanup emits `SYNC_SWITCH_ROLLBACK`.
  Cleanup failure retains both errors and emits `SYNC_SWITCH_HANDOFF`.
  Successful explicit-target sync still leaves the target active.
  Public CLI coverage exhausts semantic resolution after adoption of a linked target.
  It proves restoration of the exact source checkout and clean target sibling with no `MERGE_HEAD` or push.
  A focused guardrail covers filesystem-identical path aliases.
  The branch was verified against exact `origin/master` commit `b1357e4567b18fd65c5d68e01b72f1303f893176`.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
- [x] [B043] (P0) Reject sync while an operator-owned revert is active.
  Reported on 2026-07-29 after plain `gix sync` ran with a resolved but unfinished `git revert`.
  The command failed when it tried to switch to the active branch.
  Observation:
  Strict sync treats the staged and unstaged revert state as ordinary dirty work, fetches the remote, and then re-enters the selected branch. Git rejects that switch while `REVERT_HEAD` exists. Merely skipping the redundant switch would be unsafe because dirty-sync clustering resets and restages the sequencer-owned index before committing. The revert predates the command and is operator-owned, so Gix must not continue, abort, quit, or repartition it implicitly.
  Requirements:
  - Inspect `REVERT_HEAD` at the strict-sync boundary before fetch, branch/worktree mutation, stash, index reset, LLM dispatch, commit, or push.
  - Reject an active revert with an actionable message naming the explicit `git revert --continue`, `git revert --abort`, and `git revert --quit` choices.
  - Preserve the exact starting commit, branch, index, worktree, untracked files, and `REVERT_HEAD`.
  - Do not reinterpret the pending revert as dirty-sync clusters.
  - Treat an unexpected revert-state inspection failure as a contextual sync error instead of assuming no revert is active.
  - Keep operation-owned merge rollback unchanged.
  - Do not add automatic ownership transfer or a compatibility path for pre-existing Git transactions.
  Validation:
  - Add public compiled-CLI coverage for a resolved but unfinished revert with staged and unstaged content.
  - Verify that sync fails before mutation and preserves exact Git state.
  - Verify that sync makes no LLM request or mutating Git call.
  - Add focused guardrails for active, absent, and uninspectable `REVERT_HEAD` state.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Strict sync now inspects `REVERT_HEAD` before each possible mutation or LLM request.
  An active operator-owned revert fails with explicit continue, abort, and quit choices.
  An unexpected inspection failure also stops sync.
  Public compiled-CLI coverage reproduces the reported revert with staged, unstaged, and untracked state.
  It proves exact preservation with no mutating Git or LLM call.
  Focused coverage verifies active, absent, and uninspectable revert state.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
  Review follow-up:
  The first preflight resolved the ambiguous revision name `REVERT_HEAD` only in the caller worktree.
  It falsely rejected an ordinary branch or tag with the same name.
  It also missed a per-worktree revert in an adoptable sibling.
  The final preflight lists each valid registered worktree and resolves its exact `REVERT_HEAD` Git path.
  It validates a present file as a canonical commit identifier and rejects before fetch.
  Public compiled-CLI regressions prove that an active sibling revert remains byte-for-byte unchanged.
  An ordinary branch named `REVERT_HEAD` does not block sync.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed for the review follow-up on 2026-07-29.
- [x] [B044] (P0) Make strict sync ownership-aware and transactional.
  Requested on 2026-07-29.
  Goal:
  Replace command-specific strict-sync recovery patches with one durable state transition.
  Distinguish operator-owned Git operations from Gix mutations across the caller and target sibling worktrees.
  Requirements:
  - Build one immutable preflight plan before fetch, LLM access, checkout changes, index changes, commits, or pushes.
  - Inspect exact per-worktree Git administrative paths.
  - Reject each pre-existing Git operation that strict sync could disturb.
  - Treat ordinary branches or tags named like Git administrative markers as ordinary refs.
  - Snapshot the exact caller and target-sibling checkout, commit, index, contents, and stash list.
  - Complete the snapshot before the first Gix local mutation.
  - On a pre-publication failure, restore that snapshot and worktree topology.
  - If restoration fails, preserve recovery state and emit an explicit handoff.
  - Restore and validate an invocation-owned `--stash` before reporting `SYNCED`.
  - Resolve safe conflicts through the current bounded semantic conflict engine.
  - Retain the stash after each unresolved failure.
  - Keep remote push and review-request creation as the final publication boundary.
  - Express acceptance as three declarative compiled-CLI integration tables: operator-owned preflight, failure rollback, and successful finalization.
  Validation:
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Strict sync now builds one exact per-worktree operation plan.
  It rejects operator-owned Git operation state before fetch and ignores ordinary marker-like refs.
  Its local transaction snapshots branch refs, commits, index state, contents, stashes, and adoptable worktree topology.
  Sibling publication is deferred to the normal target push.
  A pre-push failure restores the complete snapshot.
  A post-push failure preserves forward recovery state and reports `SYNC_SWITCH_HANDOFF`.
  Invocation-owned stashes restore with `--index` and use the bounded semantic conflict engine when necessary.
  Stash restoration completes before `SYNCED`.
  Three declarative compiled-CLI tables cover operator preflight, rollback or publication boundaries, and successful finalization.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
- [x] [B045] (P0) Close strict-sync transaction ownership gaps.
  Reported on 2026-07-29 during review of B044.
  Observation:
  Three edges still violate the ownership boundary. A pre-existing unmerged index without an administrative marker reaches snapshot acquisition, where a failed stash can trigger destructive cleanup without an owned backup. An up-to-date push is treated as publication even though it performs no remote write. Rollback also rewinds or deletes every local branch and recreates every starting worktree instead of limiting restoration to state this invocation mutated.
  Requirements:
  - Reject an unmerged index in every valid registered worktree before fetch or snapshot mutation.
  - Include conflicts from `git stash apply` without an active merge or sequencer marker.
  - Parse the Git porcelain push result.
  - Mark Git publication only for an actual remote ref creation, update, or deletion.
  - Keep an up-to-date push rollback-capable and retain successful pull-request creation as publication.
  - Fail closed when a successful response cannot prove its outcome.
  - Journal only branch refs and worktrees that the invocation mutates.
  - Advance the expected ref value after each successful mutation.
  - Restore owned refs with compare-and-swap.
  - Preserve unrelated local branch changes and unrelated worktree topology during rollback.
  - Reject an unexpected outside change to an owned ref instead of overwriting it.
  - Make failed snapshot acquisition non-destructive unless an exact transaction backup was successfully acquired.
  Validation:
  - Extend the declarative operator-preflight table with an exact-state stash-apply conflict.
  - Add a no-op push followed by pull-request failure to the declarative failure table.
  - Add a concurrent commit in an unrelated sibling worktree to that table.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Strict sync now rejects each pre-existing unmerged index before snapshot acquisition.
  It repeats that validation at snapshot and adoption boundaries.
  A snapshot is registered for rollback only after its exact backup exists.
  An earlier failure finalizes prior temporary snapshots without a reset of unowned state.
  Each strict-sync push requests porcelain status.
  Only an actual ref creation, update, or deletion marks Git publication.
  An up-to-date push remains rollback-capable, and successful pull-request creation remains a publication event.
  An unprovable successful push fails closed under handoff.
  Local recovery journals only refs and worktrees that the invocation mutates.
  It advances each expected ref after successful Git commands and validates ownership before destructive cleanup.
  It restores only owned refs to their starting values with compare-and-swap.
  The declarative tables prove preservation of a stash-apply conflict, rollback after a no-op push, and survival of a concurrent sibling commit.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
- [x] [B046] (P0) Repair stale linked-worktree linkage before strict-sync preflight.
  Reported on 2026-07-29 after `gix sync` in `/Users/tyemirov/Development/TellTale` failed while resolving `MERGE_HEAD` inside `/Users/tyemirov/Development/story-generator-b007`.
  Observation:
  - The linked checkout still exists, but its `.git` file points at the removed `/Users/tyemirov/Development/story-generator` common repository.
  - The current common repository lists the checkout without the Git `prunable` marker.
  - Thus, B030 missing-directory cleanup does not apply.
  - Strict preflight treats every non-prunable record as valid.
  - It runs `git rev-parse --git-path MERGE_HEAD` inside the broken checkout and fails before caller inspection.
  Requirements:
  - Repair canonical Git worktree metadata before strict sync classifies and inspects registered worktrees.
  - Distinguish an existing linked checkout with repairable stale linkage from a missing Git-prunable checkout.
  - Never prune a live checkout blindly.
  - Preserve the linked checkout's branch, commit, index, tracked contents, untracked contents, and staged/unstaged distinction.
  - Re-list and inspect the repaired topology before fetch, stash, checkout, LLM dispatch, commit, push, or pull-request creation.
  - Fail with worktree and repository context when Git cannot repair or validate the topology.
  Validation:
  - Add a public compiled-CLI regression that creates a linked checkout and moves the primary repository.
  - Prove that the old linked-checkout `.git` pointer fails.
  - Prove that sync repairs the registration without a change to the linked checkout state.
  - Preserve the existing missing-prunable-worktree regression and every strict-sync worktree preflight scenario.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Strict sync now runs the canonical Git `worktree repair` from the caller before worktree inspection.
  Existing linked checkouts with a moved primary repository are reconnected and listed again before preflight.
  Missing Git-prunable registrations remain on the B030 prune path.
  Repair failures retain repository context.
  A public compiled-CLI regression moves the primary repository after it creates a dirty linked checkout.
  The old link returns the reported `rev-parse --git-path MERGE_HEAD` failure.
  Sync then repairs the link and exactly preserves the sibling branch, commit, index, contents, and untracked files.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
  Review follow-up:
  Unconditional `git worktree repair` treated the invoking common repository as authoritative.
  When a primary repository was copied, the copy retained the original worktree registrations.
  Repair then rewrote a live sibling `.git` pointer away from the existing original repository.
  Follow-up resolution:
  Strict sync now lists the topology first and resolves each live checkout common Git directory.
  It rejects a checkout that another live common repository owns.
  It sends only a checkout with a missing canonical `.git` target to `git worktree repair`.
  It then lists the topology again and validates ownership before administrative-state inspection.
  The original moved-primary regression remains green.
  A new compiled-CLI regression copies the primary repository and proves that sync fails closed.
  It verifies exact topology, branch, commit, index, contents, and `.git` pointer state for both repositories and the sibling.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-29.
- [x] [B047] (P0) Reject concurrent checkout or index drift during dirty sync commits.
  Reported on 2026-07-30 after two `gix sync` runs overlapped another writer in the same llm-proxy checkout.
  Observation:
  - During `gix sync master`, another writer created and checked out `bugfix/B098-visible-fail-closed-ci` while Gix generated commit messages.
  - Branch compare-and-swap correctly rejected the outside ref.
  - Rollback repeated the ownership error and reported a generic restoration failure.
  - During plain sync, another writer staged `tests/lifecycle_contract_test.go` while Gix waited for the README commit message.
  - Gix committed that outside-staged path with README.
  - It then reported `no changes detected for commit message generation` for the empty tests cluster and rolled back.
  Requirements:
  - Treat the selected checkout and exact index as owned state across each slow dirty-cluster commit-message request.
  - Validate the cluster exact staged path set before dispatch.
  - Validate the exact checkout, HEAD, and index again before commit.
  - If another writer changes the checkout or index, do not commit, push, reset, clean, or restore.
  - Preserve the transaction snapshots and emit one `SYNC_SWITCH_HANDOFF` that names the ownership loss.
  - Tell the operator to stop the other writer before a retry.
  - Keep branch-ref compare-and-swap protection and ordinary pre-publication rollback for failures that occur while ownership remains intact.
  - Do not reinterpret an empty later cluster as success or retain the opaque `no changes detected` outcome for this concurrency case.
  Validation:
  - Add public compiled-CLI coverage that changes the checkout during a commit-message request.
  - Prove that cleanup does not change the outside branch, HEAD, index, files, or transaction snapshot.
  - Add public compiled-CLI coverage that stages a later cluster during an earlier commit-message request.
  - Prove that Gix does not include that path in its commit.
  - Prove that Gix does not roll back over the outside index.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Dirty-cluster commits now expand and validate the complete staged path set.
  They checkpoint the active checkout, `HEAD`, and semantic index entries before each LLM request.
  Gix examines that state again after the request through a bounded cancellation-independent inspection when necessary.
  Checkout or index drift stops before commit or push and marks local transaction ownership as lost.
  It preserves the outside state and transaction snapshot.
  It emits one actionable `SYNC_SWITCH_HANDOFF` instead of a rollback attempt.
  Public compiled-CLI regressions reproduce both reported interleavings from the LLM boundary.
  They prove no commit, push, reset, clean, or rollback occurs after the outside mutation.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-07-31.
  Review follow-up on 2026-07-31:
  - The final ownership read completed before an unlocked `git commit`.
  - This sequence left a time-of-check/time-of-use window for outside staged work.
  - The checkpoint omitted skip-worktree, assume-unchanged, intent-to-add, and resolve-undo state.
  - Cancellation could arrive after the conditional context validation and interrupt the ownership read.
  Follow-up resolution:
  Gix now resolves the exact per-worktree index path and compares each commit-relevant entry and semantic flag.
  It uses a bounded context that is separate from caller cancellation for each post-model ownership read.
  Gix holds the canonical index lock during the final read.
  It copies the validated index into that private locked file and commits through `GIT_INDEX_FILE`.
  An outside writer mutates before the validation and triggers handoff, or the writer cannot get the lock.
  Focused cancellation coverage and public compiled-CLI regressions prove rejection of semantic-flag drift and post-validation staging.
  They also prove separate cluster commits and index-lock release after success or handoff.
- [x] [B048] (P1) Follow transitively merged pull-request stacks to master.
  Reported on 2026-08-01 after plain `gix sync` on `tyemirov/improvement/I205-inventory-placement-groups` returned `branch ... does not have an open pull request` even though its pull request and every parent pull request were merged into `master`.
  Observation:
  - Gateway PR #164 merged I205 into B388, PR #163 merged B388 into B387, and PR #162 merged B387 into `master`.
  - Strict sync examines open pull requests and asks whether the selected branch merged directly into `master`.
  - Without local `gix-review-base` metadata, it does not discover the actual merged base or traverse the merged parent chain.
  Requirements:
  - Discover the actual base of a merged pull request for an existing branch even when no local stacked-review metadata exists.
  - Traverse each merged parent pull request until the chain reaches the first active remote branch.
  - When every link reaches `master`, use the standard merged-branch prompt to offer sync of `master`.
  - Prefer an active open pull request over historical merged records for a reused branch name.
  - Reject cycles or missing terminal branches without mutation.
  - Preserve strict-sync transaction rollback, dirty merged-branch rejection, and single-prompt confirmation behavior.
  Validation:
  - Add public compiled-CLI coverage for a three-hop merged stack with all remote branch refs.
  - Do not add local review-base metadata.
  - Verify that plain `gix sync` offers the standard `master` handoff.
  - After acceptance, switch to synchronized `master`, create no pull request, and emit no rollback.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Gix now discovers the actual base of a merged pull request without an assumed `master` or local review-base metadata.
  It traverses any number of merged parent pull requests while their remote refs remain.
  It stops at the configured base, an active open pull request, or a live terminal branch.
  Active review state wins over historical merged records, and cycles fail before mutation.
  A fully merged chain produces one standard handoff prompt for the terminal base.
  Dirty merged branches are rejected before commit.
  The compiled-CLI regression reproduces the reported I205-to-B388-to-B387-to-`master` topology with all refs and no local metadata.
  It first failed with the reported missing-open-pull-request rollback.
  It now proves that acceptance synchronizes `master` without a pull request or rollback.
  Focused tests cover active-parent precedence, cycle rejection, and dirty-branch order.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-08-01.
  Review follow-up:
  The first traversal keyed historical merged pull requests only by branch name.
  As a result, a reused or advanced branch could inherit its old stack and hand off to `master`.
  Gix now requests each pull request `headRefOid`.
  It accepts the merged record when that OID matches the fetched remote tip and no local-only commits exist.
  It also accepts the record when neither local nor remote ref survives.
  A mismatched selected head continues through the remote-branch publication flow.
  A mismatched parent becomes the terminal handoff.
  The compiled-CLI regression first reproduced the false `master` handoff for a new reused child.
  It now proves that Gix creates the new pull request.
  Focused coverage proves that an advanced parent stops traversal.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed for the follow-up on 2026-08-01.
- [x] [B049] (P1) Preserve complete multi-provider failure context in CLI output.
  Reported on 2026-08-06 after `gix sync` displayed `llm_proxy_client_http_failure (and 1 more failures)` when both the prioritized LLM Proxy request and the direct OpenAI request failed.
  Observation:
  - The prioritized client retains each connection name and wrapped transport error.
  - The workflow executor recursively unwraps ordinary error chains to their terminal leaves.
  - The final command error prints only the first collected leaf and a count.
  - This output hides the OpenAI failure and strips the LLM Proxy HTTP status and response body.
  Requirements:
  - Preserve the complete contextual error returned by an ordinary operation, including every named prioritized LLM connection and its wrapped cause.
  - Continue splitting typed repository `OperationError` joins so their existing structured event codes and subjects remain independently reportable.
  - Keep standard Go error traversal intact for callers that use `errors.Is` and `errors.As`.
  Validation:
  - Add public compiled-CLI coverage in which LLM Proxy returns HTTP 503 and direct OpenAI returns HTTP 429. The command must attempt both connections and print both names, statuses, and response details without the opaque `and 1 more failures` summary.
  - Preserve existing joined repository-operation event coverage.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  The workflow executor now preserves the complete outer context of ordinary operation errors, including joined prioritized-client attempts.
  It continues to split typed repository `OperationError` values for independently coded structured events.
  Final multi-failure summaries print each formatted failure instead of a count.
  Returned causes retain standard `errors.Is` and `errors.As` traversal.
  The compiled-CLI regression first reproduced the reported proxy sentinel and hidden OpenAI failure.
  It then proved that LLM Proxy HTTP 503 and direct OpenAI HTTP 429 retain connection names, statuses, and response details.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check` passed on 2026-08-06.
- [x] [B050] (P1) Reconcile legacy GitHub Pages deployment state without duplicate builds.
  Reported on 2026-08-06 after `make deploy` pushed the v1.1.20 Pages branch.
  The command triggered two GitHub-generated `pages-build-deployment` runs.
  During a GitHub Pages outage, it reduced a queued build to a stale-marker timeout.
  Observation:
  - The deploy helper updates an already-correct legacy Pages configuration and explicitly requests another build.
  - Thus, one invocation creates competing builds for the same `gh-pages` commit.
  - Retries ignore existing Pages build state and can enqueue another build instead of reusing an active or completed build.
  - Verification polls only the public marker.
  - Thus, terminal failures and active builds lose their native status, error, commit, and build URL.
  Requirements:
  - Keep the canonical legacy `gh-pages:/` publication source and `.nojekyll` artifact contract.
  - Do not add a repository-owned Pages workflow.
  - Read and validate the current Pages configuration.
  - Mutate the configuration only when it is missing or different.
  - Distinguish a confirmed HTTP 404 from other GitHub API failures.
  - Treat a changed Pages branch or configuration as the invocation build trigger.
  - Reuse a matching built, queued, or active build record.
  - For an unchanged retry, request one rebuild only when the exact commit has no build or an errored build.
  - Verify the exact Pages build before checking the public release marker. Preserve bounded polling while reporting the build status, native error, commit, and URL on failure.
  Validation:
  - Add public release-script coverage for a changed branch with current configuration.
  - Cover missing and drifted configuration and an unavailable configuration API.
  - Cover an active build that completes and a terminal build whose single retry fails.
  - Prove that current configuration causes no PUT.
  - Prove that a changed branch or configuration causes no redundant build POST.
  - Prove reuse of completed and active builds.
  - Prove that a terminal unchanged build receives exactly one rebuild request.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  The Pages deploy helper now treats branch and configuration mutations as the legacy Pages build trigger.
  It preserves an already-canonical `gh-pages:/` configuration.
  It fails closed after each configuration inspection failure other than a confirmed HTTP 404.
  On unchanged retries, it selects the exact deployed branch commit and accepts completed builds.
  It reuses queued or active builds and requests one rebuild for a missing or errored build.
  Verification waits for that build before it probes the public marker.
  It reports native status, error, commit, and URL context.
  Public release-script regressions cover the configuration and build-state matrix, including the queued state from the GitHub build API.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, `bash -n scripts/release/deploy_pages_artifact.sh`, and `git diff --check` passed on 2026-08-06.
- [x] [B051] (P0) Make exact-tag release retries reuse verified sealed state.
  Reported on 2026-08-06 after a canonical lifecycle retry at v1.1.21 selected v1.1.22.
  The retry failed because `v1.1.21..HEAD` contained no commits.
  It replaced the valid local release receipt with incomplete v1.1.22 staging.
  Observation:
  - Release version selection always bumps the latest tag, even when `HEAD` is already the exact published release commit.
  - Release initialization deletes `.git/mprlab-release` before release-note generation and final sealing, so a later preparation failure destroys the prior valid receipt.
  - `make deploy` then correctly rejects the missing manifest, leaving the canonical retry unable to resume the already-published release.
  Requirements:
  - Detect an exact release tag at `HEAD` before CI, version selection, artifact preparation, changelog mutation, commit, or tag creation.
  - Verify and reuse a complete matching local sealed release.
  - When local state is incomplete, recover the same release from immutable published GitHub release state.
  - Before reuse, verify its manifest, notes, payload hashes, tag, release commit, source parent, and release-only changelog change.
  - Prepare a new release in an isolated candidate receipt.
  - Promote it atomically only after the complete manifest, notes, and payload inventory pass validation.
  - Preserve the prior canonical receipt on every failed candidate preparation and reject conflicting local or published state without overwriting it.
  Validation:
  - Add public release-script coverage that reuses a valid exact-tag receipt without CI or artifact preparation.
  - Recover missing or incomplete local state from matching published state.
  - Verify that conflicting published state fails closed.
  - Prove a new-release failure after candidate initialization leaves the prior canonical receipt byte-for-byte unchanged.
  - Run `make format`, `make test`, `make lint`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Release preparation now detects one exact version tag before version selection or CI.
  It reconciles that immutable release instead of selection of a successor.
  A complete matching local receipt is reused without GitHub access.
  A missing or partial receipt is rebuilt from the published GitHub Release after all release evidence passes validation.
  This evidence includes the release object, tag, manifest, release commit, source parent, notes, asset inventory, paths, sizes, and hashes.
  New releases prepare in a sibling candidate directory and promote only a complete verified receipt.
  Thus, each earlier preparation failure leaves the canonical receipt unchanged.
  A failure after release commit or tag creation restores the owned refs and `CHANGELOG.md` to the prepared source.
  Conflicting local or published state fails closed with contextual errors.
  Public release-script regressions cover local reuse, recovery, malformed receipts, conflicting receipts, candidate failure, and post-tag rollback.
  `make format`, `make test`, `make lint`, `make ci`, `make build`, shell and Python syntax checks, and `git diff --check` passed on 2026-08-06.
- [x] [B052] (P0) Handle LLM proxy failures during gix sync PR description generation.
  Goal:
  Make `gix sync` report pull request description LLM failures clearly.
  Restore the expected checkout and worktree state after this failure.
  
  Requirements:
  - Preserve rollback that restores the starting checkout, local state, and adopted worktree topology after incomplete strict sync.
  - Do not leave the target branch active after rollback.
  - Report the underlying LLM or proxy failures without sensitive credentials or full API keys.
  - Keep strict sync semantics unchanged.
  
  Deliverables:
  - Improve handling and reports for `strict sync pull request description.llm` failures.
  - Sanitize error output for LLM proxy URLs and keys.
  - Add necessary tests for empty responses, proxy HTTP or TLS failures, and rollback.
  - Update documentation or help text when user-facing guidance changes.
  
  Validation:
  - Run the relevant sync and pull request description tests.
  - Reproduce or simulate an LLM proxy failure.
  - Verify that `gix sync` reports a sanitized actionable message and restores the original state.
  - Verify that logs do not include full LLM proxy keys or other secrets.
  Resolution:
  Pull request description generation now sends underlying errors through `sanitizeLLMDescriptionError`.
  The helper redacts query parameters, authentication headers, URL credentials, and configured connection secrets.
  Strict sync transaction rollback runs before remote push when description generation fails.
  It restores starting checkouts, branches, and worktree topology.
  Unit and integration tests verify error sanitization, empty responses, and strict sync transaction rollback behavior.
- [x] [B053] (P0) Recover direct OpenAI after reasoning-only empty completions.
  Reported on 2026-08-08 after `gix sync` failed to generate a pull request description.
  LLM Proxy returned a TLS transport error, and direct OpenAI exhausted three attempts with empty responses.
  Observation:
  The prioritized client reaches the configured OpenAI connection, but the direct client repeats the same bounded reasoning request three times. If every response consumes its completion budget before producing visible text, the usable backup connection is reported as failed and strict sync rolls back.
  Requirements:
  - Preserve configured connection priority, OpenAI model, reasoning effort, timeout, and ordinary error behavior.
  - Add `max_completion_tokens` to each provider profile and resolve the budget through the canonical `command > provider > llm` hierarchy.
  - Keep token-budget policy in `config.yml`.
  - Do not raise or default completion budgets in request or recovery code.
  - After typed empty-response exhaustion, repeat the resolved direct OpenAI request for one bounded recovery round.
  - Preserve cancellation and complete primary/recovery failure context. Do not retry authentication, HTTP, or unrelated transport failures through this recovery path.
  Validation:
  - Add compiled CLI coverage in which LLM Proxy fails at the inherited global budget.
  - Return empty `finish_reason=length` responses from three direct OpenAI attempts.
  - Verify that recovery succeeds at the provider budget.
  - Verify an explicit command budget overrides both provider and global values, and sync does not inherit the `message commit` command budget.
  - Preserve the existing compiled-CLI coverage for complete multi-provider failure reporting.
  - Run `make format`, focused tests, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Provider profiles now accept and strictly validate `max_completion_tokens`.
  Application configuration resolves completion budgets through `command > provider > llm`.
  Absent command values remain unset through all request builders.
  Sync no longer inherits the `message commit` command budget.
  The generated and active user configuration assign 16,384 tokens to direct OpenAI.
  LLM Proxy inherits the global 1,200-token value.
  Direct OpenAI repeats the resolved request for one recovery cycle only after typed empty-response exhaustion.
  Ordinary failures, cancellation, and joined primary or recovery context remain unchanged.
  The compiled CLI regression proves one failed proxy request and three empty OpenAI attempts.
  It also proves successful recovery at the provider budget and complete multi-provider error reports.
  Focused tests, `make format`, `make ci`, `make build`, and `git diff --check` passed on 2026-08-08.
- [x] [B054] (P0) Require the global completion-token budget from configuration.
  Requested on 2026-08-08 after reviewing the B053 provider-specific token defaults.
  Goal:
  Keep completion-token policy in the canonical `config.yml` while retaining the established `command > provider > llm` override hierarchy.
  Requirements:
  - Require a positive top-level `llm.max_completion_tokens` value during application initialization.
  - Make `gix init` generate one 4,800-token global default suitable for the configured reasoning models.
  - Keep optional provider and command values as explicit configuration overrides, but do not prepopulate them in the generated file.
  - Store no numeric completion-token policy in Go code.
  Validation:
  - A compiled `gix init` writes exactly one `max_completion_tokens` key with value 4,800.
  - A compiled `gix version --config <path>` rejects a configuration that omits the global value.
  - Existing command, provider, and global precedence coverage remains green.
  - Run `make format`, focused tests, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Application initialization now requires a positive top-level `llm.max_completion_tokens`.
  `gix init` generates exactly one completion-token setting, the 4,800-token global budget.
  Provider and command fields remain optional explicit overrides in the `command > provider > llm` hierarchy.
  Numeric completion-token policy is absent from production Go defaults.
  Compiled regressions, hierarchy coverage, focused integration tests, `make format`, and `make ci` passed on 2026-08-08.
  `make build` and `git diff --check` completed before publication.
- [x] [B055] (P0) Require explicit intent for new SemVer releases.
  Reported on 2026-08-08 after `make release` published breaking configuration changes as the twenty-fifth consecutive `v1.1.x` patch release.
  Goal:
  Prevent a new SemVer release from silently selecting a patch version when the operator has not declared the release intent.
  Requirements:
  - Require exactly one explicit `patch`, `minor`, `major`, or exact-version intent before selecting a new SemVer release.
  - Preserve zero-argument exact-tag receipt verification and reuse.
  - Preserve timestamp-derived CalVer selection without a SemVer bump argument.
  - Reject conflicting exact-version and bump inputs and reject SemVer bump inputs for CalVer.
  - Expose the canonical intent through `make release RELEASE_BUMP=<patch|minor|major>` or `make release RELEASE_VERSION=<version>`.
  Validation:
  - Public release-script coverage rejects missing and conflicting intent before CI or artifact preparation.
  - Public coverage selects patch, minor, major, and exact versions from the same release boundary.
  - Existing exact-tag reuse, candidate isolation, rollback, and publication tests remain green.
  - Run focused tests, `make format`, `make ci`, `make build`, shell/Python syntax checks, and `git diff --check`.
  Resolution:
  The Make release boundary now forwards explicit `RELEASE_BUMP`, `RELEASE_VERSION`, and `RELEASE_SCHEME` values.
  New SemVer preparation requires exactly one patch, minor, major, or exact-version intent.
  It rejects missing, conflicting, and CalVer-incompatible inputs before CI.
  Timestamp-derived CalVer selection and zero-argument exact-tag receipt reuse remain unchanged.
  Public Make and release-script regressions cover each intent path.
  They preserve candidate isolation, rollback, receipt recovery, and publication behavior.
  Focused release tests, shell and Python syntax checks, `make format`, and `make ci` passed on 2026-08-08.
  `make build` and `git diff --check` completed before publication.
  Review follow-up:
  A checkout without local version tags reported `scheme_guess: none`, bypassed the new missing-intent guard, and still selected `v1.0.0` before running CI.
  Follow-up resolution:
  Release selection now normalizes the untagged default to the initial SemVer contract unless CalVer is explicitly requested.
  A public release-script regression proves that bare preparation stops before CI and preserves the canonical receipt.
  An explicit patch intent selects `v1.0.0` with a SemVer scheme.
  Focused release tests, `bash -n scripts/release/prepare_release.sh`, `make format`, `make ci`, `make build`, and `git diff --check` passed on 2026-08-08.
- [x] [B056] (P0) Isolate release intent from the release CI subprocess.
  Found on 2026-08-08 while preparing the exact v5.0.1 release.
  Goal:
  Keep the selected release intent owned by the outer release transaction while running the canonical CI gate in a clean Make environment.
  Requirements:
  - Remove release-control and recursive-Make variables only from the `make ci` subprocess environment.
  - Preserve the already selected exact version, changelog boundary, artifact preparation inputs, rollback, and receipt contracts in the outer transaction.
  - Do not weaken or skip any CI test to make release preparation pass.
  Validation:
  - A public release-script regression proves exact-version and Make override values are absent inside the CI subprocess.
  - Verify that the failed v5.0.1 attempt does not change master or the v5.0.1 tag.
  - Verify that the attempt does not change the canonical v1.1.25 receipt.
  - Run focused release tests, `bash -n scripts/release/prepare_release.sh`, `make format`, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Release preparation now removes release-control and recursive-Make variables only around its `make ci` subprocess.
  It retains the selected version and artifact inputs in the outer transaction.
  The public regression seeds each affected variable and proves that the CI subprocess receives none of them.
  The failed v5.0.1 attempt did not change master, the tag namespace, or the canonical v1.1.25 receipt.
  Focused release coverage, shell syntax validation, `make format`, `make ci`, and `make build` passed on 2026-08-08.
  `go mod verify`, `go mod tidy -diff`, and `git diff --check` also passed.
- [x] [B057] (P0) Accept inherited whitespace in a resolved merge.
  Reported on 2026-08-08 after `gix sync` resolved three conflict regions in `.mprlab/ISSUES.md` and then rolled back.
  Observation:
  - `origin/master` already contains the reported extra blank line at the end of `.mprlab/ISSUES.md`.
  - The final staged index check compares the result only to the current branch.
  - The check incorrectly identifies exact incoming content as a merge resolution error.
  Requirements:
  - Validate each staged path against both merge parents.
  - Accept a path when Git reports no new whitespace error relative to one parent.
  - Reject a path when both parent comparisons report a whitespace error.
  - Preserve conflict-region validation and operation-owned rollback behavior.
  Validation:
  - Add public CLI coverage for a resolved conflict with an incoming extra blank line at the file end.
  - Prove that sync preserves the incoming bytes and completes the merge.
  - Preserve rejection coverage for whitespace that the resolution adds.
  - Run `make format`, focused tests, `make ci`, `make build`, and `git diff --check`.
  Resolution:
  Resolved merge validation now checks each staged path against the current parent and the incoming parent. Exact whitespace from either parent can pass. Whitespace that is new to both parents still fails and uses operation-owned rollback. The public CLI regression preserves the incoming blank line, completes the semantic merge, pushes, and leaves a clean checkout. `make format`, `make test-fast`, `make test-slow`, `make ci`, `make build`, and `git diff --check` passed on 2026-08-08.
- [x] [B058] (P0) Automate SemVer release decisions.
  Requested on 2026-08-08 after bare `make release` required an operator-supplied bump.
  Goal:
  Make release preparation, publication, and deployment self-contained while retaining Semantic Versioning.
  Requirements:
  - Give `make release`, `make publish`, and `make deploy` no release flags, arguments, or lifecycle-variable inputs.
  - Detect the existing version scheme from repository tags. Start an untagged repository at `v1.0.0` and retain timestamp-derived CalVer for an established CalVer line.
  - For an established SemVer line, use an LLM decision node to inspect the complete committed range.
  - Include commit messages, the diff summary, the Unreleased changelog, and a bounded diff excerpt.
  - Require exactly one closed `major`, `minor`, or `patch` decision with a concise reason. Fail closed when the model is unavailable or its output is invalid.
  - Enforce a deterministic `major` floor for Conventional Commit `!` or `BREAKING CHANGE` evidence and a `minor` floor for `feat` evidence. Permit the model to raise the floor but never lower it.
  - Preserve exact-tag receipt reuse and recovery, candidate isolation, release-owned rollback, canonical publication, fixed Pages activation, and public-marker verification.
  Validation:
  - Add focused decision-node coverage for every SemVer level, complete-range floors, invalid output, provider failure, and strict JSON output.
  - Add public Make and release-script coverage for zero-argument target dispatch and autonomous SemVer selection.
  - Cover decision failure, initial SemVer, CalVer, exact-tag reuse, receipt preservation, and Pages reconciliation.
  - Run `make format`, focused tests, shell and Python syntax checks, `go mod verify`, `go mod tidy -diff`, `make build`, `make ci`, and `git diff --check`.
  Resolution:
  The lifecycle Make targets now call fixed repository helpers with no arguments. Each repository declares its release scheme in `.mprlab/release.yml`. The public `gix release next` command owns SemVer and CalVer selection. For SemVer, Gix resolves the boundary tag and source commit before it collects evidence. Gix classifies all commit messages, diff summaries, and Unreleased notes through bounded evidence packets. The first packet also contains the bounded diff excerpt. Gix selects the highest packet result and applies the non-lowerable Conventional Commit floor. Selection failures stop before candidate creation. An untagged SemVer repository selects `v1.0.0`, and CalVer uses the canonical UTC timestamp. Exact-tag reconciliation, sealed publication, and fixed Pages deployment retain their current contracts.
- [x] [B059] (P0) Keep root Go install on the latest Gix release.
  Reported on 2026-08-09 after the `v6.0.0` release.
  Expected result:
  `go install github.com/tyemirov/gix@latest` installs the latest Gix product release.
  Actual result:
  The command installs `v1.1.25` because the release changed the module path and did not advance the root Go module channel.
  Requirements:
  - Keep `go install github.com/tyemirov/gix@latest` as the only documented Go installation command.
  - Keep product SemVer as the canonical user-visible release version.
  - Publish one root Go transport tag for each product release. Both tags must identify the same release commit.
  - Make `gix version` report the product version for a root Go installation.
  - Store the product version and transport version in the Gix version decision and sealed release receipt.
  - Reject release preparation or publication when either version, tag, module path, or commit identity does not match.
  - Restore the root module path and update all current imports in one forward-only change.
  Validation:
  - Add a compiled test that runs the canonical `go install` command against a module proxy and verifies the installed product version.
  - Add public release coverage for product-version updates, paired local tags, rollback, receipt recovery, publication, and remote tag verification.
  - Run `make format`, focused tests, `make ci`, module checks, Governor checks, and `git diff --check`.
  Resolution:
  Gix now uses the root `github.com/tyemirov/gix` module. Each product release also gets one v1 Go transport tag on the release commit.
  The version decision and schema 3 receipt bind both versions, the module path, the product-version file, and the release commit.
  Release preparation and publication reject a mismatch. The installed root-module binary reports the embedded product version.
  Compiled installation coverage runs the canonical command. Public release tests cover paired tags, rollback, recovery, publication, and remote verification.
  `make format`, `make build`, `make ci`, module checks, syntax checks, and `git diff --check` passed on 2026-08-09.
  The Governor normalizer and changed-line language review also passed.
- [x] [B060] (P0) Classify SemVer from supported public contracts.
  Reported on 2026-08-09 after Gix selected `v7.0.0` for a root Go installation repair.
  Expected result:
  Internal implementation changes select a patch release unless they change a supported public contract.
  Actual result:
  Commit labels and a Go module-path change caused Gix to select a major release.
  Requirements:
  - Treat Conventional Commit labels as evidence only.
  - Require an exact supported public contract for a major or minor classification.
  - Select `major` only when a supported external use becomes incompatible.
  - Select `minor` only when a release adds optional public functionality.
  - Select `patch` for compatible repairs and internal implementation changes.
  - Audit each candidate against the same complete evidence packet.
  Validation:
  - Add regression coverage for feature labels and breaking markers on internal changes.
  - Add regression coverage for a repaired root Go installation route.
  - Run focused tests, `make ci`, Governor checks, and `git diff --check`.
  Resolution:
  Gix now treats commit syntax as evidence only. Each evidence packet gets one candidate and one independent audit.
  Gix maps incompatible, additive, and compatible public effects to `major`, `minor`, and `patch`.
  Major and minor results must name the exact supported public contract.
  Regression coverage includes internal feature labels, breaking markers, and the repaired root Go installation route.
  Focused tests, `make ci`, Governor checks, changed-line language review, and `git diff --check` passed on 2026-08-09.
- [x] [B061] (P1) Distinguish detached linked checkouts in audit reports.
  Reported on 2026-08-10.
  Observation:
  - The primary `llm-proxy` checkout is on `master`.
  - The registered `.codex-deps/llm-proxy` checkout is detached.
  - The audit labels both checkouts as `llm-proxy`, so the detached row appears to describe the primary checkout.
  Requirements:
  - Keep a parent audit root when it contains discovered repository paths.
  - Use the relative checkout path to identify each nested linked checkout.
  - Preserve current paths for repositories that moved outside their original roots.
  - Report the actual branch state for each checkout.
  Validation:
  - Add compiled CLI coverage for an attached primary checkout and a detached nested linked checkout with the same folder name.
  - Run focused tests, `make ci`, and `git diff --check`.
  Resolution:
  Audit now compares relative and absolute roots through canonical paths. It keeps the containing parent and removes redundant nested repository roots.
  The nested checkout retains `.codex-deps/llm-proxy`, while the primary checkout retains `llm-proxy`.
  Focused tests, `make build`, `make ci`, the live fleet audit, and `git diff --check` passed on 2026-08-10.
- [x] [B062] (P0) Keep compatible bugfix releases on the patch line.
  Reported on 2026-08-10 after the B061 audit repair was published as `v1.3.0` instead of `v1.2.1`.
  Expected result:
  A compatible Gix bugfix increments the patch version under the fixed `v1` policy.
  Actual result:
  SemVer evidence included historical feature entries that were already present at `v1.2.0`, so the model selected a minor release for the B061-only range.
  Requirements:
  - Collect changelog evidence from the exact boundary-to-source range.
  - Exclude unchanged historical Unreleased entries from every model request.
  - Preserve complete bounded evidence for new changelog changes.
  - Select a patch for the B061-shaped compatible audit repair.
  Validation:
  - Reproduce the stale historical feature entry with a new compatible bugfix entry.
  - Verify model requests contain the new bugfix and omit the historical feature.
  - Run focused tests, `make ci`, and `git diff --check`.
  Resolution:
  SemVer selection now excludes `CHANGELOG.md` from the general diff excerpt and supplies one no-context changelog diff for the exact boundary-to-source range.
  The compiled CLI regression reproduces the `v1.2.0` historical feature entry and the B061-compatible audit fix.
  It verifies that both model requests exclude the old feature and selects `v1.2.1`.
  `make format`, `make test-fast`, `make test-slow`, `make ci`, and `git diff --check` passed on 2026-08-10.



- [ ] [B118] (P1) Keep temporary test repositories outside the user home directory.
  Goal:
  Keep test repositories in an isolated temporary directory and report removal failures.
  Evidence:
  - On 2026-09-20, 26 `gix-sync-merged-branch-*` directories remained directly under `/Users/tyemirov`.
  - These directories contained synthetic repositories, local bare remotes, and test logs. Their combined allocated size was 9,440 KiB.
  - `tests/sync_merged_branch_integration_test.go`, function `syncHomeWorkspace`, calls `os.UserHomeDir()` and `os.MkdirTemp(homeDirectory, "gix-sync-merged-branch-")`.
  - The helper registers `testInstance.Cleanup`, but `_ = os.RemoveAll(workspacePath)` discards removal errors.
  - Commit `ca1146e` introduced this helper. Multiple sync integration suites now call it.
  - A separate test program used the unchanged helper with an isolated `HOME` on 2026-09-20.
  - Normal completion returned exit code zero and removed the directory. `SIGKILL` stopped the test process and left the directory present.
  - The reproduction proves one failure path. The cause of each historical directory remains unknown.
  - The folder prefix comes from test code. It is not evidence that a normal `gix sync` invocation creates these directories.
  Requirements:
  - Create temporary repositories under a test-owned temporary root instead of the real user home directory.
  - If a scenario requires a home directory, supply an isolated home through the child process environment.
  - Preserve parallel test execution without changes to the parent process environment.
  - Report directory removal errors through the test result, with the affected path and cause.
  - Keep all current sync scenarios and repository discovery assertions.
  - Keep any files left after an uncatchable process stop inside the temporary root.
  - Preserve unrelated user files and repositories during removal.
  Validation:
  - Add regression coverage that verifies the real user home remains unchanged after the relevant test program runs.
  - Cover normal completion, an assertion failure, and a forced stop of an isolated child test process.
  - Verify that temporary repositories remain discoverable through the real CLI.
  - Verify that a removal failure fails the test with an actionable error.
  - Run the focused sync integration target, then the repository CI target.

- [x] [B119] (P0) Verify the intended file changes before each sync commit.
  Goal:
  Each sync commit contains the intended file changes for its selected group.
  On 2026-09-22, installed Gix `v1.10.7` failed on the NameSignal `_scratch` group after four successful local commits.
  Git reported untracked files without a change to commit. Gix reported `SYNC_SWITCH_ROLLBACK` and restored the initial checkout.
  `validateStrictSyncDirtyClusterStagedPaths` derives both comparison lists from the current Git index in `internal/branches/syncflow/dirty_sync.go`.
  Two empty lists pass this comparison. The comparison does not prove that all intended changes are present.
  A temporary Git repository reproduced this result with `git add --all -- _scratch`, then `git reset` before the comparison.
  Both comparison commands returned empty output. The subsequent commit failed with exit code 1 and untracked files.
  This reproduction proves the validation defect. The cause of the empty index in the original run remains unknown.
  Requirements:
  - Derive the expected files and contents independently of the index under examination.
  - Verify that the selected group contains the complete intended change before commit-message generation.
  - Distinguish work already present in the destination from work absent because another process changed the index.
  - Keep unpublished work available when validation fails.
  - Keep Git ignore rules applicable to untracked files.
  - Treat NameSignal scratch-file exclusion and removal as separate repository responsibilities.
  Validation:
  - Add compiled CLI coverage for an ordinary untracked directory, with exact file-content assertions after publication.
  - Inject an empty index and a partially populated index before the first comparison.
  - Verify that neither state passes as a complete selected group.
  - Verify that an already-applied change has the documented result without an empty commit.
  - Run the focused sync tests and `make ci` before closure.
  Resolution on 2026-09-22:
  Gix prepares each file group in a private index while it holds the canonical index lock.
  The private result supplies the expected contents for subsequent ownership checks.
  Work already present in the destination needs no commit or model request.
  Compiled CLI tests verify exact published contents and detect empty or partially changed installed indexes.
  Focused regression tests and `make ci` passed. The original NameSignal interference trigger remains unknown.


- [x] [B120] (P0) Protect sync ownership before the first index checkpoint.
  Goal:
  Detect an outside index change between file selection, staging, and the first ownership checkpoint.
  B047 protects the index across model requests and the final commit operation.
  `saveDirtyWorkClusters` runs staging, path validation, and checkpoint capture as separate operations in `internal/branches/syncflow/dirty_sync.go`.
  An outside reset before checkpoint capture can become the accepted initial state.
  The B119 reproduction accepts this empty state and reaches a failing commit instead of an ownership handoff.
  Source inspection establishes this unprotected interval. A compiled CLI regression remains required.
  No evidence establishes that another process changed the index during the original NameSignal run.
  Requirements:
  - Establish ownership before changes to the selected group can become an accepted checkpoint.
  - Protect the intended files, index state, active branch, and `HEAD` through checkpoint capture.
  - On ownership loss, retain outside work and recovery snapshots and report `SYNC_SWITCH_HANDOFF`.
  - Prevent commit, push, reset, clean, and rollback operations after ownership loss.
  - Keep the existing B047 protections across model requests and the final commit operation.
  Validation:
  - Inject outside changes after staging and between path validation and checkpoint capture through the compiled CLI.
  - Cover an index reset, a partial index change, an unrelated staged file, and a branch change.
  - Assert exact outside file contents, index state, branch, and `HEAD` after the handoff.
  - Verify that ordinary sync still commits and publishes every selected group.
  - Run the focused sync tests and `make ci` before closure.
  Resolution on 2026-09-22:
  Gix establishes checkout and index ownership before staging and retains the index lock through preparation.
  It verifies the original state before it installs the prepared index.
  It compares the installed state with the private expectation instead of accepting a new live checkpoint.
  Compiled CLI tests cover reset, partial index changes, unrelated staged files, and branch changes at three preparation boundaries.
  These tests verify lock exclusion or handoff, exact outside contents, retained snapshots, and unchanged remote state.
  Existing B047 regressions and `make ci` passed.


- [x] [B121] (P0) Require changes from the selected source before commit-message generation.
  Goal:
  Generate a commit message only when the selected diff source contains a change.
  `Generator.BuildRequest` returns `ErrNoChanges` only when patch, summary, and repository-wide status are all empty.
  The implementation is in `internal/commitmsg/generator.go`.
  With `DiffSourceStaged`, unrelated untracked files can keep status nonempty while the staged patch and summary are empty.
  The function then builds a model request with `No diff available.` and unrelated repository status.
  The NameSignal failure included a generated message despite the subsequent Git report that no change was available to commit.
  Source inspection confirms the request condition. A public-entrypoint regression remains required.
  Requirements:
  - Determine change availability from the selected diff source.
  - Return `ErrNoChanges` before model dispatch when that source contains no change.
  - Keep unrelated pending files out of the evidence used to describe a staged commit.
  - Retain valid binary changes and other changes that have no textual patch.
  - Keep source validation independent of the B119 sync validation.
  Validation:
  - Run the public commit-message entry point with an empty index and unrelated untracked or unstaged files.
  - Assert the no-change result and zero model requests.
  - Verify that a staged change produces a message based on that change alone.
  - Cover binary changes, additions, deletions, and the other supported diff sources.
  - Run the focused commit-message tests and `make ci` before closure.
  Resolution on 2026-09-22:
  Staged and worktree message requests use only their selected diff evidence.
  An empty selected source returns `ErrNoChanges` before model dispatch, regardless of unrelated pending files.
  The internal `all` source retains pending status for branch-name generation.
  Compiled CLI tests cover empty sources, unrelated files, binary changes, empty-file additions, and deletions.
  Focused regression tests and `make ci` passed.


- [x] [B122] (P1) Reach the final merged base when local changes are already published.
  Evidence:
  Smith required three `gix sync` commands to reach `master` through PRs #113, #110, and #109.
  Both parent branches contained local commits with different IDs from the remote commits.
  The remote branches already contained those local changes and additional files.
  B048 and B107 stopped at each parent because local commit IDs were absent from the remote history.
  Requirements:
  - Compare the local merge result with the remote tree before treating local commits as unpublished work.
  - Continue through merged parents when the merge adds no file changes to the remote tree.
  - Keep one confirmation for the final destination.
  - Stop at active reviews, unpublished file changes, and local merge conflicts.
  - Report comparison failures before confirmation and preserve the original branch state.
  Validation:
  The new CLI regression first stopped at the middle branch instead of `master`.
  All nine new CLI cases passed, including both parents, the starting branch, active reviews, new work, conflicts, failures, and declined confirmation.
  Baseline and final `make ci` passed on 2026-09-22.
  The changed prose passed the scoped language review.
  The Governor check reported existing differences in seven unchanged files.
  Resolution:
  Gix compares the local merge result with the remote tree when local commit IDs differ.
  Equivalent changes permit traversal to the final merged base with one confirmation.
  New changes and conflicts keep the parent as the destination.

- [-] [B132] (P0) Supply source and budget bounds for release context requests.
  Goal:
  Let the release model request valid committed source within the existing limits.
  Evidence:
  Gateway preparation requested 160 lines from source snapshots with 18 and 46 lines.
  One reviewed retry requested context with a combined cost of 24,616 runes against the 24,000-rune limit.
  The model received neither file lengths nor the remaining context allowance.
  Requirements:
  - Include complete changed-file bounds in each evidence packet.
  - Supply current context, round, and model-call allowances to each request.
  - Keep exact range validation, complete evidence coverage, and all current limits.
  - Keep related unchanged-file context available through the current contract.
  Validation:
  The public CLI regression reproduced the missing 18/46-line bounds before the correction.
  All 16 release test parents and seven subcases passed in 12.111 seconds.
  The tests cover changing allowances, complete metadata, Unicode, rename paths, valid decisions, immediate EOF rejection, and the 24,616-rune rejection.
  Compact catalog coverage and a valid 239-character basename pass through the public CLI.
  Explicit Git blob reads preserve the existing path, type, binary, and range guards.
  Actual-range local protocol qualification covered all 681,802 evidence runes in 47 packets with 94 calls and 34 calls remaining.
  The capacity fixture does not supply a semantic release decision.
  The release model stopped on packet seven after earlier source context consumed its allowance but was omitted from later requests.
  A public regression now verifies shared context in later candidates and audits, unchanged retrieval charges, and the submitted-request size limit.
  Focused semantic decision and release tests and 16 licensing checks passed.
  Independent plan and implementation reviews accepted the correction.
  Live model qualification passed on November 20, 2026, with `gpt-6.1-sol` at `high` reasoning effort.
  All 47 packets and 681,802 evidence runes received accepted candidate and audit results.
  The run used 99 calls and 15,176 context runes without a limit change.
  The accepted decision was `major` for Gateway source `b208880ff10869a275195934621aaaf3328975be`.
  The native evidence record has SHA-256 `f5680644580e4f021f5d7804ab46aa81d9dd394379728f980868a09457494d5e`.
  Required final CI remains pending.

## Improvements

- [x] [I027] (P1) Resolve contradicting conflict changes in favor of the later edit.
  Goal:
  Order two conflict changes that set the same property differently by their edit times.
  Reported on December 8, 2026, after `gix sync` in NameSignal rolled back `docs/integrations/search-input.md`.
  Both sides changed one button label, and the incoming side also moved the button.
  The model returned unresolved because no evidence ordered the two labels.
  Requirements:
  - Supply `edited_at` for each source change when Gix can establish its edit time.
  - Date committed lines by the author time of the commit that introduced them on that side.
  - Date uncommitted work by the file modification time recorded before the sync changes the worktree.
  - The later edit decides a contradicted property, and every other part of the earlier change stays.
  - A missing or equal edit time gives no order.
  - Restore the recorded modification times of unchanged files after rollback and stash restoration.
  - Stop when a commit made during the sync is not registered work from Gix.
  Validation:
  The edit-time unit tests use real Git repositories for both sides, registered work, merge commits, deletions, renames, stash bases from another branch, later conflict regions, and quoted paths.
  CLI tests cover uncommitted work, committed work, `--stash`, and rollback with restored modification times.
  The two later-edit corpus cases contain the same text with opposite author times.
  Live evaluation with the configured provider passed both later-edit cases and the two equal-time unresolved cases.
  The unchanged `shorter_policy` case failed in two of three live runs before and after this change.
  An independent review found one blocker and three other defects; each has a regression test.

  Full local `make ci` passed on December 8, 2026.
  Its integration suite completed in 257.057 seconds.

- [x] [I026] (P1) Normalize governance and supply local runtime commands.
  Goal:
  Resolve the Governor findings for managed documents and local application commands.
  Requirements:
  - Use the current managed policy and agent guides.
  - Start the existing Gix web interface through `make up`.
  - Stop only the selected local instance through `make down`.
  - Preserve repository data, configuration, and unrelated servers.
  - Preserve startup errors through the Make targets.
  Validation:
  The initial integration test failed because the local Make targets were absent.
  The integration tests passed for startup, repeated calls, restart, instance isolation, and data preservation.
  Invalid ports, occupied ports, and missing configuration files returned failures.
  Governor reports no findings after the document and command corrections.

  Full local `make ci` passed on November 8, 2026.
  Its integration suite completed in 283.286 seconds.
  The changed prose review has no mechanical findings.

- [x] [I025] (P1) Align the public website with the daily Git workflow.
  Goal:
  Explain the agreed Gix workflow and provide accurate documentation links and search metadata.
  Requirements:
  - Lead with daily sync and keep fleet maintenance as a secondary capability.
  - Describe branch selection, work preservation, review requests, conflicts, discard, and publication failures accurately.
  - Distinguish current source behavior from published release availability.
  - Correct broken documentation links and the footer license reference.
  - Add a canonical URL, search description, social metadata, structured data, robots file, and sitemap.
  Deliverables:
  The homepage describes daily sync, recovery, credentials, and the source features absent from release v1.10.9.
  Documentation links use verified GitHub destinations and section anchors.
  The footer uses the repository license and excludes two destinations with confirmed TLS failures.
  The site includes search metadata, a 1200 by 630 social image, a robots file, and a sitemap.
  Validation:
  Integration tests confirmed the expected failures before the website and footer changes.
  The final `make test-docs-browser` passed at 390 and 1280 pixels in 2.205 seconds.
  The checks cover navigation, keyboard focus, the license modal, metadata, discovery files, and image decoding.
  Retained public navigation destinations returned HTTP 200 during separate live checks.
  The earlier `make ci` passed formatting, `go vet`, `staticcheck`, and `ineffassign`.
  It failed in two existing audit browser tests after their 30-second deadlines.
  The tests were `TestWebInterfaceBrowserDirtyRowsShowCommitAndChangelogActions` and `TestWebInterfaceBrowserFiltersAuditRowsByColumnValue`.
  B124 records comparable audit browser failures.
  The Governor check and changed-prose checks passed.
  Independent review approved the scoped website changes for a pull request.
  B125 removed the live dependencies that caused the audit browser timeouts.
  Workflow and SEO checks now use the same strict fixture helper as the footer checks.
  The complete local `make ci` and both GitHub CI source runs passed.
  The website remains above the CI corrections in the PR stack.

- [x] [I023] (P1) Report rejected sync publication as failure.
  Goal:
  Return a nonzero exit code after a selected branch push is rejected without loss of completed local work.
  Requirements:
  - Keep completed local commits and the selected branch after push rejection.
  - Restore invocation-owned stashes before the publication failure result.
  - Preserve child work and return failure when a parent push prevents child publication.
  - Keep recovery snapshots when restoration or cleanup also fails.
  - Report rejection without rollback or a `SYNCED` success message.
  - Preserve successful branch publication when another ref is rejected.
  Validation:
  - Confirm the expected nonzero-exit test failure before production changes.
  - Verify real Git push rejection, exact file contents, selected branches, remote refs, and successful retries.
  - Verify parent chains, stash restoration, recovery failures, and existing rollback cases.
  - Run focused tests, the complete CI gate, and independent review.
  Resolution:
  Selected branch push rejection returns a nonzero exit code after local finalization.
  Gix preserves completed commits and the selected branch, restores owned stashes, and omits the `SYNCED` message.
  Rejected parent publication preserves child work and returns failure.
  Restoration or cleanup failures retain recovery snapshots.
  Validation Results:
  The new CLI regression failed as expected before the production change.
  Focused publication tests passed in 14.027 seconds.
  Existing recovery tests passed in 12.844 seconds.
  Final `make ci` passed on 2026-10-21.
  Its integration suite passed in 313.053 seconds.
  The local build and `git diff --check` passed.
  Independent review found no remaining blockers.

- [x] [I024] (P2) Resolve repository Governor findings.
  Goal:
  Make the Governor check pass without loss of repository-owned contracts.
  Requirements:
  - Move the sync contract into `.mprlab/AGENTS.SYNC.md` with an explicit read condition in root `AGENTS.md`.
  - Keep the repository Go toolchain rules outside managed guide content.
  - Update managed governance files from their authoritative sources.
  - Use resource identity keys required by the installed Gateway manifest loader.
  - Preserve the two resource identities, destinations, source paths, and build values.
  - Declare the existing `make ci` gate in the manifest.
  Validation:
  - Verify the manifest through the installed Gateway loader.
  - Compare declared resource values before and after the collection change.
  - Run Governor checks, document checks, and repository CI.
  - Record separate lifecycle readiness inputs in P007.
  Resolution:
  Updated the managed governance files from their current sources.
  Preserved repository-owned sync rules in `.mprlab/AGENTS.SYNC.md` and Go toolchain rules in root `AGENTS.md`.
  Changed manifest resources to an identity map and declared the existing `make ci` command.
  The resource identities, destinations, source paths, and build values are unchanged.
  Validation Results:
  Governor reported zero findings on 2026-10-21.
  The installed Gateway accepted the manifest shape during a read-only release plan.
  The plan then stopped on missing lifecycle timeout inputs, recorded separately in P007.
  Final `make ci`, changed-prose checks, `git diff --check`, and independent review passed.

- [x] [I022] (P1) Qualify the complete Ledger stash conflict through the CLI.
  Goal:
  Establish that Gix resolves the original Ledger case with complete repository inputs and the configured live provider.
  Requirements:
  - Preserve the original source, target, index, and pending file contents in a portable fixture.
  - Run the actual branch switch and stash restoration through `gix sync master --stash`.
  - Verify both conflicted files and all independent pending changes.
  - Verify the two intent-to-add entries and the final branch and remote state.
  - Preserve the user's Ledger checkout during test execution.
  Validation:
  - Run deterministic CLI coverage and the full live-provider case.
  - Retain the completed CLI output and exact content checks as evidence.
  Resolution:
  - Preserved the original Git objects, all 110 input files, and the complete expected result in a permanent fixture.
  - Added deterministic CLI coverage and the live `make test-ledger-e2e` target.
  - Both complete live runs passed in 104.67 and 146.43 seconds.
  - Each run verified all 112 result files, the complete index and status, and all three original stash trees.
  - Verified both intent-to-add entries, branch references, unchanged remote references, and stash cleanup.
  - Confirmed that the original Ledger checkout still matches all input files, index entries, status, and its source commit.
  - The existing B114 and B115 corrections resolved the complete case without further production changes.
  - Local validation passed formatting, static analysis, package tests, licensing tests, and `make build`.
  - Bounded native test runs completed all 150 regular CLI groups. The two live evaluators had separate qualification.

- [x] [I021] (P1) {B111,B112,B113} Resolve conflicts through explicit change decisions.
  Goal:
  Give source preservation, semantic decisions, and file validation separate acceptance rules.
  Requirements:
  - Derive exact changes from each side and the common base.
  - Keep independent changes through local construction.
  - Record a disposition for each source change.
  - Require explicit decisions for overlapping changes.
  - Review combined content with the original source context.
  - Support a request for complete file context and an unresolved result.
  - Stop repeated candidates and provider failures with their distinct causes.
  - Validate the complete file before commit or stash completion.
  - Preserve transaction ownership, rollback, and publication boundaries.
  - Replace obsolete token-proof and source-selection paths.
  Validation:
  - Use real CLI entry points and a fixed conflict corpus.
  - Verify both accepted results and rejected content loss.
  - Keep real-provider evaluation separate from deterministic protocol coverage.
  - Run `make ci`.
  Resolution:
  Added exact line and record construction, explicit decisions, separate audits, context expansion, and complete-file syntax checks.
  Preserved identifier allocation, stash restoration, rollback, and publication behavior.
  `AI_MERGE_VALIDATION` records each accepted change identifier, disposition, and reason.
  `AI_MERGE_RESOLUTION` reports context expansion and the active decision or audit phase.
  Unresolved intent, unavailable context, repeated candidates, and provider failure have distinct causes.
  The fixed corpus and transaction tests passed. Final `make ci` passed on 2026-09-11, with the CLI suite at 447.091 seconds.
  `make build` passed. Live model evaluation has a separate target and was not run.
  Changed prose passed mechanical checks and received a scoped language review. The Governor check retained four pre-existing managed-file differences.


- [x] [I020] (P1) Delegate the release lifecycle to Gateway.
  Goal:
  Use the shared lifecycle for release, publication, and Pages deployment.
  Requirements:
  - Declare SemVer with fixed major `1`, five Go platforms, and the Pages site.
  - Keep version selection in the Gix CLI.
  - Remove the local lifecycle scripts and their separate receipt contract.
  - Preserve the release version in each binary and the Windows executable suffix.
  - Verify delegation, archive contents, and the shared artifact builder.
  Validation:
  The delegation test failed through the local scripts before this change.
  Delegation and Pages archive tests passed. Gateway accepted the actual manifest and built all five archives.
  The macOS ARM64 binary reported the injected release version.
  `make ci` passed on 2026-09-11. Gateway format, lint, and full tests also passed against its current checkout.
  The changed prose passed the scoped language check. `git diff --check` passed.
  Governor reported four unchanged guidance files and no manifest warnings.
  Gateway B556 must land before this manifest is used for release.
  Production deployment remains an operator action.

- [x] [I019] (P2) Show integration test progress.
  Goal:
  Show each test name and result while the integration suite runs.
  Requirements:
  Use `make ci` without extra arguments.
  Changes:
  The `test-slow` and `test-sync` targets use `go test -v`.
  `make ci`, `make test`, and `make test-integration` use the updated `test-slow` target.
  Validation:
  An existing CLI test showed only the package result before this change.
  The same CLI test showed its name, result, and duration after the change.
  Plain `make ci` passed. The integration suite completed in 529.149 seconds with live test output.
  Baseline CI and `git diff --check` passed.
  The new prose has no mechanical language findings.

- [!] [I018] (P1) Adopt the current shared documentation footer
  Goal: The Gix documentation page uses the current mpr-ui menu contract.
  Requirements:
  - Preserve all eleven product links and the current license content.
  - Keep literal `@latest` shared asset URLs.
  - Verify the real page and immutable candidate at mobile and desktop widths.
  Validation:
  - Record a failing browser regression before the markup change.
  - Verify menu links, viewport bounds, keyboard controls, license content, and page reload.
  - Run final `make ci` and inspect hosted CI.
  - Complete shared publication, cache transition, and public acceptance before activation.
  Results:
  - Both real-page regressions failed before migration and passed after it.
  - Final B069 candidate `768f25936497c5aabd426197d21c2100b6e5d9a1` passed native CI, both browser checks, and the CLI integration suite.
  Blocked:
  - Hosted CI passed at `c9334e8ddd898aba31443ed6c5507fa8546f9d67` in run `34303302514`, attempt 2.
  - Attempt 1 timed out in an unchanged workspace-startup test. Three local repetitions and the hosted rerun passed.
  - Maintenance preparation, shared publication, cache transition, and public acceptance remain pending.

- [x] [I017] (P1) Consolidate sync tests around observable intent.
  Requirements:
  Preserve distinct file-state and recovery scenarios. Remove redundant branch-name and protection combinations.
  Share the compiled CLI while each scenario owns its repositories and provider state.
  Verify published work and subsequent sync from a fresh checkout without local review metadata.
  Map contract requirements to public acceptance tests. Verify selected assertions with deliberate implementation defects.
  Validation:
  I016 supplied the unchanged source baseline. Its full integration suite passed in 545.436 seconds.
  Fresh-checkout tests passed before the refactor for default and ordinary destinations.
  The 28-case file-state matrix remains intact. Selection and publication now have separate suites and one shared fixture.
  The harness builds one executable per test process. Each scenario retains separate repository and provider state.
  The contract map identifies public acceptance tests. Test names now identify unsupported-remote failures correctly.
  PR assertions identify the creation operation without fixed metadata-read positions.
  Eight deliberate defects caused the expected CLI failures: wrong destination, unwanted no-op branch, missing publication, and fatal remote refusal.
  They also covered merged-parent rejection, empty PR creation, premature child publication, and omitted untracked work.
  Each mutation restored the exact runtime source. The sweep makes no production code change.
  Final `make ci GO_TEST_FLAGS=-json` passed on 2026-09-08.
  All 385 integration scenarios passed, including 239 sync scenarios. The integration suite completed in 437.234 seconds.
  The prior run took 545.436 seconds. The observed duration decreased by 19.8 percent without a timeout change.
  Sync test source decreased from 8,377 to 8,280 lines, including the new fresh-checkout acceptance cases.
  Changed prose has no mechanical language findings. Governor reports the same four existing managed-document differences.

- [x] [I016] (P1) Make file work control sync behavior.
  Requirements:
  Assume a valid repository and a configured, reachable remote with an existing default branch.
  Use the remote as the authority for published history. Treat the local checkout as a replaceable working copy.
  Preserve file changes absent from the remote, including changes held in local commits.
  Without a destination on the default branch, create a branch only when there is work to publish.
  Keep explicit destination selection and non-fatal push rejection from B099.
  Validation:
  The B099 CI result supplied the unchanged source baseline. New CLI regressions failed before production changes.
  No-op sync now stays on the default branch and retrieves incoming remote files without branch creation or an LLM request.
  The policy, terminology, README, architecture, website, warning matrix, and CLI help record the refined contract.
  The first final CI run reached the ten-minute integration limit. The active test passed alone in 4.275 seconds.
  Independent publication regression cases now run concurrently with separate repositories and servers.
  Final `make ci` passed on 2026-09-08. The complete integration suite passed in 545.436 seconds with the unchanged timeout.
  The changed prose has no new mechanical language findings. Governor reports the same four existing managed-document differences.

- [x] [I015] (P1) Test dirty work across explicit sync branches.
  Goal:
  Verify `gix sync b2` from dirty branch `b1` through Go integration tables.
  Coverage:
  - Exercise staged, unstaged, mixed, untracked, deleted, renamed, and binary files.
  - Exercise local, remote-only, unpublished, and new target branches.
  - Verify open, closed, absent, and merged pull requests with local and remote commit differences.
  - Verify text conflicts, binary conflict rejection, and preservation of stashed changes.
  - Inject fetch, commit, push, pull request, and provider failures.
  - Change the checkout or index during a provider request and verify preservation of outside work.
  - Verify published contents, unchanged source commits, recovery, and repeated commands.
  Validation:
  The tests use the compiled CLI, real local Git repositories, bare remotes, and controlled GitHub and LLM responses.
  The initial table treated B098 as a violation of the explicit target contract.
  All 51 new scenarios ran. Fifty scenarios passed.
  `make ci` passed its format, lint, fast Go test, and licensing test stages.
  The full integration suite completed in 556.075 seconds. It reported only the B098 failure.
  `git diff --check` passed. The changed prose adds no mechanical language findings.
  Governor reports the same four managed-document differences as the prior check.
  Correction:
  The user confirmed that a current merged target must reject dirty auto-commit even when it is explicit.
  The table now requires rejection and preservation of pending work for this case.
  B098 is closed without a production fix and no longer blocks I015.
  I015 adds tests without a production code change.
  Final validation:
  All 51 scenarios passed with the confirmed merged-target requirement.
  `make ci` passed. The complete integration suite passed in 560.074 seconds.
  The focused history table passed all nine scenarios, including rejection with unchanged pending work.

- [x] [I014] (P1) Use branch protection to select the sync publication path.
  Goal:
  Publish new work for a protected default branch through a pull request.
  The previous explicit default contract attempted a direct push and received `GH006` when required checks were absent.
  Requirements:
  - Resolve the default branch from the remote symbolic `HEAD` without special branch names.
  - Get the explicit branch protection state from GitHub before dirty commit generation.
  - Stop publication when the protection lookup fails or returns an invalid response.
  - Preserve local commits and pending files on a review branch for a protected default target.
  - Open the pull request against the resolved default branch and keep the review branch active.
  - Preserve direct publication for an unprotected default target.
  - Omit the push when the default branch has no local commits to publish.
  - Preserve rollback before publication and the recovery state after publication.
  Validation:
  - Reproduce the rejected direct push through the compiled CLI before production changes.
  - Exercise `main`, `master`, `qqq`, `default`, and `release/trunk` as protected default names.
  - Verify local commit ancestry, remote commit ancestry, stash restoration, and ordinary target behavior.
  - Verify lookup failures, publication failures, review reuse, and source-branch isolation.
  - Run focused tests and final `make ci`.
  Resolution:
  Sync now uses the explicit GitHub protection state to select direct publication or a review branch.
  Protected default work keeps local and remote commit ancestry and opens a pull request against the resolved default.
  Review reuse requires the same pull-request base and keeps explicit title and body values.
  The compiled CLI regression reproduced `GH006` before production changes.
  All 26 new CLI scenarios and final `make ci` passed on 2026-09-07.
  The changed prose has no mechanical language findings.
  Governor reports existing drift in four unchanged governance files.


- [x] [I011] (P0) Use one fixed-major version for Gix releases.
  Requested on 2026-08-09.
  Goal:
  Gix uses one fixed major version for its releases. Other repositories retain their declared SemVer or CalVer policy.
  Requirements:
  - Declare the fixed `v1` policy in the Gix release config only.
  - Select a minor Gix release for each intentional Gix public contract change.
  - Select a patch Gix release for compatible fixes and internal changes.
  - Keep standard major, minor, and patch analysis for other SemVer repositories.
  - Keep one version in the decision, Git tag, receipt, manifest, binary, and GitHub Release.
  - Make `go install github.com/tyemirov/gix@latest` install that version.
  - Retract the valid historical root-module versions through `v1.1.26`.
  - Exclude the invalid `v2` through `v7` tags from release selection.
  - Remove the obsolete Go install version contract without a compatibility path.
  - Keep the current CalVer selection contract.
  Validation:
  - Add public CLI coverage for fixed-major minor and patch selection.
  - Add release lifecycle coverage for one tag and one version identity.
  - Add compiled installation coverage for the canonical Go install command.
  - Run focused tests, module checks, `make ci`, Governor checks, and `git diff --check`.
  Resolution:
  Gix now declares the fixed `v1` policy in its release config. Other repositories retain standard SemVer or their declared CalVer policy.
  Gix public contract changes select minor releases. Compatible and internal changes select patch releases.
  The decision, tag, receipt, manifest, binary, and GitHub Release use one version.
  The release lifecycle no longer has a separate Go install version. The Gix module retracts prior root-module versions through `v1.1.26`.
  Fixed-major selection excludes other major tags. Standard SemVer still supports major, minor, and patch releases.
  The fixed-major policy remains internal to Gix. The shared version-decision contract remains `mprlab.version-decision/v1` for Gateway release consumers.
  Compiled installation coverage proves that `go install github.com/tyemirov/gix@latest` selects and reports the authoritative version.
  Focused tests, module checks, `make build`, `make ci`, Governor checks, and `git diff --check` passed on 2026-08-09.
- [x] [I010] (P1) Remove the redundant generic configuration decode.
  Goal:
  Use one strict YAML decoder for the application configuration schema.
  Requirements:
  - Decode YAML directly into the typed target configuration and reject unknown fields.
  - Expand inherited environment placeholders after YAML decoding without reparsing configuration data.
  - Preserve literal values, optional credential placeholders, required placeholder errors, and scalar characters from environment values.
  - Remove the generic `map[string]any` and `mapstructure` decode from the configuration loader.
  Validation:
  - Add public compiled-CLI coverage that rejects the removed `temperature` key through the strict YAML schema.
  - Preserve focused configuration-loader coverage for placeholder and unknown-field behavior.
  - Run the complete post-change `make ci` gate and `git diff --check`.
  Resolution:
  The application loader now does one strict YAML decode directly into the typed target.
  It rejects unknown fields through that decoder.
  Environment placeholders then expand in decoded string values without another decode of a generic YAML map.
  This step preserves literal characters, optional credential placeholders, and required-placeholder errors.
  The loader no longer imports `mapstructure` or constructs `map[string]any`.
  Command-specific operation option maps retain their separate typed decode after the application schema loads.
  Focused loader, documentation, and compiled-CLI regressions pass, including rejection of the removed `temperature` key.
  Both `make ci` gates, `make format`, the live version command, and `git diff --check` passed on 2026-08-08.
- [-] [I012] (P0) Make release policy invocation-owned.
  Requested on 2026-08-10.
  Goal:
  Keep Gix independent from MPR Lab repository files while it remains the release version authority.
  Requirements:
  - Require one explicit `semver` or `calver` policy for `gix release next`.
  - Accept a fixed major only for the SemVer policy.
  - Record the complete applied policy in version decision contract v2.
  - Make Gateway obtain application policy from the selected schema-v4 manifest.
  - Keep `make release`, `make publish`, and `make deploy` free of operator inputs.
  - Delete the obsolete `.mprlab/release.yml` contract after the fleet migration.
  Deliverables:
  - Typed CLI policy parsing and black-box release decision coverage.
  - Updated Gix and Gateway release preparation boundaries.
  - Migrated MPR application manifests and current technical documentation.
  Validation:
  - Run the focused Gix and Gateway lifecycle tests.
  - Run the final repository CI gates after the last application change.
  - Run the Governor, STE, and Git checks on changed technical documents.

- [x] [I013] (P2) Normalize managed policy content.
  Requested on 2026-08-13.
  Goal:
  The repository policy matches the current MPR Lab Governor contract.
  Requirements:
  - Add the current managed `Credential Discovery` section to `.mprlab/POLICY.md`.
  - Preserve application files and repository-owned governance text.
  Validation:
  - Run the Governor check.
  - Run `git diff --check`.
  Resolution:
  The Governor added the current `Credential Discovery` rules to `.mprlab/POLICY.md`.
  The update preserved application files and other governance text.
  The Governor check, policy STE check, and `git diff --check` passed on 2026-08-13.
  The full issue tracker retained 275 pre-existing mechanical STE findings. The new I013 text added none.
  Follow-up on 2026-08-22:
  The current Governor contract added the selected manifest rules and updated credential discovery.
  The language checker found the same 275 historical mechanical errors in the issue tracker.
  This cleanup corrected those errors without a change to issue identity, status, technical meaning, or validation evidence.
  The Governor check, policy and tracker language checks, and `git diff --check` passed.

## Maintenance

- [ ] [M001R] (P2) Backlog hygiene and archive.
  Goal:
  Keep the issue tracker reliable, readable, and focused on active work while preserving resolved history in the appropriate archive.
  Requirements:
  - Cadence: run weekly during active development and before each release cut.
  - Validate section names, identifier prefixes, recurrence suffixes, priority markers, dependencies, and duplicate IDs against the current `issues-md-format.md`.
  - Reconcile stale statuses, duplicate issues, broken references, obsolete instructions, and entries filed under the wrong section.
  - Move completed non-recurring history to the repository issue archive or durable documentation when the active tracker becomes noisy.
  - Keep active, blocked, planning, and recurring entries visible in `.mprlab/ISSUES.md`.
  Deliverables:
  - Normalized `.mprlab/ISSUES.md` structure and statuses.
  - Updated issue archive or docs when completed entries are removed from the active tracker.
  - A short `Last run:` note summarizing the cleanup and any follow-up issues filed.
  Validation:
  - Re-read `.mprlab/ISSUES.md` after edits and confirm every issue is under the right section with a unique section-aware ID.
  - Confirm recurring entries remain open and keep the `R` suffix.
  - Confirm no active, blocked, recurring, or planning work was archived.
  Last run: 2026-07-24.
  The run archived 57 resolved or obsolete entries and retained 11 active entries.
  It normalized one-off maintenance IDs that incorrectly had a recurring suffix.
  It filed M014 for a discovered forward-only schema violation.
- [ ] [M002R] (P2) Polish open issues.
  Goal:
  Keep unresolved work executable by making each open issue concrete, ordered, and testable.
  Requirements:
  - Cadence: run weekly during active development and before handing a repo to automated execution.
  - Review every unresolved non-recurring issue for missing context, dependencies, repro steps, acceptance criteria, and validation expectations.
  - Make priorities concrete and make sure that each open issue has actionable deliverables.
  - Merge duplicate open issues or add explicit dependency links when separate entries must remain.
  - Do not close or implement issues as part of this polish pass unless that work is separately requested.
  Deliverables:
  - Open issues with enough detail for a person or agent to execute without rediscovery.
  - New or updated dependency markers where ordering matters.
  - A short `Last run:` note listing the number of issues polished and any blockers found.
  Validation:
  - Sample the open entries after the pass and confirm each has clear next actions and validation expectations.
  - Confirm no recurring runbook was marked complete.
  - Confirm duplicates were merged or explicitly cross-referenced.
- [ ] [M003R] (P2) Architecture and policy review.
  Goal:
  Catch architecture, policy, and workflow drift before it becomes hidden maintenance debt.
  Requirements:
  - Cadence: run monthly, before large refactors, and after major framework or runtime changes.
  - Review the codebase, docs, and workflow against `AGENTS.md`, `.mprlab/POLICY.md`, relevant `.mprlab/AGENTS.*.md` guides, and the current architecture notes.
  - Look for drift from forward-only contracts, edge-validation boundaries, smart-constructor usage, testing policy, and module ownership.
  - Record findings as new Maintenance issues with concrete scope, priority, and validation.
  - Close the pass with a no-action note only when the review finds no actionable drift.
  Deliverables:
  - New Maintenance issues for each actionable architecture or policy drift finding.
  - Updated notes on areas reviewed and areas intentionally left unchanged.
  - A short `Last run:` note with the review scope and outcome.
  Validation:
  - Confirm every finding is represented as an issue with owner-readable context and validation criteria.
  - Confirm no implementation changes were mixed into the review runbook unless separately requested.
  - Confirm all recurring runbooks remain open.
- [ ] [M004R] (P1) Dependency and security audit.
  Goal:
  Keep third-party dependencies, runtime versions, and security-sensitive configuration within the current supported contract.
  Requirements:
  - Cadence: run weekly for active apps and before each release cut.
  - Inspect package managers, lockfiles, language toolchains, container bases, and generated clients for known vulnerabilities or stale direct dependencies.
  - Review auth, secret, CORS, CSP, SQL, network, and permission-sensitive configuration for drift from the current contract.
  - Prefer current supported dependencies.
  - Do not add compatibility shims for obsolete dependency behavior.
  - File separate Maintenance or BugFix issues for each actionable vulnerability, unsupported runtime, or security-contract gap.
  Deliverables:
  - Documented audit commands or data sources used for the pass.
  - Updated issues for each actionable dependency or security finding.
  - A short `Last run:` note with clean result or follow-up issue IDs.
  Validation:
  - Rerun the repository-native audit, lint, or dependency checks used for the pass.
  - Confirm every finding is either filed, fixed under a separate issue, or explicitly marked not applicable with evidence.
  - Confirm no secrets or private payloads were written into the tracker.
- [ ] [M005R] (P1) CI, release, and artifact health.
  Goal:
  Keep the repository's validation, release, publication, and generated artifact surfaces trustworthy.
  Requirements:
  - Cadence: run before every release, publish, or deploy, and weekly for critical services.
  - Verify repository-native CI, lint, format, coverage, release, publish, Docker image, Pages, and artifact workflows still match the documented contract.
  - Examine generated artifacts, release tags, published images, and Pages outputs for source-to-public drift.
  - File concrete follow-up issues for failing gates, stale artifacts, missing release prerequisites, or undocumented workflow changes.
  - Do not do a production deployment from this runbook unless the operator explicitly requests that deployment.
  Deliverables:
  - Recorded gate status and artifact surfaces inspected.
  - Follow-up issues for each reproducible CI, release, publish, or artifact drift problem.
  - A short `Last run:` note with commands run and any skipped surfaces.
  Validation:
  - Use repository-native `make` targets or documented release helpers for checks.
  - Confirm release and deployment ownership boundaries remain separate.
  - Confirm public or published artifacts match the intended source revision when that surface is inspected.
- [ ] [M006R] (P1) Code contract and static hygiene.
  Goal:
  Keep source contracts explicit, current, and statically guarded against policy drift.
  Requirements:
  - Cadence: run monthly and before large refactors.
  - Scan for dead code, unused exports, duplicated literals, silent fallbacks, legacy aliases, compatibility reads, and zero-but-invalid domain states.
  - Examine static analysis, coverage, schema, and contract guards that must prevent drift.
  - File focused Maintenance issues for each concrete violation instead of broad cleanup placeholders.
  - Keep the current canonical contract only.
  - Do not preserve obsolete behavior unless a product requirement explicitly says so.
  Deliverables:
  - Issue entries for each actionable static hygiene or contract violation.
  - Notes on static tools, searches, and contract guards used during the pass.
  - A short `Last run:` note with clean result or follow-up issue IDs.
  Validation:
  - Rerun the relevant static checks, contract tests, or repository searches used to identify drift.
  - Confirm every finding has a narrow follow-up issue and does not duplicate existing backlog work.
  - Confirm no implementation changes were mixed into the audit unless separately requested.
- [ ] [M007R] (P1) Production drift and health.
  Goal:
  Detect when production, public, or scheduled runtime state has drifted from the intended repository contract.
  Requirements:
  - Cadence: run weekly for deployed services and after each publish or deploy.
  - Compare current source, runtime configuration, published images, public routes, scheduled jobs, and health checks for drift.
  - Inspect real operator-facing surfaces rather than assuming merged source is deployed.
  - File follow-up issues for stale images, stale Pages output, missing routes, failed monitors, invalid production config, or undocumented runtime differences.
  - Stop before production deploy or destructive operator actions unless the operator explicitly requests them.
  Deliverables:
  - Recorded source revision, public artifact, route, image, or health surfaces inspected.
  - Follow-up issues for each source-to-runtime drift finding.
  - A short `Last run:` note with evidence links or commands used.
  Validation:
  - Verify inspected production or public surfaces directly where access is available.
  - Confirm any deploy-required finding is filed with the exact publish/deploy boundary and owner.
  - Confirm no production state was changed by the audit unless explicitly requested.
- [ ] [M008R] (P2) Documentation and runbook hygiene.
  Goal:
  Keep durable documentation and runbooks aligned with the current behavior users and operators actually rely on.
  Requirements:
  - Cadence: run before release cuts and after merge bursts that change user-facing or operator-facing behavior.
  - Review README, ARCHITECTURE, PRD, CHANGELOG, docs, runbooks, setup guides, and local workflow notes for stale behavior or missing new contracts.
  - Update docs when closed issues changed durable behavior, public APIs, operator workflows, release semantics, or deployment expectations.
  - Remove or rewrite stale instructions instead of preserving obsolete alternatives.
  - File separate issues for documentation gaps that require product or implementation decisions.
  Deliverables:
  - Updated documentation or filed follow-up issues for each gap.
  - A short `Last run:` note listing docs inspected and changes made.
  - Cross-references from archived issue history to durable docs when useful.
  Validation:
  - Examine links, command names, paths, and public contract descriptions touched by the pass.
  - Confirm docs describe the current canonical path only.
  - Confirm issue archive and active tracker references remain consistent.
  Last run: 2026-07-24.
  The run reviewed README, ARCHITECTURE, CHANGELOG, the documentation site, and design or runbook notes.
  It documented release commit roles and the local web audit queue.
  It marked superseded design and refactor notes as historical.
  It filed M014 for a legacy workflow-schema fallback.
- [ ] [M014] (P1) Remove the legacy flat workflow-safeguards schema.
  Found on 2026-07-24 during the backlog and documentation audit.
  Observation:
  - `internal/workflow/safeguards.go` accepts an unwrapped safeguards map and silently classifies it as `hard_stop` or `soft_skip` according to an internal fallback.
  - The pre-audit README documented legacy flat maps as accepted `hard_stop` input.
  - This audit removed that obsolete instruction, but the unsupported code path remains.
  - The binding forward-only contract forbids legacy configuration reads, aliases, and fallback behavior.
  Requirements:
  - Accept only the explicit `safeguards.hard_stop` and `safeguards.soft_skip` shape at the workflow configuration boundary.
  - Reject an unwrapped safeguards map with a contextual configuration error before any repository action is planned or executed.
  - Remove the legacy fallback branch and its regression expectations.
  - Do not add a migration reader or runtime compatibility path.
  - Update examples and README so they describe the one current schema only.
  Validation:
  - Add public workflow coverage that rejects a flat safeguards map before mutation.
  - Verify that the structured form retains its hard-stop and soft-skip behavior.
  - Run `make test`, `make lint`, `make ci`, and `git diff --check`.
- [x] [M015] (P1) Update the LLM Proxy Go client to the latest release.
  Requested on 2026-07-25.
  Goal:
  Move the direct `github.com/tyemirov/llm-proxy/pkg/llmproxyclient` dependency from v0.2.21 to the current published v0.2.46 contract.
  Requirements:
  - Update the direct module requirement and its checksums without retaining obsolete client behavior.
  - Adapt the Gix LLM Proxy transport only if the current client API requires it.
  - Preserve the observable v2 request path, provider routing, model selection, token limit, response handling, and connection failover contracts.
  Validation:
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  The client was updated to v0.2.46.
  The Go module floor was raised to 1.25.12 with the dependency graph selected by the current client.
  Gix now puts its configured proxy work budget on each v2 messages request.
  It retains the caller-owned HTTP timeout.
  The HTTP-boundary regression verifies the canonical timeout header with provider, model, and token routing.
  `make format`, `make test`, `make lint`, `make ci`, `go mod verify`, and `go mod tidy -diff` passed on 2026-07-25.
  `git diff --check` also passed.
  The fast and black-box suites also passed with `GOTOOLCHAIN=go1.25.12`.
- [x] [M016] (P0) Correct the published SemVer history and establish the Go v5 module line.
  Requested on 2026-08-08 after the release audit found breaking changes published as consecutive `v1.1.x` patch releases.
  Goal:
  Publish the historically correct v2 through v5 release boundaries.
  Make the current v5.0.1 release installable through the canonical Go major-version module path.
  Requirements:
  - Publish v2.0.0, v3.0.0, v4.0.0, v4.1.0, and v5.0.0 as immutable aliases.
  - Point each alias at its audited historical release commit.
  - Reconstruct every aliased manifest, release note, and Pages marker with the corrected version instead of copying internally false artifacts.
  - Preserve the original binaries and source/release commit identities for each historical alias.
  - Change the current module path and all self-imports to `github.com/tyemirov/gix/v5` before v5.0.1.
  - Keep the historical migration bounded to the declared mapping.
  - Fail before mutation on conflicting state.
  - Remove the migration path after completion.
  Validation:
  - Public migration coverage proves exact mapping, corrected manifests and Pages markers, complete asset inventories, and pre-mutation rejection of conflicts.
  - `make ci`, `make build`, `go mod verify`, `go mod tidy -diff`, and `git diff --check` pass for the v5 source.
  - Every requested annotated tag and ready GitHub Release resolves to its audited commit with verified assets.
  - `go install github.com/tyemirov/gix/v5@v5.0.1` succeeds and the installed executable reports v5.0.1.
  Resolution:
  The audited v2.0.0, v3.0.0, v4.0.0, v4.1.0, and v5.0.0 aliases are ready GitHub Releases.
  Each alias points at its historical release commit.
  Their original binaries remain byte-identical.
  Their release notes, manifests, and embedded Pages markers identify the corrected versions.
  They retain the audited source and release commits.
  Current source now uses the canonical `github.com/tyemirov/gix/v5` module path throughout.
  The bounded migration rejected conflicting state and passed public tests plus two live read-only rehearsals.
  It published and verified each target asset and was removed after completion.
  `make format`, `make ci`, `make build`, `go mod verify`, and `go mod tidy -diff` passed before v5.0.1.
  Python syntax checks and `git diff --check` also passed.

- [x] [M017] (P2) Align governance with the current Governor templates and run all pull-request checks in one workflow.
  Evidence:
  The Governor check failed on eight outdated managed files and a missing unit-test workflow.
  Requirements:
  - Refresh the managed guides and keep the existing repository policy section.
  - Run `make test` for every pull request and every push to `master`, with read-only repository permissions.
  - Keep one workflow, `.github/workflows/ci.yml`, with separate jobs for formatting and lint, and for tests.
  - Record the approval of that workflow in the repository policy section.
  Validation:
  The Governor check passes with no remaining entries. `actionlint` accepts the workflow. `make test`, `make check-format`, and `make lint` pass locally.
  The first GitHub run of the updated workflow remains pending until the change is pushed.
  Resolution:
  `.github/workflows/ci.yml` runs both jobs for every pull request and every push to `master`. The managed guides match the current templates.

## Features

- [ ] [F010] (P1) Make GitHub and GitLab first-class forge providers in one `gix` repository fleet.
  Requested on 2026-07-24.
  Goal:
  A single `gix` configuration and invocation must operate correctly over a root with GitHub and GitLab repositories.
  Provider selection must come from the parsed origin host.
  GitHub repositories use the GitHub adapter, and GitLab repositories use the GitLab adapter.
  Operators do not change roots, commands, or credentials by hand.
  Required outcome:
  - Support public `github.com` and `gitlab.com` as explicit provider kinds in the current configuration contract.
  - Preserve the complete GitLab project path, including nested groups such as `group/subgroup/project`.
  - Never reduce GitLab identity to a fixed two-segment GitHub-style `owner/repository` pair.
  - Make Git-only operations host-neutral and make forge-aware operations select the configured provider for each repository independently.
  - Treat pull requests and merge requests as one canonical `review request` concept in generic code and workflows.
  - Map that concept to a pull request in the GitHub adapter.
  - Map that concept to a merge request in the GitLab adapter.
  - Report unsupported or unconfigured remotes explicitly. An audit or workflow must not silently skip a GitLab repository because it is not GitHub.
  Scope boundary:
  - This feature covers discovery, audit, remote conversion, repository metadata, `sync`, workflow execution, review requests, web audit, CLI, config, and documentation.
  - Keep GHCR cleanup, GitHub Pages, and GitHub Release publication explicitly GitHub-scoped.
  - Keep this scope until a separate feature specifies a GitLab equivalent.
  - For a GitLab repository, fail before mutation with a capability-specific error.
  - Do not present these integrations as generic provider support.
  - Deliver public-host support.
  - Keep host as first-class data in the provider registry and identity model.
  - Keep support for a later issue that adds a configured self-hosted forge without another GitHub-shaped redesign.
  Current evidence:
  - `internal/repos/shared/types.go` defines canonical Git, SSH, and HTTPS URL prefixes with `github.com` embedded in each constant.
  - `internal/audit/helpers.go` recognizes only GitHub URL forms.
  - `internal/audit/service.go` rejects a non-GitHub origin.
  - The discovery loop treats an inspection error as skippable and can omit a GitLab repository from a mixed audit.
  - `cmd/cli/application_config.go`, `cmd/cli/application_bootstrap.go`, and `cmd/cli/default_config.yml` expose only `github.credential` and wire that credential directly into the GitHub client context.
  - `internal/workflow/executor.go` assumes GitHub metadata is available before it can build repository state, even when an operation is Git-only.
  - `internal/branches/syncflow` directly calls the GitHub CLI client for pull-request discovery and creation.
  - It resolves shorthand targets to `github.com` and normalizes only GitHub remote URL forms.
  - `internal/repos/remotes`, `internal/migrate`, `internal/ghcr`, release scripts, and several web/API labels encode GitHub-only names or URLs. Each call site needs an explicit classification as generic, provider-capable, or GitHub-only rather than an implicit GitHub default.
  Canonical configuration contract:
  - Replace the top-level `github` block with one required `forges` collection. Normal application startup accepts only this new schema.
  - Give each entry exactly `kind`, `host`, and `credential`.
  - Set `kind` to the closed enum `github` or `gitlab`.
  - Set `host` to a lower-case DNS host without scheme, path, port, userinfo, or trailing slash.
  - Set `credential` to a non-empty literal or a `${ENVIRONMENT_VARIABLE}` reference from the inherited process environment.
  - The same host may appear once only. A configured host has one provider kind, one credential source, and one adapter. Conflicting duplicate host entries are a configuration error.
  - The generated default configuration must use this exact shape:
    ```yaml
    forges:
      - kind: github
        host: github.com
        credential: "${GH_TOKEN}"
      - kind: gitlab
        host: gitlab.com
        credential: "${GITLAB_TOKEN}"
    ```
  - Credentials remain user-owned process environment inputs. Do not add dotenv loading, guessed token names, cross-provider token reuse, or a credential fallback chain.
  Canonical repository identity contract:
  - Introduce a provider-neutral immutable identity owned by a new `internal/forge` package. It contains the remote name, normalized transport, normalized host, forge kind, and full slash-separated project path.
  - Parse these forms through one URL parser: SCP-style SSH (`git@host:path.git`), SSH URL (`ssh://git@host/path.git`), and HTTPS (`https://host/path.git`). Strip only the terminal `.git` suffix, normalize the host to lower case, and preserve every project-path segment for provider resolution.
  - The generic identity must not contain `Owner`, `Repository`, `GitHubRepository`, or a hard-coded GitHub URL prefix. GitHub-specific adapters may derive a two-segment owner/repository value only after the generic parser has selected the GitHub provider.
  - Reject malformed URLs, empty project paths, and paths that do not satisfy the selected provider shape.
  - Use a precise repository-scoped error.
  - Report an unconfigured valid host as `unsupported` or `unconfigured`.
  - Never reinterpret that host as GitHub.
  - Replace audit/API/CSV fields that expose GitHub-specific identity names with `origin_host`, `origin_provider`, `origin_project_path`, `canonical_project_path`, and `final_project_path`. Remove old GitHub-specific field names from the current public contract rather than emitting aliases or duplicate columns.
  Provider abstraction and capability contract:
  - Add a `ForgeProvider` interface and a host-indexed registry in `internal/forge`. Generic packages receive the registry and repository identity, never a `githubcli.Client`.
  - Model only observable shared behavior in the interface.
  - Include repository metadata, project identity, review-request operations, default-branch updates, branch protection, and provider capability discovery.
  - Define typed `RepositoryMetadata`, `ReviewRequest`, `ReviewRequestQuery`, and provider errors in the generic forge package.
  - Give a review request provider-neutral refs, title, body, state, web URL, and provider-native ID.
  - Do not refer to `PullRequest` or `MergeRequest` in a generic package.
  - Keep the existing GitHub CLI implementation behind a GitHub adapter during migration.
  - Make each invocation host-aware and make its input and output conform to the generic types.
  - Implement a GitLab REST v4 adapter behind the same interface.
  - URL-encode the complete nested project path for project endpoints.
  - Use only the configured GitLab credential.
  - Map merge-request state, branches, title, body, and web URL to the generic review-request model.
  - Define explicit capability constants.
  - Make generic operations declare required capabilities before repository mutation.
  - Preflight the selected provider and report unsupported capabilities with provider, host, repository path, and operation name.
  - Do not attempt a GitHub call as a fallback.
  Operation classification and canonical terminology:
  - Classify `files`, folder rename, Git fetch/push, local branch inspection, and transport-only remote conversion as Git-only. They run for both providers and do not require a forge credential.
  - Classify audit canonicalization/default-branch lookup, `sync`, default-branch management, review-request cleanup, and workflow review-request actions as provider-capable. They resolve the registry per repository and require the capability declared by that operation.
  - Replace generic `prs` command, action, and config terms with canonical `review-requests` and `review-request` names.
  - Remove the old `prs` and `pull_request` public names without aliases.
  - Use "pull request" only inside the GitHub adapter.
  - Use "merge request" inside the GitLab adapter and "review request" in generic summaries.
  - Update `sync` metadata, options, and workflow action builders to use generic review-request types.
  - Continue GitHub pull request creation or update.
  - Create or update the corresponding GitLab merge request against the same semantic base branch.
  - Classify `packages delete`, GHCR calls, GitHub Pages artifact publication, and GitHub Release object publishing as `github` capabilities. Expose the boundary in help and errors instead of silently treating them as available on GitLab.
  Forward-only migration boundary:
  - Deliver one bounded `gix config migrate-forges --config <path>` migration path before normal configuration bootstrap.
  - Read only the old top-level `github.credential`.
  - Write the new `forges` document atomically and validate its current schema.
  - Preserve an operator-visible backup of the pre-migration file.
  - Decode only `forges` during normal startup after this feature.
  - Report a legacy `github` block as a schema error that names the migration command.
  - Do not retain a dual reader, aliases, defaults, or runtime compatibility code.
  - Change all examples, generated config, documentation, command help, web copy, and tests in the same change.
  - Remove the migration command after the documented migration window.
  - Do not keep the migration command as a permanent fallback parser.
  Detailed technical plan:
  1. Establish a failing mixed-provider contract before refactoring.
     - Add black-box fixtures for GitHub, GitLab, nested GitLab, and unsupported-host repositories under one root.
     - Use local Git repositories and controlled provider doubles.
     - Do not use live credentials or network calls in tests.
     - Capture the GitHub-only audit skip, URL failure, workflow dependency, and pull-request-only sync behavior in focused tests.
     - Make the replacement prove an observable contract, not only successful compilation.
     - Inventory every import of `internal/githubcli`, every literal `github.com`/`api.github.com`, every `PullRequest`/`prs` identifier, and every GitHub-only command. Record its classification and target owner package before moving code.
  2. Replace configuration and bootstrap ownership.
     - Replace `ApplicationGitHubConfiguration` with `ApplicationForgeConfiguration` and an ordered `ApplicationForgesConfiguration` collection. Validate exact hosts, kinds, duplicate hosts, credentials, and environment-reference resolution at configuration load time.
     - Build one `forge.Registry` in `cmd/cli/application_bootstrap.go`.
     - Inject it into audit, workflow, sync, web, migration, and command constructors.
     - Remove the globally injected GitHub credential and context path.
     - Implement the one-off migration command as a bootstrap exception with its own narrow old-schema reader. Keep normal startup and all regular configuration tests free of legacy field decoding.
     - Update `cmd/cli/default_config.yml` and configuration validation tests to demonstrate both providers and credential isolation.
  3. Create the provider-neutral remote and repository identity layer.
     - Move transport parsing and remote URL rendering out of `internal/repos/shared` GitHub constants into `internal/forge/identity` (or an equivalently owned forge package).
     - Add parser, validation, normalization, equality, and renderer tests for all supported SSH and HTTPS forms.
     - Cover GitHub projects, nested GitLab projects, malformed paths, and unsupported hosts.
     - Refactor remote canonicalization and protocol conversion to change only the selected transport.
     - Preserve the selected host and complete project path.
     - Keep a GitLab `group/subgroup/project` remote exact in SSH and HTTPS output.
     - Remove GitHub URL constants from generic shared types after every caller uses the new identity renderer.
  4. Introduce provider adapters and typed capabilities.
     - Define the registry, provider interface, generic metadata/review-request types, capability constants, and repository-scoped provider errors in `internal/forge`.
     - Adapt `internal/githubcli` behind the GitHub provider without a change to external GitHub behavior.
     - Make sure that commands and API calls use the configured GitHub host.
     - Add the GitLab REST v4 client and adapter with focused request and response tests.
     - Include URL-encoded nested paths and necessary review-request pagination.
     - Centralize credential redaction.
     - Make sure that logs and errors exclude provider tokens, authorization headers, and raw environment values.
  5. Make audit and the web audit contract provider-aware.
     - Refactor `internal/audit` to parse every configured/recognizable Git remote through forge identity. Basic audit must retain a row for every Git repository, including unconfigured hosts, instead of continuing past an inspection failure.
     - Resolve canonical identity and remote default branch through the selected provider when it has that capability.
     - Retain Git default-branch discovery as the Git-only source when provider metadata is not necessary.
     - Replace GitHub-specific fields and payloads with provider-neutral identity fields.
     - Preflight provider capability before the web queue queues or applies a forge-aware action.
     - Keep Git-only actions available for both providers.
     - Show GitHub-only actions as unavailable for GitLab.
  6. Refactor workflow, sync, and review-request flows.
     - Change workflow operation construction so each operation declares whether it is Git-only or which forge capabilities it needs. The executor must build Git-only repository state without requiring provider metadata.
     - Replace direct GitHub client calls in `internal/branches/syncflow` with generic review-request operations.
     - Preserve branch safety, dirty-worktree behavior, branch collision handling, commit generation, and push order.
     - Keep provider-specific review behavior only at the adapter boundary.
     - Use an explicit canonical form for shorthand targets, or reject shorthand without a known host.
     - Do not interpret an unqualified `owner/repo` as `github.com`.
     - Support explicit remote URLs and configured provider-qualified targets.
     - Rename public review-request command, action, and config keys.
     - Update CLI and web help plus emitted messages.
     - Remove all legacy aliases from command registration and configuration decoding.
  7. Apply capability gating to remaining commands and scripts.
     - Refactor `default`, migration, remote metadata, and each workflow action that receives `githubcli.Client`.
     - Make each item receive the registry and required capability set.
     - Keep GHCR/package cleanup, GitHub Pages deployment scripts, and GitHub Release publication in explicit GitHub-owned packages. Make their command validation reject GitLab targets before any remote/API mutation, with actionable host/provider/capability context.
     - Review release and documentation scripts for hard-coded GitHub links.
     - Use provider metadata for generic repository links.
     - Keep intentional GitHub release links clearly named.
  8. Remove the old contract and document the finished one.
     - After registry integration, delete generic GitHub constants, client dependencies, config fields, old public terms, and duplicate provider-selection logic.
     - Update documentation, sample config, snapshots, web labels, and changelog with mixed-fleet examples.
     - Document the GitHub-only capability boundary.
     - Add a concise provider support matrix to documentation that distinguishes Git-only, both-provider, GitHub-only, and unsupported-host behavior.
  Validation matrix:
  - Run compiled `gix audit` against GitHub, GitLab, nested GitLab, and unsupported-host fixtures under one root.
  - Verify deterministic rows for all four repositories.
  - Verify correct provider, host, project path, transport, and default branch values for GitHub and GitLab.
  - Verify that the unsupported host has an explicit diagnostic row.
  - `gix files add`, `gix files replace`, folder rename, and Git-only remote protocol conversion work across GitHub and GitLab fixtures without requiring either forge credential. Protocol conversion preserves host and the entire GitLab nested project path.
  - Verify GitHub pull request operations through a GitHub review-request fixture.
  - Verify GitLab merge request operations through a GitLab REST fixture.
  - Drive both cases through the same generic `sync` workflow and report a provider-appropriate URL.
  - Make mixed `sync` runs preflight all affected repositories.
  - Report missing GitLab credentials or capability precisely before mutation of the GitLab target.
  - Do not attempt a GitHub request or token use for that failure.
  - GitHub-only commands reject a GitLab repository before mutation, name the unavailable capability, and leave the working tree/remotes unchanged.
  - Prove that `forges` is the only accepted runtime schema.
  - Reject duplicate hosts, invalid kinds, and legacy `github` config during normal startup.
  - Prove that credentials do not cross provider boundaries and migration output passes validation.
  - Static guard tests or repository checks prove no `github.com`, `api.github.com`, `githubcli`, `PullRequest`, `prs`, or `pull_request` dependency remains in provider-neutral packages. Intentional GitHub adapter/package/release references are allowlisted by package boundary, not by broad text suppression.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check` after each completed slice and before resolution. The final `make ci` must retain the repository's complete coverage gate.
  Acceptance criteria:
  - Configure both public forges once and run one command over mixed roots.
  - Get correct per-repository behavior without repository moves, config swaps, or manual provider selection.
  - GitLab nested-group repositories are never truncated, rehomed to GitHub, or silently omitted.
  - Give generic code one forge-neutral identity and review-request contract.
  - Contain all provider branches in the registry, adapter, and capability boundary.
  - The current public schema and terminology are forward-only. No runtime compatibility aliases or fallback paths for the old GitHub-only configuration or PR vocabulary remain after migration.
  - GitHub-specific capabilities are explicit and safe, while supported generic operations have equivalent observable behavior on GitHub and GitLab.
- [x] [F011] (P1) Prepare the canonical personal and MPR Lab license fleet rollout.
  Requested on 2026-07-28.
  Goal:
  Make Gix the single forward-only owner of a reviewed licensing rollout.
  Create draft pull requests across both GitHub fleets with one explicit command.
  Requirements:
  - License eligible `tyemirov` source repositories under the unmodified PolyForm Noncommercial 1.0.0 text.
  - Keep personal, nonprofit, charitable, educational, public-research, public-health, environmental, and government uses permitted.
  - Require a separate written license for commercial use.
  - License eligible `MarcoPoloResearchLab` source repositories under one current proprietary contract owned by Marco Polo Research Lab LLC.
  - Put commercial-license contact information in a separate notice.
  - Do not present that notice as an executed commercial agreement.
  - Remove obsolete root license aliases in each proposed change so only the canonical `LICENSE`, `NOTICE`, and `COMMERCIAL_LICENSE.md` contract remains.
  - Exclude forks and fail closed for empty repositories, third-party license notices, or contribution-rights questions.
  - Freeze the reviewed repository inventory and verify live identity, default branch, visibility, and license blob fingerprints before any mutation.
  - Use isolated sparse clones instead of existing operator worktrees.
  - Create only draft pull requests.
  - Restore and clean local automation branches, and never merge changes automatically.
  - Remove the obsolete `template` workflow-variable alias.
  - Keep `license_template` as the only current template selector.
  Deliverables:
  - Embedded `polyform-noncommercial` and current MPR Lab proprietary template bundles.
  - A canonical reusable rollout workflow, reviewed fleet manifest, read-only plan command, explicit apply command, and operator documentation.
  - Automated coverage for template fidelity, the forward-only variable contract, manifest validation, drift rejection, and isolated plan behavior.
  Validation:
  - Run the read-only rollout plan against the live GitHub fleet and confirm the reviewed apply/hold counts.
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  Gix now owns exact PolyForm Noncommercial 1.0.0 and current MPR Lab proprietary bundles.
  It owns the forward-only `license_template` contract and the frozen 103-repository inventory.
  It also owns six legal holds, isolated sparse-clone execution, draft-pull-request recovery validation, and the `make license-rollout-apply` mutation boundary.
  The live read-only plan verified 97 eligible repositories and six holds.
  The remote preflight found no existing draft pull requests or orphan rollout branches.
  An isolated rehearsal rendered the official PolyForm file byte-for-byte.
  It committed the complete three-file bundle without a push.
  `make format`, `make test`, `make lint`, `make ci`, `make license-rollout-plan`, and `git diff --check` passed on 2026-07-28.
  No target repository branch or pull request was created.
- [x] [F012] (P1) Retain an explicit number of recent GHCR package versions.
  Requested on 2026-07-28.
  Goal:
  Make `gix packages delete --keep 3` retain the three newest GitHub Container Registry package versions for each repository in scope and delete every older version.
  Requirements:
  - Require an explicit positive `--keep <count>` value before listing or deleting package versions.
  - Define newest with the GitHub `created_at` package-version timestamp.
  - Use the version identifier as a deterministic tie-breaker.
  - Snapshot and validate each paginated package version before the first delete.
  - Prevent deletion from a shift of later pages or partial use of malformed list data.
  - Apply retention to tagged and untagged versions.
  - Remove the obsolete untagged-only purge contract instead of a second mode.
  - Preserve repository discovery, GitHub owner resolution, optional `--package` override, configured API endpoint, and configured credential ownership.
  Deliverables:
  - Public CLI coverage that proves `--keep` is mandatory and positive.
  - Coverage that proves deletion of tagged and untagged versions older than the retained set.
  - GHCR HTTP-boundary coverage for pagination, timestamp ordering, deterministic ties, no-op retention, and malformed version data.
  - Updated current configuration, command help, README, architecture, and changelog contracts.
  Validation:
  - Run `make format`, `make test`, `make lint`, `make ci`, and `git diff --check`.
  Resolution:
  `gix packages delete` now requires a positive invocation-owned `--keep` count.
  It snapshots and validates all GHCR version pages.
  It orders versions by `created_at` and descending version ID.
  It preserves the newest requested count and deletes all older versions oldest-first.
  Public CLI and HTTP-boundary coverage verifies counts, pagination, ties, no-op retention, malformed snapshots, and partial failures.
  README, architecture, current config, command help, and changelog contracts now describe the retention scope.
  `make format`, `make lint`, `make test`, `make ci`, and `git diff --check` passed on 2026-07-28.


- [x] [F013] (P1) Discard selected tracked file changes.
  Goal:
  Restore selected tracked paths to the current commit without a new commit or a push.
  Requirements:
  - Support `gix discard <path>...` and `gix discard --all` in the current repository.
  - Restore staged and unstaged changes in the selected tracked paths.
  - Remove selected Git index additions absent from the current commit.
  - Keep existing commits, branch references, unselected changes, and untracked files.
  - Treat path selectors as literal paths relative to the current directory.
  - Apply `--all` to the complete containing repository.
  - Reject invalid selectors and untracked file obstructions before a change.
  - Reject file aliases that would change untracked files or unselected tracked paths.
  - Run without configuration creation, credentials, or a confirmation prompt.
  - Keep `gix files rm` as a separate history operation.
  - Use `gix sync` to commit and publish work without a separate save command.
  Validation:
  - Confirm the expected failure through the compiled CLI before implementation.
  - Verify file contents, Git index contents, commits, and branch references through public CLI tests.
  - Run focused tests, `make ci`, documentation checks, and `git diff --check`.
  Resolution:
  The CLI now restores selected tracked paths to the current commit with one native Git restore operation.
  The command keeps existing commits, branch references, untracked files, and unselected changes.
  The command also protects file aliases on filesystems that ignore letter case or normalize Unicode names.
  The initial CLI tests failed because the command was absent.
  Additional tests reproduced file loss through file aliases before the correction.
  All 12 discard test groups passed after the correction.
  The final `make ci` gate, local build, and `git diff --check` passed on 2026-10-21.
  Independent review found no remaining blockers.
  The changed prose has no new mechanical language findings.
  Governor reported the same nine findings as the initial check.

## Planning
*do not implement yet*

- [x] [P007] (P1) Select application lifecycle timeout inputs.
  Goal:
  Define application-owned timeout values for the installed Gateway lifecycle.
  Evidence:
  Gateway `v6.1.0` accepted the corrected manifest shape during a read-only release plan.
  The plan then stopped with `manifest requires effective startup timeout: resource= operation=`.
  Open Decisions:
  - Select effective startup, completion, readiness, request, and shutdown timeouts.
  - Select operation-specific overrides and polling inputs when the lifecycle requires them.
  Requirements:
  - Keep timeout policy in the selected application manifest.
  - Validate the declared inputs through read-only lifecycle plans before a production operation.
  Resolution:
  The manifest now declares startup `1m`, completion `30m`, readiness `10m`, request `1m`, and shutdown `30s`.
  Repository reads use `app_lifecycle.repository_read` with five attempts and polling intervals from `1s` to `10s`.
  Validation:
  The original manifest error was reproduced with the installed Gateway `v6.1.0`.
  The changed manifest passed the release, publish, and deploy plans in a local Git fixture on 2026-10-21.
  Each plan reported zero changed tasks and zero failures.
  The fixture used a local Git remote for source capture.
  An independent release plan used the exact candidate manifest with a fixture-local Git transport.
  It passed with 66 successful tasks, zero changed tasks, and zero failures.
  The primary checkout passed timeout validation but stopped because source changes require commit and synchronization.
  The Governor check passed.
  Production operations remain pending until the source changes reach `origin/master`.
