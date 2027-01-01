package domains

import (
	"context"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"vps-control/internal/handover"
	"vps-control/internal/project"
	"vps-control/internal/traffic"
)

// Visitors of projects and functions come through the proxy that counts them, see internal/traffic. When it does not answer for a while,
// the rules at Cloudflare lead around it, and back when it works again. Changing the rules interrupts nobody, and what
// they lead to is there before and after the change.

const (
	// A new version of the proxy, or one that restarts, is back long before that.
	proxyFailures = 3
	// One that falls over again and again shall not move the visitors each time.
	proxySuccesses = 20
	proxyWithin    = 5 * time.Second
)

type counting struct {
	answers func(socket string) bool // nil when nothing counts
	exists  func(socket string) bool

	mu       sync.Mutex
	hasBegun bool
	works    bool
	inARow   int  // checks that say something else than works
	isLost   bool // and the owner knows
}

// CountRequests has visitors of projects and functions come through the proxy as long as it works. It comes before the first use.
func (m *Manager) CountRequests() {
	m.counting.answers = handover.Answers
	m.counting.exists = func(socket string) bool {
		info, err := os.Lstat(socket)
		return err == nil && info.Mode()&fs.ModeSocket != 0
	}
}

func (c *counting) isOn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.works
}

// look asks the proxy for each port that projects and functions have open. That alone starts no function. At the first time, one answer decides.
func (c *counting) look(s settings) {
	if c.answers == nil {
		return
	}
	works := c.answers(traffic.Ready)
	for _, d := range s.Domains {
		if name, port := d.door(); d.hasDoor() && works && c.exists(project.WebSocket(name, port)) {
			works = c.answers(traffic.Socket(name, port))
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if works == c.works {
		c.inARow, c.hasBegun = 0, true
		return
	}
	c.inARow++
	if need := map[bool]int{true: proxySuccesses, false: proxyFailures}[works]; !c.hasBegun || c.inARow >= need {
		c.works, c.inARow, c.hasBegun = works, 0, true
	}
}

// Way is the socket for the visitors of a port who come through a tunnel inside the project. Until the first look, the
// proxy counts as there: each change of the way touches the project.
func (m *Manager) Way(name string, port int) string {
	c := &m.counting
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.works || !c.hasBegun && c.answers != nil {
		return traffic.Socket(name, port)
	}
	return project.WebSocket(name, port)
}

func (m *Manager) mustSwitch(s settings) bool {
	return s.Tunnel != "" && slices.ContainsFunc(s.Domains, Domain.hasDoor) && s.Counted != m.counting.isOn()
}

// setCounted remembers what the rules at Cloudflare are.
func (m *Manager) setCounted(isCounted bool) error {
	s := m.current()
	if s.Counted == isCounted {
		return nil
	}
	s.Counted = isCounted
	m.mu.Lock()
	checked, failures := m.checked, m.failures
	m.mu.Unlock()
	if err := m.keep(s); err != nil {
		return err
	}
	m.mu.Lock()
	m.checked, m.failures = checked, failures
	m.mu.Unlock()
	wasLost := m.counting.isLost // only route comes here, one at a time
	m.counting.isLost = !isCounted
	switch {
	case !isCounted:
		m.notice("Requests to instances are not counted right now, because vps-control-traffic.service does not answer. The websites go on without it", false)
	case wasLost:
		m.notice("Requests to instances are counted again", true)
	}
	return nil
}

// awaitProxy waits until the proxy has seen new ports, so that no visitor comes before that.
func (m *Manager) awaitProxy(ctx context.Context, name string, ports []int) {
	if !m.counting.isOn() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, proxyWithin)
	defer cancel()
	for _, port := range ports {
		for m.counting.exists(project.WebSocket(name, port)) && !m.counting.answers(traffic.Socket(name, port)) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}
