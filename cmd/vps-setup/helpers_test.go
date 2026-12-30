package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/terminal"
)

// screen is a window in which somebody has typed this already.
func screen(t *testing.T, typed string) *terminal.Screen {
	t.Helper()
	s, _ := talk(t, exchange{"", typed})
	return s
}

// exchange is something that somebody types some time after seeing a text.
type exchange struct{ sees, types string }

// talk is a window with somebody who answers. shown returns what is on it.
func talk(t *testing.T, exchanges ...exchange) (s *terminal.Screen, shown func() string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "out")
	out, err1 := os.Create(file)
	in, keyboard, err2 := os.Pipe()
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	shown = func() string { raw, _ := os.ReadFile(file); return string(raw) }
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		defer keyboard.Close()
		from := 0
		for _, e := range exchanges {
			for e.sees != "" {
				if i := strings.Index(shown()[from:], e.sees); i >= 0 {
					from += i + len(e.sees)
					time.Sleep(400 * time.Millisecond) // nobody is faster, see AskNow
					break
				}
				select {
				case <-stop:
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
			_, _ = keyboard.WriteString(e.types)
		}
	}()
	standard.Lock() // tests run side by side
	defer standard.Unlock()
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = in, out, out
	s = terminal.Open(product)
	os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr
	t.Cleanup(func() { close(stop); in.Close(); <-stopped; s.Close(); out.Close() })
	return s, shown
}

var standard sync.Mutex

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func isThere(path string) bool { return exists(path) }

func wantError(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("error %v, want %q", err, part)
	}
}

// image is a disk of 1 MB in the format of Ubuntu's downloads, with one word on it.
func image() []byte {
	const cluster = 1 << 16
	raw := make([]byte, 4*cluster)
	for at, value := range map[int]uint32{0: 0x514649fb, 4: 2, 20: 16, 36: 1} {
		binary.BigEndian.PutUint32(raw[at:], value)
	}
	for at, value := range map[int]uint64{24: 1 << 20, 40: cluster, cluster: 2 * cluster, 2 * cluster: 3 * cluster} {
		binary.BigEndian.PutUint64(raw[at:], value)
	}
	copy(raw[3*cluster:], "Ubuntu")
	return raw
}

// spareDrive is the only drive on which a spare key can be.
func spareDrive(t *testing.T, folder string) {
	before := findPlaces
	findPlaces = func() []place { return []place{{name: "Drive E:", detail: "another drive", folder: folder}} }
	t.Cleanup(func() { findPlaces = before })
}
