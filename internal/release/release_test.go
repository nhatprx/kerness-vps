package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestOrder(t *testing.T) {
	order := []string{
		"0.9.10", "1.0.0-dev.202612290930", "1.0.0-dev.202612301000", "1.0.0", "1.0.1-dev.202601010000", "1.0.1", "1.0.10",
		"1.2.0", "1.9.0", "1.10.0", "2.0.0", "10.0.0", "999999.999999.999999",
	}
	for i, a := range order {
		for j, b := range order {
			if got := IsNewer(a, b); got != (i > j) {
				t.Errorf("IsNewer(%s, %s) = %v", a, b, got)
			}
		}
		if Valid(a) == strings.Contains(a, "-dev.") {
			t.Errorf("Valid(%s) = %v", a, Valid(a))
		}
	}
}

func TestBadVersions(t *testing.T) {
	for _, bad := range []string{
		"", "1", "1.0", "1.0.0.0", "01.0.0", "1.00.0", "1.0.01", "1000000.0.0", "-1.0.0", "1.0.0-rc.1", "1.0.0-dev", "1.0.0-dev.1",
		"1.0.0-dev.2026123010000", "1.0.0+x", "v1.0.0", " 1.0.0", "1.0.0\n", "1.0.0/..", "1.0.x", "1,0,0", "2026.12.29-1611", "2027.01.05-0930",
	} {
		if Valid(bad) || IsNewer("9.0.0", bad) || IsNewer(bad, "0.0.1") {
			t.Errorf("%q counts as a version", bad)
		}
	}
}

// newKeys makes keys that this package trusts for one test. A real release is never signed with them.
func newKeys(t *testing.T, count int) (private []ed25519.PrivateKey, lines []string) {
	t.Helper()
	for range count {
		public, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		private = append(private, key)
		lines = append(lines, base64.StdEncoding.EncodeToString(public)+"\n")
	}
	t.Cleanup(UseForTest(strings.Join(lines, ""), base))
	return private, lines
}

func trust(t *testing.T, lines ...string) {
	t.Cleanup(UseForTest(strings.Join(lines, ""), base))
}

const emptySum = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func example() Release {
	return Release{
		Version: "1.2.0", Notes: "Faster <now> & \"better\"\nTiếng Việt",
		Files: map[string]File{"vps-linux-amd64.tar.gz": {7, emptySum}, "THIRD_PARTY_NOTICES.md": {maxFile, emptySum}},
	}
}

func mustSeal(t *testing.T, r Release, keys ...ed25519.PrivateKey) []byte {
	t.Helper()
	raw, err := Seal(r, keys...)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSealAndOpen(t *testing.T) {
	keys, _ := newKeys(t, 1)
	r, err := Open(mustSeal(t, example(), keys[0]))
	if err != nil {
		t.Fatal(err)
	}
	if want := example(); r.Product != "vps-control" || r.Version != want.Version || r.Notes != want.Notes || len(r.Files) != 2 || r.Files["THIRD_PARTY_NOTICES.md"].Size != maxFile {
		t.Errorf("got %+v", r)
	}
	if _, err := Seal(example()); err == nil {
		t.Error("made a list without a signature")
	}
}

// An installed version trusts what was in release.pub when it was made. A release between two keys has to reach the ones
// before it and the ones after it.
func TestTwoKeys(t *testing.T) {
	keys, lines := newKeys(t, 3)
	previous, next, stranger := keys[0], keys[1], keys[2]
	both := mustSeal(t, example(), previous, next)
	for _, c := range []struct {
		name  string
		trust []string
		raw   []byte
		opens bool
	}{
		{"both signatures, old key", lines[:1], both, true},
		{"both signatures, new key", lines[1:2], both, true},
		{"both signatures, both keys", lines[:2], both, true},
		{"both signatures, another key", lines[2:], both, false},
		{"old signature, both keys", lines[:2], mustSeal(t, example(), previous), true},
		{"new signature, both keys", lines[:2], mustSeal(t, example(), next), true},
		{"new signature, old key", lines[:1], mustSeal(t, example(), next), false},
		{"signature of a stranger, both keys", lines[:2], mustSeal(t, example(), stranger), false},
		{"empty lines and Windows line endings", []string{"\r\n", strings.TrimSpace(lines[0]) + "\r\n", "\n", strings.TrimSpace(lines[1])}, both, true},
	} {
		trust(t, c.trust...)
		if _, err := Open(c.raw); (err == nil) != c.opens {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestForged(t *testing.T) {
	keys, _ := newKeys(t, 1)
	good := mustSeal(t, example(), keys[0])
	var list signed
	if err := json.Unmarshal(good, &list); err != nil {
		t.Fatal(err)
	}
	remade := func(text string, signatures ...string) []byte {
		raw, err := json.Marshal(signed{text, signatures})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	right := list.Signatures[0]
	for name, raw := range map[string][]byte{
		"changed text":        remade(strings.Replace(list.Release, "1.2.0", "1.3.0", 1), right),
		"a space more":        remade(list.Release+" ", right),
		"no signature":        remade(list.Release),
		"empty signature":     remade(list.Release, ""),
		"not base64":          remade(list.Release, "?"),
		"short signature":     remade(list.Release, base64.StdEncoding.EncodeToString([]byte("short"))),
		"cut off":             good[:len(good)-1],
		"nothing":             nil,
		"null":                []byte("null"),
		"not JSON":            []byte("<html>"),
		"one old signature":   []byte(strings.Replace(strings.Replace(string(good), `"signatures":[`, `"signature":`, 1), `"]}`, `"}`, 1)),
		"longer than allowed": append(good, strings.Repeat(" ", maxManifest)...),
	} {
		if _, err := Open(raw); err != errForged {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What a later version may add to the signatures must not hide the right one.
	if _, err := Open(remade(list.Release, "?", "", "bmV3", right)); err != nil {
		t.Error(err)
	}
}

// All of these have a right signature. Seal refuses to make them, and Open to believe them.
func TestSignedButWrong(t *testing.T) {
	keys, _ := newKeys(t, 1)
	good := File{1, emptySum}
	one := func(name string, file File) map[string]File { return map[string]File{name: file, "good": good} }
	for name, change := range map[string]func(*Release){
		"another product":      func(r *Release) { r.Product = "agent-pool" },
		"no product":           func(r *Release) { r.Product = "" },
		"a build of a day":     func(r *Release) { r.Version = "2026.12.29-1611" },
		"not released":         func(r *Release) { r.Version = "1.0.0-dev.202612290930" },
		"no notes":             func(r *Release) { r.Notes = " \n" },
		"no files":             func(r *Release) { r.Files = nil },
		"another folder":       func(r *Release) { r.Files = one("../x", good) },
		"Windows folder":       func(r *Release) { r.Files = one(`a\x`, good) },
		"drive":                func(r *Release) { r.Files = one("c:x", good) },
		"hidden file":          func(r *Release) { r.Files = one(".bashrc", good) },
		"option":               func(r *Release) { r.Files = one("-rf", good) },
		"space":                func(r *Release) { r.Files = one("a b", good) },
		"line":                 func(r *Release) { r.Files = one("a\n", good) },
		"no name":              func(r *Release) { r.Files = one("", good) },
		"long name":            func(r *Release) { r.Files = one(strings.Repeat("a", 102), good) },
		"the list itself":      func(r *Release) { r.Files = one("Release.json", good) },
		"empty file":           func(r *Release) { r.Files = one("a", File{0, emptySum}) },
		"less than empty":      func(r *Release) { r.Files = one("a", File{-1, emptySum}) },
		"too large":            func(r *Release) { r.Files = one("a", File{maxFile + 1, emptySum}) },
		"no checksum":          func(r *Release) { r.Files = one("a", File{1, ""}) },
		"short checksum":       func(r *Release) { r.Files = one("a", File{1, emptySum[2:]}) },
		"checksum in capitals": func(r *Release) { r.Files = one("a", File{1, strings.ToUpper(emptySum)}) },
	} {
		r := example()
		r.Product = product
		change(&r)
		text, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(signed{string(text), []string{base64.StdEncoding.EncodeToString(ed25519.Sign(keys[0], text))}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Open(raw); err == nil || err == errForged {
			t.Errorf("Open, %s: %v", name, err)
		}
		if _, err := Seal(r, keys[0]); err == nil && !strings.Contains(name, "product") { // Seal sets the product
			t.Errorf("Seal, %s: no error", name)
		}
	}
	r := example()
	r.Notes = strings.Repeat("long ", maxManifest/5)
	if _, err := Seal(r, keys[0]); err == nil {
		t.Error("made a list that nobody would read")
	}
}

func TestKeys(t *testing.T) {
	// The real ones first: a mistake in release.pub would leave every computer without updates.
	if keys, err := Keys(); err != nil || len(keys) == 0 {
		t.Fatalf("release.pub: %d keys, %v", len(keys), err)
	}
	_, lines := newKeys(t, 1)
	for name, text := range map[string]string{
		"nothing": "", "only empty lines": "\n\n", "not a key": "bmV3\n", "a good and a bad one": lines[0] + "?\n",
	} {
		trust(t, text)
		if keys, err := Keys(); err != errNoKey || keys != nil {
			t.Errorf("%s: %v, %v", name, keys, err)
		}
		if _, err := Open(nil); err != errNoKey {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNames(t *testing.T) {
	for got, want := range map[string]string{
		VPS("arm64"):                               "vps-linux-arm64.tar.gz",
		Program("vps-setup", "windows", "amd64"):   "vps-setup-windows-amd64.exe",
		Program("vps-connect", "darwin", "arm64"):  "vps-connect-darwin-arm64",
		Program("vps-connect", "windows", "arm64"): "vps-connect-windows-arm64.exe",
	} {
		if got != want || !fileName.MatchString(got) {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
