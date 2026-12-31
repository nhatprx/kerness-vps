// Package siteserver is the web server for static sites, the program vps-sites. It is apart from package sites and from the
// dashboard, so that an update only has to exchange it when it has changed itself. What it is built from must not contain
// the version of a release.
package siteserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// Both are made by deploy/install.sh. Public holds what visitors see: a folder per site, and in it one per deployment.
	Public  = "/var/lib/vps-control-sites"
	Sockets = "/var/lib/vps-control-web/sites"

	LiveFile    = "live.json" // a Live
	FilesFolder = "files"     // of a deployment
	GzipFolder  = "gzip"      // smaller versions of the same files, where that helps
)

// Live tells which deployment visitors see.
type Live struct {
	Deployment int  `json:"deployment"`
	SinglePage bool `json:"singlePage"`
}

// ValidName is for the name of a site.
var ValidName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,28}[a-z0-9])?$`)

// Socket is where the web server answers for a site.
func Socket(name string) string { return Sockets + "/" + name + ".sock" }

// Handler serves the live deployment in a folder.
func Handler(folder string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Cloudflare says how the visitor came. Without its setting "Always Use HTTPS" it lets http:// through. The dashboard,
		// which shows a site to its owner, does not say anything.
		if r.Header.Get("X-Forwarded-Proto") == "http" {
			http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusMovedPermanently)
			return
		}
		var now Live
		raw, err := os.ReadFile(filepath.Join(folder, LiveFile))
		if errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "This site has no content yet", http.StatusNotFound)
			return
		}
		if err == nil {
			err = json.Unmarshal(raw, &now)
		}
		var root *os.Root
		if err == nil {
			root, err = os.OpenRoot(filepath.Join(folder, strconv.Itoa(now.Deployment)))
		}
		if err != nil {
			log.Printf("%s: %v", folder, err)
			http.Error(w, "This site is not available", http.StatusInternalServerError)
			return
		}
		defer root.Close()
		deployment{root, now.SinglePage}.serve(w, r)
	})
}

type deployment struct {
	root         *os.Root
	isSinglePage bool
}

func (d deployment) has(name string) bool {
	info, err := d.root.Stat(FilesFolder + name)
	return err == nil && info.Mode().IsRegular()
}

func (d deployment) serve(w http.ResponseWriter, r *http.Request) {
	name := path.Clean("/" + r.URL.Path)
	isFolder := strings.HasSuffix(r.URL.Path, "/")
	switch {
	case strings.ContainsAny(name, "\\\x00"):
		name = ""
	case !isFolder && d.has(name):
	case isFolder && d.has(path.Join(name, "index.html")): // before a page with the name of the folder
		name = path.Join(name, "index.html")
	case name != "/" && d.has(name+".html"):
		name += ".html"
	case d.has(path.Join(name, "index.html")): // relative links in the page only work with the slash
		http.Redirect(w, r, (&url.URL{Path: name + "/", RawQuery: r.URL.RawQuery}).String(), http.StatusMovedPermanently)
		return
	case d.isSinglePage && (path.Ext(name) == "" || strings.Contains(r.Header.Get("Accept"), "text/html")):
		name = "/index.html"
	default:
		name = ""
	}
	if name == "" {
		d.notFound(w, r)
		return
	}
	d.send(w, r, name)
}

func (d deployment) notFound(w http.ResponseWriter, r *http.Request) {
	page, err := d.root.Open(FilesFolder + "/404.html")
	if err != nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	defer page.Close()
	info, err := page.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Type", contentType("404.html"))
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, page) // little by little, because it can be large. The visitor is gone if this fails
	}
}

func (d deployment) send(w http.ResponseWriter, r *http.Request, name string) {
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	h.Set("Cache-Control", caching(name))
	folder := FilesFolder
	if IsText(name) {
		h.Set("Vary", "Accept-Encoding")
		if _, err := d.root.Stat(GzipFolder + name); err == nil && acceptsGzip(r) {
			folder = GzipFolder
			h.Set("Content-Encoding", "gzip")
		}
	}
	file, err := d.root.Open(folder + name)
	if err != nil {
		http.Error(w, "This site is not available", http.StatusInternalServerError)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.Error(w, "This site is not available", http.StatusInternalServerError)
		return
	}
	// Files are written once, so the time tells versions apart, also after going back to an earlier deployment.
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size()))
	http.ServeContent(w, r, "", time.Time{}, file)
}

func acceptsGzip(r *http.Request) bool {
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		coding, quality, _ := strings.Cut(strings.ReplaceAll(part, " ", ""), ";")
		if coding == "gzip" {
			return strings.Trim(quality, "q=0.") != "" || quality == ""
		}
	}
	return false
}

// A name with a hash of the content in it, as build tools make them: index-B7f_x2Qa.js or main.3f9a1c02.css.
// The first kind counts only for scripts and styles: people give pictures names like hero-iPhone15.png, and then change them.
var (
	generatedFolder = regexp.MustCompile(`^/(_astro|_next/static|_app/immutable)/`)
	hashedAsset     = regexp.MustCompile(`/assets/(?:[^/]+/)*[^/]*-([A-Za-z0-9_-]{8})\.(?:js|mjs|css)$`)
	wordAndNumber   = regexp.MustCompile(`^[A-Za-z]+[0-9]+$`) // more likely from a person, such as Version2
	hexHash         = regexp.MustCompile(`\.([0-9a-f]{8,})\.(?:chunk\.)?[a-z0-9]+$`)
	digit           = regexp.MustCompile(`[0-9]`)
	lower           = regexp.MustCompile(`[a-z]`)
	upper           = regexp.MustCompile(`[A-Z]`)
)

// caching lets browsers keep a file for ever only if its name is sure to change with its content. A wrong guess would
// leave visitors with an old file that nobody can take back, while asking again costs next to nothing.
func caching(name string) string {
	isHashed := generatedFolder.MatchString(name)
	if found := hashedAsset.FindStringSubmatch(name); found != nil {
		isHashed = isHashed || digit.MatchString(found[1]) && lower.MatchString(found[1]) && upper.MatchString(found[1]) && !wordAndNumber.MatchString(found[1])
	}
	if found := hexHash.FindStringSubmatch(name); found != nil {
		isHashed = isHashed || digit.MatchString(found[1]) && lower.MatchString(found[1])
	}
	if isHashed {
		return "public, max-age=31536000, immutable"
	}
	return "public, max-age=0, must-revalidate"
}

// types are the same on every machine, unlike those of package mime.
var types = map[string]string{
	".html": "text/html", ".htm": "text/html", ".css": "text/css", ".js": "text/javascript", ".mjs": "text/javascript",
	".json": "application/json", ".map": "application/json", ".webmanifest": "application/manifest+json",
	".xml": "application/xml", ".rss": "application/rss+xml", ".atom": "application/atom+xml",
	".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv", ".vtt": "text/vtt", ".ics": "text/calendar",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".bmp": "image/bmp",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".wav": "audio/wav", ".flac": "audio/flac",
	".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".pdf": "application/pdf", ".wasm": "application/wasm", ".zip": "application/zip", ".gz": "application/gzip",
	".glb": "model/gltf-binary", ".gltf": "model/gltf+json",
}

func contentType(name string) string {
	kind, ok := types[strings.ToLower(path.Ext(name))]
	switch {
	case !ok:
		return "application/octet-stream"
	case IsText(name):
		return kind + "; charset=utf-8"
	}
	return kind
}

// IsText is for files that become much smaller when they are compressed.
func IsText(name string) bool {
	kind := types[strings.ToLower(path.Ext(name))]
	return strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "json") || strings.HasSuffix(kind, "xml")
}
