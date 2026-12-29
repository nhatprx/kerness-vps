package dyndns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// mark is the comment on the records made here. Records without it belong to something else, such as a website.
const mark = "vps-control"

type record struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"` // Cloudflare's proxy does not carry WireGuard
	Comment string `json:"comment"`
}

type cloudflare struct{ api, trace string }

// publicIP asks Cloudflare which address the VPS has on the internet.
func (c cloudflare) publicIP(ctx context.Context) (netip.Addr, error) {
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
func (c cloudflare) point(ctx context.Context, token, name string, ip netip.Addr) error {
	zone, err := c.zone(ctx, token, name)
	if err != nil {
		return err
	}
	records := "/zones/" + url.PathEscape(zone) + "/dns_records"
	var found []record
	if err := c.call(ctx, token, http.MethodGet, records+"?name="+url.QueryEscape(name), nil, &found); err != nil {
		return err
	}
	want := record{Type: "A", Name: name, Content: ip.String(), TTL: 60, Comment: mark}
	switch {
	case len(found) == 0:
		return c.call(ctx, token, http.MethodPost, records, want, nil)
	case len(found) > 1 || found[0].Type != "A" || found[0].Comment != mark:
		return fmt.Errorf("The name %s is already used for something else. Choose a name that does not exist yet", name)
	}
	id := found[0].ID
	if found[0].ID = ""; found[0] == want {
		return nil
	}
	return c.call(ctx, token, http.MethodPut, records+"/"+url.PathEscape(id), want, nil)
}

// zone finds the domain that name belongs to: for vps.home.example.com that may be home.example.com or example.com.
func (c cloudflare) zone(ctx context.Context, token, name string) (string, error) {
	for domain := name; strings.Contains(domain, "."); _, domain, _ = strings.Cut(domain, ".") {
		var zones []struct {
			ID string `json:"id"`
		}
		if err := c.call(ctx, token, http.MethodGet, "/zones?name="+url.QueryEscape(domain), nil, &zones); err != nil {
			return "", err
		}
		if len(zones) == 1 {
			return zones[0].ID, nil
		}
	}
	return "", fmt.Errorf("This token has no permission for the domain of %s", name)
}

func (c cloudflare) call(ctx context.Context, token, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.api+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("Could not connect to Cloudflare")
	}
	defer res.Body.Close()
	var reply struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply); err != nil {
		return fmt.Errorf("Cloudflare gave an answer that is not valid (%d)", res.StatusCode)
	}
	if !reply.Success {
		reason := http.StatusText(res.StatusCode)
		if len(reply.Errors) > 0 {
			reason = reply.Errors[0].Message
		}
		return fmt.Errorf("Cloudflare refused: %s", reason)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(reply.Result, out)
}
