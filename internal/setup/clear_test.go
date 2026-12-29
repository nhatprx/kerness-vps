package setup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClearFailedTryKeepsDisksThatWereUsed(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		isUnfinished, isSameDrive bool // the keys are there
		isReady                   bool // and the VPS has reported its address
		onLast, onNext            bool // a disk is there
		fails                     bool
		keepsLast                 bool
	}{
		{name: "a first try", isSameDrive: true},
		{name: "again after a failure", isUnfinished: true, isSameDrive: true, onLast: true},
		{name: "again, on another drive", isUnfinished: true, onLast: true},
		{name: "a used disk in the same place", isSameDrive: true, onLast: true, fails: true, keepsLast: true},
		{name: "a used disk on the other drive, after a failure on this one", isUnfinished: true, onLast: true, onNext: true, fails: true},
		{name: "a used disk on the drive of before", onLast: true, keepsLast: true},
		{name: "a VPS that was ready, when only the work on Windows failed", isUnfinished: true, isReady: true, isSameDrive: true, onLast: true, fails: true, keepsLast: true},
		{name: "the same on another drive", isUnfinished: true, isReady: true, onLast: true, keepsLast: true},
	} {
		dir := t.TempDir()
		last, next, keys := filepath.Join(dir, "C", "vps"), filepath.Join(dir, "D", "vps"), filepath.Join(dir, "keys-vps")
		if tc.isSameDrive {
			next = last
		}
		put := func(folder string) {
			os.MkdirAll(folder, 0o700)
			os.WriteFile(filepath.Join(folder, DiskFile), []byte("data"), 0o600)
		}
		if tc.onLast {
			put(last)
		}
		if tc.onNext {
			put(next)
		}
		if tc.isUnfinished {
			os.Mkdir(keys, 0o700)
		}
		if tc.isReady {
			os.WriteFile(filepath.Join(keys, AddressFile), []byte("192.0.2.1"), 0o600)
		}
		if err := ClearFailedTry("vps", last, next, keys); (err != nil) != tc.fails {
			t.Errorf("%s: %v", tc.name, err)
		}
		if got := exists(filepath.Join(last, DiskFile)); got != tc.keepsLast {
			t.Errorf("%s: the last disk is there: %v", tc.name, got)
		}
		if tc.onNext && !exists(filepath.Join(next, DiskFile)) {
			t.Errorf("%s: deleted the used disk", tc.name)
		}
		if !tc.fails && exists(keys) {
			t.Errorf("%s: the keys are still there", tc.name)
		}
	}
}

func TestClearTemporary(t *testing.T) {
	dir := t.TempDir()
	put := func(folder, file string) {
		os.MkdirAll(filepath.Join(dir, folder), 0o700)
		os.WriteFile(filepath.Join(dir, folder, file), []byte("a key"), 0o600)
	}
	put("seed-123", "tunnel.json")
	put("agent-456", "agent.conf")
	put("agent-test", DiskFile) // a VPS with that name
	put("keys-agent-test", "agent.conf")
	if err := ClearTemporary(dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"seed-123": false, "agent-456": false, "agent-test": true, "keys-agent-test": true} {
		if exists(filepath.Join(dir, name)) != want {
			t.Errorf("%s is there: %v", name, !want)
		}
	}
	if err := ClearTemporary(filepath.Join(dir, "missing")); err != nil {
		t.Error(err)
	}
}
