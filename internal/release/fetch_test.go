package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddress(t *testing.T) {
	if !strings.HasPrefix(base, "https://github.com/nhatprx/vps-controller/") {
		t.Errorf("new versions come from %s", base)
	}
}

// serve is GitHub for one test.
func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Cleanup(UseForTest(publicKeys, server.URL))
	return server
}

func fileOf(content string) File {
	sum := sha256.Sum256([]byte(content))
	return File{int64(len(content)), hex.EncodeToString(sum[:])}
}

func TestLatestAndDownload(t *testing.T) {
	const program, content = "vps-connect-linux-amd64", "the program"
	keys, _ := newKeys(t, 1)
	list := mustSeal(t, Release{Version: "1.2.0", Notes: "New", Files: map[string]File{program: fileOf(content)}}, keys[0])
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if agent := r.Header.Get("User-Agent"); agent != "vps-control" || r.Header.Get("Accept-Encoding") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("asked with %v", r.Header)
		}
		http.SetCookie(w, &http.Cookie{Name: "x", Value: "y", Path: "/"})
		switch r.URL.Path { // as GitHub: the newest one leads to its version, and that to another host
		case "/latest/download/release.json":
			http.Redirect(w, r, "/download/v1.2.0/release.json", http.StatusFound)
		case "/download/v1.2.0/release.json":
			http.Redirect(w, r, "/assets/1?signature=x", http.StatusFound)
		case "/assets/1":
			w.Write(list)
		case "/download/v1.2.0/" + program:
			fmt.Fprint(w, content)
		default:
			http.NotFound(w, r)
		}
	})
	r, err := Latest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "program")
	var done, total int64
	if err := r.Download(t.Context(), program, path, func(d, of int64) { done, total = d, of }); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != content {
		t.Errorf("got %q, %v", got, err)
	}
	if want := int64(len(content)); done != want || total != want {
		t.Errorf("progress ended at %d of %d", done, total)
	}

	if err := r.Download(t.Context(), program, path, nil); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a file that was there: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Error("the file that was there is gone")
	}
	if err := r.Download(t.Context(), "vps-connect-plan9-amd64", path+"2", nil); err != ErrNoFile {
		t.Errorf("another computer: %v", err)
	}
}

// Whatever comes instead of the file that was signed, nothing stays.
func TestDownloadLeavesNothing(t *testing.T) {
	const content = "the program"
	r := Release{Version: "1.2.0", Files: map[string]File{"program": fileOf(content)}}
	for name, send := range map[string]http.HandlerFunc{
		"shorter": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, content[1:]) },
		"longer":  func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, content+"!") },
		"changed": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "The program") },
		"empty":   func(http.ResponseWriter, *http.Request) {},
		"missing": http.NotFound,
		"cut off": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(content)))
			fmt.Fprint(w, content[:4])
		},
		"without an end": func(w http.ResponseWriter, r *http.Request) {
			for r.Context().Err() == nil {
				fmt.Fprint(w, content)
			}
		},
	} {
		serve(t, send)
		folder := t.TempDir()
		err := r.Download(t.Context(), "program", filepath.Join(folder, "program"), nil)
		left, _ := os.ReadDir(folder)
		if err == nil || len(left) != 0 {
			t.Errorf("%s: %v, and %d files stay", name, err, len(left))
		}
	}
}

func TestAnswersOfGitHub(t *testing.T) {
	for status, want := range map[int]string{
		404: "There is no version at GitHub yet", 403: "GitHub is busy", 429: "GitHub is busy", 500: "GitHub is busy", 503: "GitHub is busy", 418: "418",
	} {
		serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		if _, err := Latest(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("status %d: %v", status, err)
		}
		if err := Fetch(t.Context(), "1.0.0", "program", &bytes.Buffer{}); err == nil || strings.Contains(err.Error(), "no version") {
			t.Errorf("status %d for a file: %v", status, err)
		}
	}
	serve(t, func(w http.ResponseWriter, _ *http.Request) { w.Write(make([]byte, maxManifest+1)) })
	if _, err := Latest(t.Context()); !errors.Is(err, errLarge) {
		t.Errorf("a list that is too long: %v", err)
	}
	server := serve(t, http.NotFound)
	server.Close()
	if _, err := Latest(t.Context()); err == nil || strings.Contains(err.Error(), server.URL+"/") {
		t.Errorf("without a connection: %v", err)
	}
}

func TestFetchAsksOnlyForVersions(t *testing.T) {
	serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("asked for %s", r.URL) })
	for _, c := range [][2]string{{"1.0.0/../../x", "program"}, {"1.0.0-dev.202612290930", "program"}, {"1.0.0", "../x"}, {"1.0.0", "a?b"}, {"1.0.0", ""}} {
		if err := Fetch(t.Context(), c[0], c[1], &bytes.Buffer{}); err == nil {
			t.Errorf("no error for %q", c)
		}
	}
}

func TestRedirects(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "from HTTP") }))
	defer plain.Close()
	hops := 0
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/toHTTP"):
			http.Redirect(w, r, plain.URL, http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "/loop"):
			hops++
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
		default:
			var left int // hops5 leads to hops4 and so on
			fmt.Sscanf(path.Base(r.URL.Path), "hops%d", &left)
			if left > 0 {
				http.Redirect(w, r, fmt.Sprintf("hops%d", left-1), http.StatusFound)
				return
			}
			fmt.Fprint(w, "arrived")
		}
	}))
	defer secure.Close()
	t.Cleanup(UseForTest(publicKeys, secure.URL))
	old := client.Transport
	client.Transport = secure.Client().Transport
	defer func() { client.Transport = old }()

	var got bytes.Buffer
	if err := Fetch(t.Context(), "1.0.0", "toHTTP", &got); err == nil || !strings.Contains(err.Error(), "without HTTPS") || got.Len() > 0 {
		t.Errorf("from HTTPS to HTTP: %q, %v", &got, err)
	}
	if err := Fetch(t.Context(), "1.0.0", "loop", &got); err == nil || hops != 6 {
		t.Errorf("a loop: %v after %d", err, hops)
	}
	if err := Fetch(t.Context(), "1.0.0", "hops5", &got); err != nil || got.String() != "arrived" {
		t.Errorf("five redirects: %q, %v", &got, err)
	}
	if err := Fetch(t.Context(), "1.0.0", "hops6", &got); err == nil {
		t.Error("followed six redirects")
	}
}

func TestSilence(t *testing.T) {
	old := silence
	defer func() { silence = old }()
	silence = 300 * time.Millisecond
	for name, sent := range map[string]string{"before the answer": "", "in the middle": "some"} {
		serve(t, func(w http.ResponseWriter, r *http.Request) {
			if sent != "" {
				fmt.Fprint(w, sent)
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		})
		if err := Fetch(t.Context(), "1.0.0", "program", &bytes.Buffer{}); err != errSilent {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Slow is not silent.
	serve(t, func(w http.ResponseWriter, _ *http.Request) {
		for range 10 {
			fmt.Fprint(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	})
	var got bytes.Buffer
	if err := Fetch(t.Context(), "1.0.0", "program", &got); err != nil || got.Len() != 10 {
		t.Errorf("a slow answer: %q, %v", &got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Fetch(ctx, "1.0.0", "program", &got); err != context.Canceled {
		t.Errorf("cancelled: %v", err)
	}
}
