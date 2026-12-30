//go:build !windows

package main

func waits([]string) bool { return false }
