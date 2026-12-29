package backups

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// poolJob is set in the process that does the work, as in the test of Storage. It is the folder of the test.
const (
	poolJob     = "TEST_POOL_JOB"
	poolRestore = "TEST_POOL_RESTORE"
	poolUser    = 4242
	poolNewUser = 4343
)

func TestThePoolMakesARoundTrip(t *testing.T) {
	if dir := os.Getenv(poolJob); dir != "" {
		readable = append(readable, filepath.Join(dir, "bin"), filepath.Join(dir, "copy"))
		j := job{Subject: "folder:pool", Path: filepath.Join(dir, "pool"), Restore: os.Getenv(poolRestore), From: PoolDir}
		err := j.workOnPool(t.Context(), restic{program: filepath.Join(dir, "bin", "restic"), cache: filepath.Join(dir, "cache")}, nil)
		if strings.Contains(fmt.Sprint(err), syscall.ENOTSUP.Error()) {
			t.Skip("A test program with cgo cannot limit all of its threads. The real one has none")
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	isRoot := os.Getuid() == 0
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	const empty = `{"accounts":[]}`
	for name, tc := range map[string]struct {
		there  map[string]string // in the folder before
		during string            // what happens while the copy is downloaded
		says   string            // the reason of a failure
		left   string            // what is in the folder after one
	}{
		"an empty VPS":             {},
		"turned on, no accounts":   {there: map[string]string{"data/agent-pool.json": empty, "data/agent-pool.usage.db": "old", ".claude/x": "old"}},
		"left by a power cut":      {there: map[string]string{"incoming/data/half": "old"}},
		"accounts":                 {there: map[string]string{"data/agent-pool.json": `{"accounts":[{}]}`}, says: "has accounts", left: "agent-pool.json"},
		"an account in the middle": {there: map[string]string{"data/agent-pool.json": empty}, during: `echo '{"accounts":[{}]}' >$DIR/pool/data/agent-pool.json`, says: "has accounts", left: "agent-pool.json"},
		"the download fails":       {there: map[string]string{"data/agent-pool.json": empty}, during: "exit 1", says: "Backup program", left: "agent-pool.json"},
		"a link to other files":    {during: "mv $DIR/pool/incoming $DIR/pool/x; ln -s $DIR/others $DIR/pool/incoming", says: "ermission denied"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(path, text string, mode os.FileMode) {
				t.Helper()
				path = filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(strings.ReplaceAll(text, "$DIR", dir)), mode); err != nil {
					t.Fatal(err)
				}
			}
			// Restic brings numbers of users back from the old VPS, where the user of Agent Pool had another one.
			write("bin/restic", "#!/bin/sh\nfor last; do :; done\ncp -a $DIR/copy/. \"$last\" || exit 1\n"+tc.during+"\n", 0o700)
			write("copy/data/agent-pool.json", `{"accounts":[{"name":"me"}]}`, 0o600)
			write("copy/data/remote/run.sh", "x", 0o750)
			write("others/tunnel.json", "secret", 0o600)
			write("cache/x", "", 0o600)
			write("tmp/x", "", 0o600)
			if err := os.Mkdir(filepath.Join(dir, "pool"), 0o700); err != nil {
				t.Fatal(err)
			}
			for path, text := range tc.there {
				write("pool/"+path, text, 0o600)
			}
			if isRoot {
				for path, user := range map[string]int{"copy": poolUser, "pool": poolNewUser} {
					if out, err := exec.Command("chown", "-R", fmt.Sprintf("%d:%d", user, user), filepath.Join(dir, path)).CombinedOutput(); err != nil {
						t.Fatalf("%v: %s", err, out)
					}
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestThePoolMakesARoundTrip$", "-test.v")
			cmd.Env = []string{poolJob + "=" + dir, poolRestore + "=" + strings.Repeat("a", 64), "PATH=/usr/bin:/bin", "TMPDIR=" + filepath.Join(dir, "tmp")}
			out, err := cmd.CombinedOutput()
			if strings.Contains(string(out), "--- SKIP") {
				t.Skip(string(out))
			}
			if (err != nil) != (tc.says != "") || !strings.Contains(string(out), tc.says) {
				t.Fatalf("%v: %s", err, out)
			}
			if _, err := os.Lstat(filepath.Join(dir, "pool", "incoming")); err == nil {
				t.Error("The files of the copy were left behind")
			}
			if raw, err := os.ReadFile(filepath.Join(dir, "others", "tunnel.json")); err != nil || string(raw) != "secret" {
				t.Errorf("Another folder was changed: %q, %v", raw, err)
			}
			if tc.says != "" {
				entries, _ := os.ReadDir(filepath.Join(dir, "pool", "data"))
				if tc.left != "" && (len(entries) != 1 || entries[0].Name() != tc.left) {
					t.Errorf("A failure left %v", entries)
				}
				return
			}
			got := map[string]string{}
			err = filepath.WalkDir(filepath.Join(dir, "pool"), func(path string, _ os.DirEntry, err error) error {
				var info unix.Stat_t
				if err == nil {
					err = unix.Lstat(path, &info)
				}
				name, _ := filepath.Rel(filepath.Join(dir, "pool"), path)
				got[name] = fmt.Sprintf("%o", info.Mode&0o7777)
				if isRoot && (info.Uid != poolNewUser || info.Gid != poolNewUser) {
					t.Errorf("%s belongs to %d:%d", name, info.Uid, info.Gid)
				}
				return err
			})
			want := map[string]string{".": "700", "data": "700", "data/agent-pool.json": "600", "data/remote": "700", "data/remote/run.sh": "750"}
			if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("Got %v, %v, want %v", got, err, want)
			}
		})
	}
}
