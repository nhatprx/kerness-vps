package browsers

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type memory struct {
	raw    []byte
	broken error
}

func (m *memory) Browsers(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetBrowsers(v any) (err error) {
	if m.broken != nil {
		return m.broken
	}
	m.raw, err = json.Marshal(v)
	return err
}

const (
	home  = "203.0.113.7"
	other = "198.51.100.9"
)

func newList(t *testing.T) (l *List, kept *memory, clock *time.Time) {
	t.Helper()
	kept, clock = &memory{}, new(time.Now())
	l, err := New(kept)
	if err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return *clock }
	return l, kept, clock
}

func ask(t *testing.T, l *List, place string) (Request, string) {
	t.Helper()
	state, r, token := l.Ask(Hash(""), "Chrome on Mac", place, place, "")
	if state != IsWaiting || token == "" || len(r.Code) != 7 || r.ID == "" {
		t.Fatalf("asked: %s %+v %q", state, r, token)
	}
	return r, token
}

func TestFromRequestToRemoval(t *testing.T) {
	l, kept, clock := newList(t)
	r, token := ask(t, l, home)
	if again, same, second := l.Ask(Hash(token), "Chrome on Mac", home, home, ""); again != IsWaiting || same.Code != r.Code || second != "" {
		t.Errorf("asking again: %s %+v %q", again, same, second)
	}
	if _, ok := l.Find(Hash(token)); ok {
		t.Error("a request gives a right")
	}
	for _, code := range []string{"", "AAA-AA0", strings.ToLower(r.Code), r.ID} {
		if _, err := l.Approve(r.ID, code, ""); err != ErrWrongCode {
			t.Errorf("approved with %q: %v", code, err)
		}
	}
	if _, err := l.Approve("x", r.Code, ""); err != ErrEnded {
		t.Errorf("another request with this code: %v", err)
	}
	if _, err := l.Approve(r.ID, r.Code, strings.Repeat("x", maxName+1)); err == nil {
		t.Error("a name that is too long")
	}
	kept.broken = errors.New("the disk is full")
	if _, err := l.Approve(r.ID, r.Code, ""); err != kept.broken {
		t.Errorf("not saved: %v", err)
	}
	if state, _ := l.Look(Hash(token)); state != IsWaiting {
		t.Errorf("not saved, but %s", state)
	}
	kept.broken = nil
	one, err := l.Approve(r.ID, r.Code, "  My laptop ")
	if err != nil || one.Name != "My laptop" || one.LastAddress != home {
		t.Fatalf("approved: %+v %v", one, err)
	}
	if _, err := l.Approve(r.ID, r.Code, ""); err != ErrEnded {
		t.Errorf("approved twice: %v", err)
	}
	if strings.Contains(string(kept.raw), token) || !strings.Contains(string(kept.raw), Hash(token)) {
		t.Errorf("the store has %s", kept.raw)
	}
	if state, _, second := l.Ask(Hash(token), "", home, home, ""); state != IsApproved || second != "" || len(l.Waiting()) != 0 {
		t.Errorf("approved, but %s", state)
	}
	again, err := New(kept)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := again.Find(Hash(token)); !ok || id != one.ID {
		t.Error("it does not survive a restart")
	}
	*clock = clock.Add(2 * time.Minute)
	l.Used(one.ID, other)
	if got := l.Approved()[0]; got.LastAddress != other || !got.LastSeen.Equal(*clock) {
		t.Errorf("used: %+v", got)
	}
	if gone, err := l.Remove(one.ID); err != nil || gone.Name != "My laptop" {
		t.Errorf("removed: %+v %v", gone, err)
	}
	if _, err := l.Remove(one.ID); err != ErrMissing {
		t.Errorf("removed twice: %v", err)
	}
	if state, _ := l.Look(Hash(token)); state != IsEnded {
		t.Errorf("after the removal: %s", state)
	}
}

func TestRequestsAreFewAndEnd(t *testing.T) {
	l, _, clock := newList(t)
	first, token := ask(t, l, home)
	for range maxOfPlace - 1 {
		ask(t, l, home)
	}
	for range 100 {
		if state, _, token := l.Ask(Hash("x"), "", home, home, ""); state != IsFull || token != "" {
			t.Fatalf("one more of a place: %s", state)
		}
	}
	for i := maxOfPlace; i < maxWaiting; i++ {
		ask(t, l, fmt.Sprint(other, i))
	}
	if state, _, _ := l.Ask(Hash("x"), "", "one", "one", ""); state != IsFull {
		t.Errorf("one more of all: %s", state)
	}
	waiting, codes := l.Waiting(), map[string]bool{}
	for _, r := range waiting {
		codes[r.Code] = true
	}
	if len(codes) != maxWaiting || waiting[0].ID != first.ID {
		t.Errorf("%d codes, and the first is %+v", len(codes), waiting[0])
	}
	// The owner makes room, and that one does not come back with the same token.
	if _, err := l.Refuse(first.ID); err != nil {
		t.Fatal(err)
	}
	if state, _, _ := l.Ask(Hash(token), "", home, home, ""); state != IsRefused || len(l.Waiting()) != maxWaiting-1 {
		t.Errorf("after the refusal: %s", state)
	}
	if _, err := l.Approve(first.ID, first.Code, ""); err != ErrEnded {
		t.Errorf("approved after the refusal: %v", err)
	}
	last, _ := ask(t, l, home)
	*clock = clock.Add(waitLife)
	if _, err := l.Approve(last.ID, last.Code, ""); err != ErrEnded || len(l.Waiting()) != 0 {
		t.Errorf("approved after its time: %v", err)
	}
	if state, _ := l.Look(Hash(token)); state != IsEnded {
		t.Errorf("after all: %s", state)
	}
	for range maxRefused + 20 {
		r, _ := ask(t, l, home)
		if _, err := l.Refuse(r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(l.requests) > maxRefused {
		t.Errorf("%d refused ones are kept", len(l.requests))
	}
}

func TestTheListHasAnEnd(t *testing.T) {
	l, _, _ := newList(t)
	for range most {
		r, _ := ask(t, l, home)
		if _, err := l.Approve(r.ID, r.Code, ""); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := ask(t, l, home)
	if _, err := l.Approve(r.ID, r.Code, ""); err == nil {
		t.Error("one more")
	}
	if err := l.RemoveAll(); err != nil || len(l.Approved())+len(l.Waiting()) != 0 {
		t.Errorf("some are left: %v", err)
	}
}

func TestKindOf(t *testing.T) {
	const webkit = " AppleWebKit/537.36 (KHTML, like Gecko) "
	for agent, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)" + webkit + "Chrome/140.0.0.0 Safari/537.36":                "Chrome on Mac",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)" + webkit + "Version/19.0 Safari/605.1.15":                  "Safari on Mac",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)" + webkit + "Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0":        "Edge on Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X)" + webkit + "CriOS/140.0 Mobile/15E148 Safari/604.1": "Chrome on iPhone",
		"Mozilla/5.0 (Linux; Android 16; K)" + webkit + "Chrome/140.0.0.0 Mobile Safari/537.36":                      "Chrome on Android",
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0":                                     "Firefox on Linux",
		"<script>alert(1)</script>": "Unknown browser",
		"curl/8.9 Linux":            "Browser on Linux",
		"":                          "Unknown browser",
	} {
		if got := KindOf(agent); got != want {
			t.Errorf("%q: %s, want %s", agent, got, want)
		}
	}
}

// Somebody on the same network who asks again and again must not keep the owner out.
func TestReservedPlace(t *testing.T) {
	l, _, clock := newList(t)
	for range maxOfPlace {
		ask(t, l, home)
	}
	word, until := l.Reserve()
	if !until.Equal(clock.Add(waitLife)) {
		t.Errorf("until %v", until)
	}
	for _, wrong := range []string{"", "-", "AAAA-AAAA"} {
		if state, _, _ := l.Ask(Hash("x"), "", home, home, wrong); state != IsFull {
			t.Errorf("%q: %s", wrong, state)
		}
	}
	state, r, token := l.Ask(Hash("x"), "", home, home, strings.ToLower(strings.NewReplacer("-", " ", "O", "0", "I", "1", "B", "8").Replace(word)))
	if state != IsWaiting || token == "" {
		t.Fatalf("with the word: %s", state)
	}
	if _, ok := l.Find(Hash(token)); ok {
		t.Error("the word is an approval")
	}
	if state, _, _ := l.Ask(Hash("y"), "", home, home, word); state != IsFull {
		t.Errorf("the word works twice: %s", state)
	}
	if _, err := l.Approve(r.ID, r.Code, ""); err != nil {
		t.Error(err)
	}
	word, _ = l.Reserve()
	*clock = clock.Add(waitLife)
	for range maxOfPlace {
		ask(t, l, home)
	}
	if state, _, _ := l.Ask(Hash("y"), "", home, home, word); state != IsFull {
		t.Errorf("the word works after its time: %s", state)
	}
}

// The cookie ends by itself, but not a copy of it in an old backup.
func TestApprovalEnds(t *testing.T) {
	l, kept, clock := newList(t)
	r, token := ask(t, l, home)
	one, err := l.Approve(r.ID, r.Code, "")
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(Life - time.Hour)
	if _, ok := l.Find(Hash(token)); !ok {
		t.Error("it ended too early")
	}
	l.Used(one.ID, home)
	*clock = clock.Add(Life - time.Hour)
	if _, ok := l.Find(Hash(token)); !ok {
		t.Error("a visit did not count")
	}
	*clock = clock.Add(time.Hour)
	if _, ok := l.Find(Hash(token)); ok || len(l.Approved()) != 0 {
		t.Error("it did not end")
	}
	again, err := New(kept)
	if err != nil {
		t.Fatal(err)
	}
	again.now = l.now
	if _, ok := again.Find(Hash(token)); ok {
		t.Error("it is back after a restart")
	}
}
