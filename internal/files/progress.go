package files

import (
	"fmt"
	"io"
	"strings"
	"time"
)

const clearLine = "\r\x1b[K"

// progress is the line that shows how far a file is.
type progress struct {
	*Copier
	name         string
	size, done   int64
	start, shown time.Time
}

// copy copies the file. SFTP sends many pieces at a time, but only when io.Copy sees the file on the home server.
// So for an upload the bytes are counted where they are read, and for a download where they are written.
func (p *progress) copy(out io.Writer, in io.Reader) error {
	p.start = time.Now()
	p.shown = p.start
	if p.from == (here{}) {
		in = source{in, p}
	} else {
		out = io.MultiWriter(out, p)
	}
	_, err := io.Copy(out, in)
	if err == nil && p.done < p.size {
		err = io.ErrUnexpectedEOF
	}
	if p.Live {
		fmt.Fprint(p.Out, clearLine)
	}
	return err
}

// source is the file that an upload reads.
type source struct {
	io.Reader
	p *progress
}

// Size is for the SFTP client. Without it, it sends only one piece at a time.
func (s source) Size() int64 { return s.p.size }

func (s source) Read(b []byte) (int, error) {
	if err := s.p.ctx.Err(); err != nil {
		return 0, err // without data, because the SFTP client does not look at an error that comes with data
	}
	n, err := s.Reader.Read(b)
	s.p.count(n)
	return n, err
}

// Write gets what a download writes. An error from here ends the copy.
func (p *progress) Write(b []byte) (int, error) {
	p.count(len(b))
	return len(b), p.ctx.Err()
}

func (p *progress) count(n int) {
	p.done += int64(n)
	if p.Live && time.Since(p.shown) > 200*time.Millisecond {
		p.shown = time.Now()
		name := p.name
		if len(name) > 40 { // the line has to fit in the window
			name = "..." + strings.ToValidUTF8(name[len(name)-40:], "")
		}
		left := time.Since(p.start).Seconds() * float64(p.size-p.done) / float64(p.done)
		fmt.Fprint(p.Out, clearLine+p.line(name, left))
	}
}

// finish shows the line of a file that is complete.
func (p *progress) finish() {
	fmt.Fprintln(p.Out, p.line(p.name, time.Since(p.start).Seconds()))
}

func (p *progress) line(name string, seconds float64) string {
	percent := int64(100)
	if p.size > 0 {
		percent = min(100, 100*p.done/p.size)
	}
	speed := float64(p.done) / time.Since(p.start).Seconds()
	return fmt.Sprintf("%3d%%  %6s  %6s/s  %02d:%02d  %s", percent, amount(float64(p.done)), amount(speed),
		int(seconds)/60, int(seconds)%60, name)
}

// amount writes a number of bytes like scp does: 1.5MB.
func amount(bytes float64) string {
	unit := "B"
	for _, next := range []string{"KB", "MB", "GB"} {
		if bytes < 999.5 {
			break
		}
		bytes, unit = bytes/1024, next
	}
	return fmt.Sprintf("%.3g%s", bytes, unit)
}
