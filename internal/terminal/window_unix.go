//go:build !windows

package terminal

func (s *Screen) setUp() bool { return true }

// ownsWindow is false, because the terminal of a double click stays open.
func ownsWindow() bool { return false }
