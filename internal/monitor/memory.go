package monitor

import (
	"fmt"
	"time"

	"vps-control/internal/system"
)

const (
	// On Windows the VPS always has about 20% more than it uses, and gets the next part a moment after it needs it. So it is
	// often quite full while all is well. Above this, and for longer than such a moment, Windows has nothing to give.
	fullWhileGrowing = 92
	// Programs notice when this part of the time is lost.
	muchWaiting = 10
	swapIsFull  = 80
	shortHold   = time.Minute
)

// checkMemory compares with the memory that the VPS has now, because that is what can run out.
func (m *Monitor) checkMemory(now system.Metrics, limit float64, hold time.Duration) {
	message := fmt.Sprintf("VPS RAM above %.0f%%", limit)
	if now.CanGrow() {
		limit = max(limit, fullWhileGrowing)
		message = "The VPS uses nearly all RAM that it has now, and gets no more, although it may. The computer that runs it has none to spare"
	}
	m.check("mem", now.MemPercent() >= limit, hold, message)
	// These come later than the first one, but then it is urgent.
	isOut := now.SwapTotal > 0 && now.SwapPercent() >= swapIsFull && now.MemPercent() >= swapIsFull
	m.check("mem-out", isOut || now.MemWaiting >= muchWaiting, shortHold, "The VPS runs out of RAM. Its programs already wait for it. Stop something, or give the VPS more RAM")
}
