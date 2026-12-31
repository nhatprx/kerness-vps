package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"vps-control/internal/project"
	"vps-control/internal/stats"
	"vps-control/internal/store"
)

type fakeStats struct{ *fakeMachine }

func (f fakeStats) Report(kind, name, rangeName string) (stats.Report, error) {
	if rangeName == "1y" {
		return stats.Report{}, store.ErrBadRange
	}
	return stats.Report{Span: stats.Span{Range: rangeName}, Summary: stats.Summary{Key: stats.Key{Kind: kind, Name: name}}}, nil
}

func (f fakeStats) VPSReport(string) (stats.VPSReport, error) {
	return stats.VPSReport{Instances: []stats.Summary{{Key: stats.Key{Kind: "project", Name: "app"}}, {Key: stats.Key{Kind: "site", Name: "app"}}}}, nil
}

func (f fakeStats) Instances() (list []stats.Summary) {
	for _, key := range []stats.Key{{Kind: "project", Name: "app"}, {Kind: "project", Name: "blog"}, {Kind: "project", Name: "shop"}, {Kind: "site", Name: "app"}, {Kind: "site", Name: "blog"}} {
		list = append(list, stats.Summary{Key: key, Health: stats.Health{State: stats.Good, Reasons: []string{}}, Forecast: []stats.Forecast{}, Requests: 7})
	}
	return list
}

func (f fakeStats) Containers(_ context.Context, name string) ([]project.Inner, error) {
	return []project.Inner{{Name: name + "-web-1"}}, nil
}

func (f fakeStats) Forget(kind, name string) error { return f.record("forget statistics", kind, name) }

func TestStats(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newDeveloper("lan", 1)
	minh, _ := f.newMember("minh", `{"blog":"view"}`)
	lan.expect(200, "POST", "/api/projects", newProject("app", 2, 3, 10))
	if got := lan.expect(200, "GET", "/api/projects/app/stats?range=24h", ""); !strings.Contains(got, `"range":"24h"`) || !strings.Contains(got, `"kind":"project","name":"app"`) {
		t.Error(got)
	}
	lan.expect(400, "GET", "/api/projects/app/stats?range=1y", "")
	if got := lan.expect(200, "GET", "/api/projects/app/containers", ""); !strings.Contains(got, "app-web-1") {
		t.Error(got)
	}
	// Those who may only look see how it is, and nobody sees the others or the VPS.
	minh.expect(200, "GET", "/api/projects/blog/stats?range=1h", "")
	for _, path := range []string{"/api/projects/app/stats?range=1h", "/api/projects/app/containers", "/api/projects/shop/stats?range=1h", "/api/sites/blog/stats?range=1h", "/api/stats?range=1h"} {
		minh.expect(403, "GET", path, "")
	}
	lan.expect(403, "GET", "/api/stats?range=1h", "")

	var all struct {
		Instances []struct{ Kind, Owner string }
	}
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/stats?range=1h", "")), &all); err != nil || len(all.Instances) != 2 || all.Instances[0].Owner != "lan" || all.Instances[1].Owner != "owner" {
		t.Errorf("%+v %v", all, err)
	}

	f.machine.actions = nil
	lan.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
	f.expect(200, "DELETE", "/api/sites/blog", `{"confirm":"blog"}`)
	got := strings.Join(f.machine.recorded(), "")
	for _, want := range []string{"forget statistics project app", "forget statistics site blog"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in %s", want, got)
		}
	}
}
