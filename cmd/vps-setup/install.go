//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"vps-control/internal/agent"
	"vps-control/internal/setup"
	"vps-control/internal/tunnel"
)

const (
	sizeOfAttributes = unsafe.Sizeof(windows.SecurityAttributes{})

	setupWithin   = time.Hour // inside the VPS; mostly downloads
	connectWithin = 2 * time.Minute
)

// Files that an installation keeps until it is complete, so that it can be continued. Without these keys
// nobody gets into the VPS.
const (
	windowsKey  = "windows.conf"
	agentKey    = "agent.conf"
	addressFile = "address"
)

func (in installer) folder(p plan) string { return filepath.Join(in.dir, p.Name) }

// key is apart from the folder of the virtual machine, which Hyper-V's machines can read.
func (in installer) key(p plan, file string) string {
	return filepath.Join(in.dir, "keys-"+p.Name, file)
}

func pipeOf(p plan) string { return `\\.\pipe\vps-setup-` + p.Name }

// install makes the virtual machine. finish does the rest.
func (in installer) install(ctx context.Context, p plan, f facts) error {
	folder := in.folder(p)
	// The keys are only there while an installation is not complete. Without them this disk is a VPS that somebody used.
	if _, err := os.Stat(filepath.Join(folder, "disk.vhdx")); err == nil {
		if _, err := os.Stat(in.key(p, "")); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("Hyper-V không có máy ảo tên %s, nhưng ổ đĩa của nó vẫn còn ở %s. Bộ cài không ghi đè để tránh mất dữ liệu. Nếu bạn đã đổi tên máy ảo, hãy đổi lại. Nếu không cần dữ liệu đó nữa, hãy xóa thư mục này rồi chạy lại", p.Name, folder)
		}
	}
	// Left over from a try that failed: there is no virtual machine with this name.
	if err := errors.Join(os.RemoveAll(folder), os.RemoveAll(in.key(p, ""))); err != nil {
		return err
	}
	// S-1-5-83-0 stands for the virtual machines themselves.
	if err := errors.Join(privateDir(folder, "(A;OICI;GRGWGX;;;S-1-5-83-0)"), os.Mkdir(in.key(p, ""), 0o700)); err != nil {
		return err
	}
	image, disk, cd := filepath.Join(in.dir, "ubuntu.img"), filepath.Join(folder, "ubuntu.vhd"), in.cd(p)

	fmt.Println("\n1/4 Tải Ubuntu từ trang chính thức")
	if err := setup.Download(ctx, image, percent()); err != nil {
		return err
	}
	fmt.Println("\n2/4 Tạo máy ảo")
	if err := writeDisk(image, disk); err != nil {
		return err
	}
	programs, err := programsForVPS()
	if err != nil {
		return err
	}
	seed, err := setup.NewSeed(in.dir, p.PasswordHash, programs)
	if err != nil {
		return err
	}
	if err := os.WriteFile(cd, seed.CD, 0o600); err != nil {
		return err
	}
	memory := f.memoryGB()
	r := request{
		Action: "create", Name: p.Name, Folder: folder, Image: disk, CD: cd, Pipe: pipeOf(p), MAC: usualMAC, AutoStart: "Start",
		CPU: max(2, f.Threads-4), MinGB: 2, StartupGB: min(4, memory/2), MaxGB: max(4, memory-max(8, memory/4)),
		DiskGB: int(f.FreeDisk / gigabyte * 4 / 5),
	}
	if p.isTrial() { // leaves enough for the main one
		r.CPU, r.StartupGB, r.MaxGB, r.DiskGB, r.AutoStart = 2, 2, 4, 40, "Nothing"
	}
	undo := func(err error) error {
		_ = in.do(ctx, request{Action: "remove", Name: p.Name, Folder: folder}, nil) // err says more
		return err
	}
	if err := in.do(ctx, r, nil); err != nil {
		return undo(err)
	}
	if !p.isTrial() {
		vm := agent.HyperV{PowerShell: in.powerShell, Script: filepath.Join(in.dir, "hyperv.ps1"), VMName: p.Name}
		if err := os.WriteFile(vm.Script, agent.Script, 0o600); err != nil {
			return undo(err)
		}
		if _, err := vm.JoinHomeNetwork(ctx); err != nil {
			return undo(fmt.Errorf("đưa VPS ra mạng nhà: %w", err))
		}
	}
	err = errors.Join(
		os.WriteFile(in.key(p, agentKey), []byte(seed.Agent.String()), 0o600),
		os.WriteFile(in.key(p, windowsKey), []byte(seed.Windows.String()), 0o600))
	if err != nil {
		return undo(err)
	}
	if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
		return undo(err)
	}
	if err := os.Remove(disk); err != nil {
		fmt.Println("  Chưa xóa được file tạm:", err)
	}
	return in.finish(ctx, p)
}

func (in installer) cd(p plan) string { return filepath.Join(in.folder(p), "setup.iso") }

// finish may run again after it failed, and then goes on where it stopped.
func (in installer) finish(ctx context.Context, p plan) error {
	fmt.Println("\n3/4 Cài đặt bên trong VPS, mất 5 đến 15 phút")
	address, err := in.address(p)
	if err != nil {
		return err
	}
	fmt.Println("  VPS đang chạy ở", address)
	if _, err := os.Stat(in.cd(p)); err == nil {
		// The CD has the private key of the VPS.
		if err := errors.Join(in.do(ctx, request{Action: "eject", Name: p.Name}, nil), os.Remove(in.cd(p))); err != nil {
			fmt.Println("  Chưa bỏ được đĩa cài đặt:", err)
		}
	}
	windowsClient, err := in.client(p, windowsKey, address)
	if err != nil {
		return err
	}
	if p.isTrial() {
		if err := tryOut(ctx, in.key(p, "trial.conf"), windowsClient); err != nil {
			return err
		}
		fmt.Printf("\nXong. Bộ cài chạy tốt trên máy này: đã kết nối được dashboard của %s.\nXóa VPS thử này bằng:\n%s\n", p.Name, removeCommand(p.Name))
		return os.RemoveAll(in.key(p, ""))
	}

	fmt.Println("\n4/4 Cài chương trình trên Windows")
	if err := in.do(ctx, request{Action: "awake"}, nil); err != nil {
		fmt.Println("  Chưa tắt được chế độ ngủ của Windows. Khi Windows ngủ thì VPS cũng ngừng:", err)
	}
	agentClient, err := in.client(p, agentKey, address)
	if err != nil {
		return err
	}
	// One failing is no reason to leave out the other.
	if err := errors.Join(in.runAgent(p, agentClient.String()), openConnect(ctx, windowsClient.String())); err != nil {
		return fmt.Errorf("%w\n\nVPS đã cài xong và khóa vẫn được giữ. Chạy lại dòng lệnh cài đặt để làm tiếp", err)
	}
	fmt.Println("\nXong. Dashboard ở http://" + tunnel.LocalHost)
	fmt.Println("Thêm máy Mac hoặc điện thoại: trang Devices, nút Add device.")
	fmt.Printf("Muốn vào từ ngoài: modem giữ IP %s cho VPS và chuyển cổng UDP %d tới đó.\n", address, tunnel.Port)
	return os.RemoveAll(in.key(p, ""))
}

// address waits until the VPS is ready, unless an earlier try got that far.
func (in installer) address(p plan) (netip.Addr, error) {
	if raw, err := os.ReadFile(in.key(p, addressFile)); err == nil {
		return netip.ParseAddr(string(raw))
	}
	ip, err := follow(pipeOf(p))
	if err != nil {
		return ip, fmt.Errorf("%w\n\nChạy lại dòng lệnh cài đặt để nghe tiếp. Muốn làm lại từ đầu thì xóa VPS này trước, bằng:\n%s", err, removeCommand(p.Name))
	}
	return ip, os.WriteFile(in.key(p, addressFile), []byte(ip.String()), 0o600)
}

func (in installer) client(p plan, file string, address netip.Addr) (tunnel.Client, error) {
	raw, err := os.ReadFile(in.key(p, file))
	if err != nil {
		return tunnel.Client{}, err
	}
	client, err := tunnel.ParseClient(string(raw))
	return client.At(address), err
}

func writeDisk(image, disk string) error {
	in, err := os.Open(image)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(disk)
	if err != nil {
		return err
	}
	if err := errors.Join(setup.WriteVHD(in, out, percent()), out.Close()); err != nil {
		return err
	}
	fmt.Println()
	return nil
}

func programsForVPS() (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, name := range []string{"vps-control", "install.sh", "vps-control.service", "vps-control-firewall.service", "vps-control-web.service", "vps-control-sites.service", "vps-control-copy.service", "vps-control-storage.service", "vps-control-pool.service"} {
		raw, err := payload.ReadFile("payload/" + name)
		if err != nil {
			return nil, err
		}
		files[name] = raw
	}
	return files, nil
}

// follow shows what the VPS reports over its serial port, which Hyper-V offers as a named pipe.
func follow(pipe string) (netip.Addr, error) {
	var serial *os.File
	var err error
	for range 60 {
		if serial, err = os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return netip.Addr{}, fmt.Errorf("nghe VPS: %w", err)
	}
	defer serial.Close()
	type result struct {
		ip  netip.Addr
		err error
	}
	done := make(chan result, 1)
	go func() {
		ip, err := setup.Follow(serial, func(step string) { fmt.Println("  " + step + "…") })
		done <- result{ip, err}
	}()
	select {
	case r := <-done:
		return r.ip, r.err
	case <-time.After(setupWithin):
		return netip.Addr{}, errors.New("VPS cài quá lâu mà chưa xong")
	}
}

// percent prints progress on one line.
func percent() func(done, total int64) {
	last := int64(-1)
	return func(done, total int64) {
		if total <= 0 {
			return
		}
		if now := done * 100 / total; now != last {
			last = now
			fmt.Printf("\r  %d%%", now)
		}
	}
}

// runAgent runs the agent's own installer. Without a key it updates the agent that is there.
func (in installer) runAgent(p plan, key string) error {
	dir, err := os.MkdirTemp(in.dir, "agent-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := unpack("vps-agent.exe", dir)
	if err != nil {
		return err
	}
	if key != "" {
		if err := os.WriteFile(filepath.Join(dir, "agent.conf"), []byte(key), 0o600); err != nil {
			return err
		}
	}
	cmd := exec.Command(program, "-no-wait", "-vm", p.Name)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cài VPS Agent: %w", err)
	}
	return nil
}

func unpack(name, dir string) (string, error) {
	raw, err := payload.ReadFile("payload/" + name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, raw, 0o700)
}

// openConnect installs vps-connect for the user at the screen. Going through Explorer sheds the administrator rights.
func openConnect(ctx context.Context, key string) error {
	dir, err := os.MkdirTemp("", "vps-connect-") // in the user's own profile
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := unpack("vps-connect.exe", dir)
	if err != nil {
		return err
	}
	if key != "" {
		if err := os.WriteFile(filepath.Join(dir, "windows.conf"), []byte(key), 0o600); err != nil {
			return err
		}
	}
	_ = exec.Command("explorer.exe", program).Run() // reports failure even when it worked
	installed, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	installed = filepath.Join(installed, "VPS Control", "vps-connect.exe")
	client := http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(connectWithin); time.Now().Before(deadline); time.Sleep(time.Second) {
		if !sameFile(program, installed) { // an older one may still be answering
			continue
		}
		if res, err := client.Get("http://" + tunnel.LocalHost); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				time.Sleep(3 * time.Second) // until it has opened the browser and let go of its files
				return nil
			}
		}
	}
	return errors.New("VPS đã chạy nhưng máy này chưa kết nối được")
}

func sameFile(a, b string) bool {
	one, err1 := os.ReadFile(a)
	other, err2 := os.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(one, other)
}

// tryOut proves that a trial VPS works, without touching the programs that belong to the main one.
func tryOut(ctx context.Context, path string, client tunnel.Client) error {
	if err := os.WriteFile(path, []byte(client.String()), 0o600); err != nil {
		return err
	}
	key, err := tunnel.OpenKeyFile(path)
	if err != nil {
		return err
	}
	conn, err := key.Connect(ctx)
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}

func agentDir() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "VPS Agent"), err
}

// removeAgent takes away the agent of a VPS that is gone.
func removeAgent() error {
	dir, err := agentDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "agent.conf")); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	temp, err := os.MkdirTemp(filepath.Dir(dir), "vps-agent-") // a program cannot delete its own file
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	program, err := unpack("vps-agent.exe", temp)
	if err != nil {
		return err
	}
	cmd := exec.Command(program, "-no-wait", "-uninstall")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func (in installer) update(ctx context.Context, p plan) error {
	if p.isTrial() {
		return fmt.Errorf("đã có máy ảo tên %s. Xóa nó bằng:\n%s", p.Name, removeCommand(p.Name))
	}
	dir, err := agentDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, agentKey)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("đã có máy ảo tên %s nhưng bộ cài không có khóa của nó. Muốn làm lại từ đầu, xóa nó bằng:\n%s", p.Name, removeCommand(p.Name))
	}
	fmt.Println("\nMáy này đã có VPS. Đang cập nhật các chương trình trên Windows, VPS giữ nguyên.")
	return errors.Join(in.runAgent(p, ""), openConnect(ctx, ""))
}
