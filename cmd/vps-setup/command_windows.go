package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	"vps-control/internal/terminal"
)

// The command vps is a small program, see cmd/vps. It has a folder of its own, because that folder comes into the PATH of the
// computer, where everybody finds what is in it.
const (
	commandFolder = "bin"
	commandFile   = "vps.exe"

	environmentKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	pathValue      = "Path"
	// longestPath is what the terminals of Windows can use. In one with a longer PATH, no program is found any more.
	longestPath = 8191

	// everybodyMayRun lets people start it. Only administrators may change something there.
	everybodyMayRun = "(A;OICI;GRGX;;;BU)"
)

func (in installer) commandDir() string  { return filepath.Join(in.programDir(), commandFolder) }
func (in installer) commandPath() string { return filepath.Join(in.commandDir(), commandFile) }

func (in installer) typed() string {
	if exists(in.commandPath()) {
		return commandName
	}
	return npx
}

// addCommand comes last in an update, when nothing can fail any more: version 1.0.0 does not take it away again.
func (in installer) addCommand() error {
	program, err := in.pc.ownFile(commandFile)
	if err != nil {
		return err
	}
	if err := in.pc.privateDir(in.commandDir(), everybodyMayRun); err != nil {
		return err
	}
	// It is the same in most versions. Then nothing has to be moved out of the way, although it can run right now.
	if now, err := os.ReadFile(in.commandPath()); err != nil || !bytes.Equal(now, program) {
		if err := hostupdate.Place(program, in.commandPath()); err != nil {
			return err
		}
	}
	if err := in.matchPath(); err != nil {
		return fmt.Errorf("It is not in the PATH of Windows. Until then, start it as \"%s\": %w", in.commandPath(), err)
	}
	other, err := in.foreignCommand()
	if err == nil && other != "" {
		err = fmt.Errorf(`Another program has this name, and Windows finds it first: %s. It stays as it is. To start this one, type "%s"`, other, in.commandPath())
	}
	return err
}

// matchPath puts the folder into the PATH when the program is there, and takes it out when it is not.
func (in installer) matchPath() error {
	return in.changePath(exists(in.commandPath()))
}

func (in installer) changePath(want bool) error {
	key, err := in.pc.machine.open(environmentKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) && !want {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	path, kind, err := readPath(key)
	if errors.Is(err, errDamagedPath) && !want { // nor did anybody of us write into it
		return nil
	}
	if err != nil {
		return err
	}
	if in.hasEntry(path) == want {
		return nil
	}
	if want {
		path = withEntry(path, in.commandDir())
		if length := len(utf16.Encode([]rune(expand(path)))); length > longestPath {
			return fmt.Errorf("The PATH of this PC would have %d characters, and the terminals of Windows can only use %d. Take out what you do not need, then run this again", length, longestPath)
		}
	} else {
		path = withoutEntry(path, in.isCommandDir)
	}
	if len(path) == 0 { // there was none before
		err = key.DeleteValue(pathValue)
	} else {
		err = writePath(key, path, kind)
	}
	if err == nil {
		in.pc.tellPrograms()
	}
	return err
}

var errDamagedPath = errors.New("The PATH of this PC is damaged, so nothing was changed in it")

// readPath returns it as it is, because others keep things in there that nobody may change: not its kind, not a % that Windows
// replaces, and not a character that is no real one.
func readPath(key registry.Key) (path []uint16, kind uint32, err error) {
	raw := make([]byte, 4096)
	for {
		size, k, err := key.GetValue(pathValue, raw)
		if errors.Is(err, registry.ErrNotExist) {
			return nil, registry.EXPAND_SZ, nil // the kind that Windows gives it
		}
		if errors.Is(err, registry.ErrShortBuffer) {
			raw = make([]byte, max(size, 2*len(raw))) // it can have grown since
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		raw, kind = raw[:size], k
		break
	}
	for i := 0; i+1 < len(raw); i += 2 {
		path = append(path, uint16(raw[i])|uint16(raw[i+1])<<8)
	}
	for len(path) > 0 && path[len(path)-1] == 0 { // most programs write one of these at the end
		path = path[:len(path)-1]
	}
	if kind != registry.EXPAND_SZ && kind != registry.SZ || len(raw)%2 != 0 || slices.Contains(path, 0) {
		return nil, 0, errDamagedPath
	}
	return path, kind, nil
}

var regSetValueEx = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegSetValueExW")

// writePath exists because the package registry only takes text that is right.
func writePath(key registry.Key, path []uint16, kind uint32) error {
	raw := append(slices.Clone(path), 0)
	code, _, _ := regSetValueEx.Call(uintptr(key), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(pathValue))), 0, uintptr(kind), uintptr(unsafe.Pointer(&raw[0])), uintptr(2*len(raw)))
	if code != 0 {
		return windows.Errno(code)
	}
	return nil
}

// withEntry keeps a semicolon at the end where it is, so that withoutEntry leaves everything as it was.
func withEntry(path []uint16, folder string) []uint16 {
	entry := utf16.Encode([]rune(folder))
	switch {
	case len(path) == 0:
		return entry
	case path[len(path)-1] == ';':
		return slices.Concat(path, entry, []uint16{';'})
	}
	return slices.Concat(path, []uint16{';'}, entry)
}

func withoutEntry(path []uint16, isOurs func([]uint16) bool) []uint16 {
	for start := 0; start <= len(path); {
		end := endOfEntry(path, start)
		if !isOurs(path[start:end]) {
			start = end + 1
			continue
		}
		if end < len(path) {
			end++ // its semicolon
		} else {
			start = max(0, start-1) // the one before it
		}
		path = slices.Concat(path[:start], path[end:])
	}
	return path
}

func endOfEntry(path []uint16, start int) int {
	if i := slices.Index(path[start:], ';'); i >= 0 {
		return start + i
	}
	return len(path)
}

func (in installer) hasEntry(path []uint16) bool {
	return len(withoutEntry(path, in.isCommandDir)) != len(path)
}

// isCommandDir also knows the ways in which somebody may have written it himself.
func (in installer) isCommandDir(entry []uint16) bool {
	return strings.EqualFold(folderIn(entry), in.commandDir())
}

func folderIn(entry []uint16) string {
	return strings.TrimRight(strings.Trim(expand(entry), `" `), `\`)
}

func expand(entry []uint16) string {
	text := string(utf16.Decode(entry))
	if full, err := registry.ExpandString(text); err == nil {
		return full
	}
	return text
}

// foreignCommand is another vps that Windows finds before ours, or "". Windows looks into the PATH of a person last.
func (in installer) foreignCommand() (string, error) {
	key, err := in.pc.machine.open(environmentKey, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()
	path, _, err := readPath(key)
	for start := 0; start <= len(path) && err == nil; {
		end := endOfEntry(path, start)
		if in.isCommandDir(path[start:end]) {
			break
		}
		folder := folderIn(path[start:end])
		start = end + 1
		if !filepath.IsAbs(folder) || strings.HasPrefix(folder, `\\`) { // another computer can take long to not answer
			continue
		}
		for _, kind := range []string{".com", ".exe", ".bat", ".cmd", ".ps1"} {
			file := filepath.Join(folder, commandName+kind)
			if info, err := os.Stat(file); err == nil && !info.IsDir() {
				return file, nil
			}
		}
	}
	return "", err
}

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// tellPrograms lets Explorer read the PATH again, so that it is in the next terminal. It reaches only the windows of the person
// who runs this. After an update by the updater, which has no windows, some terminals know it after the next sign-in.
func tellPrograms() {
	const everybody, settingChange, notFrozenOnes, milliseconds = 0xffff, 0x1a, 0x2, 1000
	_, _, _ = sendMessageTimeout.Call(everybody, settingChange, 0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Environment"))), notFrozenOnes, milliseconds, 0)
}

// isCommandPart is about the program, and what is left of one that still ran when it was replaced.
func isCommandPart(name string) bool {
	isOld, _ := filepath.Match(commandFile+"-*.old", name)
	return isOld || strings.TrimSuffix(name, newFile) == commandFile
}

// lastSteps are those that must not make an installation fail, or an update.
func (in installer) lastSteps(ctx context.Context, warn func(string)) {
	for _, name := range append(in.othersWithAgent(), usualName) {
		_ = in.store(name).TellSpare()
	}
	if err := in.addCommand(); err != nil {
		warn(noCommand + err.Error())
	}
	if err := in.renewReader(ctx); err != nil {
		warn("The temperature of the CPU is not measured: " + err.Error())
	}
	if !in.hasAgent(usualName) { // the main one is gone, and the others were made with a key and stay off
		return
	}
	if err := offerKey(ctx, in); err != nil {
		warn(noHostKey + err.Error())
	}
	if hasChanged, err := in.settleAutostart(ctx); err != nil {
		warn(noAutostart + err.Error())
	} else if hasChanged {
		warn(autostartIsOff)
	}
}

func (in installer) commandTrace() trace {
	return trace{
		name: "The command vps",
		found: func(context.Context) (list []finding, err error) {
			key, err := in.pc.machine.open(environmentKey, registry.QUERY_VALUE)
			if err == nil {
				var path []uint16
				path, _, err = readPath(key)
				key.Close()
				if errors.Is(err, errDamagedPath) { // see changePath
					err = nil
				}
				if in.hasEntry(path) {
					list = append(list, finding{text: in.commandDir() + " in the PATH of Windows"})
				}
			} else if errors.Is(err, registry.ErrNotExist) {
				err = nil
			}
			entries, e := os.ReadDir(in.commandDir())
			if e == nil {
				list = append(list, in.folderFinding(in.commandDir(), entries, isCommandPart))
			} else if !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, e)
			}
			return list, err
		},
		remove: func(context.Context, *terminal.Step) error {
			err := in.changePath(false)
			entries, _ := os.ReadDir(in.commandDir())
			for _, e := range entries {
				path := filepath.Join(in.commandDir(), e.Name())
				if !isCommandPart(e.Name()) {
					continue
				}
				problem := removeFile(path)
				if problem != nil { // it runs: this removal can have come through it
					problem = in.removeRunning(path)
				}
				err = errors.Join(err, problem)
			}
			_ = os.Remove(in.commandDir()) // only when it is empty
			return err
		},
	}
}

// sshDir has the SSH key for the VPS with this name.
func (in installer) sshDir(name string) string {
	if name == usualName {
		return in.dir
	}
	return filepath.Join(in.dir, sshFolder+name)
}

func (in installer) store(name string) hostkey.Store {
	return hostkey.Store{Folder: in.sshDir(name), Agent: in.agentFolder(name), Spare: spareNameFor(name)}
}

func (in installer) keys(v vps) (hostkey.Store, error) {
	if v.hasTwin {
		return hostkey.Store{}, errors.New("Another VPS has a folder with the same name, and the SSH key on this PC is for that one. Use Hyper-V Manager for this one")
	}
	return in.store(v.own()), in.prepare()
}
