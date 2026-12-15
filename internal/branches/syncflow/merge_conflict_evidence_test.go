package syncflow

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	evidenceRuleText      = "Full CI runs only inside an authorized deploy.\n"
	evidenceBaseText      = "Changes require final full CI.\n"
	evidenceLocalText     = "Full CI runs inside any authorized delivery command.\n"
	evidenceIncomingText  = "Pull requests run the unit suite.\n"
	evidenceTrailingText  = "Audits use source inspection.\n"
	evidenceApproval      = `{"status":"approved"}`
	evidenceSingleSource  = `{"status":"rejected","reason":"The delivery rule contradicts the deploy rule.","evidence":{"contains":["Full CI runs only inside an authorized deploy.","Full CI runs inside any authorized delivery command."]}}`
	evidenceCombined      = `{"status":"rejected","reason":"The delivery rule contradicts the unit suite rule.","evidence":{"contains":["Full CI runs inside any authorized delivery command.","Pull requests run the unit suite."]}}`
	evidenceCombinedOpen  = `{"status":"unresolved","reason":"The delivery rule contradicts the unit suite rule.","evidence":{"contains":["Full CI runs inside any authorized delivery command.","Pull requests run the unit suite."]}}`
	evidenceMissing       = `{"status":"rejected","reason":"The delivery rule contradicts the deploy rule."}`
	evidenceMissingOpen   = `{"status":"unresolved","reason":"The delivery rule contradicts the deploy rule."}`
	evidenceWiderEditText = "independent changes require a wider edit scope"
)

func TestMergeReviewEvidenceRequiresDefectFromTheCombination(t *testing.T) {
	// The first region merges independent changes. The second region is undecided.
	document := mergeConflictDocument{
		NonConflictingRegions: []string{"start()\n", "middle()\n", "end()\n"},
		ConflictRegions: []mergeConflictRegion{
			{Base: "timeout := base\nserve()\n", BasePresent: true, Ours: "limit := 5\nserve()\nshared()\n", Theirs: "timeout := base\nserve(timeout)\nlimit := 5\nlocal()\n"},
			{Base: "tail()\n", BasePresent: true, Ours: "limit := 5\nkept()\ntail(1)\n", Theirs: "limit := 5\nkept()\ntail(2)\n"},
		},
	}
	source := func(side func(mergeConflictRegion) string) string {
		return document.resolve([]string{side(document.ConflictRegions[0]), side(document.ConflictRegions[1])})
	}
	file := mergeConflictFile{
		Path:   "server.go",
		Base:   source(func(region mergeConflictRegion) string { return region.Base }),
		Ours:   source(func(region mergeConflictRegion) string { return region.Ours }),
		Theirs: source(func(region mergeConflictRegion) string { return region.Theirs }),
	}
	related := []mergeRelatedFile{{Path: "schema.go", Versions: []mergeRelatedVersion{
		{Source: mergeRelatedBaseSource, Content: "func obsolete(value int)\n"},
		{Source: mergeSideTheirs, Content: "func local(value int)\n"},
		{Source: mergeRelatedIndexSource, Content: "func merged(value int)\n"},
	}}}
	result := newMergeReviewedResult(file, document, nil, "limit := 5\nserve(timeout)\nlimit := 5\nshared()\nlocal()\n", related)
	for _, scenario := range []struct {
		name     string
		evidence *mergeReviewEvidence
		expected string
	}{
		{name: "texts from both sources", evidence: &mergeReviewEvidence{Contains: []string{"shared()", "local()"}}},
		{name: "use without its removed declaration", evidence: &mergeReviewEvidence{Contains: []string{"serve(timeout)"}, Lacks: []string{"timeout := base"}}},
		{name: "declaration removed from another file", evidence: &mergeReviewEvidence{Contains: []string{"local()"}, Lacks: []string{"func helper"}}},
		{name: "insertion duplicated by the merge", evidence: &mergeReviewEvidence{Contains: []string{"limit := 5"}}},
		{name: "text moved by the merge", evidence: &mergeReviewEvidence{Contains: []string{"limit := 5", "serve(timeout)"}}},
		{name: "related text of the merged index", evidence: &mergeReviewEvidence{Contains: []string{"local()", "func merged(value int)"}}},
		{name: "texts from THEIRS", evidence: &mergeReviewEvidence{Contains: []string{"local()", "serve(timeout)"}}, expected: "theirs already contains"},
		{name: "text and absence from OURS", evidence: &mergeReviewEvidence{Contains: []string{"shared()"}, Lacks: []string{"timeout := base"}}, expected: "ours already contains"},
		{name: "related text from THEIRS", evidence: &mergeReviewEvidence{Contains: []string{"local()", "func local(value int)"}}, expected: "theirs already contains"},
		{name: "fixed text of every source", evidence: &mergeReviewEvidence{Contains: []string{"start()", "end()"}}, expected: "ours already contains"},
		{name: "missing evidence", expected: "requires evidence"},
		{name: "empty evidence", evidence: &mergeReviewEvidence{}, expected: "requires evidence"},
		{name: "empty text", evidence: &mergeReviewEvidence{Contains: []string{""}}, expected: "empty text"},
		{name: "text outside the result", evidence: &mergeReviewEvidence{Contains: []string{"invented()"}}, expected: `"invented()" does not occur`},
		{name: "related text outside the result", evidence: &mergeReviewEvidence{Contains: []string{"func obsolete(value int)"}}, expected: "does not occur"},
		{name: "text of an undecided region", evidence: &mergeReviewEvidence{Contains: []string{"tail(1)"}}, expected: "does not occur"},
		{name: "removed text that remains", evidence: &mergeReviewEvidence{Lacks: []string{"shared()"}}, expected: `"shared()" still occurs`},
		{name: "text that each source keeps in an undecided region", evidence: &mergeReviewEvidence{Contains: []string{"shared()", "local()"}, Lacks: []string{"kept()"}}, expected: `"kept()" still occurs`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			err := scenario.evidence.verify(result)
			if scenario.expected == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, scenario.expected)
		})
	}
}

func TestDecisionBlockReviewRejectsEvidence(t *testing.T) {
	combine := `{"status":"resolved","decisions":[{"id":"conflict-1","action":"combine","content":"combined\n","reason":"combine sources"}]}`
	client := &strictSyncChatClient{responses: []string{combine, evidenceCombined, evidenceApproval}}
	service := mergeConflictResolutionService{repositoryPath: t.TempDir(), changeDater: undatedMergeChanges{}}
	document := mergeConflictDocument{NonConflictingRegions: []string{"", ""}, ConflictRegions: []mergeConflictRegion{{Base: "base\n", BasePresent: true, Ours: "ours\n", Theirs: "theirs\n"}}}
	resolved, err := service.resolvePlannedConflictRegion(context.Background(), client, mergeConflictResolutionOptions{}, mergeConflictFile{Path: "file.txt", Base: "base\n", Ours: "ours\n", Theirs: "theirs\n"}, document, nil, time.Second)
	require.NoError(t, err)
	require.Equal(t, "combined\n", resolved)
	require.Len(t, client.requests, 3)
	require.Contains(t, client.requests[2].Messages[1].Content, "evidence applies only to a review of independent changes")
	require.NotContains(t, client.requests[1].Messages[0].Content, `"evidence"`)
}

func TestIndependentChangeReviewRejectsOnlyMergeCreatedDefects(t *testing.T) {
	region := mergeConflictRegion{Base: evidenceBaseText, BasePresent: true, Ours: evidenceBaseText + evidenceIncomingText, Theirs: evidenceLocalText}
	file := mergeConflictFile{
		Path:   "POLICY.md",
		Base:   evidenceBaseText + evidenceTrailingText,
		Ours:   evidenceRuleText + region.Ours + evidenceTrailingText,
		Theirs: evidenceRuleText + region.Theirs + evidenceTrailingText,
	}
	document := mergeConflictDocument{NonConflictingRegions: []string{evidenceRuleText, evidenceTrailingText}, ConflictRegions: []mergeConflictRegion{region}}
	for _, scenario := range []struct {
		name      string
		responses []string
		failure   string
	}{
		{name: "approval after a defect of one source", responses: []string{evidenceSingleSource, evidenceApproval}},
		{name: "approval after missing evidence", responses: []string{evidenceMissing, evidenceMissingOpen, evidenceApproval}},
		{name: "defect of one source never approves", responses: []string{evidenceSingleSource, evidenceSingleSource, evidenceSingleSource, evidenceSingleSource}, failure: "still requires semantic review"},
		{name: "defect of the combination", responses: []string{evidenceCombined}, failure: evidenceWiderEditText},
		{name: "unresolved combination", responses: []string{evidenceCombinedOpen}, failure: evidenceWiderEditText},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			client := &strictSyncChatClient{responses: scenario.responses}
			service := mergeConflictResolutionService{repositoryPath: t.TempDir(), changeDater: undatedMergeChanges{}}
			resolved, err := service.resolvePlannedConflictRegion(context.Background(), client, mergeConflictResolutionOptions{}, file, document, nil, time.Second)
			require.Len(t, client.requests, len(scenario.responses))
			require.Contains(t, client.requests[0].Messages[0].Content, `"evidence"`)
			if scenario.failure != "" {
				require.ErrorContains(t, err, scenario.failure)
				return
			}
			require.NoError(t, err)
			require.Equal(t, evidenceLocalText+evidenceIncomingText, resolved)
			require.Contains(t, client.requests[1].Messages[1].Content, `"feedback"`)
		})
	}
}
