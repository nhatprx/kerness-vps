package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	vpshost "vps-control/internal/host"
	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
	"vps-control/internal/update"
)

// The command update brings the VPS and then the programs on this computer to the newest version. It only asks for that and
// looks on: the VPS updates itself, and so does this computer, with a service. That one replaces the file of this very
// program too, which goes on with the old one until it ends.

// How long to wait for a sign of life. Tests can change these.
var (
	lookAtUpdateEvery = 500 * time.Millisecond
	updateOrderWithin = time.Minute      // the VPS may have to ask GitHub first
	saysNothingFor    = 36 * time.Minute // a little more than internal/update and internal/hostupdate allow for one stage
	awayFor           = 10 * time.Minute // more than the dashboard needs to stop, to start and to go back
	hostBeginsWithin  = time.Minute
)

func (a *app) update(ctx context.Context, o options) (int, error) {
	if err := a.mayInstall(ctx, o); err != nil {
		return exitFailed, err
	}
	// Without programs that work, there is nothing that could update them. Then this program installs itself. So it does when it
	// is the newer one, which npx has just downloaded, or when somebody wants exactly this version.
	has := a.machine.installed(ctx)
	if o.older || release.Version == "" || has == "" || release.IsNewer(release.Version, has) {
		return failed(a.machine.update(ctx))
	}
	return a.toNewest(ctx, o.name, has)
}

// news is what there is to update.
type news struct {
	release.Release
	v                vps
	store            hostkey.Store
	owner            vpshost.Owner
	has              string // the version of the programs here
	isOff            bool
	isForVPS, isHere bool // who needs the new version
}

func (a *app) toNewest(ctx context.Context, name, has string) (int, error) {
	v, err := a.choose(ctx, name, wish{title: "Which VPS should be updated?", text: "The programs on this computer are for all of them, and get the new version too.", fits: func(vps) bool { return true }})
	if err != nil {
		return failed(err)
	}
	n := news{v: v, has: has}
	if err := a.screen.Busy(terminal.Page{Title: "Update"}, "Looking for a new version", func() error { return n.look(ctx, a) }); err != nil {
		return failed(err)
	}
	if !n.isForVPS && !n.isHere {
		title, rows := n.nothingNew(a.machine.typed())
		_, err := a.screen.Done(title, "", rows...)
		return failed(err)
	}
	var top []terminal.Line
	_, key, err := a.findKey(ctx, v, "Update to "+n.Version)
	switch {
	case err == nil:
		top = append(top, key)
	case !n.isOff || !errors.Is(err, hostkey.ErrNotYet): // the programs here do not need what the VPS has never said
		return failed(err)
	}
	if a.screen.HasKeyboard() { // a script that says update means it
		if err := a.askForUpdate(n, top); err != nil {
			return failed(err)
		}
	}
	away, err := a.runUpdate(ctx, &n, top)
	if err != nil {
		return failed(err)
	}
	title, rows := n.result(away, a.machine.typed())
	if !hasSpare(a.machine, v) { // the key can be as new as this version
		rows = append(rows, terminal.Row{Name: "Spare key", Text: "None is saved yet. Save one with: " + a.machine.typed() + " key" + v.words()})
	}
	_, err = a.screen.Done(title, "", rows...)
	return failed(err)
}

func (n *news) look(ctx context.Context, a *app) (err error) {
	latest := a.latest
	if latest == nil {
		latest = release.Latest
	}
	if n.Release, err = latest(ctx); err != nil {
		return err
	}
	if n.store, err = a.machine.keys(n.v); err != nil {
		return err
	}
	n.isOff = !strings.HasPrefix(n.v.State, "running") && !strings.HasPrefix(n.v.State, "starting") // there can be a problem behind it
	if n.owner, err = n.store.Owner(); err != nil && (!n.isOff || !errors.Is(err, hostkey.ErrNotYet)) {
		return err // also for a VPS of version 1.0.0, which has a button for its update and knows no orders
	}
	n.isHere = release.IsNewer(n.Version, n.has)
	n.isForVPS = !n.isOff && release.IsNewer(n.Version, n.owner.Version)
	return nil
}

// later is about a VPS that is off, and did not get the new version.
func (n news) later(typed string) []terminal.Row {
	if !n.isOff || n.owner.Version != "" && !release.IsNewer(n.Version, n.owner.Version) {
		return nil
	}
	text := "It is off, so it was not updated. "
	if n.owner.Version != "" {
		text = "It is off, with version " + n.owner.Version + ". "
	}
	return []terminal.Row{{Name: n.v.Name, Text: text + fmt.Sprintf("For its update, type: %s start%[2]s, then %[1]s update%[2]s", typed, n.v.words())}}
}

func (n news) nothingNew(typed string) (title string, rows []terminal.Row) {
	later := n.later(typed)
	rows = append([]terminal.Row{{Name: "Version", Text: n.has}}, later...)
	if later != nil {
		return "The programs on this computer are up to date", rows
	}
	return "Everything is up to date", rows
}

// result says of the time without dashboard only what somebody has measured.
func (n news) result(away *time.Duration, typed string) (title string, rows []terminal.Row) {
	switch {
	case away == nil:
	case *away == 0:
		rows = append(rows, terminal.Row{Name: "Away", Text: "The dashboard answered all the time."})
	default:
		rows = append(rows, terminal.Row{Name: "Away", Text: fmt.Sprintf("The dashboard, for about %s", seconds(*away))})
	}
	title = "Version " + n.Version + " runs"
	if later := n.later(typed); later != nil {
		title, rows = "This computer has version "+n.has+" now", append(rows, later...)
	}
	return title, rows
}

func seconds(d time.Duration) string {
	if n := int((d + time.Second - 1) / time.Second); n != 1 {
		return fmt.Sprintf("%d seconds", n)
	}
	return "1 second"
}

const mostNotes = 400 // the rest is in the dashboard, and the question has to fit into the window

func (a *app) askForUpdate(n news, top []terminal.Line) error {
	text := []rune(strings.TrimSpace(n.Notes))
	if len(text) > mostNotes {
		text = append(text[:mostNotes], '.', '.', '.')
	}
	p := terminal.Page{Title: "Update to " + n.Version, Top: top, Text: string(text)}
	from := n.has
	if n.isForVPS {
		from = n.owner.Version
		p.Text += "\nYour instances, websites and Agent Pool go on running, unless this version has a new program for one of them. The dashboard and VPS Connect can be away for a few seconds."
	} else {
		p.Text += "\nThis is only for the programs on this computer. The VPS stays as it is."
		if n.isOff {
			p.Text = strings.TrimSuffix(p.Text, "The VPS stays as it is.") + n.v.Name + " is off, so it cannot be updated now."
		}
	}
	chosen, err := a.screen.Pick(p, []terminal.Choice{{Name: "Update now", Detail: from + " to " + n.Version}, {Name: "Later", Detail: "change nothing"}}, 0)
	if err == nil && chosen == 1 {
		err = terminal.ErrBack
	}
	return err
}

// The steps. The VPS goes through the first four, see update.Stage.
const (
	downloading  = "Download"
	installing   = "Install beside the old one"
	switching    = "Change over"
	checking     = "Look again"
	thisComputer = "This computer"
)

// What goes on without this program, for somebody who stops it.
const (
	mayHaveBegun = "The VPS may have got the order for the update already. If it has, it goes on with it. The dashboard shows it under Settings."
	vpsGoesOn    = "The VPS goes on with its update without this window, and goes back to the old version if that fails. The dashboard shows it under Settings."
	vpsHasIt     = "The VPS has the new version."
	asksThis     = " Afterwards it asks this computer to update its programs too."
	hostGoesOn   = "The update of the programs on this computer goes on without this window, and puts the old ones back if it fails."
)

// runUpdate does the work. away is how long the dashboard did not answer, or nil when nobody could see it from here before.
func (a *app) runUpdate(ctx context.Context, n *news, top []terminal.Line) (away *time.Duration, err error) {
	var names []string
	if n.isForVPS {
		names = append(names, downloading, installing, switching, checking)
	}
	if n.isHere {
		names = append(names, thisComputer)
	}
	steps := a.screen.Work(terminal.Page{Title: "Updating to " + n.Version, Top: top, Stop: "stop looking", HasClock: true}, names...)
	defer steps.End()
	left := &leaving{}
	a.undo.add(func() { left.say(a.screen) })
	defer a.undo.forget()
	w := watch{a: a, steps: steps}
	if a.opens(ctx, n.v) { // with another VPS behind localhost, it would say nothing about this one
		w.begin(ctx)
	}
	defer func() { away = w.end() }()
	if n.isForVPS {
		if err := a.updateVPS(ctx, n, steps, &w, left); err != nil {
			return nil, err
		}
	}
	if n.isHere {
		err = steps.Run(thisComputer, func(step *terminal.Step) error { return a.updateHost(ctx, n, step, left) })
		if err != nil && n.isForVPS {
			err = fmt.Errorf("The VPS has version %s now, but the programs on this computer have not. %w", n.Version, err)
		}
	}
	return nil, err
}

// leaving is the last thing that somebody reads after Ctrl+C. It is read while the work still goes on.
type leaving struct {
	mu   sync.Mutex
	text string
}

func (l *leaving) set(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = text
}

func (l *leaving) say(screen *terminal.Screen) {
	l.mu.Lock()
	defer l.mu.Unlock()
	screen.Say("", cmp.Or(l.text, "Nothing was changed."))
}

// --- The dashboard meanwhile

// watch looks whether the dashboard answers. Of everything else in the VPS nothing here knows how it is, so it says nothing.
type watch struct {
	a       *app
	steps   *terminal.Steps
	stop    context.CancelFunc
	stopped chan struct{}

	mu    sync.Mutex
	since time.Time // it does not answer since then
	away  time.Duration
}

func (w *watch) begin(ctx context.Context) {
	if !w.a.answers(ctx) {
		return // this computer has no VPS Connect, or it is off
	}
	ctx, w.stop = context.WithCancel(ctx)
	w.stopped = make(chan struct{})
	w.show(true)
	go func() {
		defer close(w.stopped)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(lookAtUpdateEvery / 2):
			}
			began := time.Now()
			isThere := w.a.answers(ctx)
			if ctx.Err() == nil {
				w.note(isThere, began)
			}
		}
	}()
}

func (w *watch) note(isThere bool, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case !isThere && w.since.IsZero():
		w.since = at
	case isThere && !w.since.IsZero():
		w.away += time.Since(w.since)
		w.since = time.Time{}
	}
	w.show(isThere)
}

func (w *watch) show(isThere bool) {
	line := terminal.Line{Light: terminal.On, Text: "Dashboard", Detail: "answers"}
	if !isThere {
		line.Light, line.Detail = terminal.Busy, "does not answer at the moment"
	}
	w.steps.Below("Meanwhile", line)
}

// isAway is for how long now, and 0 for a dashboard that nobody could see before.
func (w *watch) isAway() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.since.IsZero() {
		return 0
	}
	return time.Since(w.since)
}

func (w *watch) end() *time.Duration {
	if w.stop == nil {
		return nil
	}
	w.stop()
	<-w.stopped
	away := w.away + w.isAway()
	return &away
}

// --- The VPS

// updateVPS gives the order, and then follows what the VPS says about it. The connection may be away meanwhile.
func (a *app) updateVPS(ctx context.Context, n *news, steps *terminal.Steps, w *watch, left *leaving) error {
	then := ""
	if n.isHere {
		then = asksThis
	}
	f := vpsFollower{news: n, watch: w, before: n.owner.Update}
	for i, name := range []string{downloading, installing, switching, checking} {
		err := steps.Run(name, func(step *terminal.Step) error {
			if i == 0 {
				step.Detail("asking the VPS")
				left.set(mayHaveBegun)
				if err := f.order(ctx); err != nil {
					return err
				}
				left.set(vpsGoesOn + then)
				step.Detail("the VPS does it")
			}
			if err := f.until(ctx, i+1); err != nil {
				return err
			}
			step.Result([]string{"signature is right", "done", "done", "version " + n.Version + " works"}[i])
			return nil
		})
		if err != nil {
			return err
		}
	}
	left.set(vpsHasIt + then)
	return nil
}

type vpsFollower struct {
	*news
	watch  *watch
	before *vpshost.UpdateStatus // the last one before the order
	stage  int                   // how far it is. It never goes back, except at the end
	last   vpshost.Owner
	moved  time.Time // when the VPS said something new
}

func (f *vpsFollower) order(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, updateOrderWithin)
	defer cancel()
	if f.owner.HostKey == "" { // it has just come from version 1.0.0
		if err := f.store.Offer(ctx); err != nil {
			return err
		}
	}
	err := f.store.Order(ctx, vpshost.OrderUpdate, f.Version)
	if err == nil || errors.Is(err, hostkey.ErrNotReached) || errors.Is(err, hostkey.ErrNoAnswer) || ctx.Err() != nil {
		return err
	}
	// Somebody can have pressed the button in the dashboard a moment ago.
	if owner, e := f.store.Owner(); e == nil && owner.Update != nil && !hasEnded(owner.Update.Stage) && owner.Update.Version == f.Version {
		return nil
	}
	return err
}

// until waits until the VPS is at this step or behind it. The steps are those of updateVPS, and after the last one the VPS keeps
// its new version. Until then it can still go back.
func (f *vpsFollower) until(ctx context.Context, step int) error {
	if f.moved.IsZero() {
		f.moved = time.Now()
	}
	for {
		if owner, err := f.store.Owner(); err == nil {
			if f.last.Version != owner.Version || !isSame(f.last.Update, owner.Update) {
				f.last, f.moved = owner, time.Now()
			}
			if err := f.take(owner); err != nil {
				return err
			}
		}
		if f.stage >= step {
			return nil
		}
		if f.watch.isAway() > awayFor || time.Since(f.moved) > saysNothingFor {
			return errors.New("This computer hears nothing of the VPS any more, so it is not known how its update ended. Look at the VPS with the command status, or at its screen with the command console. The programs on this computer were not changed")
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
}

func (f *vpsFollower) take(owner vpshost.Owner) error {
	u := owner.Update
	isOver := u == nil || hasEnded(u.Stage)
	if isOver && owner.Version != "" && !release.IsNewer(f.Version, owner.Version) {
		f.stage = 4
		return nil
	}
	if u == nil || isOver && isSame(u, f.before) {
		return nil
	}
	switch update.Stage(u.Stage) {
	case update.Installing:
		f.stage = max(f.stage, 1)
	case update.Switching:
		f.stage = max(f.stage, 2)
	case update.Checking:
		f.stage = max(f.stage, 3)
	case update.Refused:
		return fmt.Errorf("The VPS did not begin with the update, and nothing was changed: %s", u.Error)
	case update.Undone:
		return fmt.Errorf("The update of the VPS did not work: %s. It went back to version %s. The programs on this computer were not changed", strings.TrimRight(u.Error, "."), cmp.Or(u.From, owner.Version))
	}
	return nil
}

func isSame(a, b *vpshost.UpdateStatus) bool { return a == b || a != nil && b != nil && *a == *b }

// hasEnded is the same for the VPS and for this computer.
func hasEnded(stage string) bool {
	return stage == string(update.Done) || stage == string(update.Refused) || stage == string(update.Undone)
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(lookAtUpdateEvery):
		return nil
	}
}

// --- This computer

// updateHost starts the service that updates the programs here, and follows what it writes. The VPS can have asked for the same
// a moment ago, and then this is about that run.
func (a *app) updateHost(ctx context.Context, n *news, step *terminal.Step, left *leaving) error {
	a.letGo() // the service has to do its work as if this program was not there
	before, err := a.machine.updateStatus()
	if err != nil {
		return err
	}
	if has := a.machine.installed(ctx); has != "" && !release.IsNewer(n.Version, has) {
		n.has = has
		step.Result("version " + has)
		return nil
	}
	step.Detail("asking the updater")
	left.set(hostGoesOn)
	asked := time.Now()
	last, moved := before, asked
	isAtWork := before != nil && !hasEnded(string(before.Stage)) && time.Since(time.UnixMilli(before.At)).Abs() < saysNothingFor
	for ; ; err = pause(ctx) {
		if err != nil {
			return err
		}
		if s, err := a.machine.updateStatus(); err == nil && s != nil && (last == nil || *s != *last) {
			last, moved, isAtWork = s, time.Now(), true
		}
		switch {
		case !isAtWork && time.Since(asked) > hostBeginsWithin:
			return fmt.Errorf("The updater of this computer did not begin. Is another window of VPS Control open? Close it, then try again. If that does not help, type: %s update --older", a.machine.typed())
		case !isAtWork:
			// Again and again, because the one that just runs can be only for a repair, as after the start of the computer.
			if err := a.machine.startUpdater(ctx); err != nil {
				return fmt.Errorf("Could not start the updater of this computer: %w. To install the programs without it, type: %s update --older", err, a.machine.typed())
			}
		case hasEnded(string(last.Stage)):
			return a.hostEnded(ctx, n, step, *last)
		case time.Since(moved) > saysNothingFor:
			return errors.New("The updater of this computer says nothing any more. Restart this computer: then it puts the old programs back. After that, try again")
		case last.Stage == hostupdate.Installing:
			step.Detail("installing, and restarting VPS Agent")
		default:
			step.Detail("downloading")
		}
	}
}

func (a *app) hostEnded(ctx context.Context, n *news, step *terminal.Step, s hostupdate.Status) error {
	switch s.Stage {
	case hostupdate.Done:
		n.has = s.Version
	case hostupdate.Undone:
		return fmt.Errorf("The update of the programs on this computer did not work: %s. They went back to version %s", strings.TrimRight(s.Error, "."), s.From)
	default:
		// It also refuses a second run right after one that worked.
		has := a.machine.installed(ctx)
		if has == "" || release.IsNewer(n.Version, has) {
			return fmt.Errorf("The programs on this computer were not updated: %s", s.Error)
		}
		n.has = has
	}
	step.Result("version " + n.has)
	return nil
}
