package terminal

import (
	"cmp"
	"fmt"
	"os"
	"sync"
	"time"
)

const frameTime = 80 * time.Millisecond

type state int

const (
	waiting state = iota
	running
	done
	failed
)

// Steps is a list of what the program does, with a sign of life on the step at work. Until End nothing else may write
// to the window.
type Steps struct {
	s         *Screen
	mu        sync.Mutex
	list      []*Step
	page      *Page // nil for a list of its own
	below     []Line
	heading   string // of below
	started   time.Time
	back      func() error // gives the keyboard back. nil when nothing is drawn
	keepsKeys bool         // see Busy
	stop      chan struct{}
	stopped   chan struct{}
}

type Step struct {
	of       *Steps
	name     string
	state    state
	detail   string
	part     float64 // of the bar, below 0 without one
	started  time.Time
	took     time.Duration
	result   string
	warnings []string
}

// LeaveInterrupts is for a program that has something to put back at Ctrl+C, and handles it alone. Otherwise the steps end the
// program, and could be faster than it.
func (s *Screen) LeaveInterrupts() { s.leavesInterrupts = true }

// Freeze is for the end of such a program. Nothing moves any more, the screen of the shell is back, and its cursor and keyboard
// too, so the last words stay readable. A question that waits never gets an answer: only the caller goes on.
func (s *Screen) Freeze() {
	s.stepsLock.Lock()
	defer s.stepsLock.Unlock()
	s.isFrozen = true
	if s.steps != nil {
		s.steps.end(true)
	}
	s.giveBack(true)
	s.tell()
}

func (s *Screen) endSteps() {
	s.stepsLock.Lock()
	defer s.stepsLock.Unlock()
	if s.steps != nil {
		s.steps.end(false)
	}
}

// Steps shows a list that stays in the window.
func (s *Screen) Steps(names ...string) *Steps { return s.startSteps(nil, names) }

// Work shows steps on a page. When everything went well, the page goes away at End, and Done says the result. Otherwise the list
// stays, or Done and the end of the full screen show what was wrong.
func (s *Screen) Work(p Page, names ...string) *Steps {
	if !s.isLive {
		s.printPage(p)
	}
	return s.startSteps(&p, names)
}

// Busy shows one line while work runs, such as "Looking for the SSH key". What somebody types meanwhile gets into the fields that
// come next: a password without its first letters would be a wrong one. It chooses and confirms nothing.
func (s *Screen) Busy(p Page, text string, work func() error) error {
	st := s.Work(p, text)
	st.keepsKeys, s.hasOldKeys = true, true
	defer st.End()
	err := st.Run(text, func(*Step) error { return work() })
	st.change(func() { st.list = nil }) // the error says enough
	return err
}

func (s *Screen) startSteps(p *Page, names []string) *Steps {
	s.stepsLock.Lock()
	defer s.stepsLock.Unlock()
	st := &Steps{s: s, page: p, stop: make(chan struct{}), stopped: make(chan struct{}), started: time.Now()}
	for _, name := range names {
		st.list = append(st.list, &Step{of: st, name: name, part: -1})
	}
	if !s.isLive || s.isFrozen {
		close(st.stopped)
		return st
	}
	s.steps = st
	if p == nil && !s.isOnOther() {
		s.print("")
	}
	ends := []os.Signal{os.Interrupt}
	if p != nil {
		ends = endings
	}
	st.back = func() error { return nil }
	if back, err := s.take(s.quiet, ends...); err == nil {
		st.back = back
	}
	go func() {
		defer close(st.stopped)
		tick := time.NewTicker(frameTime)
		defer tick.Stop()
		for {
			st.draw()
			select {
			case <-st.stop:
				return
			case <-tick.C:
			}
		}
	}()
	return st
}

// End may be called more than once.
func (st *Steps) End() { st.end(false) }

// end leaves a list of the window. A page goes, but how far it got stays to be read when it was stopped or not all was well.
func (st *Steps) end(isStopped bool) {
	st.mu.Lock()
	select {
	case <-st.stop:
		st.mu.Unlock()
		<-st.stopped
		return
	default:
		close(st.stop)
	}
	isFine := !isStopped
	for _, p := range st.list {
		isFine = isFine && p.state != failed && len(p.warnings) == 0
	}
	st.mu.Unlock()
	<-st.stopped
	if st.back == nil {
		return
	}
	st.draw()
	if st.page != nil && !st.keepsKeys {
		st.s.discard() // what somebody typed meanwhile answers no question
	}
	isAlone := st.s.isOnOther()
	st.s.settle(st.page == nil)
	_ = st.back()
	if isFine || st.page == nil && !isAlone {
		return
	}
	st.s.lock.Lock()
	st.s.unshown = append(st.s.unshown, st)
	st.s.lock.Unlock()
	if !isAlone {
		st.s.tell()
	}
}

// Below shows lines under the steps, such as what goes on running meanwhile. It may be called again when something changes.
func (st *Steps) Below(heading string, lines ...Line) {
	st.change(func() { st.heading, st.below = heading, lines })
}

func (st *Steps) change(how func()) {
	st.mu.Lock()
	defer st.mu.Unlock()
	how()
}

// Run does the work of the step with this name.
func (st *Steps) Run(name string, work func(*Step) error) error {
	var step *Step
	for _, s := range st.list {
		if s.name == name {
			step = s
		}
	}
	step.change(func() { step.state, step.started = running, time.Now() })
	if !st.s.isLive {
		st.s.print(name)
	}
	isBack := false
	defer func() {
		if !isBack { // a panic: the window has to be right before Go writes about it
			st.s.Close()
		}
	}()
	err := work(step)
	isBack = true
	step.change(func() {
		step.state, step.took = done, time.Since(step.started)
		if err != nil {
			step.state = failed
		}
	})
	return err
}

func (p *Step) change(how func()) {
	p.of.change(how)
}

// Detail says what the step is doing now.
func (p *Step) Detail(text string) {
	p.change(func() {
		if text != p.detail && !p.of.s.isLive {
			p.of.s.print("  " + text)
		}
		p.detail, p.part = text, -1
	})
}

// Result is what stays next to the name when the step is done.
func (p *Step) Result(text string) { p.change(func() { p.result = text }) }

// Progress draws a bar.
func (p *Step) Progress(now, total int64) {
	if total > 0 {
		p.change(func() { p.part, p.detail = min(1, float64(now)/float64(total)), "" })
	}
}

// Transfer is Progress for a download.
func (p *Step) Transfer(now, total int64) {
	p.Progress(now, total)
	p.change(func() {
		p.detail = megabytes(now)
		if total > 0 {
			p.detail += " of " + megabytes(total)
		}
		if seconds := time.Since(p.started).Seconds(); seconds > 1 {
			p.detail += fmt.Sprintf(" %s %.1f MB/s", signDash, float64(now)/1e6/seconds)
		}
	})
}

// Warn stays below the step.
func (p *Step) Warn(text string) {
	p.change(func() {
		if !p.of.s.isLive {
			fmt.Fprintln(p.of.s.errOut, text)
		}
		p.warnings = append(p.warnings, text)
	})
}

func (st *Steps) draw() {
	s := st.s
	if st.page == nil && s.frame == nil {
		_, rows := s.size()
		s.draw(visible(st.lines(s.room()), st.at(0), rows-1))
		return
	}
	room := s.pageRoom()
	var body []string
	stop := "stop"
	if st.page != nil {
		body = s.head(*st.page, room)
		stop = cmp.Or(st.page.Stop, stop)
	}
	s.draw(s.compose(append(append(body, st.lines(room)...), st.extra()...), st.at(len(body)), s.hints("Ctrl+C", stop)))
}

// at is about the line of the step at work.
func (st *Steps) at(above int) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i, p := range st.list {
		if p.state == running {
			return above + i
		}
	}
	return above
}

// names is the width of the longest name.
func (st *Steps) names() (n int) {
	for _, p := range st.list {
		n = max(n, width(p.name))
	}
	for _, l := range st.below {
		n = max(n, width(l.Text))
	}
	return n
}

func (st *Steps) lines(room int) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	var list []string
	names := st.names()
	for _, p := range st.list {
		list = append(list, p.lines(names, room)...)
	}
	return list
}

// extra is only there while the steps run.
func (st *Steps) extra() (list []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.s
	if len(st.below) > 0 {
		list = append(list, "", s.paint(muted, st.heading))
		for _, l := range st.below {
			list = append(list, s.line(l, st.names()))
		}
	}
	if st.page != nil && st.page.HasClock {
		list = append(list, "", s.paint(muted, clock(time.Since(st.started))+" so far"))
	}
	return list
}

func (st *Steps) warnings(room int) (list []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range st.list {
		for _, warning := range p.warnings {
			list = append(append(list, ""), st.s.said(yellow, warning, room)...)
		}
	}
	return list
}

const barWidth = 44

func (p *Step) lines(names, room int) []string {
	s := p.of.s
	light, name, detail, took := s.light(Off), s.paint(subtle, p.name), "", ""
	switch p.state {
	case running:
		light, name, detail = s.light(Busy), s.paint(bold+white, p.name), p.detail
		took = duration(time.Since(p.started))
	case done:
		light, name, detail, took = s.light(On), s.paint(white, p.name), p.result, duration(p.took)
	case failed:
		light, name, detail = s.light(Bad), s.paint(white, p.name), "failed"
	}
	if p.of.page != nil { // there is a clock below, where it matters
		took = ""
	}
	left := room - names - 5
	if took != "" {
		left -= len(took) + 1
	}
	row, more := light+" "+name, ""
	if detail != "" && (width(detail) <= left || left >= 16 && p.state != running) {
		row = pad(row, names+5) + s.paint(muted, cut(detail, left))
	} else if detail != "" {
		more = "  " + s.paint(muted, cut(detail, room-2))
	}
	if took != "" {
		row = between(row, s.paint(muted, took), room)
	}
	list := []string{row}
	if more != "" {
		list = append(list, more)
	}
	if p.state == running && p.part >= 0 {
		list = append(list, "  "+s.bar(p.part, max(4, min(barWidth, room-12)), green)+s.paint(white, fmt.Sprintf(" %3d%%", int(p.part*100))))
	}
	for _, warning := range p.warnings {
		for _, line := range s.said(yellow, warning, room-2) {
			list = append(list, "  "+line)
		}
	}
	return list
}
