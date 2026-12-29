//go:build windows

package main

import (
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

	setupWithin   = 40 * time.Minute // inside the VPS; mostly downloads
	connectWithin = 2 * time.Minute
)

func (in installer) install(ctx context.Context, p plan, f facts) error {
	folder := filepath.Join(in.dir, p.Name)
	// Left over from a try that failed: there is no virtual machine with this name.
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		return err
	}
	image, disk, cd := filepath.Join(in.dir, "ubuntu.img"), filepath.Join(folder, "ubuntu.vhd"), filepath.Join(folder, "setup.iso")
	defer os.Remove(cd) // has the private key of the VPS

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
	seed, err := setup.NewSeed(p.PasswordHash, programs)
	if err != nil {
		return err
	}
	if err := os.WriteFile(cd, seed.CD, 0o600); err != nil {
		return err
	}
	pipe := `\\.\pipe\vps-setup-` + p.Name
	memory := f.memoryGB()
	if err := in.do(ctx, request{
		Action: "create", Name: p.Name, Folder: folder, Image: disk, CD: cd, Pipe: pipe, MAC: usualMAC,
		CPU: max(2, f.Threads-4), MinGB: 2, StartupGB: min(4, memory/2), MaxGB: max(4, memory-max(8, memory/4)),
		DiskGB: int(f.FreeDisk / gigabyte * 4 / 5),
	}, nil); err != nil {
		return err
	}
	if err := os.Remove(disk); err != nil {
		return err
	}
	vm := agent.HyperV{PowerShell: in.powerShell, Script: filepath.Join(in.dir, "hyperv.ps1"), VMName: p.Name}
	if err := os.WriteFile(vm.Script, agent.Script, 0o600); err != nil {
		return err
	}
	if _, err := vm.JoinHomeNetwork(ctx); err != nil {
		fmt.Println("  Chưa đưa được VPS ra mạng nhà, chỉ máy này vào được VPS:", err)
	}

	fmt.Println("\n3/4 Cài đặt bên trong VPS, mất 5 đến 15 phút")
	if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
		return err
	}
	address, err := follow(pipe)
	if err != nil {
		return fmt.Errorf("%w\n\nMuốn thử lại từ đầu, hãy xóa VPS này bằng:\n%s", err, removeCommand(p.Name))
	}
	if err := in.do(ctx, request{Action: "eject", Name: p.Name}, nil); err != nil {
		return err
	}
	fmt.Println("  VPS đang chạy ở", address)
	if p.isTrial() {
		return in.tryOut(ctx, p, seed, address)
	}

	fmt.Println("\n4/4 Cài chương trình trên Windows")
	if err := in.do(ctx, request{Action: "awake"}, nil); err != nil {
		fmt.Println("  Chưa tắt được chế độ ngủ của Windows. Khi Windows ngủ thì VPS cũng ngừng:", err)
	}
	if err := in.runAgent(p, seed.Agent.At(address).String()); err != nil {
		return err
	}
	if err := openConnect(ctx, seed.Windows.At(address).String()); err != nil {
		return err
	}
	fmt.Println("\nXong. Dashboard ở http://" + tunnel.LocalHost)
	fmt.Println("Thêm máy Mac hoặc điện thoại: trang Thiết bị, nút Thêm thiết bị.")
	fmt.Printf("Muốn vào từ ngoài: modem giữ IP %s cho VPS và chuyển cổng UDP %d tới đó.\n", address, tunnel.Port)
	return nil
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
	for _, name := range []string{"vps-control", "install.sh", "vps-control.service", "vps-control-firewall.service", "vps-control-web.service"} {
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
	client := http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(connectWithin); time.Now().Before(deadline); time.Sleep(time.Second) {
		if res, err := client.Get("http://" + tunnel.LocalHost); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				time.Sleep(3 * time.Second) // until it has opened the browser and let go of its files
				return nil
			}
		}
	}
	return errors.New("VPS đã chạy nhưng máy này chưa kết nối được. Hãy chạy lại dòng lệnh cài đặt")
}

// tryOut proves that a trial VPS works, without touching the programs that belong to the main one.
func (in installer) tryOut(ctx context.Context, p plan, seed setup.Seed, address netip.Addr) error {
	path := filepath.Join(in.dir, p.Name, "windows.conf")
	if err := os.WriteFile(path, []byte(seed.Windows.At(address).String()), 0o600); err != nil {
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
	fmt.Printf("\nXong. Bộ cài chạy tốt trên máy này: đã kết nối được dashboard của %s.\nXóa VPS thử này bằng:\n%s\n", p.Name, removeCommand(p.Name))
	return nil
}

func (in installer) update(p plan) error {
	if p.isTrial() {
		return fmt.Errorf("đã có máy ảo tên %s", p.Name)
	}
	installed, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(installed, "VPS Agent", "agent.conf")); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("đã có máy ảo tên %s nhưng chưa cài xong. Muốn làm lại từ đầu, xóa nó bằng:\n%s", p.Name, removeCommand(p.Name))
	}
	fmt.Println("\nMáy này đã có VPS. Đang cập nhật các chương trình trên Windows, VPS giữ nguyên.")
	if err := in.runAgent(p, ""); err != nil {
		return err
	}
	return openConnect(context.Background(), "")
}
