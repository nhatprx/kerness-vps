package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/unixtest"
)

func TestDownloadOfAProgram(t *testing.T) {
	const content = "this is vfkit"
	sent, asked := content, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		for part := range strings.SplitSeq(sent, "|") {
			_, _ = w.Write([]byte(part))
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()
	sum := sha256.Sum256([]byte(content))
	p := program{url: server.URL, sum: hex.EncodeToString(sum[:]), size: int64(len(content))}
	path := filepath.Join(t.TempDir(), "vfkit")
	get := func() error { return p.download(t.Context(), path, func(int64, int64) {}) }
	nothingThere := func(when string) {
		t.Helper()
		if entries, err := os.ReadDir(filepath.Dir(path)); len(entries) > 0 || err != nil {
			t.Errorf("%s: it left %v, %v", when, entries, err)
		}
	}
	sent = "this is Vfkit"
	if err := get(); !errors.Is(err, errDamaged) {
		t.Error(err)
	}
	nothingThere("changed")
	sent = strings.Repeat("this is much longer|", 1000)
	if err := get(); !errors.Is(err, errTooLong) {
		t.Error(err)
	}
	nothingThere("too long")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.download(ctx, path, func(int64, int64) {}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	nothingThere("stopped")

	sent = content
	if err := os.WriteFile(path, []byte("an older version"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := get(); err != nil || !p.isAt(path) {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !unixtest.HasMode(info, 0o755) {
		t.Error(info, err)
	}
	before := asked
	if err := get(); err != nil || asked != before {
		t.Error("it downloads what is there", err)
	}
}
