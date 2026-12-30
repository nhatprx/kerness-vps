//go:build !windows

package main

import (
	"errors"
	"strconv"
	"strings"
)

// What the programs of macOS say. The Mach calls behind them need C, which our programs are built without. This is apart from
// sensors_darwin.go because the tests run on Linux too.

// macCPU reads the last line of iostat, which is about the time since the one before. The numbers have three places each, and
// stick together when one is 100.
func macCPU(said string) (percent float64, err error) {
	lines := strings.Split(strings.TrimRight(said, "\n"), "\n")
	end := -1
	for _, line := range lines {
		if at := strings.Index(line, "us sy id"); at >= 0 {
			end = at + len("us sy id")
		}
	}
	last := lines[len(lines)-1]
	if end < 3 || len(last) < end {
		return 0, errors.New("Could not read the CPU: iostat says something else")
	}
	idle, err := strconv.ParseFloat(strings.TrimSpace(last[end-3:end]), 64)
	if err != nil || idle < 0 || idle > 100 {
		return 0, errors.New("Could not read the CPU: iostat says something else")
	}
	return 100 - idle, nil
}

// macMemory is what vm_stat says that programs and macOS itself hold, counted as Activity Monitor does it. Files that are only
// kept in case somebody wants them again are not in it.
func macMemory(said string) (used uint64, err error) {
	_, rest, _ := strings.Cut(said, "page size of ")
	size, _, _ := strings.Cut(rest, " ")
	page, err := strconv.ParseUint(size, 10, 64)
	pages := map[string]uint64{}
	for line := range strings.Lines(said) {
		if name, value, ok := strings.Cut(line, ":"); ok {
			if n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64); err == nil {
				pages[name] = n
			}
		}
	}
	programs, wired := pages["Anonymous pages"], pages["Pages wired down"]
	if err != nil || programs == 0 || wired == 0 {
		return 0, errors.New("Could not read the memory: vm_stat says something else")
	}
	return (programs - min(programs, pages["Pages purgeable"]) + wired + pages["Pages occupied by compressor"]) * page, nil
}
