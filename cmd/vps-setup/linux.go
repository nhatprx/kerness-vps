//go:build linux

package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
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

	"golang.org/x/sys/unix"

	vm "vps-control/internal/machine"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

//go:embed units
var units embed.FS

// linux is a computer with systemd, KVM and QEMU.
type linux struct {
	root string // "" except in tests
	// run returns what a program says. It gets full rights, so nobody else decides which program that is.
	run func(ctx context.Context, program string, args ...string) (string, error)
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
	return host{
		guest:  newGuest(cache, filepath.Join(config, "systemd", "user", "vps-connect.service")),
		places: placesIn("/"), system: linux{run: runProgram}, screen: screen, payload: payload,
		supervisor: vm.Open, download: setup.Download, isRoot: isRoot, isSmall: os.Getenv(smallTest) == "1",
	}
}

// placesIn has names that a removal by any later version knows too. They may be added to, and never change.
func placesIn(root string) places {
	return places{
		programs: filepath.Join(root, "/usr/local/libexec/vps-host"),
		settings: filepath.Join(root, "/etc/vps-host"),
		data:     filepath.Join(root, "/var/lib/vps-host"),
		updates:  filepath.Join(root, "/var/lib/vps-host-update"),
		trigger:  filepath.Join(root, "/var/lib/vps-host-agent/update"),
	}
}

func runProgram(ctx context.Context, program string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = cleanEnvironment()
	var said, problems bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &problems
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("%s: %w %s", filepath.Base(program), err, lastLines(problems.String(), 5))
	}
	return said.String(), err
}

func (l linux) path(path string) string { return filepath.Join(l.root, path) }

const (
	unitFolder   = "/etc/systemd/system"
	agentService = "vps-agent.service"
	kvm          = "/dev/kvm"
)

func machineService(name string) string { return "vps-machine@" + name + ".service" }

func (l linux) systemctl(ctx context.Context, args ...string) error {
	_, err := l.run(ctx, "systemctl", args...)
	return err
}

// --- What this computer is

func (l linux) check(context.Context) error {
	release, _ := os.ReadFile(l.path("/proc/sys/kernel/osrelease"))
	switch {
	case strings.Contains(strings.ToLower(string(release)), "microsoft"):
		return errors.New("This is Linux inside of Windows. Run this in a terminal of Windows itself")
	case !exists(l.path("/run/systemd/system")):
		return errors.New("This Linux does not use systemd, which starts the VPS with the computer")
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
	mayFailSimulations bool // it calls a simulation a failure
}

var packagers = []packager{
	{
		program:         "apt-get",
		packages:        map[string][]string{"amd64": {"qemu-system-x86"}, "arm64": {"qemu-system-arm", "qemu-efi-aarch64"}},
		refresh:         []string{"update"},
		simulate:        []string{"-s", "install", "--no-install-recommends"},
		install:         []string{"-y", "-o", "DPkg::Lock::Timeout=300", "install", "--no-install-recommends"},
		simulateRemoval: []string{"-s", "purge"},
		remove:          []string{"-y", "-o", "DPkg::Lock::Timeout=300", "purge"},
		news:            func(said string) []string { return names(aptNews, said) },
		gone:            func(said string) []string { return names(aptGone, said) },
		byHand:          "sudo apt-get purge ",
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
		return p, true
	}
	return packager{}, false
}

func (l linux) missing() string {
	if p, ok := l.packager(); ok {
		return "QEMU, which runs virtual machines, is installed from the packages of your system: " + strings.Join(p.packages[runtime.GOARCH], ", ")
	}
	return "QEMU, which runs virtual machines"
}

func (l linux) simulate(ctx context.Context, p packager, args []string, packages []string) (string, error) {
	said, err := l.run(ctx, p.program, slices.Concat(args, packages)...)
	if p.mayFailSimulations && strings.Contains(said, "Transaction Summary") {
		err = nil
	}
	return said, err
}

func (l linux) install(ctx context.Context, detail func(string), note func(func(*computer)) error) error {
	p, ok := l.packager()
	if !ok {
		return errors.New("Setup does not know how this system installs programs. Install QEMU 7.2 or newer, then run this again")
	}
	packages := p.packages[runtime.GOARCH]
	detail("Asking " + p.program + " what it needs")
	said, err := l.simulate(ctx, p, p.simulate, packages)
	if p.refresh != nil && (err != nil || len(p.news(said)) == 0) { // it may never have asked which packages there are
		if _, err := l.run(ctx, p.program, p.refresh...); err != nil {
			return err
		}
		said, err = l.simulate(ctx, p, p.simulate, packages)
	}
	if err != nil {
		return err
	}
	if err := note(func(c *computer) { c.Packages = append(c.Packages, p.news(said)...) }); err != nil {
		return err
	}
	detail("Installing " + strings.Join(packages, ", "))
	before := l.accounts()
	_, err = l.run(ctx, p.program, slices.Concat(p.install, packages)...)
	made := slices.DeleteFunc(l.accounts(), func(account string) bool { return slices.Contains(before, account) })
	return errors.Join(err, note(func(c *computer) { c.Accounts = append(c.Accounts, made...) }))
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
func (l linux) aboutPackages(ctx context.Context, before computer, isQuiet bool, screen *terminal.Screen) ([]trace, []terminal.Row, error) {
	p, ok := l.packager()
	if len(before.Packages) == 0 || !ok {
		return nil, nil, nil
	}
	var ours []string // that are still there
	for _, name := range before.Packages {
		if l.isInstalled(ctx, p, name) {
			ours = append(ours, name)
		}
	}
	if len(ours) == 0 {
		return nil, nil, nil
	}
	stays := func(why string) []terminal.Row {
		return []terminal.Row{{Name: "QEMU", Text: why + " To remove what setup installed: " + p.byHand + strings.Join(ours, " ")}}
	}
	said, err := l.simulate(ctx, p, p.simulateRemoval, ours)
	if err != nil {
		return nil, stays("It stays, because " + p.program + " could not say what else needs it."), nil
	}
	others := slices.DeleteFunc(p.gone(said), func(name string) bool { return slices.Contains(ours, strings.TrimSuffix(name, "*")) })
	if len(others) > 0 {
		return nil, stays("It stays, because these need it: " + strings.Join(others, ", ") + "."), nil
	}
	if !isQuiet {
		screen.Say("Remove QEMU too?", fmt.Sprintf("Setup installed it for the VPS, in %d packages. Nothing else needs them. If you use QEMU yourself by now, keep them.", len(ours)))
		chosen, err := screen.Choose([]terminal.Option{{Name: "Remove", Detail: "as it was before setup"}, {Name: "Keep", Detail: "leave the packages where they are"}})
		if err != nil {
			return nil, nil, err
		}
		if chosen == 1 {
			return nil, stays("It stays, as you wanted."), nil
		}
	}
	return []trace{{name: "QEMU", remove: func(ctx context.Context, step *terminal.Step) error {
		step.Detail("Removing " + strconv.Itoa(len(ours)) + " packages")
		if _, err := l.run(ctx, p.program, slices.Concat(p.remove, ours)...); err != nil {
			return err
		}
		l.removeAccounts(ctx, before.Accounts)
		return nil
	}}}, nil, nil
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

func unitNames() (names []string) {
	entries, _ := units.ReadDir("units")
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (l linux) serviceFiles() (files []string) {
	for _, name := range unitNames() {
		files = append(files, l.path(path.Join(unitFolder, name)))
	}
	return files
}

func (l linux) prepare(ctx context.Context) error {
	for _, account := range []string{machineAccount, agentAccount} {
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
	h := host{system: l}
	for i, file := range l.serviceFiles() {
		raw, err := units.ReadFile("units/" + unitNames()[i])
		if err != nil {
			return err
		}
		if err := h.place(file, bytes.ReplaceAll(raw, []byte("@KVM@"), []byte(group)), 0o644, ""); err != nil {
			return err
		}
	}
	trigger := placesIn(l.root).trigger
	if !exists(trigger) {
		if err := h.place(trigger, nil, 0o644, agentAccount); err != nil {
			return err
		}
	}
	return l.systemctl(ctx, "daemon-reload")
}

// kvmGroup is the one that may use /dev/kvm. Its name is not the same everywhere, and when all may use it, there is none.
func (l linux) kvmGroup() (string, error) {
	var stat syscall.Stat_t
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
	return l.systemctl(ctx, "enable", "--now", machineService(name))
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

func (l linux) agentTrace(h host) trace {
	services := []string{"vps-host-update.path", "vps-host-update.service", "vps-host-recover.service", agentService}
	files := []string{filepath.Join(h.settings, agentKey), h.settingsOf("agent"), h.updates, filepath.Dir(h.trigger)}
	return trace{
		name:  "VPS Agent",
		found: func(context.Context) ([]finding, error) { return findAll(files...) },
		remove: func(ctx context.Context, _ *terminal.Step) error {
			for _, service := range services { // first of all what could put programs back
				if !exists(l.path(path.Join(unitFolder, service))) {
					continue
				}
				if err := l.systemctl(ctx, "stop", service); err != nil {
					return err
				}
				// Not every one of them starts with the computer, and disable says so.
				_ = l.systemctl(ctx, "disable", service)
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
		found, _ := filepath.Glob(l.path(path.Join(unitFolder, "multi-user.target.wants", pattern)))
		links = append(links, found...)
	}
	return links
}

const socketFolder = "/run/vps-host"

func (l linux) servicesTrace() trace {
	awake := "vps-awake.service"
	files := append(l.serviceFiles(), l.path(socketFolder))
	return trace{
		name:  "Services",
		found: func(context.Context) ([]finding, error) { return findAll(append(l.links(), files...)...) },
		remove: func(ctx context.Context, _ *terminal.Step) error {
			if exists(l.path(path.Join(unitFolder, awake))) {
				if err := l.systemctl(ctx, "stop", awake); err != nil {
					return err
				}
			}
			var err error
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

func (l linux) firewallTrace(h host) trace {
	open := func(ctx context.Context) (rules []string, err error) {
		before, _, err := h.computerBefore()
		if err != nil {
			return nil, err
		}
		for _, rule := range before.Firewall {
			program, port, _ := strings.Cut(rule, " ")
			switch program {
			case "ufw":
				said, e := l.run(ctx, "ufw", "show", "added")
				if e != nil && exists(l.path("/usr/sbin/ufw")) {
					err = errors.Join(err, e)
				} else if strings.Contains(said, " "+port+" comment '"+ruleComment+"'") {
					rules = append(rules, rule)
				}
			case "firewalld":
				if !exists(l.path("/usr/bin/firewall-cmd")) {
					continue
				}
				if _, e := l.run(ctx, "firewall-cmd", "--state"); e != nil {
					err = errors.Join(err, fmt.Errorf("The firewall does not run, so nobody can say whether UDP port %s is open in it: %w", port, e))
				} else if _, e := l.run(ctx, "firewall-cmd", "--permanent", "--query-port="+port); e == nil {
					rules = append(rules, rule)
				}
			}
		}
		return rules, err
	}
	return trace{
		name: "Firewall",
		found: func(ctx context.Context) (list []finding, err error) {
			rules, err := open(ctx)
			for _, rule := range rules {
				list = append(list, finding{text: "the rule " + rule})
			}
			return list, err
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			rules, err := open(ctx)
			for _, rule := range rules {
				program, port, _ := strings.Cut(rule, " ")
				if program == "ufw" {
					_, e := l.run(ctx, "ufw", "delete", "allow", port)
					err = errors.Join(err, e)
					continue
				}
				_, err1 := l.run(ctx, "firewall-cmd", "--permanent", "--remove-port="+port)
				_, err2 := l.run(ctx, "firewall-cmd", "--remove-port="+port)
				err = errors.Join(err, err1, err2)
			}
			return err
		},
	}
}

// --- People

func parsePeople(passwd string) (list []person) {
	for line := range strings.Lines(passwd) {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) < 7 || !filepath.IsAbs(fields[5]) {
			continue
		}
		uid, err1 := strconv.Atoi(fields[2])
		gid, err2 := strconv.Atoi(fields[3])
		if err1 == nil && err2 == nil {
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
	return slices.DeleteFunc(list, func(p person) bool {
		var stat syscall.Stat_t
		return syscall.Stat(l.path(p.home), &stat) == nil && int(stat.Uid) != p.uid
	}), nil
}

// owner believes only the number, which sudo sets. A name could belong to somebody else by now.
func (l linux) owner(ctx context.Context) (*person, error) {
	id, err := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	if os.Geteuid() != 0 || err != nil || id == 0 {
		return nil, nil
	}
	said, err := l.run(ctx, "getent", "passwd", strconv.FormatUint(id, 10))
	if list := parsePeople(said); len(list) == 1 {
		return &list[0], nil
	}
	return nil, errors.Join(fmt.Errorf("The user %d, who started sudo, is not known here", id), err)
}

func (l linux) as(ctx context.Context, p person, program string, args ...string) (cmd *exec.Cmd, hasDesktop bool) {
	runtimeDir := fmt.Sprintf("/run/user/%d", p.uid)
	env := []string{"HOME=" + p.home, "USER=" + p.name, "LOGNAME=" + p.name, "PATH=/usr/local/bin:/usr/bin:/bin", "XDG_RUNTIME_DIR=" + runtimeDir}
	command := func(env []string, program string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env, cmd.Dir = env, "/"
		if p.uid != os.Geteuid() {
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(p.uid), Gid: uint32(p.gid)}}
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
