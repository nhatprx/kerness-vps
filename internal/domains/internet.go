package domains

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"
)

// internet asks for a name as somebody elsewhere would, but goes to the DNS servers of the domain itself. A server in
// between, like that of the network at home, would remember for a long time that a name is not there yet.
var internet = visitor{dial: new(net.Dialer).DialContext, resolvers: []string{"1.1.1.1", "1.0.0.1"}}

type visitor struct {
	dial      func(ctx context.Context, network, address string) (net.Conn, error)
	resolvers []string // public ones. They only hear which servers a domain has, never the new name.
	tls       *tls.Config
}

// ofCloudflare is from https://www.cloudflare.com/ips-v4. DNS answers can name any address, also one at home, and the
// VPS goes to none but these.
var ofCloudflare = func() (list []netip.Prefix) {
	for _, one := range []string{
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
		"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	} {
		list = append(list, netip.MustParsePrefix(one))
	}
	return list
}()

func isCloudflare(at netip.Addr) bool {
	return slices.ContainsFunc(ofCloudflare, func(p netip.Prefix) bool { return p.Contains(at.Unmap()) })
}

const (
	dnsWithin    = 4 * time.Second // for each server
	answerWithin = 8 * time.Second
	agent        = "vps-control"
)

// lookAt asks one DNS server. Go remembers no answers.
func (v visitor) lookAt(server string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return v.dial(ctx, network, net.JoinHostPort(server, "53"))
	}}
}

// serversOf finds the DNS servers of a domain at Cloudflare.
func (v visitor) serversOf(ctx context.Context, zone string) (servers []string) {
	ctx, cancel := context.WithTimeout(ctx, dnsWithin)
	defer cancel()
	for _, one := range v.resolvers {
		resolver := v.lookAt(one)
		names, _ := resolver.LookupNS(ctx, zone+".") // what it could read is in there also with an error
		for _, ns := range names {
			found, _ := resolver.LookupNetIP(ctx, "ip4", ns.Host)
			if at := slices.IndexFunc(found, isCloudflare); at >= 0 {
				servers = append(servers, found[at].Unmap().String())
			}
		}
		if len(servers) > 0 {
			break
		}
	}
	return servers
}

// ask says whether visitors get through. problem is for the page, when they do not yet.
func (v visitor) ask(ctx context.Context, zone, name string) (found answer, problem string) {
	var edge netip.Addr
	for _, server := range v.serversOf(ctx, zone) {
		asked, cancel := context.WithTimeout(ctx, dnsWithin)
		list, err := v.lookAt(server).LookupNetIP(asked, "ip4", name+".")
		cancel()
		var refused *net.DNSError
		if errors.As(err, &refused) && refused.IsNotFound { // one that does not know it is enough to send visitors away
			return notYet, "The DNS servers of Cloudflare do not know it yet"
		}
		if at := slices.IndexFunc(list, isCloudflare); at >= 0 {
			edge = list[at].Unmap()
		}
	}
	if !edge.IsValid() {
		return unknown, ""
	}
	return v.open(ctx, edge, name)
}

// open gets the first page from Cloudflare, without following it to anywhere else.
func (v visitor) open(ctx context.Context, edge netip.Addr, name string) (found answer, problem string) {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	var isThere, isSecure bool
	transport := &http.Transport{
		DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			raw, err := v.dial(ctx, network, net.JoinHostPort(edge.String(), "443"))
			if err != nil {
				return nil, err
			}
			isThere = true
			config := &tls.Config{ServerName: name}
			if v.tls != nil {
				config.RootCAs = v.tls.RootCAs
			}
			conn := tls.Client(raw, config)
			if err := conn.HandshakeContext(ctx); err != nil {
				raw.Close()
				return nil, err
			}
			isSecure = true
			return conn, nil
		},
		DisableKeepAlives: true,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+name+"/", nil)
	if err != nil {
		return unknown, ""
	}
	req.Header.Set("User-Agent", agent)
	res, err := transport.RoundTrip(req)
	switch {
	case err != nil && !isThere:
		return unknown, ""
	case err != nil && !isSecure:
		return notYet, "Cloudflare has no certificate for it yet"
	case err != nil: // cloudflared waits for an app that takes its time
		return silent, ""
	}
	defer res.Body.Close()
	return meaning(res)
}

func meaning(res *http.Response) (found answer, problem string) {
	switch code := res.StatusCode; {
	case code == http.StatusBadGateway, code == http.StatusGatewayTimeout: // cloudflared found nobody behind the name
		return silent, ""
	case code >= 520 && code <= 530: // only Cloudflare says these
		return notYet, "Cloudflare does not lead it to this VPS yet"
	case code == http.StatusNotFound && res.Header.Get("Content-Type") == "":
		if one, _ := io.ReadFull(res.Body, make([]byte, 1)); one == 0 {
			return empty, "The VPS does not know it yet"
		}
	}
	return works, ""
}
