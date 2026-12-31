package machine

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCommandOfQEMU(t *testing.T) {
	s := Settings{Name: "vps", Folder: t.TempDir(), Hypervisor: "/usr/bin/qemu-system-x86_64"}
	disk, cd := s.path("disk.raw"), s.path("seed.iso")
	start := []string{"-machine", "q35"}
	middle := []string{
		"-accel", "kvm", "-cpu", "host", "-name", "vps", "-smp", "3", "-m", "8G", "-nodefaults", "-no-user-config", "-display", "none",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-drive", "if=none,id=disk,file=" + disk + ",format=raw,discard=unmap,detect-zeroes=unmap", "-device", "virtio-blk-pci,drive=disk,bootindex=1",
	}
	seed := []string{"-drive", "if=none,id=seed,file=" + cd + ",format=raw,readonly=on", "-device", "virtio-blk-pci,drive=seed"}
	end := []string{
		"-netdev", "stream,id=net,server=off,addr.type=fd,addr.str=3", "-device", "virtio-net-pci,netdev=net,mac=52:54:00:4d:01:01",
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-device", "virtio-rng-pci",
		"-device", "virtio-serial-pci", "-chardev", "socket,id=con,path=/run/vps-host/vps/tty.sock,server=on,wait=off", "-device", "virtconsole,chardev=con",
		"-qmp", "unix:/run/vps-host/vps/qmp.sock,server=on,wait=off",
	}
	same(t, qemu{}.args(s, Share{3, 8}, "/run/vps-host/vps"), slices.Concat(start, middle, end))
	if err := os.WriteFile(cd, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	same(t, qemu{}.args(s, Share{3, 8}, "/run/vps-host/vps"), slices.Concat(start, middle, seed, end))

	s.Firmware = "/usr/share/qemu-efi-aarch64/QEMU_EFI.fd"
	arm := []string{"-machine", "virt,gic-version=host", "-bios", "/usr/share/qemu-efi-aarch64/QEMU_EFI.fd"}
	same(t, qemu{}.args(s, Share{3, 8}, "/run/vps-host/vps"), slices.Concat(arm, middle, seed, end))
}

func TestCommaInAPathForQEMU(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "a,b")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	s := Settings{Name: "vps", Folder: folder}
	if err := os.WriteFile(s.path("seed.iso"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(qemu{}.args(s, Share{1, 1}, "/run/c,d"), " ")
	for _, want := range []string{"a,,b", "path=/run/c,,d/tty.sock,server", "unix:/run/c,,d/qmp.sock,server"} {
		if !strings.Contains(args, want) {
			t.Error("missing", want, "in", args)
		}
	}
	if strings.Contains(args, "a,b") || strings.Contains(args, "c,d") {
		t.Error("QEMU would cut a path in", args)
	}
}

func TestCommandOfVfkit(t *testing.T) {
	s := Settings{Name: "vps", Folder: filepath.Join(t.TempDir(), "VPS Control")}
	if err := os.MkdirAll(s.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	start := []string{
		"--cpus", "3", "--memory", "8192", "--bootloader", "efi,variable-store=" + s.path("efi") + ",create",
		"--restful-uri", "unix:///var/run/vps-control/vps/vfkit.sock", "--device", "virtio-blk,path=" + s.path("disk.raw"),
	}
	end := []string{
		"--device", "virtio-net,fd=3,mac=52:54:00:4d:01:01", "--device", "virtio-rng", "--device", "virtio-balloon", "--device", "virtio-serial,stdio",
	}
	same(t, vfkit{}.args(s, Share{3, 8}, "/var/run/vps-control/vps"), slices.Concat(start, end))
	if err := os.WriteFile(s.path("seed.iso"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	same(t, vfkit{}.args(s, Share{3, 8}, "/var/run/vps-control/vps"), slices.Concat(start, []string{"--device", "virtio-blk,path=" + s.path("seed.iso")}, end))
}

func TestTheArgumentOfTheDiskIsInTheCommand(t *testing.T) { // otherwise an old virtual machine is never found
	s := Settings{Name: "vps", Folder: t.TempDir()}
	for _, h := range []hypervisor{qemu{}, vfkit{}} {
		if !slices.Contains(h.args(s, Share{1, 1}, "/run"), h.disk(s)) {
			t.Errorf("%T", h)
		}
	}
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLoad(t *testing.T) {
	folder := t.TempDir()
	file := filepath.Join(folder, "vps.json")
	good := Settings{Name: "vps", Port: 51820, Folder: folder, Hypervisor: filepath.Join(folder, "qemu"), LimitCPU: 4, LimitMemoryGB: 8}
	if err := write(file, good); err != nil {
		t.Fatal(err)
	}
	good.file = file
	got, err := Load(file)
	if err != nil || got != good {
		t.Error(got, err)
	}
	lower := good
	lower.LimitMemoryGB = 6
	if err := write(file, lower); err != nil {
		t.Fatal(err)
	}
	if got.allows(Share{2, 7}) != nil || got.latest().allows(Share{2, 7}) == nil || got.latest().allows(Share{2, 6}) != nil {
		t.Error("the limit of this moment does not count")
	}
	for what, change := range map[string]func(*Settings){
		"name":     func(s *Settings) { s.Name = "../vps" },
		"port":     func(s *Settings) { s.Port = 0 },
		"folder":   func(s *Settings) { s.Folder = "vps" },
		"program":  func(s *Settings) { s.Hypervisor = "qemu" },
		"firmware": func(s *Settings) { s.Firmware = "efi" },
		"limits":   func(s *Settings) { s.LimitMemoryGB = 0 },
	} {
		bad := good
		change(&bad)
		if err := write(file, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(file); err == nil {
			t.Error("a wrong", what, "was taken")
		}
	}
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil {
		t.Error("half a file was taken")
	}
}

func TestShareOnTheDisk(t *testing.T) {
	s := Settings{Folder: t.TempDir(), LimitCPU: 6, LimitMemoryGB: 10}
	for text, want := range map[string]Share{
		`{"cpu":3,"memoryGB":8}`:    {3, 8},
		`{"cpu":99,"memoryGB":999}`: {6, 10}, // the file belongs to the user of QEMU, the limits do not
		`{"cpu":-1,"memoryGB":8}`:   {2, 4},
		`{`:                         {2, 4},
	} {
		if err := os.WriteFile(s.path("share.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.share(); got != want {
			t.Error(text, got)
		}
	}
	if got, err := (Settings{Folder: t.TempDir(), LimitCPU: 1, LimitMemoryGB: 3}).share(); got != (Share{1, 3}) || err == nil {
		t.Error("without a file:", got, err)
	}
}

func TestMute(t *testing.T) {
	text := "boot\r\nvps login: @@vps ready 10.213.76.2\r\nroot\r\n@@vps step One\n@@ mine @@vp\n@@@vps x\nend@"
	want := "boot\r\nvps login: root\r\n@@ mine @@vp\n@end"
	for size := 1; size <= len(text); size++ { // however the text is cut
		var m mute
		var got []byte
		for part := range slices.Chunk([]byte(text), size) {
			got = append(got, m.pass(part)...)
		}
		if string(got) != want || string(m.held) != "@" {
			t.Fatalf("in pieces of %d: %q, %q", size, got, m.held)
		}
	}
}

func TestHistory(t *testing.T) {
	var h history
	h.add([]byte("first"))
	text, at, more := h.since(0)
	if string(text) != "first" {
		t.Error(string(text))
	}
	h.add([]byte("second"))
	select {
	case <-more:
	default:
		t.Error("nobody said that there is more")
	}
	if text, _, _ := h.since(at); string(text) != "second" {
		t.Error(string(text))
	}
	line := bytes.Repeat([]byte("x"), 999)
	for range 1000 {
		h.add(line)
	}
	h.add([]byte("last"))
	if text, _, _ := h.since(at); len(text) != keptText || !bytes.HasSuffix(text, []byte("xlast")) {
		t.Errorf("%d bytes", len(text))
	}
	if cap(h.text) > 5*keptText {
		t.Error("it holds", cap(h.text))
	}
}

func TestQuietConsoleShowsALonelyAt(t *testing.T) {
	c := newConsole(viewerWithin)
	c.Write([]byte("mail: me@"))
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if text, _, _ := c.quiet.since(0); string(text) == "mail: me@" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%q", text)
		}
	}
}

func TestLogFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vps.log")
	if err := os.WriteFile(path, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	line := append(bytes.Repeat([]byte("x"), 1<<20-1), '\n')
	for range 12 {
		if _, err := l.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]int64{path: 3 << 20, path + ".old": 5 << 20} {
		if info, err := os.Stat(name); err != nil || info.Size() != want {
			t.Error(name, info, err)
		}
	}
}
