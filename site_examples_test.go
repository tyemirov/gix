package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublicSiteFleetWorkflowUsesMaintainedExample(t *testing.T) {
	page, err := os.ReadFile("index.html")
	require.NoError(t, err)
	commands := regexp.MustCompile("gix workflow (configs/[^[:space:]<]+[.]yaml)").FindAllStringSubmatch(string(page), -1)
	require.NotEmpty(t, commands, "show a maintained workflow example")
	for _, command := range commands {
		require.FileExists(t, filepath.Join("..", filepath.FromSlash(command[1])))
	}
}
