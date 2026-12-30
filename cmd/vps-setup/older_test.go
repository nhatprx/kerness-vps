package main

import (
	"strings"
	"testing"

	"vps-control/internal/release"
)

// thisIs is the version of this program for one test, which cannot run beside others.
func thisIs(t *testing.T, version string) {
	before := release.Version
	t.Cleanup(func() { release.Version = before })
	release.Version = version
}

// An old program is refused before anything changes, on every system, and only a person can say that he wants it.
func TestAnOlderVersionDoesNotReplaceANewerOne(t *testing.T) {
	const unfinished = "did not get to its end"
	for _, tc := range []struct {
		this, has, args string
		did             string
	}{
		{"1.9.0", "1.10.0", "update", ""},
		{"1.9.0", "1.10.0", "add", ""},
		{"1.9.0", "1.10.0", "resume", ""},
		{"1.9.0", "1.10.0", "programs", ""},
		{"1.9.0", "1.10.0", "add --older", "add"},
		{"1.9.0", "1.10.0", "service now", "service true"}, // it compares by itself, and may have to go back
		{"1.10.0", "1.10.0", "add", "add"},                 // so that somebody can repair something
		{"1.11.0", "1.10.0", "programs", "programs"},
		{"1.9.0", "", "add", "add"},
		{"", "1.10.0", "add", "add"},
	} {
		thisIs(t, tc.this)
		c := &computerOf{version: tc.has}
		s, _ := talk(t)
		code, err := appOn(c, s).run(t.Context(), strings.Fields(tc.args))
		if got := strings.Join(c.did, "|"); got != tc.did {
			t.Errorf("%+v: did %q", tc, got)
		}
		if isRefused := tc.did == ""; isRefused != (code == exitFailed) || isRefused != (err != nil) {
			t.Errorf("%+v: %d, %v", tc, code, err)
		} else if isRefused && !(strings.Contains(err.Error(), tc.this) && strings.Contains(err.Error(), tc.has)) {
			t.Errorf("%+v: it does not name both: %v", tc, err)
		}
	}
	// What somebody typed for add also counts for going on with it.
	for args, did := range map[string]string{"add": "", "add --older": "resume"} {
		thisIs(t, "1.9.0")
		c := &computerOf{version: "1.10.0", half: usualName}
		s, _ := talk(t, exchange{unfinished, "1\n"})
		_, err := appOn(c, s).run(t.Context(), strings.Fields(args))
		if got := strings.Join(c.did, "|"); got != did || (err == nil) != (did != "") {
			t.Errorf("%s: did %q, %v", args, got, err)
		}
	}
}
