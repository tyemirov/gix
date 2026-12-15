package syncflow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateAssembledMergeFileRejectsOnlySyntaxErrorsFromTheMerge(t *testing.T) {
	for _, format := range []struct{ path, valid, invalid string }{
		{path: "tsconfig.json", valid: "{\"strict\": true}\n", invalid: "{\n  // Keep strict checks.\n  \"strict\": true\n}\n"},
		{path: "templates/service.yaml", valid: "name: service\n", invalid: "{{- if .Values.enabled }}\nname: service\n{{- end }}\n"},
		{path: "server.go", valid: "package server\n", invalid: "package server\n\nfunc serve( {\n"},
	} {
		for _, scenario := range []struct {
			name, ours, theirs, merged string
			oursAbsent, rejected       bool
		}{
			{name: "valid result", ours: format.valid, theirs: format.valid, merged: format.valid},
			{name: "error from the merge", ours: format.valid, theirs: format.valid, merged: format.invalid, rejected: true},
			{name: "error in both sources", ours: format.invalid, theirs: format.invalid, merged: format.invalid},
			{name: "error in OURS", ours: format.invalid, theirs: format.valid, merged: format.invalid},
			{name: "error in THEIRS", ours: format.valid, theirs: format.invalid, merged: format.invalid},
			{name: "absent source", oursAbsent: true, ours: mergeConflictResolutionAbsentStage, theirs: format.valid, merged: format.invalid, rejected: true},
		} {
			t.Run(strings.Join([]string{format.path, scenario.name}, " "), func(t *testing.T) {
				err := validateAssembledMergeFile(mergeConflictFile{
					Path:          format.path,
					Ours:          scenario.ours,
					OursPresent:   !scenario.oursAbsent,
					Theirs:        scenario.theirs,
					TheirsPresent: true,
				}, scenario.merged)
				if scenario.rejected {
					require.ErrorContains(t, err, "validate assembled merge file "+format.path)
					return
				}
				require.NoError(t, err)
			})
		}
	}
}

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
