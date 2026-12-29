package backups

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const testWithin = 45 * time.Second

var (
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	folderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	regionName = regexp.MustCompile(`^[a-z0-9-]{0,40}$`)
	keyText    = regexp.MustCompile(`^[!-~]{4,256}$`)
	passwords  = regexp.MustCompile(`^[A-Z2-7]{25}$`)
)

// NewPlace is what the owner enters about the place outside the VPS.
type NewPlace struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Folder    string `json:"folder"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
	// Password is for a place that has backups already, for example those of a VPS that is gone.
	Password string `json:"password"`
}

func (p NewPlace) check() (repository, error) {
	r := repository{Endpoint: strings.TrimRight(strings.TrimSpace(p.Endpoint), "/"), Region: strings.TrimSpace(p.Region), Bucket: strings.TrimSpace(p.Bucket),
		Folder: strings.TrimSpace(p.Folder), AccessKey: strings.TrimSpace(p.AccessKey), SecretKey: strings.TrimSpace(p.SecretKey), Password: tidyPassword(p.Password)}
	if !strings.Contains(r.Endpoint, "://") {
		r.Endpoint = "https://" + r.Endpoint
	}
	u, err := url.Parse(r.Endpoint)
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || len(r.Endpoint) > 300:
		return r, refuse("The endpoint must look like https://s3.example.com, without the name of the bucket")
	case u.Scheme == "http" && !isPrivate(u.Hostname()):
		return r, refuse("The endpoint must start with https://. Only an IP address in your home network may use http://")
	case !bucketName.MatchString(r.Bucket):
		return r, refuse("The name of the bucket is not valid")
	case !folderName.MatchString(r.Folder):
		return r, refuse("The folder can have letters, digits, hyphens and underscores")
	case !regionName.MatchString(r.Region):
		return r, refuse("The region is not valid")
	case !keyText.MatchString(r.AccessKey) || !keyText.MatchString(r.SecretKey):
		return r, refuse("Enter the access key and the secret key")
	case len(r.Password) > 200 || strings.ContainsAny(r.Password, "\x00\n\r"):
		return r, refuse("The encryption password is not valid")
	}
	return r, nil
}

func isPrivate(name string) bool {
	ip, err := netip.ParseAddr(name)
	return err == nil && (ip.IsPrivate() || ip.IsLoopback())
}

// newPassword has 125 random bits, in groups that are easy to copy by hand: no 0, 1, 8 or 9.
func newPassword() string { return group(rand.Text()[:25]) }

func group(text string) string {
	var groups []string
	for ; len(text) > 5; text = text[5:] {
		groups = append(groups, text[:5])
	}
	return strings.Join(append(groups, text), "-")
}

// tidyPassword forgives how somebody typed a password that was made here.
func tidyPassword(typed string) string {
	typed = strings.TrimSpace(typed)
	bare := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(typed))
	if passwords.MatchString(bare) {
		return group(bare)
	}
	return typed
}

// look tells whether a place can be used and has backups. The errors are errNoCopies, errWrongPassword and others.
func (m *Manager) look(ctx context.Context, r repository) error {
	ctx, cancel := context.WithTimeout(ctx, testWithin)
	defer cancel()
	program := m.restic(r)
	program.tries = 4
	var ignored struct{}
	return program.output(ctx, true, &ignored, "cat", "config")
}

// Connect chooses the place outside. A place without backups gets a new password, which has to be confirmed before
// anything is copied. One that has backups needs their password. They can be restored at once, but new copies wait for
// StartHere or RestoreEverything.
func (m *Manager) Connect(ctx context.Context, p NewPlace) (password string, err error) {
	r, err := p.check()
	if err != nil {
		return "", err
	}
	m.changing.Lock()
	defer m.changing.Unlock()
	now := m.current().Target
	isTyped := r.Password != ""
	isKnown := now != nil && now.Confirmed && now.Endpoint == r.Endpoint && now.Bucket == r.Bucket && now.Folder == r.Folder
	if isKnown && r.Password == "" { // only new keys
		r.Password = now.Password
	}
	isUnknown := r.Password == ""
	if isUnknown {
		r.Password = "unknown" // only finds out whether there is something
	}
	err = m.turn.urgent(ctx, func() error { return m.look(ctx, r) })
	switch {
	case errors.Is(err, errNoCopies) && isTyped:
		return "", refuse("There are no backups at this place. Check the bucket and the folder, or leave the password empty to start new backups")
	case errors.Is(err, errNoCopies):
		r.Password = newPassword()
		m.reset(target{repository: r})
		return r.Password, m.save(func(s *settings) { s.Target = &target{repository: r} })
	case errors.Is(err, errWrongPassword) && isUnknown:
		return "", refuse("There are backups at this place already. Enter their encryption password to use them, or choose another folder")
	case errors.Is(err, errWrongPassword):
		return "", refuse("The encryption password is wrong for the backups at this place")
	case err != nil:
		return "", err
	}
	t := target{repository: r, Confirmed: true, Waiting: !isKnown || now.Waiting, KeepAll: !isKnown || now.KeepAll}
	if !isKnown {
		m.reset(t)
	}
	if err := m.save(func(s *settings) { s.Target = &t }); err != nil {
		return "", err
	}
	if err := m.turn.urgent(ctx, func() error { return m.refresh(ctx, true) }); err != nil {
		return "", err
	}
	m.mu.Lock()
	isEmpty := len(m.copies) == 0
	m.mu.Unlock()
	if isEmpty { // it was set up, but never used
		return "", m.stopWaiting(t.repository, true)
	}
	return "", nil
}

// StartHere is the choice to make new copies at a place that had backups already, without restoring those. The page says
// for how long old ones are kept from then on, so that is chosen too.
func (m *Manager) StartHere() error {
	t, err := m.place()
	if err != nil {
		return err
	}
	return m.stopWaiting(t.repository, true)
}

// stopWaiting lets copies begin, unless another place was chosen in the meantime. The first upkeep is a week away again:
// next to a new copy it can delete all the old ones, and the owner may still find out that one of those is needed.
//
// isAgeKnown says that old copies may go after the number of days in the settings.
func (m *Manager) stopWaiting(at repository, isAgeKnown bool) error {
	var failed error
	err := m.save(func(s *settings) {
		if s.Target == nil || !s.Target.Waiting || s.Target.repository != at {
			return
		}
		m.results.Upkeep = record{OK: time.Now().UnixMilli()}
		if failed = m.Store.SetBackupResults(m.results); failed == nil {
			next := *s.Target
			next.Waiting, next.KeepAll = false, next.KeepAll && !isAgeKnown
			s.Target = &next
		}
	})
	return errors.Join(failed, err)
}

// reset forgets everything about the place before.
func (m *Manager) reset(target) {
	m.mu.Lock()
	m.copies, m.isListed, m.problem, m.retryAt, m.freeAt = nil, false, "", time.Time{}, time.Time{}
	m.placed = time.Now()
	m.results.Copies, m.results.Size, m.results.Unfreed = map[string]record{}, 0, false
	m.results.Upkeep = record{OK: time.Now().UnixMilli()} // the first one is a week away
	saved := m.Store.SetBackupResults(m.results)
	m.mu.Unlock()
	if saved != nil {
		m.Event("Could not save the results of the backups: "+saved.Error(), false)
	}
	m.Alert("backup:place", false, "")
	m.Alert("backup:upkeep", false, "")
	m.Alert("backup:free", false, "")
	m.endAlerts(func(key alertKey) bool { return key.of == ofCopies })
	_ = os.RemoveAll(m.cache())
}

// Confirm takes the password from where the owner keeps it. Only then do the copies begin.
func (m *Manager) Confirm(ctx context.Context, typed string) error {
	m.changing.Lock()
	defer m.changing.Unlock()
	t := m.current().Target
	if t == nil {
		return refuse("Copies outside the VPS are not set up yet")
	}
	if subtle.ConstantTimeCompare([]byte(tidyPassword(typed)), []byte(t.Password)) != 1 {
		return refuse("This is not the password that was shown. Look it up again where you saved it")
	}
	if t.Confirmed {
		return nil
	}
	err := m.turn.urgent(ctx, func() error {
		ctx, cancel := context.WithTimeout(ctx, 2*testWithin)
		defer cancel()
		err := m.restic(t.repository).run(ctx, true, nil, "init")
		if err != nil && m.look(ctx, t.repository) == nil { // was done by an earlier try
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	return m.save(func(s *settings) {
		s.Target = &target{repository: t.repository, Confirmed: true}
		m.placed = time.Now()
	})
}

// Password shows the encryption password again.
func (m *Manager) Password() (string, error) {
	t := m.current().Target
	if t == nil {
		return "", refuse("Copies outside the VPS are not set up yet")
	}
	return t.Password, nil
}

// Test reads, writes and deletes at the place outside: listing the copies takes a lock there and gives it back.
func (m *Manager) Test(ctx context.Context) error {
	if _, err := m.place(); err != nil {
		return err
	}
	err := m.turn.urgent(ctx, func() error { return m.refresh(ctx, true) })
	if err == nil {
		m.mu.Lock()
		m.retryAt = time.Time{}
		m.mu.Unlock()
	}
	return err
}

// Disconnect forgets the place with its keys and password. The copies there stay.
func (m *Manager) Disconnect(ctx context.Context) error {
	m.changing.Lock()
	defer m.changing.Unlock()
	return m.turn.urgent(ctx, func() error {
		if err := m.save(func(s *settings) { s.Target = nil }); err != nil {
			return err
		}
		m.reset(target{})
		return nil
	})
}
