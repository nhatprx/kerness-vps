package agent

import (
	"context"
	"log"
	"time"

	"vps-control/internal/host"
)

// The agent only carries letters between the VPS and the programs of the administrator on this computer, see host.Folder.
// It checks nothing in them, because nobody should have to trust it: an order counts for the VPS by its signature. An agent
// that was taken over reads the hash of the dashboard's password, can hold letters back, and can tell this computer a wrong
// password, key or version. It cannot make an order or use one again. The one exception is a VPS that has no key yet, where
// the first one wins: until "vps" has offered its own, such an agent could offer another. That gives it no way into the
// dashboard, which needs the key file of a device too, and the VPS writes it into its history.

// Tests can change these.
var (
	orderEvery  = 500 * time.Millisecond
	orderWithin = 15 * time.Second // the dashboard may just be starting
	// orderLife is short, so that no order from last week is obeyed when the VPS comes back. An administrator who waited for
	// the answer has long seen that there was none.
	orderLife = time.Minute
	// A VPS that was taken over must not keep the disk of this computer busy.
	mostLetters = 60
	lettersIn   = time.Minute
)

const (
	noVPS   = "The VPS does not answer. It may be off, or still starting. Try again in a minute"
	oldVPS  = "The VPS is from before version 1.0.1, and cannot take orders yet. Update it on the page Settings of the dashboard first"
	oldNote = "This order was left lying for too long, so it was not carried out. Try again"
)

// receive takes what the VPS tells on its own. It is only for the goroutine that reads, so that nothing is overtaken: the
// administrator sees an answer only after the news that came before it.
func (a *Agent) receive(ctx context.Context, r host.Request, send func(host.Order) error) {
	if a.Files == "" {
		return
	}
	if now := time.Now(); now.Sub(a.lettersSince) > lettersIn {
		a.letters, a.lettersSince = 0, now
	}
	if a.letters++; a.letters > mostLetters { // the VPS has to wait too, because nothing else is read meanwhile
		select {
		case <-ctx.Done():
			return
		case <-time.After(lettersIn / time.Duration(mostLetters)):
		}
	}
	if r.Owner != nil {
		a.logNew("Could not save what the VPS says about its owner", a.Files.SaveOwner(*r.Owner))
		a.mu.Lock()
		a.send = send
		a.mu.Unlock()
	}
	if r.OrderDone != nil {
		a.logNew("Could not save the answer to an order", a.Files.PutAnswer(*r.OrderDone))
	}
}

// passOrders brings the orders of the administrator to the VPS until ctx ends.
func (a *Agent) passOrders(ctx context.Context) {
	tick := time.NewTicker(orderEvery)
	defer tick.Stop()
	for {
		order, at, err := a.Files.TakeOrder()
		a.logNew("Could not read an order", err)
		if order != nil {
			if problem := a.pass(ctx, *order, at); problem != "" {
				a.logNew("Could not save the answer to an order", a.Files.PutAnswer(host.OrderDone{ID: order.ID, Error: problem}))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *Agent) pass(ctx context.Context, order host.Order, at time.Time) (problem string) {
	if time.Since(at).Abs() > orderLife {
		return oldNote
	}
	for end := time.Now().Add(orderWithin); ; {
		a.mu.Lock()
		send, isConnected := a.send, a.isConnected
		a.mu.Unlock()
		if send != nil && send(order) == nil {
			return ""
		}
		if ctx.Err() != nil || time.Now().After(end) {
			if isConnected && send == nil {
				return oldVPS
			}
			return noVPS
		}
		select {
		case <-ctx.Done():
		case <-time.After(orderEvery):
		}
	}
}

// logNew writes an error once, and not every second.
func (a *Agent) logNew(what string, err error) {
	if err == nil {
		return
	}
	text := what + ": " + err.Error()
	a.mu.Lock()
	defer a.mu.Unlock()
	if text != a.lastProblem {
		log.Print(text)
		a.lastProblem = text
	}
}
