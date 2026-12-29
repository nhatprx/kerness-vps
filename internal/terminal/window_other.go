//go:build !windows

package terminal

func (s *Screen) setUp() bool { return true }
