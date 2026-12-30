package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	upKey, downKey, escKey = "\x1b[A", "\x1b[B", "\x1b"
	password               = "geheim über alles"
)

var drives = []Choice{{Name: "V:", Detail: "SSD", Tag: "most room"}, {Name: "C:", Detail: "HDD", No: "C: is full."}, {Name: "P:", Light: Off}}

func TestPick(t *testing.T) {
	for _, tc := range []struct {
		name  string
		types []string
		at    int
		want  int
		err   error
	}{
		{name: "the first", types: []string{"most room", "\r"}},
		{name: "begins where it was", types: []string{"▌ ○ P:", "\r"}, at: 2, want: 2},
		{name: "arrows go round", types: []string{"most room", upKey, "▌ ○ P:", "\r"}, want: 2},
		{name: "arrows of another mode", types: []string{"most room", "\x1bOB\x1bOB", "▌ ○ P:", "\r"}, want: 2},
		{name: "a number", types: []string{"most room", "3\r"}, want: 2},
		{name: "a row that cannot be taken", types: []string{"most room", downKey + "\r", "● C: is full.", upKey, "▌   V:", "\r"}},
		{name: "a pasted line answers nothing", types: []string{"most room", "\x1b[200~yes\r\n\x1b[201~" + upKey + "\r"}, want: 2},
		{name: "Esc", types: []string{"most room", escKey}, err: ErrBack},
		{name: "Ctrl+C", types: []string{"most room", "\x03"}, err: ErrStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := open(t, 80, 24)
			end := during(func() (int, error) {
				return s.Pick(Page{Title: "Where?", Text: "An SSD is faster.", Top: []Line{{On, "SSH key detected", "on this computer"}}}, drives, tc.at)
			})
			f.see(t, "● SSH key detected   on this computer")
			f.types(t, tc.types...)
			if got, err := end(t); !errors.Is(err, tc.err) || err == nil && got != tc.want {
				t.Errorf("%d, %v", got, err)
			}
			f.isAsBefore(t)
			if got := f.shown(); got != "$ vps" {
				t.Errorf("something stays:\n%s", got)
			}
		})
	}
}

func atLeast(n int) func([]string, int) string {
	return func(v []string, at int) string {
		if utf8.RuneCountInString(v[at]) < n {
			return "Too short."
		}
		return ""
	}
}

func TestFill(t *testing.T) {
	name := []Field{{Name: "Name", Start: "vps", Hint: "a hint", Note: func(v []string) string { return fmt.Sprintf("%d letters", len(v[0])) }}}
	for _, tc := range []struct {
		name  string
		types []string
		want  string
		err   error
	}{
		{name: "what is there", types: []string{"3 letters", "\r"}, want: "vps"},
		{name: "an error keeps the text", types: []string{"3 letters", "\x7f\r", "● Too short.", "1\r"}, want: "vp1"},
		{name: "a hint", types: []string{"3 letters", "\x7f\x7f\x7f", "a hint", "abc\r"}, want: "abc"},
		{name: "Unicode", types: []string{"3 letters", "\x7f\b\bmật 漢字 é\x7fe\r"}, want: "mật 漢字 e"},
		{name: "a paste", types: []string{"3 letters", "\x1b[200~ and\tmore\r\n\x1b[201~", "vps andmore", "\r"}, want: "vps andmore"},
		{name: "other keys do nothing", types: []string{"3 letters", "\x1b[3~\x1b[H\x1bOP\x1b[1;5D\t\x01\r"}, want: "vps"},
		{name: "long", types: []string{"3 letters", strings.Repeat("x", 300) + "end", "xxend", "\r"}, want: "vps" + strings.Repeat("x", 300) + "end"},
		{name: "Esc", types: []string{"3 letters", escKey}, err: ErrBack},
		{name: "Ctrl+C", types: []string{"3 letters", "\x03"}, err: ErrStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := open(t, 80, 24)
			end := during(func() ([]string, error) { return s.Fill(Page{Title: "Name?"}, name, atLeast(3)) })
			f.types(t, tc.types...)
			if got, err := end(t); !errors.Is(err, tc.err) || err == nil && got[0] != tc.want {
				t.Errorf("%q, %v", got, err)
			}
			f.isAsBefore(t)
		})
	}
}

// Somebody can close the connection, or press Ctrl+Z on Windows, which looks like the end once.
func TestNobodyThere(t *testing.T) {
	s, f := open(t, 80, 24)
	close(f.keys)
	if _, err := s.Pick(Page{}, drives, 0); !errors.Is(err, ErrNoWindow) {
		t.Error(err)
	}
	f.isAsBefore(t)
}

func TestCarefulQuestion(t *testing.T) {
	s, f := open(t, 80, 24)
	f.keys <- "delete\r"
	end := during(func() ([]string, error) {
		return s.Fill(Page{Title: "Remove", Careful: true}, []Field{{Name: "Type delete"}}, nil)
	})
	f.see(t, "too fast")
	time.Sleep(tooFast)
	f.keys <- "delete\r"
	if got, err := end(t); err != nil || got[0] != "delete" {
		t.Errorf("%q, %v", got, err)
	}
}

func TestAskNewPassword(t *testing.T) {
	s, f := open(t, 80, 24)
	end := during(func() (string, error) { return s.AskNewPassword(Page{Title: "Choose"}, 10, 72) })
	f.types(t, "At least 10 characters", "short", "5 more characters", "\r", "● It needs at least 10", "er one", "enough", "\r",
		"▌ Once more", "other\r", "● The two are not the same.", "\x7f\x7f\x7f\x7f\x7fshorter one\r")
	if got, err := end(t); got != "shorter one" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
	f.isAsBefore(t)
}

// Nobody may find a password by scrolling up, whatever happens while it is shown.
func TestPasswordLeavesNoTrace(t *testing.T) {
	secret := []Field{{Name: "Password", IsSecret: true}}
	for _, isFull := range []bool{false, true} {
		for end, want := range map[string]error{"\r": nil, escKey: ErrBack, "\x03": ErrStopped, "freeze": nil, "\t\r": nil} {
			t.Run(fmt.Sprintf("%v %q", isFull, end), func(t *testing.T) {
				s, f := open(t, 80, 14)
				s.LeaveInterrupts()
				print(s, 14) // the window is full already
				ask := func() ([]string, error) {
					v, err := s.Fill(Page{Title: "Password?"}, secret, nil)
					if strings.Contains(f.shown(), password) {
						t.Error("it is still there after the answer")
					}
					return v, err
				}
				over := during(func() (v []string, err error) {
					if !isFull {
						return ask()
					}
					return v, s.Full("1.0.1", func() (err error) { v, err = ask(); return err })
				})
				f.see(t, "Tab show")
				f.keys <- password
				f.see(t, strings.Repeat(signDot, utf8.RuneCountInString(password)))
				if strings.Contains(f.everything.String(), password) {
					t.Error("it is visible without Tab")
				}
				f.types(t, "Tab show", "\t", password, "")
				f.resize(60, 10)
				f.see(t, password)
				f.resize(80, 14)
				if end == "freeze" {
					s.Freeze()
				} else {
					f.types(t, "Tab hide", end)
					if v, err := over(t); !errors.Is(err, want) || err == nil && v[0] != password {
						t.Errorf("%q, %v", v, err)
					}
				}
				f.isAsBefore(t)
				if all := strings.Join(f.past, "\n") + text(f.shell); strings.Contains(all, password) {
					t.Errorf("it stays:\n%s", all)
				}
			})
		}
	}
}

func print(s *Screen, n int) {
	for i := range n {
		s.print(fmt.Sprint("line ", i))
	}
}

func TestFullGivesTheWindowBack(t *testing.T) {
	broken := errors.New("broken")
	for name, work := range map[string]func(*Screen) error{
		"done":  func(*Screen) error { return nil },
		"error": func(*Screen) error { return broken },
		"panic": func(*Screen) error { panic("oh") },
		"panic in a step": func(s *Screen) error {
			return s.Work(Page{}, "One").Run("One", func(*Step) error { time.Sleep(2 * frameTime); panic("oh") })
		},
		"without the end of the steps": func(s *Screen) error {
			return s.Work(Page{}, "One").Run("One", func(*Step) error { time.Sleep(2 * frameTime); return broken })
		},
		"close": func(s *Screen) error { s.Close(); return nil },
		"old parts": func(s *Screen) error {
			s.Say("Heading", "Text")
			s.Steps("One").End()
			s.Warn("Careful")
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := open(t, 80, 24)
			var err error
			func() {
				defer func() { _ = recover() }()
				err = s.Full("1.0.1", func() error {
					if f.mode != "quiet" || !f.isOther {
						t.Error("not on a screen of its own")
					}
					return work(s)
				})
			}()
			if name == "error" && err != broken {
				t.Errorf("%v", err)
			}
			f.isAsBefore(t)
		})
	}
	t.Run("panic without a full screen", func(t *testing.T) {
		s, f := open(t, 80, 24)
		func() {
			defer func() { _ = recover() }()
			_ = s.Steps("One").Run("One", func(*Step) error { time.Sleep(2 * frameTime); panic("oh") })
		}()
		f.isAsBefore(t)
	})
}

// vps-setup puts things back at Ctrl+C and writes about it. The question that waits must not go on meanwhile.
func TestFreezeDuringAQuestion(t *testing.T) {
	for _, isFull := range []bool{false, true} {
		s, f := open(t, 80, 24)
		s.LeaveInterrupts()
		var hasGoneOn atomic.Bool
		ask := func() error { _, err := s.Pick(Page{Title: "Where?"}, drives, 0); hasGoneOn.Store(true); return err }
		go func() {
			if isFull {
				_ = s.Full("1.0.1", ask)
			} else {
				_ = ask()
			}
		}()
		f.see(t, "Where?")
		s.Freeze()
		f.isAsBefore(t)
		s.Warn("Everything is as before")
		f.keys <- "\r"
		time.Sleep(3 * redraw)
		if hasGoneOn.Load() || !strings.HasSuffix(f.shown(), "● Everything is as before") {
			t.Errorf("it went on: %v\n%s", hasGoneOn.Load(), f.shown())
		}
		s.Close()
		f.isAsBefore(t)
	}
}

func TestFreezeSaysHowFarItWas(t *testing.T) {
	s, f := open(t, 80, 24)
	s.LeaveInterrupts()
	go func() {
		_ = s.Full("1.0.1", func() error {
			steps := s.Work(Page{Title: "Working"}, "One", "Two")
			_ = steps.Run("One", func(*Step) error { return nil })
			return steps.Run("Two", func(*Step) error { select {} })
		})
	}()
	f.see(t, "Two")
	time.Sleep(2 * frameTime)
	s.Freeze()
	f.isAsBefore(t)
	if !strings.Contains(f.shown(), "● One") {
		t.Errorf("%s", f.shown())
	}
}

// A program that does not handle signals must not leave a window behind that nobody can use.
func TestEndedFromOutside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there nobody can send a signal to one program alone")
	}
	for _, sent := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		s, f := open(t, 80, 24)
		go func() {
			_ = s.Full("1.0.1", func() error { _, err := s.Pick(Page{Title: "Where?"}, drives, 0); return err })
		}()
		f.see(t, "Where?")
		me, _ := os.FindProcess(os.Getpid())
		if err := me.Signal(sent); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-f.ended:
			if code != 130 {
				t.Errorf("%v: code %d", sent, code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%v: goes on", sent)
		}
		f.isAsBefore(t)
		signal.Reset()
	}
}

func TestWork(t *testing.T) {
	for _, isFull := range []bool{false, true} {
		s, f := open(t, 80, 24)
		run := func() error {
			steps := s.Work(Page{Title: "Starting vps", Stop: "stop, and keep 1.0.1", HasClock: true}, "Virtual machine", "Ubuntu")
			defer steps.End()
			steps.Below("Meanwhile", Line{On, "Projects", "running"})
			_ = steps.Run("Virtual machine", func(p *Step) error { p.Result("on"); return nil })
			_ = steps.Run("Ubuntu", func(p *Step) error {
				p.Transfer(5e6, 10e6)
				for _, want := range []string{"Starting vps", "● Virtual machine   on", "5 MB of 10 MB", "██░", "50%", "Meanwhile", "● Projects          running", "0:00 so far", "Ctrl+C stop, and keep 1.0.1"} {
					f.see(t, want)
				}
				return nil
			})
			steps.End()
			_, err := s.Done("vps runs", "open", Row{"Dashboard", "http://localhost:8787"})
			return err
		}
		end := during(func() (int, error) {
			if isFull {
				return 0, s.Full("1.0.1", run)
			}
			return 0, run()
		})
		if isFull {
			f.types(t, "Enter open    Esc close", "\r")
		}
		if _, err := end(t); err != nil {
			t.Error(err)
		}
		f.isAsBefore(t)
		if got := f.shown(); !isFull && got != "$ vps\n\n  ● vps runs\n\n    Dashboard   http://localhost:8787" {
			t.Errorf("%s", got)
		}
	}
}

// What went wrong stays readable when the page of the steps is gone.
func TestWarningsStay(t *testing.T) {
	work := func(s *Screen, result error) error {
		steps := s.Work(Page{Title: "Working"}, "One")
		defer steps.End()
		return steps.Run("One", func(p *Step) error { p.Warn("The firewall is closed"); return result })
	}
	s, f := open(t, 80, 24)
	_ = work(s, nil)
	if !strings.Contains(f.shown(), "firewall") {
		t.Errorf("in the window of the shell:\n%s", f.shown())
	}
	s, f = open(t, 80, 24)
	_ = s.Full("1.0.1", func() error { return work(s, errors.New("no")) })
	if !strings.Contains(f.shown(), "● One   failed") || !strings.Contains(f.shown(), "firewall") {
		t.Errorf("after a full screen:\n%s", f.shown())
	}
	s, f = open(t, 80, 24)
	end := during(func() (int, error) {
		return 0, s.Full("1.0.1", func() error { _ = work(s, nil); _, err := s.Done("Ready", ""); return err })
	})
	f.types(t, "● The firewall is closed", "\r")
	if _, err := end(t); err != nil {
		t.Error(err)
	}
}

func TestBusy(t *testing.T) {
	s, f := open(t, 80, 24)
	broken := errors.New("No SSH key detected")
	err := s.Busy(Page{Title: "Password of vps"}, "Looking for the SSH key", func() error { f.see(t, "Looking for the SSH key"); return broken })
	if err != broken || f.shown() != "$ vps" {
		t.Errorf("%v\n%s", err, f.shown())
	}
	f.isAsBefore(t)
}

// Whoever is faster than the program must not lose the first letters of a password, and must not agree to something unseen.
func TestTypedDuringBusy(t *testing.T) {
	for _, isPassword := range []bool{true, false} {
		s, f := open(t, 80, 24)
		s.discard = func() {
			for len(f.keys) > 0 {
				<-f.keys
			}
		}
		_ = s.Busy(Page{}, "Looking", func() error { f.keys <- "early\r"; return nil })
		if isPassword {
			end := during(func() ([]string, error) { return s.Fill(Page{}, []Field{{Name: "Password", IsSecret: true}}, nil) })
			if got, err := end(t); err != nil || got[0] != "early" {
				t.Errorf("%q, %v", got, err)
			}
			continue
		}
		end := during(func() (int, error) { return s.Pick(Page{Title: "Update?"}, drives, 0) })
		f.types(t, "Update?", escKey)
		if _, err := end(t); err != ErrBack {
			t.Errorf("answered by an old key: %v", err)
		}
	}
}

func TestSetup(t *testing.T) {
	s, f := open(t, 100, 30)
	names := []string{"Drive", "Password", "Install"}
	end := during(func() (int, error) {
		return 0, s.Setup("1.0.1", names, func(f *Setup) error {
			f.At(1)
			if err := s.Confirm(Page{Title: "Ready", CanGoBack: true}, "install", Row{"Name", "vps"}); err != nil {
				return err
			}
			f.At(3)
			_, err := s.Done("vps runs", "open the dashboard")
			return err
		})
	})
	f.see(t, "2 of 3")
	for _, want := range []string{"VPS CONTROL 1.0.1", "● Drive            │", "► Password         │", "○ Install          │", "Name   vps", "Enter install    Esc back"} {
		f.see(t, want)
	}
	f.resize(71, 20) // no place for the list
	f.see(t, "2 of 3")
	if got := f.shown(); strings.Contains(got, "│") || !strings.Contains(got, "2 of 3") {
		t.Errorf("%s", got)
	}
	f.types(t, "2 of 3", "\r", "done", escKey)
	if _, err := end(t); err != nil {
		t.Error(err)
	}
	f.isAsBefore(t)
}

func TestHome(t *testing.T) {
	s, f := open(t, 100, 34)
	var isOn atomic.Bool
	isOn.Store(true)
	done := 0
	h := Home{Version: "1.0.1", Look: func() ([]VPS, error) {
		one := VPS{Name: "vps", Address: "localhost:8787", Light: Off, RAM: 4, UsedDisk: 31, Disk: 205}
		if isOn.Load() {
			one.Light, one.Since, one.CPU, one.UsedRAM = On, time.Now().Add(-1051*time.Second), []float64{0.1, 0.4, 0.6, 0.9}, 2.9
		}
		return []VPS{one, {Name: "web"}}, nil
	}, Actions: func(v VPS) []Action {
		switch {
		case v.Name == "web":
			return []Action{{Name: "Leave", Do: func() (string, error) { return "", ErrLeave }}}
		case v.Light == On:
			return []Action{{Name: "Stop", Do: func() (string, error) {
				_, err := s.Pick(Page{Title: "Really?"}, drives, 0)
				isOn.Store(false)
				return "vps is off", err
			}}}
		}
		done++
		return []Action{{Name: "Start", Do: func() (string, error) { return "", errors.New("No SSH key detected") }}}
	}}
	end := during(func() (int, error) { return 0, s.Home(h) })
	f.see(t, "Stop")
	for _, want := range []string{"● 1 running   ○ 0 off   1 other", "● vps", "Running for 17 min", "localhost:8787", "░▒▓█  90%", "2.9 of 4 GB", "31 of 205 GB",
		"? web", "State unknown", "CPU  unknown", "RAM  unknown", "Disk unknown", "Tab other VPS"} {
		f.see(t, want)
	}
	f.types(t, "▌ Stop", downKey+upKey+"\r", "Really?", "\r", "● vps is off", downKey, "4 GB when it runs", "\r", "● No SSH key detected", "\t", "▌ Leave", "\r")
	if _, err := end(t); err != nil {
		t.Error(err)
	}
	f.isAsBefore(t)

	for typed, want := range map[string]error{"q": nil, escKey: nil, "\x03": ErrStopped} {
		s, f = open(t, 60, 12)
		h.Look = func() ([]VPS, error) { return nil, nil }
		h.Actions = func(VPS) []Action { return []Action{{Name: "Make a VPS"}} }
		end = during(func() (int, error) { return 0, s.Home(h) })
		f.types(t, "There is no VPS on this computer", typed)
		if _, err := end(t); !errors.Is(err, want) {
			t.Error(err)
		}
		f.isAsBefore(t)
	}

	s, f = open(t, 80, 24)
	h.Look = func() ([]VPS, error) { panic("oh") }
	func() {
		defer func() {
			if why := recover(); why == nil || !strings.HasPrefix(why.(string), "oh") {
				t.Errorf("the panic is gone: %v", why)
			}
		}()
		_ = s.Home(h)
	}()
	f.isAsBefore(t)
}

func TestShowVPS(t *testing.T) {
	s, f := open(t, 80, 24)
	if !s.ShowVPS([]VPS{{Name: "vps", Light: Off, Address: "localhost:8787"}}) {
		t.Error("a window shows it")
	}
	f.see(t, "○ vps")
	f.see(t, "localhost:8787")
	s, out, _ := window("", false)
	if s.ShowVPS([]VPS{{Name: "vps"}}) || out.String() != "" {
		t.Errorf("%q", out)
	}
}

func TestLend(t *testing.T) {
	s, f := open(t, 80, 24)
	_ = s.Full("1.0.1", func() error {
		_ = s.Lend(func() error {
			f.isAsBefore(t)
			return nil
		})
		if f.mode != "quiet" || !f.isOther {
			t.Error("not taken back")
		}
		return nil
	})
	f.isAsBefore(t)
}

// Every page fits into every window: nothing breaks, and the keys are always there.
func TestSmallWindows(t *testing.T) {
	long := strings.Repeat("a few words ", 30) + strings.Repeat("漢", 100)
	for _, size := range [][2]int{{200, 60}, {100, 30}, {72, 24}, {64, 24}, {40, 10}, {20, 6}, {5, 3}, {1, 1}} {
		s, f := open(t, size[0], size[1])
		f.brokeLine = false // the line of the shell
		p := Page{Title: long, Text: long, Top: []Line{{On, "SSH key detected", long}}}
		choices := []Choice{{Name: "one", Detail: long, Tag: "tag"}, {Name: strings.Repeat("name ", 20), Light: On, No: long}}
		v := &view{isKnown: true, said: long, saidColor: red, list: []VPS{{Name: long}, {Name: "vps", Light: On, CPU: make([]float64, 50)}, {Name: "web"}}}
		check := func() {
			t.Helper()
			for _, page := range [][]string{s.choicePage(p, choices, 1, long), s.homePage(v, []Action{{Name: long, Detail: long}}),
				s.fieldsPage(p, &form{fields: []Field{{Name: "Password", IsSecret: true, Hint: long}, {Name: "x"}}, values: []string{long, long}, wrong: long})} {
				s.draw(page)
				if keys := page[len(page)-1]; size[1] >= 10 && size[0] >= 20 && !strings.Contains(f.shown(), first(plain(keys), 10)) {
					t.Errorf("%v: no keys in\n%s", size, f.shown())
				}
			}
			st := &Steps{s: s, page: &p}
			st.list = []*Step{{of: st, name: long, state: running, part: 0.5, detail: long, warnings: []string{long}}}
			st.draw()
		}
		check()
		s.settle(false)
		_ = s.Setup("1.0.1", []string{long, "Install"}, func(*Setup) error { check(); return nil })
		if f.brokeLine {
			t.Errorf("%v: a line breaks", size)
		}
	}
}

func TestFewerColors(t *testing.T) {
	s, f := open(t, 80, 24)
	s.hasFewColors = true
	s.Success("Ready", Row{"Name", "vps"})
	s.Warn("Careful")
	if strings.Contains(f.everything.String(), "8;2;") {
		t.Errorf("%q", f.everything.String())
	}
}

func TestQuestionsWithoutAWindow(t *testing.T) {
	s, out, _ := window("nothing\nC:\n3\n", false)
	if got, err := s.Pick(Page{Title: "Where?"}, drives, 0); got != 2 || err != nil {
		t.Errorf("%d, %v", got, err)
	}
	if !strings.Contains(out.String(), "C: is full.") || strings.Contains(out.String(), "\x1b") {
		t.Errorf("%q", out)
	}
	s, _, _ = window("", false)
	if _, err := s.Pick(Page{}, drives, 0); !errors.Is(err, ErrNoWindow) {
		t.Error(err)
	}
	s, out, _ = window("short\n"+password+"\n"+password+"\n", false)
	if got, err := s.AskNewPassword(Page{}, 10, 72); got != password || err != nil || strings.Contains(out.String(), password) {
		t.Errorf("%q, %v, %q", got, err, out)
	}
	s, _, _ = window("x", false)
	if _, err := s.Fill(Page{}, []Field{{Name: "Name"}}, atLeast(3)); err == nil || err.Error() != "Too short." {
		t.Error(err)
	}
	s, _, _ = window("\n", false)
	if got, err := s.Fill(Page{}, []Field{{Name: "Name", Start: "vps"}}, nil); err != nil || got[0] != "vps" {
		t.Errorf("%q, %v", got, err)
	}
	s, _, _ = window("", false)
	if err := s.Confirm(Page{}, "install"); !errors.Is(err, ErrNoWindow) {
		t.Error(err)
	}
	if err := s.Home(Home{}); !errors.Is(err, ErrNoWindow) {
		t.Error(err)
	}
	s, out, _ = window("", false)
	_ = s.Full("1.0.1", func() error {
		return s.Busy(Page{Title: "Update"}, "Looking for the SSH key", func() error { return nil })
	})
	_, _ = s.Done("Ready", "", Row{"Name", "vps"})
	if got := plain(out.String()); got != out.String() || !strings.HasSuffix(got, "  Looking for the SSH key\n  Ready\n  Name  vps\n") {
		t.Errorf("%q", got)
	}
}
