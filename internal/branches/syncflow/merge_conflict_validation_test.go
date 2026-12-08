package syncflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateAssembledMergeFileIssueIdentifiers(t *testing.T) {
	const (
		issuesPath          = ".mprlab/ISSUES.md"
		archivePath         = ".mprlab/ARCHIVE.md"
		deploymentRecord    = "- [x] [B087] (P0) Keep the deployment manifest on the canonical schema-v4 contract.\n"
		siteRecord          = "- [x] [B087] (P0) Use the current production site identifier.\n"
		localRecord         = "- [ ] [B190] (P1) Local request.\n"
		incomingRecord      = "- [ ] [B190] (P1) Incoming request.\n"
		independentRecord   = "- [ ] [B191] (P1) Independent request.\n"
		duplicateIdentifier = "duplicate issue identifier B190"
	)
	for _, testCase := range []struct {
		name, path, ours, theirs, merged, expectedError string
	}{
		{
			name:   "duplicate present in both sources",
			path:   issuesPath,
			ours:   deploymentRecord + siteRecord + localRecord,
			theirs: deploymentRecord + siteRecord + independentRecord,
			merged: deploymentRecord + siteRecord + localRecord + independentRecord,
		},
		{
			name:   "duplicate present only in incoming source",
			path:   issuesPath,
			ours:   deploymentRecord + localRecord,
			theirs: deploymentRecord + siteRecord,
			merged: deploymentRecord + siteRecord + localRecord,
		},
		{
			name:          "merge introduces a duplicate",
			path:          issuesPath,
			ours:          localRecord,
			theirs:        incomingRecord,
			merged:        localRecord + incomingRecord,
			expectedError: "validate assembled merge file " + issuesPath + ": " + duplicateIdentifier,
		},
		{
			name:          "merge adds an occurrence to a source duplicate",
			path:          archivePath,
			ours:          localRecord + incomingRecord,
			theirs:        localRecord,
			merged:        localRecord + incomingRecord + localRecord,
			expectedError: "validate assembled merge file " + archivePath + ": " + duplicateIdentifier,
		},
		{
			name:   "unique identifiers",
			path:   issuesPath,
			ours:   localRecord,
			theirs: independentRecord,
			merged: localRecord + independentRecord,
		},
		{
			name:   "other markdown files keep duplicate headers",
			path:   "docs/notes.md",
			ours:   localRecord,
			theirs: incomingRecord,
			merged: localRecord + incomingRecord,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			conflictFile := mergeConflictFile{
				Path:          testCase.path,
				Ours:          testCase.ours,
				OursPresent:   true,
				Theirs:        testCase.theirs,
				TheirsPresent: true,
			}
			validationErr := validateAssembledMergeFile(conflictFile, testCase.merged)
			if testCase.expectedError == "" {
				require.NoError(t, validationErr)
				return
			}
			require.EqualError(t, validationErr, testCase.expectedError)
		})
	}
}
