// Command vps-sites is the web server for the static sites on the VPS, see internal/siteserver.
package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"vps-control/internal/siteserver"
)

func main() {
	log.SetFlags(0) // journald adds timestamps
	if len(os.Args) > 1 {
		log.Fatal("vps-control-sites.service starts this program. There is nothing to do by hand")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := siteserver.Serve(ctx, siteserver.Public, siteserver.Sockets, sayReady); err != nil {
		log.Fatalf("Error: %v", err)
	}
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
		log.Printf("Could not tell systemd that the sites are there: %v", err)
	}
}
