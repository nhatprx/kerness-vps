package machine

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"time"
)

const (
	keptText   = 64 << 10 // what a viewer of the console gets of the time before it came
	partWithin = 100 * time.Millisecond
	// first-boot.sh talks to setup in lines with this. It says "ready" for ever, which nobody else wants to see.
	marker = "@@vps "
)

const viewerWithin = 10 * time.Second

// console is the text console of the VPS. It lives longer than a virtual machine, so a viewer sees a restart.
type console struct {
	all, quiet history // quiet is without the lines for setup
	place      chan struct{}
	within     time.Duration // a viewer that does not read for so long goes

	mu    sync.Mutex
	in    io.Writer // nil while there is no virtual machine
	mute  mute
	flush *time.Timer
}

func newConsole(within time.Duration) *console {
	c := &console{place: make(chan struct{}, 1), within: within}
	c.flush = time.AfterFunc(time.Hour, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.quiet.add(c.mute.held)
		c.mute.held = nil
	})
	return c
}

// follow reads the console of one virtual machine until ctx ends. Nothing here ever waits for a viewer.
func (c *console) follow(ctx context.Context, open func(context.Context) (io.ReadWriteCloser, error)) {
	for ctx.Err() == nil {
		conn, err := open(ctx)
		if err == nil {
			hangUp := context.AfterFunc(ctx, func() { conn.Close() })
			c.connect(conn)
			_, _ = io.Copy(c, conn)
			c.connect(nil)
			if hangUp() {
				conn.Close()
			}
		}
		select { // QEMU needs a moment until its socket is there
		case <-ctx.Done():
		case <-time.After(partWithin):
		}
	}
}

func (c *console) connect(in io.Writer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.in = in
}

// Write takes what the VPS says.
func (c *console) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.all.add(b)
	c.quiet.add(c.mute.pass(b))
	if c.mute.held != nil {
		c.flush.Reset(partWithin)
	}
	return len(b), nil
}

// press sends keys to the VPS. While it does not listen they are lost, as on a real keyboard.
func (c *console) press(b []byte) {
	c.mu.Lock()
	in := c.in
	c.mu.Unlock()
	if in == nil {
		return
	}
	if slow, ok := in.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = slow.SetWriteDeadline(time.Now().Add(c.within))
	}
	_, _ = in.Write(b)
}

func (c *console) serve(l net.Listener) {
	var viewers sync.WaitGroup
	defer viewers.Wait()
	over := make(chan struct{})
	defer close(over)
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		viewers.Go(func() {
			defer conn.Close()
			c.view(conn, over)
		})
	}
}

// view shows the console to one viewer: first what it kept, then what follows. The first line of the viewer says what it
// wants to see.
func (c *console) view(conn net.Conn, over <-chan struct{}) {
	_ = conn.SetReadDeadline(time.Now().Add(c.within))
	from := &c.quiet
	switch line, _ := firstLine(conn); line {
	case "all":
		from = &c.all
	case "quiet":
	default:
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	select {
	case c.place <- struct{}{}:
		defer func() { <-c.place }()
	case <-time.After(time.Second): // the one before may be on its way out
		_ = conn.SetWriteDeadline(time.Now().Add(c.within))
		_, _ = io.WriteString(conn, "Another window shows this console. Close that one first.\r\n")
		return
	case <-over:
		return
	}
	left := make(chan struct{})
	go func() {
		defer close(left)
		b := make([]byte, 4096)
		for {
			n, err := conn.Read(b)
			if err != nil {
				return
			}
			c.press(b[:n])
		}
	}()
	for at := int64(0); ; {
		text, end, more := from.since(at)
		at = end
		if len(text) > 0 {
			// Somebody who does not read must not hold the place for ever.
			_ = conn.SetWriteDeadline(time.Now().Add(c.within))
			if _, err := conn.Write(text); err != nil {
				return
			}
		}
		select {
		case <-more:
		case <-left:
			return
		case <-over:
			return
		}
	}
}

// firstLine reads single bytes, because what comes after the line is for the VPS.
func firstLine(r io.Reader) (string, error) {
	var line []byte
	for b := make([]byte, 1); len(line) < 16; line = append(line, b[0]) {
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		if b[0] == '\n' {
			return string(line), nil
		}
	}
	return "", io.ErrShortBuffer
}

// history keeps the end of a text that goes on. A reader that falls too far behind misses a part.
type history struct {
	mu   sync.Mutex
	text []byte
	end  int64         // the length of all text so far
	more chan struct{} // closed when there is more
}

func (h *history) add(b []byte) {
	if len(b) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.text = append(h.text, b...)
	h.end += int64(len(b))
	if extra := len(h.text) - keptText; extra > keptText { // not at each call, because it copies
		h.text = append(h.text[:0], h.text[extra:]...)
	}
	if h.more != nil {
		close(h.more)
		h.more = nil
	}
}

// since returns what came after the position at, and the new position.
func (h *history) since(at int64) ([]byte, int64, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.more == nil {
		h.more = make(chan struct{})
	}
	size := min(h.end-at, keptText, int64(len(h.text)))
	return bytes.Clone(h.text[int64(len(h.text))-size:]), h.end, h.more
}

// mute takes the messages to setup out of a text, each from its marker to the end of the line. They can come right after
// the question for a name, which has to stay.
type mute struct {
	held []byte // may be the first bytes of a marker
	in   bool   // inside of a message
}

func (m *mute) pass(b []byte) []byte {
	b = append(m.held, b...)
	m.held = nil
	var out []byte
	for {
		if m.in {
			end := bytes.IndexByte(b, '\n')
			if end < 0 {
				return out
			}
			b, m.in = b[end+1:], false
		}
		at := bytes.Index(b, []byte(marker))
		if at < 0 {
			break
		}
		out = append(out, b[:at]...)
		b, m.in = b[at:], true
	}
	keep := 0
	for n := 1; n < len(marker) && n <= len(b); n++ {
		if bytes.HasSuffix(b, []byte(marker[:n])) {
			keep = n
		}
	}
	m.held = bytes.Clone(b[len(b)-keep:])
	if keep == 0 {
		m.held = nil
	}
	return append(out, b[:len(b)-keep]...)
}
