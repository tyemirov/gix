package tests

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	unresponsiveProxyCredential = "integration-proxy-credential"
	unresponsiveProxyNotice     = "LLM connection llm_proxy did not respond. Gix now tries openai first."
)

func newUnresponsiveProxyServer(testInstance *testing.T) (*httptest.Server, *atomic.Int32) {
	testInstance.Helper()
	requestCount := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		requestCount.Add(1)
		_, _ = io.Copy(io.Discard, request.Body)
		<-request.Context().Done()
	}))
	testInstance.Cleanup(server.Close)
	return server, requestCount
}

func writeUnresponsiveProxyConfiguration(testInstance *testing.T, proxyURL string, openAIURL string) string {
	testInstance.Helper()
	configurationPath := filepath.Join(testInstance.TempDir(), "config.yml")
	configurationContent := fmt.Sprintf(`common:
  log_level: error
  log_format: console
  require_clean: false
github:
  credential: test-github-key
llm:
  openai:
    priority: 2
    model: mock-model
    base_url: %q
    credential: test-key
  llm_proxy:
    priority: 1
    provider: meta
    base_url: %q
    credential: %s
  max_completion_tokens: 64
  timeout_seconds: 2
operations:
  - command: ["sync"]
    with:
      remote: origin
  - command: ["message", "commit"]
    with:
      diff_source: staged
`, openAIURL, proxyURL, unresponsiveProxyCredential)
	require.NoError(testInstance, os.WriteFile(configurationPath, []byte(configurationContent), 0o600))
	return configurationPath
}

func TestSyncWaitsOnceForUnresponsiveLLMConnection(testInstance *testing.T) {
	testInstance.Parallel()

	repositoryRoot := integrationRepositoryRoot(testInstance)
	branchName := "bugfix/unresponsive-connection"
	workspacePath := syncHomeWorkspace(testInstance)
	repositoryPath := filepath.Join(workspacePath, "project")
	createSyncGitHubBackedRepository(testInstance, filepath.Join(workspacePath, "remote.git"), repositoryPath)
	require.NoError(testInstance, os.WriteFile(filepath.Join(repositoryPath, "README.md"), []byte("initial\n"), 0o644))
	runGit(testInstance, repositoryPath, "add", "README.md")
	runGit(testInstance, repositoryPath, "commit", "-m", "initial commit")
	runGit(testInstance, repositoryPath, "push", "-u", "origin", "master")
	runGit(testInstance, repositoryPath, "switch", "-c", branchName)
	for _, directoryName := range []string{"client", "server"} {
		require.NoError(testInstance, os.MkdirAll(filepath.Join(repositoryPath, directoryName), 0o755))
		require.NoError(testInstance, os.WriteFile(filepath.Join(repositoryPath, directoryName, "change.txt"), []byte(directoryName+"\n"), 0o644))
	}

	proxyServer, proxyRequestCount := newUnresponsiveProxyServer(testInstance)
	var openAIRequestCount atomic.Int32
	openAIServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		openAIRequestCount.Add(1)
		_, _ = io.WriteString(responseWriter, `{"choices":[{"message":{"role":"assistant","content":"fix: commit with the direct connection"}}]}`)
	}))
	testInstance.Cleanup(openAIServer.Close)

	// The omitted pull request body adds a request from a separate client in the same run.
	output, runError := runIntegrationCommandWithInput(
		testInstance,
		repositoryRoot,
		integrationCommandOptions{
			PathVariable: buildSyncMergedBranchExecutablePath(testInstance),
			EnvironmentOverrides: map[string]string{
				syncMergedBranchGitHubLogVariable: filepath.Join(testInstance.TempDir(), "gh.log"),
				syncMergedBranchNameVariable:      branchName,
				syncMergedBranchMergedVariable:    "false",
			},
		},
		syncMergedBranchIntegrationTimeout,
		"",
		[]string{"run", ".", "--config", writeUnresponsiveProxyConfiguration(testInstance, proxyServer.URL, openAIServer.URL), "sync", "--roots", repositoryPath},
	)

	require.NoError(testInstance, runError, output)
	require.Contains(testInstance, output, fmt.Sprintf("SYNCED: %s (%s)", repositoryPath, branchName))
	require.Equal(testInstance, "2", strings.TrimSpace(runGit(testInstance, repositoryPath, "rev-list", "--count", "origin/master.."+branchName)))
	require.Equal(testInstance, int32(3), openAIRequestCount.Load())
	require.Equal(testInstance, int32(1), proxyRequestCount.Load())
	require.Equal(testInstance, 1, strings.Count(output, unresponsiveProxyNotice), output)
}

func TestMessageCommitOmitsProxyCredentialFromTransportFailure(testInstance *testing.T) {
	testInstance.Parallel()

	repositoryPath := createGitRepository(testInstance, gitRepositoryOptions{DirectoryName: "credential-fixture", InitialBranch: "main"})
	require.NoError(testInstance, os.WriteFile(filepath.Join(repositoryPath, "README.md"), []byte("credential\n"), 0o644))
	runGit(testInstance, repositoryPath, "add", "README.md")
	proxyServer, _ := newUnresponsiveProxyServer(testInstance)
	openAIServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		responseWriter.WriteHeader(http.StatusTooManyRequests)
	}))
	testInstance.Cleanup(openAIServer.Close)

	output, runError := runIntegrationCommandWithInput(
		testInstance,
		integrationRepositoryRoot(testInstance),
		integrationCommandOptions{},
		syncMergedBranchIntegrationTimeout,
		"",
		[]string{"run", ".", "--config", writeUnresponsiveProxyConfiguration(testInstance, proxyServer.URL, openAIServer.URL), "message", "commit", "--roots", repositoryPath},
	)

	require.Error(testInstance, runError)
	require.Contains(testInstance, output, "llm_proxy: send llm proxy request: llm_proxy_client_http_failure: post request")
	require.Contains(testInstance, output, "openai: llm chat failed after 3 attempts: llm http error 429")
	require.NotContains(testInstance, output, unresponsiveProxyCredential)
}

func TestMessageCommitKeepsConnectionNoticeOutOfStandardOutput(testInstance *testing.T) {
	testInstance.Parallel()

	repositoryPath := createGitRepository(testInstance, gitRepositoryOptions{DirectoryName: "notice-fixture", InitialBranch: "main"})
	require.NoError(testInstance, os.WriteFile(filepath.Join(repositoryPath, "README.md"), []byte("notice\n"), 0o644))
	runGit(testInstance, repositoryPath, "add", "README.md")
	proxyServer, _ := newUnresponsiveProxyServer(testInstance)
	openAIServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(responseWriter, `{"choices":[{"message":{"role":"assistant","content":"docs: add notice"}}]}`)
	}))
	testInstance.Cleanup(openAIServer.Close)
	command := exec.CommandContext(
		testInstance.Context(),
		buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance)),
		"--config", writeUnresponsiveProxyConfiguration(testInstance, proxyServer.URL, openAIServer.URL),
		"message", "commit", "--roots", repositoryPath,
	)
	command.Env = buildCommandEnvironment(integrationCommandOptions{})
	var standardOutput, standardError bytes.Buffer
	command.Stdout, command.Stderr = &standardOutput, &standardError

	require.NoError(testInstance, command.Run(), standardError.String())

	require.Equal(testInstance, "docs: add notice\n", standardOutput.String())
	require.Contains(testInstance, standardError.String(), unresponsiveProxyNotice)
}
