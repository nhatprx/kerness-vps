package hostkey

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"vps-control/internal/config"
)

const (
	freeTries    = 5
	shortestWait = time.Minute
	longestWait  = 15 * time.Minute
)

// Wrong means that this was not the password.
type Wrong struct {
	Left int           // tries before the person has to wait
	For  time.Duration // the wait, when no tries are left
}

func (w Wrong) Error() string {
	const forgotten = ". Forgotten? Use: vps reset-password"
	switch w.Left {
	case 0:
		return "That is not the password. Now you have to wait " + inWords(w.For) + forgotten
	case 1:
		return "That is not the password. You have 1 more try, then you have to wait a minute" + forgotten
	}
	return fmt.Sprintf("That is not the password. You have %d more tries, then you have to wait a minute%s", w.Left, forgotten)
}

// Wait means that nobody has looked at the password, because there were too many wrong ones.
type Wait struct{ For time.Duration }

func (w Wait) Error() string {
	return "There were too many wrong passwords. Wait " + inWords(w.For) + ", then try again"
}

// inWords rounds up, because a try that comes too early is annoying.
func inWords(d time.Duration) string {
	number, unit := int((d+time.Second-1)/time.Second), "second"
	if number >= 60 {
		number, unit = (number+59)/60, "minute"
	}
	if number != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", number, unit)
}

// tries are the wrong passwords since the last right one.
type tries struct {
	Count int       `json:"count"`
	Last  time.Time `json:"last"`
}

// pause is how long nobody may try after the last one.
func (t tries) pause() time.Duration {
	if t.Count < freeTries {
		return 0
	}
	wait := shortestWait
	for range min(t.Count-freeTries, 10) {
		wait *= 2
	}
	return min(wait, longestWait)
}

var now = time.Now // a test can change it

// CheckPassword compares with the password of the dashboard. It works while the VPS is off. The error is ErrNotYet, Wrong,
// Wait, or that the tries cannot be counted.
func (s Store) CheckPassword(password string) error {
	owner, err := s.Owner()
	if err != nil {
		return err
	}
	if owner.PasswordHash == "" {
		return ErrNotYet
	}
	unlock, err := s.lock(triesLock) // until the end, or two programs would both use the last try
	if err != nil {
		return err
	}
	defer unlock()
	t, err := s.tries()
	if err != nil {
		return err
	}
	if pause := t.pause(); pause > 0 {
		passed := now().Sub(t.Last)
		if passed < 0 { // somebody has set the clock back, and nobody knows how long ago the last try was. So it begins again
			t.Last, passed = now(), 0
			if err := s.saveTries(t); err != nil {
				return err
			}
		}
		if passed < pause {
			return Wait{pause - passed}
		}
	}
	// It counts before anybody knows whether it is right. So it helps nobody to end this program in between.
	t = tries{t.Count + 1, now()}
	if err := s.saveTries(t); err != nil {
		return err
	}
	if !config.VerifyPassword(password, owner.PasswordHash) {
		return Wrong{max(0, freeTries-t.Count), t.pause()}
	}
	if err := remove(s.own(triesFile)); err != nil {
		return s.saveTries(tries{})
	}
	return nil
}

// ForgetTries is for a new password: the wrong ones were about the old one.
func (s Store) ForgetTries() error {
	unlock, err := s.lock(triesLock)
	if err != nil {
		return err
	}
	defer unlock()
	return remove(s.own(triesFile))
}

func (s Store) tries() (t tries, err error) {
	raw, err := readSmall(s.own(triesFile), maxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return t, fmt.Errorf("Could not read how many wrong passwords there were: %w", err)
	}
	if json.Unmarshal(raw, &t) != nil || t.Count < 0 { // damaged. Nobody gets new tries by that, and nobody is locked out for good
		return tries{Count: freeTries, Last: now()}, s.saveTries(tries{Count: freeTries, Last: now()})
	}
	return t, nil
}

func (s Store) saveTries(t tries) error {
	raw, err := json.Marshal(t)
	if err == nil {
		err = s.replace(s.own(triesFile), raw, forAdministrators)
	}
	if err != nil {
		return fmt.Errorf("Could not note this try, so the password was not checked: %w", err)
	}
	return nil
}
