// Package cloudflare is the small part of the Cloudflare API that the dashboard needs.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	API = "https://api.cloudflare.com/client/v4"
	// Mark is the comment on the DNS records made here. Records without it belong to something else, such as a website.
	Mark = "vps-control"
)

var (
	ErrBadName  = errors.New("This domain name is not valid. A valid example: shop.example.com")
	ErrBadToken = errors.New("The Cloudflare token is not valid")
	ErrNoZone   = errors.New("This token has no permission for the domain")

	validName  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	validToken = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
)

func Check(name, token string) error {
	if len(name) > 253 || !validName.MatchString(name) {
		return ErrBadName
	}
	if !validToken.MatchString(token) {
		return ErrBadToken
	}
	return nil
}

type Client struct{ API, Token string }

type Record struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"` // 1 means automatic, the only value for a proxied record
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment"`
}

// Zone is a domain that the owner has at Cloudflare.
type Zone struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Account struct {
		ID string `json:"id"`
	} `json:"account"`
}

// Refusal is an answer of Cloudflare, as opposed to a failure to reach it.
type Refusal struct {
	Status  int
	Message string
}

func (r Refusal) Error() string { return "Cloudflare refused: " + r.Message }

// IsDenied tells whether the token was not enough for a request.
func IsDenied(err error) bool {
	var r Refusal
	return errors.As(err, &r) && (r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden)
}

func IsMissing(err error) bool {
	var r Refusal
	return errors.As(err, &r) && r.Status == http.StatusNotFound
}

// Zone finds the domain that name belongs to: for vps.home.example.com that may be home.example.com or example.com.
func (c Client) Zone(ctx context.Context, name string) (Zone, error) {
	for domain := name; strings.Contains(domain, "."); _, domain, _ = strings.Cut(domain, ".") {
		var zones []Zone
		if err := c.Call(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(domain), nil, &zones); err != nil {
			return Zone{}, err
		}
		if len(zones) == 1 {
			return zones[0], nil
		}
	}
	return Zone{}, fmt.Errorf("%w of %s", ErrNoZone, name)
}

func (c Client) Records(ctx context.Context, zone, name string) (found []Record, err error) {
	err = c.Call(ctx, http.MethodGet, recordsPath(zone)+"?name="+url.QueryEscape(name), nil, &found)
	return found, err
}

// Put creates a record, or replaces the one with this ID.
func (c Client) Put(ctx context.Context, zone, id string, r Record) error {
	if id == "" {
		return c.Call(ctx, http.MethodPost, recordsPath(zone), r, nil)
	}
	return c.Call(ctx, http.MethodPut, recordsPath(zone)+"/"+url.PathEscape(id), r, nil)
}

func (c Client) Delete(ctx context.Context, zone, id string) error {
	return c.Call(ctx, http.MethodDelete, recordsPath(zone)+"/"+url.PathEscape(id), nil, nil)
}

func recordsPath(zone string) string { return "/zones/" + url.PathEscape(zone) + "/dns_records" }

func (c Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.API+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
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
		return Refusal{res.StatusCode, reason}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(reply.Result, out)
}
