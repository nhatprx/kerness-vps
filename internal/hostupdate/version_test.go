package hostupdate

import (
	"os"
	"path/filepath"
	"testing"
)

// says is a program that only prints this.
func says(t *testing.T, text string) string {
	t.Helper()
	path, script := filepath.Join(t.TempDir(), "program.cmd"), "#!/bin/sh\necho '"+text+"'\n"
	if isWindows {
		script = "@echo " + text + "\r\n"
	}
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVersionOf(t *testing.T) {
	for text, want := range map[string]string{"1.10.0": "1.10.0", "development": "", "1.0.0 and more": ""} {
		if got := VersionOf(t.Context(), says(t, text)); got != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	broken := filepath.Join(t.TempDir(), "program.exe")
	if err := os.WriteFile(broken, []byte("half a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{broken, filepath.Join(t.TempDir(), "missing.exe")} {
		if got := VersionOf(t.Context(), path); got != "" {
			t.Errorf("%s: %q", path, got)
		}
	}
}

func TestProven(t *testing.T) {
	work := t.TempDir()
	if got := Proven(work); got != "" {
		t.Errorf("without an update: %q", got)
	}
	if err := os.Mkdir(filepath.Join(work, "previous"), 0o700); err != nil {
		t.Fatal(err)
	}
	for list, want := range map[string]string{`{"version":"1.10.0","from":"1.9.0","files":[]}`: "1.9.0", `{"version":"1.10.0","from":""}`: "", `{"ver`: ""} {
		if err := os.WriteFile(filepath.Join(work, "previous", "files.json"), []byte(list), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Proven(work); got != want {
			t.Errorf("%s: %q", list, got)
		}
	}
}
