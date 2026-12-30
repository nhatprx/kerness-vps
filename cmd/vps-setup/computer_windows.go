package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// computer is how this PC was before setup changed it. Setup writes it before its first change, and versions before
// December 2026 did not have it.
type computer struct {
	HyperVWasOn    bool   `json:"hyperVWasOn"`
	PowerScheme    string `json:"powerScheme"`    // a GUID
	SleepAfter     uint32 `json:"sleepAfter"`     // seconds, with a power cable. 0 is never
	HibernateAfter uint32 `json:"hibernateAfter"` // the same
}

func (in installer) computerFile() string { return filepath.Join(in.dir, "computer.json") }

// recordComputer writes only once, and only on a computer that has nothing of ours: later, or after a version that did not
// write it down, Hyper-V and the sleep settings can be as setup has made them.
func (in installer) recordComputer(ctx context.Context, f facts) error {
	if exists(in.computerFile()) {
		return nil
	}
	if hasTraces, err := in.hasTraces(ctx); hasTraces || err != nil {
		return err
	}
	scheme, err := in.pc.sleep.scheme()
	if err != nil {
		return nil // the removal asks, as after older versions
	}
	c := computer{HyperVWasOn: f.HyperV || isOn(f.Feature), PowerScheme: strings.Trim(scheme, "{}")}
	for into, id := range map[*uint32]setting{&c.SleepAfter: sleepAfter, &c.HibernateAfter: hibernateAfter} {
		if seconds, err := in.pc.sleep.read(scheme, id); err == nil { // otherwise there is nothing to put back
			*into = seconds
		}
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return replaceFile(in.computerFile(), raw)
}

// isOn is also true when only the restart is missing.
func isOn(feature string) bool { return feature == "Enabled" || feature == "EnablePending" }

// hasTraces is about what an installation leaves. VPS Connect alone changes no settings.
func (in installer) hasTraces(ctx context.Context) (bool, error) {
	entries, err := os.ReadDir(in.dir)
	if err != nil {
		return false, err
	}
	hasEntry, err := in.pc.machine.has(appsKey)
	if err != nil {
		return false, err
	}
	isOurs := func(e os.DirEntry) bool {
		// The first is for one that was cut off right here. The questions of the setup make the key, before anything is changed.
		return !strings.HasSuffix(e.Name(), newFile) && !isOrigin(e.Name()) && !isHostKeyFile(e.Name())
	}
	if hasEntry || exists(in.agentDir()) || slices.ContainsFunc(entries, isOurs) {
		return true, nil
	}
	all, err := in.list(ctx) // one can also be on another drive
	return len(all) > 0, err
}

// computerBefore is not known when the file is missing or damaged.
func (in installer) computerBefore() (c computer, isKnown bool, err error) {
	if in.isForeign(in.dir) {
		return c, false, nil
	}
	raw, err := os.ReadFile(in.computerFile())
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	return c, json.Unmarshal(raw, &c) == nil && c.PowerScheme != "", nil
}

type setting = windows.GUID

// sleepSettings are those with a power cable. powercfg.exe shows them too, but in the language of Windows.
type sleepSettings struct {
	scheme func() (string, error) // the power plan in use
	read   func(scheme string, id setting) (uint32, error)
	write  func(scheme string, id setting, seconds uint32) error
}

var (
	sleepGroup     = windows.GUID{Data1: 0x238c9fa8, Data2: 0x0aad, Data3: 0x41ed, Data4: [8]byte{0x83, 0xf4, 0x97, 0xbe, 0x24, 0x2c, 0x8f, 0x20}}
	sleepAfter     = setting{Data1: 0x29f6c1db, Data2: 0x86da, Data3: 0x48c5, Data4: [8]byte{0x9f, 0xdb, 0xf2, 0xb6, 0x7b, 0x1f, 0x44, 0xda}}
	hibernateAfter = setting{Data1: 0x9d7815a6, Data2: 0x7ee4, Data3: 0x497e, Data4: [8]byte{0x88, 0x88, 0x51, 0x5a, 0x05, 0xf0, 0x23, 0x64}}

	powrprof               = windows.NewLazySystemDLL("powrprof.dll")
	powerGetActiveScheme   = powrprof.NewProc("PowerGetActiveScheme")
	powerSetActiveScheme   = powrprof.NewProc("PowerSetActiveScheme")
	powerReadACValueIndex  = powrprof.NewProc("PowerReadACValueIndex")
	powerWriteACValueIndex = powrprof.NewProc("PowerWriteACValueIndex")
)

func answer(code, _ uintptr, _ error) error {
	if code != 0 {
		return windows.Errno(code)
	}
	return nil
}

var windowsSleep = sleepSettings{
	scheme: func() (string, error) {
		var scheme *windows.GUID
		if err := answer(powerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&scheme)))); err != nil {
			return "", err
		}
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(scheme)))
		return scheme.String(), nil
	},
	read: func(scheme string, id setting) (seconds uint32, err error) {
		plan, err := windows.GUIDFromString(braced(scheme))
		if err != nil {
			return 0, err
		}
		return seconds, answer(powerReadACValueIndex.Call(0, uintptr(unsafe.Pointer(&plan)), uintptr(unsafe.Pointer(&sleepGroup)), uintptr(unsafe.Pointer(&id)),
			uintptr(unsafe.Pointer(&seconds))))
	},
	write: func(scheme string, id setting, seconds uint32) error {
		plan, err := windows.GUIDFromString(braced(scheme))
		if err != nil {
			return err
		}
		err = answer(powerWriteACValueIndex.Call(0, uintptr(unsafe.Pointer(&plan)), uintptr(unsafe.Pointer(&sleepGroup)), uintptr(unsafe.Pointer(&id)), uintptr(seconds)))
		if err != nil {
			return err
		}
		// Windows takes over the new value when a plan is chosen.
		var now *windows.GUID
		if err := answer(powerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&now)))); err != nil {
			return err
		}
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(now)))
		return answer(powerSetActiveScheme.Call(0, uintptr(unsafe.Pointer(now))))
	},
}

// braced is how Windows itself writes a GUID. powercfg leaves the braces out.
func braced(guid string) string {
	if guid != "" && guid[0] != '{' {
		return "{" + guid + "}"
	}
	return guid
}
