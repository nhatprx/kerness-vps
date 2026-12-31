package domains

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	nsOne = "173.245.58.1"
	nsTwo = "173.245.59.2"
	edge  = "104.16.1.1"
)

// world is an internet with DNS servers that know what records says, and a server that is Cloudflare to visitors. Its
// certificate is for example.com and *.example.com.
type world struct {
	t       *testing.T
	mu      sync.Mutex
	records map[string]map[string]string // by server and name: an address, or servers for "NS example.com."
	asked   []string                     // SERVER NAME
	dialled []string
	servers map[string]string // where the servers really are
}

func newWorld(t *testing.T, visit http.HandlerFunc) (*world, visitor) {
	w := &world{t: t, servers: map[string]string{}, records: map[string]map[string]string{
		"1.1.1.1": {"NS example.com.": "ns1.example.net.", "ns1.example.net.": nsOne}, nsOne: {"shop.example.com.": edge},
	}}
	srv := httptest.NewTLSServer(visit)
	t.Cleanup(srv.Close)
	w.servers[edge+":443"] = srv.Listener.Addr().String()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return w, visitor{dial: w.dial, resolvers: []string{"1.1.1.1"}, tls: &tls.Config{RootCAs: roots}}
}

func (w *world) dial(ctx context.Context, network, address string) (net.Conn, error) {
	w.mu.Lock()
	w.dialled = append(w.dialled, address)
	real := w.servers[address]
	w.mu.Unlock()
	host, port, _ := net.SplitHostPort(address)
	if port == "53" {
		mine, theirs := net.Pipe() // a stream, so with the length in front of each message
		go w.answer(theirs, host)
		return mine, nil
	}
	if real == "" {
		return nil, errors.New("nobody is there")
	}
	return new(net.Dialer).DialContext(ctx, network, real)
}

func (w *world) answer(conn net.Conn, server string) {
	defer conn.Close()
	size := make([]byte, 2)
	if _, err := conn.Read(size); err != nil {
		return
	}
	raw := make([]byte, int(size[0])<<8|int(size[1]))
	if _, err := conn.Read(raw); err != nil {
		return
	}
	var m dnsmessage.Message
	if err := m.Unpack(raw); err != nil {
		w.t.Error(err)
		return
	}
	q := m.Questions[0]
	name := q.Name.String()
	key := name
	if q.Type == dnsmessage.TypeNS {
		key = "NS " + name
	}
	w.mu.Lock()
	w.asked = append(w.asked, server+" "+name)
	known, isServer := w.records[server]
	found := known[key]
	w.mu.Unlock()
	if !isServer {
		return // it does not answer
	}
	m.Response, m.Authoritative, m.Additionals = true, true, nil
	about := dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 300}
	switch {
	case found == "":
		m.RCode = dnsmessage.RCodeNameError
	case q.Type == dnsmessage.TypeNS:
		for _, ns := range strings.Fields(found) {
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: about, Body: &dnsmessage.NSResource{NS: dnsmessage.MustNewName(ns)}})
		}
	default:
		m.Answers = []dnsmessage.Resource{{Header: about, Body: &dnsmessage.AResource{A: [4]byte(net.ParseIP(found).To4())}}}
	}
	raw, err := m.Pack()
	if err != nil {
		w.t.Error(err)
		return
	}
	_, _ = conn.Write(append([]byte{byte(len(raw) >> 8), byte(len(raw))}, raw...))
}

func TestAskingForAName(t *testing.T) {
	says := func(code int, text string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "shop.example.com" || r.URL.Path != "/" {
				t.Errorf("asked for %s%s", r.Host, r.URL.Path)
			}
			if text != "" {
				w.Header().Set("Content-Type", "text/plain")
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(text))
		}
	}
	for name, one := range map[string]struct {
		visit  http.HandlerFunc
		change func(w *world)
		want   answer
	}{
		"it works":                      {visit: says(200, "hello"), want: works},
		"an app that sends people on":   {visit: http.RedirectHandler("http://192.168.1.1/", 302).ServeHTTP, want: works},
		"an app with an error":          {visit: says(500, "oh"), want: works},
		"a page that is not there":      {visit: says(404, "not found"), want: works},
		"cloudflared does not know it":  {visit: says(404, ""), want: empty},
		"nobody behind it":              {visit: says(502, "Bad gateway"), want: silent},
		"no tunnel":                     {visit: says(530, "error code: 1033"), want: notYet},
		"no record":                     {change: func(w *world) { w.records[nsOne] = map[string]string{} }, want: notYet},
		"the DNS server does not say":   {change: func(w *world) { delete(w.records, nsOne) }, want: unknown},
		"no DNS at all":                 {change: func(w *world) { w.records = nil }, want: unknown},
		"Cloudflare cannot be reached":  {change: func(w *world) { delete(w.servers, edge+":443") }, want: unknown},
		"an address at home":            {change: func(w *world) { w.records[nsOne]["shop.example.com."] = "192.168.1.1" }, want: unknown},
		"a DNS server at home":          {change: func(w *world) { w.records["1.1.1.1"]["ns1.example.net."] = "192.168.1.1" }, want: unknown},
		"an address of somebody else's": {change: func(w *world) { w.records[nsOne]["shop.example.com."] = "8.8.8.8" }, want: unknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			visit := one.visit
			if visit == nil {
				visit = func(http.ResponseWriter, *http.Request) { t.Error("somebody came") }
			}
			w, v := newWorld(t, visit)
			if one.change != nil {
				one.change(w)
			}
			if got, problem := v.ask(t.Context(), "example.com", "shop.example.com"); got != one.want || (got == notYet) != (problem != "") && got != empty {
				t.Errorf("answer %d %q instead of %d", got, problem, one.want)
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			// The name must not get into the memory of a public server before it is there.
			if slices.Contains(w.asked, "1.1.1.1 shop.example.com.") {
				t.Errorf("asked %q", w.asked)
			}
			for _, address := range w.dialled {
				if !slices.Contains([]string{"1.1.1.1:53", nsOne + ":53", edge + ":443"}, address) {
					t.Errorf("called %s", address)
				}
			}
		})
	}
}

// One of the servers can be behind the others.
func TestAllDNSServersHaveToKnowTheName(t *testing.T) {
	w, v := newWorld(t, func(http.ResponseWriter, *http.Request) { t.Error("somebody came") })
	w.records["1.1.1.1"]["NS example.com."] = "ns1.example.net. ns2.example.net."
	w.records["1.1.1.1"]["ns2.example.net."] = nsTwo
	w.records[nsTwo] = map[string]string{}
	if got, _ := v.ask(t.Context(), "example.com", "shop.example.com"); got != notYet {
		t.Errorf("answer %d", got)
	}
}

func TestNoCertificateYet(t *testing.T) {
	w, v := newWorld(t, func(http.ResponseWriter, *http.Request) { t.Error("somebody came") })
	w.records["1.1.1.1"]["NS example.org."] = "ns1.example.net."
	w.records[nsOne]["shop.example.org."] = edge
	if got, problem := v.ask(t.Context(), "example.org", "shop.example.org"); got != notYet || problem != "Cloudflare has no certificate for it yet" {
		t.Errorf("answer %d %q", got, problem)
	}
}

func TestAnAppThatTakesItsTime(t *testing.T) {
	_, v := newWorld(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if got, _ := v.ask(ctx, "example.com", "shop.example.com"); got != silent {
		t.Errorf("answer %d", got)
	}
}
