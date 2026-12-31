package project

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// put runs the real script on this computer, in the place of a project.
func put(t *testing.T, waiting string, p Part) error {
	t.Helper()
	command := p.command()
	command[len(command)-1] = waiting
	cmd := exec.Command(command[0], command[1:]...)
	var said tail
	cmd.Stdin, cmd.Stderr = p.Content, &said
	return p.explain(cmd.Run(), said.String())
}

func TestPut(t *testing.T) {
	const id = "0123456789abcdef"
	dir := t.TempDir()
	waiting := filepath.ToSlash(dir) + "/waiting"
	file := filepath.ToSlash(dir) + "/new folder/it's a $file"
	part := func(offset int64, text string, isLast bool) Part {
		return Part{Path: file, ID: id, Offset: offset, Size: int64(len(text)), IsLast: isLast, Content: strings.NewReader(text)}
	}
	do := func(p Part) {
		t.Helper()
		if err := put(t, waiting, p); err != nil {
			t.Fatal(err)
		}
	}
	is := func(want string) {
		t.Helper()
		raw, _ := os.ReadFile(file)
		left, _ := filepath.Glob(filepath.Join(dir, "waiting", "*"))
		if string(raw) != want || want != "" && len(left) != 0 {
			t.Fatalf("%q and %q, want %q", raw, left, want)
		}
	}
	do(part(0, "", false))
	do(part(0, "one ", false))
	is("") // not half of it
	cut := part(4, "two ", false)
	cut.Content = strings.NewReader("tw")
	if err := put(t, waiting, cut); err == nil || !strings.Contains(err.Error(), "connection was lost") {
		t.Errorf("a part that did not arrive: %v", err)
	}
	do(part(4, "two ", false))
	do(part(4, "two ", false)) // its answer was lost, so it comes again
	do(part(8, "three", true))
	is("one two three")
	do(part(8, "three", true)) // here too
	is("one two three")

	if err := put(t, waiting, part(0, "", false)); !errors.Is(err, ErrFileThere) {
		t.Errorf("a file that is there: %v", err)
	}
	is("one two three")
	do(replacing(part(0, "", false)))
	if raw, _ := os.ReadFile(file); string(raw) != "one two three" {
		t.Errorf("%q, although the new one is not complete", raw)
	}
	do(replacing(part(0, "other", true)))
	is("other")
	do(replacing(part(0, "", false)))
	do(replacing(part(0, "", true)))
	is("")

	if err := put(t, waiting, Part{Path: filepath.ToSlash(dir) + "/new folder", ID: id, IsLast: true, Content: strings.NewReader("")}); err == nil || !strings.Contains(err.Error(), "a folder") {
		t.Errorf("in the place of a folder: %v", err)
	}
	if err := put(t, waiting, Part{Path: file + "2", ID: id, Offset: 5, Size: 1, IsLast: true, Content: strings.NewReader("x")}); err == nil || !strings.Contains(err.Error(), "are gone") {
		t.Errorf("without its beginning: %v", err)
	}

	// What somebody else is sending stays, and what nobody has finished goes.
	old, now := filepath.Join(waiting, "old"), filepath.Join(waiting, "now")
	for _, name := range []string{old, now} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chtimes(old, time.Now(), time.Now().Add(-48*time.Hour))
	do(replacing(part(0, "", false)))
	if _, err := os.Stat(old); err == nil {
		t.Error("an old upload stays")
	}
	if _, err := os.Stat(now); err != nil {
		t.Error("the upload of somebody else is gone")
	}
}

func replacing(p Part) Part { p.IsReplace = true; return p }

func TestBadParts(t *testing.T) {
	good := Part{Path: "/root/a.zip", ID: "0123456789abcdef", Size: 1}
	if err := good.check(); err != nil {
		t.Error(err)
	}
	for name, edit := range map[string]func(*Part){
		"no path":               func(p *Part) { p.Path = "" },
		"the root":              func(p *Part) { p.Path = "/" },
		"a relative path":       func(p *Part) { p.Path = "root/a" },
		"dots":                  func(p *Part) { p.Path = "/root/../etc/a" },
		"a slash at the end":    func(p *Part) { p.Path = "/root/" },
		"a newline":             func(p *Part) { p.Path = "/root/a\nb" },
		"an escape":             func(p *Part) { p.Path = "/root/a\x1b[31m" },
		"not UTF-8":             func(p *Part) { p.Path = "/root/a\xff" },
		"an endless name":       func(p *Part) { p.Path = "/" + strings.Repeat("a", 201) },
		"a path as ID":          func(p *Part) { p.ID = "../0123456789abcdef" },
		"a negative offset":     func(p *Part) { p.Offset = -1 },
		"a large part":          func(p *Part) { p.Size = MaxPart + 1 },
		"nothing in the middle": func(p *Part) { p.Size, p.Offset = 0, 5 },
	} {
		p := good
		edit(&p)
		if p.check() == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestTail(t *testing.T) {
	var said tail
	for range 5 {
		_, _ = said.Write(bytes.Repeat([]byte("x"), 1000))
	}
	_, _ = said.Write([]byte("\ncat: write error: No space left on device\n"))
	if got := said.String(); len(got) != maxTail || lastLine(got) != "cat: write error: No space left on device" {
		t.Errorf("%d, %q", len(got), got)
	}
}
