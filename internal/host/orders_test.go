package host

import (
	"context"
	"errors"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func heard(t *testing.T, conn *websocket.Conn) Request {
	t.Helper()
	var r Request
	if err := wsjson.Read(t.Context(), conn, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAgentHearsOfTheOwner(t *testing.T) {
	h, err := NewHub(&fakeMemory{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.SetOwner(Owner{Challenge: "one"})
	conn := dial(t, h)
	if r := heard(t, conn); r.ID != 0 || r.Owner == nil || r.Owner.Challenge != "one" {
		t.Errorf("when it connects: %+v", r)
	}
	h.SetOwner(Owner{Challenge: "one"}) // no news
	h.SetOwner(Owner{Challenge: "two"})
	if r := heard(t, conn); r.Owner == nil || r.Owner.Challenge != "two" {
		t.Errorf("when it changes: %+v", r)
	}
	if r := heard(t, dial(t, h)); r.Owner == nil || r.Owner.Challenge != "two" {
		t.Errorf("the next time: %+v", r)
	}
}

func TestOrderGetsItsAnswerAfterTheNews(t *testing.T) {
	h, err := NewHub(&fakeMemory{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.SetOwner(Owner{Challenge: "one"})
	begun, goOn := make(chan Order), make(chan struct{})
	h.Obey(func(ctx context.Context, o Order) error {
		begun <- o
		<-goOn
		h.SetOwner(Owner{Challenge: "two"})
		return errors.Join(ctx.Err(), errors.New("no"))
	})
	conn := dial(t, h)
	heard(t, conn)
	say := func(o Order) {
		if err := wsjson.Write(t.Context(), conn, Reply{Order: &o}); err != nil {
			t.Fatal(err)
		}
	}
	say(Order{ID: "a", Action: OrderUpdate, Body: "1.0.2"})
	if o := <-begun; o.ID != "a" || o.Body != "1.0.2" {
		t.Errorf("%+v", o)
	}
	say(Order{ID: "b"})
	if r := heard(t, conn); r.OrderDone == nil || r.OrderDone.ID != "b" || r.OrderDone.Error == "" {
		t.Errorf("a second order at the same time: %+v", r)
	}
	close(goOn)
	if r := heard(t, conn); r.Owner == nil || r.Owner.Challenge != "two" {
		t.Errorf("the news: %+v", r)
	}
	if r := heard(t, conn); r.OrderDone == nil || *r.OrderDone != (OrderDone{"a", "no"}) {
		t.Errorf("the answer: %+v", r)
	}
}
