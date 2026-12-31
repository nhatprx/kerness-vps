package project

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRealBuild makes the machine for builds and builds with it. It needs Incus as install.sh sets it up.
func TestRealBuild(t *testing.T) {
	if os.Getenv("BUILD_FOR_REAL") == "" {
		t.Skip("needs BUILD_FOR_REAL and Incus, on a computer that is thrown away")
	}
	m := New(Socket, func() uint64 { return 8 << 30 })
	build := func(script string) (result, log string, err error) {
		var said strings.Builder
		err = m.Build(t.Context(), Build{Source: strings.NewReader(strings.Repeat("\x00", 1024)), Script: script, Output: "dist", Log: &said, Receive: func(tar io.Reader) error {
			raw, err := io.ReadAll(tar)
			result = string(raw)
			return err
		}})
		return result, said.String(), err
	}
	// The second one starts from the machine that the first one made.
	for range 2 {
		result, log, err := build(`set -e; node --version; npm view is-odd version; mkdir dist; echo "it works" >dist/index.html`)
		if err != nil || !strings.Contains(result, "it works") || strings.Contains(log, "without") {
			t.Fatalf("%v\n%s", err, log)
		}
	}
	if _, log, err := build("exit 3"); err == nil || !strings.Contains(err.Error(), "exit code 3") {
		t.Errorf("%v\n%s", err, log)
	}
	if err := m.CleanBuilds(t.Context()); err != nil {
		t.Error(err)
	}
}

// TestRealReady makes the machines that new projects are copied from, and two projects from one of them. READY_FOR_REAL
// names the operating systems, for example "debian/13".
func TestRealReady(t *testing.T) {
	wanted := strings.Fields(os.Getenv("READY_FOR_REAL"))
	if len(wanted) == 0 {
		t.Skip("needs READY_FOR_REAL and Incus, on a computer that is thrown away")
	}
	images = slices.DeleteFunc(slices.Clone(images), func(i Image) bool { return !slices.Contains(wanted, i.ID) })
	m := New(Socket, func() uint64 { return 8 << 30 })
	for range 2 { // the second time there is nothing to do
		var said strings.Builder
		begin := time.Now()
		if err := m.KeepReady(t.Context(), &said); err != nil {
			t.Fatalf("%v\n%s", err, said.String())
		}
		if all, err := m.readyMachines(t.Context()); err != nil || len(all) != len(images) {
			t.Fatalf("%d machines, %v. They need %d GB of free disk", len(all), err, readyFreeGB)
		}
		t.Logf("the machines are ready after %.1f s", time.Since(begin).Seconds())
	}
	for _, image := range images {
		own := map[string]bool{} // what no two projects may share
		for _, name := range []string{"ready-one", "ready-two"} {
			begin := time.Now()
			if err := m.Create(t.Context(), name, image.ID, Limits{1, 1, 6}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Delete(context.WithoutCancel(t.Context()), name) })
			made := time.Since(begin)
			ask := func(script string) string {
				t.Helper()
				var out, log strings.Builder
				if err := m.Run(t.Context(), name, nil, &out, &log, "sh", "-c", script); err != nil {
					t.Fatalf("%s: %v\n%s%s", script, err, out.String(), log.String())
				}
				return strings.TrimSpace(out.String())
			}
			ask("for i in $(seq 120); do ! docker info >/dev/null 2>&1 || exit 0; sleep 0.5; done; docker info")
			t.Logf("%s: made after %.1f s, Docker answers after %.1f s", image.Label, made.Seconds(), time.Since(begin).Seconds())
			for _, script := range []string{"cat /etc/machine-id", "docker info --format '{{.ID}}'", "docker network inspect bridge --format '{{.Id}}'", "cat /sys/class/net/eth0/address"} {
				if answer := ask(script); len(answer) < 12 || own[answer] {
					t.Errorf("%s: %q, which is not its own", script, answer)
				} else {
					own[answer] = true
				}
			}
			for script, want := range map[string]string{
				"hostname": name, "docker info --format '{{.LoggingDriver}}'": "json-file",
				"docker compose version >/dev/null && docker buildx version >/dev/null && echo yes": "yes",
				"ls /etc/ssh/ssh_host_* 2>/dev/null | wc -l":                                        "0",
			} {
				if answer := ask(script); answer != want {
					t.Errorf("%s: %q, want %q", script, answer, want)
				}
			}
			if i, err := m.own(t.Context(), name); err != nil || i.limits() != (Limits{1, 1, 6}) || i.Config["limits.cpu.priority"] != "" {
				t.Errorf("%+v, %v", i.Config, err)
			}
		}
		for _, name := range []string{"ready-one", "ready-two"} {
			if err := m.Delete(t.Context(), name); err != nil {
				t.Error(err)
			}
		}
	}
	if w, err := m.Look(t.Context()); err != nil || len(w.Others) < len(images) {
		t.Errorf("%+v, %v", w, err)
	}
}
