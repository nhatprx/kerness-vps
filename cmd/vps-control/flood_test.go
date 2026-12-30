//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/config"
	"vps-control/internal/project"
	"vps-control/internal/tunnel"
)

// A stolen device has only its key. With thousands of connections that never end what they send, it must neither use up the
// memory of the dashboard nor keep the other devices out. This runs the whole program.
func TestOneDeviceCannotUseUpTheDashboard(t *testing.T) {
	if dir := os.Getenv("TEST_SERVE_IN"); dir != "" {
		os.Args = []string{"vps-control", "-data", dir, "serve"}
		main()
		return
	}
	if _, err := os.Stat(project.Socket); err == nil {
		t.Skip("the projects of this computer are real")
	}
	port, err := net.ListenPacket("udp", fmt.Sprint(":", tunnel.Port))
	if err != nil {
		t.Skip("another WireGuard is running: ", err)
	}
	port.Close()

	const password = "long enough"
	dir := t.TempDir()
	state, err := tunnel.LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := state.SetEndpoint("127.0.0.1")
	stolen, err1 := state.AddDevice("stolen")
	laptop, err2 := state.AddDevice("laptop")
	if err := errors.Join(endpoint, err1, err2, state.Save(), config.Save(dir, config.Config{PasswordHash: config.HashPassword(password)})); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestOneDeviceCannotUseUpTheDashboard$")
	cmd.Env = append(os.Environ(), "TEST_SERVE_IN="+dir, "HTTPS_PROXY=http://127.0.0.1:9") // so that it does not ask GitHub
	log, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if said, _ := os.ReadFile(log.Name()); t.Failed() {
			t.Logf("%.3000s", said)
		}
	}()
	owner, attacker := connectTo(t, laptop), connectTo(t, stolen)
	client := &http.Client{Transport: &http.Transport{DialContext: owner.Dial, DisableKeepAlives: true}, Timeout: 5 * time.Second}
	signIn := func() error {
		res, err := client.Post("http://"+tunnel.ServerIP.String()+"/api/login", "application/json", strings.NewReader(`{"password":"`+password+`"}`))
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return errors.New(res.Status)
		}
		return nil
	}
	if err := signIn(); err != nil {
		t.Fatal(err)
	}
	before := memoryOf(t, cmd.Process.Pid)

	const calls = 4000
	open, opened := slowBodies(t, attacker, calls)
	during := memoryOf(t, cmd.Process.Pid)
	t.Logf("%d of %d calls got in, %d are still open. Memory: %d MB before, %d MB during", opened, calls, open(), before>>20, during>>20)
	allowed := 50 << 20
	if hasRaceDetector() {
		allowed *= 8
	}
	if during-before > allowed {
		t.Errorf("one device took %d MB", (during-before)>>20)
	}
	if open() == 0 {
		t.Error("there was no attack")
	}
	for range 5 {
		began := time.Now()
		if err := signIn(); err != nil {
			t.Error("the owner cannot sign in on another device:", err)
		} else if took := time.Since(began); took > 3*time.Second {
			t.Error("signing in on another device took", took)
		}
	}
}

// hasRaceDetector tells if this was built with -race. That remembers who used which memory, and needs several times as much for it.
func hasRaceDetector() bool {
	info, _ := debug.ReadBuildInfo()
	return info != nil && slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"})
}

func connectTo(t *testing.T, file string) *tunnel.Connection {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key.conf")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := tunnel.OpenKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := key.Connect(t.Context())
	for i := 0; err != nil && i < 5; i++ { // it may still be starting
		conn, err = key.Connect(t.Context())
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func memoryOf(t *testing.T, pid int) int {
	t.Helper()
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(status), "VmRSS:")
	kb, err := strconv.Atoi(strings.Fields(after + " 0")[0])
	if err != nil || kb == 0 {
		t.Fatal("the dashboard is gone")
	}
	return kb << 10
}

// slowBodies begins requests at all four pages of the dashboard, and sends only a part of what each one promises.
func slowBodies(t *testing.T, from *tunnel.Connection, calls int) (open func() int, opened int) {
	var left, got atomic.Int64
	var all sync.WaitGroup
	turns := make(chan struct{}, 100)
	for i := range calls {
		turns <- struct{}{}
		all.Go(func() {
			defer func() { <-turns }()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dial := func() (net.Conn, error) { return from.Dial(ctx, "", "") }
			if f := i % len(tunnel.Forwards); f > 0 { // the first one is SSH
				dial = func() (net.Conn, error) { return from.DialForward(ctx, tunnel.Forwards[f]) }
			}
			conn, err := dial()
			if err != nil {
				return
			}
			got.Add(1)
			t.Cleanup(func() { conn.Close() })
			_, _ = io.WriteString(conn, "POST /api/login HTTP/1.1\r\nHost: "+tunnel.ServerIP.String()+"\r\nContent-Type: application/json\r\nContent-Length: 65000\r\n\r\n{\"password\":\"")
			left.Add(1)
			go func() {
				defer left.Add(-1)
				_, _ = io.Copy(io.Discard, conn)
			}()
		})
	}
	all.Wait()
	time.Sleep(time.Second) // until those that were refused know
	return func() int { return int(left.Load()) }, int(got.Load())
}
