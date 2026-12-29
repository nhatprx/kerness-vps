package usernet

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"
)

// Link carries whole Ethernet frames. One goroutine reads, and another one writes.
type Link interface {
	Read(frame []byte) (int, error)
	Write(frame []byte) error
	Close() error
}

// longest is the longest frame that QEMU passes on.
const longest = 4096 + 65536

type stream struct {
	net.Conn
	in  *bufio.Reader
	out []byte
}

// Stream is the way of QEMU ("-netdev stream"): the length in 4 bytes before each frame.
func Stream(conn net.Conn) Link {
	return &stream{Conn: conn, in: bufio.NewReaderSize(conn, 1<<16)}
}

func (s *stream) Read(frame []byte) (int, error) {
	var size [4]byte
	if _, err := io.ReadFull(s.in, size[:]); err != nil {
		return 0, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n > uint32(len(frame)) { // then these were not the bytes of a length, and the next ones are not either
		return 0, fmt.Errorf("a frame of %d bytes", n)
	}
	return io.ReadFull(s.in, frame[:n])
}

func (s *stream) Write(frame []byte) error {
	s.out = append(binary.BigEndian.AppendUint32(s.out[:0], uint32(len(frame))), frame...)
	_, err := s.Conn.Write(s.out)
	return err
}

type datagrams struct{ net.Conn }

// Datagrams is the way of vfkit ("virtio-net,fd="): each frame is one packet between two connected sockets. Unlike with
// Stream, the end of vfkit is not always seen here.
func Datagrams(conn *net.UnixConn) Link {
	// The sizes that Apple advises. With smaller ones it is only slower.
	_ = conn.SetWriteBuffer(1 << 20)
	_ = conn.SetReadBuffer(4 << 20)
	return datagrams{conn}
}

func (d datagrams) Read(frame []byte) (int, error) { return d.Conn.Read(frame) }

func (d datagrams) Write(frame []byte) error {
	for {
		// macOS does not wait when the buffer is full.
		if _, err := d.Conn.Write(frame); !errors.Is(err, syscall.ENOBUFS) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
}
