package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealOwnTunnel has a small script in the place of cloudflared, and the real Incus and systemd.
func TestRealOwnTunnel(t *testing.T) {
	if os.Getenv("TUNNEL_FOR_REAL") == "" {
		t.Skip("needs TUNNEL_FOR_REAL and Incus, on a computer that is thrown away")
	}
	const first, second = "tunnel-real", "tunnel-copy"
	m := New(Socket, func() uint64 { return 8 << 30 })
	m.webGroup = func() (string, error) { return "0", nil }
	for _, name := range []string{first, second} {
		_ = m.Delete(t.Context(), name)
		defer m.Delete(t.Context(), name)
	}
	dir := t.TempDir()
	write := func(file, text string, mode os.FileMode) string {
		path := filepath.Join(dir, file)
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	program := write("cloudflared", "#!/bin/sh\necho \"runs as $(id -u) with $(cat /run/vps-control-tunnel/token) and $*\"\nexec sleep 1000\n", 0o755)
	// inside waits for something in a project, and fails with what is there instead.
	inside := func(name, script, want string) {
		t.Helper()
		got := ""
		for range 40 {
			var out strings.Builder
			_ = m.Run(t.Context(), name, nil, &out, &out, "sh", "-c", script)
			if got = out.String(); strings.Contains(got, want) {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Errorf("%s: %s: %q, want %q", name, script, got, want)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const log, active = "journalctl -o cat -u vps-control-tunnel", "systemctl is-active vps-control-tunnel; echo"
	must(m.Create(t.Context(), first, "ubuntu/26.04", Limits{1, 1, 5}))
	inside(first, "systemctl is-system-running --wait; ls -d /run/systemd/system", "/run/systemd/system")
	one := OwnTunnel{ID: "one-one-one", Program: program, Key: write("tunnel-one", "the first token", 0o644), Ports: []int{3000}}
	must(m.SetOwnTunnel(t.Context(), first, one))
	inside(first, log, "with the first token and tunnel --no-autoupdate")
	inside(first, log+" | grep 'runs as 0' || echo nobody", "nobody")
	// Only root of the project reads the token, and nobody changes the files of the VPS.
	inside(first, "su -s /bin/sh nobody -c 'cat /etc/vps-control-tunnel/token' 2>&1", "Permission denied")
	inside(first, "echo x >/var/lib/vps-control-tunnel/cloudflared; mount -o remount,rw /var/lib/vps-control-tunnel/cloudflared; echo x >/var/lib/vps-control-tunnel/cloudflared || echo refused", "refused")
	if raw, err := os.ReadFile(program); err != nil || !strings.HasPrefix(string(raw), "#!") {
		t.Errorf("the program of the VPS is now %q, %v", raw, err)
	}

	inside(first, "su -s /bin/sh nobody -c 'cat /run/vps-control-tunnel/token' 2>&1", "Permission denied")

	// It starts by itself: after its process has ended, and with the project.
	inside(first, "pkill -9 -x sleep; sleep 7; "+active, "active\n")
	must(m.Restart(t.Context(), first))
	inside(first, active, "active\n")

	// A snapshot has no token, and neither has what is made from it.
	must(m.takeSnapshot(t.Context(), first, "manual-real"))
	must(m.incus.call(t.Context(), "POST", "/1.0/instances", object{"name": second, "source": object{"type": "copy", "source": first + "/manual-real"},
		"devices": extrasOff(map[string]map[string]string{tunnelKeyDevice: nil, tunnelProgramDevice: nil})}, nil))
	must(m.Start(t.Context(), second))
	inside(second, "systemctl is-system-running --wait; "+active, "inactive\n")
	inside(second, "wc -c </etc/vps-control-tunnel/token", "0\n")

	// Another tunnel, and with the counter: here a socket that answers itself.
	two := OwnTunnel{ID: "two-two-two", Program: program, Key: write("tunnel-two", "the second token", 0o644), Ports: []int{3000}}
	must(m.SetOwnTunnel(t.Context(), first, two))
	inside(first, log, "with the second token")
	inside(first, "command -v python3 || (apt-get -qq update && apt-get -qq install -y python3-minimal) >/dev/null 2>&1; command -v python3", "python3")
	must(os.MkdirAll(socketDir, 0o755))
	m.Count = WebSocket // no counter in between: it leads straight back to the port
	must(m.SetOwnTunnel(t.Context(), first, two))
	inside(first, `python3 - <<'P'
import socket
app = socket.create_server(("127.0.0.1", 3000))
way = socket.socket(socket.AF_UNIX)
way.connect("/var/lib/vps-control-tunnel/3000.sock")
way.sendall(b"hello")
print("the app got", app.accept()[0].recv(5))
P`, "the app got b'hello'")
	must(m.Restart(t.Context(), first))
	inside(first, active, "active\n")
	inside(first, "test -S /var/lib/vps-control-tunnel/3000.sock && echo there", "there")

	must(m.DropOwnTunnel(t.Context(), first))
	inside(first, active, "inactive\n")
	inside(first, "ls /etc/systemd/system/vps-control-tunnel.service 2>&1", "No such file")
	inside(first, "pgrep -x sleep || echo none", "none")
}
