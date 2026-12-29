package setup

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"vps-control/internal/config"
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
func TestWriteVHD(t *testing.T) {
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
	be.PutUint64(image[72:], 1<<2) // data in another file
	if err := WriteVHD(bytes.NewReader(image), disk, func(int64, int64) {}); err == nil {
		t.Error("accepted an image that it cannot read")
	}
}

func TestSeed(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 3*sector+5)
	root, err := HashRoot("a password")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Server{{"Bad name", "a hash", root}, {"-x", "a hash", root}, {"x\nruncmd:", "a hash", root}, {"box", "a hash", "x\"}"}, {"box", "a hash", ""}} {
		if _, err := NewSeed(t.TempDir(), bad, nil); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	seed, err := NewSeed(t.TempDir(), Server{"box-1", "a hash", root}, map[string][]byte{"vps-control-firewall.service": []byte("unit"), "vps-control": big})
	if err != nil {
		t.Fatal(err)
	}
	if seed.Windows.PrivateKey == seed.Agent.PrivateKey || seed.Windows.ServerKey != seed.Agent.ServerKey {
		t.Error("wrong keys")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("reading the CD needs hdiutil")
	}
	dir := t.TempDir()
	cd, mount := filepath.Join(dir, "seed.iso"), filepath.Join(dir, "cd")
	if err := os.WriteFile(cd, seed.CD, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, cd).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	defer exec.Command("hdiutil", "detach", "-force", mount).Run()
	files, err := os.ReadDir(mount)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string][]byte{}
	for _, f := range files {
		read[strings.ToLower(f.Name())], _ = os.ReadFile(filepath.Join(mount, f.Name()))
	}
	if !bytes.Equal(read["vps-control"], big) || !bytes.HasPrefix(read["user-data"], []byte("#cloud-config\n")) || len(read) != 7 {
		t.Errorf("%d files", len(read))
	}
	if text := string(read["user-data"]); !strings.Contains(text, "\nhostname: box-1\n") || !strings.Contains(text, `password: "`+root+`"`) || strings.Contains(text, "@") {
		t.Errorf("user-data:\n%s", text)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), read["config.json"], 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := config.Load(dir); err != nil || c.PasswordHash != "a hash" {
		t.Errorf("config %+v, %v", c, err)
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
	for _, output := range []string{"@@vps log no space left\n@@vps failed\n", "cut off"} {
		if _, err := Follow(strings.NewReader(output), step); err == nil {
			t.Errorf("%q: no error", output)
		}
	}
}
