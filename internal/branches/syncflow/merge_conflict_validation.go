package syncflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// mergeFileSyntaxError applies the parser that the file extension selects.
func mergeFileSyntaxError(path string, content string) error {
	var validationErr error
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		_, validationErr = parser.ParseFile(token.NewFileSet(), path, content, parser.AllErrors)
	case ".json":
		if !json.Valid([]byte(content)) {
			validationErr = errors.New("invalid JSON document")
		}
	case ".yaml", ".yml":
		decoder := yaml.NewDecoder(strings.NewReader(content))
		for {
			var document yaml.Node
			err := decoder.Decode(&document)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				validationErr = err
				break
			}
		}
	}
	return validationErr
}

// Validate the assembled file at the model-output boundary, before staging.
// Syntax validation does not establish that the merged behavior is correct.
func validateAssembledMergeFile(conflictFile mergeConflictFile, content string) error {
	path := conflictFile.Path
	// Reject only a syntax error that the merge introduced. A source that already
	// fails the parser, such as JSON with comments, keeps that state.
	if validationErr := mergeFileSyntaxError(path, content); validationErr != nil &&
		(!conflictFile.OursPresent || mergeFileSyntaxError(path, conflictFile.Ours) == nil) &&
		(!conflictFile.TheirsPresent || mergeFileSyntaxError(path, conflictFile.Theirs) == nil) {
		return fmt.Errorf("validate assembled merge file %s: %w", path, validationErr)
	}
	if filepath.Base(path) == "ISSUES.md" || filepath.Base(path) == "ARCHIVE.md" {
		// Reject only duplicates that the merge introduced. A tracker that
		// already repeats an identifier in a merge source keeps that state.
		oursCounts := mergeConflictIssueIdentifierCounts(conflictFile.Ours)
		theirsCounts := mergeConflictIssueIdentifierCounts(conflictFile.Theirs)
		mergedCounts := map[string]int{}
		for _, line := range mergeConflictLines(content) {
			header := mergeConflictIssueHeader.FindStringSubmatch(line)
			if header == nil {
				continue
			}
			identifier := header[1]
			mergedCounts[identifier]++
			if mergedCounts[identifier] > max(1, oursCounts[identifier], theirsCounts[identifier]) {
				return fmt.Errorf("validate assembled merge file %s: duplicate issue identifier %s", path, identifier)
			}
		}
	}
	return nil
}

func mergeConflictIssueIdentifierCounts(content string) map[string]int {
	counts := map[string]int{}
	for _, line := range mergeConflictLines(content) {
		if header := mergeConflictIssueHeader.FindStringSubmatch(line); header != nil {
			counts[header[1]]++
		}
	}
	return counts
}
