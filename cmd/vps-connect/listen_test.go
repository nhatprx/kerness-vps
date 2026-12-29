package main

import (
	"net"
	"testing"
)

// portOfBoth is a port that is free on 127.0.0.1 and ::1.
func portOfBoth(t *testing.T) string {
	t.Helper()
	if !hasIPv6() {
		t.Skip("this computer has no IPv6")
	}
	for range 20 {
		first, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ := net.SplitHostPort(first.Addr().String())
		second, err := net.Listen("tcp", "[::1]:"+port)
		first.Close()
		if err == nil {
			second.Close()
			return port
		}
	}
	t.Fatal("no free port")
	return ""
}

// Browsers open localhost at ::1 first, so nobody else may answer there.
func TestLocalhostIsTakenAsAWhole(t *testing.T) {
	port := portOfBoth(t)
	listeners, err := listen("localhost:" + port)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(listeners)
	for _, host := range []string{"127.0.0.1", "::1"} {
		if other, err := net.Listen("tcp", net.JoinHostPort(host, port)); err == nil {
			other.Close()
			t.Errorf("another program could still listen at %s", host)
		}
	}
}

func TestLocalhostThatSomebodyElseHas(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		port := portOfBoth(t)
		other, err := net.Listen("tcp", net.JoinHostPort(host, port))
		if err != nil {
			t.Fatal(err)
		}
		if listeners, err := listen("localhost:" + port); err == nil {
			closeAll(listeners)
			t.Errorf("no error, although another program has %s", host)
		}
		other.Close()
		// Neither may the failed try hold on to the other address.
		listeners, err := listen("localhost:" + port)
		if err != nil {
			t.Errorf("after %s is free again: %v", host, err)
		}
		closeAll(listeners)
	}
}

func TestListenAtOneAddress(t *testing.T) {
	listeners, err := listen("127.0.0.1:0")
	if err != nil || len(listeners) != 1 {
		t.Fatalf("%d listeners, %v", len(listeners), err)
	}
	closeAll(listeners)
}

// Installing has to notice this. The copy in the background would only write it into its log.
func TestInstallNeedsBothAddresses(t *testing.T) {
	inTemp(t)
	port := portOfBoth(t)
	localHost = "localhost:" + port
	if isTaken() {
		t.Fatal("nobody has it")
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		other, err := net.Listen("tcp", net.JoinHostPort(host, port))
		if err != nil {
			t.Fatal(err)
		}
		if !isTaken() {
			t.Errorf("did not see the program at %s", host)
		}
		other.Close()
	}
}
