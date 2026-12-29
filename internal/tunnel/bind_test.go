package tunnel

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
)

// Windows reports a packet that nobody took as an error of the next receive. The tunnel must not end there.
func TestReceivingGoesOnWhenNobodyListens(t *testing.T) {
	bind := newBind()
	receivers, port, err := bind.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 1)
	for _, receive := range receivers {
		go func() {
			packets, sizes, from := make([][]byte, bind.BatchSize()), make([]int, bind.BatchSize()), make([]conn.Endpoint, bind.BatchSize())
			for i := range packets {
				packets[i] = make([]byte, 2048)
			}
			if _, err := receive(packets, sizes, from); err != nil {
				received <- "the error " + err.Error()
				return
			}
			received <- string(packets[0][:sizes[0]])
		}()
	}
	nobody, err := bind.ParseEndpoint(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(freePort(t))).String())
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := bind.Send([][]byte{[]byte("lost")}, nobody); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond) // for the answers of the system
	sender, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	if _, err := sender.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if got != "hello" {
			t.Errorf("received %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("received nothing")
	}
	if err := bind.Close(); err != nil {
		t.Error(err)
	}
}
