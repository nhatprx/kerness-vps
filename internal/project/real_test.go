package project

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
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
			// Docker sleeps until somebody needs it, but containers come back by themselves.
			restart := func() {
				t.Helper()
				if err := m.Restart(t.Context(), name); err != nil {
					t.Fatal(err)
				}
				ask("for i in $(seq 60); do case $(systemctl is-system-running) in running | degraded) exit 0 ;; esac; sleep 0.5; done; exit 1")
				time.Sleep(2 * time.Second)
			}
			restart()
			if list, err := m.Containers(t.Context(), name); err != nil || len(list) != 0 {
				t.Errorf("containers %+v, %v", list, err)
			}
			if answer := ask("systemctl is-active docker.service || true"); answer != "inactive" {
				t.Errorf("Docker is %s although nobody uses it", answer)
			}
			ask("docker run -d --name always --restart always busybox:1.37 sleep 100000")
			restart()
			ask("for i in $(seq 60); do ! systemctl is-active -q docker || break; sleep 0.5; done; sleep 1; systemctl is-active docker && docker ps -q --filter name=always --filter status=running | grep .")
			if list, err := m.Containers(t.Context(), name); err != nil || len(list) != 1 || list[0].Name != "always" {
				t.Errorf("containers %+v, %v", list, err)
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

// TestRealImages downloads an image in two projects. IMAGES_STOP is the command that ends the cache of the VPS, for the
// proof that Docker works without it.
func TestRealImages(t *testing.T) {
	stop := os.Getenv("IMAGES_STOP")
	if stop == "" {
		t.Skip("needs IMAGES_STOP, Incus and vps-control-images.socket, on a computer that is thrown away")
	}
	m := New(Socket, func() uint64 { return 8 << 30 })
	ask := func(name, script string) (string, time.Duration, error) {
		begin := time.Now()
		var out strings.Builder
		err := m.Run(t.Context(), name, nil, &out, &out, "sh", "-c", script)
		return strings.TrimSpace(out.String()), time.Since(begin), err
	}
	names := []string{"images-one", "images-two"}
	for _, name := range names {
		if err := m.Create(t.Context(), name, "debian/13", Limits{1, 1, 8}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Delete(context.WithoutCancel(t.Context()), name) })
		if out, _, err := ask(name, "for i in $(seq 120); do ! docker info >/dev/null 2>&1 || exit 0; sleep 0.5; done; docker info"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	const cache = "curl -s -m 5 -o /dev/null -w '%{http_code}' "
	for script, want := range map[string]string{
		cache + "http://192.0.2.1:5000/v2/":                                        "200",
		cache + "-X PUT http://192.0.2.1:5000/v2/library/x/manifests/latest":       "405",
		cache + "http://192.0.2.1:22/ || true":                                     "000",
		cache + "http://$(ip route | awk '/default/ {print $3}'):5000/v2/ || true": "000",
	} {
		if out, _, _ := ask(names[0], script); out != want {
			t.Errorf("%s: %q, want %q", script, out, want)
		}
	}
	for _, name := range names {
		out, took, err := ask(name, "docker pull -q postgres:18")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		t.Logf("%s has the image after %.1f s", name, took.Seconds())
	}
	if out, err := exec.Command("sh", "-c", stop).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// Another program of the VPS can now use the port on all addresses. Projects must not get to it.
	other, err := net.Listen("tcp4", ":5000")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		_ = http.Serve(other, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "secret") }))
	}()
	if out, err := exec.Command("curl", "-s", "-m", "5", "http://127.0.0.1:5000/").Output(); string(out) != "secret" {
		t.Fatalf("the other program does not run, so the next check shows nothing: %q, %v", out, err)
	}
	if out, took, _ := ask(names[0], cache+"http://192.0.2.1:5000/ || true"); out != "000" || took > 3*time.Second {
		t.Errorf("another program at the port: %q after %.1f s, want no answer at once", out, took.Seconds())
	}
	out, took, err := ask(names[1], "docker pull -q busybox:1.37")
	if err != nil {
		t.Errorf("without the cache: %v\n%s", err, out)
	}
	t.Logf("without the cache, a small image comes after %.1f s", took.Seconds())
}

// TestRealReclaim fills the memory of a project with files, and runs the service of the VPS until most of it is back.
func TestRealReclaim(t *testing.T) {
	if os.Getenv("RECLAIM_FOR_REAL") == "" {
		t.Skip("needs RECLAIM_FOR_REAL, Incus and vps-control-reclaim.service, on a computer that is thrown away")
	}
	m := New(Socket, func() uint64 { return 8 << 30 })
	if err := m.Create(t.Context(), "reclaim", "debian/13", Limits{1, 1, 8}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Delete(context.WithoutCancel(t.Context()), "reclaim") })
	time.Sleep(20 * time.Second) // until it has started
	// ZFS keeps the content of most files in a memory of its own, which has a limit for the whole VPS. What it leaves to the
	// project are programs that run from the disk, and the names and rights of files, so find brings most here.
	script := "head -c 300M /dev/urandom >/root/file; sync; cat /root/file >/dev/null; find / -xdev >/dev/null"
	if err := m.Run(t.Context(), "reclaim", nil, io.Discard, io.Discard, "sh", "-c", script); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		raw, err := os.ReadFile("/sys/fs/cgroup/lxc.payload.reclaim/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(raw))
	}
	before := read("memory.current")
	for range 8 {
		time.Sleep(20 * time.Second) // it has to have been idle in between
		if out, err := exec.Command("systemctl", "start", "vps-control-reclaim.service").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	after := read("memory.current")
	t.Logf("the project had %s bytes, and has %s after 8 runs", before, after)
	for line := range strings.Lines(read("memory.stat")) {
		if key, value, _ := strings.Cut(strings.TrimSpace(line), " "); key == "pswpout" && value != "0" {
			t.Errorf("%s pages went into the swap", value)
		}
	}
	if len(after) > len(before) || len(after) == len(before) && after > before {
		t.Error("it did not get less")
	}
}
