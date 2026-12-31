package system

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"vps-control/internal/unixtest"
)

// Whatever runs in a terminal is gone when Close returns, also when it does not want to end.
func TestCloseEndsAStubbornProgram(t *testing.T) {
	unixtest.Needs(t, "a pseudo terminal")
	term, err := new(Machine).OpenTerminal(80, 24, "sh", "-c", "trap '' HUP; echo ready; while :; do sleep 0.1; done")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := term.Read(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	term.Close()
	if err := term.cmd.Process.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("still running: %v", err)
	}
}

func TestParseCPU(t *testing.T) {
	// idle=400 and iowait=50 are not busy; guest=1000 is already part of user.
	busy, total := parseCPU("cpu  100 10 40 400 50 5 6 7 1000 0\ncpu0 9 9 9 9 9 9 9 9 9 9\n")
	if busy != 168 || total != 618 {
		t.Errorf("busy, total = %d, %d; want 168, 618", busy, total)
	}
}

func TestParseMemory(t *testing.T) {
	got := parseMemory("MemTotal:  1000 kB\nMemFree: 100 kB\nMemAvailable: 600 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n")
	if want := (Metrics{MemTotal: 1000 * 1024, MemUsed: 400 * 1024}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got.MemPercent() != 40 || got.DiskPercent() != 0 {
		t.Errorf("percent = %v, %v; want 40, 0", got.MemPercent(), got.DiskPercent())
	}
	if got := parseMemory("MemTotal: 10 kB\nMemAvailable: 20 kB\n"); got.MemUsed != 0 {
		t.Errorf("more available than total gives used = %d, want 0", got.MemUsed)
	}
}

func TestMemoryThatCanBeTakenBack(t *testing.T) {
	const stats = "13 1 0x01 147 39984 1 2\nname                            type data\nhits 4 100\nc_min                           4    1000\nsize                            4    5000\n"
	if got := zfsCache(stats); got != 4000 {
		t.Errorf("ZFS gives back %d, want 4000", got)
	}
	if got := zfsCache(""); got != 0 {
		t.Errorf("without ZFS: %d", got)
	}
}

func TestShortageOfMemory(t *testing.T) {
	const pressure = "some avg10=1.00 avg60=20.00 avg300=3.00 total=1\nfull avg10=4.00 avg60=12.50 avg300=6.00 total=2\n"
	if got := parseWaiting(pressure); got != 12.5 || parseWaiting("") != 0 {
		t.Errorf("waiting %v", got)
	}
	if got := parseCounter("oom_kill_x 9\noom_kill 3\nother 1\n", "oom_kill"); got != 3 {
		t.Errorf("%d kills", got)
	}
	const gb = 1 << 30
	for _, tc := range []struct {
		total, ceiling uint64
		want           bool
	}{{4 * gb, 16 * gb, true}, {16*gb - 300<<20, 16 * gb, false}, {4 * gb, 0, false}} {
		if got := (Metrics{MemTotal: tc.total, MemCeiling: tc.ceiling}).CanGrow(); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestParseNetworkSkipsVirtualInterfaces(t *testing.T) {
	const dev = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0
  eth0:1000 1 0 0 0 0 0 0 200 1 0 0 0 0 0 0
  ens3: 30 1 0 0 0 0 0 0 4 1 0 0 0 0 0 0
docker0: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0
br-1a2b: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0
veth12: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0
tailscale0: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0
`
	if rx, tx := parseNetwork(dev); rx != 1030 || tx != 204 {
		t.Errorf("rx, tx = %d, %d; want 1030, 204", rx, tx)
	}
}

func TestParseFloats(t *testing.T) {
	if got := parseFloats("0.5 1.25 2 1/100 4242\n", 3); !reflect.DeepEqual(got, []float64{0.5, 1.25, 2}) {
		t.Errorf("got %v", got)
	}
	if got := parseFloats("", 3); got == nil || len(got) != 0 {
		t.Errorf("empty input gives %#v, want an empty list", got)
	}
}

func TestRates(t *testing.T) {
	start := time.Unix(1000, 0)
	prev := counters{at: start, busy: 100, total: 1000, rx: 500, tx: 500}
	for _, tc := range []struct {
		name        string
		now         counters
		cpu, rx, tx float64
	}{
		{"normal", counters{start.Add(4 * time.Second), 150, 1200, 900, 540}, 25, 100, 10},
		{"counters went backwards", counters{start.Add(4 * time.Second), 50, 900, 100, 540}, 0, 0, 10},
		{"no time passed", counters{start, 100, 1000, 900, 900}, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cpu, rx, tx := rates(prev, tc.now)
			if cpu != tc.cpu || rx != tc.rx || tx != tc.tx {
				t.Errorf("got %v, %v, %v; want %v, %v, %v", cpu, rx, tx, tc.cpu, tc.rx, tc.tx)
			}
		})
	}
}

func TestParseContainers(t *testing.T) {
	ps := `{"ID":"a1","Names":"web","Image":"nginx","State":"running","Status":"Up 2 hours","Ports":"80/tcp"}
{"ID":"b2","Names":"job","Image":"busybox","State":"exited","Status":"Exited (1)","Ports":""}
`
	cpu, mem := "1.50%", "10MiB / 1GiB"
	want := []Container{
		{ID: "a1", Name: "web", Image: "nginx", State: "running", Status: "Up 2 hours", Ports: "80/tcp", CPU: &cpu, Mem: &mem},
		{ID: "b2", Name: "job", Image: "busybox", State: "exited", Status: "Exited (1)"},
	}
	got, err := parseContainers(ps, `{"Name":"web","CPUPerc":"1.50%","MemUsage":"10MiB / 1GiB"}`+"\n")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v; want %+v", got, err, want)
	}
	if got, err := parseContainers("", ""); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no containers gives %#v, %v; want an empty list", got, err)
	}
	if _, err := parseContainers("not json\n", ""); err == nil {
		t.Error("malformed output was accepted")
	}
}

func TestParseServices(t *testing.T) {
	got := parseServices(`ssh.service loaded active running OpenBSD Secure Shell server
gone.service not-found inactive dead gone.service
bad.service loaded failed failed Broken
dev.mount loaded active mounted Not a service

`)
	want := []Service{{"ssh.service", "active", "running", "OpenBSD Secure Shell server"}, {"bad.service", "failed", "failed", "Broken"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParseProcesses(t *testing.T) {
	out := "    1 root  12.5  0.1  2048 tmux: server\nbroken line\n   22 www-data 1.0 0.2 10 nginx\n   33 root 0 0 0 idle\n"
	want := []Process{{1, "root", 12.5, 0.1, 2048 * 1024, "tmux: server"}, {22, "www-data", 1, 0.2, 10 * 1024, "nginx"}}
	if got := parseProcesses(out, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestDangerousNamesAreRejected(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing can run, even if a check is broken
	m, ctx := New(func() uint64 { return 0 }), t.Context()
	calls := map[string]func(string) error{
		"container action": func(n string) error { return m.ContainerAction(ctx, n, "stop") },
		"container logs":   func(n string) error { _, err := m.ContainerLogs(ctx, n); return err },
		"service action":   func(n string) error { return m.ServiceAction(ctx, n+".service", "stop") },
		"service logs":     func(n string) error { _, err := m.ServiceLogs(ctx, n+".service"); return err },
	}
	for call, do := range calls {
		t.Run(call, func(t *testing.T) {
			for _, name := range []string{
				"", "-f", "--help", "a b", "a;id", "a|id", "a&id", "$(id)", "`id`", "a>b", "a\nb", "a'b", `a"b`, "a*", "../a", "a/b", "a\x00b", strings.Repeat("a", 300),
			} {
				if err := do(name); !errors.Is(err, ErrBadName) {
					t.Errorf("%q: err = %v, want ErrBadName", name, err)
				}
			}
			if err := do("my-app_1.x"); err == nil || errors.Is(err, ErrBadName) {
				t.Errorf("a valid name gives %v, want the error for a missing program", err)
			}
		})
	}

	for _, name := range []string{"ssh", "ssh.socket", "ssh.service\n", "ssh.service -f"} {
		if _, err := m.ServiceLogs(ctx, name); !errors.Is(err, ErrBadName) {
			t.Errorf("service %q: err = %v, want ErrBadName", name, err)
		}
	}
	if err := m.ContainerAction(ctx, "web", "rm"); !errors.Is(err, ErrBadName) {
		t.Errorf("container verb rm: err = %v, want ErrBadName", err)
	}
	if err := m.ServiceAction(ctx, "ssh.service", "mask"); !errors.Is(err, ErrBadName) {
		t.Errorf("service verb mask: err = %v, want ErrBadName", err)
	}
}

func TestOrdinaryKeepsACommandAsItIs(t *testing.T) {
	command := Ordinary([]string{"sh", "-c", `printf '%s|' "$0" "$@"; exit 5`, "a b", "", "$(c)"})
	out, err := exec.Command(command[0], command[1:]...).CombinedOutput()
	var exit *exec.ExitError
	if got := string(out); got != "a b||$(c)|" || !errors.As(err, &exit) || exit.ExitCode() != 5 {
		t.Errorf("%q, %v", got, err)
	}
}
