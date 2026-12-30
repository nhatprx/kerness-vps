//go:build linux

package main

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"vps-control/internal/agent"
	vm "vps-control/internal/machine"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

//go:embed units/*.service units/*.path
var units embed.FS

// linux is a computer with systemd, KVM and QEMU.
type linux struct {
	root string // "" except in tests
	// run returns what a program says. It gets full rights, so nobody else decides which program that is.
	run func(ctx context.Context, program string, args ...string) (string, error)
	// isWhole is a computer that is the VPS itself, see whole_linux.go. It has no KVM and QEMU, and needs these packages.
	isWhole bool
	wants   []string
}

func newMachine(screen *terminal.Screen) machine {
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	cache := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(cache) { // like the launcher in npm/ does it
		cache = filepath.Join(home, ".cache")
	}
	isRoot := os.Geteuid() == 0
	if isRoot {
		syscall.Umask(0o022) // the services read some files that setup writes, whatever the shell of the owner says
	}
	h := host{
		guest:  newGuest(cache, filepath.Join(config, "systemd", "user", "vps-connect.service")),
		places: placesIn("/"), system: linux{run: runProgram}, screen: screen, payload: payload,
		supervisor: vm.Open, download: setup.Download, isRoot: isRoot, isSmall: os.Getenv(smallTest) == "1",
	}
	if h.isWhole() {
		return h.asWhole()
	}
	return h
}

// placesIn has names that a removal by any later version knows too. They may be added to, and never change.
func placesIn(root string) places {
	return places{
		programs: filepath.Join(root, "/usr/local/libexec/vps-host"),
		settings: filepath.Join(root, "/etc/vps-host"),
		data:     filepath.Join(root, "/var/lib/vps-host"),
		updates:  filepath.Join(root, "/var/lib/vps-host-update"),
		trigger:  filepath.Join(root, "/var/lib/vps-host-agent/update"),
		command:  filepath.Join(root, "/usr/local/bin", commandName),
		lock:     filepath.Join(root, "/run/vps-setup.lock"), // it is empty again after each start of the computer
	}
}

func (l linux) path(path string) string { return filepath.Join(l.root, path) }

const (
	unitFolder   = "/etc/systemd/system"
	wantedAtBoot = "multi-user.target.wants" // has a link for each unit that starts with the computer
	agentService = "vps-agent.service"
	kvm          = "/dev/kvm"
)

func machineService(name string) string { return "vps-machine@" + name + ".service" }

func (l linux) systemctl(ctx context.Context, args ...string) error {
	_, err := l.run(ctx, "systemctl", args...)
	return err
}

// --- What this computer is

func (l linux) check(ctx context.Context) error {
	release, _ := os.ReadFile(l.path("/proc/sys/kernel/osrelease"))
	switch {
	case strings.Contains(strings.ToLower(string(release)), "microsoft"):
		return errors.New("This is Linux inside of Windows. Run this in a terminal of Windows itself")
	case !exists(l.path("/run/systemd/system")):
		return errors.New("This Linux does not use systemd, which runs the VPS")
	case l.isWhole:
		return l.checkWhole(ctx)
	}
	file, err := os.OpenFile(l.path(kvm), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("Virtualization is off. Turn on Intel VT-x or AMD-V (SVM) in the BIOS, then try again. A rented server may not have it")
	}
	if err != nil {
		return fmt.Errorf("Virtualization does not work here: %w", err)
	}
	return file.Close()
}

func (l linux) memory() (int64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	return int64(info.Totalram) * int64(info.Unit), nil
}

// --- QEMU

var qemuVersion = regexp.MustCompile(`version (\d+)\.(\d+)`)

// hypervisor looks only where root alone can put programs. Red Hat gives QEMU a name and a place of its own.
func (l linux) hypervisor(ctx context.Context) (program, firmware string, err error) {
	name := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	for _, file := range []string{"/usr/bin/qemu-system-" + name, "/usr/local/bin/qemu-system-" + name, "/usr/libexec/qemu-kvm"} {
		if !exists(l.path(file)) {
			continue
		}
		said, err := l.run(ctx, file, "--version")
		version := qemuVersion.FindStringSubmatch(said)
		if err != nil || version == nil {
			continue
		}
		major, _ := strconv.Atoi(version[1])
		minor, _ := strconv.Atoi(version[2])
		if major < 7 || major == 7 && minor < 2 {
			return "", "", fmt.Errorf("This computer has QEMU %s.%s, and the VPS needs 7.2 or newer. Update your system, then try again", version[1], version[2])
		}
		program = file
		break
	}
	if program == "" || runtime.GOARCH != "arm64" {
		return program, "", nil
	}
	for _, file := range []string{"/usr/share/qemu-efi-aarch64/QEMU_EFI.fd", "/usr/share/edk2/aarch64/QEMU_EFI.fd", "/usr/share/edk2/aarch64/QEMU_CODE.fd"} {
		if exists(l.path(file)) {
			return program, file, nil
		}
	}
	return "", "", nil // its package comes with the one of QEMU
}

// packager is a program that installs packages. Of the lines of a simulation, news finds what would be new, and gone what
// would be removed.
type packager struct {
	program            string
	packages           map[string][]string // per processor
	refresh, simulate  []string
	install            []string
	simulateRemoval    []string
	remove             []string
	news, gone         func(said string) []string
	byHand             string
	mayFailSimulations bool     // it calls a simulation a failure
	repair             []string // when repairIf is in an error, because something has cut it off
	repairIf           string
}

var packagers = []packager{
	{
		program:         "apt-get",
		packages:        map[string][]string{"amd64": {"qemu-system-x86"}, "arm64": {"qemu-system-arm", "qemu-efi-aarch64"}},
		refresh:         []string{"update"},
		simulate:        []string{"-s", "install", "--no-install-recommends"},
		install:         []string{"-y", "-o", "DPkg::Lock::Timeout=300", "install", "--no-install-recommends"},
		simulateRemoval: []string{"-s", "purge"},
		// The option is for a package that was only half unpacked when the power went.
		remove: []string{"-y", "-o", "DPkg::Lock::Timeout=300", "-o", "DPkg::Options::=--force-remove-reinstreq", "purge"},
		news:   func(said string) []string { return names(aptNews, said) },
		gone:   func(said string) []string { return names(aptGone, said) },
		byHand: "sudo apt-get purge ",
		repair: []string{"dpkg", "--configure", "-a"}, repairIf: "dpkg --configure -a",
	},
	{
		program:         "dnf",
		packages:        map[string][]string{"amd64": {"qemu-system-x86-core"}, "arm64": {"qemu-system-aarch64-core", "edk2-aarch64"}},
		simulate:        []string{"--assumeno", "--setopt=install_weak_deps=False", "install"},
		install:         []string{"-y", "--setopt=install_weak_deps=False", "install"},
		simulateRemoval: []string{"--assumeno", "--setopt=clean_requirements_on_remove=False", "remove"},
		remove:          []string{"-y", "--setopt=clean_requirements_on_remove=False", "remove"},
		news:            func(said string) []string { return dnfTable(said, "Installing") },
		gone:            func(said string) []string { return dnfTable(said, "Removing") },
		byHand:          "sudo dnf remove ", mayFailSimulations: true,
	},
}

var (
	aptNews = regexp.MustCompile(`(?m)^Inst (\S+) \(`) // one that is only updated has its old version before the bracket
	aptGone = regexp.MustCompile(`(?m)^(?:Purg|Remv) (\S+) `)
)

func names(line *regexp.Regexp, said string) (list []string) {
	for _, match := range line.FindAllStringSubmatch(said, -1) {
		list = append(list, match[1])
	}
	return list
}

// dnfTable reads the parts of the table that begin with a heading such as "Installing dependencies:".
func dnfTable(said, heading string) (list []string) {
	isIn := false
	for line := range strings.Lines(said) {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0 || strings.HasPrefix(line, "Transaction Summary"):
			isIn = false
		case !strings.HasPrefix(line, " "):
			isIn = strings.HasPrefix(line, heading) && strings.HasSuffix(strings.TrimSpace(line), ":")
		case isIn && len(fields) >= 5 && !strings.HasPrefix(line, "   "): // the lines further in belong to the one above
			list = append(list, fields[0])
		}
	}
	return list
}

func (l linux) packager() (packager, bool) {
	for _, p := range packagers {
		if !exists(l.path("/usr/bin/" + p.program)) {
			continue
		}
		about, _ := os.ReadFile(l.path("/etc/os-release"))
		if p.program == "dnf" && strings.Contains(string(about), "platform:el") { // Red Hat and those like it have only this one
			p.packages = map[string][]string{"amd64": {"qemu-kvm-core"}, "arm64": {"qemu-kvm-core", "edk2-aarch64"}}
		}
		if l.isWhole {
			p = p.forWhole(l.wants)
		}
		return p, true
	}
	return packager{}, false
}

// brings is what the packages are, for the owner.
func (l linux) brings() string {
	if l.isWhole {
		return "Incus and ZFS"
	}
	return "QEMU"
}

func (l linux) missing() string {
	if p, ok := l.packager(); ok {
		return "QEMU, which runs virtual machines, is installed from the packages of your system: " + strings.Join(p.packages[runtime.GOARCH], ", ")
	}
	return "QEMU, which runs virtual machines"
}

func (l linux) limits(context.Context) []terminal.Row { return nil }

func (l linux) simulate(ctx context.Context, p packager, args []string, packages []string) (string, error) {
	said, err := l.run(ctx, p.program, slices.Concat(args, packages)...)
	if p.mayFailSimulations && strings.Contains(said, "Transaction Summary") {
		err = nil
	}
	return said, err
}

// change is for all that changes packages.
func (l linux) change(ctx context.Context, p packager, args []string, packages []string) error {
	_, err := l.run(ctx, p.program, slices.Concat(args, packages)...)
	if err != nil && p.repair != nil && strings.Contains(err.Error(), p.repairIf) {
		_, _ = l.run(ctx, p.repair[0], p.repair[1:]...) // what it cannot repair, the next line can
		_, err = l.run(ctx, p.program, slices.Concat(args, packages)...)
	}
	return err
}

// waitForPackages is for the program that an earlier setup has started: it goes on when that setup is stopped, and until its
// end nobody can see what it brings.
func (l linux) waitForPackages(ctx context.Context, p packager) {
	for end := time.Now().Add(10 * time.Minute); l.isBusy(p) && ctx.Err() == nil && time.Now().Before(end); {
		time.Sleep(lookEvery)
	}
}

func (l linux) isBusy(p packager) bool {
	files, _ := filepath.Glob(l.path("/proc/[0-9]*/cmdline"))
	return slices.ContainsFunc(files, func(file string) bool {
		raw, _ := os.ReadFile(file) // each argument ends with a zero
		args := strings.Split(string(raw), "\x00")
		isIts := slices.ContainsFunc(args, func(arg string) bool { return path.Base(arg) == p.program })
		return isIts && slices.Contains(args, p.packages[runtime.GOARCH][0])
	})
}

// install can run again after it was cut off at any moment: before.AccountsBefore says so.
func (l linux) install(ctx context.Context, detail func(string), before computer, note func(func(*computer)) error) error {
	p, ok := l.packager()
	if !ok {
		return errors.New("Setup does not know how this system installs programs. Install " + l.brings() + " yourself, then run this again")
	}
	isAgain := before.AccountsBefore != nil
	if isAgain {
		detail("Waiting until " + p.program + " is ready")
		l.waitForPackages(ctx, p)
	}
	packages := p.packages[runtime.GOARCH]
	detail("Asking " + p.program + " what it needs")
	said, err := l.simulate(ctx, p, p.simulate, packages)
	if p.refresh != nil && (err != nil || len(p.news(said)) == 0 && !isAgain) { // it may never have asked which packages there are
		if _, err := l.run(ctx, p.program, p.refresh...); err != nil {
			return err
		}
		said, err = l.simulate(ctx, p, p.simulate, packages)
	}
	if err != nil {
		return err
	}
	before.Packages = append(before.Packages, p.news(said)...)
	if !isAgain {
		before.AccountsBefore = l.accounts()
	}
	if err := note(func(c *computer) { c.Packages, c.AccountsBefore = before.Packages, before.AccountsBefore }); err != nil {
		return err
	}
	detail("Installing " + strings.Join(packages, ", "))
	if err := l.change(ctx, p, p.install, packages); err != nil {
		return err
	}
	made := l.accountsSince(before.AccountsBefore)
	if isAgain {
		made = l.madeBy(ctx, p, before.Packages, made)
	}
	return note(func(c *computer) { c.Accounts, c.AccountsBefore = append(c.Accounts, made...), nil })
}

func (l linux) accountsSince(before []string) []string {
	return slices.DeleteFunc(l.accounts(), func(account string) bool { return slices.Contains(before, account) })
}

// makesAccounts finds the lines of scripts that make accounts, those of sysusers.d, and what rpm says about both.
var makesAccounts = regexp.MustCompile(`(?:user|group)add|add(?:user|group)|^(?:user|group)\(|^[ugm]\s`)

// madeBy leaves only the accounts that belong to these packages. Between two tries can be weeks, in which others make some
// too, and nobody may delete those.
func (l linux) madeBy(ctx context.Context, p packager, packages, accounts []string) (made []string) {
	if len(packages) == 0 || len(accounts) == 0 {
		return nil
	}
	var text string
	if p.program == "dnf" {
		text, _ = l.run(ctx, "rpm", slices.Concat([]string{"-q", "--scripts", "--provides"}, packages)...) // it fails when one is missing
	} else {
		text = l.dpkgAccounts(packages)
	}
	var words []string
	for line := range strings.Lines(strings.ReplaceAll(text, "\\\n", " ")) {
		if makesAccounts.MatchString(line) {
			words = append(words, strings.FieldsFunc(line, func(r rune) bool {
				return !strings.ContainsRune("_-.", r) && !unicode.IsLetter(r) && !unicode.IsDigit(r)
			})...)
		}
	}
	return slices.DeleteFunc(slices.Clone(accounts), func(account string) bool {
		_, name, _ := strings.Cut(account, " ")
		return !slices.Contains(words, name)
	})
}

// dpkgAccounts is what these packages bring that can make accounts.
func (l linux) dpkgAccounts(packages []string) string {
	var text strings.Builder
	add := func(file string) string {
		raw, _ := os.ReadFile(file)
		text.Write(raw)
		text.WriteString("\n")
		return string(raw)
	}
	for _, name := range packages {
		for _, of := range []string{name, name + ":*"} { // some have their processor in the name
			for _, script := range []string{".preinst", ".postinst"} {
				files, _ := filepath.Glob(l.path("/var/lib/dpkg/info/" + of + script))
				for _, file := range files {
					add(file)
				}
			}
			lists, _ := filepath.Glob(l.path("/var/lib/dpkg/info/" + of + ".list"))
			for _, list := range lists {
				raw, _ := os.ReadFile(list)
				for line := range strings.Lines(string(raw)) {
					if file := strings.TrimSpace(line); strings.HasPrefix(file, "/usr/lib/sysusers.d/") {
						add(l.path(file))
					}
				}
			}
		}
	}
	return text.String()
}

// accounts are "user NAME" and "group NAME". A group with members beside its own user is left out, because somebody has use
// for it.
func (l linux) accounts() (list []string) {
	for _, kind := range []string{"user", "group"} {
		raw, _ := os.ReadFile(l.path(map[string]string{"user": "/etc/passwd", "group": "/etc/group"}[kind]))
		for line := range strings.Lines(string(raw)) {
			fields := strings.Split(strings.TrimSpace(line), ":")
			if len(fields) < 4 || kind == "group" && fields[3] != "" && fields[3] != fields[0] {
				continue
			}
			list = append(list, kind+" "+fields[0])
		}
	}
	return list
}

// removeAccounts is for those of packages that are gone. One that something still uses stays.
func (l linux) removeAccounts(ctx context.Context, made []string) {
	for _, kind := range []string{"user", "group"} { // most groups go with their users
		for _, account := range made {
			if name, isKind := strings.CutPrefix(account, kind+" "); isKind && slices.Contains(l.accounts(), account) {
				_, _ = l.run(ctx, kind+"del", name)
			}
		}
	}
}

// aboutPackages removes QEMU only when setup brought it, and when nothing else needs it by now.
func (l linux) aboutPackages(ctx context.Context, before computer, note func(func(*computer)) error, isQuiet bool, screen *terminal.Screen) ([]trace, []terminal.Row, error) {
	p, ok := l.packager()
	if len(before.Packages) == 0 || !ok {
		return nil, nil, nil
	}
	stillThere := func() []string {
		return slices.DeleteFunc(slices.Clone(before.Packages), func(name string) bool { return !l.isInstalled(ctx, p, name) })
	}
	remove := []trace{{name: l.brings(), remove: func(ctx context.Context, step *terminal.Step) error {
		if l.isBusy(p) {
			step.Detail("Waiting until " + p.program + " is ready")
			l.waitForPackages(ctx, p)
		}
		if ours := stillThere(); len(ours) > 0 {
			if before.AccountsBefore != nil { // the installation did not get to the point where it writes them down
				if p.repair != nil { // the next change would do this anyway, and it can make some of them
					_, _ = l.run(ctx, p.repair[0], p.repair[1:]...)
				}
				before.Accounts = append(before.Accounts, l.madeBy(ctx, p, ours, l.accountsSince(before.AccountsBefore))...)
				if err := note(func(c *computer) { c.Accounts = before.Accounts }); err != nil {
					return err
				}
			}
			step.Detail("Removing " + strconv.Itoa(len(ours)) + " packages")
			for range 2 { // of a package that was half gone already, the first time leaves the settings
				if err := l.change(ctx, p, p.remove, ours); err != nil {
					return err
				}
				if ours = stillThere(); len(ours) == 0 {
					break
				}
			}
		}
		l.removeAccounts(ctx, before.Accounts)
		return note(func(c *computer) { c.AccountsBefore = nil })
	}}}
	ours := stillThere()
	if len(ours) == 0 {
		isLeft := slices.ContainsFunc(before.Accounts, func(account string) bool { return slices.Contains(l.accounts(), account) })
		if isLeft || before.AccountsBefore != nil { // something was cut off, and the packages can even still come
			return remove, nil, nil
		}
		return nil, nil, nil
	}
	stays := func(why string) []terminal.Row {
		return []terminal.Row{{Name: l.brings(), Text: why + " To remove what setup installed: " + p.byHand + strings.Join(ours, " ")}}
	}
	said, err := l.simulate(ctx, p, p.simulateRemoval, ours)
	if err != nil {
		return nil, stays("It stays, because " + p.program + " could not say what else needs it."), nil
	}
	others := slices.DeleteFunc(p.gone(said), func(name string) bool { return slices.Contains(before.Packages, strings.TrimSuffix(name, "*")) })
	if len(others) > 0 {
		return nil, stays("It stays, because these need it: " + strings.Join(others, ", ") + "."), nil
	}
	if !isQuiet {
		screen.Say("Remove "+l.brings()+" too?", fmt.Sprintf("Setup installed this for the VPS, in %d packages. Nothing else needs them. If you use some of it yourself by now, keep them.", len(ours)))
		chosen, err := screen.Choose([]terminal.Option{{Name: "Remove", Detail: "as it was before setup"}, {Name: "Keep", Detail: "leave the packages where they are"}})
		if err != nil {
			return nil, nil, err
		}
		if chosen == 1 {
			return nil, stays("It stays, as you wanted."), nil
		}
	}
	return remove, nil, nil
}

func (l linux) isInstalled(ctx context.Context, p packager, name string) bool {
	if p.program == "dnf" {
		_, err := l.run(ctx, "rpm", "-q", name)
		return err == nil
	}
	said, err := l.run(ctx, "dpkg-query", "-W", "-f", "${db:Status-Status}", name)
	return err == nil && said != "not-installed"
}

// --- Services and accounts

func (l linux) unitNames() (names []string) {
	entries, _ := units.ReadDir("units")
	for _, entry := range entries {
		if l.isWhole && strings.HasPrefix(entry.Name(), "vps-machine@") {
			continue
		}
		names = append(names, entry.Name())
	}
	return names
}

func (l linux) serviceFiles() (files []string) {
	for _, name := range l.unitNames() {
		files = append(files, l.path(path.Join(unitFolder, name)))
	}
	return files
}

func (l linux) prepare(ctx context.Context) error {
	accounts := []string{machineAccount, agentAccount}
	if l.isWhole {
		accounts = accounts[1:]
	}
	for _, account := range accounts {
		if _, _, err := l.ids(account); err == nil {
			continue
		}
		_, err := l.run(ctx, "useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", account)
		if err != nil {
			return fmt.Errorf("Could not make the account %s: %w", account, err)
		}
	}
	group, err := l.kvmGroup()
	if err != nil {
		return err
	}
	h := host{system: l, places: placesIn(l.root)}
	for i, file := range l.serviceFiles() {
		raw, err := units.ReadFile("units/" + l.unitNames()[i])
		if err != nil {
			return err
		}
		if err := h.place(file, bytes.ReplaceAll(raw, []byte("@KVM@"), []byte(group)), 0o644, ""); err != nil {
			return err
		}
	}
	if !exists(h.trigger) {
		if err := h.place(h.trigger, nil, 0o644, agentAccount); err != nil {
			return err
		}
	}
	if err := h.makeAgentState(usualName); err != nil {
		return err
	}
	return l.systemctl(ctx, "daemon-reload")
}

// kvmGroup is the one that may use /dev/kvm. Its name is not the same everywhere, and when all may use it, there is none.
func (l linux) kvmGroup() (string, error) {
	var stat syscall.Stat_t
	if l.isWhole {
		return "", nil
	}
	if err := syscall.Stat(l.path(kvm), &stat); err != nil {
		return "", err
	}
	if stat.Mode&0o006 == 0o006 || stat.Gid == 0 { // the group of root would give the virtual machine far too much
		return "", nil
	}
	return strconv.Itoa(int(stat.Gid)), nil
}

// ids reads the file itself, because this program is built without the libraries of the system.
func (l linux) ids(account string) (uid, gid int, err error) {
	raw, err := os.ReadFile(l.path("/etc/passwd"))
	if err != nil {
		return 0, 0, err
	}
	for _, p := range parsePeople(string(raw)) {
		if p.name == account {
			return p.uid, p.gid, nil
		}
	}
	return 0, 0, fmt.Errorf("There is no account called %s", account)
}

func (l linux) startVPS(ctx context.Context, name string) error {
	return l.systemctl(ctx, "start", machineService(name))
}

func (l linux) startsAtBoot(name string) bool {
	return exists(l.path(path.Join(unitFolder, wantedAtBoot, machineService(name))))
}

func (l linux) setStartsAtBoot(ctx context.Context, name string, isOn bool) error {
	if isOn {
		return l.systemctl(ctx, "enable", machineService(name))
	}
	return l.systemctl(ctx, "disable", machineService(name))
}

func (l linux) killVPS(ctx context.Context, name string) error {
	service := machineService(name)
	// It would wait minutes for a clean end. In this order nothing starts it again.
	err := l.systemctl(ctx, "disable", service)
	_ = l.systemctl(ctx, "stop", "--no-block", service)
	_ = l.systemctl(ctx, "kill", "--signal=KILL", service) // there is nothing to end when it was off
	if e := l.systemctl(ctx, "stop", service); e != nil && l.isLoaded(ctx, service) {
		return e
	}
	_ = l.systemctl(ctx, "reset-failed", service)
	if err != nil && l.isLoaded(ctx, service) {
		return err
	}
	return nil
}

// isLoaded is false for a unit whose file is gone already.
func (l linux) isLoaded(ctx context.Context, service string) bool {
	said, err := l.run(ctx, "systemctl", "show", "--property=LoadState", "--value", service)
	return err != nil || strings.TrimSpace(said) != "not-found"
}

func (l linux) lastWords(ctx context.Context, name string) string {
	return lastLines(l.journal(ctx, machineService(name)), 3)
}

// journal is what a service has said since its last start.
func (l linux) journal(ctx context.Context, service string) string {
	id, err := l.run(ctx, "systemctl", "show", "--property=InvocationID", "--value", service)
	if id = strings.TrimSpace(id); err != nil || id == "" {
		return ""
	}
	said, _ := l.run(ctx, "journalctl", "--no-pager", "--output=cat", "--lines=50", "_SYSTEMD_INVOCATION_ID="+id)
	return said
}

func (l linux) agentSaid(ctx context.Context) string { return l.journal(ctx, agentService) }

func (l linux) restartAgent(ctx context.Context) error {
	if err := l.systemctl(ctx, "daemon-reload"); err != nil { // the files of the services can be other ones now
		return err
	}
	if err := l.systemctl(ctx, "enable", agentService, "vps-host-recover.service"); err != nil {
		return err
	}
	if err := l.systemctl(ctx, "enable", "--now", "vps-host-update.path"); err != nil {
		return err
	}
	return l.systemctl(ctx, "restart", agentService)
}

// awake are the services that systemd runs, or is about to start again. It keeps one whose file somebody has deleted.
func (l linux) awake(ctx context.Context, patterns ...string) (services []string, err error) {
	if !exists(l.path("/run/systemd/system")) {
		return nil, nil
	}
	said, err := l.run(ctx, "systemctl", append([]string{"list-units", "--all", "--plain", "--no-legend", "--full"}, patterns...)...)
	for line := range strings.Lines(said) {
		if fields := strings.Fields(line); len(fields) >= 4 && fields[2] != "inactive" && fields[2] != "failed" {
			services = append(services, fields[0])
		}
	}
	return services, err
}

// awakeVPSs also has one of which there is no file left. It keeps its memory and its port.
func (l linux) awakeVPSs(ctx context.Context) (names []string, err error) {
	services, err := l.awake(ctx, machineService("*"))
	for _, service := range services {
		name := strings.TrimSuffix(strings.TrimPrefix(service, "vps-machine@"), ".service")
		if checkName(name) == nil {
			names = append(names, name)
		}
	}
	return names, err
}

// foundServices is found for files and services.
func (l linux) foundServices(ctx context.Context, files, services []string) ([]finding, error) {
	list, err := findAll(files...)
	awake, e := l.awake(ctx, services...)
	for _, service := range awake {
		list = append(list, finding{text: "the service " + service + ", which runs"})
	}
	return list, errors.Join(err, e)
}

// stop ends a service, whether its file is still there or not.
func (l linux) stop(ctx context.Context, service string) error {
	awake, err := l.awake(ctx, service)
	if err != nil {
		return err
	}
	if len(awake) == 0 && !exists(l.path(path.Join(unitFolder, service))) {
		return nil
	}
	return l.systemctl(ctx, "stop", service)
}

func (l linux) agentTrace(h host) trace {
	services := []string{"vps-host-update.path", "vps-host-update.service", "vps-host-recover.service", agentService}
	files := []string{h.agentFile(usualName), h.settingsOf("agent"), filepath.Join(h.settings, agent.OthersFolder), h.updates, filepath.Dir(h.trigger)}
	return trace{
		name:  "VPS Agent",
		found: func(ctx context.Context) ([]finding, error) { return l.foundServices(ctx, files, services) },
		remove: func(ctx context.Context, _ *terminal.Step) error {
			for _, service := range services { // first of all what could put programs back
				if err := l.stop(ctx, service); err != nil {
					return err
				}
				if exists(l.path(path.Join(unitFolder, service))) {
					// Not every one of them starts with the computer, and disable says so.
					_ = l.systemctl(ctx, "disable", service)
				}
			}
			var err error
			for _, file := range files {
				err = errors.Join(err, os.RemoveAll(file))
			}
			return err
		},
	}
}

// links are what "enable" has made. They stay when somebody deletes only the files of the services.
func (l linux) links() (links []string) {
	for _, pattern := range []string{"vps-machine@*.service", agentService, "vps-host-update.path", "vps-host-recover.service"} {
		found, _ := filepath.Glob(l.path(path.Join(unitFolder, wantedAtBoot, pattern)))
		links = append(links, found...)
	}
	return links
}

const socketFolder = "/run/vps-host"

func (l linux) servicesTrace() trace {
	awake := "vps-awake.service"
	files := append(l.serviceFiles(), l.path(socketFolder))
	return trace{
		name: "Services",
		found: func(ctx context.Context) ([]finding, error) {
			return l.foundServices(ctx, append(l.links(), files...), []string{awake})
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			err := l.stop(ctx, awake)
			if err != nil {
				return err
			}
			for _, file := range append(l.links(), files...) {
				err = errors.Join(err, os.RemoveAll(file))
			}
			_ = l.systemctl(ctx, "reset-failed", "vps-machine@*.service", "vps-awake.service", agentService, "vps-host-*") // nothing has to have failed
			return errors.Join(err, l.systemctl(ctx, "daemon-reload"))
		},
	}
}

func (l linux) accountsTrace() trace {
	groups := func() (list []string) {
		raw, _ := os.ReadFile(l.path("/etc/group"))
		for _, name := range []string{agentAccount, machineAccount} {
			if strings.HasPrefix(string(raw), name+":") || strings.Contains(string(raw), "\n"+name+":") {
				list = append(list, name)
			}
		}
		return list
	}
	return trace{
		name: "Accounts",
		found: func(context.Context) (list []finding, err error) {
			for _, name := range []string{machineAccount, agentAccount} {
				if _, _, err := l.ids(name); err == nil {
					list = append(list, finding{text: "the user " + name})
				}
			}
			for _, name := range groups() {
				list = append(list, finding{text: "the group " + name})
			}
			return list, nil
		},
		remove: func(ctx context.Context, _ *terminal.Step) (err error) {
			for _, name := range []string{machineAccount, agentAccount} {
				if _, _, e := l.ids(name); e == nil {
					_, e = l.run(ctx, "userdel", name)
					err = errors.Join(err, e)
				}
			}
			for _, name := range groups() { // on most systems they went with their users
				_, e := l.run(ctx, "groupdel", name)
				err = errors.Join(err, e)
			}
			return err
		},
	}
}

// --- The firewall

const ruleComment = "VPS Control"

// partsOf is the other way round of ruleOf.
func partsOf(rule string) (program, port, name string) {
	program, rest, _ := strings.Cut(rule, " ")
	port, name, _ = strings.Cut(rest, " ")
	return program, port, cmp.Or(name, usualName)
}

// openPort changes a firewall only when it is on. The rules of the owner stay as they are.
func (l linux) openPort(ctx context.Context, port uint16, note func(string) error) error {
	rule := fmt.Sprintf("%d/udp", port)
	if exists(l.path("/usr/sbin/ufw")) {
		if said, err := l.run(ctx, "ufw", "status"); err == nil && strings.Contains(said, "Status: active") {
			said, err := l.run(ctx, "ufw", "show", "added")
			if err != nil || strings.Contains(said, " "+rule) {
				return err
			}
			if err := note("ufw " + rule); err != nil {
				return err
			}
			_, err = l.run(ctx, "ufw", "allow", rule, "comment", ruleComment)
			return err
		}
	}
	if exists(l.path("/usr/bin/firewall-cmd")) {
		if _, err := l.run(ctx, "firewall-cmd", "--state"); err == nil {
			if _, err := l.run(ctx, "firewall-cmd", "--permanent", "--query-port="+rule); err == nil {
				return nil
			}
			if err := note("firewalld " + rule); err != nil {
				return err
			}
			// Both, because loading the permanent rules again would throw away what others have added since.
			_, err1 := l.run(ctx, "firewall-cmd", "--permanent", "--add-port="+rule)
			_, err2 := l.run(ctx, "firewall-cmd", "--add-port="+rule)
			return errors.Join(err1, err2)
		}
	}
	return nil
}

func (l linux) allowAgain(context.Context) {} // the rules are about ports

func (l linux) firewallTrace(h host) trace {
	// closed are those that are written down, and are not in the firewall any more.
	open := func(ctx context.Context) (rules, closed []string, err error) {
		before, _, err := h.computerBefore()
		if err != nil {
			return nil, nil, err
		}
		for _, rule := range before.Firewall {
			program, port, name := partsOf(rule)
			if h.only != "" && name != h.only {
				continue
			}
			if slices.ContainsFunc(h.keepsPorts, func(keeps uint16) bool { return port == fmt.Sprintf("%d/udp", keeps) }) {
				continue
			}
			switch program {
			case "ufw":
				said, e := l.run(ctx, "ufw", "show", "added")
				if e != nil && exists(l.path("/usr/sbin/ufw")) {
					err = errors.Join(err, e)
				} else if strings.Contains(said, " "+port+" comment '"+ruleComment+"'") || l.isWhole && strings.Contains(said, " "+port) { // install.sh takes the comment away
					rules = append(rules, rule)
				} else {
					closed = append(closed, rule)
				}
			case "firewalld":
				if !exists(l.path("/usr/bin/firewall-cmd")) {
					closed = append(closed, rule)
					continue
				}
				if _, e := l.run(ctx, "firewall-cmd", "--state"); e != nil {
					err = errors.Join(err, fmt.Errorf("The firewall does not run, so nobody can say whether UDP port %s is open in it: %w", port, e))
				} else if _, e := l.run(ctx, "firewall-cmd", "--permanent", "--query-port="+port); e == nil {
					rules = append(rules, rule)
				} else {
					closed = append(closed, rule)
				}
			}
		}
		return rules, closed, err
	}
	return trace{
		name: "Firewall",
		found: func(ctx context.Context) (list []finding, err error) {
			rules, _, err := open(ctx)
			for _, rule := range rules {
				program, port, _ := partsOf(rule)
				list = append(list, finding{text: "the rule " + program + " " + port})
			}
			return list, err
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			rules, closed, err := open(ctx)
			for _, rule := range rules {
				var err1, err2 error
				if program, port, _ := partsOf(rule); program == "ufw" {
					_, err1 = l.run(ctx, "ufw", "delete", "allow", port)
				} else {
					_, err1 = l.run(ctx, "firewall-cmd", "--permanent", "--remove-port="+port)
					_, err2 = l.run(ctx, "firewall-cmd", "--remove-port="+port)
				}
				if e := errors.Join(err1, err2); e != nil {
					err = errors.Join(err, e)
				} else {
					closed = append(closed, rule)
				}
			}
			if len(closed) == 0 {
				return err
			}
			// From now on, such a rule is one that the owner has made for something else.
			return errors.Join(err, h.note(func(c *computer) {
				c.Firewall = slices.DeleteFunc(c.Firewall, func(rule string) bool { return slices.Contains(closed, rule) })
			}))
		},
	}
}

// --- People

// parseID refuses a number of more than 32 bits, which would become that of somebody else, or of root.
func parseID(text string) (id int, isID bool) {
	n, err := strconv.Atoi(text)
	return n, err == nil && n >= 0 && int64(n) <= math.MaxUint32
}

func parsePeople(passwd string) (list []person) {
	for line := range strings.Lines(passwd) {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) < 7 || !filepath.IsAbs(fields[5]) {
			continue
		}
		uid, isID := parseID(fields[2])
		gid, isID2 := parseID(fields[3])
		if isID && isID2 {
			list = append(list, person{name: fields[0], home: filepath.Clean(fields[5]), uid: uid, gid: gid})
		}
	}
	return list
}

// people are those who can have VPS Connect. Other accounts of the system share a folder that is not theirs, such as "/".
func (l linux) people(ctx context.Context) ([]person, error) {
	said, err := l.run(ctx, "getent", "passwd") // also those who are not in /etc/passwd, if the system lists them
	if err != nil {
		return nil, err
	}
	list := parsePeople(said)
	if owner, err := l.owner(ctx); err != nil {
		return nil, err
	} else if owner != nil && !slices.Contains(list, *owner) {
		list = append(list, *owner)
	}
	return withOwnHome(l.root, list), nil
}

func (l linux) owner(ctx context.Context) (*person, error) {
	id := sudoUser()
	if id == "" {
		return nil, nil
	}
	said, err := l.run(ctx, "getent", "passwd", id)
	if list := parsePeople(said); len(list) == 1 {
		return &list[0], nil
	}
	return nil, errors.Join(fmt.Errorf("The user %s, who started sudo, is not known here", id), err)
}

func (l linux) as(ctx context.Context, p person, program string, args ...string) (cmd *exec.Cmd, hasDesktop bool) {
	runtimeDir := fmt.Sprintf("/run/user/%d", p.uid)
	env := []string{"HOME=" + p.home, "USER=" + p.name, "LOGNAME=" + p.name, "PATH=/usr/local/bin:/usr/bin:/bin", "XDG_RUNTIME_DIR=" + runtimeDir}
	command := func(env []string, program string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env, cmd.Dir = env, "/"
		// That person decides what really runs here. In a session of its own it cannot open the terminal of root, where it could
		// read a password, or type.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if p.uid != os.Geteuid() {
			cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(p.uid), Gid: uint32(p.gid)}
		}
		return cmd
	}
	// The desktop tells systemd where it is, and sudo has forgotten it.
	said, _ := command(env, "systemctl", "--user", "show-environment").Output()
	for line := range strings.Lines(string(said)) {
		line = strings.TrimSpace(line)
		switch name, _, _ := strings.Cut(line, "="); name {
		case "DISPLAY", "WAYLAND_DISPLAY":
			hasDesktop = true
			env = append(env, line)
		case "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_CURRENT_DESKTOP", "XDG_DATA_DIRS":
			env = append(env, line)
		}
	}
	return command(env, program, args...), hasDesktop
}

func (l linux) connectUnit(home string) string {
	return filepath.Join(home, ".config/systemd/user/vps-connect.service")
}

func (l linux) cacheOf(home string) string { return filepath.Join(home, ".cache/vps-controller") }

func (l linux) pauseConnect(ctx context.Context, p person, atStop func(goOn func())) error {
	systemctl := func(ctx context.Context, do string) error {
		cmd, _ := l.as(ctx, p, "systemctl", "--user", do, "vps-connect.service")
		return cmd.Run()
	}
	if systemctl(ctx, "is-active") != nil { // also when this person is not signed in
		return nil
	}
	atStop(func() { _ = systemctl(context.WithoutCancel(ctx), "start") })
	return systemctl(ctx, "stop")
}
