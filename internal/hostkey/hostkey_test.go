package hostkey

import (
	"crypto/ed25519"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"vps-control/internal/config"
	"vps-control/internal/host"
)

func newStore(t *testing.T) Store {
	t.Helper()
	return Store{Folder: filepath.Join(t.TempDir(), "own"), Agent: t.TempDir()}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func made(t *testing.T, s Store) (public string) {
	t.Helper()
	public, err := s.Make()
	check(t, err)
	return public
}

func (s Store) tell(t *testing.T, o host.Owner) {
	t.Helper()
	check(t, config.WriteJSON(s.ofAgent(host.OwnerFile), o))
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	check(t, err)
	return string(raw)
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// spareIn saves the key of s into a new folder.
func spareIn(t *testing.T, s Store) (place string) {
	t.Helper()
	place = t.TempDir()
	check(t, s.SaveSpare(filepath.Join(place, SpareName)))
	return place
}

func TestMakeOnce(t *testing.T) {
	s := newStore(t)
	if _, err := s.Find(nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("without a key: %v", err)
	}
	public := made(t, s)
	if !strings.HasPrefix(public, "ssh-ed25519 ") || strings.Contains(public, "\n") {
		t.Fatalf("public key: %q", public)
	}
	before := read(t, s.own(keyFile))
	if _, err := s.Make(); !errors.Is(err, ErrHasKey) {
		t.Fatalf("a second key: %v", err)
	}
	if read(t, s.own(keyFile)) != before {
		t.Fatal("the key has changed")
	}
	got, err := s.Find(nil)
	if err != nil || got != (Found{Public: public}) {
		t.Fatal(got, err)
	}
	onlyAdministrators(t, s.own(keyFile))
}

// A program that was cut off leaves a file that is not complete.
func TestLeftoverOfKey(t *testing.T) {
	s := newStore(t)
	check(t, os.Mkdir(s.Folder, 0o700))
	check(t, os.WriteFile(s.own(keyFile+newFile), []byte("half"), 0o666))
	public := made(t, s)
	if got, err := s.Find(nil); err != nil || got.Public != public || exists(s.own(keyFile+newFile)) {
		t.Fatal(got, err)
	}
}

func TestDamagedKey(t *testing.T) {
	s := newStore(t)
	public := made(t, s)
	place := spareIn(t, s)
	check(t, os.WriteFile(s.own(keyFile), []byte("damaged"), 0o600))
	if _, err := s.Find([]string{place}); !errors.Is(err, ErrNoKey) || !errors.Is(err, errDamaged) {
		t.Fatalf("nobody knows whether the spare key fits: %v", err)
	}
	s.tell(t, host.Owner{HostKey: public})
	if got, err := s.Find([]string{place}); err != nil || got.Public != public || got.From != filepath.Join(place, SpareName) {
		t.Fatal(got, err)
	}
	if read(t, s.own(keyBefore)) != "damaged" {
		t.Fatal("the old file is gone")
	}
	check(t, os.WriteFile(s.own(keyFile), []byte("damaged"), 0o600))
	if again := made(t, s); again == public {
		t.Fatal("not a new key")
	}
}

func TestSpare(t *testing.T) {
	s, other := newStore(t), newStore(t)
	public := made(t, s)
	made(t, other)
	place, foreign := spareIn(t, s), spareIn(t, other)
	onlyMe(t, filepath.Join(place, SpareName))
	check(t, os.Remove(s.own(keyFile)))

	if _, err := s.Find([]string{place}); err != ErrNoKey || exists(s.own(keyFile)) { // nor does it say "for another VPS"
		t.Fatalf("without vps.json nobody knows whether it fits: %v", err)
	}
	s.tell(t, host.Owner{HostKey: public + " a comment"})
	_, err := s.Find([]string{t.TempDir(), foreign})
	if !errors.Is(err, ErrNoKey) || !strings.Contains(err.Error(), foreign) || exists(s.own(keyFile)) {
		t.Fatalf("the key of another VPS: %v", err)
	}
	got, err := s.Find([]string{filepath.Join(place, "missing"), foreign, place})
	if err != nil || got != (Found{public, filepath.Join(place, SpareName)}) {
		t.Fatal(got, err)
	}
	if got, err := s.Find(nil); err != nil || got != (Found{Public: public}) {
		t.Fatal("it was not put back:", got, err)
	}
	onlyAdministrators(t, s.own(keyFile))
}

func TestHiddenKeyOfAnotherVPS(t *testing.T) {
	s, right := newStore(t), newStore(t)
	made(t, s)
	public := made(t, right)
	s.tell(t, host.Owner{HostKey: public, Challenge: "x"})
	if _, err := s.Find(nil); !errors.Is(err, ErrOtherKey) || errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	if err := s.SaveSpare(filepath.Join(t.TempDir(), SpareName)); !errors.Is(err, ErrOtherKey) {
		t.Fatalf("a spare key that opens nothing: %v", err)
	}
	if err := s.Order(t.Context(), host.OrderUpdate, "1"); !errors.Is(err, ErrOtherKey) {
		t.Fatal(err)
	}
	old := read(t, s.own(keyFile))
	if got, err := s.Find([]string{spareIn(t, right)}); err != nil || got.Public != public {
		t.Fatal(got, err)
	}
	if read(t, s.own(keyBefore)) != old {
		t.Fatal("the key from before is gone")
	}
}

func TestSpareNeverOverwrites(t *testing.T) {
	s := newStore(t)
	file := filepath.Join(t.TempDir(), SpareName)
	if err := s.SaveSpare(file); !errors.Is(err, ErrNoKey) || exists(file) {
		t.Fatalf("without a key: %v", err)
	}
	made(t, s)
	check(t, os.WriteFile(file, []byte("mine"), 0o600))
	if err := s.SaveSpare(file); err == nil || !strings.Contains(err.Error(), file) || read(t, file) != "mine" {
		t.Fatalf("%v, and now it is %q", err, read(t, file))
	}
	if err := s.SaveSpare(filepath.Join(t.TempDir(), "missing", SpareName)); err == nil {
		t.Fatal("saved into a folder that is not there")
	}
	if err := s.SaveSpare(t.TempDir()); err == nil {
		t.Fatal("saved over a folder")
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"NUL", "file:stream"} {
			if err := s.SaveSpare(filepath.Join(t.TempDir(), name)); err == nil {
				t.Fatalf("saved into %s", name)
			}
		}
	}
}

func TestOnlyPlainSmallSpares(t *testing.T) {
	s := newStore(t)
	public := made(t, s)
	place := spareIn(t, s)
	s.tell(t, host.Owner{HostKey: public})
	check(t, os.Remove(s.own(keyFile)))
	key := read(t, filepath.Join(place, SpareName))

	folder, large, link := t.TempDir(), t.TempDir(), t.TempDir()
	check(t, os.Mkdir(filepath.Join(folder, SpareName), 0o700))
	check(t, os.WriteFile(filepath.Join(large, SpareName), []byte(key+strings.Repeat("\n", maxKeyBytes)), 0o600))
	places := []string{folder, large}
	if err := os.Symlink(filepath.Join(place, SpareName), filepath.Join(link, SpareName)); err == nil {
		places = append(places, link)
	} else if runtime.GOOS != "windows" { // there it needs a right that tests do not have
		t.Fatal(err)
	}
	for _, place := range append(places, special(t, place)...) {
		if _, err := s.Find([]string{place}); !errors.Is(err, ErrNoKey) {
			t.Errorf("%s: %v", place, err)
		}
	}
	// An editor on Windows can change the ends of the lines.
	check(t, os.WriteFile(filepath.Join(place, SpareName), []byte(strings.ReplaceAll(key, "\n", "\r\n")), 0o600))
	if got, err := s.Find([]string{place}); err != nil || got.Public != public {
		t.Fatal(got, err)
	}
}

func TestDriveThatNeverAnswers(t *testing.T) {
	s := newStore(t)
	public := made(t, s)
	place := spareIn(t, s)
	s.tell(t, host.Owner{HostKey: public})
	check(t, os.Remove(s.own(keyFile)))
	broken := t.TempDir()
	end := make(chan struct{})
	defer close(end)
	oldRead, oldWithin := readSpare, lookWithin
	defer func() { readSpare, lookWithin = oldRead, oldWithin }()
	lookWithin = 300 * time.Millisecond
	readSpare = func(file string) (ed25519.PrivateKey, error) {
		if filepath.Dir(file) == broken {
			<-end
		}
		return oldRead(file)
	}
	if got, err := s.Find([]string{broken, place}); err != nil || got.Public != public {
		t.Fatal(got, err)
	}
}

func TestOwner(t *testing.T) {
	s := newStore(t)
	for _, content := range []string{"", "{", `{"passwordHash":`} { // the agent makes the file empty first
		check(t, os.WriteFile(s.ofAgent(host.OwnerFile), []byte(content), 0o600))
		if _, err := s.Owner(); !errors.Is(err, ErrNotYet) {
			t.Fatalf("%q: %v", content, err)
		}
	}
	check(t, os.Remove(s.ofAgent(host.OwnerFile)))
	if _, err := s.Owner(); !errors.Is(err, ErrNotYet) {
		t.Fatal(err)
	}
	check(t, os.WriteFile(s.ofAgent(host.OwnerFile), nil, 0o600))
	written := make(chan error, 1)
	go func() {
		time.Sleep(lookEvery / 2)
		written <- os.WriteFile(s.ofAgent(host.OwnerFile), []byte(`{"version":"1.0.1","later":true}`), 0o600)
	}()
	if owner, err := s.Owner(); err != nil || owner.Version != "1.0.1" {
		t.Fatal(owner, err)
	}
	check(t, <-written)
}

func TestSSHKeygen(t *testing.T) {
	program, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("needs ssh-keygen")
	}
	s := newStore(t)
	public := made(t, s)
	file := filepath.Join(spareIn(t, s), SpareName)
	out, err := exec.Command(program, "-y", "-P", "", "-f", file).CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), public) {
		t.Fatalf("%v: ssh-keygen does not read the spare key", err)
	}
}

func TestSpares(t *testing.T) {
	places := Spares()
	if len(places) == 0 {
		t.Fatal("no places")
	}
	for _, place := range places {
		if !filepath.IsAbs(place) || !isLocal(place) {
			t.Errorf("%s is no local folder", place)
		}
	}
}

// The spare key is saved during the installation, when there is no agent yet.
func TestTellSpare(t *testing.T) {
	s := newStore(t)
	folder := s.Agent
	s.Agent = filepath.Join(folder, "agent")
	public := made(t, s)
	check(t, s.TellSpare())
	spareIn(t, s)
	if exists(s.Agent) {
		t.Fatal("it made the folder of the agent")
	}
	check(t, os.Mkdir(s.Agent, 0o700))
	check(t, s.TellSpare())
	if got := read(t, s.ofAgent(host.SpareFile)); got != public {
		t.Errorf("%q", got)
	}
	check(t, os.Remove(s.ofAgent(host.SpareFile)))
	_, err := s.Find(nil)
	check(t, err)
	if !exists(s.ofAgent(host.SpareFile)) {
		t.Error("the next command does not repair it")
	}
}
