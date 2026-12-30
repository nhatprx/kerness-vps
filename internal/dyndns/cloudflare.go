package dyndns

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"

	"vps-control/internal/cloudflare"
)

// whoAmI tells everybody which address they have on the internet.
const (
	whoAmI  = "https://1.1.1.1/cdn-cgi/trace"
	whoAmI6 = "https://[2606:4700:4700::1111]/cdn-cgi/trace"
)

// publicIP asks Cloudflare which address the VPS has on the internet.
func publicIP(ctx context.Context, trace string) (netip.Addr, error) {
	ip, err := traced(ctx, trace)
	if err == nil && !ip.Is4() {
		err = errNoIP
	}
	return ip, err
}

var errNoIP = errors.New("Could not get the current IP from Cloudflare")

func traced(ctx context.Context, trace string) (netip.Addr, error) {
	failed := errNoIP
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, trace, nil)
	if err != nil {
		return netip.Addr{}, failed
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return netip.Addr{}, failed
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	if err != nil || res.StatusCode != http.StatusOK {
		return netip.Addr{}, failed
	}
	for line := range strings.Lines(string(raw)) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
			if ip, err := netip.ParseAddr(value); err == nil {
				return ip, nil
			}
		}
	}
	return netip.Addr{}, failed
}

// PublicAddresses are those that others on the internet see when the VPS asks them something: one of IPv4, and one of IPv6
// where there is such a thing.
func PublicAddresses(ctx context.Context) (list []netip.Addr) {
	for _, trace := range []string{whoAmI, whoAmI6} {
		if ip, err := traced(ctx, trace); err == nil {
			list = append(list, ip)
		}
	}
	return list
}

// newMark tells the records of this VPS from those of another one, such as one that the owner only tries out.
func newMark() string {
	number := make([]byte, 4)
	rand.Read(number)
	return cloudflare.Mark + " " + hex.EncodeToString(number)
}

// point makes the name lead to ip. It refuses a name that is in use for something else. takeOver is the owner's word that a
// name of another VPS shall lead here from now on.
func point(ctx context.Context, client cloudflare.Client, s settings, ip netip.Addr, takeOver bool) error {
	zone, err := client.Zone(ctx, s.Name)
	if err != nil {
		return cloudflare.Lacks(cloudflare.ZoneRight, err)
	}
	found, err := client.Records(ctx, zone.ID, s.Name)
	if err != nil {
		return cloudflare.Lacks(cloudflare.DNSRight, err)
	}
	// Not proxied, because Cloudflare's proxy does not carry WireGuard.
	want := cloudflare.Record{Type: "A", Name: s.Name, Content: ip.String(), TTL: 60, Comment: s.Mark}
	if len(found) == 0 {
		return cloudflare.Lacks(cloudflare.DNSRight, client.Put(ctx, zone.ID, "", want))
	}
	now := found[0]
	switch isMarked := now.Comment == cloudflare.Mark || strings.HasPrefix(now.Comment, cloudflare.Mark+" "); {
	case len(found) > 1 || now.Type != "A" || !isMarked:
		return cloudflare.InputError("The name " + s.Name + " is already used for something else. Choose a name that does not exist yet")
	case !s.isOurs(now.Comment) && !takeOver:
		return cloudflare.OtherVPSError(s.Name)
	}
	id := now.ID
	if now.ID = ""; now == want {
		return nil
	}
	return cloudflare.Lacks(cloudflare.DNSRight, client.Put(ctx, zone.ID, id, want))
}
