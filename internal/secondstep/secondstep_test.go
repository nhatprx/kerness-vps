package secondstep

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

type memory struct {
	raw []byte
	err error
}

func (m *memory) SecondSteps(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetSecondSteps(v any) (err error) {
	if m.err != nil {
		return m.err
	}
	m.raw, err = json.Marshal(v)
	return err
}

func open(t *testing.T, st *memory, now *time.Time) *Manager {
	t.Helper()
	m, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	m.now = func() time.Time { return *now }
	return m
}

func codeFor(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	raw, err := encoding.DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return codeAt(raw, at.Unix()/period)
}

// The values are from appendix B of RFC 6238, without the first two of eight digits.
func TestCodesOfTheStandard(t *testing.T) {
	secret := encoding.EncodeToString([]byte("12345678901234567890"))
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := codeFor(t, secret, time.Unix(at, 0)); got != want {
			t.Errorf("at %d: %s, want %s", at, got, want)
		}
	}
}

func TestEachCodeWorksOnce(t *testing.T) {
	now, st := time.Unix(1_800_000_000, 0), &memory{}
	m, secret := open(t, st, &now), NewSecret()
	if _, err := m.TurnOn("m-1", secret, "000"); !errors.Is(err, ErrWrongCode) || m.IsOn("m-1") {
		t.Errorf("turned on with a wrong code: %v", err)
	}
	recovery, err := m.TurnOn("m-1", secret, codeFor(t, secret, now))
	if err != nil || len(recovery) != recoveryCodes {
		t.Fatal(recovery, err)
	}
	if _, err := m.TurnOn("m-1", NewSecret(), "123456"); !errors.Is(err, ErrIsOn) {
		t.Errorf("a second one: %v", err)
	}
	m = open(t, st, &now) // what was used is known after a restart
	at := func(step int) string { return codeFor(t, secret, now.Add(time.Duration(step)*period*time.Second)) }
	for _, c := range []struct {
		what, code string
		isRight    bool
	}{
		{"used to turn it on", at(0), false},
		{"too old", at(-2), false},
		{"too new", at(2), false},
		{"the next one, with a space", at(1)[:3] + " " + at(1)[3:], true},
		{"the next one again", at(1), false},
		{"one from before it", at(0), false},
		{"nothing", "", false},
		{"recovery", strings.ToLower(recovery[3]), true},
		{"recovery again", recovery[3], false},
		{"another recovery", strings.ReplaceAll(recovery[9], "-", ""), true},
	} {
		if _, err := m.Check("m-1", c.code); (err == nil) != c.isRight || err != nil && !errors.Is(err, ErrWrongCode) {
			t.Errorf("%s: %v", c.what, err)
		}
	}
	if m.Left("m-1") != recoveryCodes-2 || strings.Contains(string(st.raw), recovery[0]) || strings.Contains(string(st.raw), strings.ReplaceAll(recovery[0], "-", "")) {
		t.Errorf("%d left, or a recovery code can be read: %s", m.Left("m-1"), st.raw)
	}
	if _, err := m.Check("m-2", at(0)); !errors.Is(err, ErrIsOff) {
		t.Errorf("somebody without one: %v", err)
	}
	// A code that cannot be marked as used would work twice.
	now = now.Add(time.Hour)
	st.err = errors.New("disk full")
	if _, err := m.Check("m-1", at(0)); err == nil {
		t.Error("a code counts that was not marked as used")
	}
	st.err = nil
	if err := m.Remove("m-1"); err != nil || m.IsOn("m-1") || strings.Contains(string(st.raw), secret) {
		t.Errorf("removed: %v, %s", err, st.raw)
	}
}

func TestAddress(t *testing.T) {
	u, err := url.Parse(Address("ABC", "lan@example.com"))
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/VPS Control:lan@example.com" || u.Query().Get("secret") != "ABC" || u.Query().Get("issuer") != issuer || strings.Contains(u.String(), "+") {
		t.Errorf("%v, %v", u, err)
	}
}

func TestRestore(t *testing.T) {
	now := time.Now()
	old, st := &memory{}, &memory{}
	from, to := open(t, old, &now), open(t, st, &now)
	for _, person := range []string{"owner", "m-gone", "m-here"} {
		secret := NewSecret()
		if _, err := from.TurnOn(person, secret, codeFor(t, secret, now)); err != nil {
			t.Fatal(err)
		}
	}
	if err := to.Restore(old, func(person string) bool { return person != "m-gone" }); err != nil {
		t.Fatal(err)
	}
	if !to.IsOn("m-gone") || to.IsOn("m-here") || to.IsOn("owner") {
		t.Errorf("restored: %s", st.raw)
	}
}
