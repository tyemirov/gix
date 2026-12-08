package syncflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
)

// Edit times order contradicting conflict changes: the later edit decides a
// property both sides set differently. A committed line carries the author
// time of the commit that introduced it. Uncommitted work carries the file
// modification time that strict sync captured before it touched the worktree.
// A change without an exactly established time stays undated.

const (
	gitBlameSubcommand          = "blame"
	gitBlamePorcelainFlag       = "--porcelain"
	gitBlameContentsFlag        = "--contents"
	gitStandardInputPath        = "-"
	gitStandardInputFlag        = "--stdin"
	gitLsTreeSubcommand         = "ls-tree"
	gitCatFileBlobType          = "blob"
	gitMergeBaseSubcommand      = "merge-base"
	gitMergeBaseAllFlag         = "--all"
	gitHashObjectSubcommand     = "hash-object"
	gitHashObjectStdinPaths     = "--stdin-paths"
	gitLogSubcommand            = "log"
	gitNoWalkUnsortedFlag       = "--no-walk=unsorted"
	gitCommitFactsFormat        = "--format=%H%x09%P%x09%at"
	gitForEachRefObjectsFormat  = "--format=%(objectname) %(objecttype) %(*objectname) %(*objecttype)"
	gitForEachRefObjectFormat   = "--format=%(objectname)"
	gitWorktreeListAction       = "list"
	gitWorktreeHeadPrefix       = "HEAD "
	gitBlameBoundaryLine        = "boundary"
	gitRevListMaxOneFlag        = "--max-count=1"
	gitRemoteReferencesPrefix   = "refs/remotes"
	gitWorktreeListSubcommand   = "worktree"
	gitStatusPorcelainZFlag     = "--porcelain=v1"
	gitStatusUntrackedAllFlag   = "--untracked-files=all"
	gitCommitObjectType         = "commit"
	gitParentSuffix             = "^1"
	mergeEditTimeFormat         = time.RFC3339
	mergeEditStageMismatch      = "the conflict stage differs from %s:%s"
	mergeEditPathAbsent         = "the path is absent at %s"
	mergeEditPathNotBlob        = "the path is not a file at %s"
	mergeEditStatusEntryError   = "status entry %q has no path"
	mergeEditCommitFactsMissing = "git log returned no facts for commit %s"
	mergeEditUnavailableMessage = "edit times unavailable for %s %s: %s"
	mergeEditUnregisteredError  = "commit %s on %s was created during sync but is not registered as uncommitted work"
	mergeEditEvidenceMissing    = "merge conflict resolution requires strict-sync edit evidence"
	mergeEditCaptureTemplate    = "capture edit times in %s: %w"
	mergeEditRestoreTemplate    = "restore modification time of %s: %w"
	mergeEditRegisterTemplate   = "register uncommitted work commits in %s: %w"
	mergeEditDateTemplate       = "date %s changes of %s: %w"
)

var gitObjectIdentifierPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// mergeEditEvidence records the edit-time sources of one strict sync.
type mergeEditEvidence struct {
	startCommits []string
	workCommits  map[string]string
	worktrees    []mergeEditWorktree
}

// mergeEditWorktree holds the dirty files captured in one worktree.
type mergeEditWorktree struct {
	Path  string
	Files map[string]mergeEditFile
}

// mergeEditFile is a dirty regular file captured before strict sync rewrote it.
type mergeEditFile struct {
	ModTime      time.Time
	WorktreeBlob string
	IndexBlob    string
}

type mergeChangeDater interface {
	dateChanges(ctx context.Context, file mergeConflictFile, document mergeConflictDocument, regionIndex int, plan *mergeDecisionPlan) error
}

func newMergeEditEvidence(ctx context.Context, executor shared.GitExecutor, repositoryPath string) (*mergeEditEvidence, error) {
	references, err := gitOutput(ctx, executor, repositoryPath, nil, gitForEachRefSubcommandConstant, gitForEachRefObjectsFormat)
	if err != nil {
		return nil, fmt.Errorf(mergeEditCaptureTemplate, repositoryPath, err)
	}
	seen := map[string]bool{}
	evidence := &mergeEditEvidence{workCommits: map[string]string{}}
	add := func(commit string) {
		if commit != "" && !seen[commit] {
			seen[commit] = true
			evidence.startCommits = append(evidence.startCommits, commit)
		}
	}
	for _, line := range strings.Split(references, "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 2 && fields[1] == gitCommitObjectType:
			add(fields[0])
		case len(fields) == 4 && fields[3] == gitCommitObjectType:
			add(fields[2])
		}
	}
	worktrees, err := gitOutput(ctx, executor, repositoryPath, nil, gitWorktreeListSubcommand, gitWorktreeListAction, gitPorcelainFlagConstant)
	if err != nil {
		return nil, fmt.Errorf(mergeEditCaptureTemplate, repositoryPath, err)
	}
	for _, line := range strings.Split(worktrees, "\n") {
		if head, found := strings.CutPrefix(line, gitWorktreeHeadPrefix); found {
			add(strings.TrimSpace(head))
		}
	}
	return evidence, nil
}

func (evidence *mergeEditEvidence) worktreeFiles(worktreePath string) (map[string]mergeEditFile, bool) {
	for _, worktree := range evidence.worktrees {
		if sameFilesystemPath(worktree.Path, worktreePath) {
			return worktree.Files, true
		}
	}
	return nil, false
}

// captureWorktree records every dirty regular file of a worktree. Only the
// first capture of a worktree counts: later states are sync output.
func (evidence *mergeEditEvidence) captureWorktree(ctx context.Context, executor shared.GitExecutor, worktreePath string) error {
	if _, captured := evidence.worktreeFiles(worktreePath); captured {
		return nil
	}
	status, err := gitOutput(ctx, executor, worktreePath, nil, gitStatusSubcommand, gitStatusPorcelainZFlag, gitNullOutputFlagConstant, gitStatusUntrackedAllFlag)
	if err != nil {
		return fmt.Errorf(mergeEditCaptureTemplate, worktreePath, err)
	}
	var paths []string
	entries := nullSeparatedEntries(status)
	for index := 0; index < len(entries); index++ {
		entry := entries[index]
		if len(entry) < 4 {
			return fmt.Errorf(mergeEditCaptureTemplate, worktreePath, fmt.Errorf(mergeEditStatusEntryError, entry))
		}
		if entry[0] == 'R' || entry[0] == 'C' {
			index++
		}
		paths = append(paths, entry[3:])
	}
	files, err := regularWorktreeFiles(ctx, executor, worktreePath, paths)
	if err != nil {
		return fmt.Errorf(mergeEditCaptureTemplate, worktreePath, err)
	}
	index, err := gitOutput(ctx, executor, worktreePath, nil, gitLsFilesSubcommandConstant, gitLsFilesStageFlagConstant, gitNullOutputFlagConstant)
	if err != nil {
		return fmt.Errorf(mergeEditCaptureTemplate, worktreePath, err)
	}
	for _, entry := range nullSeparatedEntries(index) {
		metadata, path, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(metadata)
		record, captured := files[path]
		if !captured || fields[2] != "0" {
			continue
		}
		record.IndexBlob = fields[1]
		files[path] = record
	}
	evidence.worktrees = append(evidence.worktrees, mergeEditWorktree{Path: worktreePath, Files: files})
	return nil
}

// regularWorktreeFiles returns the modification time and Git blob of each
// listed path that is a regular file. A listed path that no longer exists has
// no record.
func regularWorktreeFiles(ctx context.Context, executor shared.GitExecutor, worktreePath string, paths []string) (map[string]mergeEditFile, error) {
	files := map[string]mergeEditFile{}
	var hashed []string
	var input strings.Builder
	for _, path := range paths {
		info, err := os.Lstat(filepath.Join(worktreePath, path))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files[path] = mergeEditFile{ModTime: info.ModTime()}
		hashed = append(hashed, path)
		input.WriteString(gitStandardInputPathLine(path))
	}
	if len(hashed) == 0 {
		return files, nil
	}
	output, err := gitOutput(ctx, executor, worktreePath, []byte(input.String()), gitHashObjectSubcommand, gitHashObjectStdinPaths)
	if err != nil {
		return nil, err
	}
	blobs := strings.Fields(output)
	if len(blobs) != len(hashed) {
		return nil, fmt.Errorf("hash-object returned %d blobs for %d files", len(blobs), len(hashed))
	}
	for index, path := range hashed {
		record := files[path]
		record.WorktreeBlob = blobs[index]
		files[path] = record
	}
	return files, nil
}

// gitStandardInputPathLine writes one path for a Git command that reads paths
// line by line. Git removes C-style quotes from a line that starts with a
// double quote, so a path that starts with a double quote or contains a control
// character passes in that quoted form.
func gitStandardInputPathLine(path string) string {
	if !strings.HasPrefix(path, `"`) && !strings.ContainsFunc(path, func(character rune) bool { return character < 0x20 || character == 0x7f }) {
		return path + "\n"
	}
	var quoted strings.Builder
	quoted.WriteByte('"')
	for index := 0; index < len(path); index++ {
		character := path[index]
		switch {
		case character == '"' || character == '\\':
			quoted.WriteByte('\\')
			quoted.WriteByte(character)
		case character < 0x20 || character == 0x7f:
			fmt.Fprintf(&quoted, "\\%03o", character)
		default:
			quoted.WriteByte(character)
		}
	}
	quoted.WriteString("\"\n")
	return quoted.String()
}

// nullSeparatedEntries splits NUL-terminated Git output into its entries.
func nullSeparatedEntries(output string) []string {
	if output == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
}

// restoreWorktreeTimes returns captured modification times to files whose
// content strict sync left unchanged.
func (evidence *mergeEditEvidence) restoreWorktreeTimes(ctx context.Context, executor shared.GitExecutor, worktreePath string) error {
	captured, _ := evidence.worktreeFiles(worktreePath)
	if len(captured) == 0 {
		return nil
	}
	paths := make([]string, 0, len(captured))
	for path := range captured {
		paths = append(paths, path)
	}
	current, err := regularWorktreeFiles(ctx, executor, worktreePath, paths)
	if err != nil {
		return fmt.Errorf(mergeEditCaptureTemplate, worktreePath, err)
	}
	for path, record := range current {
		original := captured[path]
		if record.WorktreeBlob != original.WorktreeBlob || record.ModTime.Equal(original.ModTime) {
			continue
		}
		absolutePath := filepath.Join(worktreePath, path)
		if err := os.Chtimes(absolutePath, time.Time{}, original.ModTime); err != nil {
			return fmt.Errorf(mergeEditRestoreTemplate, absolutePath, err)
		}
	}
	return nil
}

// registerWorkCommits records the commits gix created from a worktree's
// uncommitted work: every commit reachable from tip and not from exclusions.
func (evidence *mergeEditEvidence) registerWorkCommits(ctx context.Context, executor shared.GitExecutor, worktreePath string, tip string, exclusions ...string) error {
	arguments := []string{gitRevListSubcommand, tip}
	for _, exclusion := range exclusions {
		arguments = append(arguments, "^"+exclusion)
	}
	output, err := gitOutput(ctx, executor, worktreePath, nil, arguments...)
	if err != nil {
		return fmt.Errorf(mergeEditRegisterTemplate, worktreePath, err)
	}
	for _, commit := range strings.Fields(output) {
		evidence.workCommits[commit] = worktreePath
	}
	return nil
}

func (service mergeConflictResolutionService) newChangeDater(ctx context.Context, options mergeConflictResolutionOptions, incomingParentCommit string) (mergeChangeDater, error) {
	if service.editEvidence == nil {
		return nil, errors.New(mergeEditEvidenceMissing)
	}
	oursTip, err := gitOutput(ctx, service.executor, service.repositoryPath, nil, gitRevParseSubcommandConstant, gitVerifyFlagConstant, gitHeadReferenceConstant+gitCommitPeelSuffixConstant)
	if err != nil {
		return nil, fmt.Errorf("resolve merge target commit: %w", err)
	}
	var bases string
	if options.Completion == mergeConflictCompletionPreserveIndex {
		bases, err = gitOutput(ctx, service.executor, service.repositoryPath, nil, gitRevParseSubcommandConstant, gitVerifyFlagConstant, incomingParentCommit+gitParentSuffix)
	} else {
		bases, err = gitOutput(ctx, service.executor, service.repositoryPath, nil, gitMergeBaseSubcommand, gitMergeBaseAllFlag, strings.TrimSpace(oursTip), incomingParentCommit)
	}
	if err != nil {
		return nil, fmt.Errorf("resolve merge base of %s: %w", incomingParentCommit, err)
	}
	return &gitMergeChangeDater{
		service:     service,
		tips:        map[string]string{mergeSideOurs: strings.TrimSpace(oursTip), mergeSideTheirs: incomingParentCommit},
		bases:       strings.Fields(bases),
		newCommits:  map[string]map[string]bool{},
		commitFacts: map[string]mergeCommitFacts{},
		sides:       map[string]*mergeSideEditTimes{},
	}, nil
}

type gitMergeChangeDater struct {
	service     mergeConflictResolutionService
	tips        map[string]string
	bases       []string
	newCommits  map[string]map[string]bool
	commitFacts map[string]mergeCommitFacts
	sides       map[string]*mergeSideEditTimes
}

type mergeCommitFacts struct {
	Parents  int
	Authored time.Time
}

// mergeSideEditTimes holds the edit times of one side of a conflicted file:
// one time for all changes, or one time per line of the side projection.
type mergeSideEditTimes struct {
	uniform *time.Time
	lines   []*time.Time
}

func (dater *gitMergeChangeDater) dateChanges(ctx context.Context, file mergeConflictFile, document mergeConflictDocument, regionIndex int, plan *mergeDecisionPlan) error {
	editedAt := map[string]string{}
	for _, side := range []string{mergeSideOurs, mergeSideTheirs} {
		times, err := dater.sideTimes(ctx, file, document, side)
		if err != nil {
			return fmt.Errorf(mergeEditDateTemplate, side, file.Path, err)
		}
		chunkStart := mergeSideChunkStart(document, regionIndex, side)
		for index := range plan.Changes {
			change := &plan.Changes[index]
			if change.Side != side {
				continue
			}
			change.EditedAt = times.changeTime(chunkStart, *change)
			editedAt[change.ID] = change.EditedAt
		}
	}
	for blockIndex := range plan.Blocks {
		for changeIndex := range plan.Blocks[blockIndex].Changes {
			change := &plan.Blocks[blockIndex].Changes[changeIndex]
			change.EditedAt = editedAt[change.ID]
		}
	}
	return nil
}

// changeTime dates a change only when every one of its lines has the same
// time. A change with lines from edits at different times has no single edit
// time: its earlier lines could otherwise win a property against a later edit
// of the other side.
func (times *mergeSideEditTimes) changeTime(chunkStart int, change mergeChange) string {
	if times == nil {
		return ""
	}
	if times.uniform != nil {
		return times.uniform.UTC().Format(mergeEditTimeFormat)
	}
	count := len(mergeConflictLines(change.After))
	if count == 0 {
		return ""
	}
	first := chunkStart + change.SideLine
	if first+count > len(times.lines) || times.lines[first] == nil {
		return ""
	}
	for line := first + 1; line < first+count; line++ {
		if times.lines[line] == nil || !times.lines[line].Equal(*times.lines[first]) {
			return ""
		}
	}
	return times.lines[first].UTC().Format(mergeEditTimeFormat)
}

func mergeSideChunk(region mergeConflictRegion, side string) string {
	if side == mergeSideOurs {
		return region.Ours
	}
	return region.Theirs
}

// mergeSideProjection is the conflicted file with every conflict region
// replaced by one side's chunk. Its lines align with that side's history.
func mergeSideProjection(document mergeConflictDocument, side string) string {
	var projection strings.Builder
	for index, region := range document.ConflictRegions {
		projection.WriteString(document.NonConflictingRegions[index])
		projection.WriteString(mergeSideChunk(region, side))
	}
	projection.WriteString(document.NonConflictingRegions[len(document.ConflictRegions)])
	return projection.String()
}

func mergeSideChunkStart(document mergeConflictDocument, regionIndex int, side string) int {
	start := 0
	for index := 0; index < regionIndex; index++ {
		start += len(mergeConflictLines(document.NonConflictingRegions[index])) + len(mergeConflictLines(mergeSideChunk(document.ConflictRegions[index], side)))
	}
	return start + len(mergeConflictLines(document.NonConflictingRegions[regionIndex]))
}

func (dater *gitMergeChangeDater) sideTimes(ctx context.Context, file mergeConflictFile, document mergeConflictDocument, side string) (*mergeSideEditTimes, error) {
	key := file.Path + "\x00" + side
	if times, computed := dater.sides[key]; computed {
		return times, nil
	}
	times, reason, err := dater.computeSideTimes(ctx, file, document, side)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		dater.service.report(shared.EventLevelInfo, shared.EventCodeAIMergeResolution, fmt.Sprintf(mergeEditUnavailableMessage, file.Path, side, reason), map[string]string{"path": file.Path, "side": side, "reason": reason})
	}
	dater.sides[key] = times
	return times, nil
}

func (dater *gitMergeChangeDater) computeSideTimes(ctx context.Context, file mergeConflictFile, document mergeConflictDocument, side string) (*mergeSideEditTimes, string, error) {
	tip := dater.tips[side]
	stage := file.Ours
	if side == mergeSideTheirs {
		stage = file.Theirs
	}
	blob, reason, err := dater.blobAt(ctx, tip, file.Path)
	if err != nil || reason != "" {
		return nil, reason, err
	}
	content, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, nil, gitCatFileSubcommand, gitCatFileBlobType, blob)
	if err != nil {
		return nil, "", err
	}
	if content != stage {
		return nil, fmt.Sprintf(mergeEditStageMismatch, tip, file.Path), nil
	}

	contained, err := dater.basesContainPath(ctx, tip, file.Path)
	if err != nil {
		return nil, "", err
	}
	if contained {
		arguments := []string{gitRevListSubcommand, tip}
		for _, base := range dater.bases {
			arguments = append(arguments, "^"+base)
		}
		arguments = append(arguments, gitPathspecSeparatorConstant, file.Path)
		sideCommits, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, nil, arguments...)
		if err != nil {
			return nil, "", err
		}
		if uniform, err := dater.uniformTime(ctx, file.Path, tip, strings.Fields(sideCommits)); err != nil || uniform != nil {
			return &mergeSideEditTimes{uniform: uniform}, "", err
		}
	}

	lines, err := dater.blameProjection(ctx, file.Path, tip, mergeSideProjection(document, side))
	if err != nil {
		return nil, "", err
	}
	return &mergeSideEditTimes{lines: lines}, "", nil
}

// basesContainPath reports whether every base is an ancestor of tip and holds
// path as a file. Only then do the commits that changed path between the bases
// and tip account for every change of the side. A stash base outside the target
// history or a renamed path breaks that account.
func (dater *gitMergeChangeDater) basesContainPath(ctx context.Context, tip string, path string) (bool, error) {
	for _, base := range dater.bases {
		outside, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, nil, gitRevListSubcommand, gitRevListMaxOneFlag, base, "^"+tip)
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(outside) != "" {
			return false, nil
		}
		_, reason, err := dater.blobAt(ctx, base, path)
		if err != nil || reason != "" {
			return false, err
		}
	}
	return true, nil
}

func (dater *gitMergeChangeDater) blobAt(ctx context.Context, commit string, path string) (string, string, error) {
	output, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, nil, gitLsTreeSubcommand, gitNullOutputFlagConstant, commit, gitPathspecSeparatorConstant, path)
	if err != nil {
		return "", "", err
	}
	entry, _, _ := strings.Cut(output, "\x00")
	metadata, entryPath, found := strings.Cut(entry, "\t")
	fields := strings.Fields(metadata)
	if !found || entryPath != path {
		return "", fmt.Sprintf(mergeEditPathAbsent, commit), nil
	}
	if len(fields) != 3 || fields[1] != gitCatFileBlobType {
		return "", fmt.Sprintf(mergeEditPathNotBlob, commit), nil
	}
	return fields[2], "", nil
}

// uniformTime applies when every commit that changed the path on this side
// gives one time: then every change of the side, including a deletion, has it.
// An undated commit, such as a merge resolution, prevents a uniform time.
func (dater *gitMergeChangeDater) uniformTime(ctx context.Context, path string, tip string, commits []string) (*time.Time, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	if err := dater.loadCommitFacts(ctx, commits); err != nil {
		return nil, err
	}
	var uniform *time.Time
	for _, commit := range commits {
		edited, err := dater.lineTime(ctx, path, tip, commit)
		if err != nil || edited == nil {
			return nil, err
		}
		if uniform != nil && !uniform.Equal(*edited) {
			return nil, nil
		}
		uniform = edited
	}
	return uniform, nil
}

func (dater *gitMergeChangeDater) blameProjection(ctx context.Context, path string, tip string, projection string) ([]*time.Time, error) {
	arguments := []string{gitBlameSubcommand, gitBlamePorcelainFlag, gitBlameContentsFlag, gitStandardInputPath, tip}
	for _, base := range dater.bases {
		arguments = append(arguments, "^"+base)
	}
	arguments = append(arguments, gitPathspecSeparatorConstant, path)
	output, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, []byte(projection), arguments...)
	if err != nil {
		return nil, err
	}
	lineCommits := make([]string, len(mergeConflictLines(projection)))
	boundaries := map[string]bool{}
	current := ""
	var commits []string
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "\t") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && gitObjectIdentifierPattern.MatchString(fields[0]) {
			current = fields[0]
			final, convertErr := strconv.Atoi(fields[2])
			if convertErr != nil || final < 1 || final > len(lineCommits) {
				return nil, fmt.Errorf("blame returned line %q outside the %d-line projection", fields[2], len(lineCommits))
			}
			lineCommits[final-1] = current
			continue
		}
		if line == gitBlameBoundaryLine {
			boundaries[current] = true
		}
	}
	for _, commit := range lineCommits {
		if commit != "" && !uncommittedLineCommit(commit) && !boundaries[commit] {
			commits = append(commits, commit)
		}
	}
	if err := dater.loadCommitFacts(ctx, commits); err != nil {
		return nil, err
	}
	lines := make([]*time.Time, len(lineCommits))
	for index, commit := range lineCommits {
		if commit == "" || uncommittedLineCommit(commit) || boundaries[commit] {
			continue
		}
		edited, err := dater.lineTime(ctx, path, tip, commit)
		if err != nil {
			return nil, err
		}
		lines[index] = edited
	}
	return lines, nil
}

// uncommittedLineCommit reports the all-zero object identifier that blame
// gives a line of the supplied contents that no commit holds.
func uncommittedLineCommit(commit string) bool {
	return strings.Trim(commit, "0") == ""
}

// lineTime dates content that commit introduced at path. Commits gix created
// from uncommitted work carry the captured file time, including stash commits
// with several parents. Other merge commits hold resolution output, so their
// content has no edit time.
func (dater *gitMergeChangeDater) lineTime(ctx context.Context, path string, tip string, commit string) (*time.Time, error) {
	facts := dater.commitFacts[commit]
	if worktree, registered := dater.service.editEvidence.workCommits[commit]; registered {
		files, _ := dater.service.editEvidence.worktreeFiles(worktree)
		record, captured := files[path]
		if !captured {
			return nil, nil
		}
		blob, reason, err := dater.blobAt(ctx, commit, path)
		if err != nil || reason != "" {
			return nil, err
		}
		if blob != record.WorktreeBlob && blob != record.IndexBlob {
			return nil, nil
		}
		edited := record.ModTime
		return &edited, nil
	}
	if facts.Parents > 1 {
		return nil, nil
	}
	created, err := dater.commitsCreatedDuringSync(ctx, tip)
	if err != nil {
		return nil, err
	}
	if created[commit] {
		return nil, fmt.Errorf(mergeEditUnregisteredError, commit, tip)
	}
	authored := facts.Authored
	return &authored, nil
}

// commitsCreatedDuringSync lists commits of tip that no reference held when
// strict sync started and no remote-tracking reference holds now.
func (dater *gitMergeChangeDater) commitsCreatedDuringSync(ctx context.Context, tip string) (map[string]bool, error) {
	if created, computed := dater.newCommits[tip]; computed {
		return created, nil
	}
	remotes, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, nil, gitForEachRefSubcommandConstant, gitForEachRefObjectFormat, gitRemoteReferencesPrefix)
	if err != nil {
		return nil, err
	}
	var input bytes.Buffer
	input.WriteString(tip + "\n")
	for _, commit := range append(append([]string(nil), dater.service.editEvidence.startCommits...), strings.Fields(remotes)...) {
		input.WriteString("^" + commit + "\n")
	}
	output, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, input.Bytes(), gitRevListSubcommand, gitStandardInputFlag)
	if err != nil {
		return nil, err
	}
	created := map[string]bool{}
	for _, commit := range strings.Fields(output) {
		created[commit] = true
	}
	dater.newCommits[tip] = created
	return created, nil
}

func (dater *gitMergeChangeDater) loadCommitFacts(ctx context.Context, commits []string) error {
	var missing []string
	requested := map[string]bool{}
	for _, commit := range commits {
		if _, loaded := dater.commitFacts[commit]; !loaded && !requested[commit] {
			requested[commit] = true
			missing = append(missing, commit)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	output, err := gitOutput(ctx, dater.service.executor, dater.service.repositoryPath, []byte(strings.Join(missing, "\n")+"\n"), gitLogSubcommand, gitNoWalkUnsortedFlag, gitCommitFactsFormat, gitStandardInputFlag)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return fmt.Errorf("commit facts line %q has %d fields", line, len(fields))
		}
		seconds, convertErr := strconv.ParseInt(fields[2], 10, 64)
		if convertErr != nil {
			return fmt.Errorf("commit %s author time %q: %w", fields[0], fields[2], convertErr)
		}
		dater.commitFacts[fields[0]] = mergeCommitFacts{Parents: len(strings.Fields(fields[1])), Authored: time.Unix(seconds, 0).UTC()}
	}
	for _, commit := range missing {
		if _, loaded := dater.commitFacts[commit]; !loaded {
			return fmt.Errorf(mergeEditCommitFactsMissing, commit)
		}
	}
	return nil
}

func gitOutput(ctx context.Context, executor shared.GitExecutor, workingDirectory string, input []byte, arguments ...string) (string, error) {
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:            arguments,
		WorkingDirectory:     workingDirectory,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
		StandardInput:        input,
	})
	if err != nil {
		return "", err
	}
	return result.StandardOutput, nil
}
