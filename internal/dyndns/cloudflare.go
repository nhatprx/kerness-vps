package dyndns

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"

	"vps-control/internal/cloudflare"
)

type endpoints struct{ api, trace string }

// publicIP asks Cloudflare which address the VPS has on the internet.
func (c endpoints) publicIP(ctx context.Context) (netip.Addr, error) {
	failed := errors.New("Could not get the current IP from Cloudflare")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.trace, nil)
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
			if ip, err := netip.ParseAddr(value); err == nil && ip.Is4() {
				return ip, nil
			}
		}
	}
	return netip.Addr{}, failed
}

// point makes name lead to ip. It refuses a name that is in use for something else.
func (c endpoints) point(ctx context.Context, token, name string, ip netip.Addr) error {
	client := cloudflare.Client{API: c.api, Token: token}
	zone, err := client.Zone(ctx, name)
	if err != nil {
		return err
	}
	found, err := client.Records(ctx, zone.ID, name)
	if err != nil {
		return err
	}
	// Not proxied, because Cloudflare's proxy does not carry WireGuard.
	want := cloudflare.Record{Type: "A", Name: name, Content: ip.String(), TTL: 60, Comment: cloudflare.Mark}
	switch {
	case len(found) == 0:
		return client.Put(ctx, zone.ID, "", want)
	case len(found) > 1 || found[0].Type != "A" || found[0].Comment != cloudflare.Mark:
		return fmt.Errorf("The name %s is already used for something else. Choose a name that does not exist yet", name)
	}
	id := found[0].ID
	if found[0].ID = ""; found[0] == want {
		return nil
	}
	return client.Put(ctx, zone.ID, id, want)
}
