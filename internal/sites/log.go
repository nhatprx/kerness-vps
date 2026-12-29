package sites

import (
	"bytes"
	"os"
	"regexp"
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

// buildLog keeps the output of a build, which can be anything: it limits the size, and hides the values of variables.
type buildLog struct {
	file    *os.File
	secrets *strings.Replacer

	mu   sync.Mutex // a build and the reading of its result write at the same time
	line []byte
	size int
}

func newBuildLog(path string, env map[string]string) (*buildLog, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	var pairs []string
	for _, value := range env {
		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) >= minSecret {
				pairs = append(pairs, line, "***")
			}
		}
	}
	return &buildLog{file: file, secrets: strings.NewReplacer(pairs...)}, nil
}

// Write never fails, because a full log is no reason to stop a build.
func (l *buildLog) Write(p []byte) (int, error) {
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

func (l *buildLog) flush() {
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
	_, _ = l.file.WriteString(text)
}

func (l *buildLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.line) > 0 {
		l.flush()
	}
	return l.file.Close()
}
