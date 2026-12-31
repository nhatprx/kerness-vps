package project

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"errors"
	"io"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxPart is how much of a file comes at a time. Cloudflare takes at most 100 MB in one request.
const MaxPart = 32 << 20

// waitingParts is in a project, on the same disk as nearly all of its folders.
const waitingParts = "/root/.vps-uploads"

// Part is a piece of a file that somebody puts into a project.
type Part struct {
	Path      string // of the file, in the project
	ID        string // the same for all parts of one upload
	Offset    int64
	Size      int64
	IsLast    bool
	IsReplace bool // whether a file that is there may go
	Content   io.Reader
}

// ErrFileThere asks whether to replace a file.
var ErrFileThere = errors.New("There is a file with this name already")

var validUpload = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

//go:embed put.sh
var putFile string

func (p Part) check() error {
	isText := utf8.ValidString(p.Path) && !strings.ContainsFunc(p.Path, unicode.IsControl)
	switch {
	case !isText, !path.IsAbs(p.Path), len(p.Path) > 1000, path.Clean(p.Path) != p.Path, p.Path == "/", len(path.Base(p.Path)) > 200:
		return InputError("This is not a good name for a file. The folder starts with /, for example /root")
	case !validUpload.MatchString(p.ID), p.Offset < 0, p.Offset > 1<<50, p.Size < 0, p.Size > MaxPart, p.Size == 0 && p.Offset > 0:
		return InputError("The data sent is not valid")
	}
	return nil
}

// Put puts a part of a file into a project. Somebody who may do that has all rights in there, as with a terminal.
func (m *Manager) Put(ctx context.Context, name string, p Part) error {
	if err := p.check(); err != nil {
		return err
	}
	var said tail
	err := m.Run(ctx, name, io.LimitReader(p.Content, p.Size), io.Discard, &said, p.command()...)
	return p.explain(err, said.String())
}

func (p Part) command() []string {
	last, replace := "more", "keep"
	if p.IsLast {
		last = "last"
	}
	if p.IsReplace {
		replace = "replace"
	}
	return []string{"sh", "-c", putFile, "sh", p.Path, p.ID, strconv.FormatInt(p.Offset, 10), strconv.FormatInt(p.Size, 10), last, replace, waitingParts}
}

// explain turns the exit codes of put.sh into sentences.
func (p Part) explain(err error, said string) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	switch exit.ExitCode() {
	case 95:
		return InputError("There is a folder with this name already")
	case 96:
		return ErrFileThere
	case 97:
		return InputError("The parts of the file before this one are gone. Upload it again")
	case 98:
		if !strings.Contains(said, "No space") {
			return InputError("The connection was lost during the upload. Try again")
		}
	}
	return InputError("The instance did not take the file: " + cmp.Or(lastLine(said), err.Error()))
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.ToValidUTF8(lines[len(lines)-1], "")
}

// tail keeps the end of what a program says that is not to be trusted.
type tail struct{ kept []byte }

const maxTail = 300

func (t *tail) Write(p []byte) (int, error) {
	t.kept = bytes.Clone(append(t.kept, p[max(0, len(p)-maxTail):]...))
	t.kept = t.kept[max(0, len(t.kept)-maxTail):]
	return len(p), nil
}

func (t *tail) String() string { return string(t.kept) }
