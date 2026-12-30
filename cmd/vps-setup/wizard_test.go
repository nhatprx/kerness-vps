//go:build windows || linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
)

// spareDrive is the only drive on which a spare key can be.
func spareDrive(t *testing.T, folder string) {
	before := findPlaces
	findPlaces = func() []place { return []place{{name: "Drive E:", detail: "another drive", folder: folder}} }
	t.Cleanup(func() { findPlaces = before })
}

// reply is what somebody does on the page with this title.
type reply struct {
	title string
	do    string // what he chooses or types. "" is Enter
	err   error  // or he presses Esc or Ctrl+C
}

// player is a window with somebody who can also press Esc.
type player struct {
	*terminal.Screen
	t       *testing.T
	replies []reply
	rows    []terminal.Row // of the last page before the installation
	choices []terminal.Choice
	wrong   []string // what the fields said
}

func (p *player) next(page terminal.Page) reply {
	p.t.Helper()
	if len(p.replies) == 0 || !strings.HasPrefix(page.Title, p.replies[0].title) {
		p.t.Errorf("the page %q, and these answers are left: %+v", page.Title, p.replies)
		return reply{err: terminal.ErrStopped}
	}
	r := p.replies[0]
	p.replies = p.replies[1:]
	return r
}

func (p *player) Pick(page terminal.Page, choices []terminal.Choice, at int) (int, error) {
	r := p.next(page)
	p.choices = choices
	if r.err != nil || r.do == "" {
		return at, r.err
	}
	i := slices.IndexFunc(choices, func(c terminal.Choice) bool { return c.Name == r.do })
	if i < 0 {
		p.t.Errorf("no %q in %+v", r.do, choices)
	}
	return max(0, i), nil
}

func (p *player) Fill(page terminal.Page, fields []terminal.Field, check func([]string, int) string) ([]string, error) {
	for {
		r := p.next(page)
		if r.err != nil {
			return nil, r.err
		}
		if r.do == "" {
			r.do = fields[0].Start
		}
		why := check([]string{r.do}, 0)
		if why == "" {
			return []string{r.do}, nil
		}
		p.wrong = append(p.wrong, why)
	}
}

func (p *player) AskNewPassword(page terminal.Page, _, _ int) (string, error) {
	return "long enough", p.next(page).err
}

func (p *player) Confirm(page terminal.Page, _ string, rows ...terminal.Row) error {
	p.rows = rows
	return p.next(page).err
}

// wizard is a computer on which nothing of ours is.
type wizard struct {
	add    func() (int, error, string)
	tree   func() string // everything on it
	hidden string        // the folder for the key
	public func() string // the key in the plan of the installation, which ends in the download
}

func (z wizard) play(t *testing.T, replies ...reply) (p *player, code int, err error, shown string) {
	t.Helper()
	p = &player{t: t, replies: append([]reply{{title: pageHow}}, replies...)}
	before := windowOf
	defer func() { windowOf = before }()
	windowOf = func(s *terminal.Screen) window { p.Screen = s; return p }
	code, err, shown = z.add()
	if len(p.replies) > 0 {
		t.Errorf("nobody asked for %+v", p.replies)
	}
	return p, code, err, shown
}

const (
	pageHow      = "How should this PC"
	pageName     = "What is its name?"
	pagePassword = "Choose a password"
	pageSpare    = "Where should the spare key"
	pageFolder   = "Which folder?"
	pageNotSaved = "The spare key is not saved"
	pageReady    = "Ready to install"
)

func TestBackThroughAllQuestions(t *testing.T) {
	z := newWizard(t)
	first, second := t.TempDir(), t.TempDir()
	back := terminal.ErrBack
	p, _, err, shown := z.play(t,
		reply{title: pageName, do: "one"}, reply{title: pagePassword, err: back}, reply{title: pageName}, // still there
		reply{title: pagePassword}, reply{title: pageSpare, err: back}, reply{title: pagePassword},
		reply{title: pageSpare, do: anotherFolder}, reply{title: pageFolder, err: back}, reply{title: pageSpare, do: anotherFolder}, reply{title: pageFolder, do: first},
		reply{title: pageReady, err: back}, reply{title: pageSpare}, reply{title: pageFolder, do: second},
		reply{title: pageReady, err: back}, reply{title: pageSpare}, reply{title: pageFolder}, // the same file again
		reply{title: pageReady})
	if wantError(t, err, "download is damaged"); p.rows[0].Text != "one" {
		t.Errorf("%+v\n%s", p.rows, shown)
	}
	store := hostkey.Store{Folder: z.hidden, Agent: z.hidden}
	key, err := store.Find(nil)
	if err != nil || key.Public != z.public() {
		t.Errorf("the VPS gets the key %q, and here is %q, %v", z.public(), key.Public, err)
	}
	if file := filepath.Join(second, hostkey.SpareName); !store.IsSpare(file) || !slices.ContainsFunc(p.rows, func(r terminal.Row) bool { return r.Text == file }) {
		t.Errorf("no spare key: %+v", p.rows)
	}
	if exists(filepath.Join(first, hostkey.SpareName)) {
		t.Error("the spare key is still in the first folder")
	}
}

func TestStoppedBeforeTheInstallation(t *testing.T) {
	z := newWizard(t)
	folder := t.TempDir()
	before := z.tree()
	toReady := []reply{{title: pageName}, {title: pagePassword}, {title: pageSpare, do: anotherFolder}, {title: pageFolder, do: folder}}
	back, stop := terminal.ErrBack, terminal.ErrStopped
	for name, tc := range map[string]struct {
		replies []reply
		code    int
	}{
		"Esc at the first question":    {[]reply{{title: pageName, err: back}, {title: pageHow, err: back}}, exitUnchanged},
		"Esc all the way":              {append(slices.Clone(toReady), reply{title: pageReady, err: back}, reply{title: pageSpare, err: back}, reply{title: pagePassword, err: back}, reply{title: pageName, err: back}, reply{title: pageHow, err: back}), exitUnchanged},
		"Ctrl+C at the last question":  {append(slices.Clone(toReady), reply{title: pageReady, err: stop}), exitInterrupted},
		"Ctrl+C after the way back":    {append(slices.Clone(toReady), reply{title: pageReady, err: back}, reply{title: pageSpare, err: stop}), exitInterrupted},
		"Ctrl+C before there is a key": {append(slices.Clone(toReady[:3]), reply{title: pageFolder, err: stop}), exitInterrupted},
	} {
		_, code, err, shown := z.play(t, tc.replies...)
		if code != tc.code || err != nil || (code == exitUnchanged) != strings.Contains(shown, "Nothing was changed.") {
			t.Errorf("%s: %d, %v\n%s", name, code, err, shown)
		}
		if after := z.tree(); after != before {
			t.Errorf("%s left something. Before:\n%s\nafter:\n%s", name, before, after)
		}
		if list, _ := os.ReadDir(folder); len(list) > 0 {
			t.Errorf("%s left the spare key", name)
		}
	}
}

func TestPlacesForTheSpareKey(t *testing.T) {
	z := newWizard(t)
	full, good := t.TempDir(), t.TempDir()
	of := filepath.Join(full, hostkey.SpareName)
	write(t, of, "of another VPS")
	spareDrive(t, full)
	p, _, err, _ := z.play(t, reply{title: pageName}, reply{title: pagePassword},
		reply{title: pageSpare, do: stick}, reply{title: pageNotSaved}, // there is none
		reply{title: pageSpare, do: "Drive E:"}, reply{title: pageNotSaved, err: terminal.ErrBack}, // it has a file already
		reply{title: pageSpare, do: anotherFolder}, reply{title: pageFolder, do: "Backup"}, reply{title: pageFolder, do: filepath.Join(good, "missing")},
		reply{title: pageFolder, do: full}, reply{title: pageFolder, do: " " + good + " "},
		reply{title: pageReady})
	wantError(t, err, "download is damaged")
	for i, want := range []string{"Type the whole path", "There is no folder", "already"} {
		if len(p.wrong) != 3 || !strings.Contains(p.wrong[i], want) {
			t.Fatalf("%q", p.wrong)
		}
	}
	if raw, _ := os.ReadFile(of); string(raw) != "of another VPS" {
		t.Errorf("it is changed: %s", raw)
	}
	if store := (hostkey.Store{Folder: z.hidden, Agent: z.hidden}); !store.IsSpare(filepath.Join(good, hostkey.SpareName)) {
		t.Error("no spare key")
	}
}

// Another window can begin the installation meanwhile, with the key of this one.
func TestAKeyThatIsNeededStays(t *testing.T) {
	folder, isNeeded := t.TempDir(), false
	k := &spareKey{isBegun: func(string) bool { return isNeeded }, tidy: func() error { return nil }, open: func() (hostkey.Store, error) { return hostkey.Store{Folder: filepath.Join(folder, "hidden")}, nil }}
	k.window = screen(t, "")
	if problem, err := k.save(filepath.Join(folder, hostkey.SpareName)); problem != nil || err != nil {
		t.Fatal(problem, err)
	}
	isNeeded = true
	if left := k.cancel(); left != "" || !k.store.IsSpare(k.saved) {
		t.Errorf("it is gone: %q", left)
	}
	if _, err := k.save(filepath.Join(folder, "other")); !errors.Is(err, terminal.ErrStopped) {
		t.Errorf("after the end it goes on: %v", err)
	}
}
