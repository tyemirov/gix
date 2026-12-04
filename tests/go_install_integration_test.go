package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"
)

const (
	goInstallModulePath            = "github.com/tyemirov/gix"
	goInstallVersion               = "v1.2.0"
	installedWebBrowserEnvironment = "GIX_TEST_BROWSER"
)

func TestGoInstallLatestReportsInstalledVersion(testInstance *testing.T) {
	repositoryRoot := releaseRepositoryRoot(testInstance)
	moduleSource := copyTrackedModuleSource(testInstance, repositoryRoot)
	proxyRoot := testInstance.TempDir()
	writeGoModuleProxyVersion(testInstance, proxyRoot, moduleSource, goInstallVersion)
	writeReleaseFixtureFile(
		testInstance,
		filepath.Join(proxyRoot, "github.com", "tyemirov", "gix", "@v", "list"),
		"v1.1.26\n"+goInstallVersion+"\n",
	)

	installRoot := testInstance.TempDir()
	moduleCache := filepath.Join(installRoot, "modcache")
	testInstance.Cleanup(func() {
		walkError := filepath.Walk(moduleCache, func(path string, fileInformation os.FileInfo, walkError error) error {
			if walkError != nil {
				return walkError
			}
			permissions := fileInformation.Mode().Perm() | 0o600
			if fileInformation.IsDir() {
				permissions |= 0o100
			}
			return os.Chmod(path, permissions)
		})
		require.NoError(testInstance, walkError)
	})
	executionContext, cancelFunction := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancelFunction()
	installCommand := exec.CommandContext(executionContext, "go", "install", goInstallModulePath+"@latest")
	installCommand.Env = append(os.Environ(),
		"GOBIN="+filepath.Join(installRoot, "bin"),
		"GOMODCACHE="+moduleCache,
		"GONOSUMDB="+goInstallModulePath,
		"GOPROXY=file://"+proxyRoot+",https://proxy.golang.org,direct",
	)
	installOutput, installError := installCommand.CombinedOutput()
	require.NoError(testInstance, installError, string(installOutput))

	installedBinary := filepath.Join(installRoot, "bin", "gix")
	configurationPath := writeCanonicalIntegrationConfiguration(testInstance)
	versionCommand := exec.CommandContext(
		executionContext,
		installedBinary,
		"--config",
		configurationPath,
		"version",
	)
	versionOutput, versionError := versionCommand.CombinedOutput()
	require.NoError(testInstance, versionError, string(versionOutput))
	require.Equal(testInstance, "gix version: "+goInstallVersion+"\n", string(versionOutput))

	testInstance.Run("web workspace", func(testInstance *testing.T) {
		verifyInstalledWebWorkspace(testInstance, installedBinary, configurationPath)
	})
}

func verifyInstalledWebWorkspace(testInstance *testing.T, installedBinary, configurationPath string) {
	testInstance.Helper()
	launchRoot := filepath.Join(testInstance.TempDir(), "workspace")
	const repositoryName = "installed-repository"
	createGitRepository(testInstance, gitRepositoryOptions{Path: filepath.Join(launchRoot, repositoryName)})
	listenPort := reserveFreeLoopbackPort(testInstance)
	baseURL := fmt.Sprintf("http://%s:%d", webIntegrationListenHostConstant, listenPort)
	command := exec.Command(installedBinary, "--config", configurationPath, "web", fmt.Sprintf(webIntegrationPortArgumentTemplateConstant, listenPort), "--roots", launchRoot)
	command.Dir = testInstance.TempDir()
	command.Env = buildCommandEnvironment(integrationCommandOptions{})
	startLongRunningCommand(testInstance, command)
	defer stopLongRunningCommand(testInstance, command)

	waitForWebServerReady(testInstance, baseURL+webIntegrationIndexAssetPathConstant)
	assertWebRuntimeAssets(testInstance, baseURL)
	testInstance.Run("repository tree in Chrome", func(testInstance *testing.T) {
		browserPath := os.Getenv(installedWebBrowserEnvironment)
		if browserPath == "" {
			testInstance.Skip("Set GIX_TEST_BROWSER to run the installed workspace in Chrome.")
		}
		allocatorOptions := append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.ExecPath(browserPath),
			chromedp.NoSandbox,
			chromedp.Flag("disable-dev-shm-usage", true),
			chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1"),
		)
		allocatorContext, cancelAllocator := chromedp.NewExecAllocator(testInstance.Context(), allocatorOptions...)
		defer cancelAllocator()
		browserContext, cancelBrowser := chromedp.NewContext(allocatorContext)
		defer cancelBrowser()
		startupContext, cancelStartup := context.WithTimeout(browserContext, 30*time.Second)
		defer cancelStartup()
		require.NoError(testInstance, chromedp.Run(startupContext,
			chromedp.Navigate(baseURL),
			chromedp.PollFunction(`(repositoryName) =>
				document.querySelector("#repo-count")?.textContent.trim() === "1"
				&& Array.from(document.querySelectorAll("#repo-tree .wb-title"))
					.some(title => title.textContent.trim() === repositoryName && title.getClientRects().length > 0)`, nil,
				chromedp.WithPollingArgs(repositoryName), chromedp.WithPollingTimeout(webIntegrationStartupTimeoutConstant)),
		))
	})
}

func copyTrackedModuleSource(testInstance *testing.T, repositoryRoot string) string {
	testInstance.Helper()
	moduleSource := testInstance.TempDir()
	listCommand := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	listCommand.Dir = repositoryRoot
	listOutput, listError := listCommand.Output()
	require.NoError(testInstance, listError)
	for _, relativePath := range strings.Split(strings.TrimSuffix(string(listOutput), "\x00"), "\x00") {
		sourcePath := filepath.Join(repositoryRoot, relativePath)
		fileInformation, statError := os.Stat(sourcePath)
		if os.IsNotExist(statError) {
			continue
		}
		require.NoError(testInstance, statError)
		if !fileInformation.Mode().IsRegular() {
			continue
		}
		contents, readError := os.ReadFile(sourcePath)
		require.NoError(testInstance, readError)
		destinationPath := filepath.Join(moduleSource, relativePath)
		require.NoError(testInstance, os.MkdirAll(filepath.Dir(destinationPath), 0o755))
		require.NoError(testInstance, os.WriteFile(destinationPath, contents, fileInformation.Mode().Perm()))
	}
	return moduleSource
}

func writeGoModuleProxyVersion(testInstance *testing.T, proxyRoot string, moduleSource string, version string) {
	testInstance.Helper()
	versionRoot := filepath.Join(proxyRoot, "github.com", "tyemirov", "gix", "@v")
	require.NoError(testInstance, os.MkdirAll(versionRoot, 0o755))
	moduleData, moduleReadError := os.ReadFile(filepath.Join(moduleSource, "go.mod"))
	require.NoError(testInstance, moduleReadError)
	require.NoError(testInstance, os.WriteFile(filepath.Join(versionRoot, version+".mod"), moduleData, 0o644))
	information, informationError := json.Marshal(map[string]string{
		"Version": version,
		"Time":    "2026-08-09T18:30:00Z",
	})
	require.NoError(testInstance, informationError)
	require.NoError(testInstance, os.WriteFile(filepath.Join(versionRoot, version+".info"), append(information, '\n'), 0o644))
	archive, archiveError := os.Create(filepath.Join(versionRoot, version+".zip"))
	require.NoError(testInstance, archiveError)
	require.NoError(testInstance, modzip.CreateFromDir(archive, module.Version{Path: goInstallModulePath, Version: version}, moduleSource))
	require.NoError(testInstance, archive.Close())
}
