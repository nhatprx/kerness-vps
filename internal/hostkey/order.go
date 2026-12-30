package hostkey

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"vps-control/internal/host"
)

var (
	ErrNotReached = errors.New("The VPS could not be reached, so nothing was changed there. The VPS has to be on, and the service VPS Agent has to run on this computer. Then try again")
	ErrNoAnswer   = errors.New("The VPS did not answer in time. It can have done this all the same, so look at it before you try again")

	errIsKnown = errors.New("the VPS obeys this key already")
)

// Tests can change these.
var (
	lookEvery    = 200 * time.Millisecond
	answerWithin = 30 * time.Second
	newsWithin   = 3 * time.Second
)

// Order gives a signed order to the VPS, and waits until the VPS has answered. Without a deadline in ctx it waits for half a
// minute. Who has just turned the VPS on gives it more: the order waits in its file until the agent has a connection.
func (s Store) Order(ctx context.Context, action, body string) error {
	return s.send(ctx, func() (host.Order, error) {
		owner, err := s.Owner()
		if err != nil {
			return host.Order{}, err
		}
		if owner.HostKey == "" {
			return host.Order{}, ErrNotGiven
		}
		key, err := s.fittingKey(owner)
		if err != nil {
			return host.Order{}, err
		}
		if owner.Challenge == "" {
			return host.Order{}, ErrNotYet
		}
		order := host.Order{ID: rand.Text(), Action: action, Body: body, Challenge: owner.Challenge}
		order.Signature = ed25519.Sign(key, order.SignedText())
		return order, nil
	})
}

// Offer gives the public key to a VPS that has none yet. It does nothing when the VPS obeys this key already.
func (s Store) Offer(ctx context.Context) error {
	err := s.send(ctx, func() (host.Order, error) {
		owner, err := s.Owner()
		if err != nil {
			return host.Order{}, err
		}
		key, err := s.fittingKey(owner)
		if err != nil {
			return host.Order{}, err
		}
		if owner.HostKey != "" {
			return host.Order{}, errIsKnown
		}
		return host.Order{ID: rand.Text(), Action: host.OrderKey, Body: publicOf(key), Challenge: owner.Challenge}, nil
	})
	if errors.Is(err, errIsKnown) {
		return nil
	}
	return err
}

// send writes the order that next makes. While the agent has not taken it, the VPS can begin to ask for another challenge,
// because it has just started. Then next makes a new one.
func (s Store) send(ctx context.Context, next func() (host.Order, error)) (err error) {
	unlock, err := s.lock(ordersLock)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.removeOrders(); err != nil { // of a program that was cut off
		return err
	}
	defer func() {
		if failed := s.removeOrders(); failed != nil {
			err = errors.Join(err, failed)
		}
	}()
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, answerWithin)
		defer cancel()
	}
	order, err := next()
	if err != nil {
		return err
	}
	if err := s.place(order); err != nil {
		return err
	}
	for {
		if answer, isThere := s.answer(order.ID); isThere {
			s.waitForNews(ctx, order.Challenge)
			if answer.Error != "" {
				return errors.New(printable(answer.Error))
			}
			return nil
		}
		if owner, err := s.Owner(); err == nil && owner.Challenge != order.Challenge && s.takeBack() {
			if order, err = next(); err != nil {
				return err
			}
			if err := s.place(order); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			isBack := s.takeBack()
			switch {
			case !errors.Is(ctx.Err(), context.DeadlineExceeded):
				return ctx.Err()
			case isBack:
				return ErrNotReached
			}
			return ErrNoAnswer
		case <-time.After(lookEvery):
		}
	}
}

// place also makes the empty file for the answer, because the agent has no rights to make files on Windows.
func (s Store) place(order host.Order) error {
	raw, err := json.Marshal(order)
	if err == nil && len(raw) > host.MaxOrderBytes {
		err = errors.New("it is too long")
	}
	if err == nil {
		err = s.replace(s.ofAgent(host.AnswerFile), nil, agentWrites)
	}
	if err == nil {
		err = s.replace(s.ofAgent(host.OrderFile), raw, agentTakes)
	}
	if err != nil {
		return fmt.Errorf("Could not give this order to VPS Agent: %w", err)
	}
	return nil
}

// takeBack is false when the agent has taken the order.
func (s Store) takeBack() bool {
	return patiently(func() error { return os.Remove(s.ofAgent(host.OrderFile)) }) == nil
}

// answer waits for a whole file with this ID. What it finds before can be half of one, or for an older order.
func (s Store) answer(id string) (answer host.OrderDone, isThere bool) {
	raw, err := readSmall(s.ofAgent(host.AnswerFile), maxBytes)
	return answer, err == nil && json.Unmarshal(raw, &answer) == nil && answer.ID == id
}

// waitForNews gives the VPS a moment to say what has changed. The next order needs its new challenge, and the next check of a
// password the new hash.
func (s Store) waitForNews(ctx context.Context, challenge string) {
	for end := time.Now().Add(newsWithin); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(lookEvery) {
		if owner, err := s.Owner(); err == nil && owner.Challenge != challenge {
			return
		}
	}
}

// orderFiles are in the folder of the agent only while an order is on its way.
var orderFiles = []string{host.OrderFile, host.OrderFile + newFile, host.AnswerFile, host.AnswerFile + newFile}

// removeOrders leaves nothing behind, because there can be the hash of a password in an order.
func (s Store) removeOrders() error {
	var failed error
	for _, name := range orderFiles {
		failed = errors.Join(failed, remove(s.ofAgent(name)))
	}
	if failed != nil {
		return fmt.Errorf("Could not delete an order to the VPS that is over: %w", failed)
	}
	return nil
}

// cleanOrders is for the start of a program. It leaves the order of another program that waits right now.
func (s Store) cleanOrders() error {
	if !slices.ContainsFunc(orderFiles, func(name string) bool {
		_, err := os.Lstat(s.ofAgent(name))
		return !errors.Is(err, fs.ErrNotExist)
	}) {
		return nil
	}
	if err := makeFolder(s.Folder); err != nil {
		return err
	}
	unlock, err := tryLock(s.own(ordersLock))
	if errors.Is(err, errLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	return s.removeOrders()
}

// printable is for a text from the VPS, which must not control the terminal of an administrator.
func printable(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, text)
	return fmt.Sprintf("%.500s", text)
}
