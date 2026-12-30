package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	wire "vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
)

// The home screen, and the command status, which shows the same boxes. Looking never asks for administrator rights: what the VPS
// does is in a file that the agent writes for everybody. Every action is a command, and asks for them by itself.

// lookup looks for the newest version once, next to everything else.
type lookup struct {
	mu      sync.Mutex
	version string
	isDone  bool
}

func (a *app) lookForNews(ctx context.Context) *lookup {
	n := &lookup{}
	go func() {
		version, err := a.newest(ctx)
		n.mu.Lock()
		defer n.mu.Unlock()
		if err == nil {
			n.version = version
		}
		n.isDone = true
	}()
	return n
}

func (n *lookup) get() (version string, isDone bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.version, n.isDone
}

// hasNews compares with this program and with the VPS, because both can be behind.
func hasNews(newest string, now wire.Now) bool {
	return release.IsNewer(newest, release.Version) || release.IsNewer(newest, now.Version)
}

// glance is one look at the VPSs here. seen is what the agent says of each one in list, which is empty where there is none.
type glance struct {
	seen    []wire.Now
	list    []terminal.VPS
	answers bool // the dashboard, in this browser
}

// of is what the agent says of the VPS with this name.
func (g glance) of(name string) wire.Now {
	for i, v := range g.list {
		if v.Name == name {
			return g.seen[i]
		}
	}
	return wire.Now{}
}

func (a *app) look(ctx context.Context) (g glance) {
	g.answers = a.answers(ctx)
	main, hasVPS := a.machine.now()
	others := a.machine.others()
	if main.Name = cmp.Or(main.Name, usualName); hasVPS && len(others) == 0 {
		g.seen, g.list = []wire.Now{main}, []terminal.VPS{a.inHome(main, true, g.answers)}
		return g
	}
	if hasVPS {
		others = append([]wire.Now{main}, others...)
	}
	for i, seen := range others {
		opens := a.opens(ctx, vps{Name: seen.Name, IsMain: hasVPS && i == 0})
		g.seen, g.list = append(g.seen, seen), append(g.list, a.inHome(seen, opens, opens && g.answers))
	}
	return g
}

// inHome is one VPS on the home screen. opens says that the dashboard at localhost is its, and answers that this one answers.
func (a *app) inHome(seen wire.Now, opens, answers bool) terminal.VPS {
	const gigabytes = 1 << 30
	v := terminal.VPS{Name: seen.Name,
		UsedRAM: float64(seen.MemUsed) / gigabytes, RAM: float64(seen.MemTotal) / gigabytes, UsedDisk: float64(seen.DiskUsed) / gigabytes, Disk: float64(seen.DiskTotal) / gigabytes}
	if opens {
		v.Address = strings.TrimPrefix(a.dashboard, "http://")
	}
	switch {
	case seen.State == wire.IsOff:
		v.Light = terminal.Off
	case seen.State == wire.IsRunning && !seen.Answers:
		v.Light, v.Doing = terminal.Busy, "On, no answer yet"
	case seen.State == wire.IsRunning || answers:
		v.Light = terminal.On
	}
	if seen.Since > 0 {
		v.Since = time.UnixMilli(seen.Since)
	}
	for _, percent := range seen.CPU {
		v.CPU = append(v.CPU, percent/100)
	}
	return v
}

func (a *app) home(ctx context.Context) (int, error) {
	looking, stop := context.WithCancel(ctx)
	defer stop()
	a.isHome = true
	isGone := false
	err := a.screen.Home(a.homeScreen(ctx, looking, &isGone))
	a.isHome, a.wasElsewhere = false, false // the other window is about an action of long ago
	switch {
	case errors.Is(err, terminal.ErrNoWindow): // somebody answers, but the output goes to a file
		return a.status(ctx, options{})
	case isGone:
		a.screen.Success("VPS Control is gone from this computer")
		return exitGone, nil
	}
	return failed(err)
}

// homeScreen sets isGone after an action that has removed everything.
func (a *app) homeScreen(ctx, looking context.Context, isGone *bool) terminal.Home {
	newest := a.lookForNews(looking)
	var mu sync.Mutex
	var last glance
	return terminal.Home{
		Version: release.Version,
		Look: func() ([]terminal.VPS, error) {
			g := a.look(looking)
			mu.Lock()
			defer mu.Unlock()
			last = g
			return g.list, nil
		},
		Actions: func(v terminal.VPS) []terminal.Action {
			mu.Lock()
			g := last
			mu.Unlock()
			version, isDone := newest.get()
			var rows []row
			if len(g.list) == 0 {
				rows = a.rowsWithoutVPS(g)
			} else {
				rows = a.rows(v, g, version, isDone)
			}
			var list []terminal.Action
			for _, r := range rows {
				list = append(list, terminal.Action{Name: r.name, Detail: r.detail, IsNew: r.isNew, Do: func() (string, error) {
					said, err := a.act(ctx, r)
					*isGone = *isGone || errors.Is(err, terminal.ErrLeave)
					return said, err
				}})
			}
			return list
		},
	}
}

// row is an action that runs a command.
type row struct {
	name, detail string
	isNew        bool
	done         string // what to say when the command has worked
	command      []string
	ask          func() ([]string, error) // in place of command, when something is not clear yet
	isInWindow   bool                     // another program uses this window for it
}

func (a *app) rows(v terminal.VPS, g glance, newest string, isDone bool) (list []row) {
	const asks = "asks for the password"
	seen, several := g.of(v.Name), len(g.list) > 1
	// With one VPS here, the command needs no name.
	command := func(name string) []string {
		if several {
			return []string{name, v.Name}
		}
		return []string{name}
	}
	start := row{name: "Start", detail: asks, done: v.Name + " was started.", command: []string{"start", v.Name}}
	if v.Light != terminal.Off {
		open := a.openRow(g)
		if several {
			open.command = command("open")
		}
		if v.Address == "" {
			open.detail = "connects this computer to " + v.Name + " first"
		}
		list = append(list, open)
	}
	if v.Light == terminal.Off || v.Light == terminal.NoLight {
		list = append(list, start)
	}
	if v.Light != terminal.Off {
		list = append(list, row{name: "Stop", detail: asks, done: v.Name + " was shut down.", command: []string{"stop", v.Name}},
			row{name: "Restart", detail: asks, done: v.Name + " was restarted.", command: []string{"restart", v.Name}})
	}
	if seen.NeedsSpareKey {
		list = append(list, row{name: "Spare key", detail: "No spare key yet: " + a.machine.typed() + " key", isNew: true, done: "The spare key was saved.", command: command("key")})
	}
	update := row{name: "Update", detail: "looks for a new version", done: "The update is done.", command: command("update")}
	switch {
	case hasNews(newest, seen):
		update.detail, update.isNew = newest+" is out", true
	case newest != "" && release.Version != "":
		update.detail = "up to date"
	case isDone:
		update.detail = "the newest version is not known now"
	}
	list = append(list, update,
		row{name: "New password", detail: "with the SSH key", done: "The new password works.", command: command("reset-password")})
	if !a.isWhole() { // that one comes back when it ran before
		list = append(list, row{name: "Start with the computer", detail: "on or off", done: "The start with the computer was changed.", ask: a.askAutostart})
	}
	if m, ok := a.machine.(interface {
		measures() (isOn, isPossible bool)
	}); ok {
		if isOn, isPossible := m.measures(); isOn {
			list = append(list, row{name: "Temperature of the CPU", detail: "on", done: "The temperature is not measured any more.", command: []string{"temperature", "off"}})
		} else if isPossible {
			list = append(list, row{name: "Temperature of the CPU", detail: "off", done: "The dashboard shows the temperature of the CPU.", command: []string{"temperature", "on"}})
		}
	}
	if !a.isWhole() { // no other one can be next to that
		list = append(list, row{name: "Make another VPS", detail: "next to this one, with a name of its own", done: "The installation has ended.", ask: a.askNewVPS})
	}
	if several {
		list = append(list, row{name: "Delete " + v.Name, detail: "asks before anything is deleted", done: v.Name + " is gone.", command: command("delete")})
	}
	return append(list, row{name: "Remove", detail: removes(several), command: []string{"uninstall"}})
}

func removes(several bool) string {
	if several {
		return "everything here, and asks before anything is deleted"
	}
	return "asks before anything is deleted"
}

func (a *app) openRow(g glance) row {
	detail := strings.TrimPrefix(a.dashboard, "http://")
	if !g.answers {
		detail += " does not answer"
	}
	return row{name: "Open the dashboard", detail: detail, done: "The dashboard is in your browser.", command: []string{"open"}}
}

// rowsWithoutVPS are for a computer that is only connected to one.
func (a *app) rowsWithoutVPS(g glance) []row {
	list := []row{
		a.openRow(g),
		{name: "Connect", detail: "repairs VPS Connect, and brings it up to date", done: "This computer is connected.", command: []string{"connect"}, isInWindow: true},
		{name: "Connect with a key file", detail: "to another VPS", done: "This computer is connected.", ask: a.askKeyFile, isInWindow: true},
	}
	return append(list, row{name: "Make a VPS here", detail: "on this computer", done: "The installation has ended.", command: []string{"add"}}, row{name: "Disconnect", detail: "removes VPS Connect from this computer", done: "This computer is not connected any more.", command: []string{"disconnect"}, isInWindow: true})
}

func (a *app) askNewVPS() ([]string, error) {
	values, err := a.screen.Fill(terminal.Page{Title: "What is the name of the new VPS?", Text: "Its commands need this name, such as: " + a.machine.typed() + " start web"},
		[]terminal.Field{{Name: "Name", Note: func([]string) string { return "Small letters, digits and hyphens" }}}, func(values []string, _ int) string {
			if values[0] == usualName {
				return "This is the name of the first one."
			}
			return errorText(checkName(values[0]))
		})
	if err != nil {
		return nil, err
	}
	return []string{"add", values[0]}, nil
}

func (a *app) askAutostart() ([]string, error) {
	i, err := a.screen.Pick(terminal.Page{Title: "Should the VPS start with this computer?", Text: "Off means that it stays off after a power cut, until you start it."},
		[]terminal.Choice{{Name: "Off", Detail: "only when you start it"}, {Name: "On", Detail: "no password is asked then"}}, 0)
	return []string{"autostart", []string{"off", "on"}[i]}, err
}

func (a *app) askKeyFile() ([]string, error) {
	values, err := a.screen.Fill(terminal.Page{Title: "Which key file?", Text: "You get one in the dashboard of the VPS, on the page Devices. You can drag it into this window."},
		[]terminal.Field{{Name: "Key file"}}, func(values []string, _ int) string {
			if !exists(fileIn(values[0])) {
				return "There is no such file. Type where it is, with the folder."
			}
			return ""
		})
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(fileIn(values[0]))
	return []string{"connect", path}, err
}

// fileIn takes away what a terminal puts around a file that is dragged into it.
func fileIn(typed string) string {
	path := strings.TrimSpace(typed)
	for _, quote := range []string{`"`, "'"} {
		if len(path) > 1 && strings.HasPrefix(path, quote) && strings.HasSuffix(path, quote) {
			return path[1 : len(path)-1]
		}
	}
	if runtime.GOOS != "windows" {
		path = strings.ReplaceAll(path, `\ `, " ")
	}
	return path
}

// act runs a command, and says in one sentence how it ended.
func (a *app) act(ctx context.Context, r row) (string, error) {
	args := r.command
	if r.ask != nil {
		var err error
		if args, err = r.ask(); err != nil {
			return "", err
		}
	}
	a.wasElsewhere = false
	var code int
	run := func() (err error) { code, err = a.do(ctx, args); return err }
	var err error
	if r.isInWindow {
		err = a.screen.Lend(func() error {
			err := run()
			if err != nil {
				a.screen.Fail("", err)
			}
			a.screen.Wait("Press Enter to go back.")
			return err
		})
	} else {
		err = run()
	}
	if err != nil {
		return "", err
	}
	switch code {
	case exitDone:
		return r.done, nil
	case exitGone:
		if _, hasVPS := a.machine.now(); args[0] == "disconnect" && (hasVPS || a.machine.isHere()) {
			return r.done, nil
		}
		return "", terminal.ErrLeave
	case exitUnchanged:
		return "Nothing was changed.", nil
	case exitInterrupted:
		if a.wasElsewhere {
			return "It was stopped before its end.", nil
		}
		return "", terminal.ErrStopped
	}
	if a.wasElsewhere && runtime.GOOS == "windows" {
		return "", errors.New("That did not work. The other window has said why.")
	}
	return "", errors.New("That did not work.")
}

const lookWithin = 3 * time.Second // nobody waits longer for a look

func (a *app) status(ctx context.Context, _ options) (int, error) {
	looking, stop := context.WithTimeout(ctx, lookWithin)
	defer stop()
	newest := make(chan string, 1)
	go func() { version, _ := a.newest(looking); newest <- version }()
	g := a.look(ctx)
	var all []vps
	if !a.machine.needsRights() || !a.lacksRights() { // somebody has them already, so nobody is asked
		var err error
		if all, err = a.machine.list(ctx); err != nil {
			a.screen.Warn("Could not look at the virtual machines: " + err.Error())
		}
	}
	rows, others := a.machine.status(), []terminal.Row{}
	for _, v := range all {
		i := slices.IndexFunc(g.list, func(one terminal.VPS) bool { return one.Name == v.Name })
		if i < 0 && v.IsMain && len(g.list) > 0 { // somebody has given its machine another name
			i = 0
		}
		if i < 0 {
			others = append(others, terminal.Row{Name: v.Name, Text: v.String()})
		} else if g.list[i].Light == terminal.NoLight {
			g.list[i].Light = map[string]terminal.Light{wire.IsRunning: terminal.On, wire.IsOff: terminal.Off}[v.State]
		}
	}
	isWell := len(g.list) > 0 && !slices.ContainsFunc(g.list, func(v terminal.VPS) bool {
		return v.Light != terminal.Off && (v.Light != terminal.On || v.Address != "" && !g.answers)
	})
	if a.screen.ShowVPS(g.list) {
		a.screen.Say("", versionText(<-newest, a.machine.typed(), g.seen))
		if isWell && len(others) == 0 {
			return exitDone, nil
		}
	} else {
		for _, v := range g.list {
			rows = append(rows, terminal.Row{Name: v.Name, Text: inWords(v)})
		}
	}
	if rows = append(rows, a.dashboardRow(g)); len(g.list)+len(others) == 0 {
		rows = append(rows, terminal.Row{Name: "VPS", Text: "There is none on this computer"})
	}
	a.screen.Card(product, release.Version, append(rows, others...)...)
	return exitDone, nil
}

func (a *app) dashboardRow(g glance) terminal.Row {
	text := a.dashboard
	if !g.answers {
		text += " does not answer"
	}
	return terminal.Row{Name: "Dashboard", Text: text}
}

func versionText(newest, typed string, seen []wire.Now) string {
	text := "Version " + cmp.Or(release.Version, "for development")
	switch {
	case hasNews(newest, wire.Now{}) || slices.ContainsFunc(seen, func(now wire.Now) bool { return hasNews(newest, now) }):
		return text + ", and " + newest + " is out: " + typed + " update"
	case newest != "" && release.Version != "":
		return text + ", the newest"
	}
	return text
}

// inWords is the box of a VPS where there is no window.
func inWords(v terminal.VPS) string {
	parts := []string{"state unknown"}
	switch v.Light {
	case terminal.On:
		parts[0] = "running"
		if !v.Since.IsZero() {
			parts[0] += " since " + v.Since.Format("2006-01-02 15:04")
		}
	case terminal.Busy:
		parts[0] = "running, but it does not answer yet"
	case terminal.Off:
		parts[0] = "off"
	}
	if n := len(v.CPU); n > 0 {
		parts = append(parts, fmt.Sprintf("CPU %.0f%%", v.CPU[n-1]*100))
	}
	for _, part := range []struct {
		name     string
		used, of float64
	}{{"memory", v.UsedRAM, v.RAM}, {"disk", v.UsedDisk, v.Disk}} {
		if part.used > 0 && part.of > 0 {
			parts = append(parts, fmt.Sprintf("%.1f of %.0f GB of %s", part.used, part.of, part.name))
		}
	}
	return strings.Join(parts, ", ")
}
