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
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	API = "https://api.cloudflare.com/client/v4"
	// Mark is the comment on the DNS records made here. Records without it belong to something else, such as a website.
	// Auto-update IP adds a number of its own to it, because an address does not show which VPS it is for.
	Mark = "vps-control"
	// OwnMark is on the records in the accounts of developers, so that nobody takes them for those of the owner.
	OwnMark = Mark + " own domain"

	userAgent = "vps-control"
)

const (
	ErrBadName  = InputError("This domain name is not valid. A valid example: shop.example.com")
	ErrBadToken = InputError("The Cloudflare token is not valid")
	ErrNoZone   = InputError("The Cloudflare account that is connected does not have the domain")
)

// The rights that all of this needs, named as Cloudflare does.
const (
	ZoneRight   = "Zone, Zone, Read"
	DNSRight    = "Zone, DNS, Edit"
	TunnelRight = "Account, Cloudflare Tunnel, Edit"
)

var (
	validName  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	validToken = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
)

// OtherVPSError is about a name whose record has the mark of Kerness, but was not made by this one. Only the owner
// knows whether the other one still needs it.
type OtherVPSError string

func (name OtherVPSError) Error() string {
	return string(name) + " was set up by Kerness on another VPS, or before this one was installed again"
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

// Lacks explains a refusal in terms of the right that is most likely missing.
func Lacks(right string, err error) error {
	if IsDenied(err) {
		return InputError("Cloudflare did not accept the token. It is wrong, expired, or does not have this permission: " + right)
	}
	return err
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

// ZoneOf does the same in a list of domains.
func ZoneOf(zones []Zone, name string) (found Zone, ok bool) {
	for _, z := range zones {
		if (name == z.Name || strings.HasSuffix(name, "."+z.Name)) && len(z.Name) > len(found.Name) {
			found, ok = z, true
		}
	}
	return found, ok
}

func (c Client) Records(ctx context.Context, zone, name string) (found []Record, err error) {
	err = c.Call(ctx, http.MethodGet, recordsPath(zone)+"?name="+url.QueryEscape(name), nil, &found)
	return found, err
}

// Zones are all domains that the token can see.
func (c Client) Zones(ctx context.Context) ([]Zone, error) {
	return all[Zone](ctx, c, "/zones", url.Values{"per_page": {"50"}}) // more are not allowed
}

// Marked are the records of a zone that some Kerness made, not only this one.
func (c Client) Marked(ctx context.Context, zone string) ([]Record, error) {
	found, err := all[Record](ctx, c, recordsPath(zone), url.Values{"per_page": {"100"}, "comment.startswith": {Mark}})
	return slices.DeleteFunc(found, func(r Record) bool { return r.Comment != Mark && !strings.HasPrefix(r.Comment, Mark+" ") }), err
}

const (
	sweepWithin = 15 * time.Second // for each request
	sweepTries  = 3                // without any answer in a row, then nobody is there
)

// Sweep deletes the marked records that isOurs picks, in all of these domains. It goes on after a failure. stayed are the
// names of those that are still there, and unread the domains where nobody knows. Both are empty when all went well.
func (c Client) Sweep(ctx context.Context, zones []Zone, isOurs func(Record) bool) (stayed []string, unread []Zone) {
	silent := 0
	do := func(one func(ctx context.Context) error) error {
		if silent >= sweepTries {
			return errors.New("Cloudflare does not answer")
		}
		ctx, cancel := context.WithTimeout(ctx, sweepWithin)
		defer cancel()
		err := one(ctx)
		var refusal Refusal
		if silent++; err == nil || errors.As(err, &refusal) {
			silent = 0
		}
		return err
	}
	for _, zone := range zones {
		var found []Record
		if do(func(ctx context.Context) (err error) { found, err = c.Marked(ctx, zone.ID); return err }) != nil {
			unread = append(unread, zone)
			continue
		}
		for _, r := range found {
			if !isOurs(r) {
				continue
			}
			if err := do(func(ctx context.Context) error { return c.Delete(ctx, zone.ID, r.ID) }); err != nil && !IsMissing(err) {
				stayed = append(stayed, r.Name)
			}
		}
	}
	return stayed, unread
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
