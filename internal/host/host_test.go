package host

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type noMemory struct{}

func (noMemory) Host(any) error    { return nil }
func (noMemory) SetHost(any) error { return nil }

// A visitor who leaves while the status is asked for must not cut off the agent.
func TestVisitorLeaves(t *testing.T) {
	for name, leave := range map[string]func(cancel func()){
		"before the question":     func(cancel func()) { cancel() },
		"while it is on its way":  func(cancel func()) { go cancel() },
		"while the agent answers": func(cancel func()) { time.AfterFunc(5*time.Millisecond, cancel) },
	} {
		t.Run(name, func(t *testing.T) {
			lost := 0
			for range 40 {
				h, err := NewHub(noMemory{}, func(string, bool) {})
				if err != nil {
					t.Fatal(err)
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if conn, err := websocket.Accept(w, r, nil); err == nil {
						h.Serve(context.Background(), conn)
					}
				}))
				agent, _, err := websocket.Dial(t.Context(), srv.URL, nil)
				if err != nil {
					t.Fatal(err)
				}
				go func() { // it hears the question and says nothing
					for {
						if _, _, err := agent.Read(context.Background()); err != nil {
							return
						}
					}
				}()
				isConnected := func() bool {
					h.mu.Lock()
					defer h.mu.Unlock()
					return h.link != nil
				}
				for !isConnected() {
					time.Sleep(time.Millisecond)
				}
				visit, cancel := context.WithCancel(t.Context())
				leave(cancel)
				_, _ = h.State(visit)
				time.Sleep(20 * time.Millisecond)
				if !isConnected() {
					lost++
				}
				agent.CloseNow()
				srv.Close()
			}
			if lost > 0 {
				t.Errorf("the agent was cut off %d times out of 40", lost)
			}
		})
	}
}
