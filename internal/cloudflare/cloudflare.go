// Package cloudflare is the small part of the Cloudflare API that the dashboard needs.
package cloudflare

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	API = "https://api.cloudflare.com/client/v4"
	// Mark is the comment on the DNS records made here. Records without it belong to something else, such as a website.
	Mark = "vps-control"

	userAgent = "vps-control"
)

var (
	ErrBadName  = errors.New("This domain name is not valid. A valid example: shop.example.com")
	ErrBadToken = errors.New("The Cloudflare token is not valid")
	ErrNoZone   = errors.New("This token has no permission for the domain")

	validName  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	validToken = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
)

func Check(name, token string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	return CheckToken(token)
}

func CheckName(name string) error {
	if len(name) > 253 || !validName.MatchString(name) {
		return ErrBadName
	}
	return nil
}

// CheckToken is for an API token that somebody typed in. The form of a token from a sign-in is Cloudflare's own business.
func CheckToken(token string) error {
	if !validToken.MatchString(token) {
		return ErrBadToken
	}
	return nil
}

type Client struct {
	API, Token string
	// refused hears of a token that Cloudflare does not know any more. It may be nil.
	refused func(token string)
}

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
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"account"`
}

// Refusal is an answer of Cloudflare, as opposed to a failure to reach it.
type Refusal struct {
	Status  int
	Code    int // Cloudflare's own number for the reason
	Message string
}

func (r Refusal) Error() string { return "Cloudflare refused: " + r.Message }

// IsDenied tells whether the token was not enough for a request.
func IsDenied(err error) bool {
	var r Refusal
	return errors.As(err, &r) && (r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden)
}

// isDead tells whether Cloudflare does not know the token. A list of domains answers that with 403 and this code, all else
// with 401. A missing permission can have the same code, so this is a reason to look, not a proof.
func isDead(err error) bool {
	var r Refusal
	return errors.As(err, &r) && (r.Status == http.StatusUnauthorized || r.Code == 9109)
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

// Zones are all domains that the token can see.
func (c Client) Zones(ctx context.Context) ([]Zone, error) {
	return all[Zone](ctx, c, "/zones", url.Values{"per_page": {"50"}}) // more are not allowed
}

// Marked are the records of a zone that some VPS Control made, not only this one.
func (c Client) Marked(ctx context.Context, zone string) ([]Record, error) {
	found, err := all[Record](ctx, c, recordsPath(zone), url.Values{"per_page": {"100"}, "comment.startswith": {Mark}})
	return slices.DeleteFunc(found, func(r Record) bool { return r.Comment != Mark && !strings.HasPrefix(r.Comment, Mark+" ") }), err
}

// MarkedIn does the same for many zones, a few at a time. It gives what it found also when a zone failed.
func (c Client) MarkedIn(ctx context.Context, zones []Zone) ([]Record, error) {
	found, failed := make([][]Record, len(zones)), make([]error, len(zones))
	var wait sync.WaitGroup
	free := make(chan struct{}, 5)
	for i, zone := range zones {
		free <- struct{}{}
		wait.Go(func() {
			defer func() { <-free }()
			found[i], failed[i] = c.Marked(ctx, zone.ID)
		})
	}
	wait.Wait()
	return slices.Concat(found...), cmp.Or(failed...)
}

// Tunnel is what the owner sees of the tunnel of this VPS.
type Tunnel struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Status    string  `json:"status"`
	DeletedAt *string `json:"deleted_at"`
}

// Tunnel reads a tunnel. For one that was deleted, IsMissing is true for the error: Cloudflare may still show it for a while.
func (c Client) Tunnel(ctx context.Context, account, id string) (Tunnel, error) {
	var t Tunnel
	if err := c.Call(ctx, http.MethodGet, "/accounts/"+url.PathEscape(account)+"/cfd_tunnel/"+url.PathEscape(id), nil, &t); err != nil {
		return Tunnel{}, err
	}
	if t.DeletedAt != nil && *t.DeletedAt != "" {
		return Tunnel{}, Refusal{Status: http.StatusNotFound, Message: "The tunnel was deleted"}
	}
	return t, nil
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

// all reads a list with all of its pages.
func all[T any](ctx context.Context, c Client, path string, query url.Values) (list []T, err error) {
	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		var part []T
		pages, err := c.call(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &part)
		if err != nil {
			return nil, err
		}
		if list = append(list, part...); page >= pages || len(part) == 0 {
			return list, nil
		}
	}
}

func (c Client) Call(ctx context.Context, method, path string, in, out any) error {
	_, err := c.call(ctx, method, path, in, out)
	return err
}

// call also tells how many pages a list has.
func (c Client) call(ctx context.Context, method, path string, in, out any) (pages int, err error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.API+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, errors.New("Could not connect to Cloudflare")
	}
	defer res.Body.Close()
	var reply struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
		Info   struct {
			TotalPages int `json:"total_pages"`
		} `json:"result_info"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply); err != nil {
		return 0, fmt.Errorf("Cloudflare gave an answer that is not valid (%d)", res.StatusCode)
	}
	if !reply.Success {
		refusal := Refusal{Status: res.StatusCode, Message: http.StatusText(res.StatusCode)}
		if len(reply.Errors) > 0 {
			refusal.Code, refusal.Message = reply.Errors[0].Code, reply.Errors[0].Message
		}
		if c.refused != nil && isDead(refusal) {
			c.refused(c.Token)
		}
		return 0, refusal
	}
	if out == nil {
		return reply.Info.TotalPages, nil
	}
	return reply.Info.TotalPages, json.Unmarshal(reply.Result, out)
}
