//go:build linux

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"vps-control/internal/hostupdate"
)

const v1, v2 = "1.9.0", "1.10.0"

// saying is a program that knows its version.
func saying(version string) string {
	return "#!/bin/sh\n[ \"$*\" = version ] && echo " + version + "\n"
}

// thisIs is a download of this version, with everything in it.
func (p *pretend) thisIs(version string) {
	thisIs(p.T, version)
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte(saying(version))
	write(p.T, p.self, saying(version))
}

// plant puts programs there that say these versions. "" is one that is gone.
func (p *pretend) plant(setup, agent string) {
	for name, version := range map[string]string{"vps-setup": setup, "vps-agent": agent} {
		_ = os.Remove(p.program(name))
		if version != "" {
			writeProgram(p.T, p.program(name), saying(version))
		}
	}
}

func writeProgram(t *testing.T, path, content string) {
	t.Helper()
	write(t, path, content)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// cutOffUpdate is what the updater leaves when the power goes while v2 replaces v1.
func (p *pretend) cutOffUpdate() {
	previous := filepath.Join(p.workFolder(), "previous")
	writeProgram(p.T, filepath.Join(previous, "0"), saying(v1))
	writeProgram(p.T, filepath.Join(previous, "1"), saying(v1))
	write(p.T, filepath.Join(previous, "files.json"), `{"version":"`+v2+`","from":"`+v1+`","files":[{"path":"`+p.program("vps-agent")+`","exists":true},{"path":"`+p.program("vps-setup")+`","exists":true}]}`)
}

func (p *pretend) wantPrograms(version string) {
	p.Helper()
	for _, name := range []string{"vps-setup", "vps-agent"} {
		if got := hostupdate.VersionOf(p.Context(), p.program(name)); got != version {
			p.Errorf("%s has version %q, want %s", name, got, version)
		}
	}
}

func TestLinuxInstalledVersion(t *testing.T) {
	const broken = "broken; exit 1"
	for _, tc := range []struct {
		name, setup, agent string
		isCutOff           bool
		want               string
	}{
		{"nothing is there", "", "", false, ""},
		{"both the same", v2, v2, false, v2},
		{"cut off after the agent", v1, v2, false, v2},
		{"cut off after the agent, on the way back", v2, v1, false, v2},
		{"only the agent", "", v2, false, v2},
		{"a broken vps-setup", broken, v2, false, v2},
		{"nothing works", broken, broken, false, ""},
		{"in an update that is not finished", v2, v2, true, v1},
	} {
		p, _ := newPretend(t)
		p.plant(tc.setup, tc.agent)
		if tc.isCutOff {
			p.cutOffUpdate()
		}
		if got := p.installed(t.Context()); got != tc.want {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
}

// Without the check, all of this would go back: the services, the agent, and the updater that has all rights.
func TestLinuxOlderVersion(t *testing.T) {
	p, shown := newPretend(t, exchange{"", answers})
	refused := func(commands ...string) {
		t.Helper()
		write(t, filepath.Join(p.folder(usualName), diskFile), "small enough to compare")
		before, did := p.tree(), len(p.did)
		for _, command := range commands {
			err := p.do(exitFailed, command)
			wantError(t, err, v1)
			wantError(t, err, v2)
		}
		if after := p.tree(); after != before || len(p.did) != did {
			t.Errorf("it changed something: %q\nbefore:\n%s\nafter:\n%s", p.did[did:], before, after)
		}
	}
	works := func(version string, args ...string) {
		t.Helper()
		if err := p.do(exitDone, args...); err != nil {
			t.Fatalf("%v\n%s", err, shown())
		}
		p.wantPrograms(version)
	}

	p.thisIs(v2)
	p.console = "@@vps failed\n"
	_ = p.do(exitFailed, "add")
	p.console = "@@vps ready 10.213.76.2\n"
	p.thisIs(v1)
	refused("resume")
	p.thisIs(v2)
	works(v2, "resume")

	p.thisIs(v1)
	refused("update", "programs", "add", "resume")
	works(v1, "update", "--older")
	p.plant("broken", "") // the same version repairs
	works(v1, "update")

	// The updater starts the new version, which is newer than what has proved itself.
	p.plant(v2, v2)
	p.cutOffUpdate()
	p.thisIs(v2)
	works(v2, "programs")
	// Then the power went. The updater goes back, although that is older, and so may somebody.
	p.thisIs(v1)
	works(v1, "service")
	p.plant(v2, v2)
	p.cutOffUpdate()
	works(v1, "update", "--older")
	if hostupdate.Proven(p.workFolder()) != "" {
		t.Error("the next start would replace the programs again")
	}
}

// desktop is a computer where somebody with a desktop has started sudo.
type desktop struct {
	linux
	who  person
	runs func(args []string)
}

func (d desktop) owner(context.Context) (*person, error) { return &d.who, nil }
func (d desktop) as(ctx context.Context, _ person, program string, args ...string) (*exec.Cmd, bool) {
	if filepath.Base(program) == "vps-connect" {
		d.runs(args)
	}
	return exec.CommandContext(ctx, "true"), true
}

// VPS Connect updates itself, so that of a person can be newer than this program. It stays, and still gets the key.
func TestLinuxKeepsNewerConnect(t *testing.T) {
	p, shown := newPretend(t, exchange{"", answers})
	who := person{name: "me", home: filepath.Join(p.root, p.home), uid: os.Getuid(), gid: os.Getgid()}
	if who.uid == 0 {
		who.uid, who.gid = 1234, 1234
	}
	var did []string
	p.host.system = desktop{linux: p.host.system.(linux), who: who, runs: func(args []string) {
		did = slices.Clone(args)
		if last := len(args) - 1; filepath.Base(args[last]) == deviceKey { // vps-connect takes a key only as the last word
			raw, err := os.ReadFile(args[last])
			if err != nil {
				t.Error(err)
			}
			did[last] = "KEY"
			if !strings.Contains(string(raw), "[Peer]") && string(raw) != "key" {
				t.Errorf("not a key: %q", raw)
			}
		}
	}}
	key := filepath.Join(p.root, "key.conf")
	write(t, key, "key")
	write(t, filepath.Join(connectFolder(who.home), "device.conf"), "x")
	for _, tc := range []struct{ args, want string }{
		{"add", "connect --keep-newer KEY"},
		{"update", "connect --keep-newer"},
		{"connect", "connect --keep-newer"},
		{"connect " + key, "connect --keep-newer KEY"},
	} {
		did = nil
		if err := p.do(exitDone, strings.Fields(tc.args)...); err != nil {
			t.Fatalf("%v\n%s", err, shown())
		}
		if got := strings.Join(did, " "); got != tc.want {
			t.Errorf("%s: VPS Connect got %q", tc.args, got)
		}
	}
}
