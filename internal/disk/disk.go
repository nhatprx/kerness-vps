// Package disk asks the system about its disks. The VPS runs Linux, and tests also run on macOS. Elsewhere the programs
// that share code with it still have to compile, so there everything here is an error.
package disk

// Space is in bytes. Like in df, blocks reserved for root count as neither used nor available.
type Space struct{ Used, Available uint64 }
