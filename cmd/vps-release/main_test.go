package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"vps-control/internal/release"
	"vps-control/internal/unixtest"
)

// project makes a folder that looks like this project, without any real key, and goes there.
func project(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	home, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(keyVariable, "") // so that the test puts it back
	os.Unsetenv(keyVariable)
	write(t, publicFile, "")
	write(t, publicCopy, "")
	write(t, "notes.txt", "\nFaster\nSmaller\n\n")
	write(t, "out/vps-linux-amd64.tar.gz", "the VPS")
	write(t, "out/vps-setup-windows-amd64.exe", "the installer")
	write(t, "out/THIRD_PARTY_NOTICES.md", "thanks")
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// try runs one command, and fails when the key can be seen in what it says.
func try(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := run(args, &out)
	said := out.String()
	if err != nil {
		said += err.Error()
	}
	secrets, _ := filepath.Glob("*.key")
	for _, file := range secrets {
		for line := range strings.Lines(read(t, file)) {
			if line = strings.TrimSpace(line); line != "" && strings.Contains(said, line) {
				t.Errorf("%q shows the key", args)
			}
		}
	}
	return said, err
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	said, err := try(t, args...)
	if err != nil {
		t.Fatalf("%q: %v", args, err)
	}
	return said
}

func refused(t *testing.T, want string, args ...string) {
	t.Helper()
	if _, err := try(t, args...); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%q: %v, want an error with %q", args, err, want)
	}
}

// newKey makes a key with the command, and returns what release.pub has now.
func newKey(t *testing.T, file string) string {
	t.Helper()
	must(t, "-key", file, "key")
	return read(t, publicFile)
}

func trust(t *testing.T, keys string) { t.Cleanup(release.UseForTest(keys, "http://127.0.0.1:0")) }

func TestMakeKey(t *testing.T) {
	project(t)
	public := newKey(t, "a.key")
	if public == "" || read(t, publicCopy) != public {
		t.Error("the copy for npm is not the same")
	}
	if info, err := os.Stat("a.key"); err != nil || !unixtest.HasMode(info, 0o600) {
		t.Errorf("the key has the mode %v, %v", info.Mode(), err)
	}
	secret := read(t, "a.key")
	refused(t, "already", "-key", "a.key", "key")
	if read(t, "a.key") != secret || read(t, publicFile) != public {
		t.Error("a key was replaced")
	}
	must(t, "key") // without -key: in the home folder
	read(t, ".vps-control/release.key")

	os.RemoveAll("npm") // a copy of the project may not have it
	newKey(t, "b.key")
	if _, err := os.Stat("npm"); err == nil {
		t.Error("made the folder npm")
	}
	os.RemoveAll("internal")
	refused(t, "folder of the project", "-key", "c.key", "key")
	if _, err := os.Stat("c.key"); err == nil {
		t.Error("made a key that nothing trusts")
	}
}

func TestSignAndVerify(t *testing.T) {
	project(t)
	trust(t, newKey(t, "a.key"))
	must(t, "-key", "a.key", "check")
	must(t, "-key", "a.key", "sign", "1.2.0", "notes.txt", "out")
	must(t, "verify", "1.2.0", "out")
	r, err := release.Open([]byte(read(t, "out/release.json")))
	if err != nil || r.Version != "1.2.0" || r.Notes != "Faster\nSmaller" || len(r.Files) != 3 {
		t.Errorf("signed %+v, %v", r, err)
	}
	// Again, over the old list, which is not a file of the release.
	must(t, "-key", "a.key", "sign", "1.2.1", "notes.txt", "out")
	must(t, "verify", "1.2.1", "out")
	refused(t, "1.2.1, and not 1.2.0", "verify", "1.2.0", "out")

	write(t, "out/THIRD_PARTY_NOTICES.md", "Thanks")
	refused(t, "THIRD_PARTY_NOTICES.md is not the file that was signed", "verify", "1.2.1", "out")
	write(t, "out/THIRD_PARTY_NOTICES.md", "thanks!")
	refused(t, "THIRD_PARTY_NOTICES.md is not the file that was signed", "verify", "1.2.1", "out")
	os.Remove("out/THIRD_PARTY_NOTICES.md")
	refused(t, "THIRD_PARTY_NOTICES.md is missing", "verify", "1.2.1", "out")
	write(t, "out/THIRD_PARTY_NOTICES.md", "thanks")
	must(t, "verify", "1.2.1", "out")
	write(t, "out/more.txt", "x")
	refused(t, "more.txt is not in the signed list", "verify", "1.2.1", "out")
	os.Remove("out/more.txt")
	write(t, "out/folder/x", "x")
	refused(t, "folder is not a plain file", "verify", "1.2.1", "out")
	refused(t, "folder is not a plain file", "-key", "a.key", "sign", "1.2.2", "notes.txt", "out")
	os.RemoveAll("out/folder")
	write(t, "out/release.json", strings.Replace(read(t, "out/release.json"), "1.2.1", "1.2.2", 1))
	refused(t, "not signed", "verify", "1.2.2", "out")
	os.Remove("out/release.json")
	if _, err := try(t, "verify", "1.2.1", "out"); err == nil {
		t.Error("a folder without a list is right")
	}

	refused(t, "not a version", "-key", "a.key", "sign", "2026.12.29-1611", "notes.txt", "out")
	write(t, "notes.txt", "\n")
	refused(t, "what is new", "-key", "a.key", "sign", "1.2.2", "notes.txt", "out")
	if _, err := os.Stat("out/release.json"); err == nil {
		t.Error("a list was written in spite of the error")
	}
}

// opens says whether the list counts for a computer that only trusts these keys.
func opens(t *testing.T, public string) bool {
	t.Helper()
	defer release.UseForTest(public, "")()
	_, err := release.Open([]byte(read(t, "out/release.json")))
	return err == nil
}

// The plan for a new key: release.pub has only the new one, and both sign.
func TestNewKey(t *testing.T) {
	project(t)
	old := newKey(t, "old.key")
	current := newKey(t, "new.key")
	trust(t, current)
	refused(t, "belongs to", "-key", "old.key", "check")
	refused(t, "belongs to", "-key", "old.key", "sign", "1.2.0", "notes.txt", "out")
	if said := must(t, "-key", "old.key", "-key", "new.key", "check"); !strings.Contains(said, "Key 1 of 2 does not") || !strings.Contains(said, "Key 2 of 2 belongs") {
		t.Errorf("check says %q", said)
	}

	both := read(t, "old.key") + "\r\n" + read(t, "new.key")
	write(t, "both.key", both)
	for name, sign := range map[string]func(){
		"two files": func() { must(t, "-key", "old.key", "-key", "new.key", "sign", "1.2.0", "notes.txt", "out") },
		"one file":  func() { must(t, "-key", "both.key", "sign", "1.2.0", "notes.txt", "out") },
		"variable": func() {
			t.Setenv(keyVariable, both)
			must(t, "sign", "1.2.0", "notes.txt", "out")
		},
		"variable and file": func() {
			t.Setenv(keyVariable, read(t, "old.key"))
			must(t, "-key", "both.key", "sign", "1.2.0", "notes.txt", "out")
		},
	} {
		os.Remove("out/release.json")
		sign()
		os.Unsetenv(keyVariable)
		if !opens(t, old) || !opens(t, current) {
			t.Errorf("%s: with the old key %v, with the new one %v", name, opens(t, old), opens(t, current))
		}
		var list struct{ Signatures []string }
		if err := json.Unmarshal([]byte(read(t, "out/release.json")), &list); err != nil || len(list.Signatures) != 2 {
			t.Errorf("%s: %d signatures, %v", name, len(list.Signatures), err)
		}
		must(t, "verify", "1.2.0", "out")
	}
}

func TestBadKeys(t *testing.T) {
	project(t)
	trust(t, newKey(t, "a.key"))
	refused(t, "no release key at", "check")
	refused(t, "no release key at", "-key", "missing", "check")
	write(t, "empty", "\n")
	refused(t, "empty is empty", "-key", "empty", "check")
	write(t, "short.key", base64.StdEncoding.EncodeToString([]byte("a secret that is too short")))
	refused(t, "not a release key", "-key", "short.key", "check")
	write(t, "half.key", read(t, "a.key")+"something else that is secret\n")
	refused(t, "not a release key", "-key", "half.key", "check")

	secret := strings.TrimSpace(read(t, "a.key"))
	refused(t, "and not the key itself", "-key", secret, "check")
	refused(t, "and not the key itself", "-key", secret, "key")
	t.Setenv(keyVariable, secret+" and more")
	refused(t, keyVariable+" has something in it", "check")
	t.Setenv(keyVariable, "") // GitHub does this when there is no such secret
	refused(t, keyVariable+" is empty", "check")
	t.Setenv(keyVariable, secret)
	must(t, "check")
	os.Unsetenv(keyVariable)

	if runtime.GOOS != "windows" {
		os.Chmod("a.key", 0o644)
		refused(t, "chmod 600", "-key", "a.key", "check")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		version, last string
		right         bool
	}{
		{"1.0.0", "", true},
		{"1.0.1", "1.0.0", true},
		{"1.10.0", "1.9.0", true},
		{"1.0.0", "1.0.0", false},
		{"1.9.0", "1.10.0", false},
		{"1.0.1-dev.202612290930", "1.0.0", false},
		{"v1.0.1", "1.0.0", false},
		{"1.0.1", "2026.12.29-1611", false},
		{"", "", false},
	} {
		if _, err := try(t, "newer", c.version, c.last); (err == nil) != c.right {
			t.Errorf("newer %q %q: %v", c.version, c.last, err)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{
		nil, {"help"}, {"sign"}, {"sign", "1.0.0", "amd64", "archive", "notes", "out"}, {"verify", "1.0.0"}, {"newer", "1.0.0"},
		{"check", "x"}, {"-key"}, {"-x", "check"}, {"-key", "a", "-key", "b", "key"}, {"-key", "a", "verify", "1.0.0", "out"},
	} {
		if err := run(args, io.Discard); err != errUsage {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// Other programs, such as the npm package, read a key and a signature in this form.
func TestKeyForm(t *testing.T) {
	project(t)
	public, err := base64.StdEncoding.DecodeString(strings.TrimSpace(newKey(t, "a.key")))
	if err != nil {
		t.Fatal(err)
	}
	trust(t, read(t, publicFile))
	must(t, "-key", "a.key", "sign", "1.0.0", "notes.txt", "out")
	var list struct {
		Release    string
		Signatures [][]byte
	}
	if err := json.Unmarshal([]byte(read(t, "out/release.json")), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Signatures) != 1 || !ed25519.Verify(public, []byte(list.Release), list.Signatures[0]) {
		t.Error("the signature is not for the text in the list")
	}
	if !strings.HasPrefix(list.Release, `{"product":"vps-control","version":"1.0.0","notes":`) {
		t.Errorf("signed %s", list.Release)
	}
}
