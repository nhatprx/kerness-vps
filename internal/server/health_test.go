package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestHealthOnlyOfWhatOneMaySee(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newDeveloper("lan", 1)
	minh, _ := f.newDeveloper("minh", 1)
	ha, _ := f.newMember("ha", `{"blog":"view"}`)
	lan.expect(200, "POST", "/api/projects", newProject("app", 2, 3, 10))
	for _, c := range []struct {
		who  *fixture
		want []string
	}{
		{f, []string{"project app", "project blog", "project shop", "site app", "site blog"}},
		{lan, []string{"project app"}},
		{minh, nil},
		{ha, []string{"project blog"}},
	} {
		body := c.who.expect(200, "GET", "/api/health", "")
		var list []struct{ Kind, Name string }
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, one := range list {
			got = append(got, one.Kind+" "+one.Name)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestListSaysWhichProjectsAreApps(t *testing.T) {
	f := newLoggedInServer(t)
	ha, _ := f.newMember("ha", `{"blog":"view"}`)
	got := ha.expect(200, "GET", "/api/projects", "")
	if !strings.Contains(got, `"app":{"state":"","isLive":false`) || strings.Contains(got, "someone/blog") {
		t.Error(got)
	}
}
