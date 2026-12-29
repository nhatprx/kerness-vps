package backups

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// storageJob is set in the process that does the work. It cannot be the one of the tests, because it gives up its rights.
const storageJob = "TEST_STORAGE_JOB"

// The user of Garage owns the folder, and swaps something in it for a link at the worst moment. Here cp does that, so
// that it happens every time.
func TestAStorageCopyFollowsNoLinkToOtherFiles(t *testing.T) {
	if dir := os.Getenv(storageJob); dir != "" {
		readable = append(readable, filepath.Join(dir, "bin"))
		j := job{Subject: "folder:storage", Path: filepath.Join(dir, "storage"), Description: []byte(`{}`)}
		err := j.workOnStorage(t.Context(), restic{program: filepath.Join(dir, "bin", "restic"), cache: filepath.Join(dir, "cache")}, nil)
		if strings.Contains(fmt.Sprint(err), syscall.ENOTSUP.Error()) {
			t.Skip("A test program with cgo cannot limit all of its threads. The real one has none")
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	for name, attack := range map[string]string{
		"nothing":        "",
		"read elsewhere": "mv $DIR/storage/meta $DIR/storage/old; ln -s $DIR/others $DIR/storage/meta",
		"write there":    "mv $DIR/storage/backup/meta $DIR/storage/old; ln -s $DIR/others $DIR/storage/backup/meta",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for path, text := range map[string]string{
				"storage/meta/snapshots/1/db.sqlite": "list", "storage/meta/layout": "layout", "storage/data/ab/block": "block",
				"others/tunnel.json": "secret", "tmp/empty": "", "cache/empty": "",
				"bin/cp":     "#!/bin/sh\n/usr/bin/cp \"$@\" || exit 1\n" + attack + "\n",
				"bin/restic": "#!/bin/sh\n/usr/bin/cp -R $DIR/storage/backup $DIR/storage/copied\n",
			} {
				path = filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(strings.ReplaceAll(text, "$DIR", dir)), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			isRoot := os.Getuid() == 0
			if isRoot {
				if err := os.Chown(filepath.Join(dir, "storage/data/ab"), 4242, 4242); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()[:strings.Index(t.Name(), "/")]+"$", "-test.v")
			cmd.Env = []string{storageJob + "=" + dir, "PATH=" + filepath.Join(dir, "bin") + ":/usr/bin:/bin", "TMPDIR=" + filepath.Join(dir, "tmp")}
			out, err := cmd.CombinedOutput()
			if strings.Contains(string(out), "--- SKIP") {
				t.Skip(string(out))
			}

			copied := func(path string) string {
				raw, _ := os.ReadFile(filepath.Join(dir, "storage/copied", path))
				return string(raw)
			}
			if attack == "" {
				if err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				if got := copied("meta/db.sqlite") + copied("meta/layout") + copied("data/ab/block") + copied(descriptionFile); got != "listlayoutblock{}" {
					t.Errorf("Copied %q", got)
				}
				return
			}
			if err == nil {
				t.Error("The job says it worked")
			}
			if got := copied("meta/tunnel.json"); got != "" {
				t.Errorf("Read %q from another folder", got)
			}
			if entries, _ := os.ReadDir(filepath.Join(dir, "others")); len(entries) != 1 {
				t.Errorf("Wrote to another folder: %v", entries)
			}
		})
	}
}
