package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// newCopier starts an SFTP server for the folder home, like sshd does on the home server.
func newCopier(t *testing.T, home string, replace bool) (*Copier, *bytes.Buffer, net.Conn) {
	here, there := net.Pipe()
	server, err := sftp.NewServer(there, sftp.WithServerWorkingDirectory(home))
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	client, err := sftp.NewClientPipe(here, here, sftp.UseConcurrentWrites(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); server.Close() })
	out := new(bytes.Buffer)
	return &Copier{Home: client, Out: out, Replace: func([]string) bool { return replace }}, out, here
}

func write(t *testing.T, name, text string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(name), 0o755)
	if err := os.WriteFile(name, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, name, text string) {
	t.Helper()
	if got, err := os.ReadFile(name); err != nil || string(got) != text {
		t.Errorf("%s has %d bytes (%v), want %d", name, len(got), err, len(text))
	}
}

// noParts checks that no temporary file is left.
func noParts(t *testing.T, folder string) {
	t.Helper()
	filepath.WalkDir(folder, func(name string, _ os.DirEntry, _ error) error {
		if strings.HasSuffix(name, ".part") {
			t.Errorf("%s is still there", name)
		}
		return nil
	})
}

func TestFilesAndFoldersBothWays(t *testing.T) {
	mac, home, downloads := t.TempDir(), t.TempDir(), t.TempDir()
	big := strings.Repeat("0123456789", 300_000)
	write(t, mac+"/big", big, 0o644)
	write(t, mac+"/photos/a.jpg", "a", 0o644)
	write(t, mac+"/photos/2026/run.sh", "b", 0o755)
	write(t, mac+"/photos/2026/empty", "", 0o600)
	os.Symlink("a.jpg", mac+"/photos/link.jpg")
	os.Mkdir(home+"/box", 0o755)

	c, out, _ := newCopier(t, home, false)
	if err := c.Upload(context.Background(), []string{mac + "/big", mac + "/photos/"}, "box"); err != nil {
		t.Fatal(err, out)
	}
	c, out, _ = newCopier(t, home, false)
	if err := c.Download(context.Background(), []string{"box/b*", "box/photos"}, downloads); err != nil {
		t.Fatal(err, out)
	}
	for _, folder := range []string{home + "/box", downloads} {
		want(t, folder+"/big", big)
		want(t, folder+"/photos/a.jpg", "a")
		want(t, folder+"/photos/link.jpg", "a")
		want(t, folder+"/photos/2026/run.sh", "b")
		want(t, folder+"/photos/2026/empty", "")
		for name, mode := range map[string]os.FileMode{"run.sh": 0o755, "empty": 0o600} {
			if info, _ := os.Stat(folder + "/photos/2026/" + name); info.Mode() != mode {
				t.Errorf("%s has the mode %v, want %v", name, info.Mode(), mode)
			}
		}
		noParts(t, folder)
	}
	if !strings.Contains(out.String(), "100%") || !strings.Contains(out.String(), downloads+"/photos/2026/run.sh\n") {
		t.Errorf("the list is %q", out)
	}
}

func TestAsksBeforeItReplaces(t *testing.T) {
	for _, replace := range []bool{false, true} {
		mac, home := t.TempDir(), t.TempDir()
		write(t, mac+"/old", "new text", 0o644)
		write(t, mac+"/other", "other", 0o644)
		write(t, home+"/old", "old text", 0o644)
		c, _, _ := newCopier(t, home, replace)
		if err := c.Upload(context.Background(), []string{mac + "/old", mac + "/other"}, "."); err != nil {
			t.Fatal(err)
		}
		want(t, home+"/old", map[bool]string{false: "old text", true: "new text"}[replace])
		want(t, home+"/other", "other")
	}
}

// Whatever ends a copy in the middle, a file that was there before must still be whole.
func TestEndsInTheMiddle(t *testing.T) {
	big := strings.Repeat("0123456789", 3_000_000)
	for _, upload := range []bool{true, false} {
		for _, broken := range []bool{true, false} {
			mac, home := t.TempDir(), t.TempDir()
			from, to := home, mac
			if upload {
				from, to = mac, home
			}
			write(t, from+"/big", big, 0o644)
			write(t, from+"/next", "next", 0o644)
			write(t, to+"/big", "the old one", 0o644)

			c, out, connection := newCopier(t, home, true)
			ctx, cancel := context.WithCancelCause(context.Background())
			why := "stopped by the test"
			go func() {
				for {
					if info, err := os.Stat(to + "/.big.part"); err == nil && info.Size() > 1_000_000 {
						break
					}
					time.Sleep(time.Millisecond)
				}
				if broken {
					connection.Close()
				} else {
					cancel(errors.New(why))
				}
			}()
			var err error
			if upload {
				err = c.Upload(ctx, []string{mac + "/big", mac + "/next"}, ".")
			} else {
				err = c.Download(ctx, []string{"big", "next"}, mac)
			}
			if broken {
				why = "the connection broke. Only the files above are complete"
			}
			if err == nil || err.Error() != why || out.Len() > 0 {
				t.Errorf("upload %v, broken %v: %v and %q, want %s", upload, broken, err, out, why)
			}
			want(t, to+"/big", "the old one")
			if _, err := os.Stat(to + "/next"); err == nil {
				t.Errorf("upload %v, broken %v: it went on with the next file", upload, broken)
			}
			if !upload || !broken { // without a connection, nobody can remove it from the home server
				noParts(t, to)
			}
		}
	}
}

// The SFTP client does not look at an error that comes with data. It would send the whole file before it ends.
func TestUploadStopsAtOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := source{strings.NewReader("text"), &progress{Copier: &Copier{ctx: ctx}}}
	if n, err := s.Read(make([]byte, 4)); n != 0 || err != context.Canceled {
		t.Errorf("after the end it reads %d bytes (%v)", n, err)
	}
}

func TestNames(t *testing.T) {
	mac, home := t.TempDir(), t.TempDir()
	apart, whole := "\u1112\u1161\u11ab\u1100\u1173\u11af", "\ud55c\uae00" // the same Korean word, as macOS and as Linux write it
	write(t, mac+"/"+apart+"/"+apart+".txt", "a", 0o644)
	write(t, mac+"/x/same", "x", 0o644)
	write(t, mac+"/y/same", "y", 0o644)

	c, out, _ := newCopier(t, home, false)
	err := c.Upload(context.Background(), []string{mac + "/missing", mac + "/" + apart}, ".")
	if err == nil || !strings.HasSuffix(strings.Split(out.String(), "\n")[0], "/missing: no such file or directory") {
		t.Errorf("a missing file gives %v and %q", err, out)
	}
	want(t, home+"/"+whole+"/"+whole+".txt", "a")

	for _, names := range [][]string{{mac + "/x/same", mac + "/y/same"}, {"."}, {".."}, {"/"}} {
		c, _, _ := newCopier(t, home, false)
		if err := c.Upload(context.Background(), names, "."); err == nil {
			t.Errorf("%q gives no error", names)
		}
	}
	c, _, _ = newCopier(t, home, false)
	err = c.Upload(context.Background(), []string{mac + "/x/same"}, "nowhere")
	if err == nil || err.Error() != "there is no folder "+home+"/nowhere on the home server" {
		t.Errorf("a missing folder gives %v", err)
	}
}

func TestLiveLine(t *testing.T) {
	out := new(bytes.Buffer)
	p := &progress{Copier: &Copier{Out: out, Live: true, ctx: context.Background()}, size: 2000,
		name: "/home/hyunseop/" + strings.Repeat("\ud55c", 50), start: time.Now().Add(-time.Second)}
	io.WriteString(p, strings.Repeat("x", 1000))
	line := strings.TrimPrefix(out.String(), clearLine)
	if !strings.HasPrefix(line, " 50%  0.977KB  0.97") || !strings.Contains(line, "00:01  ...\ud55c") || len(line) > 80 {
		t.Errorf("the line is %q", line)
	}
}
