package elevate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/fakewindows"
)

const testService = "vps-control-test" // is on no computer

// What the task does, with a Windows that is not the real one. Only the files are real.
func TestScriptOfTheProfile(t *testing.T) {
	module, err := filepath.Abs("testdata/profile.psm1")
	if err != nil {
		t.Fatal(err)
	}
	sid := "ask SID='" + ServiceSID(testService) + "'; delete profile; "
	const wait, end = "wait 10; ", "schtasks /Delete /TN vps-control-test profile /F"
	for _, tc := range []struct {
		name, windows, calls string
		stays                bool
	}{
		// PowerShell deletes the link and complains about it, so the folder goes with the second try.
		{"as usual", "", sid + wait + sid + end, false},
		{"installed again", "installed", end, true},
		{"still in use, and then not", "busy", strings.Repeat(sid+wait, 3) + sid + end, false},
		{"in use for ever", "stuck", strings.TrimSuffix(strings.Repeat(sid+wait, 30), "; "), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			folder, other := filepath.Join(dir, "it's a profile"), filepath.Join(dir, "of somebody else")
			for _, path := range []string{filepath.Join(folder, "AppData"), other} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			precious := filepath.Join(other, "file")
			if err := os.WriteFile(precious, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			// The service can put links into its folder.
			if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", filepath.Join(folder, "AppData", "link"), other).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			script, log := filepath.Join(dir, "script.ps1"), filepath.Join(dir, "log")
			if err := os.WriteFile(script, []byte(profileScript(testService, folder, "schtasks.exe")), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FAKE_LOG", log)
			t.Setenv("FAKE_PROFILE", tc.windows)
			powerShell, guarded := fakewindows.Script(t, script, module)
			out, err := exec.Command(powerShell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", guarded).CombinedOutput()
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			calls, _ := os.ReadFile(log)
			if got := strings.ReplaceAll(strings.TrimSpace(strings.ReplaceAll(string(calls), "\r", "")), "\n", "; "); got != tc.calls {
				t.Errorf("%s\nwant %s\n%s", got, tc.calls, out)
			}
			if _, err := os.Stat(folder); (err == nil) != tc.stays {
				t.Errorf("the folder: %v", err)
			}
			if _, err := os.Stat(precious); err != nil {
				t.Errorf("it followed a link: %v", err)
			}
		})
	}
}

// Windows checks the text of the task here without making one.
func TestWindowsUnderstandsTheTask(t *testing.T) {
	system := filepath.Join(os.Getenv("SystemRoot"), "System32")
	text := profileTaskXML(testService, `C:\a & b's <folder>`, system)
	if script := profileScript(testService, `C:\it's`, "schtasks.exe"); strings.ContainsAny(script, "\"\n") {
		t.Errorf("it does not fit into one argument: %s", script)
	}
	path := filepath.Join(t.TempDir(), "task.xml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(change string) (string, error) {
		// 1 is TASK_VALIDATE_ONLY.
		out, err := exec.Command(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command",
			`$ErrorActionPreference = 'Stop'; $s = New-Object -ComObject Schedule.Service; $s.Connect(); $text = [IO.File]::ReadAllText('`+path+`')`+change+
				`; $null = $s.GetFolder('\').RegisterTask('`+profileTask(testService)+`', $text, 1, $null, $null, 5)`).CombinedOutput()
		return string(out), err
	}
	if out, err := check(""); err != nil {
		t.Errorf("%v %s", err, out)
	}
	if out, err := check(`.Replace('BootTrigger', 'BoatTrigger')`); err == nil {
		t.Errorf("the test does not work: %s", out)
	}
	if isThere, err := GoesAtRestart(testService); isThere || err != nil {
		t.Errorf("a task is there: %v, %v", isThere, err)
	}
	if err := KeepProfile(testService); err != nil {
		t.Error(err)
	}
}
