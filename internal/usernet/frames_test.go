package usernet

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
)

// memory is a connection that has everything already, and gives it out in small pieces.
type memory struct {
	net.Conn
	in, out bytes.Buffer
	most    int
	full    int // so often the buffer of the system is full
}

func (m *memory) Read(b []byte) (int, error) {
	if m.most > 0 && len(b) > m.most {
		b = b[:m.most]
	}
	return m.in.Read(b)
}

func (m *memory) Write(b []byte) (int, error) {
	if m.full > 0 {
		m.full--
		return 0, &net.OpError{Op: "write", Err: syscall.ENOBUFS}
	}
	return m.out.Write(b)
}

func TestStream(t *testing.T) {
	m := &memory{most: 3}
	link := Stream(m)
	frames := []string{"one", "", string(bytes.Repeat([]byte("x"), longest)), "last"}
	for _, f := range frames {
		if err := link.Write([]byte(f)); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.HasPrefix(m.out.Bytes(), []byte("\x00\x00\x00\x03one\x00\x00\x00\x00")) {
		t.Errorf("%q", m.out.Bytes()[:12])
	}
	m.in, m.out = m.out, bytes.Buffer{}
	b := make([]byte, longest)
	for _, f := range frames {
		if n, err := link.Read(b); err != nil || string(b[:n]) != f {
			t.Error(n, err)
		}
	}
	if _, err := link.Read(b); err != io.EOF {
		t.Error(err)
	}
}

func FuzzStream(f *testing.F) {
	f.Add([]byte("\x00\x00\x00\x03one\x00\x00\x00\x00\xff\xff\xff\xff"), 1)
	f.Add([]byte("\x00\x01\x10\x01"), 0)
	f.Fuzz(func(t *testing.T, data []byte, most int) {
		m := &memory{most: most}
		m.in.Write(data)
		link, b, rest := Stream(m), make([]byte, longest), data
		for {
			n, err := link.Read(b)
			if err != nil {
				if len(rest) >= 4 && uint64(binary.BigEndian.Uint32(rest)) <= uint64(min(longest, len(rest)-4)) {
					t.Fatal("a whole frame was not read:", err)
				}
				return
			}
			if want := binary.BigEndian.Uint32(rest); uint32(n) != want || !bytes.Equal(b[:n], rest[4:4+n]) {
				t.Fatal("not the frame that was sent")
			}
			rest = rest[4+n:]
		}
	})
}

func TestFullBuffer(t *testing.T) {
	m := &memory{full: 3}
	if err := (datagrams{m}).Write([]byte("frame")); err != nil || m.out.String() != "frame" {
		t.Errorf("%q %v", m.out.String(), err)
	}
	if err := (datagrams{broken{}}).Write(nil); !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
}

type broken struct{ net.Conn }

func (broken) Write([]byte) (int, error) { return 0, net.ErrClosed }
