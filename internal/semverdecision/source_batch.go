package semverdecision

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
)

const (
	oldSource            = "old"
	newSource            = "new"
	gitBlobType          = "blob"
	sourceTreeFormat     = "--format=%(objectname) %(objecttype) %(objectsize)%x09%(path)"
	sourceBatchPathLimit = 32
	sourceBatchPathBytes = 32 << 10
	sourceBatchBlobBytes = 8 << 20
)

type sourceBlob struct {
	objectID   string
	objectType string
	size       int
}

// readCommittedSources visits snapshots in request order, holding only one
// batch of blob contents at a time.
func (generator Generator) readCommittedSources(ctx context.Context, options Options, requests []ContextRequest, visit func(ContextRequest, string, bool) error) error {
	for len(requests) > 0 {
		count := sourcePathBatchLength(requests)
		blobs, err := generator.resolveSourceBatch(ctx, options, requests[:count])
		if err != nil {
			return err
		}
		for len(blobs) > 0 {
			if blobs[0].objectID != "" && blobs[0].objectType != gitBlobType {
				return fmt.Errorf("context path %q is not a committed blob", requests[0].Path)
			}
			batchSize := sourceBlobBatchLength(blobs)
			contents, err := generator.readSourceBlobBatch(ctx, options.RepositoryPath, blobs[:batchSize])
			if err != nil {
				return err
			}
			for index, blob := range blobs[:batchSize] {
				request := requests[index]
				content, present := contents[blob.objectID]
				if strings.ContainsRune(content, '\x00') {
					return fmt.Errorf("context path %q contains unsupported binary source; public impact remains unresolved", request.Path)
				}
				if err := visit(request, content, present); err != nil {
					return err
				}
			}
			requests = requests[batchSize:]
			blobs = blobs[batchSize:]
		}
	}
	return nil
}

func sourcePathBatchLength(requests []ContextRequest) int {
	count := min(len(requests), sourceBatchPathLimit)
	var used int
	for index, request := range requests[:count] {
		if index > 0 && len(request.Path)+1 > sourceBatchPathBytes-used {
			return index
		}
		used += len(request.Path) + 1
	}
	return count
}

func sourceBlobBatchLength(blobs []sourceBlob) int {
	var used int
	for index, blob := range blobs {
		if index > 0 && (blob.size > sourceBatchBlobBytes-used || (blob.objectID != "" && blob.objectType != gitBlobType)) {
			return index
		}
		used += blob.size
	}
	return len(blobs)
}

func (generator Generator) resolveSourceBatch(ctx context.Context, options Options, requests []ContextRequest) ([]sourceBlob, error) {
	blobs := make([]sourceBlob, len(requests))
	for _, revision := range []struct{ source, reference string }{{oldSource, options.SinceReference}, {newSource, options.SourceReference}} {
		arguments := []string{"-c", "core.quotePath=true", "ls-tree", "-tz", sourceTreeFormat, revision.reference, "--"}
		byPath := make(map[string]sourceBlob)
		for _, request := range requests {
			if request.Source == revision.source {
				if _, duplicate := byPath[request.Path]; !duplicate {
					byPath[request.Path] = sourceBlob{}
					arguments = append(arguments, request.Path)
				}
			}
		}
		if len(byPath) == 0 {
			continue
		}
		result, err := generator.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments: arguments, WorkingDirectory: options.RepositoryPath,
			EnvironmentVariables: map[string]string{"GIT_LITERAL_PATHSPECS": "1"},
		})
		if err != nil {
			return nil, fmt.Errorf("locate committed sources at %s: %w", revision.reference, err)
		}
		if err := parseSourceTree(result.StandardOutput, byPath); err != nil {
			return nil, fmt.Errorf("locate committed sources at %s: %w", revision.reference, err)
		}
		for index, request := range requests {
			if request.Source == revision.source {
				blobs[index] = byPath[request.Path]
			}
		}
	}
	return blobs, nil
}

func parseSourceTree(output string, byPath map[string]sourceBlob) error {
	for output != "" {
		record, rest, terminated := strings.Cut(output, "\x00")
		output = rest
		header, filename, separated := strings.Cut(record, "\t")
		fields := strings.Fields(header)
		if !terminated || !separated || len(fields) != 3 {
			return fmt.Errorf("unexpected tree record for %q", filename)
		}
		// Git's custom %(path) format uses C-style quoting even with -z.
		if strings.HasPrefix(filename, `"`) {
			decoded, err := strconv.Unquote(filename)
			if err != nil {
				return fmt.Errorf("decode committed path %s: %w", filename, err)
			}
			filename = decoded
		}
		previous, requested := byPath[filename]
		// -t includes ancestor trees so a requested tree remains visible even
		// when a separate request in the batch traverses into it.
		if !requested && fields[1] == "tree" {
			continue
		}
		if !requested || previous.objectID != "" {
			return fmt.Errorf("unexpected tree record for %q", filename)
		}
		objectID := fields[0]
		if _, err := hex.DecodeString(objectID); err != nil || (len(objectID) != 40 && len(objectID) != 64) {
			return fmt.Errorf("invalid Git object ID for %q", filename)
		}
		blob := sourceBlob{objectID: objectID, objectType: fields[1]}
		if blob.objectType == gitBlobType {
			size, err := strconv.Atoi(fields[2])
			if err != nil || size < 0 {
				return fmt.Errorf("invalid Git blob size for %q", filename)
			}
			blob.size = size
		}
		byPath[filename] = blob
	}
	return nil
}

func (generator Generator) readSourceBlobBatch(ctx context.Context, repositoryPath string, blobs []sourceBlob) (map[string]string, error) {
	var input strings.Builder
	var ordered []sourceBlob
	contents := make(map[string]string)
	for _, blob := range blobs {
		if blob.objectID != "" {
			if _, duplicate := contents[blob.objectID]; !duplicate {
				contents[blob.objectID] = ""
				ordered = append(ordered, blob)
				input.WriteString(blob.objectID)
				input.WriteByte('\n')
			}
		}
	}
	if len(ordered) == 0 {
		return contents, nil
	}
	result, err := generator.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"cat-file", "--batch", "--buffer"}, WorkingDirectory: repositoryPath,
		StandardInput: []byte(input.String()),
	})
	if err != nil {
		return nil, fmt.Errorf("read committed blobs: %w", err)
	}
	output := result.StandardOutput
	for _, blob := range ordered {
		header, body, found := strings.Cut(output, "\n")
		want := fmt.Sprintf("%s %s %d", blob.objectID, gitBlobType, blob.size)
		if !found || header != want || len(body) <= blob.size || body[blob.size] != '\n' {
			return nil, fmt.Errorf("read committed blob %s: unexpected Git batch response", blob.objectID)
		}
		contents[blob.objectID] = body[:blob.size]
		output = body[blob.size+1:]
	}
	if output != "" {
		return nil, fmt.Errorf("read committed blobs: extra Git batch output")
	}
	return contents, nil
}
