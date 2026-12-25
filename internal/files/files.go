// Package files copies files and folders between this computer and the home server, over SFTP.
//
// A file is first written under a temporary name (".NAME.part") and gets its real name when it is complete. So if
// the connection breaks, a file that was there before is still the old one, and never half of each.
package files

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/pkg/sftp"
	"golang.org/x/text/unicode/norm"
)

// Copier copies files and folders. Use it for one upload or one download.
type Copier struct {
	Home    *sftp.Client
	Out     io.Writer                 // gets a line for each file
	Live    bool                      // Out is a terminal, so the line can move while the file is on its way
	Replace func(names []string) bool // asks if these may be replaced

	ctx      context.Context
	from, to computer
	failed   int
}

// Upload sends files and folders to a folder of the home server.
func (c *Copier) Upload(ctx context.Context, names []string, folder string) error {
	if full, err := c.Home.RealPath(folder); err == nil {
		folder = full
	}
	return c.copyAll(ctx, here{}, there{c.Home}, names, folder)
}

// Download gets files and folders from the home server. A name can have a * in it, like photos/*.jpg.
func (c *Copier) Download(ctx context.Context, names []string, folder string) error {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	var found []string
	for _, name := range names {
		matches, _ := c.Home.Glob(name)
		if len(matches) == 0 {
			matches = []string{name} // there is no such file, and copyAll says so
		}
		found = append(found, matches...)
	}
	return c.copyAll(ctx, there{c.Home}, here{}, found, folder)
}

func (c *Copier) copyAll(ctx context.Context, from, to computer, names []string, folder string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		c.Home.Wait()
		cancel(errors.New("the connection broke. Only the files above are complete"))
	}()
	c.ctx, c.from, c.to = ctx, from, to

	if info, err := c.to.Stat(folder); err != nil || !info.IsDir() {
		return fmt.Errorf("there is no folder %s on %s", folder, c.to)
	}
	var targets, old []string // where the names go, and the ones that are already there
	for _, name := range names {
		base := path.Base(name)
		if base == "." || base == ".." || base == "/" {
			return fmt.Errorf("%s is not the name of a file or a folder", name)
		}
		target := inFolder(folder, base)
		if slices.Contains(targets, target) {
			return fmt.Errorf("more than one of them has the name %s", base)
		}
		targets = append(targets, target)
		if _, err := c.to.Stat(target); err == nil {
			old = append(old, target)
		}
	}
	keep := len(old) > 0 && !c.Replace(old)
	for i, name := range names {
		if keep && slices.Contains(old, targets[i]) {
			continue
		}
		if info, err := c.from.Stat(name); err != nil {
			c.fail(name, err)
		} else {
			c.copy(name, targets[i], info)
		}
	}
	if c.ctx.Err() != nil {
		return context.Cause(c.ctx)
	}
	if c.failed > 0 {
		return fmt.Errorf("%d could not be copied", c.failed)
	}
	return nil
}

// copy copies a file, or a folder with everything in it. If something goes wrong, it says so and goes on.
func (c *Copier) copy(from, to string, info os.FileInfo) {
	var err error
	if info.Mode()&os.ModeSymlink != 0 { // a link in a folder. Copy the file that it points to
		if info, err = c.from.Stat(from); err == nil && info.IsDir() {
			err = errors.New("left out, because it is a link to a folder")
		}
	}
	switch {
	case c.ctx.Err() != nil:
		return
	case err != nil:
	case info.IsDir():
		err = c.copyFolder(from, to)
	case info.Mode().IsRegular():
		err = c.copyFile(from, to, info)
	default:
		err = errors.New("left out, because it is not a file")
	}
	if err != nil {
		c.fail(from, err)
	}
}

func (c *Copier) copyFolder(from, to string) error {
	entries, err := c.from.ReadDir(from)
	if err != nil {
		return err
	}
	if err := c.to.MkdirAll(to); err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b os.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		c.copy(path.Join(from, entry.Name()), inFolder(to, entry.Name()), entry)
	}
	return nil
}

func (c *Copier) copyFile(from, to string, info os.FileInfo) error {
	in, err := c.from.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	part := path.Join(path.Dir(to), "."+path.Base(to)+".part")
	out, err := c.to.Create(part)
	if err != nil {
		return err
	}
	p := &progress{Copier: c, name: to, size: info.Size()}
	c.to.Chmod(part, info.Mode().Perm()) // some disks cannot do this, for example a USB stick
	err = cmp.Or(p.copy(out, in), out.Close())
	if err == nil {
		err = c.to.Rename(part, to)
	}
	if err != nil {
		c.to.Remove(part)
		return err
	}
	p.finish()
	return nil
}

// fail says what went wrong with a file. But when everything has to stop, copyAll says why, once.
func (c *Copier) fail(name string, err error) {
	if _, broken := c.Home.Getwd(); broken != nil {
		<-c.ctx.Done()
	}
	if c.ctx.Err() != nil {
		return
	}
	var system *os.PathError
	if errors.As(err, &system) {
		err = system.Err // without the name, which is already in the line
	}
	c.failed++
	fmt.Fprintf(c.Out, "%s: %v\n", name, err)
}

// inFolder gives the path of name in folder. macOS can write a Korean letter as separate parts, but on Linux that
// is a different name from the one that people type. So a copy always gets the name with whole letters (NFC).
func inFolder(folder, name string) string {
	return path.Join(folder, norm.NFC.String(name))
}
