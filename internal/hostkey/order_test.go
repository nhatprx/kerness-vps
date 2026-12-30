package hostkey

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"vps-control/internal/host"
)

func quickly(t *testing.T) {
	oldLook, oldAnswer, oldNews, oldLock := lookEvery, answerWithin, newsWithin, lockWithin
	lookEvery, answerWithin, newsWithin, lockWithin = 20*time.Millisecond, 700*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { lookEvery, answerWithin, newsWithin, lockWithin = oldLook, oldAnswer, oldNews, oldLock })
}

// agent takes orders until the test ends. work writes the answer, if there is one.
func agent(t *testing.T, s Store, work func(host.Order)) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
			raw, err := readSmall(s.ofAgent(host.OrderFile), host.MaxOrderBytes)
			if err != nil {
				continue
			}
			var o host.Order
			if err := json.Unmarshal(raw, &o); err != nil {
				t.Errorf("an order that is not whole: %v", err)
			}
			onlyAgent(t, s.ofAgent(host.OrderFile))
			if remove(s.ofAgent(host.OrderFile)) == nil {
				work(o)
			}
		}
	}()
}

// say writes into the file that is there, as the agent does without the right to make one.
func (s Store) say(t *testing.T, text string) {
	file, err := os.OpenFile(s.ofAgent(host.AnswerFile), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Errorf("no file for the answer: %v", err)
		return
	}
	defer file.Close()
	_, _ = file.WriteString(text)
}

func answerTo(o host.Order, failed string) string {
	raw, _ := json.Marshal(host.OrderDone{ID: o.ID, Error: failed})
	return string(raw)
}

func nothingLeft(t *testing.T, s Store) {
	t.Helper()
	for _, name := range orderFiles {
		if exists(s.ofAgent(name)) {
			t.Errorf("%s is still there", name)
		}
	}
}

func ready(t *testing.T) (s Store, owner host.Owner) {
	quickly(t)
	s = newStore(t)
	owner = host.Owner{HostKey: made(t, s), Challenge: "first"}
	s.tell(t, owner)
	return s, owner
}

func isSigned(t *testing.T, o host.Order, line string) bool {
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		t.Error(err)
		return false
	}
	return o.IsSignedBy(public.(ssh.CryptoPublicKey).CryptoPublicKey().(ed25519.PublicKey))
}

func TestOrder(t *testing.T) {
	s, owner := ready(t)
	ids := map[string]bool{}
	agent(t, s, func(o host.Order) {
		if o.Action != host.OrderUpdate || o.Body != "1.0.2" || o.Challenge != "first" || !isSigned(t, o, owner.HostKey) || len(o.ID) < 20 || ids[o.ID] {
			t.Errorf("a wrong order: %+v", o)
		}
		ids[o.ID] = true
		s.say(t, answerTo(host.Order{ID: "older"}, "from another order"))
		time.Sleep(3 * lookEvery)
		s.say(t, answerTo(o, "")[:12]) // half of it
		time.Sleep(3 * lookEvery)
		s.say(t, answerTo(o, ""))
	})
	for range 2 {
		check(t, s.Order(t.Context(), host.OrderUpdate, "1.0.2"))
		nothingLeft(t, s)
	}
	if len(ids) != 2 {
		t.Fatalf("%d orders", len(ids))
	}
}

func TestOrderRefused(t *testing.T) {
	s, _ := ready(t)
	agent(t, s, func(o host.Order) { s.say(t, answerTo(o, "No\x1b[2J\nway")) })
	if err := s.Order(t.Context(), host.OrderPassword, "hash"); err == nil || err.Error() != "No [2J way" {
		t.Fatalf("%q", err)
	}
	nothingLeft(t, s)
}

func TestNobodyAnswers(t *testing.T) {
	s, _ := ready(t)
	if err := s.Order(t.Context(), host.OrderPassword, "hash"); err != ErrNotReached {
		t.Fatalf("without an agent: %v", err)
	}
	nothingLeft(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	if err := s.Order(ctx, host.OrderPassword, "hash"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ctrl+C: %v", err)
	}
	nothingLeft(t, s)
	agent(t, s, func(o host.Order) { s.say(t, answerTo(host.Order{ID: "older"}, "")) })
	if err := s.Order(t.Context(), host.OrderPassword, "hash"); err != ErrNoAnswer {
		t.Fatalf("only the answer to another order: %v", err)
	}
	nothingLeft(t, s)
}

// A VPS that has just started asks for another challenge than the one from before.
func TestNewChallenge(t *testing.T) {
	s, owner := ready(t)
	answerWithin = 10 * time.Second // nothing here may fail because the computer is slow
	result := make(chan error, 1)
	go func() { result <- s.Order(t.Context(), host.OrderUpdate, "1") }()
	for !exists(s.ofAgent(host.OrderFile)) {
		time.Sleep(time.Millisecond)
	}
	owner.Challenge = "second"
	s.tell(t, owner)
	time.Sleep(5 * lookEvery)
	agent(t, s, func(o host.Order) {
		if o.Challenge != "second" || !isSigned(t, o, owner.HostKey) {
			t.Errorf("signed %s", o.Challenge)
		}
		s.say(t, answerTo(o, ""))
	})
	check(t, <-result)
}

// Who gives a second order right away must not use the same challenge again.
func TestWaitsForNews(t *testing.T) {
	s, owner := ready(t)
	newsWithin = 5 * time.Second
	agent(t, s, func(o host.Order) {
		s.say(t, answerTo(o, ""))
		time.Sleep(5 * lookEvery)
		owner.Challenge = "second"
		s.tell(t, owner)
	})
	check(t, s.Order(t.Context(), host.OrderUpdate, "1"))
	if got, err := s.Owner(); err != nil || got.Challenge != "second" {
		t.Fatal(got, err)
	}
}

func TestOneOrderAtATime(t *testing.T) {
	s, _ := ready(t)
	first := make(chan error, 1)
	go func() { first <- s.Order(t.Context(), host.OrderUpdate, "1") }()
	for !exists(s.ofAgent(host.OrderFile)) {
		time.Sleep(time.Millisecond)
	}
	if err := s.Order(t.Context(), host.OrderUpdate, "2"); err != errLocked {
		t.Errorf("a second order: %v", err)
	}
	if _, err := s.Find(nil); err != nil || !exists(s.ofAgent(host.OrderFile)) {
		t.Errorf("Find has taken the order of another program away: %v", err)
	}
	<-first
}

// A program that was killed leaves the hash of a password in its order.
func TestOrderOfDeadProgram(t *testing.T) {
	s, _ := ready(t)
	for _, name := range orderFiles {
		check(t, os.WriteFile(s.ofAgent(name), []byte("old"), 0o600))
	}
	if _, err := s.Find(nil); err != nil {
		t.Fatal(err)
	}
	nothingLeft(t, s)
	check(t, os.WriteFile(s.ofAgent(host.OrderFile+newFile), []byte("old"), 0o600))
	s.tell(t, host.Owner{})
	if err := s.Order(t.Context(), host.OrderUpdate, "1"); err != ErrNotGiven {
		t.Fatal(err)
	}
	nothingLeft(t, s)
}

func TestOffer(t *testing.T) {
	s, owner := ready(t)
	check(t, s.Offer(t.Context())) // the VPS has it already, so there is no order
	s.tell(t, host.Owner{HostKey: made(t, newStore(t)), Challenge: "first"})
	if err := s.Offer(t.Context()); !errors.Is(err, ErrOtherKey) {
		t.Fatal(err)
	}
	s.tell(t, host.Owner{Challenge: "first"})
	agent(t, s, func(o host.Order) {
		if o.Action != host.OrderKey || o.Body != owner.HostKey || o.Signature != nil {
			t.Errorf("%+v", o)
		}
		s.tell(t, owner) // the agent can hear of the new key before the order is answered
		s.say(t, answerTo(o, ""))
	})
	check(t, s.Offer(t.Context()))
	nothingLeft(t, s)
	check(t, os.Remove(s.ofAgent(host.OwnerFile)))
	if err := s.Offer(t.Context()); !errors.Is(err, ErrNotYet) {
		t.Fatal(err)
	}
	if err := s.Order(t.Context(), host.OrderUpdate, "1"); !errors.Is(err, ErrNotYet) {
		t.Fatal(err)
	}
}

func TestOrderTooLong(t *testing.T) {
	s, _ := ready(t)
	if err := s.Order(t.Context(), host.OrderPassword, strings.Repeat("x", host.MaxOrderBytes)); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatal(err)
	}
	nothingLeft(t, s)
}
