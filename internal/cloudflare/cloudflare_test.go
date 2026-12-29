package cloudflare

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"vps-control/internal/cloudflare/cloudflaretest"
)

func TestReadsAllPagesAndOnlyMarkedRecords(t *testing.T) {
	cloud := cloudflaretest.New(t)
	client := Client{API: cloud.URL, Token: cloud.Token("zone.read dns.read")}
	var zones []cloudflaretest.Zone
	for i := range 120 {
		id := fmt.Sprint("z", i)
		zones = append(zones, cloudflaretest.Zone{ID: id, Name: id + ".com", Status: "active", Account: "a1", AccountName: "Home"})
		cloud.AddRecord(cloudflaretest.Record{Zone: id, Type: "CNAME", Name: id + ".com", Content: "x", Comment: Mark})
	}
	cloud.SetZones(zones...)
	for i := range 130 {
		cloud.AddRecord(cloudflaretest.Record{Zone: "z0", Type: "A", Name: fmt.Sprint(i, ".z0.com"), Content: "192.0.2.1", Comment: Mark + " 0a1b2c3d"})
	}
	for _, comment := range []string{"", "my website", "vps-controlled by hand", "VPS-Control"} {
		cloud.AddRecord(cloudflaretest.Record{Zone: "z0", Type: "A", Name: "other.z0.com", Content: "192.0.2.1", Comment: comment})
	}
	found, err := client.Zones(t.Context())
	if err != nil || len(found) != 120 || found[119].Name != "z119.com" || found[0].Account.Name != "Home" {
		t.Fatalf("%d zones, %v", len(found), err)
	}
	records, err := client.Marked(t.Context(), "z0")
	if err != nil || len(records) != 131 {
		t.Errorf("%d records, %v, want 131", len(records), err)
	}
}

func TestSweepDeletesOnlyOursAndNamesTheRest(t *testing.T) {
	cloud := cloudflaretest.New(t)
	client := Client{API: cloud.URL, Token: cloud.Token("zone.read dns.write")}
	fill := func() (zones []Zone) {
		var list []cloudflaretest.Zone
		for _, r := range cloud.Records() {
			if err := client.Delete(t.Context(), r.Zone, r.ID); err != nil {
				t.Fatal(err)
			}
		}
		for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
			list = append(list, cloudflaretest.Zone{ID: id, Name: id + ".com", Status: "active", Account: "a1"})
			for _, comment := range []string{Mark, Mark + " 0a1b2c3d", ""} {
				cloud.AddRecord(cloudflaretest.Record{Zone: id, Type: "CNAME", Name: "x." + id + ".com", Content: "x", Comment: comment})
			}
		}
		cloud.SetZones(list...)
		zones, err := client.Zones(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return zones
	}
	isOurs := func(r Record) bool { return r.Comment == Mark }
	if stayed, unread := client.Sweep(t.Context(), fill(), isOurs); stayed != nil || unread != nil || len(cloud.Records()) != 12 {
		t.Errorf("%v, %v, %d records", stayed, unread, len(cloud.Records()))
	}

	zones := fill()
	cloud.Fail("/zones/b/dns_records", cloudflaretest.Fault{Status: 500})
	for _, r := range cloud.Records() {
		if r.Zone == "d" && isOurs(Record{Comment: r.Comment}) {
			cloud.Fail("/zones/d/dns_records/"+r.ID, cloudflaretest.Fault{Status: 500})
		}
	}
	stayed, unread := client.Sweep(t.Context(), zones, isOurs)
	if !slices.Equal(stayed, []string{"x.d.com"}) || len(unread) != 1 || unread[0].Name != "b.com" || len(cloud.Records()) != 14 {
		t.Errorf("%v, %v, %d records", stayed, unread, len(cloud.Records()))
	}

	// Nobody waits for the end of each of many tries.
	zones = fill()
	cloud.SetDown(true)
	before := cloud.Total()
	if stayed, unread := client.Sweep(t.Context(), zones, isOurs); stayed != nil || len(unread) != 6 || cloud.Total()-before != sweepTries {
		t.Errorf("%v, %v after %d requests", stayed, unread, cloud.Total()-before)
	}
}

func TestZoneOf(t *testing.T) {
	zones := []Zone{{Name: "example.com"}, {Name: "home.example.com"}, {Name: "example.org"}}
	for name, want := range map[string]string{"example.com": "example.com", "a.example.com": "example.com", "vps.home.example.com": "home.example.com",
		"home.example.com": "home.example.com", "badexample.com": "", "example.net": "", "": ""} {
		if got, ok := ZoneOf(zones, name); got.Name != want || ok != (want != "") {
			t.Errorf("ZoneOf(%q) = %q, %v", name, got.Name, ok)
		}
	}
}

func TestDeletedTunnelIsMissing(t *testing.T) {
	cloud := cloudflaretest.New(t)
	client := Client{API: cloud.URL, Token: cloud.Token("argotunnel.write")}
	var made Tunnel
	if err := client.Call(t.Context(), http.MethodPost, "/accounts/a1/cfd_tunnel", map[string]string{"name": "vps"}, &made); err != nil {
		t.Fatal(err)
	}
	cloud.SetTunnels("healthy")
	if got, err := client.Tunnel(t.Context(), "a1", made.ID); err != nil || got.Name != "vps" || got.Status != "healthy" {
		t.Errorf("Tunnel = %+v, %v", got, err)
	}
	if err := client.Call(t.Context(), http.MethodDelete, "/accounts/a1/cfd_tunnel/"+made.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{made.ID, "never"} {
		if _, err := client.Tunnel(t.Context(), "a1", id); !IsMissing(err) {
			t.Errorf("Tunnel(%s) = %v, want missing", id, err)
		}
	}
}

func TestSaysThatATokenIsDead(t *testing.T) {
	cloud := cloudflaretest.New(t)
	for _, path := range []string{"/zones", "/zones/z1/dns_records", "/accounts/a1/cfd_tunnel"} {
		told := 0
		client := Client{API: cloud.URL, Token: "unknown", refused: func(token string) {
			if told++; token != "unknown" {
				t.Errorf("told about %q", token)
			}
		}}
		if err := client.Call(t.Context(), http.MethodGet, path, nil, nil); !IsDenied(err) || told != 1 {
			t.Errorf("%s: %v, told %d times", path, err, told)
		}
	}
}

func TestSaysWhoItIs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "vps-control" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("headers: %v", r.Header)
		}
		w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	defer srv.Close()
	if err := (Client{API: srv.URL, Token: "secret"}).Call(t.Context(), http.MethodGet, "/", nil, nil); err != nil {
		t.Error(err)
	}
	l := newLogin(srv.URL)
	if l.within > 6*time.Second || 3*l.within+2*l.pause > renewWithin+2*time.Second || renewWithin >= closeWithin {
		t.Error("a renewal can take longer than Close waits")
	}
}
