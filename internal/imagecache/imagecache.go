// Package imagecache keeps the public images that Docker in the projects downloads, so that each comes from the internet
// only once. Docker asks it first, and goes to the registry itself when it gets no answer or an error.
//
// Projects do not trust each other, and all of them reach it. So it only reads. It asks the registries without any
// account, which means that nothing private can get in. Everything has its checksum as its name, and is compared with that
// before it is stored. A project can fill the cache with other images, but no more than that.
package imagecache

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"vps-control/internal/disk"
)

const (
	gib = 1 << 30

	mostBytes    = 10 * gib
	mostPart     = 10 // the cache has a tenth of the disk at most
	freePart     = 4  // and nothing while less than a quarter of the disk is free. The disk of the projects still grows
	unusedFor    = 60 * 24 * time.Hour
	mostManifest = 1 << 20 // those of large images have some 10 KB. Each request has one in memory
	mostToken    = 64 << 10

	perProject = 16 // requests at a time
	perVPS     = 64
	// Of connections, which cost memory also without a request.
	connectionsPerProject = 32
	connectionsPerVPS     = 256
	within                = time.Hour // for one download
)

// mostFiles is for small ones: with those, somebody could use up what the disk has for files, and the memory here. Tests
// make it smaller.
var mostFiles = 20_000

// hub is a registry with public images, and where it gives a token to everybody.
type hub struct{ api, token string }

var hubs = map[string]hub{
	"docker.io": {"https://registry-1.docker.io", "https://auth.docker.io/token?service=registry.docker.io"},
	"ghcr.io":   {"https://ghcr.io", "https://ghcr.io/token?service=ghcr.io"},
}

var (
	object = regexp.MustCompile(`^/v2/((?:[a-z0-9]+(?:[._-]+[a-z0-9]+)*/)*[a-z0-9]+(?:[._-]+[a-z0-9]+)*)/(manifests|blobs)/([^/]+)$`)
	tag    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	digest = regexp.MustCompile(`^sha256:([0-9a-f]{64})$`)
)

// Cache answers in the language of registries.
type Cache struct {
	dir    string
	hubs   map[string]hub
	client *http.Client
	space  func() (disk.Space, error)

	mu     sync.Mutex
	used   uint64 // bytes, with those that are still coming
	count  int    // files
	busy   map[string]int
	all    int
	tokens map[string]token
}

type token struct {
	text  string
	until time.Time
}

func Open(dir string) (*Cache, error) {
	c := &Cache{
		dir: dir, hubs: hubs, busy: map[string]int{}, tokens: map[string]token{},
		client: &http.Client{Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, Control: onlyPublic}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: time.Minute, ForceAttemptHTTP2: true,
		}, CheckRedirect: onlyHTTPS},
		space: func() (disk.Space, error) { return disk.Of(dir) },
	}
	for _, kind := range []string{"blobs", "manifests"} {
		if err := os.MkdirAll(filepath.Join(dir, kind), 0o700); err != nil {
			return nil, err
		}
	}
	// Those of the last time that did not come to an end.
	if err := errors.Join(os.RemoveAll(c.path("coming", "")), os.Mkdir(c.path("coming", ""), 0o700)); err != nil {
		return nil, err
	}
	files, err := c.files()
	if err != nil {
		return nil, err
	}
	c.count = len(files)
	for _, f := range files {
		if c.used += uint64(f.Size()); time.Since(f.ModTime()) > unusedFor {
			c.drop(f)
		}
	}
	c.shrink(0)
	return c, nil
}

// onlyPublic keeps a registry from sending the cache to an address on the VPS or in the network at home.
func onlyPublic(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := to.Addr().Unmap(); !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return errors.New("the address is not on the internet")
	}
	return nil
}

func onlyHTTPS(r *http.Request, via []*http.Request) error {
	if r.URL.Scheme != "https" || len(via) > 5 {
		return errors.New("the registry sends the cache somewhere else")
	}
	return nil
}

func (c *Cache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		refuse(w, http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	if r.URL.Path == "/v2/" || r.URL.Path == "/v2" {
		return
	}
	done, ok := c.enter(projectOf(r.RemoteAddr))
	if !ok {
		refuse(w, http.StatusTooManyRequests)
		return
	}
	defer done()
	ctx, cancel := context.WithTimeout(r.Context(), within)
	defer cancel()
	r = r.WithContext(ctx)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(within))

	name := cmp.Or(r.URL.Query().Get("ns"), "docker.io") // containerd says for which registry it asks
	_, isKnown := c.hubs[name]
	what := object.FindStringSubmatch(r.URL.Path)
	if !isKnown || what == nil || len(what[1]) > 255 {
		refuse(w, http.StatusNotFound)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	image, reference := source{name, what[1]}, what[3]
	sum := digest.FindStringSubmatch(reference)
	switch {
	case what[2] == "blobs" && sum != nil:
		c.blob(w, r, image, sum[1])
	case what[2] == "manifests" && (sum != nil || tag.MatchString(reference)):
		c.manifest(w, r, image, reference)
	default:
		refuse(w, http.StatusNotFound)
	}
}

// refuse says nothing more, because Docker then asks the registry itself, and shows its answer.
func refuse(w http.ResponseWriter, status int) { http.Error(w, http.StatusText(status), status) }

// projectOf is the network of an address. Each project has one of its own, in which it can take as many addresses as it likes.
func projectOf(address string) string {
	from, err := netip.ParseAddrPort(address)
	if err != nil {
		return ""
	}
	network, _ := from.Addr().Unmap().Prefix(24)
	return network.String()
}

// Limit lets nobody keep more than some connections to listener open. Docker goes to the registry when it finds none.
func Limit(listener net.Listener) net.Listener {
	return &limited{Listener: listener, open: map[string]int{}}
}

type limited struct {
	net.Listener
	mu   sync.Mutex
	open map[string]int
	all  int
}

func (l *limited) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		project := projectOf(conn.RemoteAddr().String())
		l.mu.Lock()
		isFull := l.open[project] >= connectionsPerProject || l.all >= connectionsPerVPS
		if !isFull {
			l.open[project]++
			l.all++
		}
		l.mu.Unlock()
		if !isFull {
			return &connection{Conn: conn, end: sync.OnceFunc(func() { l.leave(project) })}, nil
		}
		conn.Close()
	}
}

func (l *limited) leave(project string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all--
	if l.open[project]--; l.open[project] == 0 {
		delete(l.open, project)
	}
}

type connection struct {
	net.Conn
	end func()
}

func (c *connection) Close() error {
	defer c.end()
	return c.Conn.Close()
}

func (c *Cache) enter(project string) (done func(), ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy[project] >= perProject || c.all >= perVPS {
		return nil, false
	}
	c.busy[project]++
	c.all++
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.all--
		if c.busy[project]--; c.busy[project] == 0 {
			delete(c.busy, project)
		}
	}, true
}

// source is an image at a registry.
type source struct{ hub, name string }

// ask sends a request to the registry. An answer that is not good comes as a status.
func (c *Cache) ask(ctx context.Context, method string, from source, path string, header http.Header) (res *http.Response, status int) {
	for range 2 {
		text, err := c.token(ctx, from)
		if err != nil {
			return nil, http.StatusBadGateway
		}
		r, err := http.NewRequestWithContext(ctx, method, c.hubs[from.hub].api+"/v2/"+from.name+"/"+path, nil)
		if err != nil {
			return nil, http.StatusBadGateway
		}
		for _, name := range []string{"Accept", "Range"} {
			if values := header.Values(name); len(values) > 0 {
				r.Header[name] = values
			}
		}
		r.Header.Set("Accept-Encoding", "identity") // or the checksum is of something else
		r.Header.Set("Authorization", "Bearer "+text)
		res, err := c.client.Do(r)
		if err != nil {
			return nil, http.StatusBadGateway
		}
		switch res.StatusCode {
		case http.StatusOK, http.StatusPartialContent:
			return res, http.StatusOK
		case http.StatusUnauthorized: // the token is too old, or the image is private
			res.Body.Close()
			c.mu.Lock()
			delete(c.tokens, from.hub+" "+from.name)
			c.mu.Unlock()
			continue
		case http.StatusTooManyRequests:
			res.Body.Close()
			return nil, http.StatusTooManyRequests
		}
		res.Body.Close()
		break
	}
	return nil, http.StatusNotFound
}

// token is what a registry gives to everybody who wants to read a public image.
func (c *Cache) token(ctx context.Context, from source) (string, error) {
	key := from.hub + " " + from.name
	c.mu.Lock()
	known := c.tokens[key]
	c.mu.Unlock()
	if time.Now().Before(known.until) {
		return known.text, nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.hubs[from.hub].token+"&scope="+url.QueryEscape("repository:"+from.name+":pull"), nil)
	if err != nil {
		return "", err
	}
	res, err := c.client.Do(r)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var answer struct {
		Token   string `json:"token"`
		Seconds int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, mostToken)).Decode(&answer); err != nil || answer.Token == "" {
		return "", fmt.Errorf("no token, status %d", res.StatusCode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.tokens) >= 1000 { // somebody asks for all kinds of names
		clear(c.tokens)
	}
	c.tokens[key] = token{answer.Token, time.Now().Add(time.Duration(min(max(answer.Seconds, 60), 3600))*time.Second - 20*time.Second)}
	return answer.Token, nil
}

func (c *Cache) blob(w http.ResponseWriter, r *http.Request, from source, sum string) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", "sha256:"+sum)
	if file, err := os.Open(c.path("blobs", sum)); err == nil {
		defer file.Close()
		c.touch("blobs", sum)
		http.ServeContent(w, r, "", time.Time{}, file)
		return
	}
	res, status := c.ask(r.Context(), r.Method, from, "blobs/sha256:"+sum, r.Header)
	if res == nil {
		refuse(w, status)
		return
	}
	defer res.Body.Close()
	for _, name := range []string{"Content-Length", "Content-Range"} {
		if value := res.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	var keep *coming
	if res.StatusCode == http.StatusOK && res.ContentLength > 0 {
		keep = c.receive(uint64(res.ContentLength))
	}
	defer keep.end()
	if _, err := io.Copy(w, io.TeeReader(res.Body, keep)); err == nil {
		keep.finish("blobs", sum)
	}
}

func (c *Cache) manifest(w http.ResponseWriter, r *http.Request, from source, reference string) {
	if !digest.MatchString(reference) {
		// A tag moves, so the registry is asked each time what it stands for. Docker Hub does not count that question.
		res, status := c.ask(r.Context(), http.MethodHead, from, "manifests/"+reference, r.Header)
		if res == nil {
			refuse(w, status)
			return
		}
		res.Body.Close()
		now := res.Header.Get("Docker-Content-Digest")
		if !digest.MatchString(now) {
			refuse(w, http.StatusBadGateway)
			return
		}
		if r.Method == http.MethodHead {
			for _, name := range []string{"Content-Type", "Content-Length", "Docker-Content-Digest"} {
				w.Header().Set(name, res.Header.Get(name))
			}
			return
		}
		reference = now
	}
	sum := digest.FindStringSubmatch(reference)[1]
	raw, err := os.ReadFile(c.path("manifests", sum))
	if err == nil {
		c.touch("manifests", sum)
	} else {
		res, status := c.ask(r.Context(), http.MethodGet, from, "manifests/"+reference, r.Header)
		if res == nil {
			refuse(w, status)
			return
		}
		defer res.Body.Close()
		content, err := io.ReadAll(io.LimitReader(res.Body, mostManifest+1))
		if err != nil || len(content) > mostManifest || checksum(content) != sum {
			refuse(w, http.StatusBadGateway)
			return
		}
		kind := res.Header.Get("Content-Type")
		raw = append([]byte(kind+"\n"), content...)
		// The checksum says nothing about the kind. With a wrong one from the repository of somebody else, nobody could use this
		// image any more.
		if kind == kindOf(content) {
			keep := c.receive(uint64(len(raw)))
			defer keep.end()
			_, _ = keep.Write(raw)
			keep.finish("manifests", sum)
		}
	}
	kind, content, _ := bytes.Cut(raw, []byte("\n"))
	w.Header().Set("Content-Type", string(kind))
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("Docker-Content-Digest", reference)
	if r.Method != http.MethodHead {
		_, _ = w.Write(content)
	}
}

// kindOf is what a manifest says about itself, or "" for one that is not worth storing. OCI lets it leave that out.
func kindOf(content []byte) string {
	var m struct {
		MediaType         string `json:"mediaType"`
		Manifests, Layers json.RawMessage
	}
	switch err := json.Unmarshal(content, &m); {
	case err != nil:
		return ""
	case m.MediaType != "":
		return m.MediaType
	case m.Manifests != nil && m.Layers == nil:
		return "application/vnd.oci.image.index.v1+json"
	case m.Layers != nil && m.Manifests == nil:
		return "application/vnd.oci.image.manifest.v1+json"
	}
	return ""
}

func checksum(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func (c *Cache) path(kind, name string) string { return filepath.Join(c.dir, kind, name) }

func (c *Cache) touch(kind, name string) {
	now := time.Now()
	_ = os.Chtimes(c.path(kind, name), now, now)
}

type stored struct {
	os.FileInfo
	path string
}

// files has first what nobody has used for the longest time.
func (c *Cache) files() (all []stored, err error) {
	for _, kind := range []string{"blobs", "manifests"} {
		entries, err := os.ReadDir(c.path(kind, ""))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if info, err := e.Info(); err == nil {
				all = append(all, stored{info, c.path(kind, e.Name())})
			}
		}
	}
	slices.SortFunc(all, func(a, b stored) int { return a.ModTime().Compare(b.ModTime()) })
	return all, nil
}

// drop needs the lock, except at the start.
func (c *Cache) drop(f stored) {
	if os.Remove(f.path) == nil {
		c.used -= min(c.used, uint64(f.Size()))
		c.count--
	}
}

// shrink makes room for so many bytes more, and says whether there is. It needs the lock, except at the start.
func (c *Cache) shrink(more uint64) bool {
	now, err := c.space()
	if err != nil {
		return false
	}
	size := now.Used + now.Available
	most := min(mostBytes, size/mostPart)
	if limit := c.used + now.Available; limit < size/freePart {
		most = 0
	} else {
		most = min(most, limit-size/freePart)
	}
	fits := more <= most/2 // one file must not push out all others
	if !fits {
		more = 0
	}
	files := mostFiles - 1
	if c.used+more <= most && c.count <= files {
		return fits
	}
	if c.count > files {
		files -= mostFiles / 10 // or the next ones would each look through all of them
	}
	all, err := c.files()
	if err != nil {
		return false
	}
	for _, f := range all {
		if c.used+more <= most && c.count <= files {
			break
		}
		c.drop(f)
	}
	return fits && c.used+more <= most
}

// coming is a file that is being stored. The nil one stores nothing. A project gets its image also when the disk fails.
type coming struct {
	cache          *Cache
	file           *os.File
	size, got      uint64
	sum            hash.Hash
	failed, isKept bool
}

func (c *Cache) receive(size uint64) *coming {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.shrink(size) {
		return nil
	}
	file, err := os.CreateTemp(c.path("coming", ""), "")
	if err != nil {
		return nil
	}
	c.used += size
	return &coming{cache: c, file: file, size: size, sum: sha256.New()}
}

func (k *coming) Write(p []byte) (int, error) {
	if k == nil || k.failed {
		return len(p), nil
	}
	if k.got += uint64(len(p)); k.got > k.size {
		k.failed = true // more than it said
		return len(p), nil
	}
	_, err := k.file.Write(p)
	k.failed = err != nil
	k.sum.Write(p)
	return len(p), nil
}

// finish stores a file that is complete. A manifest was compared with its checksum before, because its type is in front of it.
func (k *coming) finish(kind, sum string) {
	if k == nil || k.failed || k.got != k.size || kind == "blobs" && hex.EncodeToString(k.sum.Sum(nil)) != sum {
		return
	}
	// Without the sync, a power cut could leave a file of zeros under the name of its checksum.
	if errors.Join(k.file.Sync(), k.file.Close()) != nil {
		return
	}
	k.cache.mu.Lock()
	defer k.cache.mu.Unlock()
	to := k.cache.path(kind, sum)
	if _, err := os.Stat(to); err == nil {
		return // another project was faster
	}
	if k.isKept = os.Rename(k.file.Name(), to) == nil; k.isKept {
		k.cache.count++
	}
}

func (k *coming) end() {
	if k == nil || k.isKept {
		return
	}
	k.file.Close()
	os.Remove(k.file.Name())
	k.cache.mu.Lock()
	defer k.cache.mu.Unlock()
	k.cache.used -= min(k.cache.used, k.size)
}
