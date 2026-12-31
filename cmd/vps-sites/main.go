// Command vps-sites is the web server for the static sites on the VPS, see internal/siteserver. With "traffic" it is the
// proxy that counts the requests to the projects, see internal/traffic.
package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"vps-control/internal/siteserver"
	"vps-control/internal/traffic"
)

func main() {
	log.SetFlags(0) // journald adds timestamps
	folder, serve := traffic.CountsOfSites, serveSites
	switch {
	case len(os.Args) == 2 && os.Args[1] == "traffic":
		folder, serve = traffic.CountsOfProjects, serveProjects
	case len(os.Args) > 1:
		log.Fatal("vps-control-sites.service and vps-control-traffic.service start this program. There is nothing to do by hand")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	counter := traffic.NewCounter(folder)
	counting, end := context.WithCancel(context.Background()) // longer than ctx, for the last visitors
	written := make(chan struct{})
	go func() { defer close(written); counter.Run(counting) }()
	err := serve(ctx, counter)
	end()
	<-written
	if err != nil {
		log.Fatalf("Error: %v", err)
	}
}

func serveSites(ctx context.Context, counter *traffic.Counter) error {
	count := func(name string, site http.Handler) http.Handler {
		// The dashboard shows a site to its owner too, and that is no visit.
		return counter.Count(traffic.Target{Kind: traffic.OfSite, Name: name}, true, site)
	}
	return siteserver.Serve(ctx, siteserver.Public, siteserver.Sockets, count, sayReady)
}

func serveProjects(ctx context.Context, counter *traffic.Counter) error {
	return traffic.Serve(ctx, traffic.Behind, traffic.Folder, counter, sayReady)
}

// sayReady is what systemd waits for with Type=notify. An update stops the server from before only then.
func sayReady() {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return
	}
	conn, err := net.Dial("unixgram", socket)
	if err == nil {
		_, err = conn.Write([]byte("READY=1"))
		conn.Close()
	}
	if err != nil {
		log.Printf("Could not tell systemd that the server is there: %v", err)
	}
}
