// Package terminal is how the programs for the owner's computers look in a terminal window. Without a window, such as
// when one program runs another, it writes plain lines: progress to stdout, and warnings and errors to stderr.
//
// Say, Card, Steps, Ask, Choose, Success and Fail write one below the other. Pages do not stay: Pick, Fill, AskNewPassword and
// Confirm ask on one, Busy and Work show what goes on, and Done is the result. They work in the window of the shell, and inside
// Full, Setup and Home on a screen of its own. Esc is ErrBack and Ctrl+C is ErrStopped. Without a window, a question is
// answered line by line, and Home is ErrNoWindow.
package terminal

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

const (
	margin      = "  "
	widest      = 74
	usualWidth  = 80
	usualHeight = 24
)

var ErrStopped = errors.New("Stopped")

type Screen struct {
	out, errOut  io.Writer
	in           *bufio.Reader
	isLive       bool // a window that understands colors
	hasFewColors bool
	hasKeyboard  bool                         // and not a file or another program that writes the answers
	size         func() (int, int)            // columns and rows
	prepare      func()                       // before each drawing
	restore      func()                       // when the program ends
	raw          func() (func() error, error) // until the returned function runs, keys arrive one by one and unseen
	quiet        func() (func() error, error) // the same for keys that nobody reads, but Ctrl+C still ends the program
	comesMore    func(time.Duration) bool     // of a key that sends several characters
	discard      func()                       // throws away what was typed and not read yet
	ownsWindow   func() bool                  // it closes together with the program
	exit         func(int)
	prompt       *term.Terminal // see Prompt
	history      term.History

	leavesInterrupts bool
	stepsLock        sync.Mutex
	steps            *Steps // the last list
	isFrozen         bool

	pages
}

// Open takes over the window that the program runs in. Close gives it back.
func Open(title string) *Screen {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	s := &Screen{out: os.Stdout, errOut: os.Stderr, in: bufio.NewReader(os.Stdin), prepare: func() {}, restore: func() {}, exit: os.Exit,
		hasKeyboard: term.IsTerminal(in), discard: func() { discard(in) }, ownsWindow: ownsWindow}
	s.size = func() (int, int) {
		if columns, rows, err := term.GetSize(out); err == nil && columns > 0 && rows > 0 {
			return columns, rows
		}
		return usualWidth, usualHeight
	}
	withKeyboard := func(mode func() (func() error, error)) func() (func() error, error) {
		if s.hasKeyboard {
			return mode
		}
		return func() (func() error, error) { return func() error { return nil }, nil }
	}
	s.raw = withKeyboard(func() (func() error, error) {
		before, err := term.MakeRaw(in)
		return func() error { return term.Restore(in, before) }, err
	})
	s.quiet = withKeyboard(func() (func() error, error) { return quiet(in) })
	s.comesMore = func(wait time.Duration) bool { return s.hasKeyboard && comesMore(in, wait) }
	if s.isLive = term.IsTerminal(out) && s.setUp(); s.isLive {
		fmt.Fprintf(s.out, "\x1b]0;%s\x07", title)
	}
	return s
}

// Close gives the window back: the screen of the shell, the cursor and the keyboard. It may be called at any time and more
// than once. After a panic, only "defer screen.Close()" and the end of Full, Setup and Home do that.
func (s *Screen) Close() {
	s.endSteps()
	s.giveBack(false)
	s.restore()
}

func (s *Screen) columns() int {
	columns, _ := s.size()
	return columns
}

func (s *Screen) paint(color, text string) string {
	if !s.isLive || text == "" {
		return text
	}
	return color + clean(text) + reset
}

func (s *Screen) colors(text string) string {
	if s.hasFewColors {
		return fewer.Replace(text)
	}
	return text
}

// raise puts a color behind a row.
func (s *Screen) raise(row string, to int) string {
	return raised + strings.ReplaceAll(pad(clip(row, to), to), reset, reset+raised) + reset
}

// room is for text between the margins.
func (s *Screen) room() int { return max(30, min(widest, s.columns()-2*len(margin))) }

func (s *Screen) print(lines ...string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.prepare()
	s.leavePage()
	for _, line := range lines {
		if line != "" {
			line = margin + line
		}
		fmt.Fprintln(s.out, s.colors(line))
	}
}

// Say writes a paragraph.
func (s *Screen) Say(heading, text string) {
	s.print("")
	if heading != "" {
		s.print(s.paint(bold+white, heading))
	}
	for _, line := range wrap(text, s.room()) {
		if strings.HasPrefix(line, " ") {
			s.print(s.paint(white, line))
			continue
		}
		s.print(s.paint(muted, line))
	}
}

// Row is a line of a card. Without a name, the text gets the whole width.
type Row struct{ Name, Text string }

// Card is a box with the name of the program on it.
func (s *Screen) Card(title, detail string, rows ...Row) {
	s.card(s.paint(white+bold, title)+" "+s.paint(muted, detail), rows)
}

// Success is the end, with what matters now.
func (s *Screen) Success(title string, rows ...Row) {
	if !s.isLive {
		s.card(title, rows)
		return
	}
	s.print("")
	s.print(s.result(title, rows, s.room())...)
	s.print("")
}

// result is a title with a green light, and rows below it.
func (s *Screen) result(title string, rows []Row, room int) []string {
	list := []string{s.paint(green, signLight) + " " + s.paint(white+bold, title)}
	if len(rows) > 0 {
		list = append(list, "")
	}
	names := 0
	for _, r := range rows {
		names = max(names, width(r.Name))
	}
	for _, r := range rows {
		indent, color := 2, muted // a row without a name is a sentence
		if r.Name != "" {
			indent, color = names+5, white
		}
		for i, line := range lines(r.Text, room-indent) {
			name := ""
			if i == 0 && r.Name != "" {
				name = "  " + s.paint(muted, r.Name)
			}
			list = append(list, pad(name, indent)+s.paint(color, line))
		}
	}
	return list
}

func (s *Screen) card(title string, rows []Row) {
	title = strings.TrimSpace(title)
	names := 0
	for _, r := range rows {
		names = max(names, width(r.Name))
	}
	if !s.isLive {
		s.print(title)
		for _, r := range rows {
			s.print(strings.TrimSpace(pad(r.Name, names) + "  " + r.Text))
		}
		return
	}
	inner := s.room() - 4
	edge := func(text string) string { return s.paint(subtle, text) }
	s.print("", edge("┌─ ")+title+edge(" "+strings.Repeat("─", max(1, inner-width(title)-1))+"┐"))
	line := func(text string) { s.print(edge("│") + " " + pad(text, inner) + " " + edge("│")) }
	for _, r := range rows {
		indent, of := 0, muted
		if r.Name != "" {
			indent, of = names+3, white
		}
		for i, part := range wrap(r.Text, inner-indent) {
			name := ""
			if i == 0 {
				name = r.Name
			}
			line(pad(s.paint(muted, name), indent) + s.paint(of, cut(part, inner-indent)))
		}
	}
	s.print(edge("└" + strings.Repeat("─", inner+2) + "┘"))
}

// Fail says why the program ends. The title is not shown: the red light says the same.
func (s *Screen) Fail(_ string, err error) {
	if !s.isLive {
		fmt.Fprintln(s.errOut, err)
		return
	}
	s.print("")
	s.print(s.problem(red, err.Error(), s.room())...)
	s.print("")
}

// problem is a text with a light in front. What is to be copied stays whole.
func (s *Screen) problem(light, text string, room int) []string {
	list := wrap(text, room-2)
	for i, line := range list {
		sign := "  "
		if i == 0 {
			sign = s.paint(light, signLight) + " "
		}
		list[i] = sign + s.paint(white, line)
	}
	return list
}

// Wait goes on after Enter.
func (s *Screen) Wait(message string) {
	s.print("")
	fmt.Fprint(s.out, s.colors(margin+s.paint(muted, message)+" "))
	_, _ = s.in.ReadString('\n')
}

// Ask returns one line. It is an error when there is nobody to answer.
func (s *Screen) Ask(label string) (string, error) {
	s.print("")
	s.label(label)
	answer, err := s.in.ReadString('\n')
	return strings.TrimSpace(answer), err
}

func (s *Screen) label(text string) {
	s.prepare()
	fmt.Fprint(s.out, s.colors(margin+s.paint(green, signMarker)+" "+s.paint(white, text)+"  "))
}

// NewPassword asks twice. most is in bytes. When empty is set, it says what Enter alone does, and the answer is "".
func (s *Screen) NewPassword(least, most int, empty string) (string, error) {
	s.print(s.paint(muted, strings.TrimSpace(fmt.Sprintf("At least %d characters. %s", least, empty))), "")
	for {
		first, err := s.hidden("Password")
		if err != nil || first == "" && empty != "" {
			return "", err
		}
		if n := utf8.RuneCountInString(first); n < least {
			s.Warn(fmt.Sprintf("That has %d characters. It needs at least %d", n, least))
			continue
		}
		if len(first) > most {
			s.Warn(fmt.Sprintf("That is too long. At most %d characters are possible", most))
			continue
		}
		second, err := s.hidden("Once more")
		if err != nil {
			return "", err
		}
		if first == second {
			return first, nil
		}
		s.Warn("The two are not the same. Please type both again")
	}
}

// Warn says what was wrong with an answer.
func (s *Screen) Warn(text string) {
	s.print(s.paint(yellow, signLight+" "+text))
}

// hidden shows a dot for each character.
func (s *Screen) hidden(label string) (string, error) {
	s.label(pad(label, len("Once more")))
	restore, err := s.take(s.raw)
	if err != nil {
		return "", err
	}
	text, err := s.keys()
	fmt.Fprint(s.out, "\r\n")
	return text, errors.Join(err, restore())
}

func (s *Screen) keys() (string, error) {
	var text []rune
	for {
		r, _, err := s.in.ReadRune()
		if err != nil {
			return "", err
		}
		switch {
		case r == '\r' || r == '\n':
			if r == '\r' && s.in.Buffered() > 0 { // pasted, or not from a keyboard
				if next, _ := s.in.Peek(1); next[0] == '\n' {
					_, _ = s.in.Discard(1)
				}
			}
			return string(text), nil
		case r == 3: // Ctrl+C
			return "", ErrStopped
		case r == '\b' || r == 127:
			if len(text) > 0 {
				text = text[:len(text)-1]
				if s.isLive {
					fmt.Fprint(s.out, "\b \b")
				}
			}
		case r == 27:
			s.specialKey()
		case r >= ' ' && r != utf8.RuneError:
			text = append(text, r)
			fmt.Fprint(s.out, s.colors(s.paint(muted, signDot)))
		}
	}
}

// specialKey reads the rest of a key that sends several characters, and returns the last one: A is up, B is down.
func (s *Screen) specialKey() rune {
	for s.in.Buffered() > 0 {
		r, _, err := s.in.ReadRune()
		if err != nil || r != '[' && r != 'O' && r >= '@' {
			return r
		}
	}
	return 0
}

// Option is one line to choose from.
type Option struct{ Name, Detail string }

// Choose returns the index of the option that was picked with the arrows or its number. The first one is suggested.
func (s *Screen) Choose(options []Option) (int, error) {
	names := 0
	for _, o := range options {
		names = max(names, width(o.Name))
	}
	s.print("")
	restore, err := s.take(s.raw)
	if err != nil {
		return 0, err
	}
	chosen, done, isDrawn := 0, false, false
	for err == nil && !done {
		s.drawOptions(options, names, chosen, isDrawn)
		isDrawn = true
		var r rune
		if r, _, err = s.in.ReadRune(); err != nil {
			break
		}
		if r == 27 {
			r = s.specialKey()
		} else if r == 'A' || r == 'B' { // typed, not an arrow
			continue
		}
		switch {
		case r == '\r' || r == '\n':
			done = true
		case r == 3:
			err = ErrStopped
		case r == 'A' && chosen > 0:
			chosen--
		case r == 'B' && chosen < len(options)-1:
			chosen++
		case r > '0' && int(r-'1') < len(options):
			chosen = int(r - '1')
		}
	}
	return chosen, errors.Join(err, restore())
}

func (s *Screen) drawOptions(options []Option, names, chosen int, again bool) {
	var b strings.Builder
	if again {
		if !s.isLive {
			return
		}
		fmt.Fprintf(&b, "\r\x1b[%dA", len(options))
	}
	for i, o := range options {
		sign, nameColor, detailColor := " ", muted, muted
		if i == chosen {
			sign, nameColor, detailColor = signMarker, bold+white, white
		}
		line := s.paint(green, sign) + " " + s.paint(nameColor, pad(o.Name, names)) + "   " + s.paint(detailColor, cut(o.Detail, s.room()-names-5))
		if i == chosen && s.isLive {
			line = s.raise(line, s.room())
		}
		if s.isLive {
			line += "\x1b[K"
		}
		b.WriteString(margin + line + "\r\n")
	}
	s.prepare()
	fmt.Fprint(s.out, s.colors(b.String()))
}
