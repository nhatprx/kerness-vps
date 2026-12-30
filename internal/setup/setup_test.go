package setup

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/config"
	"vps-control/internal/tunnel"
)

type memoryDisk struct{ data []byte }

func (d *memoryDisk) Truncate(n int64) error { d.data = make([]byte, n); return nil }
func (d *memoryDisk) WriteAt(p []byte, at int64) (int, error) {
	if need := int(at) + len(p); need > len(d.data) {
		d.data = append(d.data, make([]byte, need-len(d.data))...)
	}
	return copy(d.data[at:], p), nil
}

// An image with one plain, one compressed, one zero and one missing cluster.
func TestWriteDisk(t *testing.T) {
	const cluster = 1 << 16
	image := make([]byte, 5*cluster)
	be := binary.BigEndian
	be.PutUint32(image[0:], 0x514649fb)
	be.PutUint32(image[4:], 3)
	be.PutUint32(image[20:], 16)
	be.PutUint64(image[24:], 4*cluster)
	be.PutUint32(image[36:], 1)
	be.PutUint64(image[40:], cluster)
	be.PutUint64(image[cluster:], 2*cluster|1<<63)
	plain, packed := bytes.Repeat([]byte("plain..."), cluster/8), bytes.Repeat([]byte("packed.."), cluster/8)
	copy(image[3*cluster:], plain)
	var small bytes.Buffer
	w, _ := flate.NewWriter(&small, 9)
	w.Write(packed)
	w.Close()
	const at = 4*cluster + 700 // compressed clusters start anywhere
	copy(image[at:], small.Bytes())
	sectors := uint64((at%512+small.Len()+511)/512 - 1)
	be.PutUint64(image[2*cluster:], 3*cluster|1<<63)
	be.PutUint64(image[2*cluster+8:], 1<<62|sectors<<54|at)
	be.PutUint64(image[2*cluster+16:], 1)

	disk := &memoryDisk{}
	if err := WriteVHD(bytes.NewReader(image), disk, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if len(disk.data) != megabyte+512 || string(disk.data[megabyte:][:8]) != "conectix" {
		t.Fatalf("%d bytes, footer %q", len(disk.data), disk.data[megabyte:][:8])
	}
	want := append(append(append([]byte{}, plain...), packed...), make([]byte, megabyte-2*cluster)...)
	if !bytes.Equal(disk.data[:megabyte], want) {
		t.Error("wrong content")
	}
	raw := &memoryDisk{}
	if err := WriteRaw(bytes.NewReader(image), raw, func(int64, int64) {}); err != nil || !bytes.Equal(raw.data, want) {
		t.Errorf("raw disk: %d bytes, %v", len(raw.data), err)
	}
	be.PutUint64(image[72:], 1<<2) // data in another file
	if err := WriteVHD(bytes.NewReader(image), disk, func(int64, int64) {}); err == nil {
		t.Error("accepted an image that it cannot read")
	}
}

func TestSeed(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 3*sector+5)
	root, err := HashRoot("a password")
	if err != nil || !strings.HasPrefix(root, "$2a$12$") {
		t.Fatal(err)
	}
	for _, bad := range []Server{
		{Name: "Bad name", RootHash: root}, {Name: "-x", RootHash: root}, {Name: "x\nruncmd:", RootHash: root}, {Name: "box", RootHash: "x\"}"}, {Name: "box"},
		{Name: "box", RootHash: root, HostKey: "ssh-ed25519 AAAA"},
		{Name: "box", RootHash: root, Computer: netip.MustParseAddr("10.213.76.1")},
	} {
		if _, err := NewSeed(t.TempDir(), bad, nil); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl the host"
	seed, err := NewSeed(t.TempDir(), Server{Name: "box-1", PasswordHash: "a hash", RootHash: root, HostKey: key}, map[string][]byte{"vps-control-firewall.service": []byte("unit"), "vps-control": big})
	if err != nil {
		t.Fatal(err)
	}
	if seed.Windows.PrivateKey == seed.Agent.PrivateKey || seed.Windows.ServerKey != seed.Agent.ServerKey {
		t.Error("wrong keys")
	}
	read := readCD(t, seed.CD)
	if !bytes.Equal(read["vps-control"], big) || !bytes.HasPrefix(read["user-data"], []byte("#cloud-config\n")) || len(read) != 8 {
		t.Errorf("%d files", len(read))
	}
	if text := string(read["user-data"]); !strings.Contains(text, "\nhostname: box-1\n") || !strings.Contains(text, `password: "`+root+`"`) || strings.Contains(text, "@") {
		t.Errorf("user-data:\n%s", text)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), read["config.json"], 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := config.Load(dir); err != nil || c.PasswordHash != "a hash" || c.HostKey != key {
		t.Errorf("config %+v, %v", c, err)
	}
	// On Hyper-V the router gives the VPS an address, and the VPS finds its own.
	if tunnel := string(read["tunnel.json"]); !strings.Contains(tunnel, `"endpoint": ""`) || strings.Contains(tunnel, `"port"`) {
		t.Errorf("tunnel.json: %s", tunnel)
	}
}

// readCD returns the files that Linux finds on the CD.
func readCD(t *testing.T, cd []byte) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	if runtime.GOOS != "darwin" { // read here, so that the rest is tested everywhere. A Mac tells whether it is a CD at all
		number := func(at int) int { return int(binary.LittleEndian.Uint32(cd[at:])) }
		at := number(16*sector+156+2) * sector
		for size := int(cd[at]); size > 0; at, size = at+size, int(cd[at+size]) {
			if name, isFile := strings.CutSuffix(string(cd[at+33:][:cd[at+32]]), ";1"); isFile {
				files[strings.ToLower(name)] = cd[number(at+2)*sector:][:number(at+10)]
			}
		}
		return files
	}
	dir := t.TempDir()
	file, mount := filepath.Join(dir, "seed.iso"), filepath.Join(dir, "cd")
	if err := os.WriteFile(file, cd, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, file).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	defer exec.Command("hdiutil", "detach", "-force", mount).Run()
	entries, err := os.ReadDir(mount)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range entries {
		files[strings.ToLower(f.Name())], _ = os.ReadFile(filepath.Join(mount, f.Name()))
	}
	return files
}

// On Linux and macOS the VPS has an address that only its computer knows. Devices call the computer, and must never be
// sent to the other one.
func TestSeedBehindAComputer(t *testing.T) {
	root, err := HashRoot("a password")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		port uint16
		want string
	}{{0, "192.0.2.5:51820"}, {51821, "192.0.2.5:51821"}} {
		seed, err := NewSeed(t.TempDir(), Server{Name: "web", RootHash: root, Port: tc.port, Computer: netip.MustParseAddr("192.0.2.5")}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, client := range map[string]tunnel.Client{"this computer": seed.Windows, "agent": seed.Agent} {
			if !slices.Equal(client.Endpoints, []string{tc.want}) {
				t.Errorf("%s calls %q, want %s", name, client.Endpoints, tc.want)
			}
		}
		read, dir := readCD(t, seed.CD), t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "tunnel.json"), read["tunnel.json"], 0o600); err != nil {
			t.Fatal(err)
		}
		state, err := tunnel.LoadState(dir)
		if err != nil || state.Endpoint != tc.want || state.Port != tc.port {
			t.Fatalf("in the VPS: %+v, %v; want %s", state, err, tc.want)
		}
		file, err := state.AddDevice("phone")
		if err != nil || !strings.Contains(file, tc.want) || strings.Contains(file, "10.213.76.") {
			t.Errorf("a new device: %v\n%s", err, file)
		}
		if got := string(read["network-config"]); got != networkConfig || !strings.Contains(got, CardAddress) || strings.Contains(got, "\t") {
			t.Errorf("network-config:\n%s", got)
		}
	}
	for system, want := range map[string]string{"windows": "windows", "linux": "linux", "darwin": "mac"} {
		if got := deviceName(system); got != want {
			t.Errorf("on %s the device is %q", system, got)
		}
	}
}

func TestCheckName(t *testing.T) {
	for name, ok := range map[string]bool{
		"vps": true, "a": true, "web-2": true, "keys": true, "my-keys-1": true, "agent7": true, strings.Repeat("a", 32): true,
		"": false, "-a": false, "a-": false, "Web": false, "a.b": false, "../a": false, "a\n": false, strings.Repeat("a", 33): false,
		"keys-vps": false, "drive-vps": false, "agent-new": false, "seed-1": false,
	} {
		if err := CheckName(name); (err == nil) != ok {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestImageFor(t *testing.T) {
	for processor, want := range map[string]string{
		"amd64": "ubuntu-26.04-server-cloudimg-amd64.img", "arm64": "ubuntu-26.04-server-cloudimg-arm64.img", "386": "", "riscv64": "",
	} {
		if got, err := imageFor(processor); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q, %v", processor, got, err)
		}
	}
}

// WireGuard is the only way in, and install.sh opens its port.
func TestFirstBootOpensNoPort(t *testing.T) {
	if !bytes.Contains(firstBoot, []byte("\nufw --force enable\n")) || bytes.Contains(firstBoot, []byte("ufw allow")) {
		t.Error("the firewall of a new VPS is off, or has another open port")
	}
}

func TestFollow(t *testing.T) {
	var steps []string
	step := func(s string) { steps = append(steps, s) }
	ip, err := Follow(strings.NewReader("[ 1.0] kernel\r\n@@vps step One\r\nnoise @@vps ready 192.168.1.8\r\n"), step)
	if err != nil || ip.String() != "192.168.1.8" || len(steps) != 1 || steps[0] != "One" {
		t.Errorf("%v, %v, %q", ip, err, steps)
	}
	for output, want := range map[string]string{"@@vps log no space left\n@@vps failed\n": "no space left", "cut off": "stopped"} {
		if _, err := Follow(strings.NewReader(output), step); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", output, err)
		}
	}
}

// The console of a VPS on Linux or macOS first repeats what it showed before. A failure in that is over when more follows.
func TestFollowForgetsAnOldFailure(t *testing.T) {
	before := goesOnWithin
	goesOnWithin = 200 * time.Millisecond
	t.Cleanup(func() { goesOnWithin = before })
	const old = "@@vps step One\n@@vps log old\n@@vps failed\n@@vps failed\n@@vps step Two\n"
	for says, want := range map[string]string{"@@vps ready 192.0.2.7\n": "", "@@vps log new\n@@vps failed\n": "new"} {
		console, vps := io.Pipe() // stays open, like the real one
		go func() {
			_, _ = io.WriteString(vps, old)
			time.Sleep(2 * goesOnWithin)
			_, _ = io.WriteString(vps, says)
		}()
		ip, err := Follow(console, func(string) {})
		if want == "" && (err != nil || ip.String() != "192.0.2.7") {
			t.Errorf("%v, %v", ip, err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "old")) {
			t.Errorf("the new failure: %v", err)
		}
		console.Close()
	}
}

// Without a CD, the same files and keys go to a computer that is the VPS itself. It is in the home network, so no address is
// in its settings, and both keys are for the same server.
func TestNewState(t *testing.T) {
	files, computer, agent, err := NewState(t.TempDir(), Server{PasswordHash: "a hash"})
	if err != nil || len(files) != 2 || computer.ServerKey != agent.ServerKey || computer.PrivateKey == agent.PrivateKey {
		t.Fatalf("%v, %v", files, err)
	}
	if !bytes.Contains(files["config.json"], []byte("a hash")) || bytes.Contains(files["tunnel.json"], []byte("vps.invalid")) {
		t.Errorf("%s", files)
	}
	if _, _, _, err := NewState(t.TempDir(), Server{HostKey: "no key"}); err == nil {
		t.Error("it takes anything for the key of this computer")
	}
}
