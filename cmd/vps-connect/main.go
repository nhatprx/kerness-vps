// Command vps-connect makes the dashboard available at http://localhost:8787 on the owner's computers.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"vps-control/internal/tunnel"
)

const usage = `Cách dùng:
  vps-connect install FILE_KHÓA.conf   chạy ngầm mỗi khi mở máy
  vps-connect install                  cập nhật bản đã cài bằng chương trình này
  vps-connect uninstall                gỡ
  vps-connect FILE_KHÓA.conf           chỉ chạy tới khi đóng cửa sổ này`

const dashboard = "http://" + tunnel.LocalHost

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Printf("Lỗi: %v", err)
		pause()
		os.Exit(1)
	}
}

func run(args []string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	switch {
	case len(args) == 0 && runtime.GOOS == "windows": // a double click
		self, err := os.Executable()
		if err != nil {
			return err
		}
		key := filepath.Join(filepath.Dir(self), "windows.conf")
		if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
			return update(ctx)
		}
		return installAndOpen(ctx, key)
	case len(args) == 2 && args[0] == "install":
		return installAndOpen(ctx, args[1])
	case len(args) == 1 && args[0] == "install":
		return update(ctx)
	case len(args) == 1 && args[0] == "uninstall":
		return uninstall()
	case len(args) == 2 && args[0] == "background": // what install sets up
		return background(ctx, args[1])
	case len(args) == 1:
		return connect(ctx, args[0], func() {
			fmt.Printf("Đã kết nối. Mở %s (giữ cửa sổ này, Ctrl+C để ngắt)\n", dashboard)
			openBrowser()
		})
	}
	return errors.New(usage)
}

// programFiles is where install puts the program, the key and the log, private to this user.
func programFiles() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "VPS Control"), err
}

const (
	installedKey = "device.conf"
	installedLog = "vps-connect.log"
)

// update installs this program over the one that is there, and keeps the key.
func update(ctx context.Context) error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	return installAndOpen(ctx, filepath.Join(dir, installedKey))
}

func installAndOpen(ctx context.Context, keyFile string) error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	if _, err := tunnel.ParseClient(string(raw)); err != nil {
		return err
	}
	if err := stopBackground(); err != nil {
		return err
	}
	if answers(ctx, 0) {
		return fmt.Errorf("cổng %s đang được dùng. Hãy đóng cửa sổ vps-connect đang chạy rồi thử lại", tunnel.LocalHost)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	installed := filepath.Join(dir, "vps-connect"+filepath.Ext(self))
	if installed != self {
		// A new file instead of new content: macOS refuses to run a program that was changed in place.
		if err := errors.Join(os.WriteFile(installed+".new", program, 0o700), os.Rename(installed+".new", installed)); err != nil {
			return err
		}
	}
	key := filepath.Join(dir, installedKey)
	if err := os.WriteFile(key, raw, 0o600); err != nil {
		return err
	}
	if err := startBackground(installed, key, filepath.Join(dir, installedLog)); err != nil {
		return err
	}
	fmt.Println("Đang kết nối tới VPS…")
	if !answers(ctx, 40*time.Second) {
		return fmt.Errorf("đã cài, nhưng VPS chưa trả lời. Chương trình vẫn tiếp tục thử. Khi có kết nối, mở %s", dashboard)
	}
	fmt.Printf("Xong. Từ nay chỉ cần mở %s\n", dashboard)
	if keyFile != key {
		fmt.Printf("Khóa đã được chép vào %s, hãy xóa file %s\n", dir, keyFile)
	}
	openBrowser()
	return nil
}

func uninstall() error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	if err := errors.Join(stopBackground(), forgetBackground()); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// answers waits until the dashboard can be used on this computer.
func answers(ctx context.Context, wait time.Duration) bool {
	client := http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(wait); ; time.Sleep(500 * time.Millisecond) {
		if res, err := client.Get(dashboard); err == nil {
			res.Body.Close()
			return res.StatusCode == http.StatusOK
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return false
		}
	}
}

// openBrowser is a convenience: when it fails, the address is on the screen.
func openBrowser() {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", dashboard).Run()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", dashboard).Run()
	}
}

// pause keeps a double-clicked window open on Windows, or nobody could read the message.
func pause() {
	if runtime.GOOS == "windows" {
		fmt.Print("Nhấn Enter để đóng.")
		fmt.Scanln()
	}
}
