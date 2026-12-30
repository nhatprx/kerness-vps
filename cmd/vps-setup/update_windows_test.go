package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	vpshost "vps-control/internal/host"
	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
)

// The command is the installed vps-setup.exe itself. While it looks on, the updater puts a new file in its place.
func TestTheCommandReplacesItsOwnProgram(t *testing.T) {
	for _, tc := range []struct {
		role, version, says string
		stage               hostupdate.Stage
		code                int
	}{
		{"works", v2, "Version " + v2 + " runs", hostupdate.Done, exitDone},
		{"the agent fails", v1, "They went back to version " + v1, hostupdate.Undone, exitFailed},
	} {
		t.Run(tc.role, func(t *testing.T) {
			u := newUpdateTest(t, tc.role)
			if err := os.MkdirAll(u.dir, 0o700); err != nil {
				t.Fatal(err)
			}
			store := hostkey.Store{Folder: u.dir, Agent: u.agentDir()}
			public, err := store.Make()
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(vpshost.Owner{PasswordHash: "x", HostKey: public, Challenge: "first", Version: v2})
			write(t, filepath.Join(u.agentDir(), vpshost.OwnerFile), string(raw))
			cmd := exec.Command(filepath.Join(u.programDir(), setupFile), "update")
			out, _ := cmd.CombinedOutput()
			if said := strings.Join(strings.Fields(string(out)), " "); cmd.ProcessState.ExitCode() != tc.code || !strings.Contains(said, tc.says) {
				t.Errorf("%d: %s", cmd.ProcessState.ExitCode(), out)
			}
			u.waitFor("the end of the updater", func() bool {
				_, err := os.Stat(filepath.Join(u.updateDir(), "new"))
				shown, _ := u.pc.machine.value(appsKey, "DisplayVersion")
				return os.IsNotExist(err) && shown == tc.version
			})
			u.has(tc.version, tc.stage, "")
		})
	}
}
