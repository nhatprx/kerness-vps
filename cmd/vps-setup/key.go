package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
)

// newsWithin is how long the VPS has to say who its owner is, after the agent has started. Tests do not wait that long.
var newsWithin = 10 * time.Second

const noHostKey = "This computer could not give its SSH key to the VPS. The next command vps start tries it again. "

// giveHostKey is for a VPS that has no key yet, such as one that version 1.0.0 has made. It makes the key of this computer when
// there is none. One of version 1.0.0 does not know keys, and then this is hostkey.ErrNotYet, and works after its update.
func giveHostKey(ctx context.Context, store hostkey.Store) error {
	owner, err := store.Owner()
	for end := time.Now().Add(newsWithin); errors.Is(err, hostkey.ErrNotYet) && time.Now().Before(end) && ctx.Err() == nil; owner, err = store.Owner() {
		time.Sleep(min(newsWithin, 200*time.Millisecond))
	}
	if err == nil && owner.HostKey != "" { // a new key would be of no use
		return nil
	}
	if err != nil && !errors.Is(err, hostkey.ErrNotYet) {
		return err
	}
	if _, e := store.Make(); e != nil && !errors.Is(e, hostkey.ErrHasKey) {
		return e
	}
	if err != nil {
		return err
	}
	return store.Offer(ctx)
}

// offerKey is for the end of an update and each start of the updater. That the VPS is off, or does not know keys yet, is no
// problem: it comes again later. It is only for the main one, when that is there: the others were made with a key.
func offerKey(ctx context.Context, m interface {
	keys(vps) (hostkey.Store, error)
}) error {
	store, err := m.keys(mainVPS)
	if err != nil || !exists(store.Agent) { // without an agent there is nobody to give it to
		return err
	}
	if err = giveHostKey(ctx, store); errors.Is(err, hostkey.ErrNotYet) || errors.Is(err, hostkey.ErrNotReached) {
		return nil
	}
	return err
}

// --- The spare key

// spareNoteFile is in a folder that everybody can read, because the home screen has no administrator rights. It says that a
// spare key was saved, and nothing about where.
const spareNoteFile = "spare-key-saved"

func noteSpare(m machine, v vps) error { return os.WriteFile(m.spareNote(v), nil, 0o644) }

// hasSpare is false when nobody has ever saved one.
func hasSpare(m machine, v vps) bool { return exists(m.spareNote(v)) }

// place is where a spare key can go.
type place struct{ name, detail, tag, folder string }

var findPlaces = sparePlaces // a test can change it

// key saves a spare copy.
func (a *app) key(ctx context.Context, o options) (int, error) {
	v, err := a.choose(ctx, o.name, wish{title: "Of which VPS do you want the spare key?", fits: func(vps) bool { return true }})
	if err != nil {
		return failed(err)
	}
	store, key, err := a.findKey(ctx, v, "Spare key of "+v.Name)
	if err != nil {
		return failed(err)
	}
	var file string
	if m, ok := a.machine.(interface {
		saveCopy(context.Context, hostkey.Store) (string, error)
	}); ok {
		file, err = m.saveCopy(ctx, store)
	} else {
		file, err = a.saveSpare(v, store, key)
	}
	if err != nil {
		return failed(err)
	}
	if err := noteSpare(a.machine, v); err != nil {
		a.screen.Warn("The spare key is saved, but the first screen will not know it: " + err.Error())
	}
	return a.done("The spare key is saved", terminal.Row{Name: "File", Text: file},
		terminal.Row{Name: "Keep it safe", Text: "It is for the day when the hidden key of " + v.Name + " on this computer is lost. Whoever has it could use it in place of you."})
}

func (a *app) saveSpare(v vps, store hostkey.Store, key terminal.Line) (file string, err error) {
	const title = "Where should the spare key be saved?"
	page := terminal.Page{Title: title, Text: "It is a small file, for the day when the hidden key of this computer is lost.", Top: []terminal.Line{key}}
	places := findPlaces()
	var choices []terminal.Choice
	for _, p := range places {
		choices = append(choices, terminal.Choice{Name: p.name, Detail: p.detail, Tag: p.tag})
	}
	choices = append(choices, terminal.Choice{Name: "Another folder", Detail: "you type which one"})
	for at := 0; ; {
		if at, err = a.screen.Pick(page, choices, at); err != nil {
			return "", err
		}
		if at == len(places) {
			file, err = a.saveInFolder(store, key)
		} else {
			file = filepath.Join(places[at].folder, store.SpareFile())
			err = a.screen.Busy(terminal.Page{Title: "Saving the spare key"}, "Writing the file, and reading it back", func() error { return store.SaveSpare(file) })
		}
		switch {
		case err == nil, errors.Is(err, terminal.ErrStopped), errors.Is(err, terminal.ErrNoWindow), !a.screen.HasKeyboard():
			return file, err
		case !errors.Is(err, terminal.ErrBack):
			page.Text, page.Top = err.Error(), []terminal.Line{key, {Light: terminal.Bad, Text: "Not saved", Detail: "choose another place"}}
		}
	}
}

func (a *app) saveInFolder(store hostkey.Store, key terminal.Line) (file string, err error) {
	page := terminal.Page{Title: "Which folder?", Text: "Best is one that is not on the drive of the system, because that one is lost when the system breaks.", Top: []terminal.Line{key}, CanGoBack: true}
	_, err = a.screen.Fill(page, []terminal.Field{{Name: "Folder", Note: func([]string) string { return "For example " + exampleFolder }}}, func(values []string, _ int) string {
		folder := typedFolder(values[0])
		if !filepath.IsAbs(folder) {
			return "Type the whole path, for example " + exampleFolder
		}
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			return "There is no folder " + folder
		}
		file = filepath.Join(folder, store.SpareFile())
		if err := store.SaveSpare(file); err != nil {
			return err.Error()
		}
		return ""
	})
	return file, err
}
