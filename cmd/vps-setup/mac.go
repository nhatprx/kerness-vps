//go:build !windows

package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vps-control/internal/agent"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

//go:embed units/*.plist
var plists embed.FS

// mac is a Mac with launchd and vfkit. Only darwin.go is for macOS alone: the tests of this run on Linux too.
type mac struct {
	root string // "" except in tests
	// run returns what a program says. It gets full rights, so all programs have their whole path: others than root may put
	// some into the folders of PATH.
	run      func(ctx context.Context, program string, args ...string) (string, error)
	commands func(hypervisor string) (map[int]string, error) // those that run, by process
	kill     func(pid int) error
	isVfkit  func(path string) bool
	download func(ctx context.Context, path string, progress func(done, total int64)) error
}

const (
	launchctl  = "/bin/launchctl"
	firewall   = "/usr/libexec/ApplicationFirewall/socketfilterfw"
	daemons    = "/Library/LaunchDaemons"
	macSockets = "/var/run/vps-control"

	agentLabel   = "vps-control.agent"
	updateLabel  = "vps-control.update"
	recoverLabel = "vps-control.recover"
	machineLabel = "vps-control.machine" // and the name of the VPS
	connectLabel = "vps-control.connect" // of a person, see cmd/vps-connect

	vfkitFile = "vfkit"
	logFolder = "logs"
	offFolder = "off" // has the services that macOS does not start with the computer
	leastMac  = 14
)

// macPlaces has names that a removal by any later version knows too. They may be added to, and never change. The agent has the
// same ones, and the plists too.
func macPlaces(root string) places {
	settings := filepath.Join(root, "/Library/Application Support", product)
	return places{
		programs: filepath.Join(settings, "bin"),
		settings: settings,
		data:     filepath.Join(settings, "machines"),
		updates:  filepath.Join(settings, "updates"),
		trigger:  filepath.Join(settings, "agent", "update"),
		command:  filepath.Join(root, "/usr/local/bin", commandName),
		lock:     filepath.Join(root, "/var/db/vps-setup.lock"), // not in /var/run, where the group daemon can write too
	}
}

func (m mac) places() places          { return macPlaces(m.root) }
func (m mac) path(path string) string { return filepath.Join(m.root, path) }
func (m mac) logs() string            { return filepath.Join(m.places().settings, logFolder) }
func (m mac) log(name string) string  { return filepath.Join(m.logs(), name+".log") }
func (m mac) vfkit() string           { return m.places().program(vfkitFile) }

// --- What this computer is

func (m mac) sysctl(ctx context.Context, name string) (string, error) {
	said, err := m.run(ctx, "/usr/sbin/sysctl", "-n", name)
	return strings.TrimSpace(said), err
}

func (m mac) check(ctx context.Context) error {
	said, err := m.run(ctx, "/usr/bin/sw_vers", "-productVersion")
	if err != nil {
		return err
	}
	version := strings.TrimSpace(said)
	major, _, _ := strings.Cut(version, ".")
	if n, err := strconv.Atoi(major); err != nil || n < leastMac {
		return fmt.Errorf("The VPS needs macOS %d or newer, and this Mac has %s. Update it, then try again", leastMac, version)
	}
	// A Mac with Intel does not know this name. A program for Intel runs with Apple silicon too, and would make a VPS for Intel.
	if said, err := m.sysctl(ctx, "hw.optional.arm64"); err == nil && said == "1" && runtime.GOARCH == "amd64" {
		return errors.New("This Mac has Apple silicon, and this program is the one for Intel. Get the one for Apple silicon (arm64). With npx, install the Node.js for Apple silicon first")
	}
	if said, err := m.sysctl(ctx, "kern.hv_support"); err != nil || said != "1" {
		return errors.New("This Mac cannot run virtual machines. A Mac that is a virtual machine itself has no virtualization")
	}
	return m.isOnlyOfRoot()
}

// isOnlyOfRoot looks at the folders above what root is going to run. Whoever can write to one of them could put a program of
// his own there.
func (m mac) isOnlyOfRoot() error {
	settings := m.places().settings
	for _, folder := range []string{m.path("/Library"), filepath.Dir(settings), settings, m.places().programs, m.path(daemons)} {
		info, err := os.Lstat(folder)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); !info.IsDir() || !ok || int(stat.Uid) != 0 && int(stat.Uid) != os.Geteuid() {
			return fmt.Errorf("%s does not belong to root, so others could change what runs there with all rights. Look what it is, and move it away", folder)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("Others than root may write to %s, and so could change what runs there with all rights. To change that: sudo chmod go-w \"%[1]s\"", folder)
		}
	}
	return nil
}

func (m mac) memory() (int64, error) {
	said, err := m.sysctl(context.Background(), "hw.memsize")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(said, 10, 64)
}

func (m mac) limits(ctx context.Context) []terminal.Row {
	rows := []terminal.Row{
		{Name: "Preview", Text: "A VPS on a Mac is new, and nobody has tried it on a real one yet, only automatic tests. Keep a copy of what matters at another place."},
		{Name: "Sleep", Text: "This Mac stays awake for the VPS while it is plugged in. On its battery, or with its lid closed, it can still go to sleep, and the VPS with it."},
	}
	if said, err := m.run(ctx, "/usr/bin/fdesetup", "status"); err == nil && strings.Contains(said, "FileVault is On") {
		rows = append(rows, terminal.Row{Name: "FileVault", Text: "It is on. After a restart, a VPS can only start when somebody has signed in to this Mac."})
	}
	return rows
}

// --- vfkit

func (m mac) hypervisor(context.Context) (program, firmware string, err error) {
	if !m.isVfkit(m.vfkit()) { // also when another version of setup brought another one
		return "", "", nil
	}
	return m.vfkit(), "", nil
}

func (m mac) missing() string {
	return "vfkit, a program of Red Hat that runs virtual machines, is downloaded from GitHub into the folder of VPS Control"
}

func (m mac) install(ctx context.Context, detail func(string), _ computer, _ func(func(*computer)) error) error {
	detail("Downloading vfkit")
	if err := os.MkdirAll(m.places().programs, 0o755); err != nil {
		return err
	}
	return m.download(ctx, m.vfkit(), func(done, total int64) { detail(fmt.Sprintf("Downloading vfkit, %d%%", done*100/max(total, 1))) })
}

func (m mac) aboutPackages(context.Context, computer, func(func(*computer)) error, bool, *terminal.Screen) ([]trace, []terminal.Row, error) {
	return nil, nil, nil // vfkit is in our folder
}

// --- Services

func plistOf(label string) string { return filepath.Join(daemons, label+".plist") }

func labelOf(name string) string { return machineLabel + "." + name }

var ownLabels = []string{updateLabel, recoverLabel, agentLabel} // in this order they stop: first what could put programs back

func (m mac) machineFiles() (files []string) {
	atBoot, _ := filepath.Glob(m.path(plistOf(labelOf("*"))))
	files, _ = filepath.Glob(m.offFile("*"))
	return append(atBoot, files...)
}

// offFile is the service of a VPS that stays off when the computer starts. macOS only looks into its own folder then.
func (m mac) offFile(name string) string {
	return filepath.Join(m.places().settings, offFolder, labelOf(name)+".plist")
}

func (m mac) machineFile(name string) string {
	if m.startsAtBoot(name) {
		return m.path(plistOf(labelOf(name)))
	}
	return m.offFile(name)
}

func (m mac) startsAtBoot(name string) bool { return exists(m.path(plistOf(labelOf(name)))) }

func (m mac) setStartsAtBoot(_ context.Context, name string, isOn bool) error {
	before, after := m.path(plistOf(labelOf(name))), m.offFile(name)
	if isOn {
		before, after = after, before
	}
	if err := m.placeService(after); err != nil {
		return err
	}
	return removeFile(before) // the service that runs does not need it any more
}

func (m mac) serviceFiles() (files []string) {
	for _, label := range ownLabels {
		files = append(files, m.path(plistOf(label)))
	}
	return append(files, m.machineFiles()...)
}

// placeService writes the file of a service. macOS starts all that are in its own folder with the computer.
func (m mac) placeService(file string) error {
	label := strings.TrimSuffix(filepath.Base(file), ".plist")
	template, name := label, ""
	if of, isMachine := strings.CutPrefix(label, machineLabel+"."); isMachine {
		template, name = machineLabel, of
	}
	raw, err := plists.ReadFile("units/" + template + ".plist")
	if err != nil {
		return err
	}
	return host{system: m}.place(file, bytes.ReplaceAll(raw, []byte("@NAME@"), []byte(name)), 0o644, "")
}

func (m mac) prepare(ctx context.Context) error {
	if err := m.isOnlyOfRoot(); err != nil {
		return err
	}
	if err := errors.Join(os.MkdirAll(m.places().programs, 0o755), os.MkdirAll(filepath.Join(m.places().settings, offFolder), 0o755), os.MkdirAll(m.logs(), 0o700)); err != nil {
		return err
	}
	if !m.isVfkit(m.vfkit()) { // a new version of our programs can need another one
		if err := m.install(ctx, func(string) {}, computer{}, nil); err != nil {
			return err
		}
	}
	for _, file := range m.serviceFiles() {
		if err := m.placeService(file); err != nil {
			return err
		}
	}
	h := host{system: m, places: m.places()}
	if err := h.makeAgentState(usualName); err != nil {
		return err
	}
	if !exists(h.trigger) {
		if err := errors.Join(h.place(h.trigger, nil, 0o600, ""), os.Chtimes(h.trigger, neverAsked, neverAsked)); err != nil {
			return err
		}
	}
	// Time Machine would copy the whole disk of the VPS each time. The mark is on the folder, and goes with it.
	short, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, _ = m.run(short, "/usr/bin/tmutil", "addexclusion", m.places().data)
	return nil
}

// ids: here everything belongs to root, because macOS asks somebody at the screen before another user reaches the network at home.
func (m mac) ids(string) (uid, gid int, err error) { return os.Getuid(), os.Getgid(), nil }

const systemDomain = "system/"

func (m mac) isLoaded(ctx context.Context, service string) bool {
	_, err := m.run(ctx, launchctl, "print", service)
	return err == nil
}

// load starts a service. macOS refuses that for a moment after the end of the one before.
func (m mac) load(ctx context.Context, domain, label, file string) error {
	for end := time.Now().Add(beginsWithin); ; {
		if m.isLoaded(ctx, domain+label) {
			return nil
		}
		_, err := m.run(ctx, launchctl, "bootstrap", strings.TrimSuffix(domain, "/"), file)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return fmt.Errorf("macOS does not start the service %s. If it is off in the System Settings, under Login Items, turn it on there: %w", label, err)
		}
		time.Sleep(lookEvery)
	}
}

var unloadWithin = 90 * time.Second // macOS itself gives a service 60 at most

// unload ends a service, and returns when it has ended. again is what helps when that takes long.
func (m mac) unload(ctx context.Context, service string, again func()) error {
	if !m.isLoaded(ctx, service) {
		return nil
	}
	short, cancel := context.WithTimeout(ctx, 5*time.Second) // on some versions it waits for the end, and on others not
	_, err := m.run(short, launchctl, "bootout", service)
	cancel()
	for end := time.Now().Add(unloadWithin); m.isLoaded(ctx, service); {
		if ctx.Err() != nil || time.Now().After(end) {
			return errors.Join(fmt.Errorf("The service %s does not end", strings.TrimPrefix(service, systemDomain)), err, ctx.Err())
		}
		again()
		time.Sleep(lookEvery)
	}
	return nil
}

// startMark goes into the log of a service before each start, because nothing else says where that was.
const startMark = "--- Setup starts this\n"

func (m mac) mark(name string) error {
	file, err := os.OpenFile(m.log(name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(startMark)
	return errors.Join(err, file.Close())
}

// said is what a service has written since its last start.
func (m mac) said(name string) string {
	raw, _ := os.ReadFile(m.log(name))
	text := string(raw)
	if at := strings.LastIndex(text, startMark); at >= 0 {
		text = text[at+len(startMark):]
	}
	return text
}

func (m mac) startVPS(ctx context.Context, name string) error {
	label, file := labelOf(name), m.machineFile(name)
	if err := m.placeService(file); err != nil {
		return err
	}
	if m.isLoaded(ctx, systemDomain+label) {
		return nil
	}
	if err := m.mark(name); err != nil {
		return err
	}
	return m.load(ctx, systemDomain, label, file)
}

// killVPS deletes the file first, so that the service does not come back with the computer. What the service has made goes last.
func (m mac) killVPS(ctx context.Context, name string) error {
	label := labelOf(name)
	if err := errors.Join(removeFile(m.path(plistOf(label))), removeFile(m.offFile(name))); err != nil {
		return err
	}
	// It would wait for a clean end of Ubuntu.
	if err := m.unload(ctx, systemDomain+label, func() { _, _ = m.run(ctx, launchctl, "kill", "SIGKILL", systemDomain+label) }); err != nil {
		return err
	}
	for end := time.Now().Add(beginsWithin); ; { // without the service nobody else would end one that is left
		vms, err := m.machines()
		if err != nil {
			return err
		}
		if len(vms[name]) == 0 {
			return errors.Join(os.RemoveAll(m.path(filepath.Join(macSockets, name))), removeFile(m.log(name)), removeFile(m.log(name)+".old"))
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return errors.Join(fmt.Errorf("The virtual machine of %s does not end", name), ctx.Err())
		}
		for _, pid := range vms[name] {
			_ = m.kill(pid)
		}
		time.Sleep(lookEvery)
	}
}

// machines are the processes of vfkit that have a disk in our folder, by the name of the VPS.
func (m mac) machines() (map[string][]int, error) {
	commands, err := m.commands(m.vfkit())
	all := map[string][]int{}
	for pid, command := range commands {
		_, rest, _ := strings.Cut(command, "path="+m.places().data+"/")
		if name, file, _ := strings.Cut(rest, "/"); checkName(name) == nil && strings.HasPrefix(file, diskFile) {
			all[name] = append(all[name], pid)
		}
	}
	return all, err
}

// awakeVPSs also has one of which there is no file left.
func (m mac) awakeVPSs(ctx context.Context) (names []string, err error) {
	vms, err := m.machines()
	for name := range vms {
		names = append(names, name)
	}
	said, e := m.run(ctx, launchctl, "print", strings.TrimSuffix(systemDomain, "/"))
	for line := range strings.Lines(said) {
		if fields := strings.Fields(line); len(fields) > 0 {
			name, isMachine := strings.CutPrefix(fields[len(fields)-1], machineLabel+".")
			if isMachine && checkName(name) == nil {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names), errors.Join(err, e)
}

func (m mac) lastWords(_ context.Context, name string) string { return lastLines(m.said(name), 3) }
func (m mac) agentSaid(context.Context) string                { return m.said("agent") }

func (m mac) restartAgent(ctx context.Context) error {
	m.allowAgain(ctx)
	err := m.unload(ctx, systemDomain+agentLabel, func() {})
	if err == nil {
		err = m.mark("agent")
	}
	if err == nil {
		err = m.load(ctx, systemDomain, agentLabel, m.path(plistOf(agentLabel)))
	}
	if err != nil {
		return err
	}
	// It is not restarted, because an update runs in it. That for an update that was cut off comes with the computer.
	return m.load(ctx, systemDomain, updateLabel, m.path(plistOf(updateLabel)))
}

func (m mac) agentTrace(h host) trace {
	files := []string{h.agentFile(usualName), tunnel.AddressesFile(h.agentFile(usualName)), h.settingsOf("agent"), filepath.Join(h.settings, agent.OthersFolder), h.updates, filepath.Dir(h.trigger)}
	for _, label := range ownLabels {
		files = append(files, m.path(plistOf(label)))
	}
	return trace{
		name: "VPS Agent",
		found: func(ctx context.Context) ([]finding, error) {
			list, err := findAll(files...)
			for _, label := range ownLabels {
				if m.isLoaded(ctx, systemDomain+label) {
					list = append(list, finding{text: "the service " + label + ", which runs"})
				}
			}
			return list, err
		},
		remove: func(ctx context.Context, _ *terminal.Step) (err error) {
			for _, label := range ownLabels {
				if err := removeFile(m.path(plistOf(label))); err != nil {
					return err
				}
				if err := m.unload(ctx, systemDomain+label, func() {}); err != nil {
					return err
				}
			}
			for _, file := range files {
				err = errors.Join(err, os.RemoveAll(file))
			}
			return err
		},
	}
}

// servicesTrace comes after the services have ended.
func (m mac) servicesTrace() trace {
	files := func() []string {
		return append(m.machineFiles(), filepath.Join(m.places().settings, offFolder), m.path(macSockets), m.logs())
	}
	return trace{
		name:  "Services",
		found: func(context.Context) ([]finding, error) { return findAll(files()...) },
		remove: func(context.Context, *terminal.Step) (err error) {
			for _, file := range files() {
				err = errors.Join(err, os.RemoveAll(file))
			}
			return err
		},
	}
}

func (m mac) accountsTrace() trace { return trace{name: "Accounts"} } // there are none

// --- The firewall. It knows programs and no ports, and ours has a path that nobody else has.

func (m mac) isAllowed(ctx context.Context) bool {
	is, _ := m.isInFirewall(ctx)
	return is
}

func (m mac) isInFirewall(ctx context.Context) (bool, error) {
	if !exists(m.path(firewall)) {
		return false, nil
	}
	said, err := m.run(ctx, firewall, "--listapps")
	return strings.Contains(said, m.places().program("vps-agent")), err
}

// allow takes the rule away first: macOS adds the same program again each time.
func (m mac) allow(ctx context.Context) error {
	program := m.places().program("vps-agent")
	if err := m.removeRules(ctx); err != nil {
		return err
	}
	_, err1 := m.run(ctx, firewall, "--add", program)
	_, err2 := m.run(ctx, firewall, "--unblockapp", program)
	return errors.Join(err1, err2)
}

// removeRules also takes the copies away that an earlier version has left.
func (m mac) removeRules(ctx context.Context) error {
	for range 100 {
		if is, err := m.isInFirewall(ctx); !is || err != nil {
			return err
		}
		if _, err := m.run(ctx, firewall, "--remove", m.places().program("vps-agent")); err != nil {
			return err
		}
	}
	return errors.New("The firewall of this Mac keeps its rule for vps-agent")
}

// allowAgain is for a program that was replaced: the firewall can know it by its content.
func (m mac) allowAgain(ctx context.Context) {
	if m.isAllowed(ctx) {
		_ = m.allow(ctx)
		return
	}
	_ = m.openPort(ctx, 0, nil) // the time before can have been cut off between the old rule and the new one
}

func (m mac) openPort(ctx context.Context, _ uint16, _ func(string) error) error {
	if !exists(m.path(firewall)) {
		return nil
	}
	said, err := m.run(ctx, firewall, "--getglobalstate")
	if err != nil || strings.Contains(said, "disabled") {
		return err
	}
	return m.allow(ctx)
}

// firewallTrace leaves the rule for as long as another VPS is here, because it is for all of them.
func (m mac) firewallTrace(h host) trace {
	isShared := len(h.keepsPorts) > 0
	return trace{
		name: "Firewall",
		found: func(ctx context.Context) ([]finding, error) {
			if isShared {
				return nil, nil
			}
			is, err := m.isInFirewall(ctx)
			if !is {
				if !h.isRoot { // it may not say anything to others
					err = nil
				}
				return nil, err
			}
			return []finding{{text: "the rule for vps-agent"}}, nil
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			if isShared {
				return nil
			}
			return m.removeRules(ctx)
		},
	}
}

// --- People

// parseID refuses a number of more than 32 bits, which would become that of somebody else, or of root.
func parseID(text string) (id int, isID bool) {
	n, err := strconv.Atoi(text)
	return n, err == nil && n >= 0 && int64(n) <= math.MaxUint32
}

// parseMacPeople reads the answer of dscacheutil: a line for each value, and an empty one after each person. The real name comes
// last. It can have anything in it, so the first of several values counts.
func parseMacPeople(said string) (list []person) {
	values := map[string]string{}
	add := func() {
		uid, isID := parseID(values["uid"])
		gid, isID2 := parseID(values["gid"])
		if isID && isID2 && values["name"] != "" && filepath.IsAbs(values["dir"]) {
			list = append(list, person{name: values["name"], home: filepath.Clean(values["dir"]), uid: uid, gid: gid})
		}
		clear(values)
	}
	for line := range strings.Lines(said) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			add()
			continue
		}
		if name, value, ok := strings.Cut(line, ": "); ok && values[name] == "" {
			values[name] = value
		}
	}
	add()
	return list
}

const askPeople = "/usr/bin/dscacheutil"

func (m mac) people(ctx context.Context) ([]person, error) {
	said, err := m.run(ctx, askPeople, "-q", "user")
	if err != nil {
		return nil, err
	}
	list := parseMacPeople(said)
	if owner, err := m.owner(ctx); err != nil {
		return nil, err
	} else if owner != nil && !slices.Contains(list, *owner) { // of a company, for example
		list = append(list, *owner)
	}
	return withOwnHome(m.root, list), nil
}

func (m mac) owner(ctx context.Context) (*person, error) {
	id := sudoUser()
	if id == "" {
		return nil, nil
	}
	said, err := m.run(ctx, askPeople, "-q", "user", "-a", "uid", id)
	if list := parseMacPeople(said); len(list) == 1 && strconv.Itoa(list[0].uid) == id {
		return &list[0], nil
	}
	return nil, errors.Join(fmt.Errorf("The user %s, who started sudo, is not known here", id), err)
}

func desktopOf(p person) string { return fmt.Sprintf("gui/%d/", p.uid) }

func (m mac) as(ctx context.Context, p person, program string, args ...string) (cmd *exec.Cmd, hasDesktop bool) {
	env := []string{"HOME=" + p.home, "USER=" + p.name, "LOGNAME=" + p.name, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	hasDesktop = m.isLoaded(ctx, strings.TrimSuffix(desktopOf(p), "/"))
	isSomebodyElse := p.uid != os.Geteuid()
	words := append([]string{program}, args...)
	if hasDesktop && isSomebodyElse {
		words = inDesktop(p, env, words)
	}
	cmd = exec.CommandContext(ctx, words[0], words[1:]...)
	cmd.Env, cmd.Dir = env, "/"
	// In a session of its own it cannot open the terminal of root, as on Linux.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if isSomebodyElse && !hasDesktop {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(p.uid), Gid: uint32(p.gid)}
	}
	return cmd, hasDesktop
}

// inDesktop goes into the session of a person first, which only root can, and gives up the rights of root then.
func inDesktop(p person, env, words []string) []string {
	uid := strconv.Itoa(p.uid)
	return slices.Concat([]string{launchctl, "asuser", uid, "/usr/bin/sudo", "-n", "-u", "#" + uid, "--", "/usr/bin/env", "-i"}, env, words)
}

func (m mac) connectUnit(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", connectLabel+".plist")
}

func (m mac) cacheOf(home string) string {
	return filepath.Join(home, "Library", "Caches", "vps-controller")
}

func (m mac) pauseConnect(ctx context.Context, p person, atStop func(goOn func())) error {
	domain := desktopOf(p)
	if !m.isLoaded(ctx, domain+connectLabel) { // also when this person is not signed in
		return nil
	}
	atStop(func() {
		_ = m.load(context.WithoutCancel(ctx), domain, connectLabel, m.connectUnit(p.home))
	})
	return m.unload(ctx, domain+connectLabel, func() {})
}
