package buildlog

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vps-control/internal/unixtest"
)

func TestSecretsAreHidden(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log")
	// The last one begins like the first, and its end must not show either.
	log, err := Create(file, map[string]string{"A": "it's a secret", "B": "second\nlines-of-it", "C": "it's a secret and more"})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"\x1b[31mred\x1b[0m it's a ", "secret!\n10%\r20%\r\nand lines-of-it", " end\x00\nit's a secret and more\n"} {
		fmt.Fprint(log, part)
	}
	log.Close()
	raw, _ := os.ReadFile(file)
	if string(raw) != "red ***!\n20%\nand *** end\n***\n" {
		t.Errorf("log %q", raw)
	}
	info, _ := os.Stat(file)
	if !unixtest.HasMode(info, 0o600) {
		t.Errorf("log %v", info.Mode())
	}
}

func TestLogIsLimited(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log")
	log, err := Create(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("a", 1000) + "\n"
	for range 3 * maxLog / len(line) {
		_, _ = io.WriteString(log, line)
	}
	_, _ = log.Write(bytes.Repeat([]byte("b"), maxLog)) // a line that never ends
	log.Close()
	if info, _ := os.Stat(file); info.Size() > maxLog+100 {
		t.Errorf("%d bytes", info.Size())
	}
}

func TestLogKeepsLinesOfTwoWritersApart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log")
	log, err := Create(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Repeat("a", 40)+"\n", strings.Repeat("b", 40)+"\n"
	var both sync.WaitGroup
	for _, line := range []string{a, b} {
		both.Go(func() {
			for range 100 {
				_, _ = io.WriteString(log, strings.Repeat(line, 100))
			}
		})
	}
	both.Wait()
	log.Close()
	raw, _ := os.ReadFile(file)
	if text := string(raw); strings.Count(text, a) != 10000 || strings.Count(text, b) != 10000 || len(text) != 20000*len(a) {
		t.Errorf("%d and %d whole lines in %d bytes", strings.Count(text, a), strings.Count(text, b), len(text))
	}
}
