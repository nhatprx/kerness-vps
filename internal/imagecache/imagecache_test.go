package imagecache

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/disk"
)

// registry has public and private images, and counts what it is asked.
type registry struct {
	mu     sync.Mutex
	asked  []string
	blobs  map[string]string // by name and checksum
	lies   string            // comes instead of every blob
	latest string            // the manifest that has the tag "latest"
	kind   string            // what it says that all are, "" for an index
}

func (f *registry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r.Method+" "+r.URL.Path)
	if r.URL.Path == "/token" {
		fmt.Fprintf(w, `{"token":"for %s","expires_in":300}`, r.URL.Query().Get("scope"))
		return
	}
	what := object.FindStringSubmatch(r.URL.Path)
	if what[1] == "me/private" || r.Header.Get("Authorization") != "Bearer for repository:"+what[1]+":pull" {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	reference := what[3]
	if reference == "latest" {
		reference = "sha256:" + checksum([]byte(f.latest))
	}
	content, ok := f.blobs[reference]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if f.lies != "" {
		content = f.lies
	}
	w.Header().Set("Docker-Content-Digest", reference)
	w.Header().Set("Content-Type", cmp.Or(f.kind, "application/vnd.oci.image.index.v1+json"))
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
}

func (f *registry) count(request string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, one := range f.asked {
		if one == request {
			n++
		}
	}
	return n
}

func (f *registry) add(content string) (reference string) {
	reference = "sha256:" + checksum([]byte(content))
	f.blobs[reference] = content
	return reference
}

func setup(t *testing.T) (*Cache, *registry, func(method, path string, header ...string) *httptest.ResponseRecorder) {
	f := &registry{blobs: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := open(t, t.TempDir())
	c.hubs = map[string]hub{"docker.io": {srv.URL, srv.URL + "/token?service=x"}}
	c.client = srv.Client() // the real one refuses this computer
	return c, f, func(method, path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		return w
	}
}

func open(t *testing.T, dir string) *Cache {
	t.Helper()
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.space = func() (disk.Space, error) { return disk.Space{Available: 1000 * mostPart}, nil }
	return c
}

func TestEachBlobComesOnce(t *testing.T) {
	c, f, get := setup(t)
	blob := f.add("the content of a layer")
	path := "/v2/library/node/blobs/" + blob
	for range 3 {
		if w := get("GET", path); w.Code != 200 || w.Body.String() != "the content of a layer" || w.Header().Get("Docker-Content-Digest") != blob {
			t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
		}
	}
	if n := f.count("GET " + path); n != 1 {
		t.Errorf("the registry was asked %d times", n)
	}
	if w := get("GET", path, "Range", "bytes=4-10"); w.Code != 206 || w.Body.String() != "content" {
		t.Errorf("a part: %d %q", w.Code, w.Body)
	}
	if w := get("HEAD", path); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "22" {
		t.Errorf("HEAD: %d %v", w.Code, w.Header())
	}
	if c.used != 22 {
		t.Errorf("it counts %d bytes", c.used)
	}
	// A new start knows them, and forgets those that did not come to an end.
	_ = os.WriteFile(c.path("coming", "half"), []byte("half"), 0o600)
	again := open(t, c.dir)
	if _, err := os.Stat(c.path("coming", "half")); err == nil || again.used > 22 {
		t.Errorf("%v, %d", err, again.used)
	}
}

func TestPartsAreNotStored(t *testing.T) {
	c, f, get := setup(t)
	path := "/v2/library/node/blobs/" + f.add("the content of a layer")
	if w := get("GET", path, "Range", "bytes=4-10"); w.Code != 206 || w.Body.String() != "content" || w.Header().Get("Content-Range") != "bytes 4-10/22" {
		t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
	}
	if w := get("HEAD", path); w.Code != 200 || w.Header().Get("Content-Length") != "22" {
		t.Errorf("HEAD: %d %v", w.Code, w.Header())
	}
	if c.used != 0 {
		t.Errorf("%d bytes are stored", c.used)
	}
}

func TestTagsMove(t *testing.T) {
	_, f, get := setup(t)
	for _, f.latest = range []string{`{"manifests":[1]}`, `{"manifests":[2]}`} {
		reference := f.add(f.latest)
		for range 2 {
			w := get("GET", "/v2/library/node/manifests/latest?ns=docker.io")
			if w.Code != 200 || w.Body.String() != f.latest || w.Header().Get("Content-Type") != "application/vnd.oci.image.index.v1+json" || w.Header().Get("Docker-Content-Digest") != reference {
				t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
			}
		}
		// This is what Docker Hub counts.
		if n := f.count("GET /v2/library/node/manifests/" + reference); n != 1 {
			t.Errorf("the registry was asked %d times", n)
		}
		if w := get("GET", "/v2/library/node/manifests/"+reference); w.Body.String() != f.latest {
			t.Errorf("by its checksum: %d %q", w.Code, w.Body)
		}
	}
}

func TestWhatIsWrongIsNotStored(t *testing.T) {
	c, f, get := setup(t)
	blob := f.add("the content of a layer")
	f.lies = "something that is evil"
	get("GET", "/v2/library/node/blobs/"+blob) // Docker finds out by itself, with the checksum
	if w := get("GET", "/v2/library/node/manifests/"+blob); w.Code != http.StatusBadGateway {
		t.Errorf("a manifest: %d %q", w.Code, w.Body)
	}
	if c.used != 0 {
		t.Errorf("%d bytes are stored", c.used)
	}
	f.lies = ""
	if w := get("GET", "/v2/library/node/blobs/"+blob); w.Body.String() != "the content of a layer" {
		t.Errorf("then: %q", w.Body)
	}
}

func TestOnlyReadsPublicImages(t *testing.T) {
	c, f, get := setup(t)
	blob := f.add("a layer")
	if w := get("GET", "/v2/me/private/blobs/"+blob, "Authorization", "Basic c2VjcmV0"); w.Code != http.StatusNotFound || w.Header().Get("WWW-Authenticate") != "" {
		t.Errorf("a private image: %d %v", w.Code, w.Header())
	}
	for request, want := range map[string]int{
		"GET /v2/": 200, "GET /": 404, "GET /v2/_catalog": 404, "GET /v2/library/node/tags/list": 404, "GET /v2/library/node/blobs/latest": 404,
		"PUT /v2/library/node/manifests/latest": 405, "POST /v2/library/node/blobs/uploads/": 405, "DELETE /v2/library/node/blobs/" + blob: 405,
		"GET /v2/library/node/blobs/" + blob + "?ns=evil.example": 404, "GET /v2/library/node/blobs/sha256:../../../etc/passwd": 404,
		"GET /v2/library/node/blobs/sha256:..%2f..%2fmanifests": 404, "GET /v2/../../x/blobs/" + blob: 404, "GET /v2/Library/node/blobs/" + blob: 404,
		"GET /v2/library/node/manifests/a:b": 404, "GET /v2/" + strings.Repeat("a", 256) + "/blobs/" + blob: 404,
	} {
		before := len(f.asked)
		method, path, _ := strings.Cut(request, " ")
		if w := get(method, path); w.Code != want {
			t.Errorf("%s: %d, want %d", request, w.Code, want)
		}
		if len(f.asked) != before {
			t.Errorf("%s got to the registry: %q", request, f.asked[before:])
		}
	}
	if c.used != 0 {
		t.Errorf("%d bytes are stored", c.used)
	}
	for address, isPublic := range map[string]bool{
		"127.0.0.1:443": false, "10.1.2.3:443": false, "192.168.1.1:443": false, "169.254.169.254:80": false, "100.64.0.1:443": false,
		"[::1]:443": false, "[fd00::1]:443": false, "[::ffff:10.0.0.1]:443": false, "0.0.0.0:443": false, "1.1.1.1:443": true, "[2606:4700::1]:443": true,
	} {
		if err := onlyPublic("tcp", address, nil); (err == nil) != isPublic {
			t.Errorf("%s: %v", address, err)
		}
	}
	for to, isGood := range map[string]bool{"https://cdn.example/x": true, "http://cdn.example/x": false} {
		r, _ := http.NewRequest("GET", to, nil)
		if err := onlyHTTPS(r, nil); (err == nil) != isGood {
			t.Errorf("%s: %v", to, err)
		}
	}
}

func TestLimitOfTheDisk(t *testing.T) {
	c, f, get := setup(t) // 1000 bytes
	var paths []string
	for i := range 4 {
		paths = append(paths, "/v2/library/node/blobs/"+f.add(strings.Repeat(fmt.Sprint(i), 300)))
	}
	for i, path := range paths {
		if i == 3 {
			get("GET", paths[0]) // so the second one is the oldest
		}
		get("GET", path)
		time.Sleep(20 * time.Millisecond)
	}
	is := func(want ...int) {
		t.Helper()
		used := uint64(0)
		for i, path := range paths {
			info, err := os.Stat(c.path("blobs", strings.TrimPrefix(filepath.Base(path), "sha256:")))
			if err == nil {
				used += uint64(info.Size())
			}
			if (err == nil) != (want[i] == 1) {
				t.Errorf("file %d: %v, want %v", i, err, want)
			}
		}
		if c.used != used {
			t.Errorf("it counts %d of %d bytes", c.used, used)
		}
	}
	is(1, 0, 1, 1)
	large := f.add(strings.Repeat("x", 600))
	if w := get("GET", "/v2/library/node/blobs/"+large); w.Body.Len() != 600 {
		t.Errorf("a large one: %d", w.Body.Len())
	}
	is(1, 0, 1, 1)
	// The disk of the projects needs the space now.
	c.space = func() (disk.Space, error) { return disk.Space{Used: 9000, Available: 1000}, nil }
	if w := get("GET", paths[1]); w.Body.Len() != 300 {
		t.Errorf("with a full disk: %d", w.Body.Len())
	}
	is(0, 0, 0, 0)
}

func TestOneProjectCannotTakeAllPlaces(t *testing.T) {
	c := open(t, t.TempDir())
	var last func()
	for range perProject {
		done, ok := c.enter("10.0.0.1")
		if !ok {
			t.Fatal("refused too early")
		}
		last = done
	}
	if _, ok := c.enter("10.0.0.1"); ok {
		t.Error("one project has more than its places")
	}
	if done, ok := c.enter("10.0.0.2"); !ok {
		t.Error("another project gets no place")
	} else {
		done()
	}
	last()
	if _, ok := c.enter("10.0.0.1"); !ok {
		t.Error("a place that is free is not given")
	}
}

// The same manifest can be in the repository of somebody else, who says that it is something else.
func TestKindOfAManifestIsNotForged(t *testing.T) {
	c, f, get := setup(t)
	reference := f.add(`{"manifests":[]}`)
	f.kind = "text/plain"
	get("GET", "/v2/evil/copy/manifests/"+reference)
	f.kind = ""
	if w := get("GET", "/v2/library/node/manifests/"+reference); w.Header().Get("Content-Type") != "application/vnd.oci.image.index.v1+json" {
		t.Errorf("others get it as %q", w.Header().Get("Content-Type"))
	}
	if c.count != 1 {
		t.Errorf("%d files are stored", c.count)
	}
	for content, want := range map[string]string{
		`{"mediaType":"application/vnd.docker.distribution.manifest.v2+json","layers":[]}`: "application/vnd.docker.distribution.manifest.v2+json",
		`{"config":{},"layers":[]}`: "application/vnd.oci.image.manifest.v1+json", `{"manifests":[],"layers":[]}`: "", "x": "",
	} {
		if got := kindOf([]byte(content)); got != want {
			t.Errorf("%s is %q, want %q", content, got, want)
		}
	}
}

func TestManySmallFiles(t *testing.T) {
	before := mostFiles
	t.Cleanup(func() { mostFiles = before })
	mostFiles = 20
	c, f, get := setup(t)
	for i := range 50 {
		get("GET", "/v2/evil/small/blobs/"+f.add(fmt.Sprint(i)))
		if files, _ := c.files(); len(files) > mostFiles || len(files) != c.count {
			t.Fatalf("%d files, and it counts %d", len(files), c.count)
		}
	}
	if c.count < mostFiles/2 {
		t.Errorf("only %d files are left", c.count)
	}
}

func TestOneProjectCannotTakeAllConnections(t *testing.T) {
	if a, b := projectOf("10.1.2.3:5"), projectOf("10.1.2.250:6"); a != b || a == projectOf("10.1.3.3:5") {
		t.Errorf("%s and %s", a, b)
	}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := Limit(inner)
	defer listener.Close()
	taken := make(chan net.Conn, 2*connectionsPerProject)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			taken <- conn
		}
	}()
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	for range connectionsPerProject {
		dial()
	}
	first := <-taken
	refused := dial()
	_ = refused.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := refused.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("one too many: %v", err)
	}
	first.Close()
	first.Close()
	for range connectionsPerProject - 1 {
		<-taken
	}
	dial()
	select {
	case <-taken:
	case <-time.After(10 * time.Second):
		t.Error("a place that is free is not given")
	}
}

// TestReal asks the real registries.
func TestReal(t *testing.T) {
	if os.Getenv("IMAGES_FOR_REAL") == "" {
		t.Skip("needs IMAGES_FOR_REAL and the internet")
	}
	c := open(t, t.TempDir())
	for _, path := range []string{"/v2/library/busybox/manifests/latest", "/v2/railwayapp/railpack-frontend/manifests/v0.46.1?ns=ghcr.io"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept", "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		if raw, _ := io.ReadAll(w.Body); w.Code != 200 || !strings.Contains(string(raw), "schemaVersion") {
			t.Errorf("%s: %d %.200s", path, w.Code, raw)
		}
	}
}
