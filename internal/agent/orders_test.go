package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/host"
)

func quickOrders(t *testing.T) {
	every, within := orderEvery, orderWithin
	orderEvery, orderWithin = 5*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { orderEvery, orderWithin = every, within })
}

// withLetters is an agent with the files that an installer makes.
func withLetters(t *testing.T) *Agent {
	t.Helper()
	dir := t.TempDir()
	for _, name := range host.FileNames() {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := New(Settings{VMName: "vps", LimitCPU: 8, LimitMemoryGB: 32}, &fakeVM{}, brokenSensors{})
	a.Files = host.Folder(dir)
	return a
}

func passing(t *testing.T, a *Agent) {
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { a.passOrders(ctx) })
	t.Cleanup(func() { cancel(); running.Wait() })
}

func answerTo(t *testing.T, a *Agent, id string) host.OrderDone {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if d, err := a.Files.Answer(id); err == nil && d != nil {
			return *d
		}
	}
	t.Fatalf("no answer to %s", id)
	return host.OrderDone{}
}

func TestOrderGoesToTheVPSAndTheAnswerComesBack(t *testing.T) {
	quickOrders(t)
	a := withLetters(t)
	passing(t, a)
	tell, told := talk(t, a)
	next(t, told) // the greeting
	tell(`{"id":0,"owner":{"passwordHash":"h","hostKey":"k","challenge":"c","version":"1.0.1"}}`)
	order := host.Order{ID: "7", Action: host.OrderUpdate, Body: "1.0.2", Challenge: "c", Signature: []byte("signature")}
	if err := a.Files.PutOrder(order); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(next(t, told)["order"])
	if want, _ := json.Marshal(order); !jsonEqual(got, want) {
		t.Errorf("%s, want %s", got, want)
	}
	if o, err := a.Files.Owner(); err != nil || o != (host.Owner{PasswordHash: "h", HostKey: "k", Challenge: "c", Version: "1.0.1"}) {
		t.Errorf("%+v, %v", o, err)
	}
	tell(`{"id":0,"orderDone":{"id":"7","error":"no"}}`)
	if d := answerTo(t, a, "7"); d.Error != "no" {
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

func TestOrderThatCannotBePassedOn(t *testing.T) {
	quickOrders(t)
	a := withLetters(t)
	passing(t, a)
	put := func(id string) {
		if err := a.Files.PutOrder(host.Order{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	put("off")
	if d := answerTo(t, a, "off"); d.Error != noVPS {
		t.Errorf("without a connection: %+v", d)
	}
	_, told := talk(t, a)
	next(t, told)
	put("old")
	if d := answerTo(t, a, "old"); d.Error != oldVPS {
		t.Errorf("a VPS that has not said that it takes orders: %+v", d)
	}
	select {
	case r := <-told:
		t.Errorf("it got %v", r)
	default:
	}
}

// Otherwise an order that nobody took would be carried out when the VPS comes back days later.
func TestOldOrderIsNotPassedOn(t *testing.T) {
	quickOrders(t)
	a := withLetters(t)
	tell, told := talk(t, a)
	next(t, told)
	tell(`{"id":0,"owner":{"challenge":"c"}}`)
	if err := a.Files.PutOrder(host.Order{ID: "1"}); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-2 * orderLife)
	if err := os.Chtimes(filepath.Join(string(a.Files), "order.json"), before, before); err != nil {
		t.Fatal(err)
	}
	passing(t, a)
	if d := answerTo(t, a, "1"); d.Error != oldNote {
		t.Errorf("%+v", d)
	}
}

// A VPS that was taken over can only fill its own files, and not quickly.
func TestTooManyLettersHaveToWait(t *testing.T) {
	most, in := mostLetters, lettersIn
	mostLetters, lettersIn = 2, time.Hour
	t.Cleanup(func() { mostLetters, lettersIn = most, in })
	a := withLetters(t)
	ctx, cancel := context.WithCancel(t.Context())
	for _, challenge := range []string{"1", "2"} {
		a.receive(ctx, host.Request{Owner: &host.Owner{Challenge: challenge}}, nil)
	}
	time.AfterFunc(20*time.Millisecond, cancel)
	a.receive(ctx, host.Request{Owner: &host.Owner{Challenge: "3"}}, nil)
	if o, err := a.Files.Owner(); err != nil || o.Challenge != "2" {
		t.Errorf("%+v, %v", o, err)
	}
	if err := a.Files.SaveOwner(host.Owner{Version: strings.Repeat("x", 20<<10)}); err == nil {
		t.Error("saved far more than an owner needs")
	}
}
