package files

import (
	"fmt"
	"io"
	"os"

	"github.com/pkg/sftp"

	"tunnel/text"
)

// computer is one of the two computers. Files go from one to the other in the same way in both directions.
type computer interface {
	noFolder(name string) error // says that there is no folder with this name
	Stat(name string) (os.FileInfo, error)
	ReadDir(folder string) ([]os.FileInfo, error)
	MkdirAll(folder string) error
	Open(name string) (io.ReadCloser, error)
	Create(name string) (io.WriteCloser, error)
	Chmod(name string, mode os.FileMode) error
	Rename(old, new string) error // replaces a file that already has the new name
	Remove(name string) error
}

// here is this computer.
type here struct{}

func (here) noFolder(name string) error                 { return fmt.Errorf(text.NoFolderHere, name) }
func (here) Stat(name string) (os.FileInfo, error)      { return os.Stat(name) }
func (here) MkdirAll(folder string) error               { return os.MkdirAll(folder, 0o755) }
func (here) Open(name string) (io.ReadCloser, error)    { return os.Open(name) }
func (here) Create(name string) (io.WriteCloser, error) { return os.Create(name) }
func (here) Chmod(name string, mode os.FileMode) error  { return os.Chmod(name, mode) }
func (here) Rename(old, new string) error               { return os.Rename(old, new) }
func (here) Remove(name string) error                   { return os.Remove(name) }
func (here) ReadDir(folder string) ([]os.FileInfo, error) {
	f, err := os.Open(folder)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdir(-1)
}

// there is the home server. The SFTP client already has most of the functions.
type there struct{ *sftp.Client }

func (there) noFolder(name string) error                   { return fmt.Errorf(text.NoFolderThere, name) }
func (t there) Open(name string) (io.ReadCloser, error)    { return t.Client.Open(name) }
func (t there) Create(name string) (io.WriteCloser, error) { return t.Client.Create(name) }
func (t there) Rename(old, new string) error               { return t.PosixRename(old, new) }
