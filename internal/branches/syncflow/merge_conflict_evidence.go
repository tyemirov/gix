package syncflow

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// mergeReviewEvidence describes a defect that a review reports for independent
// changes. Contains holds exact text that takes part in the defect. Lacks holds
// exact text that the merge removed and the result still needs.
type mergeReviewEvidence struct {
	Contains []string `json:"contains,omitempty"`
	Lacks    []string `json:"lacks,omitempty"`
}

// mergeReviewedResult holds the assembled file that a review evaluates. Ours and
// Theirs complete the conflict regions after the reviewed region from one source.
type mergeReviewedResult struct {
	File    mergeConflictFile
	Related []mergeRelatedFile
	Ours    string
	Theirs  string
}

func newMergeReviewedResult(file mergeConflictFile, document mergeConflictDocument, resolvedRegions []string, candidate string, related []mergeRelatedFile) mergeReviewedResult {
	assemble := func(undecided func(mergeConflictRegion) string) string {
		regions := append(append([]string(nil), resolvedRegions...), candidate)
		for _, region := range document.ConflictRegions[len(regions):] {
			regions = append(regions, undecided(region))
		}
		return document.resolve(regions)
	}
	return mergeReviewedResult{
		File:    file,
		Related: related,
		Ours:    assemble(func(region mergeConflictRegion) string { return region.Ours }),
		Theirs:  assemble(func(region mergeConflictRegion) string { return region.Theirs }),
	}
}

// verify accepts only a defect that the combination of both sources creates.
// Evidence that Gix cannot attribute to one source keeps the reported defect.
func (evidence *mergeReviewEvidence) verify(result mergeReviewedResult) error {
	if evidence == nil || len(evidence.Contains)+len(evidence.Lacks) == 0 {
		return errors.New("a rejection of independent changes requires evidence")
	}
	for _, text := range append(append([]string(nil), evidence.Contains...), evidence.Lacks...) {
		if text == "" {
			return errors.New("evidence contains empty text")
		}
	}
	for _, text := range evidence.Contains {
		if !result.contains(text) && !result.relatedContains(text, mergeSideOurs, mergeSideTheirs, mergeRelatedIndexSource) {
			return fmt.Errorf("evidence text %q does not occur in the merged result", text)
		}
	}
	for _, text := range evidence.Lacks {
		if result.contains(text) {
			return fmt.Errorf("evidence text %q still occurs in the merged result", text)
		}
	}
	for _, source := range []struct{ side, content, merged string }{
		{mergeSideOurs, result.File.Ours, result.Ours},
		{mergeSideTheirs, result.File.Theirs, result.Theirs},
	} {
		if evidence.describesSource(result, source.side, source.content, source.merged) {
			return fmt.Errorf("%s already contains the reported defect, so the merge did not create it", source.side)
		}
	}
	return nil
}

// describesSource reports whether one source alone shows the same defect: the
// same texts, at least as often and in the same order, without the lacking text.
func (evidence *mergeReviewEvidence) describesSource(result mergeReviewedResult, side, source, merged string) bool {
	for _, text := range evidence.Lacks {
		known := strings.Contains(result.File.Base, text) || strings.Contains(result.File.Ours, text) || strings.Contains(result.File.Theirs, text)
		if !known || strings.Contains(source, text) {
			return false
		}
	}
	texts := append([]string(nil), evidence.Contains...)
	sort.SliceStable(texts, func(left, right int) bool {
		return strings.Index(merged, texts[left]) < strings.Index(merged, texts[right])
	})
	previous := 0
	for _, text := range texts {
		occurrences := strings.Count(merged, text)
		if occurrences == 0 {
			if !result.relatedContains(text, side) {
				return false
			}
			continue
		}
		position := strings.Index(source, text)
		if strings.Count(source, text) < occurrences || position < previous {
			return false
		}
		previous = position
	}
	return true
}

// contains reports text that occurs with each source of the undecided regions.
func (result mergeReviewedResult) contains(text string) bool {
	return strings.Contains(result.Ours, text) && strings.Contains(result.Theirs, text)
}

func (result mergeReviewedResult) relatedContains(text string, sources ...string) bool {
	for _, file := range result.Related {
		for _, version := range file.Versions {
			for _, source := range sources {
				if version.Source == source && strings.Contains(version.Content, text) {
					return true
				}
			}
		}
	}
	return false
}
