//go:build linux || darwin

package machine

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// supervise is what the test program does in place of a supervisor: it has a "virtual machine", and says which.
func supervise() {
	vm := exec.Command("sleep", "60")
	vm.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := vm.Start(); err != nil {
		panic(err)
	}
	go vm.Wait()
	guard(vm.Process.Pid)
	fmt.Println(vm.Process.Pid)
	select {}
}

func lives(pid int) bool {
	state, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	text := strings.TrimSpace(string(state))
	return text != "" && !strings.HasPrefix(text, "Z") // in a container, nobody may take note of its end
}

func TestTheVirtualMachineEndsWithItsSupervisor(t *testing.T) {
	supervisor := exec.Command(os.Args[0], "-supervise")
	supervisor.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := supervisor.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || !lives(pid) {
		t.Fatal(line, err)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	time.Sleep(200 * time.Millisecond)
	if !lives(pid) {
		t.Fatal("it was ended too early")
	}
	// As launchd does it: everything in the group of the program.
	if err := syscall.Kill(-supervisor.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = supervisor.Wait()
	for end := time.Now().Add(10 * time.Second); lives(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the virtual machine goes on without its supervisor")
		}
	}
}

// When the virtual machine has ended, its number can belong to another process.
func TestTheGuardLeavesOthersAlone(t *testing.T) {
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	guard(other.Process.Pid)()
	time.Sleep(200 * time.Millisecond)
	if !lives(other.Process.Pid) {
		t.Error("the guard ended a process that is not the virtual machine")
	}
}

func TestLastWordsAreInTheLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vps.log")
	crash := exec.Command(os.Args[0], "-crash", path)
	if err := crash.Run(); err == nil {
		t.Fatal("it did not crash")
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "this is a test") {
		t.Errorf("%q", raw)
	}
}
