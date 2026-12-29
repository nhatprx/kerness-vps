package setup

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// A server that takes the request and then says nothing, or stops halfway, must not be waited for for ever.
func TestFetchGivesUpOnASilentServer(t *testing.T) {
	before := stalled
	stalled = 100 * time.Millisecond
	t.Cleanup(func() { stalled = before })
	for name, begins := range map[string]bool{"no answer": false, "half an answer": true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if begins {
				w.Header().Set("Content-Length", "100")
				_, _ = w.Write([]byte("half"))
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}))
		ended := make(chan error, 1)
		go func() {
			ended <- fetch(t.Context(), server.URL, filepath.Join(t.TempDir(), "image"), func(int64, int64) {})
		}()
		select {
		case err := <-ended:
			if err == nil {
				t.Errorf("%s: no error", name)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still waiting", name)
			server.CloseClientConnections()
			<-ended
		}
		server.Close()
	}
}
