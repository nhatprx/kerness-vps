package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vps-control/internal/terminal"
)

// trace is one thing that we may have left on this computer.
type trace struct {
	name string
	// isLast is for what starts another removal. It stays for as long as there is something else.
	isLast bool
	// found says what is there, and changes nothing. It is nil for work that leaves nothing to find.
	found  func(context.Context) ([]finding, error)
	remove func(context.Context, *terminal.Step) error // works when a part is gone already
}

type finding struct {
	text string
	// stays is why this is still there after a removal that worked: it goes by itself, or it is not ours.
	stays string
}

// report is what a look at the traces has shown.
type report struct {
	there, stays []terminal.Row
	unseen       []terminal.Row // where nobody could look
	names        map[string]bool
}

// hostKeyFiles are what internal/hostkey keeps in the private folder of setup: the key with which this computer gives orders to
// the VPS, and how often somebody typed a wrong password. They go with the VPS called usualName.
var hostKeyFiles = []string{"host-key", "host-key.before", "tries.json", "spare-saved", "host-key.lock", "tries.lock", "orders.lock"}

func isHostKeyFile(name string) bool {
	return slices.Contains(hostKeyFiles, strings.TrimSuffix(name, newFile))
}

// hostKeyIn is what is there of them in this folder.
func hostKeyIn(folder string) (paths []string) {
	for _, name := range hostKeyFiles {
		for _, path := range []string{filepath.Join(folder, name), filepath.Join(folder, name+newFile)} {
			if exists(path) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

// aboutSpareKey is for the end of a removal, which does not look for copies.
var aboutSpareKey = terminal.Row{Name: "Spare key", Text: "If you saved vps-spare-key.txt somewhere, for example on a USB stick, it stays there. Nothing obeys it any more, so you can delete it."}

func (r report) isClean() bool { return len(r.there)+len(r.unseen) == 0 }

func look(ctx context.Context, traces []trace) report {
	r := report{names: map[string]bool{}}
	for _, t := range traces {
		if t.found == nil {
			continue
		}
		list, err := t.found(ctx)
		if err != nil {
			r.unseen = append(r.unseen, terminal.Row{Name: t.name, Text: err.Error()})
			r.names[t.name] = true
		}
		for _, f := range list {
			if f.stays != "" {
				r.stays = append(r.stays, terminal.Row{Name: t.name, Text: f.text + ". " + f.stays})
				continue
			}
			r.there = append(r.there, terminal.Row{Name: t.name, Text: f.text})
			r.names[t.name] = true
		}
	}
	return r
}

// lookWithSign shows that the program is at work: Windows takes some seconds to answer.
func (a *app) lookWithSign(ctx context.Context, name string, traces []trace) (r report) {
	steps := a.screen.Steps(name)
	defer steps.End()
	_ = steps.Run(name, func(*terminal.Step) error { r = look(ctx, traces); return nil })
	return r
}

const (
	stepLook  = "Look for VPS Control on this computer"
	stepAgain = "Look again"
)

func (a *app) uninstall(ctx context.Context, o options) (int, error) {
	if err := a.machine.mayUninstall(); err != nil {
		return exitFailed, err
	}
	traces := a.machine.traces()
	before := a.lookWithSign(ctx, stepLook, traces)
	if o.check {
		return a.check(ctx, before), nil
	}
	if before.isClean() {
		a.screen.Success("There is nothing of VPS Control on this computer", before.stays...)
		return exitGone, nil
	}
	if err := a.mayRemove(ctx, ""); err != nil {
		return exitFailed, fmt.Errorf("Nothing was deleted. %w", err)
	}
	vpss, err := a.machine.list(ctx)
	if err != nil {
		return exitFailed, fmt.Errorf("Nothing was deleted. %w", err)
	}
	a.screen.Card("This goes", "", append(before.there, before.unseen...)...)
	a.screen.Say("Remove everything", a.machine.warning())
	if !o.yes {
		if err := a.agree(); err != nil {
			return failed(err)
		}
	}
	// All questions come first. Whoever stops at one of them still has his domains, and the connection to the VPS.
	work, settings, err := a.machine.questions(ctx, o.yes)
	if err != nil {
		return failed(err)
	}
	rows, err := a.leaveCloudflare(ctx, o.yes, vpss...)
	if err != nil {
		return failed(err)
	}
	if len(rows) > 0 && !o.yes {
		before = a.lookWithSign(ctx, stepLook, traces) // the connection can have left a rule of the firewall
	}
	return a.removeAll(ctx, vpss, traces, before, work, append(rows, settings...))
}

// mayRemove is asked before the questions.
func (a *app) mayRemove(ctx context.Context, folder string) error {
	if err := a.notBusy(); err != nil {
		return err
	}
	return a.machine.obstacles(ctx, folder)
}

var errNothingDeleted = errors.New("Nothing was deleted")

func (a *app) agree() error {
	typed, err := a.screen.AskNow("Type delete to agree")
	if errors.Is(err, terminal.ErrStopped) {
		return err
	}
	if typed != "delete" || err != nil {
		return errNothingDeleted
	}
	return nil
}

// allKeysGo is only true for everything together. The deletion of one VPS leaves the keys of others.
const allKeysGo = "VPS Connect goes with all of its key files, also those for VPSs on other computers."

// check changes nothing.
func (a *app) check(ctx context.Context, r report) int {
	if len(r.there) > 0 {
		_, settings, _ := a.machine.questions(ctx, true) // the removal asks about them
		a.screen.Card("This is on this computer", "", append(append(r.there, r.stays...), settings...)...)
	}
	if len(r.unseen) > 0 {
		a.screen.Card("This could not be seen", "", r.unseen...)
		if a.lacksRights() && a.machine.needsRights() {
			a.screen.Say("More is visible with administrator rights", "Open a terminal as administrator, and run the same command there.")
		}
	}
	switch {
	case len(r.there) > 0:
		return exitSomethingThere
	case len(r.unseen) > 0:
		return exitFailed
	}
	a.screen.Success("There is nothing of VPS Control on this computer", r.stays...)
	return exitDone
}

// removeAll asks nothing. work and rows come from the questions before, and vpss are those that somebody has agreed to lose.
func (a *app) removeAll(ctx context.Context, vpss []vps, traces []trace, before report, work []trace, rows []terminal.Row) (int, error) {
	unlock, err := a.machine.hold()
	if err != nil {
		return failed(err)
	}
	defer unlock()
	now, err := a.machine.list(ctx)
	if err != nil {
		return failed(err)
	}
	if slices.ContainsFunc(now, func(v vps) bool {
		return !slices.ContainsFunc(vpss, func(one vps) bool { return one.ID == v.ID && one.Folder == v.Folder })
	}) {
		return exitFailed, errors.New("Another window has made a VPS since you were asked, so this one removes nothing more. Run it again to see everything that goes")
	}
	a.undo.forget()
	var here, all, last []trace
	for _, t := range traces {
		switch {
		case t.isLast:
			last = append(last, t)
			continue
		case before.names[t.name]:
			here = append(here, t)
		}
		all = append(all, t)
	}
	after, err := a.clear(ctx, append(here, work...), all)
	if err == nil && after.isClean() {
		var end report
		if end, err = a.clear(ctx, last, last); err == nil && end.isClean() {
			a.farewell(append(append(after.stays, end.stays...), rows...))
			return exitGone, nil
		}
		after = end
	}
	return exitFailed, notGone(after, err, "Run this again. What is gone already does no harm")
}

// clear removes these traces, and then looks at all of them again. One that fails is no reason to leave out the others.
// err is about work that leaves nothing to find.
func (a *app) clear(ctx context.Context, work, all []trace) (after report, err error) {
	var names []string
	for _, t := range work {
		names = append(names, t.name)
	}
	steps := a.screen.Steps(append(names, stepAgain)...)
	defer steps.End()
	reasons := map[string]string{}
	for _, t := range work {
		if e := steps.Run(t.name, func(step *terminal.Step) error { return t.remove(ctx, step) }); e != nil && t.found == nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", t.name, e))
		} else if e != nil {
			reasons[t.name] = e.Error()
		}
	}
	_ = steps.Run(stepAgain, func(*terminal.Step) error { after = look(ctx, all); return nil })
	for _, rows := range [][]terminal.Row{after.there, after.unseen} {
		for i, row := range rows {
			if reason := reasons[row.Name]; reason != "" {
				rows[i].Text += "\n    " + strings.ReplaceAll(reason, "\n", "\n    ")
				delete(reasons, row.Name) // once is enough
			}
		}
	}
	return after, err
}

// notGone also tells what to do about it.
func notGone(r report, err error, advice string) error {
	var lines []string
	for _, row := range append(r.there, r.unseen...) {
		lines = append(lines, row.Name+": "+row.Text)
	}
	if err != nil {
		lines = append(lines, err.Error())
	}
	return errors.New("Not everything is gone. This is left:\n" + strings.Join(lines, "\n") + "\n" + advice)
}

// deleteAgain says how to go on after a deletion that failed.
func (a *app) deleteAgain(ctx context.Context, v vps) string {
	name := filepath.Base(v.Folder) // another name is gone with the machine
	if v.hasTwin {                  // that name leads to the other one
		all, err := a.machine.list(ctx)
		if err == nil && !slices.ContainsFunc(all, func(one vps) bool { return one.ID == v.ID }) {
			return "Delete the folder " + v.Folder + " yourself. Do not run delete " + name + ": there is another VPS with a folder of that name"
		}
		if name = v.Name; strings.Contains(name, " ") {
			name = `"` + name + `"`
		}
	}
	return "Run delete " + name + " again. What is gone already does no harm"
}

// switchAway keeps VPS Connect at work when it uses the VPS that goes: with the key of another VPS here. When that fails, the
// deletion still goes on, because open can do this later too.
func (a *app) switchAway(ctx context.Context, v vps) {
	if _, isInUse, err := a.machine.keyOf(ctx, filepath.Base(v.Folder)); err != nil || !isInUse || v.hasTwin {
		return
	}
	all, err := a.machine.list(ctx)
	if err != nil {
		return
	}
	slices.SortStableFunc(all, func(one, other vps) int { // the main one first
		switch {
		case one.IsMain:
			return -1
		case other.IsMain:
			return 1
		}
		return 0
	})
	for _, other := range all {
		name := filepath.Base(other.Folder)
		if other.Folder == v.Folder || other.ID == "" || other.hasTwin {
			continue
		}
		file, _, err := a.machine.keyOf(ctx, name)
		if err != nil || file == "" {
			continue
		}
		if code, err := a.connectTo(ctx, file); err != nil || code != exitDone {
			a.screen.Warn("This computer could not connect to " + name + " yet. The command open " + name + " tries it again")
		}
		return
	}
}

func (a *app) farewell(rows []terminal.Row) {
	a.screen.Success("VPS Control is gone from this computer", append(append(rows, a.machine.elsewhere()...),
		terminal.Row{Name: "npm", Text: "It keeps a small copy of the launcher. \"npm cache npx ls\" shows its key, and \"npm cache npx rm KEY\" deletes it."})...)
}

func (a *app) delete(ctx context.Context, o options) (int, error) {
	v, err := a.pick(ctx, o.name)
	var left report // of a VPS that an earlier try has deleted, before something else failed
	if name := strings.ToLower(o.name); errors.As(err, new(notHere)) && checkName(name) == nil {
		v = a.machine.former(name)
		if left = a.lookWithSign(ctx, "Look for what is left of "+name, slices.Concat(a.machine.tracesOf(v)...)); !left.isClean() {
			err = nil
		}
	}
	if err != nil {
		return exitFailed, err
	}
	if err := a.mayRemove(ctx, v.Folder); err != nil {
		return exitFailed, fmt.Errorf("Nothing was deleted. %w", err)
	}
	text := "The VPS and ALL data in it will be gone for good: instances, files, settings, and the backups that are on this computer."
	rows := []terminal.Row{{Text: v.String()}}
	if !left.isClean() {
		text, rows = "The VPS itself is not here any more. What is left of it on this computer goes as well.", append(left.there, left.unseen...)
	} else if v.IsMain {
		text += " This computer also loses its connection to it."
	}
	a.screen.Card("Delete "+v.Name, "", rows...)
	a.screen.Say("This cannot be undone", text)
	if err := a.agree(); err != nil {
		return failed(err)
	}
	stays, err := a.leaveCloudflare(ctx, false, v)
	if err != nil {
		return failed(err)
	}
	unlock, err := a.machine.hold()
	if err != nil {
		return failed(err)
	}
	defer unlock()
	a.undo.forget()
	a.switchAway(ctx, v)
	for _, part := range a.machine.tracesOf(v) {
		after, err := a.clear(ctx, part, part)
		if err != nil || !after.isClean() {
			return exitFailed, notGone(after, err, a.deleteAgain(ctx, v))
		}
		stays = append(stays, after.stays...)
	}
	a.screen.Success("The VPS "+v.Name+" is gone", stays...)
	if left, err := a.machine.list(ctx); err != nil || len(left) > 0 {
		return failed(err)
	}
	unlock() // for the time of the questions
	a.screen.Say("That was the last VPS here", "Do you want to remove the programs and settings as well? "+allKeysGo)
	// No comes first: a second Enter that somebody sent together with the answer above must not remove anything.
	chosen, err := a.screen.Choose([]terminal.Option{{Name: "No", Detail: "I will make another VPS"}, {Name: "Yes", Detail: "remove VPS Control from this computer"}})
	if err != nil || chosen == 0 {
		return failed(err)
	}
	if err := a.machine.obstacles(ctx, ""); err != nil { // until now it was only about the one VPS
		return exitFailed, fmt.Errorf("The programs and settings stay. %w", err)
	}
	work, rows, err := a.machine.questions(ctx, false)
	if err != nil {
		return failed(err)
	}
	traces := a.machine.traces()
	return a.removeAll(ctx, nil, traces, a.lookWithSign(ctx, stepLook, traces), work, rows)
}

// findAll is found for files and folders.
func findAll(paths ...string) (list []finding, err error) {
	for _, path := range paths {
		_, e := os.Lstat(path)
		if e == nil {
			list = append(list, finding{text: path})
		} else if !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return list, err
}

// exists is also true when the system does not say.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func isBelow(path, folder string) bool {
	return isInside(realPath(path), realPath(folder))
}

// isInside only looks at the text.
func isInside(path, folder string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// realPath is behind all links, and without the short names of Windows, such as RUNNER~1. The end of path may be gone already:
// a rule of the firewall still has it.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	folder := filepath.Dir(path)
	if folder == path {
		return path
	}
	if drive := filepath.VolumeName(path); drive != "" { // a computer in the network that is off takes a long time to not answer
		if _, err := os.Lstat(drive + `\`); err != nil {
			return path
		}
	}
	return filepath.Join(realPath(folder), filepath.Base(path))
}
