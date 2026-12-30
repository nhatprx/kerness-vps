// Command cloudflare is the small Cloudflare of the Go tests for the tests with a browser. It has the real addresses, so
// that the dashboard does not have to be a special one: run.sh starts it in a container without a network, where they lead
// to the container itself.
package main

import (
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
	"math/big"
	"net"
	"net/http"
	"os"
	"time"

	"vps-control/internal/cloudflare/cloudflaretest"
)

const (
	login = "dash.cloudflare.com"
	trace = "1.1.1.1" // says which address a computer has on the internet
	home  = "203.0.113.5"
)

// certificate is made anew each time. Its file is what the dashboard has to trust.
func certificate(file string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{"api.cloudflare.com", login}, IPAddresses: []net.IP{net.ParseIP(trace)}, IsCA: true, BasicConstraintsValid: true}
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
