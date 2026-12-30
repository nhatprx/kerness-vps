//go:build !windows

package main

import (
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"

	"vps-control/internal/tunnel"
)

// The whole way once through a real tunnel. Not on Windows, whose firewall would ask the person at the screen.
func TestLeaveCloudflareThroughTheTunnel(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	state, err := tunnel.LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetEndpoint("127.0.0.1:" + strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	key, err := state.AddDevice("windows")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "device.conf")
	write(t, file, key)
	if _, err := connectTo(t.Context(), file); err == nil {
		t.Fatal("connected to a VPS that is off")
	}

	server, err := tunnel.Listen(state, port)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	listener, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	s := &standIn{hasKey: true, left: "a token"}
	go http.Serve(listener, s)
	conn, err := connectTo(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.close()
	d := dashboard{conn: conn}
	wantError(t, d.signIn(t.Context(), "wrong"), "Wrong password")
	if err := d.signIn(t.Context(), rightPassword); err != nil {
		t.Fatal(err)
	}
	if left, err := d.leaveCloudflare(t.Context()); left != "a token" || err != nil {
		t.Errorf("%q, %v", left, err)
	}
}
