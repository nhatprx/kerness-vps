package terminal

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"testing"
	"time"
)

// window is a Screen of 60 columns with somebody who types.
func window(typed string, isLive bool) (*Screen, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	nothing := func() {}
	return &Screen{out: &out, errOut: &errOut, in: bufio.NewReader(strings.NewReader(typed)), isLive: isLive,
		size: func() (int, int) { return 60, 30 }, comesMore: func(time.Duration) bool { return false }, prepare: nothing, restore: nothing, hasKeyboard: true, discard: nothing, ownsWindow: func() bool { return false },
		raw: noMode, quiet: noMode}, &out, &errOut
}

func noMode() (func() error, error) { return func() error { return nil }, nil }

func plain(s string) string { return control.ReplaceAllString(s, "") }

func TestNewPassword(t *testing.T) {
	for _, tc := range []struct {
		name, typed, empty, want string
		fails                    bool
	}{
		{name: "twice the same", typed: "long enough\rlong enough\r", want: "long enough"},
		{name: "too short, then different, then right", typed: "short\rlong enough\rlong enouhg\rmật khẩu dài\rmật khẩu dài\r", want: "mật khẩu dài"},
		{name: "corrected", typed: "long enougj\x7fh\rx\blong enough\r", want: "long enough"},
		{name: "arrows do nothing", typed: "long\x1b[D enough\x1bOA\rlong enough\r", want: "long enough"},
		{name: "pasted with line ends of Windows", typed: "long enough\r\nlong enough\r\n", want: "long enough"},
		{name: "too long", typed: strings.Repeat("x", 41) + "\rlong enough\rlong enough\r", want: "long enough"},
		{name: "kept", typed: "\r", empty: "Enter keeps it."},
		{name: "Ctrl+C", typed: "long\x03", fails: true},
		{name: "nobody there", typed: "long", fails: true},
	} {
		s, out, _ := window(tc.typed, true)
		got, err := s.NewPassword(10, 40, tc.empty)
		if got != tc.want || (err != nil) != tc.fails {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
		if strings.Contains(out.String(), "long") && !strings.Contains(out.String(), "too long") {
			t.Errorf("%s: the password is on the screen", tc.name)
		}
	}
}

func TestChoose(t *testing.T) {
	options := []Option{{"C:", "SSD"}, {"D:", "HDD"}, {"E:", "HDD"}}
	for typed, want := range map[string]int{
		"\r": 0, "\x1b[B\r": 1, "\x1bOB\x1b[B\x1b[B\r": 2, "\x1b[A\r": 0, "3\r": 2, "9\r": 0, "BA\r": 0, "2\x1b[A\r": 0,
	} {
		s, _, _ := window(typed, true)
		if got, err := s.Choose(options); got != want || err != nil {
			t.Errorf("%q: %d, %v; want %d", typed, got, err, want)
		}
	}
	for _, typed := range []string{"\x03", ""} {
		s, _, _ := window(typed, true)
		if _, err := s.Choose(options); err == nil {
			t.Errorf("%q: no error", typed)
		}
	}
}

func TestNothingIsWiderThanTheWindow(t *testing.T) {
	long := strings.Repeat("a few words ", 20)
	s, out, _ := window("", true)
	s.Card("VPS Control", "1.0", Row{"Name", long}, Row{Text: strings.Repeat("x", 200)})
	s.Success("Ready", Row{"Somewhere", long})
	s.Say("Heading", long)
	s.Fail("Stopped", errors.New(long))
	st := &Steps{s: s, list: []*Step{}}
	p := &Step{of: st, name: "Download", state: running, part: 0.5, detail: long, warnings: []string{long}}
	st.list = append(st.list, p)
	for range 2 {
		st.draw()
	}
	p.state, p.result = done, long
	st.draw()
	shown := strings.ReplaceAll(out.String(), "\x1b[J", "\n") // draws the next one over it
	for line := range strings.Lines(shown) {
		if n := width(strings.TrimRight(line, "\r\n")); n > 60 {
			t.Errorf("%d columns: %q", n, plain(line))
		}
	}
}

func TestCommandsStayWhole(t *testing.T) {
	command := `  & "C:\ProgramData\VPS Control\a rather long name of a program.exe" -remove -name vps`
	s, out, _ := window("", true)
	s.Fail("Stopped", errors.New("Do this in PowerShell:\n"+command))
	if !strings.Contains(plain(out.String()), command+"\n") {
		t.Errorf("%s", plain(out.String()))
	}
}

func TestStepsWithoutAWindow(t *testing.T) {
	s, out, errOut := window("", false)
	steps := s.Steps("One", "Two")
	defer steps.End()
	if err := steps.Run("One", func(p *Step) error {
		p.Detail("at work")
		p.Detail("at work")
		p.Transfer(1, 2)
		p.Warn("careful")
		return nil
	}); err != nil {
		t.Error(err)
	}
	broken := errors.New("broken")
	if err := steps.Run("Two", func(*Step) error { return broken }); err != broken {
		t.Error(err)
	}
	s.Fail("Stopped", broken)
	if got, want := out.String(), "  One\n    at work\n  Two\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := errOut.String(), "careful\nbroken\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// vps-setup starts VPS Connect again at Ctrl+C. The steps must not end the program before that.
func TestStepsLeaveCtrlC(t *testing.T) {
	s, out, _ := window("", true)
	s.LeaveInterrupts()
	steps := s.Steps("One")
	if runtime.GOOS != "windows" { // there nobody can send it to one program alone
		interrupts := make(chan os.Signal, 1)
		signal.Notify(interrupts, os.Interrupt)
		defer signal.Stop(interrupts)
		me, err := os.FindProcess(os.Getpid())
		if err == nil {
			err = me.Signal(os.Interrupt)
		}
		if err != nil {
			t.Fatal(err)
		}
		<-interrupts
		time.Sleep(3 * frameTime) // the steps would end this program now
	}
	s.Freeze()
	if !strings.HasSuffix(out.String(), "\x1b[?25h") {
		t.Error("the cursor stays hidden")
	}
	before := out.Len()
	_ = steps.Run("One", func(p *Step) error { p.Detail("more"); return nil })
	steps.End()
	s.Steps("Two").End()
	time.Sleep(3 * frameTime)
	if out.Len() != before {
		t.Errorf("wrote %q over the last words", out.String()[before:])
	}
}

func TestStepsInAWindow(t *testing.T) {
	s, out, _ := window("", true)
	steps := s.Steps("One", "Two")
	_ = steps.Run("One", func(p *Step) error { p.Transfer(5e6, 10e6); p.Result("fine"); return nil })
	_ = steps.Run("Two", func(p *Step) error { return errors.New("no") })
	steps.End()
	steps.End()
	frames := strings.Split(out.String(), "\x1b[?2026h")
	last := plain(frames[len(frames)-1])
	if !strings.Contains(last, "● One   fine") || !strings.Contains(last, "● Two   failed") {
		t.Errorf("%s", last)
	}
	if !strings.HasSuffix(out.String(), "\x1b[?25h") {
		t.Error("the cursor stays hidden")
	}
}
