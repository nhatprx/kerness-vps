package setup

import (
	"bytes"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// newVPS is a folder that first-boot.sh takes for the whole VPS. The commands in it only write down that they ran.
type newVPS struct {
	t    *testing.T
	top  string
	here string
}

func freshVPS(t *testing.T) newVPS {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("first-boot.sh runs on the VPS only")
	}
	who, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	v := newVPS{t, t.TempDir(), "/var/lib/vps-setup/"}
	script := strings.NewReplacer("/var/", v.top+"/var/", "/etc/", v.top+"/etc/", ">/dev/ttyS0", ">>"+v.top+"/serial", "\nuser=vps\n", "\nuser="+who.Username+"\n").Replace(string(firstBoot))
	for name, text := range map[string]string{
		v.here + "first-boot.sh": script, v.here + "config.json": "the config", v.here + "tunnel.json": "the keys", v.here + "user-data": "a hash",
		v.here + "install.sh": "echo install.sh >>" + v.top + "/calls\n[ ! -e " + v.top + "/stuck ]\n",
		"/etc/cloud/x":        "", "/var/log/x": "", "/calls": "",
		"/bin/ip": "echo 1.1.1.1 via 192.0.2.254 dev eth0 src $(cat " + v.top + "/address) uid 0", "/bin/ss": "echo UNCONN 0 0 0.0.0.0:51820 0.0.0.0:*",
		"/bin/sleep": "exec /bin/sleep 0.02", "/address": "192.0.2.7",
	} {
		v.write(name, text)
	}
	for _, name := range []string{"dpkg", "apt-get", "ufw", "journalctl", "sync"} {
		v.write("/bin/"+name, "echo "+name+" $1 >>"+v.top+"/calls")
	}
	return v
}

func (v newVPS) write(name, text string) {
	v.t.Helper()
	path := filepath.Join(v.top, name)
	if strings.HasPrefix(name, "/bin/") {
		text = "#!/bin/sh\n" + text + "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		v.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		v.t.Fatal(err)
	}
}

func (v newVPS) read(name string) string {
	raw, _ := os.ReadFile(filepath.Join(v.top, name))
	return string(raw)
}

// start runs the script until the serial port has said text, or the script ends. Then the power goes.
func (v newVPS) start(text string) {
	v.t.Helper()
	v.write("/serial", "")
	cmd := exec.Command("sh", filepath.Join(v.top, v.here, "first-boot.sh"))
	cmd.Env = []string{"PATH=" + filepath.Join(v.top, "bin") + ":" + os.Getenv("PATH")}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &output, &output, time.Second
	if err := cmd.Start(); err != nil {
		v.t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); _ = cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill(); <-ended }()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(v.read("/serial"), text) {
			return
		}
	}
	v.t.Fatalf("never said %q, but:\n%s\n%s\n%s", text, v.read("/serial"), v.read("/var/log/vps-setup.log"), output.String())
}

func TestFirstBootGoesOnAfterAPowerCut(t *testing.T) {
	v := freshVPS(t)
	v.write("/stuck", "")
	v.start("@@vps failed\n")
	if v.read(v.here+"tunnel.json") == "" || v.read(v.here+"ready") != "" || strings.Contains(v.read("/serial"), "ready") {
		t.Errorf("the next start cannot go on: %s", v.read("/serial"))
	}

	// The dashboard was there for a moment and changed its settings. The other file is one that the power cut emptied.
	v.write("/var/lib/vps-control/config.json", "changed since")
	v.write("/var/lib/vps-control/tunnel.json", "")
	os.Remove(filepath.Join(v.top, "stuck"))
	v.start("@@vps ready 192.0.2.7\n@@vps ready 192.0.2.7\n")
	if got := v.read("/var/lib/vps-control/config.json") + ", " + v.read("/var/lib/vps-control/tunnel.json"); got != "changed since, the keys" {
		t.Errorf("the settings: %s", got)
	}
	if left, _ := filepath.Glob(filepath.Join(v.top, v.here, "*")); len(left) != 2 {
		t.Errorf("still there: %q", left)
	}
	if !exists(filepath.Join(v.top, "etc/cloud/cloud-init.disabled")) {
		t.Error("cloud-init is still on")
	}

	// Weeks later, with an address that setup does not know.
	v.write("/address", "192.0.2.99")
	calls, log := v.read("/calls"), v.read("/var/log/vps-setup.log")
	v.start("@@vps ready 192.0.2.99\n")
	if v.read("/calls") != calls || v.read("/var/log/vps-setup.log") != log {
		t.Errorf("installed again: %s", v.read("/calls"))
	}
	v.write("/address", "192.0.2.100")
	v.start("@@vps ready 192.0.2.100\n")
}

// cloud-init runs these commands once, and may be cut off at any of them.
func TestSeedLeavesTheWorkToAUnit(t *testing.T) {
	_, commands, _ := strings.Cut(userData, "\nruncmd:")
	if strings.Contains(commands, "first-boot.sh") {
		t.Error("cloud-init runs first-boot.sh, and never again")
	}
	at := -1
	for _, want := range []string{"cp /run/vps-cd/* /var/lib/vps-setup/", "install -m 644 /run/vps-cd/vps-setup.service /etc/systemd/system/", "systemctl enable vps-setup.service", "- sync", "eject ", "systemctl start --no-block vps-setup.service"} {
		next := strings.Index(commands, want)
		if next <= at {
			t.Errorf("%q is missing, or too early", want)
		}
		at = next
	}
	if !bytes.Contains(setupUnit, []byte("\nExecStart=/bin/sh /var/lib/vps-setup/first-boot.sh\n")) {
		t.Error("the unit runs something else")
	}
}
