package hostupdate

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests start real programs, copies of this test: the agent that runs, and an installer that replaces it.
const actAs = "HOSTUPDATE_TEST_ACT_AS"

func TestMain(m *testing.M) {
	role := os.Getenv(actAs)
	if role == "" {
		os.Exit(m.Run())
	}
	if role == "agent" {
		os.Stdout.WriteString("runs\n")
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if role == "installs itself" {
		installItself(os.Args[1])
	}
	self, err := os.Executable()
	for _, installed := range os.Args[1:] {
		if err == nil {
			err = Replace(self, installed)
		}
	}
	switch {
	case err != nil:
		os.Stderr.WriteString(err.Error())
		os.Exit(2)
	case role == "fails":
		os.Exit(1)
	case role == "hangs":
		time.Sleep(time.Hour)
	case role == "dies":
		me, _ := os.FindProcess(os.Getpid())
		me.Kill()
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

func TestRealPrograms(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	// Bytes after the end of a program do no harm, and make the two versions different.
	oldProgram, newProgram := string(raw)+"old", string(raw)+"new"
	for _, tc := range []struct {
		role  string
		stage Stage
		why   string
	}{
		{"works", Done, ""},
		{"fails", Undone, "The installation failed"},
		{"hangs", Undone, "not finished"},
		{"dies", Undone, "The installation failed"},
		{"not a program", Undone, "The installation failed"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			sent := newProgram
			if tc.role == "not a program" {
				sent = "\x00\x01 this does not start"
			}
			(&github{release: releaseOf(newVersion, sent), sent: sent}).start(t)
			ending := ""
			if runtime.GOOS == "windows" {
				ending = ".exe"
			}
			c := newComputer(t)
			agent, setup := "vps-agent"+ending, "vps-setup"+ending
			c.Keep = c.files(agent, setup)
			c.write(agent, oldProgram)
			c.write(setup, oldProgram)
			stop := startAgent(t, c.at("programs", agent))
			c.Install = func(ctx context.Context, program string) error {
				cmd := exec.CommandContext(ctx, program, c.Keep...)
				cmd.Env = append(os.Environ(), actAs+"="+tc.role)
				out, err := cmd.CombinedOutput()
				if len(out) > 0 {
					t.Logf("%s", out)
				}
				if err != nil && tc.role != "not a program" && !strings.HasSuffix(c.read(setup), "new") {
					t.Error("the test did not get as far as it should: the new files were never there")
				}
				return err
			}
			if tc.role == "hangs" {
				before := installWithin
				installWithin = 5 * time.Second
				t.Cleanup(func() { installWithin = before })
			}
			if err := c.Run(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			want := oldProgram
			if tc.stage == Done {
				want = newProgram
			}
			if s := c.status(); s.Stage != tc.stage || !strings.Contains(s.Error, tc.why) {
				t.Errorf("%+v", s)
			}
			if c.read(agent) != want || c.read(setup) != want {
				t.Error("these are not the right programs")
			}
			startAgent(t, c.at("programs", agent))()
			// Windows deletes no program that runs. Its old file goes with the next start.
			stop()
			if err := c.Run(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			if old, _ := filepath.Glob(c.at("programs", "*.old")); old != nil {
				t.Errorf("left behind %v", old)
			}
		})
	}
}

func startAgent(t *testing.T, program string) (stop func()) {
	t.Helper()
	cmd := exec.Command(program)
	cmd.Env = append(os.Environ(), actAs+"=agent")
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(out, make([]byte, len("runs"))); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			in.Close()
			cmd.Wait()
		}
	}
	t.Cleanup(stop)
	return stop
}
