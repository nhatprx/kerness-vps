//go:build linux

package main

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Somebody who forgot the password may change their mind at the question after it.
func TestCtrlCEndsSetupAtTheAddress(t *testing.T) {
	if dir := os.Getenv("TEST_SETUP_IN"); dir != "" {
		os.Args = []string{"vps-control", "-data", dir, "setup"}
		main()
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCtrlCEndsSetupAtTheAddress$")
	cmd.Env = append(os.Environ(), "TEST_SETUP_IN="+dir)
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	defer in.Close()
	if _, err := io.WriteString(in, "long enough\nlong enough\n"); err != nil {
		t.Fatal(err)
	}
	said := ""
	for part := make([]byte, 1000); !strings.Contains(said, "Address of the VPS"); {
		n, err := out.Read(part)
		if said += string(part[:n]); err != nil {
			t.Fatalf("%v, after %s", err, said)
		}
	}
	time.Sleep(200 * time.Millisecond) // until it waits for the answer
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, out); _ = cmd.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("still running")
	}
	if files, _ := os.ReadDir(dir); len(files) > 0 {
		t.Errorf("saved %v", files)
	}
}
