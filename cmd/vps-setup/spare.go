package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
)

var errKeyIsGone = errors.New("The SSH key that this setup has made is gone. Perhaps another window of VPS Control has deleted it. Start the setup again")

// spareKey makes the SSH key of this computer and saves the spare one, while the setup asks its questions. When the setup ends
// before the installation begins, all of that goes again.
type spareKey struct {
	window   window
	open     func() (hostkey.Store, error) // the private folder of setup, which it makes
	notPlace func(folder string) string    // what is wrong with a path that somebody has typed
	plugIn   string                        // how a stick gets on the list
	example  string                        // of a folder
	isBegun  func(public string) bool      // an installation needs this key, also one in another window
	tidy     func() error                  // takes away what open has made

	chosen, typed string // the last answers
	public, saved string // the key, and the file with the spare one

	lock    sync.Mutex // Ctrl+C can come at any moment
	store   *hostkey.Store
	isMade  bool   // the key was not there before
	written string // like saved, but only when the file was not there before
	isOver  bool   // from here on, nothing goes away
}

const (
	stick         = "USB stick"
	safest        = "safest" // the tag of a USB stick, see sparePlaces
	anotherFolder = "Another folder"

	stepMakeKey   = "Make the key"
	stepSaveSpare = "Write the file and read it back"
)

// has is for an installation that goes on.
func (k *spareKey) has(public string) bool {
	if public == "" {
		return false
	}
	k.lock.Lock()
	defer k.lock.Unlock()
	if k.openStore() != nil {
		return false
	}
	found, err := k.store.Find(nil)
	return err == nil && found.Public == public
}

func (k *spareKey) openStore() error {
	if k.store != nil {
		return nil
	}
	store, err := k.open()
	k.store = &store // also when it failed in the middle, see cancel
	if err != nil {
		return err
	}
	store.Agent = store.Folder // what the agent has can be about the VPS before this one
	return nil
}

// ask ends when the spare key is saved.
func (k *spareKey) ask(name string, canGoBack bool) error {
	page := terminal.Page{Title: "Where should the spare key be saved?", CanGoBack: canGoBack,
		Text: "This computer gets a hidden SSH key. Only with it can somebody turn " + name + " on or off, or set a new password. The spare one is a small file, for the day when the hidden one is lost."}
	for {
		places := findPlaces()
		if !slices.ContainsFunc(places, func(p place) bool { return p.tag == safest }) {
			places = slices.Insert(places, 0, place{name: stick, detail: k.plugIn, tag: safest})
		}
		places = append(places, place{name: anotherFolder, detail: "you type which one"})
		var choices []terminal.Choice
		at := 0
		for i, p := range places {
			if p.name == k.chosen {
				at = i
			}
			choices = append(choices, terminal.Choice{Name: p.name, Detail: p.detail, Tag: p.tag})
		}
		i, err := k.window.Pick(page, choices, at)
		if err != nil {
			return err
		}
		k.chosen = places[i].name
		folder, problem := places[i].folder, error(nil)
		switch {
		case k.chosen == anotherFolder:
			if folder, err = k.askFolder(); errors.Is(err, terminal.ErrBack) {
				continue
			} else if err != nil {
				return err
			}
		case folder == "":
			problem = errors.New("There is no USB stick yet. Plug one in and wait a few seconds, or choose another place")
		}
		if problem == nil {
			if problem, err = k.save(filepath.Join(folder, hostkey.SpareName)); err != nil {
				return err
			}
		}
		if problem == nil {
			return nil
		}
		err = k.window.Confirm(terminal.Page{Title: "The spare key is not saved yet", Text: problem.Error(), CanGoBack: true}, "choose again")
		if err != nil && !errors.Is(err, terminal.ErrBack) {
			return err
		}
	}
}

func (k *spareKey) askFolder() (string, error) {
	page := terminal.Page{Title: "Which folder?", Text: "Best is one on another drive, so that not both keys are lost at once.", CanGoBack: true}
	field := terminal.Field{Name: "Folder", Start: k.typed, Note: func([]string) string { return "For example " + k.example }}
	values, err := k.window.Fill(page, []terminal.Field{field}, func(values []string, _ int) string { return k.wrongFolder(cleanFolder(values[0])) })
	if err != nil {
		return "", err
	}
	k.typed = cleanFolder(values[0])
	return k.typed, nil
}

func cleanFolder(typed string) string {
	if typed = typedFolder(typed); typed == "" {
		return ""
	}
	return filepath.Clean(typed)
}

func (k *spareKey) wrongFolder(folder string) string {
	if why := k.notPlace(folder); why != "" {
		return why
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return "There is no folder " + folder + ". Make it first, or type another one."
	}
	file := filepath.Join(folder, hostkey.SpareName)
	if _, err := os.Lstat(file); err == nil && !k.isSpare(file) {
		return "There is a " + hostkey.SpareName + " in this folder already, perhaps of another VPS. Move it away, or type another folder."
	}
	return ""
}

func (k *spareKey) isSpare(file string) bool {
	k.lock.Lock()
	defer k.lock.Unlock()
	return k.store != nil && k.store.IsSpare(file)
}

// save returns a problem when another place can help.
func (k *spareKey) save(file string) (problem, err error) {
	k.lock.Lock()
	defer k.lock.Unlock()
	if k.isOver {
		return nil, terminal.ErrStopped
	}
	steps := k.window.Work(terminal.Page{Title: "Saving the spare key"}, stepMakeKey, stepSaveSpare)
	defer steps.End()
	if err := steps.Run(stepMakeKey, k.makeKey); err != nil {
		return nil, err
	}
	// The list would say later that this step has failed, also when another place was fine.
	_ = steps.Run(stepSaveSpare, func(step *terminal.Step) error {
		if problem = k.write(file); problem == nil {
			step.Result("the same")
		}
		return nil
	})
	return problem, nil
}

func (k *spareKey) makeKey(step *terminal.Step) error {
	if err := k.openStore(); err != nil {
		return err
	}
	step.Result("made")
	public, err := k.store.Make()
	if errors.Is(err, hostkey.ErrHasKey) { // from the question before, or from a setup that was cut off
		var found hostkey.Found
		found, err = k.store.Find(nil)
		public = found.Public
	} else if public != "" {
		k.isMade = true
	}
	k.public = public
	return err
}

func (k *spareKey) write(file string) error {
	if !k.store.IsSpare(file) {
		if err := k.store.SaveSpare(file); err != nil {
			return err
		}
		if k.written != "" && k.written != file {
			_ = k.store.RemoveSpare(k.written) // on a stick that is away already it stays, and is as good as this one
		}
		k.written = file
	}
	k.saved = file
	return nil
}

// noteSetupSpare is for the end of an installation. There the key is always from the questions, which also save a spare one,
// unless a version before the key has begun it.
func noteSetupSpare(m machine) {
	store, err := m.keys(vps{})
	if err != nil {
		return
	}
	store.Agent = store.Folder
	if _, err := store.Find(nil); err == nil {
		_ = noteSpare(m) // without it, the first screen only advises to save one
	}
}

// keep is for when the installation has begun.
func (k *spareKey) keep() {
	k.lock.Lock()
	defer k.lock.Unlock()
	k.isOver = true
}

// cancel takes everything back, unless the installation has begun. It returns what somebody has to do himself.
func (k *spareKey) cancel() (left string) {
	k.lock.Lock()
	defer k.lock.Unlock()
	if k.isOver || k.store == nil {
		return ""
	}
	k.isOver = true
	if k.public != "" && k.isBegun(k.public) {
		return ""
	}
	var problems error
	if k.written != "" && k.store.RemoveSpare(k.written) != nil {
		left = "The file " + k.written + " is still there. Nothing obeys this key, so you can delete it."
	}
	if k.isMade {
		problems = k.store.Remove()
	}
	if problems = errors.Join(problems, k.tidy()); problems != nil {
		left = strings.TrimSpace(fmt.Sprintf("%s\nNot everything could be deleted: %v", left, problems))
	}
	return left
}

// end is for the end of the setup, however it ended.
func (k *spareKey) end(screen *terminal.Screen, err error) error {
	if err == nil {
		return nil
	}
	if left := k.cancel(); left != "" {
		screen.Say("", left)
	}
	if errors.Is(err, terminal.ErrBack) {
		screen.Say("", "Nothing was changed.")
		return nil
	}
	return err
}
