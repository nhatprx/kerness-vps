package hostkey

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/config"
	"vps-control/internal/host"
)

const password = "the right password"

// withPassword returns a store with a password, and how to let time pass.
func withPassword(t *testing.T) (s Store, pass func(time.Duration)) {
	t.Helper()
	s = newStore(t)
	s.tell(t, host.Owner{PasswordHash: config.HashPassword(password)})
	clock := time.Now()
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })
	return s, func(d time.Duration) { clock = clock.Add(d) }
}

func wantWrong(t *testing.T, s Store, want Wrong) {
	t.Helper()
	if err := s.CheckPassword("something else"); err != want {
		t.Fatalf("got %v, want %v", err, want)
	}
}

// wantWait uses the right password, because even that must not help.
func wantWait(t *testing.T, s Store, want time.Duration) {
	t.Helper()
	if err := s.CheckPassword(password); err != (Wait{want}) {
		t.Fatalf("got %v, want a wait of %v", err, want)
	}
}

func TestPassword(t *testing.T) {
	s, pass := withPassword(t)
	check(t, s.CheckPassword(password))
	for left := 4; left > 0; left-- {
		wantWrong(t, s, Wrong{Left: left})
	}
	check(t, s.CheckPassword(password)) // and with it all tries are back
	for left := 4; left > 0; left-- {
		wantWrong(t, s, Wrong{Left: left})
	}
	onlyAdministrators(t, s.own(triesFile))
	for _, minutes := range []time.Duration{1, 2, 4, 8, 15, 15} {
		pause := minutes * time.Minute
		wantWrong(t, s, Wrong{For: pause})
		wantWait(t, s, pause)
		pass(pause - time.Second)
		wantWait(t, s, time.Second)
		pass(time.Second)
	}
	check(t, s.CheckPassword(password))
	wantWrong(t, s, Wrong{Left: 4})
}

func TestClockSetBack(t *testing.T) {
	s, pass := withPassword(t)
	for range freeTries {
		_ = s.CheckPassword("something else")
	}
	pass(-10 * time.Hour)
	wantWait(t, s, time.Minute) // neither at once, nor ten hours
	pass(59 * time.Second)
	wantWait(t, s, time.Second)
	pass(-time.Minute)
	wantWait(t, s, time.Minute)
	pass(time.Minute)
	check(t, s.CheckPassword(password))
}

func TestTriesAreCounted(t *testing.T) {
	s, pass := withPassword(t)
	wantWrong(t, s, Wrong{Left: 4})
	check(t, os.WriteFile(s.own(triesFile), []byte("{"), 0o600))
	wantWait(t, s, time.Minute) // damaged
	pass(time.Minute)
	check(t, s.CheckPassword(password))

	// When a try cannot be noted, nobody learns whether the password was right.
	check(t, os.MkdirAll(s.own(triesFile+newFile)+"/full", 0o700))
	for _, text := range []string{password, "something else"} {
		if err := s.CheckPassword(text); err == nil || !strings.Contains(err.Error(), "not checked") {
			t.Fatalf("%q: %v", text, err)
		}
	}
}

func TestManyProgramsHaveNoMoreTries(t *testing.T) {
	s, _ := withPassword(t)
	lockWithin = time.Minute
	defer func() { lockWithin = 5 * time.Second }()
	var all sync.WaitGroup
	results := make([]error, 12)
	for i := range results {
		all.Go(func() { results[i] = s.CheckPassword("something else") })
	}
	all.Wait()
	wrong := 0
	for _, err := range results {
		if _, isWrong := errors.AsType[Wrong](err); isWrong {
			wrong++
		} else if _, isWait := errors.AsType[Wait](err); !isWait {
			t.Error(err)
		}
	}
	if wrong != freeTries {
		t.Fatalf("%d tries", wrong)
	}
}

func TestPasswordNotYet(t *testing.T) {
	s := newStore(t)
	if err := s.CheckPassword(password); !errors.Is(err, ErrNotYet) {
		t.Fatal(err)
	}
	s.tell(t, host.Owner{Version: "1.0.1"})
	if err := s.CheckPassword(password); !errors.Is(err, ErrNotYet) {
		t.Fatal(err)
	}
}

func TestWords(t *testing.T) {
	for want, d := range map[string]time.Duration{"1 second": time.Millisecond, "59 seconds": 59 * time.Second, "1 minute": time.Minute,
		"2 minutes": time.Minute + time.Second, "15 minutes": 15 * time.Minute} {
		if got := inWords(d); got != want {
			t.Errorf("%v: %s", d, got)
		}
	}
	if got := (Wrong{Left: 1}).Error(); !strings.Contains(got, "1 more try,") {
		t.Error(got)
	}
}
