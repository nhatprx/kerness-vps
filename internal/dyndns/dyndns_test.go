package dyndns

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vps-control/internal/cloudflare"
)

const token = "abcdefghijklmnopqrstuvwxyz"

type memory struct{ raw []byte }

func (m *memory) DynDNS(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetDynDNS(v any) (err error) { m.raw, err = json.Marshal(v); return err }

type network struct{ list string }

func (n *network) Endpoint() string           { return n.list }
func (n *network) SetEndpoint(s string) error { n.list = s; return nil }

// fakeCloud behaves like Cloudflare for the domain example.com.
type fakeCloud struct {
	mu      sync.Mutex
	ip      string
	records []cloudflare.Record
	writes  int
	isLossy bool // does what it is told, but the answer gets lost
}

func (f *fakeCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/trace" {
		w.Write([]byte("fl=1\nip=" + f.ip + "\nts=1\n"))
		return
	}
	send := func(result any) { json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
	if r.Header.Get("Authorization") != "Bearer "+token {
		w.WriteHeader(403)
		w.Write([]byte(`{"success":false,"errors":[{"message":"Invalid access token"}],"result":null}`))
		return
	}
	var in cloudflare.Record
	if r.Method != "GET" {
		f.writes++
		json.NewDecoder(r.Body).Decode(&in)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /zones":
		if r.URL.Query().Get("name") == "example.com" {
			send([]map[string]string{{"id": "z1"}})
		} else {
			send([]any{})
		}
	case "GET /zones/z1/dns_records":
		found := []cloudflare.Record{}
		for _, rec := range f.records {
			if rec.Name == r.URL.Query().Get("name") {
				found = append(found, rec)
			}
		}
		send(found)
	case "POST /zones/z1/dns_records":
		in.ID = "r1"
		f.records = append(f.records, in)
		send(in)
	case "PUT /zones/z1/dns_records/r1":
		in.ID = "r1"
		for i := range f.records {
			if f.records[i].ID == "r1" {
				f.records[i] = in
			}
		}
		if f.isLossy {
			w.WriteHeader(502)
			return
		}
		send(in)
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T) (*Updater, *fakeCloud, *network, *memory, *[]string) {
	cloud := &fakeCloud{ip: "203.0.113.5", records: []cloudflare.Record{{ID: "web", Type: "CNAME", Name: "www.example.com", Content: "x", Comment: ""}}}
	srv := httptest.NewServer(cloud)
	t.Cleanup(srv.Close)
	net, store, notices := &network{"203.0.113.5:51820, 100.64.0.9:51820"}, &memory{}, &[]string{}
	u, err := New(store, net, func(m string, _ bool) { *notices = append(*notices, m) })
	if err != nil {
		t.Fatal(err)
	}
	u.cloud = endpoints{api: srv.URL, trace: srv.URL + "/trace"}
	return u, cloud, net, store, notices
}

func TestFollowsTheAddress(t *testing.T) {
	u, cloud, net, store, notices := setup(t)
	if err := u.Configure(t.Context(), "vps.example.com", token); err != nil {
		t.Fatal(err)
	}
	if want := "vps.example.com:51820, 100.64.0.9:51820"; net.list != want {
		t.Errorf("addresses %q, want %q", net.list, want)
	}
	if r := cloud.records[1]; r.Content != "203.0.113.5" || r.Proxied || r.Type != "A" {
		t.Errorf("record %+v", r)
	}
	u.update(t.Context())
	if cloud.writes != 1 {
		t.Errorf("%d writes for one address", cloud.writes)
	}
	cloud.ip = "198.51.100.7"
	u.update(t.Context())
	if r := cloud.records[1]; r.Content != "198.51.100.7" || len(*notices) != 1 {
		t.Errorf("after a change: %+v, notices %q", r, *notices)
	}

	// After a restart it goes on by itself, and a failure is reported once.
	again, err := New(store, net, u.notice)
	if err != nil {
		t.Fatal(err)
	}
	again.cloud = u.cloud
	again.cloud.trace = "http://127.0.0.1:1/"
	again.update(t.Context())
	again.update(t.Context())
	if s := again.State(); s.Error == nil || !s.HasToken || len(*notices) != 2 {
		t.Errorf("state %+v, notices %q", s, *notices)
	}

	if err := u.Configure(t.Context(), "", ""); err != nil {
		t.Fatal(err)
	}
	if s := u.State(); s.Name != "" || s.HasToken || strings.Contains(string(store.raw), token) {
		t.Errorf("after turning off: %+v", s)
	}
}

func TestRefusals(t *testing.T) {
	u, cloud, net, store, _ := setup(t)
	before := net.list
	for _, c := range []struct{ name, token string }{
		{"www.example.com", token},                             // the owner's website
		{"vps.example.org", token},                             // another domain
		{"vps.example.com", token[1:] + "a"},                   // wrong token
		{"vps.example.com", ""}, {"vps.example.com", "a\r\nb"}, // no token
		{"example", token}, {"a/b.example.com", token},
	} {
		err := u.Configure(t.Context(), c.name, c.token)
		if err == nil || strings.Contains(err.Error(), token) {
			t.Errorf("%q: %v", c, err)
		}
	}
	if cloud.writes != 0 || net.list != before || store.raw != nil {
		t.Errorf("a refused request changed something: %d writes, %q", cloud.writes, net.list)
	}
}

func TestTheNameKeepsThePort(t *testing.T) {
	for before, want := range map[string]string{
		"203.0.113.5:443":                            "vps.example.com:443",
		"100.64.0.9:51820, 203.0.113.5:443":          "vps.example.com:443, 100.64.0.9:51820",
		"vps.example.com:443":                        "vps.example.com:443",
		"vps.example.com:51820, 203.0.113.5:51820":   "vps.example.com:51820",
		"vps.example.com:443, 203.0.113.5:51820":     "vps.example.com:443, vps.example.com:51820",
		"198.51.100.7:51820, home.example.org:51820": "vps.example.com, 198.51.100.7:51820, home.example.org:51820",
		"": "vps.example.com",
	} {
		u, _, net, _, _ := setup(t)
		net.list = before
		if err := u.Configure(t.Context(), "vps.example.com", token); err != nil || net.list != want {
			t.Errorf("%q became %q, want %q, %v", before, net.list, want, err)
		}
	}
}

func TestALostAnswerIsCheckedAgain(t *testing.T) {
	u, cloud, _, _, _ := setup(t)
	if err := u.Configure(t.Context(), "vps.example.com", token); err != nil {
		t.Fatal(err)
	}
	home := cloud.ip
	cloud.ip, cloud.isLossy = "198.51.100.7", true
	u.update(t.Context())
	if u.State().Error == nil {
		t.Error("no word about the failure")
	}
	cloud.ip, cloud.isLossy = home, false // the line goes back to the address from before
	u.update(t.Context())
	if r := cloud.records[1]; r.Content != home || u.State().Error != nil {
		t.Errorf("the name leads to %s, but home is %s", r.Content, home)
	}
}
