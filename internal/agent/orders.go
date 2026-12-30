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
	orderEvery = 200 * time.Millisecond
	// orderLife is short, so that nothing from a program that was cut off, such as a new password, is obeyed later by surprise.
	orderLife = time.Minute
	// A VPS that was taken over must not keep the disk of this computer busy.
	mostLetters = 60
	lettersIn   = time.Minute
)

const (
	lostOrder = "The connection to the VPS broke. It can have done this all the same, so look at it before you try again"
	oldOrder  = "This was left lying for more than a minute, so the VPS has not got it. Try again"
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
		a.send, a.challenge = send, r.Owner.Challenge
		a.mu.Unlock()
	}
	if r.OrderDone != nil {
		a.logNew("Could not save the answer to an order", a.Files.PutAnswer(*r.OrderDone))
	}
}

// passOrders brings the orders of the administrator to the VPS until ctx ends.
func (a *Agent) passOrders(ctx context.Context) {
	a.logNew("Could not repair what the VPS said about its owner", a.Files.Repair())
	tick := time.NewTicker(orderEvery)
	defer tick.Stop()
	for {
		a.logNew("Could not pass an order on", a.passOrder())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// passOrder leaves the order where it is while there is no connection, and while it is signed with an old challenge, which
// the VPS would refuse. Who waits for the answer takes it back then, or signs it again.
func (a *Agent) passOrder() error {
	order, at, err := a.Files.Order()
	if err != nil || order == nil {
		return err
	}
	a.mu.Lock()
	send, challenge := a.send, a.challenge
	a.mu.Unlock()
	if send == nil || order.Challenge != challenge {
		return nil
	}
	if err := a.Files.RemoveOrder(); err != nil {
		return err // and so it is not sent, or it would be sent again and again
	}
	problem := lostOrder
	if time.Since(at).Abs() > orderLife {
		problem = oldOrder
	} else if send(*order) == nil {
		return nil
	}
	return a.Files.PutAnswer(host.OrderDone{ID: order.ID, Error: problem})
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
