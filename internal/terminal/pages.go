package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	widestPage = 92
	redraw     = 120 * time.Millisecond
	escWait    = 50 * time.Millisecond // a slow connection brings the rest of a key later
)

var (
	// ErrBack is Esc: one question back, or the end when there is none before.
	ErrBack = errors.New("Nothing was changed")
	// ErrNoWindow is for what cannot work without a terminal window and a keyboard.
	ErrNoWindow = errors.New("This needs a terminal window and somebody who answers. Run it in a terminal")
)

// Light is the state in front of a line. Busy blinks.
type Light int

const (
	NoLight Light = iota
	On
	Off
	Busy
	Bad
)

// Line is a line above a question, such as {On, "SSH key detected", `C:\ProgramData\VPS Control\host-key`}.
type Line struct {
	Light        Light
	Text, Detail string
}

// Page is the upper part of a question or of a list of steps. Everything in it can be empty.
type Page struct {
	Title, Text string // lines of Text that begin with a space stay whole
	Top         []Line
	CanGoBack   bool   // then Esc is called back, and not cancel
	Careful     bool   // nothing that was typed or pasted before may answer it
	Stop        string // what Ctrl+C does to the steps, "stop" when empty
	HasClock    bool   // the steps show how long they take together
}

// pages is what questions, steps and full screens have on the window, and took from it.
type pages struct {
	frame      *frame
	hasOldKeys bool // typed during Busy

	reading chan keyRead // a read that is under way. Only a question that waits has one, so nobody else misses a key

	lock      sync.Mutex // for everything below, and for writing
	unshown   []*Steps   // with warnings or a failure, and nobody has seen them after their page went away
	isAlone   bool       // on the other screen, which the shell does not keep
	isHidden  bool       // the cursor
	hasPage   bool       // on the other screen, the last page is still there
	isOver    bool       // the program ends, see Freeze
	drawn     []string
	below     []string // the same on the screen of the shell, while a password is shown on the other one
	drawnSize [2]int
	taken     []func() error // give the keyboard back, the last one first
	signals   chan os.Signal
}

// frame is what stays around the pages of a full screen.
type frame struct {
	version string
	status  func() string   // at the right of the header
	list    func() []string // at the left of the page
	isRuled bool            // a line above the keys
}

const (
	listWidth   = 19
	hidesListAt = 72
	leastRows   = 13 // so that the lower line does not jump from page to page
)

func (s *Screen) canAsk() bool { return s.isLive && s.hasKeyboard }

// take changes how the keyboard works until the returned function runs, or until Close or Freeze.
func (s *Screen) take(mode func() (func() error, error), also ...os.Signal) (func() error, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.isOver {
		return func() error { return nil }, nil
	}
	back, err := mode()
	if err != nil {
		return nil, err
	}
	s.taken = append(s.taken, back)
	n := len(s.taken)
	s.watch(also)
	return func() error {
		s.lock.Lock()
		defer s.lock.Unlock()
		if len(s.taken) < n { // given back already
			return nil
		}
		s.taken = s.taken[:n-1]
		if n == 1 {
			s.unwatch()
		}
		return back()
	}, nil
}

// watch ends the program for somebody who does it from outside, unless it handles that itself, see LeaveInterrupts.
func (s *Screen) watch(which []os.Signal) {
	if s.leavesInterrupts || len(which) == 0 {
		return
	}
	if s.signals == nil {
		signals := make(chan os.Signal, 1)
		s.signals = signals
		go func() {
			if _, isEnd := <-signals; isEnd {
				s.Freeze()
				s.Close()
				s.exit(130)
			}
		}()
	}
	signal.Notify(s.signals, which...)
}

func (s *Screen) unwatch() {
	if s.signals != nil {
		signal.Stop(s.signals)
		close(s.signals)
		s.signals = nil
	}
}

// giveBack undoes everything that pages change in a window. After the end, no question is drawn again.
func (s *Screen) giveBack(isEnd bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.isOver = s.isOver || isEnd
	for i := len(s.taken) - 1; i >= 0; i-- {
		_ = s.taken[i]()
	}
	s.taken = nil
	s.unwatch()
	s.prepare()
	switch {
	case s.isAlone:
		s.otherScreen(false)
		if s.below != nil {
			s.send("\r\n")
		}
	case s.drawn != nil: // so that nobody writes into the middle of it
		s.settleNow(true)
	}
	s.showCursor()
}

func (s *Screen) send(text string) { fmt.Fprint(s.out, s.colors(text)) }

func (s *Screen) hideCursor() {
	if !s.isHidden {
		s.isHidden = true
		s.send("\x1b[?25l")
	}
}

func (s *Screen) showCursor() {
	if s.isHidden {
		s.isHidden = false
		s.send("\x1b[?25h")
	}
}

// otherScreen changes to the screen that nothing stays of, and back.
func (s *Screen) otherScreen(on bool) {
	s.isAlone, s.hasPage = on, false
	if on {
		s.send("\x1b[?1049h\x1b[H\x1b[2J")
	} else {
		s.send("\x1b[?1049l")
	}
	s.drawnSize = [2]int{}
}

// leavePage makes place for what is written without a page.
func (s *Screen) leavePage() {
	if s.isAlone && s.hasPage {
		s.send("\x1b[H\x1b[2J")
		s.hasPage, s.drawn = false, nil
		s.showCursor()
	}
}

// draw puts lines where the ones before were.
func (s *Screen) draw(lines []string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.isOver {
		return
	}
	columns, rows := s.size()
	size := [2]int{columns, rows}
	if !s.isAlone {
		rows--
	}
	now := make([]string, 0, len(lines))
	for _, line := range lines[:min(len(lines), max(1, rows))] {
		now = append(now, clip(margin+line, columns-1))
	}
	if size == s.drawnSize && slices.Equal(now, s.drawn) {
		return
	}
	s.prepare()
	s.hideCursor()
	b := "\x1b[?2026h" // windows that know this show the whole drawing at once
	switch {
	case s.isAlone && size != s.drawnSize:
		b += "\x1b[2J\x1b[H"
	case s.isAlone:
		b += "\x1b[H"
	default:
		b += s.toTop(columns)
	}
	b += strings.Join(now, "\x1b[K\r\n") + "\x1b[K\x1b[J\x1b[?2026l"
	s.send(b)
	s.drawn, s.drawnSize, s.hasPage = now, size, s.isAlone
}

// toTop goes to the first line of the last drawing. A window that got narrower has broken its long lines.
func (s *Screen) toTop(columns int) string {
	up := -1
	for _, line := range s.drawn {
		up += max(1, (width(line)+columns-1)/max(1, columns))
	}
	if up > 0 {
		return fmt.Sprintf("\r\x1b[%dA", up)
	}
	return "\r"
}

// settle ends a drawing: it stays, or it goes.
func (s *Screen) settle(stays bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.isOver || s.isAlone {
		return
	}
	s.settleNow(stays)
	s.showCursor()
}

func (s *Screen) settleNow(stays bool) {
	if s.drawn == nil {
		return
	}
	if columns, _ := s.size(); stays {
		s.send("\r\n")
	} else {
		s.send(s.toTop(columns) + "\x1b[J")
	}
	s.drawn, s.drawnSize = nil, [2]int{}
}

// pageWidth is for the whole page, and pageRoom for what is next to the list.
func (s *Screen) pageWidth() int { return min(widestPage, max(20, s.columns()-2*len(margin))) }

func (s *Screen) pageRoom() int {
	switch w := s.pageWidth(); {
	case s.frame == nil || s.frame.list == nil:
		return min(w, widest)
	case w >= hidesListAt:
		return w - listWidth - 3
	default:
		return w
	}
}

// compose puts the frame around a page. When it does not fit, the line with this number stays visible.
func (s *Screen) compose(body []string, at int, keys string) []string {
	_, rows := s.size()
	f := s.frame
	if f == nil {
		return append(append([]string{""}, visible(body, at, rows-4)...), "", keys)
	}
	w := s.pageWidth()
	name := s.paint(white+bold, "VPS CONTROL") + " " + s.paint(muted, f.version)
	status, rule := "", s.paint(subtle, times("─", w))
	if f.status != nil {
		status = f.status()
	}
	page := []string{"", between(name, status, w), rule, ""}
	end := []string{"", keys}
	if f.isRuled {
		end = []string{"", rule, keys}
	}
	room := rows - len(page) - len(end)
	if body = visible(body, at, room); f.list != nil {
		list := f.list()
		isWide := w >= hidesListAt
		least := leastRows
		if isWide {
			least = max(least, len(list))
		}
		for len(body) < min(least, room) {
			body = append(body, "")
		}
		for i := range body {
			if isWide {
				left := ""
				if i < len(list) {
					left = list[i]
				}
				body[i] = pad(left, listWidth) + s.paint(subtle, "│") + "  " + body[i]
			}
		}
	}
	return append(append(page, body...), end...)
}

// visible is the part of a list that fits, with this line in it.
func visible(list []string, at, room int) []string {
	room = max(1, room)
	if len(list) <= room {
		return slices.Clone(list)
	}
	from := max(0, min(at-room/2, len(list)-room))
	return slices.Clone(list[from : from+room])
}

func (s *Screen) light(l Light) string {
	switch l {
	case On:
		return s.paint(green, signLight)
	case Bad:
		return s.paint(red, signLight)
	case Busy:
		if time.Now().UnixMilli()/450%2 == 0 {
			return s.paint(yellow, signLight)
		}
	case NoLight:
		return " "
	}
	return s.paint(subtle, signNoLight)
}

func (s *Screen) line(l Line, names int) string {
	color := muted
	if l.Light == Busy {
		color = yellow
	}
	return s.light(l.Light) + " " + s.paint(white, pad(l.Text, names)) + "   " + s.paint(color, l.Detail)
}

// head is the beginning of a page.
func (s *Screen) head(p Page, room int) (list []string) {
	if p.Title != "" {
		list = append(list, s.paint(white+bold, p.Title))
	}
	for _, line := range lines(p.Text, room) {
		color := muted
		if strings.HasPrefix(line, " ") {
			color = white
		}
		list = append(list, s.paint(color, line))
	}
	if len(list) > 0 {
		list = append(list, "")
	}
	for _, l := range p.Top {
		list = append(list, s.line(l, 0))
	}
	if len(p.Top) > 0 {
		list = append(list, "")
	}
	return list
}

func (s *Screen) hints(keysAndWords ...string) string {
	var list []string
	for i := 0; i < len(keysAndWords); i += 2 {
		list = append(list, s.paint(white, keysAndWords[i])+" "+s.paint(muted, keysAndWords[i+1]))
	}
	return strings.Join(list, "    ")
}

func (p Page) esc() string {
	if p.CanGoBack {
		return "back"
	}
	return "cancel"
}

// Full runs work on a screen of its own, with the name and version of the program at the top. When it ends, also with a panic,
// the screen of the shell is back. Without a window it only runs work.
func (s *Screen) Full(version string, work func() error) error {
	return s.within(&frame{version: version}, work)
}

func (s *Screen) within(f *frame, work func() error) (err error) {
	if !s.canAsk() {
		return work()
	}
	before := s.frame
	s.frame = f
	if s.isOnOther() {
		defer func() { s.frame = before }()
		return work()
	}
	back, err := s.take(s.quiet, endings...) // or keys show up on the page
	if err != nil {
		s.frame = before
		return err
	}
	s.change(true)
	defer func() {
		s.endSteps()
		s.change(false)
		if e := back(); err == nil {
			err = e
		}
		s.frame = before
		s.tell()
	}()
	return work()
}

func (s *Screen) isOnOther() bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.isAlone
}

func (s *Screen) change(toOther bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.isOver || s.isAlone == toOther {
		return
	}
	s.otherScreen(toOther)
	s.drawn = nil
	if !toOther {
		s.showCursor()
	}
}

// Lend gives the window to another program, such as sudo, and takes it back after work.
func (s *Screen) Lend(work func() error) error {
	if !s.isOnOther() {
		return work()
	}
	restore, err := s.take(func() (func() error, error) {
		return func() error { _, err := s.quiet(); return err }, s.taken[0]()
	})
	if err != nil {
		return err
	}
	s.change(false)
	defer func() {
		_ = restore()
		s.change(true)
	}()
	return work()
}

// tell shows the steps with warnings or a failure whose page is gone.
func (s *Screen) tell() {
	for _, st := range s.takeUnshown() {
		s.print("")
		s.print(st.lines(s.room())...)
	}
}

func (s *Screen) takeUnshown() []*Steps {
	s.lock.Lock()
	defer s.lock.Unlock()
	list := s.unshown
	s.unshown = nil
	return list
}

type keyRead struct {
	key key
	err error
}

// key is a name such as "enter" for a special key, or text that was typed or pasted.
type key struct{ name, text string }

// ask runs a question, and takes it off the window at its end.
func (s *Screen) ask(p Page, question func() error) error {
	if p.Careful || s.hasOldKeys {
		s.forget()
	}
	s.hasOldKeys = false
	back, err := s.take(s.raw, endings...)
	if err != nil {
		return err
	}
	s.setPaste(true)
	defer func() {
		s.setPaste(false)
		s.settle(false)
		_ = back()
	}()
	return question()
}

// setPaste lets the window mark what is pasted, so that an Enter in it does not answer the question.
func (s *Screen) setPaste(on bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.isOver {
		return
	}
	if on {
		s.taken = append(s.taken, func() error { s.send("\x1b[?2004l"); return nil })
		s.send("\x1b[?2004h")
	} else if n := len(s.taken); n > 0 {
		_ = s.taken[n-1]()
		s.taken = s.taken[:n-1]
	}
}

// next draws again and again until somebody presses a key.
func (s *Screen) next(page func() []string) (key, error) {
	hasEnded := false
	for {
		isBehind := false
		if s.reading == nil {
			isBehind = s.in.Buffered() > 0
			reading := make(chan keyRead, 1)
			s.reading = reading
			go func() {
				k, err := s.readKey()
				reading <- keyRead{k, err}
			}()
		}
		if !isBehind { // a long paste is drawn once
			s.draw(page())
		}
		var got keyRead
		select {
		case <-time.After(redraw):
			continue
		case got = <-s.reading:
			s.reading = nil
		}
		s.stayIfFrozen()
		switch {
		case errors.Is(got.err, io.EOF) && !hasEnded: // Windows says it once for Ctrl+Z
			hasEnded = true
		case got.err != nil:
			return key{}, errors.Join(ErrNoWindow, got.err)
		case got.key.name == "stop":
			return key{}, ErrStopped
		case got.key != key{}:
			return got.key, nil
		}
	}
}

// stayIfFrozen never returns when the program ends: another part of it puts things back, and nothing may go on meanwhile.
func (s *Screen) stayIfFrozen() {
	s.lock.Lock()
	isOver := s.isOver
	s.lock.Unlock()
	if isOver {
		select {}
	}
}

var keyNames = map[rune]string{'\r': "enter", '\n': "enter", '\t': "tab", '\b': "delete", 127: "delete", 3: "stop"}

func (s *Screen) readKey() (key, error) {
	r, _, err := s.in.ReadRune()
	if err != nil {
		return key{}, err
	}
	if name := keyNames[r]; name != "" {
		return key{name: name}, nil
	}
	if r != 27 {
		return key{text: printable(string(r))}, nil
	}
	if !s.hasMore() {
		return key{name: "esc"}, nil
	}
	if next, err := s.in.Peek(1); err != nil || next[0] != '[' && next[0] != 'O' {
		return key{name: "esc"}, nil
	}
	_, _ = s.in.Discard(1)
	code := ""
	for s.hasMore() {
		r, _, err := s.in.ReadRune()
		if err != nil {
			return key{}, err
		}
		if code += string(r); r >= '@' && r <= '~' {
			break
		}
	}
	switch {
	case code == "200~":
		return s.readPaste()
	case strings.HasSuffix(code, "A"):
		return key{name: "up"}, nil
	case strings.HasSuffix(code, "B"):
		return key{name: "down"}, nil
	case strings.HasSuffix(code, "C"):
		return key{name: "right"}, nil
	case strings.HasSuffix(code, "D"):
		return key{name: "left"}, nil
	}
	return key{}, nil
}

func (s *Screen) hasMore() bool { return s.in.Buffered() > 0 || s.comesMore(escWait) }

func (s *Screen) readPaste() (key, error) {
	const end = "\x1b[201~"
	var b strings.Builder
	for !strings.HasSuffix(b.String(), end) {
		r, _, err := s.in.ReadRune()
		if err != nil {
			return key{}, err
		}
		b.WriteRune(r)
	}
	return key{text: printable(strings.Trim(strings.TrimSuffix(b.String(), end), "\r\n"))}, nil
}
