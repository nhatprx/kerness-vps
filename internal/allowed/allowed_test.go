package allowed

import (
	"encoding/json"
	"net/netip"
	"testing"
)

type memory struct{ raw []byte }

func (m *memory) AllowedAddresses(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetAllowedAddresses(v any) (err error) {
	m.raw, err = json.Marshal(v)
	return err
}

func TestParse(t *testing.T) {
	for text, want := range map[string]string{
		" 203.0.113.7 ":          "203.0.113.7/32",
		"203.0.113.7/24":         "203.0.113.0/24",
		"::ffff:203.0.113.7":     "203.0.113.7/32",
		"2001:db8:1:2:3:4:5:6":   "2001:db8:1:2::/64",
		"2001:db8:1::/48":        "2001:db8:1::/48",
		"2001:db8::1/128":        "2001:db8::1/128",
		"203.0.0.0/23":           "",
		"0.0.0.0/0":              "",
		"0.0.0.0":                "",
		"2001:db8::/47":          "",
		"::/0":                   "",
		"::ffff:203.0.113.0/120": "",
		"192.168.1.5":            "",
		"100.64.1.1":             "",
		"127.0.0.1":              "",
		"fe80::1%eth0":           "",
		"fd00::1":                "",
		"example.com":            "",
		"":                       "",
	} {
		got, err := Parse(text)
		if want == "" && err == nil || want != "" && (err != nil || got.String() != want) {
			t.Errorf("%q: %v, %v, want %q", text, got, err, want)
		}
	}
}

func TestList(t *testing.T) {
	st := &memory{}
	l, _ := New(st)
	home, other := netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("203.0.113.8")
	if _, ok := l.Find(home); ok {
		t.Error("an empty list allows somebody")
	}
	if err := l.Add("Home", "203.0.113.7"); err != nil {
		t.Fatal(err)
	}
	if l.Add("Again", "203.0.113.7") == nil || l.Add(" ", "203.0.113.9") == nil {
		t.Error("the same twice, or without a name")
	}
	l.Used(home)
	l, _ = New(st)
	before, ok := l.Find(home)
	if _, others := l.Find(other); !ok || others || l.Entries()[0].LastUsed.IsZero() {
		t.Errorf("%+v", l.Entries())
	}
	if _, err := l.Remove(before); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Remove(before); err != ErrMissing {
		t.Error(err)
	}
	_ = l.Add("Home", "203.0.113.7")
	if after, ok := l.Find(home); !ok || after == before {
		t.Error("a new entry has the ID of the old one")
	}
}
