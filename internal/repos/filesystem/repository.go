package filesystem

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tyemirov/gix/internal/repos/shared"
)

type repositoryFileSystem struct{ root *os.Root }

// OpenRepository anchors all subsequent operations to the selected repository.
func (OSFileSystem) OpenRepository(path string) (shared.RepositoryFileSystem, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &repositoryFileSystem{root: root}, nil
}

func (system *repositoryFileSystem) Stat(path string) (fs.FileInfo, error) {
	return system.root.Stat(path)
}
func (system *repositoryFileSystem) MkdirAll(path string, permissions fs.FileMode) error {
	return system.root.MkdirAll(path, permissions)
}
func (system *repositoryFileSystem) ReadFile(path string) ([]byte, error) {
	return system.root.ReadFile(path)
}
func (system *repositoryFileSystem) FS() fs.FS    { return system.root.FS() }
func (system *repositoryFileSystem) Close() error { return system.root.Close() }

func (system *repositoryFileSystem) WriteFile(path string, data []byte, permissions fs.FileMode) (resultError error) {
	temporary := filepath.Join(filepath.Dir(path), ".gix-"+rand.Text())
	file, err := system.root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, permissions)
	if err != nil {
		return err
	}
	defer func() {
		if resultError != nil {
			resultError = errors.Join(resultError, system.root.Remove(temporary))
		}
	}()
	_, writeError := file.Write(data)
	if err := errors.Join(writeError, file.Close()); err != nil {
		return err
	}
	return system.root.Rename(temporary, path)
}
