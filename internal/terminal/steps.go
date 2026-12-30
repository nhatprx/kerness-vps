package terminal

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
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
	s       *Screen
	mu      sync.Mutex
	list    []*Step
	height  int // of what is on the screen
	frame   int
	stop    chan struct{}
	stopped chan struct{}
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

// Freeze is for the end of such a program: nothing moves any more, so its last words stay readable.
func (s *Screen) Freeze() {
	s.stepsLock.Lock()
	defer s.stepsLock.Unlock()
	if s.isFrozen = true; s.steps != nil {
		s.steps.End()
	}
}

func (s *Screen) Steps(names ...string) *Steps {
	s.stepsLock.Lock()
	defer s.stepsLock.Unlock()
	st := &Steps{s: s, stop: make(chan struct{}), stopped: make(chan struct{})}
	for _, name := range names {
		st.list = append(st.list, &Step{of: st, name: name, part: -1})
	}
	if !s.isLive || s.isFrozen {
		close(st.stopped)
		return st
	}
	s.steps = st
	s.print("")
	fmt.Fprint(s.out, "\x1b[?25l")
	interrupts := make(chan os.Signal, 1)
	if !s.leavesInterrupts {
		signal.Notify(interrupts, os.Interrupt)
	}
	go func() {
		defer close(st.stopped)
		defer signal.Stop(interrupts)
		tick := time.NewTicker(frameTime)
		defer tick.Stop()
		for {
			st.draw()
			select {
			case <-st.stop:
				st.draw()
				fmt.Fprint(s.out, "\x1b[?25h")
				return
			case <-interrupts:
				fmt.Fprint(s.out, "\x1b[?25h")
				s.Close()
				os.Exit(130)
			case <-tick.C:
			}
		}
	}()
	return st
}

// End leaves the list as it is. It may be called more than once.
func (st *Steps) End() {
	st.mu.Lock()
	select {
	case <-st.stop:
	default:
		close(st.stop)
	}
	st.mu.Unlock()
	<-st.stopped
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
	err := work(step)
	step.change(func() {
		step.state, step.took = done, time.Since(step.started)
		if err != nil {
			step.state = failed
		}
	})
	return err
}

func (p *Step) change(how func()) {
	p.of.mu.Lock()
	defer p.of.mu.Unlock()
	how()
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
			p.detail += fmt.Sprintf(" %s %.1f MB/s", p.of.s.signs.dash, float64(now)/1e6/seconds)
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
	st.mu.Lock()
	defer st.mu.Unlock()
	st.frame++
	var lines []string
	for _, p := range st.list {
		lines = append(lines, p.lines(st.s.room())...)
	}
	var b strings.Builder
	b.WriteString("\x1b[?2026h") // windows that know this show the whole drawing at once
	if st.height > 0 {
		fmt.Fprintf(&b, "\r\x1b[%dA", st.height)
	}
	for _, line := range lines {
		b.WriteString(margin + line + "\x1b[K\n")
	}
	b.WriteString("\x1b[J\x1b[?2026l")
	st.height = len(lines)
	st.s.prepare()
	fmt.Fprint(st.s.out, b.String())
}

const barWidth = 28

func (p *Step) lines(room int) []string {
	s := p.of.s
	mark, name, took := s.paint(subtle, s.signs.waiting), s.paint(muted, p.name), ""
	switch p.state {
	case running:
		mark, name = s.paint(accent, s.signs.spinner[p.of.frame%len(s.signs.spinner)]), s.paint(bold+white, p.name)
		took = duration(time.Since(p.started))
	case done:
		mark, name, took = s.paint(green, s.signs.done), s.paint(white, p.name), duration(p.took)
	case failed:
		mark, name, took = s.paint(red, s.signs.failed), s.paint(white, p.name), duration(p.took)
	}
	if p.state == done && p.result != "" {
		name += "  " + s.paint(muted, cut(p.result, room-width(p.name)-len(took)-6))
	}
	list := []string{pad(mark+" "+name, room-len(took)) + s.paint(muted, took)}
	if p.state == running && p.part >= 0 {
		full := int(p.part * barWidth)
		percent := fmt.Sprintf(" %3d%%  ", int(p.part*100))
		list = append(list, "  "+s.paint(accent, strings.Repeat(s.signs.bar, full))+s.paint(subtle, strings.Repeat(s.signs.bar, barWidth-full))+
			s.paint(white, percent)+s.paint(muted, cut(p.detail, room-barWidth-2-width(percent))))
	} else if p.state == running && p.detail != "" {
		list = append(list, "  "+s.paint(muted, cut(p.detail, room-2)))
	}
	for _, warning := range p.warnings {
		for i, line := range wrap(warning, room-4) {
			sign := " "
			if i == 0 {
				sign = s.signs.warning
			}
			list = append(list, "  "+s.paint(yellow, sign+" "+cut(line, room-4)))
		}
	}
	return list
}
