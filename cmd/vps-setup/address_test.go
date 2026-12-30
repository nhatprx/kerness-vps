//go:build windows

package main

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"vps-control/internal/terminal"
)

// The router may give the VPS another address between two tries, and a power cut can empty the file with the old one.
func TestAddressIsTheOneThatTheVPSHasNow(t *testing.T) {
	before := announcedWithin
	announcedWithin = 300 * time.Millisecond
	t.Cleanup(func() { announcedWithin = before })
	for i, tc := range []struct{ name, saved, says, want string }{
		{"the first try", "", "@@vps ready 192.0.2.7\n", "192.0.2.7"},
		{"an empty file", " ", "@@vps ready 192.0.2.7\n", "192.0.2.7"},
		{"the same", "192.0.2.7", "@@vps ready 192.0.2.7\n", "192.0.2.7"},
		{"it has moved", "192.0.2.7", "@@vps ready \n@@vps ready 192.0.2.9\n", "192.0.2.9"},
		{"it says nothing", "192.0.2.7", "", "192.0.2.7"},
	} {
		p := plan{Name: fmt.Sprintf("address-%d-%d", os.Getpid(), i)}
		in := installer{screen: screen(t, ""), dir: t.TempDir(), pc: pc{follow: follow}}
		file := in.key(p, addressFile)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if tc.saved != "" {
			if err := os.WriteFile(file, []byte(tc.saved), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		name, err := windows.UTF16PtrFromString(pipeOf(p))
		if err != nil {
			t.Fatal(err)
		}
		pipe, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 4096, 4096, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_ = windows.ConnectNamedPipe(pipe, nil)
			var n uint32
			_ = windows.WriteFile(pipe, []byte(tc.says), &n, nil)
		}()

		var got netip.Addr
		steps := in.screen.Steps("Address")
		began := time.Now()
		err = steps.Run("Address", func(step *terminal.Step) (err error) { got, err = in.address(p, step); return err })
		steps.End()
		in.screen.Close()
		if err != nil || got.String() != tc.want || time.Since(began) > 10*time.Second {
			t.Errorf("%s: %v, %v after %v", tc.name, got, err, time.Since(began))
		}
		if raw, _ := os.ReadFile(file); string(raw) != tc.want {
			t.Errorf("%s: saved %q", tc.name, raw)
		}
		windows.CloseHandle(pipe)
	}
}
