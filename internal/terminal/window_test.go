package terminal

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is a terminal: it understands what the programs send, and remembers what has left the window at its top.
type fake struct {
	mu             sync.Mutex
	columns, rows  int
	shell, other   [][]rune // the two screens
	x, y           int
	back           [2]int
	isOther        bool
	isHidden       bool
	pastes         bool
	mode           string // of the keyboard
	past           []string
	everything     strings.Builder
	brokeLine      bool
	keys           chan string
	typed          string
	ended          chan int
	hasUnknownCode string
}

// open is a Screen in such a terminal, below a line of the shell.
func open(t *testing.T, columns, rows int) (*Screen, *fake) {
	t.Helper()
	f := &fake{columns: columns, rows: rows, shell: blank(columns, rows), other: blank(columns, rows), mode: "shell", keys: make(chan string, 100), ended: make(chan int, 1)}
	_, _ = f.Write([]byte("$ vps\r\n"))
	mode := func(name string) func() (func() error, error) {
		return func() (func() error, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			before := f.mode
			f.mode = name
			return func() error { f.mu.Lock(); defer f.mu.Unlock(); f.mode = before; return nil }, nil
		}
	}
	s := &Screen{out: f, errOut: f, in: bufio.NewReader(f), isLive: true, hasKeyboard: true, prepare: func() {}, restore: func() {}, discard: func() {},
		ownsWindow: func() bool { return false }, comesMore: func(time.Duration) bool { return false }, raw: mode("raw"), quiet: mode("quiet"),
		size: func() (int, int) { f.mu.Lock(); defer f.mu.Unlock(); return f.columns, f.rows },
		exit: func(code int) { f.ended <- code; select {} }}
	t.Cleanup(func() {
		if f.hasUnknownCode != "" {
			t.Errorf("a code that not every terminal knows: %q", f.hasUnknownCode)
		}
	})
	return s, f
}

func blank(columns, rows int) [][]rune {
	list := make([][]rune, rows)
	for i := range list {
		list[i] = []rune(strings.Repeat(" ", columns))
	}
	return list
}

func (f *fake) Read(p []byte) (int, error) {
	if f.typed == "" {
		var isOpen bool
		if f.typed, isOpen = <-f.keys; !isOpen {
			return 0, io.EOF
		}
	}
	n := copy(p, f.typed)
	f.typed = f.typed[n:]
	return n, nil
}

func (f *fake) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.everything.Write(p)
	for s := string(p); s != ""; {
		if at := control.FindStringIndex(s); at != nil && at[0] == 0 {
			f.code(s[2:at[1]-1], s[at[1]-1])
			s = s[at[1]:]
			continue
		}
		r := []rune(s)[0]
		s = s[len(string(r)):]
		switch r {
		case '\r':
			f.x = 0
		case '\n':
			if f.mode != "raw" {
				f.x = 0
			}
			f.down()
		case '\x1b':
			f.hasUnknownCode = s
		default:
			if f.x >= f.columns {
				f.brokeLine, f.x = true, 0
				f.down()
			}
			f.now()[f.y][f.x] = r
			f.x += columnsOf(r)
		}
	}
	return len(p), nil
}

func (f *fake) now() [][]rune {
	if f.isOther {
		return f.other
	}
	return f.shell
}

func (f *fake) down() {
	if f.y++; f.y < f.rows {
		return
	}
	f.y--
	screen := f.now()
	if !f.isOther {
		f.past = append(f.past, string(screen[0]))
	}
	copy(screen, screen[1:])
	screen[f.rows-1] = []rune(strings.Repeat(" ", f.columns))
}

func (f *fake) code(numbers string, name byte) {
	screen, n := f.now(), 0
	n, _ = strconv.Atoi(numbers)
	clear := func(line, from int) {
		for x := from; x < f.columns; x++ {
			screen[line][x] = ' '
		}
	}
	switch {
	case name == 'm' || numbers == "?2026":
	case name == 'K':
		clear(f.y, f.x)
	case name == 'J' && numbers == "2":
		for y := range f.rows {
			clear(y, 0)
		}
	case name == 'J':
		clear(f.y, f.x)
		for y := f.y + 1; y < f.rows; y++ {
			clear(y, 0)
		}
	case name == 'H' && numbers == "":
		f.x, f.y = 0, 0
	case name == 'A':
		f.y = max(0, f.y-n)
	case numbers == "?25":
		f.isHidden = name == 'l'
	case numbers == "?2004":
		f.pastes = name == 'h'
	case numbers == "?1049" && name == 'h' && !f.isOther:
		f.back, f.isOther = [2]int{f.x, f.y}, true
	case numbers == "?1049" && name == 'l' && f.isOther:
		f.x, f.y, f.isOther = f.back[0], f.back[1], false
	default:
		f.hasUnknownCode = numbers + string(name)
	}
}

func text(screen [][]rune) string {
	var lines []string
	for _, line := range screen {
		lines = append(lines, strings.TrimRight(string(line), " "))
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func (f *fake) shown() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return text(f.now())
}

func (f *fake) resize(columns, rows int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change := func(old [][]rune) [][]rune {
		fresh := blank(columns, rows)
		for y := range min(rows, f.rows) {
			copy(fresh[y], old[y])
		}
		return fresh
	}
	f.shell, f.other = change(f.shell), change(f.other)
	f.columns, f.rows = columns, rows
	f.x, f.y = min(f.x, columns-1), min(f.y, rows-1)
}

// see waits for a text.
func (f *fake) see(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(f.shown(), want) {
			return
		}
	}
	t.Fatalf("no %q in\n%s", want, f.shown())
}

// types waits for each text and then presses keys: text, keys, text, keys.
func (f *fake) types(t *testing.T, textsAndKeys ...string) {
	t.Helper()
	for i := 0; i < len(textsAndKeys); i += 2 {
		f.see(t, textsAndKeys[i])
		f.keys <- textsAndKeys[i+1]
	}
}

// isAsBefore checks that the shell has everything back.
func (f *fake) isAsBefore(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.isOther || f.isHidden || f.pastes || f.mode != "shell" {
		t.Errorf("not given back: other screen %v, no cursor %v, paste %v, keyboard %s", f.isOther, f.isHidden, f.pastes, f.mode)
	}
	if !strings.HasPrefix(text(f.shell), "$ vps") && len(f.past) == 0 {
		t.Errorf("the lines of the shell are gone:\n%s", text(f.shell))
	}
	if f.x != 0 {
		t.Errorf("the shell would go on in column %d", f.x)
	}
	if f.brokeLine {
		t.Error("a line was too long for the window")
	}
}

// during runs a question in the background and returns how it ends.
func during[T any](question func() (T, error)) func(t *testing.T) (T, error) {
	type answer struct {
		value T
		err   error
	}
	c := make(chan answer, 1)
	go func() { v, err := question(); c <- answer{v, err} }()
	return func(t *testing.T) (T, error) {
		t.Helper()
		select {
		case a := <-c:
			return a.value, a.err
		case <-time.After(5 * time.Second):
			t.Fatal("no end")
			panic("")
		}
	}
}
