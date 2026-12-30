package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	"vps-control/internal/host"
	"vps-control/internal/hostkey"
)

func quickOrders(t *testing.T) {
	every := orderEvery
	orderEvery = 5 * time.Millisecond
	t.Cleanup(func() { orderEvery = every })
}

func withFiles(t *testing.T) *Agent {
	t.Helper()
	a := New(Settings{VMName: "vps", LimitCPU: 8, LimitMemoryGB: 32}, &fakeVM{}, brokenSensors{})
	a.Files = host.Folder(t.TempDir())
	return a
}

func passing(t *testing.T, a *Agent) {
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { a.passOrders(ctx) })
	t.Cleanup(func() { cancel(); running.Wait() })
}

func (a *Agent) file(name string) string { return filepath.Join(string(a.Files), name) }

// put leaves an order as internal/hostkey does it.
func put(t *testing.T, a *Agent, order host.Order) {
	t.Helper()
	raw, err := json.Marshal(order)
	if err := errors.Join(err, os.WriteFile(a.file(host.AnswerFile), nil, 0o600), os.WriteFile(a.file("whole"), raw, 0o600), os.Rename(a.file("whole"), a.file(host.OrderFile))); err != nil {
		t.Fatal(err)
	}
}

func isLeft(a *Agent) bool {
	_, err := os.Lstat(a.file(host.OrderFile))
	return err == nil
}

func answer(t *testing.T, a *Agent) (d host.OrderDone) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if raw, err := os.ReadFile(a.file(host.AnswerFile)); err == nil && json.Unmarshal(raw, &d) == nil {
			return d
		}
	}
	t.Fatal("no answer")
	return d
}

func nothingNew(t *testing.T, told <-chan map[string]any) {
	t.Helper()
	select {
	case r := <-told:
		t.Errorf("the VPS got %v", r)
	case <-time.After(20 * orderEvery):
	}
}

func TestOrderGoesToTheVPSAndTheAnswerComesBack(t *testing.T) {
	quickOrders(t)
	a := withFiles(t)
	passing(t, a)
	order := host.Order{ID: "7", Action: host.OrderUpdate, Body: "1.0.2", Challenge: "c", Signature: []byte("signature")}
	put(t, a, order)
	time.Sleep(5 * orderEvery)
	tell, told := talk(t, a)
	next(t, told) // the greeting
	nothingNew(t, told)
	if !isLeft(a) {
		t.Fatal("took an order before there was somebody to give it to")
	}
	tell(`{"id":0,"owner":{"challenge":"another"}}`)
	nothingNew(t, told) // the VPS would refuse it, and who waits is about to sign it again
	if !isLeft(a) {
		t.Fatal("took an order that the VPS would refuse")
	}
	tell(`{"id":0,"owner":{"passwordHash":"h","hostKey":"k","challenge":"c","version":"1.0.1"}}`)
	got, _ := json.Marshal(next(t, told)["order"])
	if want, _ := json.Marshal(order); !jsonEqual(got, want) {
		t.Errorf("%s, want %s", got, want)
	}
	if isLeft(a) {
		t.Error("the order is still there")
	}
	var o host.Owner
	if raw, err := os.ReadFile(a.file(host.OwnerFile)); err != nil || json.Unmarshal(raw, &o) != nil || o != (host.Owner{PasswordHash: "h", HostKey: "k", Challenge: "c", Version: "1.0.1"}) {
		t.Errorf("%+v, %v", o, err)
	}
	tell(`{"id":0,"orderDone":{"id":"7","error":"no"}}`)
	if d := answer(t, a); d != (host.OrderDone{ID: "7", Error: "no"}) {
		t.Errorf("%+v", d)
	}
	// It has said nothing else: an answer to these would only confuse the VPS.
	tell(`{"id":9}`)
	if r := next(t, told); r["id"] != 9.0 {
		t.Errorf("%v", r)
	}
}

func jsonEqual(a, b []byte) bool {
	var one, other map[string]any
	return json.Unmarshal(a, &one) == nil && json.Unmarshal(b, &other) == nil && len(one) == len(other) && one["signature"] == other["signature"] && one["body"] == other["body"]
}

// What a program that was cut off has left must not change the password by surprise, when the VPS comes back later.
func TestOldOrderIsNotPassedOn(t *testing.T) {
	quickOrders(t)
	a := withFiles(t)
	tell, told := talk(t, a)
	next(t, told)
	tell(`{"id":0,"owner":{"challenge":"c"}}`)
	put(t, a, host.Order{ID: "1", Challenge: "c"})
	before := time.Now().Add(-2 * orderLife)
	if err := os.Chtimes(a.file(host.OrderFile), before, before); err != nil {
		t.Fatal(err)
	}
	passing(t, a)
	if d := answer(t, a); d.Error != oldOrder {
		t.Errorf("%+v", d)
	}
	nothingNew(t, told)
	if isLeft(a) {
		t.Error("the order is still there")
	}
}

// Or it would be sent again and again.
func TestOrderThatCannotBeDeletedIsNotSent(t *testing.T) {
	a := withFiles(t)
	sent := false
	a.send, a.challenge = func(host.Order) error { sent = true; return nil }, "c"
	put(t, a, host.Order{ID: "1", Challenge: "c"})
	forbidDelete(t, a.file(host.OrderFile))
	if err := a.passOrder(); err == nil || sent {
		t.Errorf("%v, sent: %v", err, sent)
	}
}

// A VPS that was taken over can only fill its own files, and not quickly.
func TestTooManyLettersHaveToWait(t *testing.T) {
	most, in := mostLetters, lettersIn
	mostLetters, lettersIn = 2, time.Hour
	t.Cleanup(func() { mostLetters, lettersIn = most, in })
	a := withFiles(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	for _, challenge := range []string{"1", "2", "3"} {
		a.receive(ctx, host.Request{Owner: &host.Owner{Challenge: challenge}}, nil)
	}
	if a.challenge != "2" {
		t.Errorf("took %q", a.challenge)
	}
}

// The real program of the administrator, the real agent and the real connection. Only the VPS behind it is small.
func TestOrdersOfTheAdministrator(t *testing.T) {
	a := withFiles(t)
	passing(t, a)
	store := hostkey.Store{Folder: filepath.Join(t.TempDir(), "own"), Agent: string(a.Files)}
	line, err := store.Make()
	if err != nil {
		t.Fatal(err)
	}

	hub, err := host.NewHub(noMemory{}, func(string, bool) {})
	if err != nil {
		t.Fatal(err)
	}
	owner := host.Owner{Challenge: "1", Version: "1.0.1"}
	hub.SetOwner(owner)
	hub.Obey(func(_ context.Context, o host.Order) error {
		if o.Challenge != owner.Challenge {
			return errors.New("used")
		}
		switch o.Action {
		case host.OrderKey:
			owner.HostKey = o.Body
		case host.OrderPassword:
			public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(owner.HostKey))
			if err != nil || !o.IsSignedBy(public.(ssh.CryptoPublicKey).CryptoPublicKey().(ed25519.PublicKey)) {
				return errors.New("not signed")
			}
			owner.PasswordHash = o.Body
		default:
			return errors.New("Not\x1b[2J today")
		}
		owner.Challenge += "+"
		hub.SetOwner(owner)
		return nil
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, err := websocket.Accept(w, r, nil); err == nil {
			hub.Serve(r.Context(), conn)
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	conn, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var running sync.WaitGroup
	running.Go(func() { _ = a.Serve(ctx, conn) })
	t.Cleanup(func() { cancel(); running.Wait() })

	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := store.Owner(); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	if err := store.Offer(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"hash one", "hash two"} { // the second needs the challenge from after the first
		if err := store.Order(t.Context(), host.OrderPassword, hash); err != nil {
			t.Fatal(err)
		}
		if got, err := store.Owner(); err != nil || got.HostKey != line || got.PasswordHash != hash {
			t.Errorf("%+v, %v", got, err)
		}
	}
	if err := store.Order(t.Context(), host.OrderUpdate, "1.0.2"); err == nil || err.Error() != "Not [2J today" {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(a.file(host.AnswerFile)); isLeft(a) || err == nil {
		t.Error("something is left of the orders")
	}
}

type noMemory struct{}

func (noMemory) Host(any) error    { return nil }
func (noMemory) SetHost(any) error { return nil }
