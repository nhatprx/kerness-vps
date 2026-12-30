package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/release"
	"vps-control/internal/terminal"
)

type app struct {
	screen       *terminal.Screen
	machine      machine
	dashboard    string // its address
	lacksRights  func() bool
	withRights   func(args ...string) (int, error) // this program again
	runConnect   func(args ...string) (int, error)
	askPassword  func() (string, error)
	newest       func(context.Context) (string, error)          // version at GitHub
	latest       func(context.Context) (release.Release, error) // release.Latest when it is nil
	wasElsewhere bool                                           // another window has shown the end
	isHome       bool                                           // the home screen says how a command ended
	undo         undo                                           // for when a removal stops before it begins
}

type options struct {
	name, keyFile      string
	port               int
	check, yes, window bool
	now                bool
	turn               string // on or off
	older              bool   // somebody has typed that he wants this version, see mayInstall
}

type command struct {
	name, args, text string
	flags            []string
	isHidden         bool // only our own programs use it
	needsRights      func(options) bool
	run              func(*app, context.Context, options) (int, error)
}

func always(options) bool { return true }
func never(options) bool  { return false }

// commands gives the words after the name of the program, and the help.
func commands() []command {
	return []command{
		{name: "add", args: "[NAME] [--port N] [--older]", text: "Makes a VPS on this computer. Only those after the first one have a NAME", flags: []string{"--port", "--older"}, needsRights: always, run: (*app).add},
		{name: "delete", args: "[NAME]", text: "Deletes one VPS with all of its data", needsRights: always, run: (*app).delete},
		{name: "uninstall", args: "[--check] [--yes]", text: "Removes everything: VPS, programs and settings. --check only looks", flags: []string{"--check", "--yes"},
			needsRights: func(o options) bool { return !o.check }, run: (*app).uninstall},
		{name: "status", text: "Shows how the VPS and its programs are", needsRights: never, run: (*app).status},
		{name: "start", args: "[NAME]", text: "Turns a VPS on", needsRights: always, run: (*app).start},
		{name: "stop", args: "[NAME]", text: "Shuts a VPS down", needsRights: always, run: (*app).stop},
		{name: "restart", args: "[NAME]", text: "Shuts a VPS down and turns it on again", needsRights: always, run: (*app).restart},
		{name: "reset-password", args: "[NAME]", text: "Gives the dashboard a new password, when you have forgotten it", needsRights: always, run: (*app).resetPassword},
		{name: "key", args: "[NAME]", text: "Saves a spare copy of the SSH key of this computer", needsRights: always, run: (*app).key},
		{name: "autostart", args: "[on|off]", text: "Shows or changes whether a VPS starts with this computer", needsRights: always, run: (*app).autostart},
		{name: "console", args: "[NAME]", text: "Opens the screen of a VPS, for when the dashboard is broken", needsRights: always, run: (*app).console},
		{name: "open", args: "[NAME]", text: "Opens the dashboard. With a NAME, first connects this computer to that VPS", needsRights: never, run: (*app).open},
		{name: "update", args: "[NAME] [--older]", text: "Updates a VPS and the programs on this computer. --older installs the programs of exactly this version", flags: []string{"--older"}, needsRights: always, run: (*app).update},
		{name: "connect", args: "[KEY_FILE] [--window] [--older]", text: "Connects this computer to a VPS", flags: []string{"--window", "--older"}, needsRights: never, run: (*app).connect},
		{name: "disconnect", text: "Undoes connect", needsRights: never, run: (*app).disconnect},
		{name: "temperature", args: "[on|off]", text: "Shows the temperature of the CPU in the dashboard, or stops that",
			needsRights: func(o options) bool { return o.turn != "" && runtime.GOOS == "windows" }, run: (*app).temperature},
		{name: "help", text: "Shows this list", needsRights: never, run: (*app).help},
		{name: "version", text: "Shows the version", needsRights: never, run: (*app).version},
		{name: "resume", flags: []string{"--older", "--port"}, isHidden: true, needsRights: always, run: (*app).resume},
		{name: "programs", isHidden: true, needsRights: always, run: (*app).programs},
		{name: "thermometer", isHidden: true, needsRights: never, run: (*app).thermometer}, // Windows starts it with the rights that it needs
		{name: "service", args: "[now]", isHidden: true, needsRights: always, run: (*app).service},
	}
}

// run is the whole program.
func (a *app) run(ctx context.Context, args []string) (int, error) {
	code, err := a.chooseCommand(ctx, args)
	if code == exitUnchanged && (!a.wasElsewhere || runtime.GOOS == "windows") { // sudo has said it in this window
		a.screen.Say("", "Nothing was changed.")
	}
	return code, err
}

// chooseCommand is for somebody who has not said what to do.
func (a *app) chooseCommand(ctx context.Context, args []string) (int, error) {
	switch {
	case len(args) > 0:
		return a.do(ctx, args)
	case !a.screen.HasKeyboard():
		_, err := a.help(ctx, options{})
		return exitWrongUse, err
	case !a.machine.isHere():
		return a.do(ctx, []string{"add"})
	case a.machine.unfinished() != "":
		if code, isDone, err := a.offer(ctx, options{}); isDone || err != nil {
			return code, err
		}
	}
	return a.home(ctx)
}

// letGo gives folders free that a command has kept for itself. Only Windows has these.
func (a *app) letGo() {
	if holds, ok := a.machine.(interface{ letGo() }); ok {
		holds.letGo()
	}
}

// do runs one command, when needed in another window that has administrator rights.
func (a *app) do(ctx context.Context, args []string) (int, error) {
	c, o, err := parse(args)
	if err != nil {
		return exitWrongUse, err
	}
	if !c.needsRights(o) || !a.machine.needsRights() || !a.lacksRights() {
		defer a.letGo()
		return c.run(a, ctx, o)
	}
	what := "This needs administrator rights. VPS Control goes on in the window that opens when you press Yes."
	if runtime.GOOS != "windows" {
		what = "This needs the rights of root."
	}
	code := exitDone
	ask := func() (err error) {
		a.screen.Say("Administrator rights", what)
		code, err = a.withRights(append([]string{c.name}, args[1:]...)...)
		if a.isHome && runtime.GOOS != "windows" && (err != nil || code == exitFailed) {
			a.screen.Wait("Press Enter to go back.") // the home screen covers what was said
		}
		return err
	}
	if runtime.GOOS == "windows" {
		err = ask()
	} else {
		err = a.screen.Lend(ask) // sudo asks for a password
	}
	if err != nil {
		return exitFailed, fmt.Errorf("This needs administrator rights. Try again, and agree when you are asked (%w)", err)
	}
	a.wasElsewhere = true
	if code == exitFailed && runtime.GOOS == "windows" && !a.isHome {
		a.screen.Warn("That did not work. The other window has said why")
	}
	return code, nil
}

func parse(args []string) (command, options, error) {
	var o options
	name := args[0]
	switch name {
	case "-h", "-help", "--help":
		name = "help"
	case "--version":
		name = "version"
	}
	list := commands()
	i := slices.IndexFunc(list, func(c command) bool { return c.name == name })
	if i < 0 {
		advice := "To see all commands: help"
		if near := nearest(name, list); near != "" {
			advice = "Did you mean " + near + "?"
		}
		return command{}, o, fmt.Errorf("There is no command %q. %s", args[0], advice)
	}
	c := list[i]
	usage := fmt.Errorf("This is how to use it: %s", strings.TrimSpace(c.name+" "+c.args))
	for rest := args[1:]; len(rest) > 0; rest = rest[1:] {
		flag, value, hasValue := strings.Cut(rest[0], "=")
		switch {
		case strings.HasPrefix(flag, "-"):
			if !slices.Contains(c.flags, flag) || hasValue && flag != "--port" {
				return c, o, fmt.Errorf("%s does not know %s. %w", c.name, rest[0], usage)
			}
		case c.args == "[now]" && rest[0] == "now":
			o.now = true
			continue
		case c.args == "[on|off]" && o.turn == "" && (rest[0] == "on" || rest[0] == "off"):
			o.turn = rest[0]
			continue
		case !strings.HasPrefix(strings.TrimLeft(c.args, "["), "NAME") && !strings.Contains(c.args, "KEY_FILE") || o.name+o.keyFile != "":
			return c, o, usage // for example uninstall vps-test, which is not to remove everything
		case c.name == "connect":
			o.keyFile = rest[0]
			continue
		default:
			o.name = rest[0]
			continue
		}
		switch flag {
		case "--check":
			o.check = true
		case "--yes":
			o.yes = true
		case "--window":
			o.window = true
		case "--older":
			o.older = true
		case "--port":
			if !hasValue && len(rest) > 1 {
				rest = rest[1:]
				value = rest[0]
			}
			port, err := strconv.ParseUint(value, 10, 16)
			if err != nil || port == 0 {
				return c, o, errors.New("--port needs a number from 1 to 65535")
			}
			o.port = int(port)
		}
	}
	if o.check && o.yes {
		return c, o, errors.New("--check changes nothing, so there is nothing to say yes to")
	}
	return c, o, nil
}

// nearest is the command that somebody may have meant, or "".
func nearest(word string, list []command) string {
	word = strings.ToLower(strings.TrimLeft(word, "-"))
	best, least := "", 3 // more mistakes than this are a guess
	for _, c := range list {
		if c.isHidden {
			continue
		}
		d := distance(word, c.name)
		if len(word) > 1 && strings.HasPrefix(c.name, word) {
			d = 0
		}
		if d < min(least, len(c.name)-1) {
			best, least = c.name, d
		}
	}
	return best
}

// distance counts the letters to change, add or take away.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for i := range row {
		row[i] = i
	}
	for i := range len(a) {
		before := row[0]
		row[0] = i + 1
		for j := range len(b) {
			change := before
			if a[i] != b[j] {
				change++
			}
			before = row[j+1]
			row[j+1] = min(change, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

func (a *app) help(context.Context, options) (int, error) {
	var rows []terminal.Row
	for _, c := range commands() {
		if !c.isHidden {
			rows = append(rows, terminal.Row{Name: strings.TrimSpace(c.name + " " + c.args), Text: c.text})
		}
	}
	a.screen.Card(product, release.Version, rows...)
	a.screen.Say("How to use it", "Put a command after the name of the program. Without one, it shows everything on one screen.\n  "+a.machine.typed()+" status")
	return exitDone, nil
}

func (a *app) version(context.Context, options) (int, error) {
	fmt.Println(cmp.Or(release.Version, "development"))
	return exitDone, nil
}

func (a *app) add(ctx context.Context, o options) (int, error) {
	o.name = cmp.Or(o.name, usualName)
	if err := checkName(o.name); err != nil {
		return exitWrongUse, err
	}
	if a.machine.unfinished() != "" {
		code, _, err := a.offer(ctx, o)
		return code, err
	}
	if err := a.notBusy(); err != nil {
		return exitFailed, err
	}
	if err := a.mayInstall(ctx, o); err != nil {
		return exitFailed, err
	}
	if o.name != usualName {
		if err := a.mayAddAnother(ctx, o.name); err != nil {
			return exitFailed, err
		}
	}
	return failed(a.machine.add(ctx, o, a.undo.add))
}

// sameVersion is for a VPS next to the main one: it uses the programs that are here, and does not touch them.
func (a *app) sameVersion(ctx context.Context, name string) error {
	if has := a.machine.installed(ctx); release.Version != "" && has != "" && has != release.Version {
		return fmt.Errorf("The programs on this computer are version %s, and this is version %s. Run %s update first, then add %s", has, release.Version, a.machine.typed(), name)
	}
	return nil
}

// notBusy is an early answer, so that nobody types a lot for nothing. What counts is the lock after the last question.
func (a *app) notBusy() error {
	unlock, err := a.machine.hold()
	if err == nil {
		unlock()
	}
	return err
}

// mayAddAnother is for a VPS next to the main one, which brings what all of them need on this computer.
func (a *app) mayAddAnother(ctx context.Context, name string) error {
	if err := a.sameVersion(ctx, name); err != nil {
		return err
	}
	all, err := a.machine.list(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(all, func(v vps) bool { return v.IsMain && v.ID != "" }) {
		return errors.New("The first VPS has no name of its own. Make it with add alone, and then this one")
	}
	for _, v := range all {
		if v.ID != "" && (strings.EqualFold(v.Name, name) || strings.EqualFold(filepath.Base(v.Folder), name)) {
			return fmt.Errorf("There is a VPS called %s already. Choose another name", name)
		}
	}
	return nil
}

// mayInstall refuses to replace programs that are newer than this one. This program can be an old download, or somebody can
// show the launcher an old release, and then holes would come back that were closed since. Everything that installs asks this
// before it changes anything. The way back of the updater does not need it: that puts files back and installs nothing.
func (a *app) mayInstall(ctx context.Context, o options) error {
	if o.older || release.Version == "" { // a build for development is for those who know
		return nil
	}
	has := a.machine.installed(ctx)
	if !release.IsNewer(has, release.Version) {
		return nil
	}
	return fmt.Errorf("Version %s is installed on this computer, and this is version %s, which is older. So nothing was changed. An older version can have a hole that is closed by now.\n"+
		"Try again later: %s starts the newest version, unless it cannot reach GitHub. If you still want the older one, add --older to the command", has, release.Version, npx)
}

// offer is for an installation that did not get to its end. isDone is false when everything is to stay as it is.
func (a *app) offer(ctx context.Context, o options) (code int, isDone bool, err error) {
	if err := a.notBusy(); err != nil { // it only looks as if it was cut off
		return exitFailed, true, err
	}
	title, removes, words := "The installation "+notDone, "delete everything that it has put on this computer", []string{"uninstall"}
	if name := a.machine.unfinished(); name != usualName { // the main VPS works, and must not go with this one
		title, removes, words = "The installation of "+name+" "+notDone, "delete "+name+", and nothing else", []string{"delete", name}
	}
	a.screen.Say(title, "What do you want to do? Use the arrows, then Enter.")
	chosen, err := a.screen.Choose([]terminal.Option{{Name: "Continue", Detail: "go on where it stopped"}, {Name: "Remove", Detail: removes},
		{Name: "Nothing", Detail: "leave everything as it is"}})
	if err != nil {
		code, err = failed(err)
		return code, true, err
	}
	if chosen == 2 {
		return exitDone, false, nil
	}
	if chosen == 0 {
		words = []string{"resume"}
		if o.older {
			words = append(words, "--older")
		}
		if o.port != 0 && o.name == a.machine.unfinished() {
			words = append(words, "--port", strconv.Itoa(o.port))
		}
	}
	code, err = a.do(ctx, words)
	return code, true, err
}

const notDone = "did not get to its end"

// unfinishedText is what status says after the version.
func unfinishedText(m machine) string {
	switch name := m.unfinished(); name {
	case "":
		return ""
	case usualName:
		return ", but the installation " + notDone
	default:
		return ", but the installation of " + name + " " + notDone
	}
}

func (a *app) resume(ctx context.Context, o options) (int, error) {
	if err := a.mayInstall(ctx, o); err != nil {
		return exitFailed, err
	}
	if name := a.machine.unfinished(); name != "" && name != usualName {
		if err := a.sameVersion(ctx, name); err != nil {
			return exitFailed, err
		}
	}
	return failed(a.machine.resume(ctx, o, a.undo.add))
}
func (a *app) programs(ctx context.Context, o options) (int, error) {
	if err := a.mayInstall(ctx, o); err != nil {
		return exitFailed, err
	}
	return failed(a.machine.installPrograms(ctx))
}
func (a *app) service(ctx context.Context, o options) (int, error) {
	return failed(a.machine.runService(ctx, o.now))
}
func (a *app) temperature(ctx context.Context, o options) (int, error) {
	if m, ok := a.machine.(interface {
		temperature(ctx context.Context, turn string) error
	}); ok {
		return failed(m.temperature(ctx, o.turn))
	}
	text := "This command is only for Windows. Linux tells the temperature of the CPU by itself, so there is nothing to turn on."
	if runtime.GOOS == "darwin" {
		text = "This command is only for Windows. macOS does not tell the temperature of the CPU, so the dashboard does not show it."
	}
	a.screen.Say("Temperature of the CPU", text)
	return exitDone, nil
}
func (a *app) thermometer(context.Context, options) (int, error) {
	if m, ok := a.machine.(interface{ runThermometer() error }); ok {
		return failed(m.runThermometer())
	}
	return exitFailed, errors.New("This is only for Windows")
}

// pick finds a VPS by its name, or the only one.
// notHere is an error that says that there is no such VPS. Parts of it can still be there, see delete.
type notHere string

func (e notHere) Error() string { return string(e) }

func (a *app) pick(ctx context.Context, name string) (vps, error) {
	all, err := a.machine.list(ctx)
	if err != nil {
		return vps{}, err
	}
	var names []string
	for _, v := range all {
		names = append(names, v.Name)
	}
	fit := slices.DeleteFunc(slices.Clone(all), func(v vps) bool {
		return name != "" && !strings.EqualFold(v.Name, name) && !strings.EqualFold(filepath.Base(v.Folder), name)
	})
	switch {
	case len(all) == 0:
		return vps{}, notHere("There is no VPS on this computer")
	case len(fit) == 0:
		return vps{}, notHere(fmt.Sprintf("There is no VPS called %q here. There is: %s", name, strings.Join(names, ", ")))
	case len(fit) > 1:
		return vps{}, fmt.Errorf("Say which one. There is: %s", strings.Join(names, ", "))
	}
	return fit[0], nil
}

// work does one thing with one VPS.
func (a *app) work(ctx context.Context, name, step, result string, do func(context.Context, vps) error) (int, error) {
	v, err := a.pick(ctx, name)
	if err != nil {
		return exitFailed, err
	}
	step = fmt.Sprintf(step, v.Name)
	steps := a.screen.Steps(step)
	err = steps.Run(step, func(*terminal.Step) error { return do(ctx, v) })
	steps.End()
	if err == nil {
		a.screen.Success(fmt.Sprintf(result, v.Name))
	}
	return failed(err)
}

func (a *app) console(ctx context.Context, o options) (int, error) {
	return a.work(ctx, o.name, "Open the screen of %s", "The screen of %s is open. Sign in as root, with the password that you chose for it", a.machine.console)
}

func (a *app) answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, a.dashboard, nil)
	if err != nil {
		return false
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode == http.StatusOK
}

func (a *app) open(ctx context.Context, o options) (int, error) {
	if o.name != "" {
		file, isInUse, err := a.machine.keyOf(ctx, strings.ToLower(o.name))
		if err != nil {
			return exitFailed, err
		}
		if file != "" && (!isInUse || !a.answers(ctx)) {
			return a.connectTo(ctx, file)
		}
	}
	if !a.answers(ctx) {
		return exitFailed, fmt.Errorf("The dashboard does not answer at %s. Is the VPS on, and is this computer connected to it? %s status shows more", a.dashboard, a.machine.typed())
	}
	if err := a.machine.open(a.dashboard); err != nil {
		return exitFailed, fmt.Errorf("Could not open the browser. Open %s yourself (%w)", a.dashboard, err)
	}
	return exitDone, nil
}

// connectTo lets VPS Connect use another one of the keys that it has, and then it opens the dashboard. A newer VPS Connect
// stays, because nobody asked for a version here.
func (a *app) connectTo(ctx context.Context, keyFile string) (int, error) {
	if isDone, err := a.machine.connect(ctx, keyFile); isDone || err != nil {
		return failed(err)
	}
	return a.runConnect("connect", keyFile, "--keep-newer")
}

func (v vps) String() string {
	parts := []string{v.State}
	if v.CPU > 0 {
		parts = append(parts, fmt.Sprintf("%d vCPU", v.CPU))
	}
	if v.MemoryGB > 0 {
		parts = append(parts, fmt.Sprintf("%.1f GB of memory", v.MemoryGB))
	}
	if v.DiskGB > 0 {
		parts = append(parts, fmt.Sprintf("%.0f GB of disk", v.DiskGB))
	}
	return strings.Join(parts, ", ") + ", in " + v.Folder
}

func (a *app) connect(ctx context.Context, o options) (int, error) {
	args := []string{"connect"}
	if o.keyFile != "" {
		path, err := filepath.Abs(o.keyFile)
		if err != nil {
			return exitFailed, err
		}
		if _, err := os.Stat(path); err != nil {
			return exitFailed, fmt.Errorf("Could not read the key file: %w", err)
		}
		o.keyFile = path
		args = append(args, path)
	}
	if o.older {
		if a.machine.needsRights() && !a.lacksRights() { // see machine.connect
			return exitWrongUse, errors.New("VPS Connect belongs to you, and not to the administrator. Use --older without administrator rights")
		}
		args = append(args, "--older")
	}
	if o.window {
		args = append(args, "--window")
	} else if isDone, err := a.machine.connect(ctx, o.keyFile); isDone || err != nil {
		return failed(err)
	}
	return a.runConnect(args...)
}

// disconnect returns 10 like vps-connect does: on a computer that only connects, that is all there is.
func (a *app) disconnect(context.Context, options) (int, error) {
	if err := a.machine.mayUninstall(); err != nil {
		return exitFailed, err
	}
	return a.runConnect("disconnect")
}
