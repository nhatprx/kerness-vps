package server

import (
	"slices"
	"strings"
	"testing"

	"vps-control/internal/project"
)

func TestUpload(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage","blog":"view"}`)
	f.machine.actions = nil
	large := strings.Repeat("x", 3<<20) // more than any other request may have
	lan.expect(200, "PUT", "/api/projects/shop/files?path=/root/a.zip&id=1&offset=0", large)
	lan.expect(200, "PUT", "/api/projects/shop/files?path=/root/a.zip&id=1&offset=3145728&last=true", "end")
	// The whole answer has to arrive, although nobody reads so much.
	if got := lan.expect(409, "PUT", "/api/projects/shop/files?path=/root/there&id=1&offset=0", strings.Repeat("x", 20<<20)); !strings.Contains(got, "already") {
		t.Errorf("a file that is there: %s", got)
	}
	lan.expect(403, "PUT", "/api/projects/blog/files?path=/root/a&id=1&offset=0", "x")
	lan.expect(400, "PUT", "/api/projects/shop/files?path=/root/a&id=1&offset=x", "x")
	lan.expect(413, "PUT", "/api/projects/shop/files?path=/root/a&id=1&offset=0", strings.Repeat("x", project.MaxPart+1))
	if got, want := f.machine.recorded(), []string{"put shop /root/a.zip 1 0 3145728 3145728 false\n", "put shop /root/a.zip 1 3145728 3 3 true\n"}; !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	if events := f.expect(200, "GET", "/api/events", ""); strings.Count(events, "Upload /root/a.zip to instance shop") != 1 {
		t.Errorf("events: %s", events)
	}
}
