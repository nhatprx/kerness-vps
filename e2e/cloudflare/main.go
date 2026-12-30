// Command cloudflare is the small Cloudflare of the Go tests for the tests with a browser. It has the real addresses, so
// that the dashboard does not have to be a special one: run.sh starts it in a container without a network, where they lead
// to the container itself.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/domains"
)

const (
	login = "dash.cloudflare.com"
	trace = "1.1.1.1" // says which address a computer has on the internet
	home  = "203.0.113.5"
)

// doors are the names of the dashboard in the tests, and where cloudflared would bring their visitors.
var doors = map[string]string{"vps.example.com": domains.DoorSocket(domains.OwnerDoor), "dev.example.com": domains.DoorSocket(domains.DevDoor)}

// lead brings the visitors of a name to a socket, and says from which address they come. What they say themselves is replaced.
func lead(socket string, visitor *atomic.Value) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "door"
			r.Out.Header.Set("CF-Connecting-IP", visitor.Load().(string))
		},
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		}},
	}
}

// certificate is made anew each time. Its file is what the dashboard has to trust.
func certificate(file string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: slices.AppendSeq([]string{"api.cloudflare.com", login}, maps.Keys(doors)), IPAddresses: []net.IP{net.ParseIP(trace)}, IsCA: true, BasicConstraintsValid: true}
	raw, err := x509.CreateCertificate(rand.Reader, about, about, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	err = os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0o600)
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}, err
}

func run(file string) error {
	cert, err := certificate(file)
	if err != nil {
		return err
	}
	cloud := cloudflaretest.Make()
	cloud.URL = "https://" + login

	mux := http.NewServeMux()
	mux.Handle("api.cloudflare.com/client/v4/", http.StripPrefix("/client/v4", cloud))
	mux.Handle(login+"/", cloud)
	mux.HandleFunc(trace+"/cdn-cgi/trace", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ip="+home+"\n") })
	var visitor atomic.Value
	visitor.Store(home)
	for name, socket := range doors {
		mux.Handle(name+"/", lead(socket, &visitor))
	}
	mux.HandleFunc("POST localhost/visitor", func(_ http.ResponseWriter, r *http.Request) { visitor.Store(r.FormValue("address")) })
	// What the tests ask, because it has no pages: the owner who agrees, the owner who makes a token, and what is there.
	mux.HandleFunc("POST localhost/authorize", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, cloud.Authorize(r.FormValue("address")))
	})
	mux.HandleFunc("POST localhost/token", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, cloud.Token(cloudflaretest.Scopes))
	})
	mux.HandleFunc("POST localhost/records", func(w http.ResponseWriter, r *http.Request) {
		record := cloudflaretest.Record{Zone: "z1", TTL: 1}
		if err := json.NewDecoder(r.Body).Decode(&record); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		cloud.AddRecord(record)
	})
	mux.HandleFunc("GET localhost/state", func(w http.ResponseWriter, _ *http.Request) {
		tunnels := 0
		for _, t := range cloud.Tunnels() {
			if t.DeletedAt == nil {
				tunnels++
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"records": append([]cloudflaretest.Record{}, cloud.Records()...), "tunnels": tunnels, "signIns": cloud.Live()})
	})

	ended := make(chan error)
	for _, at := range []string{"127.0.0.1:443", trace + ":443"} {
		listener, err := tls.Listen("tcp", at, &tls.Config{Certificates: []tls.Certificate{cert}})
		if err != nil {
			return err
		}
		go func() { ended <- http.Serve(listener, mux) }()
	}
	control, err := net.Listen("tcp", "127.0.0.1:8443")
	if err != nil {
		return err
	}
	go func() { ended <- http.Serve(control, mux) }()
	fmt.Println("Ready")
	return <-ended
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("Usage: cloudflare CERTIFICATE_FILE")
	}
	log.Fatal(run(os.Args[1]))
}
