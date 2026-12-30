// Package buildlog keeps the output of programs that are not to be trusted: of a build, or of an app.
package buildlog

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

const (
	maxLog  = 1 << 20
	maxLine = 4096
	// Shorter values, such as "true", would only make holes in the text.
	minSecret = 6
)

// Log takes output that can be anything: it limits the size, and hides the values of variables.
type Log struct {
	out     io.Writer
	secrets *strings.Replacer

	mu   sync.Mutex // a build and the reading of its result write at the same time
	line []byte
	size int
}

// Create starts a new log in a file that only this user can read.
func Create(path string, env map[string]string) (*Log, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return New(file, env), nil
}

// New writes to out, and closes it at the end if it can be closed. env are the variables whose values are hidden.
func New(out io.Writer, env map[string]string) *Log {
	var secrets, pairs []string
	for _, value := range env {
		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) >= minSecret {
				secrets = append(secrets, line)
			}
		}
	}
	// The longest first, or one that another one begins with would leave the rest of that one.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range secrets {
		pairs = append(pairs, secret, "***")
	}
	return &Log{out: out, secrets: strings.NewReplacer(pairs...)}
}

// Write never fails, because a full log is no reason to stop a build.
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for rest := p; len(rest) > 0; {
		part, after, isWhole := bytes.Cut(rest, []byte("\n"))
		l.line = append(l.line, part[:min(len(part), maxLine-len(l.line))]...)
		if isWhole {
			l.flush()
		}
		rest = after
	}
	return len(p), nil
}

var escapes = regexp.MustCompile("\x1b(\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[@-Z\\\\^_])")

func (l *Log) flush() {
	text := escapes.ReplaceAllString(strings.ToValidUTF8(string(l.line), "?"), "")
	l.line = l.line[:0]
	if at := strings.LastIndex(strings.TrimRight(text, "\r"), "\r"); at >= 0 { // a progress bar that was drawn over and over
		text = text[at+1:]
	}
	text = strings.Map(func(r rune) rune {
		if r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return -1
	}, text)
	text = l.secrets.Replace(text) + "\n"
	if l.size > maxLog {
		return
	}
	if l.size += len(text); l.size > maxLog {
		text = "The log is too long. The rest is left out.\n"
	}
	_, _ = io.WriteString(l.out, text)
}

func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.line) > 0 {
		l.flush()
	}
	if file, ok := l.out.(io.Closer); ok {
		return file.Close()
	}
	return nil
}
