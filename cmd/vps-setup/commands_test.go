package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
)

func TestParse(t *testing.T) {
	for line, want := range map[string]struct {
		name string
		o    options
	}{
		"add": {"add", options{}}, "/add": {"add", options{}}, "add web --port 51821": {"add", options{name: "web", port: 51821}}, "add --port=51821": {"add", options{port: 51821}},
		"uninstall --check": {"uninstall", options{check: true}}, "/uninstall --yes": {"uninstall", options{yes: true}},
		"delete vps": {"delete", options{name: "vps"}}, "connect key.conf --window": {"connect", options{keyFile: "key.conf", window: true}},
		"connect": {"connect", options{}}, "--help": {"help", options{}}, "resume": {"resume", options{}},
		"update --older": {"update", options{older: true}}, "add --older": {"add", options{older: true}}, "connect --older": {"connect", options{older: true}},
		"service": {"service", options{}}, "service now": {"service", options{now: true}}, "programs": {"programs", options{}},
		"temperature": {"temperature", options{}}, "temperature on": {"temperature", options{turn: "on"}}, "/temperature off": {"temperature", options{turn: "off"}},
		"restart web": {"restart", options{name: "web"}}, "autostart": {"autostart", options{}}, "autostart on": {"autostart", options{turn: "on"}}, "/autostart off": {"autostart", options{turn: "off"}},
	} {
		c, o, err := parse(strings.Fields(line), "")
		if err != nil || c.name != want.name || o != want.o {
			t.Errorf("%s: %s %+v, %v", line, c.name, o, err)
		}
	}
	for line, want := range map[string]string{
		"unistall":                "Did you mean uninstall?",
		"/stauts":                 "Did you mean status?",
		"-remove":                 "To see all commands: help", // the flags of version 1611 are gone
		"-resume":                 "There is no command",
		"xyzzy":                   "To see all commands: help",
		"un":                      "Did you mean uninstall?",
		"uninstall vps":           "uninstall [--check] [--yes]", // this is not for one VPS
		"uninstall --chek":        "uninstall [--check] [--yes]",
		"uninstall --yes=no":      "does not know --yes=no",
		"uninstall --check --yes": "changes nothing",
		"delete one two":          "delete [NAME]",
		"delete --yes":            "does not know --yes",
		"status vps":              "how to use it: status",
		"add --port":              "from 1 to 65535",
		"add --port 0":            "from 1 to 65535",
		"add --port 65536":        "from 1 to 65535",
		"temperature up":          "how to use it: temperature [on|off]",
		"temperature on off":      "how to use it: temperature [on|off]",
		"service soon":            "how to use it: service [now]",
		"connect a.conf b.conf":   "connect [KEY_FILE] [--window]",
		"programs --older":        "does not know --older", // nobody types these two
		"service now --older":     "does not know --older",
		"uninstall --older":       "does not know --older",
		"autostart vps":           "how to use it: autostart [on|off]", // it is for all of them
		"autostart on off":        "how to use it: autostart [on|off]",
	} {
		_, _, err := parse(strings.Fields(line), "")
		wantError(t, err, want)
	}
	// The rights are asked before anything else happens.
	for _, c := range commands() {
		want := slices.Contains([]string{"add", "delete", "uninstall", "start", "stop", "restart", "reset-password", "key", "autostart", "console", "update", "resume", "programs", "service"}, c.name)
		if c.needsRights(options{}) != want {
			t.Errorf("%s needs rights: %v", c.name, !want)
		}
	}
	for line, want := range map[string]bool{"temperature": false, "temperature on": runtime.GOOS == "windows"} {
		if c, o, _ := parse(strings.Fields(line), ""); c.needsRights(o) != want {
			t.Errorf("%s needs rights: %v", line, !want)
		}
	}
	if c, o, _ := parse([]string{"uninstall", "--check"}, ""); c.needsRights(o) {
		t.Error("a look needs rights")
	}
}

func TestNames(t *testing.T) {
	for name, isFine := range map[string]bool{"vps": true, "web-1": true, "2": true, strings.Repeat("a", 32): true, "": false, "VPS": false, "..": false, `a\b`: false, "-a": false, "a-": false,
		strings.Repeat("a", 33): false, "keys-vps": false, "drive-vps": false, "agent-pool": false, "seed-1": false, "agent": true} {
		if err := checkName(name); (err == nil) != isFine {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestSplit(t *testing.T) {
	for line, want := range map[string][]string{
		`/connect "C:\My keys\vps.conf" --window`: {"/connect", `C:\My keys\vps.conf`, "--window"},
		"  /add   web ": {"/add", "web"},
		`/add ""`:       {"/add", ""},
		"":              nil,
	} {
		if got, err := split(line); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v", line, got, err)
		}
	}
	if _, err := split(`/connect "C:\My keys`); err == nil {
		t.Error("a quotation mark is missing")
	}
	if runtime.GOOS != "windows" { // how a file looks that is dragged into the window
		for _, line := range []string{`/connect /home/me/my\ key.conf`, `/connect '/home/me/my key.conf'`} {
			if got, err := split(line); err != nil || !slices.Equal(got, []string{"/connect", "/home/me/my key.conf"}) {
				t.Errorf("%s: %q, %v", line, got, err)
			}
		}
	}
}

// computerOf is a computer on which each trace is the name of something that is there.
type computerOf struct {
	updates fakeUpdates // see update_test.go
	store   hostkey.Store
	guestless
	there      []string
	locked     map[string]error // what cannot be removed, and why
	did        []string
	vpss       []vps
	listErr    error
	obstacle   error
	version    string
	isNew      bool
	isHalf     bool // an installation did not get to its end
	work       []trace
	problem    error // of the questions about settings
	cannotStop error
	starts     map[string]bool // with the computer, by ID
	note       string
}

var errLies = errors.New("a removal that says it worked")

// guestless has what the tests here do not need.
type guestless struct{}

func (guestless) needsRights() bool                     { return true }
func (guestless) status() []terminal.Row                { return []terminal.Row{{Name: "Service", Text: "running"}} }
func (guestless) installPrograms(context.Context) error { return nil }

func (guestless) typed() string { return "vps" }

func (guestless) console(context.Context, vps) error            { return nil }
func (guestless) open(string) error                             { return nil }
func (guestless) connect(context.Context, string) (bool, error) { return false, nil }
func (guestless) reach(context.Context, vps, func(func())) (connection, error) {
	return connection{}, errNoKey
}
func (guestless) mayUninstall() error { return nil }
func (guestless) warning() string     { return "All of it goes." }
func (guestless) elsewhere() []terminal.Row {
	return []terminal.Row{{Name: "Elsewhere", Text: "the router"}}
}

func (c *computerOf) isHere() bool                        { return !c.isNew }
func (c *computerOf) isUnfinished() bool                  { return c.isHalf }
func (c *computerOf) list(context.Context) ([]vps, error) { return c.vpss, c.listErr }
func (c *computerOf) resume(context.Context, func(func())) error {
	c.did = append(c.did, "resume")
	return nil
}
func (c *computerOf) installPrograms(context.Context) error {
	c.did = append(c.did, "programs")
	return nil
}
func (c *computerOf) runService(_ context.Context, now bool) error {
	c.did = append(c.did, fmt.Sprintf("service %v", now))
	return nil
}
func (c *computerOf) add(context.Context, options, func(func())) error {
	c.did = append(c.did, "add")
	return nil
}
func (c *computerOf) update(context.Context) error {
	c.updates.isItself = true
	return errors.New("no network")
}
func (c *computerOf) start(_ context.Context, v vps) error {
	c.did = append(c.did, "start "+v.ID)
	return nil
}
func (c *computerOf) stop(_ context.Context, v vps) error {
	if c.cannotStop != nil {
		return c.cannotStop
	}
	c.did = append(c.did, "stop "+v.ID)
	return nil
}

func (c *computerOf) autostart(_ context.Context, v vps) (bool, error) {
	return c.starts[v.ID], c.problem
}
func (c *computerOf) keys(vps) (hostkey.Store, error) { return c.store, nil }
func (c *computerOf) spareNote() string               { return c.note }
func (c *computerOf) setAutostart(_ context.Context, v vps, isOn bool) error {
	c.did = append(c.did, fmt.Sprintf("autostart %s %v", v.ID, isOn))
	if c.starts == nil {
		c.starts = map[string]bool{}
	}
	c.starts[v.ID] = isOn
	return c.problem
}

func (c *computerOf) obstacles(_ context.Context, folder string) error {
	c.did = append(c.did, "obstacles "+folder)
	return c.obstacle
}

func (c *computerOf) questions(_ context.Context, isQuiet bool) ([]trace, []terminal.Row, error) {
	if isQuiet {
		return nil, []terminal.Row{{Name: "Sleep", Text: "stays off"}}, nil
	}
	return c.work, nil, c.problem
}

func (c *computerOf) trace(name string) trace {
	return trace{name: name, isLast: name == "Apps",
		found: func(context.Context) ([]finding, error) {
			switch {
			case name == "Dark":
				if slices.Contains(c.there, name) {
					return nil, errors.New("Access is denied")
				}
			case name == "Cache" && slices.Contains(c.there, name):
				return []finding{{text: "the cache", stays: "It goes when this program ends"}}, nil
			case slices.Contains(c.there, name):
				return []finding{{text: "a " + name}}, nil
			}
			return nil, nil
		},
		remove: func(context.Context, *terminal.Step) error {
			c.did = append(c.did, name)
			if err := c.locked[name]; errors.Is(err, errLies) {
				return nil
			} else if err != nil {
				return err
			}
			c.there = slices.DeleteFunc(c.there, func(s string) bool { return s == name })
			return nil
		}}
}

func (c *computerOf) traces() []trace {
	return []trace{c.trace("Apps"), c.trace("Task"), c.trace("Service"), c.trace("Files"), c.trace("Cache"), c.trace("Dark")}
}

func (c *computerOf) former(name string) vps {
	return vps{Name: name, Folder: filepath.Join("x", name), IsMain: name == usualName}
}

func (c *computerOf) tracesOf(v vps) [][]trace {
	t := c.trace(v.Name)
	remove := t.remove
	t.remove = func(ctx context.Context, step *terminal.Step) error {
		err := remove(ctx, step)
		if err == nil {
			c.vpss = slices.DeleteFunc(c.vpss, func(other vps) bool { return other.ID == v.ID })
		}
		return err
	}
	if v.IsMain {
		return [][]trace{{t}, {c.trace("Service")}}
	}
	return [][]trace{{t}}
}

func appOn(m machine, s *terminal.Screen) *app {
	return &app{screen: s, machine: m, dashboard: "http://127.0.0.1:1", lacksRights: func() bool { return false },
		askPassword: func() (string, error) { return "", nil },
		withRights:  func(...string) (int, error) { return 0, errors.New("not expected") },
		runConnect:  func(...string) (int, error) { return 0, errors.New("not expected") }}
}

const agree = "Type delete to agree"

func TestUninstall(t *testing.T) {
	inUse := errors.New("It is in use")
	for _, tc := range []struct {
		name     string
		there    []string
		locked   map[string]error
		obstacle error
		types    string
		args     string
		code     int
		err      string // parts of it, with | between them
		did      string // without the obstacles
		left     string
	}{
		{name: "nothing", code: exitGone},
		{name: "all", there: []string{"Apps", "Task", "Service", "Files"}, types: "delete\n", code: exitGone, did: "Task Service Files Apps"}, // the entry in Apps goes last
		{name: "only one", there: []string{"Service"}, types: "delete\n", code: exitGone, did: "Service Apps"},
		{name: "only the entry in Apps", there: []string{"Apps"}, types: "delete\n", code: exitGone, did: "Apps"},
		{name: "one fails", there: []string{"Apps", "Task", "Service", "Files"}, locked: map[string]error{"Service": inUse}, types: "delete\n",
			code: exitFailed, err: "Service: a Service|It is in use|Run this again", did: "Task Service Files", left: "Apps Service"},
		{name: "the last one fails", there: []string{"Apps", "Files"}, locked: map[string]error{"Apps": inUse}, types: "delete\n", code: exitFailed, err: "Apps: a Apps|in use", did: "Files Apps", left: "Apps"},
		{name: "it says that it is gone, and it is not", there: []string{"Task", "Files"}, locked: map[string]error{"Files": errLies}, types: "delete\n", code: exitFailed, err: "Files: a Files", did: "Task Files", left: "Files"},
		{name: "nobody can look", there: []string{"Task", "Dark"}, locked: map[string]error{"Dark": inUse}, types: "delete\n", code: exitFailed, err: "Dark: Access is denied|in use", did: "Task Dark", left: "Dark"},
		{name: "started from the cache", there: []string{"Cache", "Task"}, types: "delete\n", code: exitGone, did: "Task Apps", left: "Cache"},
		{name: "only the cache that this runs from", there: []string{"Cache"}, code: exitGone, left: "Cache"},
		{name: "not agreed", there: []string{"Task"}, types: "yes\n", code: exitFailed, err: "Nothing was deleted", left: "Task"},
		{name: "nobody there", there: []string{"Task"}, code: exitFailed, err: "Nothing was deleted", left: "Task"},
		{name: "without a question", there: []string{"Task", "Apps"}, args: "--yes", code: exitGone, did: "Task Apps"},
		{name: "an obstacle", there: []string{"Task"}, obstacle: errors.New("The drive V: is missing"), args: "--yes", code: exitFailed, err: "Nothing was deleted|V:", left: "Task"},
		{name: "a look at nothing", args: "--check", code: exitDone},
		{name: "a look at something", there: []string{"Task", "Dark"}, args: "--check", code: exitSomethingThere, left: "Task Dark"},
		{name: "a look at what nobody can see", there: []string{"Dark"}, args: "--check", code: exitFailed, left: "Dark"},
		{name: "a look from the cache", there: []string{"Cache"}, args: "--check", code: exitDone, left: "Cache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &computerOf{there: tc.there, locked: tc.locked, obstacle: tc.obstacle}
			s, shown := talk(t, exchange{agree, tc.types})
			code, err := appOn(c, s).run(t.Context(), append([]string{"uninstall"}, strings.Fields(tc.args)...))
			if code != tc.code || (err != nil) != (tc.err != "") {
				t.Errorf("%d, %v\n%s", code, err, shown())
			}
			for part := range strings.SplitSeq(tc.err, "|") {
				if part != "" {
					wantError(t, err, part)
				}
			}
			did := slices.DeleteFunc(slices.Clone(c.did), func(s string) bool { return strings.HasPrefix(s, "obstacles") })
			if got := strings.Join(did, " "); got != tc.did || strings.Join(c.there, " ") != tc.left {
				t.Errorf("did %q, left %q", got, c.there)
			}
			if code == exitGone && tc.did != "" && (!strings.Contains(shown(), "is gone from this computer") || !strings.Contains(shown(), "npm cache npx rm KEY")) {
				t.Errorf("%s", shown())
			}
			if tc.args == "--yes" && code == exitGone && !strings.Contains(shown(), "Sleep") {
				t.Error("nobody hears what stays")
			}

			// Whatever stopped the first try, the second one gets to the end.
			c.locked, c.obstacle, c.did = nil, nil, nil
			c.there = slices.DeleteFunc(c.there, func(s string) bool { return s == "Dark" })
			s, _ = talk(t)
			if code, err := appOn(c, s).run(t.Context(), []string{"uninstall", "--yes"}); code != exitGone || err != nil {
				t.Errorf("the second time: %d, %v", code, err)
			}
			if code, err := appOn(c, s).run(t.Context(), []string{"uninstall", "--check"}); code != exitDone || err != nil {
				t.Errorf("a look afterwards: %d, %v", code, err)
			}
		})
	}
}

// What was asked about settings of the computer happens after the traces are gone, and stops nothing.
func TestSettingsAreAPartOfTheRemoval(t *testing.T) {
	c := &computerOf{there: []string{"Apps", "Task"}}
	c.work = []trace{{name: "Hyper-V", remove: func(context.Context, *terminal.Step) error {
		c.did = append(c.did, "Hyper-V")
		return errors.New("no such feature")
	}}}
	s, _ := talk(t, exchange{agree, "delete\n"})
	code, err := appOn(c, s).run(t.Context(), []string{"uninstall"})
	wantError(t, err, "Hyper-V: no such feature")
	if got := strings.Join(c.did[1:], " "); code != exitFailed || got != "Task Hyper-V" {
		t.Errorf("%d, did %s", code, got) // Apps stays, to try again
	}
}

func TestDelete(t *testing.T) {
	main := vps{Name: "renamed", ID: "1", Folder: filepath.Join("x", "vps"), State: "running", CPU: 4, MemoryGB: 3.5, DiskGB: 34, IsMain: true}
	web := vps{Name: "web", ID: "2", Folder: filepath.Join("x", "web"), State: "off"}
	for _, tc := range []struct {
		name, args string
		vpss       []vps
		types      []exchange
		locked     string
		there      string // without a VPS
		code       int
		err, did   string
	}{
		{name: "none", code: exitFailed, err: "There is no VPS on this computer"},
		{name: "several, and no name", vpss: []vps{main, web}, code: exitFailed, err: "Say which one. There is: renamed, web"},
		{name: "unknown", args: "wbe", vpss: []vps{main, web}, code: exitFailed, err: `no VPS called "wbe" here. There is: renamed, web`},
		{name: "one of two", args: "web", vpss: []vps{main, web}, types: []exchange{{agree, "delete\n"}}, did: "obstacles " + web.Folder + "|web"},
		{name: "by the name of its folder", args: "vps", vpss: []vps{main, web}, types: []exchange{{agree, "delete\n"}}, did: "obstacles " + main.Folder + "|renamed|Service"},
		{name: "it fails", args: "vps", vpss: []vps{main, web}, types: []exchange{{agree, "delete\n"}}, locked: "renamed", code: exitFailed, err: "in use", did: "obstacles " + main.Folder + "|renamed"},
		{name: "not agreed", vpss: []vps{web}, types: []exchange{{agree, "no\n"}}, code: exitFailed, err: "Nothing was deleted", did: "obstacles " + web.Folder},
		{name: "the last one, and only that", vpss: []vps{web}, types: []exchange{{agree, "delete\n"}, {"last VPS", "\n"}}, did: "obstacles " + web.Folder + "|web"},
		{name: "the last one, and everything", vpss: []vps{web}, types: []exchange{{agree, "delete\n"}, {"last VPS", "2\n"}}, code: exitGone, did: "obstacles " + web.Folder + "|web|obstacles |Task|Apps"},
		{name: "a second Enter came with the first one", vpss: []vps{web}, types: []exchange{{agree, "delete\n\n"}}, did: "obstacles " + web.Folder + "|web"},
		{name: "what an earlier try has left", args: "VPS", vpss: []vps{web}, there: "Service", types: []exchange{{agree, "delete\n"}}, did: "obstacles " + filepath.Join("x", "vps") + "|vps|Service"},
		{name: "that fails again", args: "vps", there: "Service", types: []exchange{{agree, "delete\n"}}, locked: "Service", code: exitFailed, err: "Run delete vps again", did: "obstacles " + filepath.Join("x", "vps") + "|vps|Service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &computerOf{vpss: slices.Clone(tc.vpss), there: []string{"Task", "Apps"}, locked: map[string]error{tc.locked: errors.New("in use")}}
			for _, v := range tc.vpss {
				c.there = append(c.there, v.Name)
			}
			if tc.there != "" {
				c.there = append(c.there, tc.there)
			}
			if strings.Contains(tc.did, "Task") {
				c.there = c.there[:2] // web is gone from here with its own trace
			}
			s, shown := talk(t, tc.types...)
			code, err := appOn(c, s).run(t.Context(), append([]string{"delete"}, strings.Fields(tc.args)...))
			if code != tc.code || (err != nil) != (tc.err != "") {
				t.Errorf("%d, %v\n%s", code, err, shown())
			}
			if tc.err != "" {
				wantError(t, err, tc.err)
			}
			if got := strings.Join(c.did, "|"); got != tc.did {
				t.Errorf("did %s", got)
			}
		})
	}
}

func TestRights(t *testing.T) {
	c := &computerOf{there: []string{"Task"}, vpss: []vps{{Name: "vps", ID: "1"}}}
	s, _ := talk(t)
	a := appOn(c, s)
	var asked [][]string
	answer, problem := exitGone, error(nil)
	a.lacksRights = func() bool { return true }
	a.withRights = func(args ...string) (int, error) { asked = append(asked, args); return answer, problem }
	if code, err := a.run(t.Context(), []string{"/uninstall", "--yes"}); code != exitGone || err != nil { // the code of the other window
		t.Errorf("%d, %v", code, err)
	}
	if !a.wasElsewhere {
		t.Error("both windows would wait for Enter")
	}
	if code, err := a.run(t.Context(), []string{"stop", "a b"}); code != exitGone || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	if want := [][]string{{"uninstall", "--yes"}, {"stop", "a b"}}; !reflect.DeepEqual(asked, want) || len(c.did) > 0 {
		t.Errorf("asked for %q, and did %q itself", asked, c.did)
	}
	problem = errors.New("The operation was canceled by the user")
	code, err := a.run(t.Context(), []string{"update"})
	wantError(t, err, "canceled by the user")
	if code != exitFailed {
		t.Errorf("%d", code)
	}
	asked = nil
	for _, args := range [][]string{{"uninstall", "--check"}, {"status"}, {"help"}, {"version"}} {
		_, _ = a.run(t.Context(), args)
	}
	for _, wrong := range [][]string{{"delete", "a", "b"}, {"uninstall", "vps"}} {
		if code, err := a.run(t.Context(), wrong); code != exitWrongUse || err == nil {
			t.Errorf("%q: %d, %v", wrong, code, err)
		}
	}
	if len(asked) > 0 {
		t.Errorf("asked for %q", asked)
	}
	a.lacksRights = func() bool { return false }
	c.store = storeFor(t)
	isKnown(t, c.store)
	s, _ = talk(t, exchange{"", ownPassword + "\n"})
	a.screen = s
	if code, err := a.run(t.Context(), []string{"stop"}); code != exitDone || err != nil || strings.Join(c.did, " ") != "stop 1" {
		t.Errorf("%d, %v, did %q", code, err, c.did)
	}
}

func TestRestart(t *testing.T) {
	c := &computerOf{store: storeFor(t), vpss: []vps{{Name: "vps", ID: "1"}, {Name: "web", ID: "2"}}}
	isKnown(t, c.store)
	s, shown := talk(t, exchange{"", ownPassword + "\n" + ownPassword + "\n"})
	if code, err := appOn(c, s).run(t.Context(), []string{"restart", "web"}); code != exitDone || err != nil || strings.Join(c.did, "|") != "stop 2|start 2" || !strings.Contains(shown(), "web runs again") {
		t.Errorf("%d, %v, did %q\n%s", code, err, c.did, shown())
	}
	c.did, c.cannotStop = nil, errors.New("the guest does not answer")
	code, err := appOn(c, s).run(t.Context(), []string{"restart", "web"})
	if wantError(t, err, "does not answer"); code != exitFailed || len(c.did) > 0 {
		t.Errorf("%d, did %q", code, c.did)
	}
}

func TestAutostart(t *testing.T) {
	c := &computerOf{store: storeFor(t), vpss: []vps{{Name: "vps", ID: "1"}, {Name: "web", ID: "2"}, {Name: "left", State: "without a virtual machine"}}}
	isKnown(t, c.store)
	for _, tc := range []struct{ args, did, says string }{
		{"autostart", "", "vps off web off"},
		{"autostart on", "autostart 1 true|autostart 2 true", "Every VPS starts with this computer"},
		{"autostart", "", "vps on web on"},
		{"autostart off", "autostart 1 false|autostart 2 false", "until you run vps start"},
	} {
		c.did = nil
		s, shown := talk(t)
		code, err := appOn(c, s).run(t.Context(), strings.Fields(tc.args))
		if code != exitDone || err != nil || strings.Join(c.did, "|") != tc.did || !strings.Contains(strings.Join(strings.Fields(shown()), " "), tc.says) || strings.Contains(shown(), "left") {
			t.Errorf("%s: %d, %v, did %q\n%s", tc.args, code, err, c.did, shown())
		}
	}
	s, _ := talk(t)
	c.problem = errors.New("no Hyper-V")
	for _, args := range []string{"autostart", "autostart on"} {
		code, err := appOn(c, s).run(t.Context(), strings.Fields(args))
		if wantError(t, err, "no Hyper-V"); code != exitFailed {
			t.Errorf("%s: %d", args, code)
		}
	}
	c.vpss, c.problem = nil, nil
	_, err := appOn(c, s).run(t.Context(), []string{"autostart", "on"})
	wantError(t, err, "There is no VPS")
}

func TestPrompt(t *testing.T) {
	c := &computerOf{store: storeFor(t), there: []string{"Task"}, vpss: []vps{{Name: "vps", ID: "1", State: "off"}}}
	s, shown := talk(t, exchange{"", "\nunknown\n/start \"\n/start vps\n/update\nuninstall\n"}, exchange{agree, "delete\n"})
	a := appOn(c, s)
	code, err := a.prompt(t.Context())
	if code != exitGone || err != nil || !strings.Contains(strings.Join(c.did, " "), "start 1 obstacles  Task") {
		t.Errorf("%d, %v, did %q\n%s", code, err, c.did, shown())
	}
	for _, part := range []string{`no command "unknown". To see all commands: /help`, "quotation mark", "vps runs", "no network", "does not answer"} {
		if !strings.Contains(shown(), part) {
			t.Errorf("%q is not in\n%s", part, shown())
		}
	}
	s, _ = talk(t, exchange{"", "/exit\n"})
	if code, err := appOn(c, s).prompt(t.Context()); code != exitDone || err != nil {
		t.Errorf("exit: %d, %v", code, err)
	}
	// Without anybody to answer, there is no prompt.
	s, shown = talk(t)
	if code, err := appOn(c, s).run(t.Context(), nil); code != exitWrongUse || err != nil || !strings.Contains(shown(), "uninstall [--check] [--yes]") || strings.Contains(shown(), "resume") {
		t.Errorf("%d, %v\n%s", code, err, shown())
	}
}

func TestStatusAndOpen(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	c := &computerOf{vpss: []vps{{Name: "vps", State: "running", CPU: 4, MemoryGB: 3.5, DiskGB: 34, Folder: "V"}}}
	s, shown := talk(t)
	a := appOn(c, s)
	if code, err := a.run(t.Context(), []string{"open"}); code != exitFailed || err == nil {
		t.Errorf("opened a dashboard that does not answer: %d, %v", code, err)
	}
	a.dashboard = server.URL
	for _, args := range [][]string{{"open"}, {"open", "vps"}, {"status"}} {
		if code, err := a.run(t.Context(), args); code != exitDone || err != nil {
			t.Errorf("%q: %d, %v", args, code, err)
		}
	}
	if code, err := a.run(t.Context(), []string{"open", "web"}); code != exitFailed || err == nil {
		t.Errorf("%d, %v", code, err)
	}
	c.listErr = errors.New("You do not have the required permission")
	a.lacksRights = func() bool { return true }
	if code, err := a.run(t.Context(), []string{"status"}); code != exitDone || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	for _, part := range []string{"running, 4 vCPU, 3.5 GB of memory, 34 GB of disk, in V", server.URL + "\n", "Only visible with administrator rights"} {
		if !strings.Contains(shown(), part) {
			t.Errorf("%q is not in\n%s", part, shown())
		}
	}
}

func TestConnect(t *testing.T) {
	c := &computerOf{}
	s, _ := talk(t)
	a := appOn(c, s)
	var did [][]string
	a.runConnect = func(args ...string) (int, error) { did = append(did, args); return exitGone, nil }
	t.Chdir(t.TempDir())
	write(t, "my key.conf", "x")
	path, err := filepath.Abs("my key.conf")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"connect", "my key.conf"}, {"connect", path, "--window"}, {"connect"}, {"disconnect"}} {
		if code, err := a.run(t.Context(), args); code != exitGone || err != nil {
			t.Errorf("%q: %d, %v", args, code, err)
		}
	}
	if want := [][]string{{"connect", path}, {"connect", path, "--window"}, {"connect"}, {"disconnect"}}; !reflect.DeepEqual(did, want) {
		t.Errorf("did %q", did)
	}
	if code, err := a.run(t.Context(), []string{"connect", "missing.conf"}); code != exitFailed || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%d, %v", code, err)
	}
}

func TestAddOnlyMakesTheFirstOneYet(t *testing.T) {
	c := &computerOf{}
	s, _ := talk(t)
	a := appOn(c, s)
	for args, want := range map[string]int{"add": exitDone, "add vps": exitDone, "add web": exitFailed, "add keys-a": exitWrongUse} {
		if code, _ := a.run(t.Context(), strings.Fields(args)); code != want {
			t.Errorf("%s: %d", args, code)
		}
	}
	if strings.Join(c.did, " ") != "add add" {
		t.Errorf("did %q", c.did)
	}
}

// Somebody who starts the program again after a try that was cut off is asked what to do with it, and only once.
func TestAnUnfinishedInstallation(t *testing.T) {
	const asked = "did not get to its end"
	for _, tc := range []struct {
		name, args string
		talk       []exchange
		code       int
		did        string
	}{
		{name: "go on", talk: []exchange{{asked, "1\n"}}, did: "resume"},
		{name: "with add", args: "add", talk: []exchange{{asked, "\n"}}, did: "resume"},
		{name: "remove", talk: []exchange{{asked, "2\n"}, {agree, "delete\n"}}, code: exitGone, did: "obstacles |Task|Apps"},
		{name: "remove, but not really", talk: []exchange{{asked, "2\n"}, {agree, "no\n"}}, code: exitFailed, did: "obstacles "},
		{name: "nothing, with add", args: "add", talk: []exchange{{asked, "3\n"}}},
		{name: "nobody answers", args: "add", talk: []exchange{{asked, ""}}, code: exitFailed},
		{name: "another command", args: "stop", talk: []exchange{{"", ownPassword + "\n"}}, did: "stop 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &computerOf{there: []string{"Task", "Apps"}, isHalf: true}
			if tc.args == "stop" {
				c.vpss = []vps{{Name: "vps", ID: "1"}}
				c.store = storeFor(t)
				isKnown(t, c.store)
			}
			s, shown := talk(t, tc.talk...)
			a, args := appOn(c, s), strings.Fields(tc.args)
			var code int
			var err error
			if len(args) == 0 {
				code, _, err = a.offer(t.Context(), options{}) // run wants a keyboard for this
			} else {
				code, err = a.run(t.Context(), args)
			}
			if code != tc.code || (err != nil) != (tc.code == exitFailed) || strings.Join(c.did, "|") != tc.did {
				t.Errorf("%d, %v, did %q\n%s", code, err, c.did, shown())
			}
		})
	}
	c := &computerOf{isHalf: true}
	s, _ := talk(t, exchange{asked, "3\n"})
	if _, isDone, err := appOn(c, s).offer(t.Context(), options{}); isDone || err != nil {
		t.Errorf("there is no prompt after \"Nothing\": %v, %v", isDone, err)
	}
}
