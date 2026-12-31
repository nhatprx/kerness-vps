package handover

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// cloudflared keeps connections, and may use one at the very moment in which the old server wants to end it. It does not
// send a POST again. So the server may refuse it, but whatever it takes needs an answer.
func TestWhatWasSentIsAnswered(t *testing.T) {
	folder, err := os.MkdirTemp("", "h") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	before := keptWithin
	defer func() { keptWithin = before }()
	keptWithin = 20 * time.Millisecond

	const request = "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 4\r\n\r\nbody"
	var answered, refused, lost atomic.Int64
	for range 5 {
		socket := filepath.Join(folder, "s.sock")
		door := func() *Door {
			d := New(socket, &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(w, r.Body)
			})})
			if err := d.Keep(); err != nil {
				t.Fatal(err)
			}
			return d
		}
		old := door()
		ask := func(conn net.Conn, reader *bufio.Reader) (sent, ok bool) {
			if _, err := io.WriteString(conn, request); err != nil {
				return false, false
			}
			res, err := http.ReadResponse(reader, nil)
			if err != nil {
				return true, false
			}
			text, err := io.ReadAll(res.Body)
			return true, err == nil && string(text) == "body"
		}
		var kept sync.WaitGroup
		var closes time.Time
		begin := make(chan struct{})
		for i := range 300 {
			conn, err := net.Dial("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
			reader := bufio.NewReader(conn)
			if _, ok := ask(conn, reader); !ok {
				t.Fatal("no answer before the end")
			}
			kept.Go(func() {
				<-begin
				// Around the moment in which the server ends the connections.
				time.Sleep(time.Until(closes.Add(lastVisitorsWithin + keptWithin + time.Duration(i-100)*200*time.Microsecond)))
				switch sent, ok := ask(conn, reader); {
				case ok:
					answered.Add(1)
				case sent:
					lost.Add(1)
				default:
					refused.Add(1)
				}
			})
		}
		next := door()
		closes = time.Now()
		close(begin)
		Close([]*Door{old})
		kept.Wait()
		next.Remove()
	}
	t.Logf("%d answered, %d refused, %d lost", answered.Load(), refused.Load(), lost.Load())
	if lost.Load() > 0 {
		t.Error("requests got no answer")
	}
}
