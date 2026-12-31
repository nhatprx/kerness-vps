package agentkeys

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type memory struct {
	raw   []byte
	saves int
	fails error
}

func (m *memory) AgentKeys(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetAgentKeys(v any) (err error) {
	if m.fails != nil {
		return m.fails
	}
	m.saves++
	m.raw, err = json.Marshal(v)
	return err
}

type fixture struct {
	*testing.T
	*Manager
	disk   *memory
	stamps map[string]string
	at     time.Time
}

func open(t *testing.T) *fixture {
	f := &fixture{T: t, disk: &memory{}, stamps: map[string]string{"lan": "1", "minh": "1"}, at: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.Helper()
	m, err := New(f.disk, func(person string) string { return f.stamps[person] })
	if err != nil {
		f.Fatal(err)
	}
	m.now = func() time.Time { return f.at }
	f.Manager = m
}

func (f *fixture) make(person, name string) (Key, string) {
	f.Helper()
	k, secret, err := f.Make(Key{Person: person, Name: name, Projects: []string{"shop"}}, 30)
	if err != nil {
		f.Fatal(err)
	}
	return k, secret
}

func (f *fixture) works(want bool, secret string) {
	f.Helper()
	if _, ok := f.Find(secret); ok != want {
		f.Errorf("the key works: %t, want %t", ok, want)
	}
}

func TestOnlyTheHashIsKept(t *testing.T) {
	f := open(t)
	k, secret := f.make("lan", "claude")
	if !strings.HasPrefix(secret, Prefix) || len(secret) < len(Prefix)+26 {
		t.Errorf("the key is %q", secret)
	}
	if strings.Contains(string(f.disk.raw), secret[len(Prefix):]) || !strings.Contains(string(f.disk.raw), hashOf(secret)) {
		t.Errorf("on the disk: %s", f.disk.raw)
	}
	f.restart()
	if got, ok := f.Find(secret); !ok || got.ID != k.ID || got.Person != "lan" {
		t.Errorf("after a restart: %+v, %t", got, ok)
	}
	for _, wrong := range []string{"", Prefix, secret + "A", secret[:len(secret)-1], strings.ToLower(secret), hashOf(secret), k.ID} {
		f.works(false, wrong)
	}
}

func TestWhenAKeyEnds(t *testing.T) {
	for name, end := range map[string]func(f *fixture, k Key){
		"its time":     func(f *fixture, _ Key) { f.at = f.at.AddDate(0, 0, 30) },
		"taken back":   func(f *fixture, k Key) { _, _ = f.Remove("lan", k.ID) },
		"all of them":  func(f *fixture, _ Key) { _ = f.EndOf("lan") },
		"new password": func(f *fixture, _ Key) { f.stamps["lan"] = "2" },
		"disabled":     func(f *fixture, _ Key) { f.stamps["lan"] = "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := open(t)
			k, secret := f.make("lan", "claude")
			_, other := f.make("minh", "claude")
			f.works(true, secret)
			end(f, k)
			for range 2 {
				f.works(false, secret)
				if _, ok := f.Get(k.ID); ok || len(f.Of("lan")) != 0 {
					t.Error("the key is still there")
				}
				f.restart()
			}
			f.works(name != "its time", other)
		})
	}
}

func TestKeysOfOthersStay(t *testing.T) {
	f := open(t)
	k, secret := f.make("lan", "claude")
	if _, err := f.Remove("minh", k.ID); !errors.Is(err, ErrMissing) {
		t.Errorf("somebody else took the key back: %v", err)
	}
	f.works(true, secret)
}

func TestWhatAKeyNeeds(t *testing.T) {
	f := open(t)
	f.make("lan", "claude")
	for want, in := range map[error]Key{
		errBadName: {Name: "a\nb", All: true}, errTaken: {Name: "Claude", All: true}, errNone: {Name: "new"},
	} {
		in.Person = "lan"
		if _, _, err := f.Make(in, 30); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", in.Name, err, want)
		}
	}
	if _, _, err := f.Make(Key{Person: "lan", Name: "new", All: true}, 365); !errors.Is(err, errBadLife) {
		t.Errorf("a year: %v", err)
	}
	for i := range MaxOfPerson - 1 {
		f.make("lan", fmt.Sprintf("key %d", i))
	}
	if _, _, err := f.Make(Key{Person: "lan", Name: "one more", All: true}, 30); !errors.Is(err, errTooMany) {
		t.Errorf("one too many: %v", err)
	}
	f.make("minh", "claude")
	f.at = f.at.AddDate(0, 0, 30) // those that have ended make room
	f.make("lan", "claude")
	if n := strings.Count(string(f.disk.raw), `"hash"`); n != 1 {
		t.Errorf("%d keys are kept", n)
	}
}

func TestProjectsOfAKey(t *testing.T) {
	f := open(t)
	k, _ := f.make("lan", "claude")
	all, _, err := f.Make(Key{Person: "lan", Name: "all", All: true, Projects: []string{"x"}}, 7)
	if err != nil {
		t.Fatal(err)
	}
	projects := func(id string) string {
		now, _ := f.Get(id)
		return strings.Join(now.Projects, ",")
	}
	_, _ = f.Include(k.ID, "blog"), f.Include(all.ID, "blog")
	if got := projects(k.ID) + ";" + projects(all.ID); got != "shop,blog;" {
		t.Errorf("projects: %s", got)
	}
	_ = f.ForgetProject("shop")
	_ = f.ForgetProject("blog")
	f.restart()
	if now, ok := f.Get(k.ID); !ok || now.All || len(now.Projects) != 0 { // never all of them because there is none left
		t.Errorf("without projects: %+v", now)
	}
}

func TestLastUse(t *testing.T) {
	f := open(t)
	k, _ := f.make("lan", "claude")
	before := f.disk.saves
	for range 100 {
		f.at = f.at.Add(time.Second)
		f.Used(k.ID)
	}
	if now, _ := f.Get(k.ID); now.UsedAt != f.at.UnixMilli() {
		t.Errorf("used at %d", now.UsedAt)
	}
	if n := f.disk.saves - before; n != 2 {
		t.Errorf("saved %d times", n)
	}
	f.Used("k-none")
}

func TestADiskThatFails(t *testing.T) {
	f := open(t)
	k, secret := f.make("lan", "claude")
	f.disk.fails = errors.New("the disk is full")
	if _, _, err := f.Make(Key{Person: "lan", Name: "new", All: true}, 7); err == nil || len(f.Of("lan")) != 1 {
		t.Errorf("made a key that is lost after a restart: %v", err)
	}
	if _, err := f.Remove("lan", k.ID); err == nil {
		t.Error("said that the key is gone, and it comes back after a restart")
	}
	f.works(true, secret)
}
