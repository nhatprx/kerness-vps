//go:build linux

package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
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
	"vps-control/internal/config"
	vm "vps-control/internal/machine"
	"vps-control/internal/project"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// whole is an Ubuntu that is the VPS itself. deploy/install.sh does here what it does inside of a virtual machine, and VPS
// Agent, the SSH key and the command vps are those of a computer with a virtual machine. How it stops, starts and goes away is
// in whole_run_linux.go.
type whole struct {
	host
	pc linux // the system of host
}

// hasMachines is why a computer with virtual machines cannot be the VPS itself: both would want the same port, the same key and
// the same place in VPS Agent.
const hasMachines = "This PC has a VPS in a virtual machine: %s. A PC is one or the other. To make it the VPS itself, copy your data out, use the command uninstall, and start again"

const (
	leastWholeMemory = 4  // GB
	leastWholeDisk   = 25 // GB
)

// wholePackages are what deploy/install.sh needs of Ubuntu. Docker is not among them: that of the owner stays as it is, and
// each project has its own.
var wholePackages = []string{"incus", "zfsutils-linux", "iptables", "git", "openssh-client", "curl", "bzip2", "xz-utils"}

// leftByPackages stay when those are purged.
var leftByPackages = []string{"/var/lib/incus", "/var/log/incus", "/var/cache/incus", "/etc/zfs", "/root/.config/incus"}

// asWhole is the same computer, for the way without a virtual machine.
func (h host) asWhole() whole {
	pc := h.system.(interface{ itself() linux }).itself()
	n, _ := h.readWhole()
	pc.isWhole, pc.wants = true, n.Packages
	w := whole{host: h, pc: pc}
	w.host.system = pc
	w.host.isOn = func(context.Context) bool { return w.isRunning() }
	return w
}

func (l linux) itself() linux { return l }

func (w whole) writeWhole(n wholeNote) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return w.place(w.wholePath(), raw, 0o644, "")
}

func (p packager) forWhole(wants []string) packager {
	if len(wants) == 0 {
		wants = wholePackages
	}
	withoutOption := func(args []string) []string {
		return slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--no-install-recommends" })
	}
	p.packages = map[string][]string{runtime.GOARCH: wants}
	p.simulate, p.install = withoutOption(p.simulate), withoutOption(p.install) // like install.sh. Incus needs dnsmasq
	return p
}

// --- Whether this computer can be the VPS

func (h host) mayBeWhole(ctx context.Context) (machine, string) {
	if _, isLinux := h.system.(interface{ itself() linux }); !isLinux { // only in tests of the code for macOS
		return nil, noWholeMac
	}
	w := h.asWhole()
	if err := w.pc.check(ctx); err != nil {
		return nil, err.Error()
	}
	if err := h.noMachines(); err != nil {
		return nil, err.Error()
	}
	for _, file := range []string{"/usr/local/bin/vps-control", "/etc/systemd/system/vps-control.service", "/var/lib/vps-control"} {
		if exists(w.pc.path(file)) {
			return nil, "This Ubuntu has the programs of a VPS already: " + file + ". It is a virtual machine of VPS Control, or somebody has run deploy.sh for it."
		}
	}
	return w, ""
}

// noMachines also counts one of which only files are left: its disk can have what somebody still needs.
func (h host) noMachines() error {
	names, err := h.names()
	if err == nil && len(names) == 0 && !h.isWhole() && h.unfinished() != "" {
		names = []string{h.unfinished()}
	}
	if err == nil && len(names) > 0 {
		err = fmt.Errorf(hasMachines, strings.Join(names, ", "))
	}
	return err
}

func (l linux) checkWhole(ctx context.Context) error {
	about := map[string]string{}
	raw, _ := os.ReadFile(l.path("/etc/os-release"))
	for line := range strings.Lines(string(raw)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		about[name] = strings.Trim(value, `"'`)
	}
	version, _ := strconv.ParseFloat(about["VERSION_ID"], 64)
	switch {
	case about["ID"] != "ubuntu":
		return errors.New(noWhole + "This one runs " + cmp.Or(about["PRETTY_NAME"], "another Linux") + ". Choose the virtual machine.")
	case version < 24.04:
		return errors.New(noWhole + "This one is " + cmp.Or(about["PRETTY_NAME"], "older") + ". Update Ubuntu first, or choose the virtual machine.")
	case runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64":
		return errors.New("This processor is not supported. The VPS needs 64 bits, from Intel, AMD or ARM.")
	}
	inside, _ := l.run(ctx, "systemd-detect-virt", "--container") // it fails when there is none
	if inside = strings.TrimSpace(inside); inside != "" && inside != "none" || exists(l.path("/run/systemd/container")) || exists(l.path("/.dockerenv")) {
		return errors.New("This Ubuntu runs inside of a container, which cannot run instances. Start this on the computer itself.")
	}
	return nil
}

func (w whole) projects() *project.Manager {
	return project.New(w.pc.path(project.Socket), func() uint64 { return 0 })
}

const lookParts = "Incus and ZFS"

// wholeFacts are what the pages show.
type wholeFacts struct {
	address    netip.Addr
	name       string
	missing    []string
	hasDesktop bool
}

// lookWhole changes nothing. Whatever would make the installation fail in its middle has to show here.
func (w whole) lookWhole(ctx context.Context) (f wholeFacts, err error) {
	steps := w.screen.Work(terminal.Page{Title: "Is this computer ready?", Text: "Nothing is changed yet."}, lookSystem, lookPower, lookRoom, lookLine, lookParts)
	defer steps.End()
	for _, part := range []struct {
		name string
		look func() (string, error)
	}{
		{lookSystem, func() (string, error) { return "fits", w.pc.check(ctx) }},
		{lookPower, w.lookPower},
		{lookRoom, w.lookRoom},
		{lookLine, func() (text string, err error) { f.address, err = w.lookLine(); return "connected", err }},
		{lookParts, func() (text string, err error) {
			f.missing, err = w.lookPackages(ctx)
			return aboutMissing(f.missing), err
		}},
	} {
		err := steps.Run(part.name, func(step *terminal.Step) error {
			text, err := part.look()
			step.Result(text)
			return err
		})
		if err != nil {
			return f, err
		}
	}
	f.name = usualName
	raw, _ := os.ReadFile(w.pc.path("/proc/sys/kernel/hostname"))
	if name := strings.ToLower(strings.TrimSpace(string(raw))); setup.CheckName(name) == nil {
		f.name = name
	}
	f.hasDesktop = w.hasDesktop(ctx)
	return f, nil
}

func aboutMissing(missing []string) string {
	if len(missing) == 0 {
		return "are there"
	}
	return "setup installs what is missing"
}

func (w whole) hasDesktop(ctx context.Context) bool {
	owner, err := w.ownerOrRoot(ctx)
	if err != nil || owner.uid == 0 {
		return false
	}
	_, hasDesktop := w.system.as(ctx, owner, "true")
	return hasDesktop
}

func (w whole) lookPower() (string, error) {
	bytes, err := w.system.memory()
	gb := int((bytes + gigabyte/2) / gigabyte)
	if err == nil && !w.isSmall && gb < leastWholeMemory {
		err = fmt.Errorf("The VPS needs at least %d GB of memory, and this computer has %d GB", leastWholeMemory, gb)
	}
	return fmt.Sprintf("%d threads, %d GB", runtime.NumCPU(), gb), err
}

func (w whole) lookRoom() (string, error) {
	var disk syscall.Statfs_t
	folder := w.pc.path("/var/lib")
	if err := syscall.Statfs(folder, &disk); err != nil {
		return "", fmt.Errorf("Could not look at the disk: %w", err)
	}
	free := int(disk.Bavail * uint64(disk.Bsize) / gigabyte)
	if !w.isSmall && free < leastWholeDisk {
		return "", fmt.Errorf("The VPS needs at least %d GB of free disk space in %s, and there are %d GB", leastWholeDisk, folder, free)
	}
	return fmt.Sprintf("%d GB", free), nil
}

func (w whole) lookLine() (netip.Addr, error) {
	address, err := netip.ParseAddrPort(tunnel.OwnAddress(tunnel.Port))
	if err != nil {
		return netip.Addr{}, errors.New("This computer has no network. Connect it, then try again")
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: tunnel.Port})
	if err != nil {
		return netip.Addr{}, fmt.Errorf("Another program uses UDP port %d of this computer, perhaps WireGuard. The VPS needs it. Give that program another port, then try again (%w)", tunnel.Port, err)
	}
	return address.Addr(), conn.Close()
}

// lookPackages also finds what others have made under the names that the VPS needs.
func (w whole) lookPackages(ctx context.Context) (missing []string, err error) {
	p, ok := w.pc.packager()
	if !ok || p.program != "apt-get" {
		return nil, errors.New("This Ubuntu has no apt-get, and setup does not know how to install programs without it")
	}
	if _, err := w.pc.run(ctx, "modinfo", "zfs"); err != nil && !exists(w.pc.path("/sys/module/zfs")) {
		return nil, errors.New("The kernel of this Ubuntu has no ZFS, which gives each instance its disk. Start the usual kernel of Ubuntu (linux-image-generic), then try again")
	}
	if !w.isWhole() {
		if socket := w.pc.path(project.Socket); project.IsThere(socket) {
			found, err := w.projects().Look(ctx)
			if err != nil {
				return nil, fmt.Errorf("Incus is on this computer, but it does not answer: %w", err)
			}
			if found.HasPool || !found.IsEmpty() {
				return nil, errors.New("The Incus of this computer has a storage called projects already, or something else with a name that VPS Control needs. Rename or remove it, then try again. Everything else in Incus can stay")
			}
		}
		if slices.Contains(w.pc.pools(ctx), "projects") {
			return nil, errors.New("This computer has a ZFS pool called projects already, and VPS Control needs that name. Export it, or give it another name, then try again. Other pools can stay")
		}
	}
	for _, name := range wholePackages {
		if !w.pc.hasPackage(ctx, name) {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

// hasPackage is false for one of which only the settings are left.
func (l linux) hasPackage(ctx context.Context, name string) bool {
	said, err := l.run(ctx, "dpkg-query", "-W", "-f", "${db:Status-Status}", name)
	return err == nil && said == "installed"
}

// pools are the disks of ZFS. Without ZFS there are none.
func (l linux) pools(ctx context.Context) []string {
	said, _ := l.run(ctx, "zpool", "list", "-H", "-o", "name")
	return strings.Fields(said)
}

// --- The questions

var wholeParts = []string{"Computer", "Password", "SSH key", "USB stick", "Address", "Install"}

func (w whole) add(ctx context.Context, o options, atStop func(putBack func())) error {
	switch {
	case o.port != 0:
		return errNoOtherPort
	case w.isWhole():
		return errIsWhole
	}
	return w.ask(ctx, atStop)
}

var errNoOtherPort = fmt.Errorf("--port is only for a virtual machine. A PC that is the VPS itself uses UDP port %d", tunnel.Port)

func (w whole) resume(ctx context.Context, o options, atStop func(putBack func())) error {
	if o.port != 0 {
		return errNoOtherPort
	}
	if w.unfinished() == "" {
		return errors.New("There is no installation to go on with")
	}
	if !exists(w.key(usualName, "")) { // cut off before there was anything to go on with
		return w.ask(ctx, atStop)
	}
	free, err := w.hold()
	if err != nil {
		return err
	}
	defer free()
	return inSetup(w.screen, wholeParts, w.openDashboard, func(at func(int)) (*ready, error) {
		at(len(wholeParts) - 1)
		return w.install(ctx)
	})
}

func (w whole) ask(ctx context.Context, atStop func(putBack func())) error {
	key := w.host.newSpareKey(usualName)
	key.isBegun = func(public string) bool {
		raw, _ := os.ReadFile(w.key(usualName, "config.json"))
		n, _ := w.readWhole()
		return n.IsReady || public != "" && strings.Contains(string(raw), public)
	}
	usb := &sticks{pc: w.pc, isSmall: w.isSmall}
	atStop(func() { key.cancel(); usb.letGo() })
	defer usb.letGo()
	return key.end(w.screen, inSetup(w.screen, wholeParts, w.openDashboard, func(at func(int)) (*ready, error) {
		f, err := w.lookWhole(ctx)
		if err != nil {
			return nil, err
		}
		server := setup.Server{Name: f.name}
		err = askAll(func(i int) { at(i + 1) }, []question{
			{ask: func(canGoBack bool) error { return askWholePassword(key.window, &server, canGoBack) }},
			{ask: key.show},
			{ask: func(canGoBack bool) error { return usb.ask(ctx, key, canGoBack) }},
			{ask: func(canGoBack bool) error {
				return key.window.Confirm(terminal.Page{Title: "Ready to install", CanGoBack: canGoBack,
					Text: "It takes 5 to 15 minutes. Ubuntu, your files and your programs stay as they are."}, "install", f.summary(key.public, usb.where(key.saved))...)
			}},
		})
		if err != nil {
			return nil, err
		}
		if !key.has(key.public) {
			return nil, errKeyIsGone
		}
		server.HostKey = key.public
		free, err := w.begin(ctx, server, f)
		if err != nil {
			return nil, err
		}
		defer free()
		key.keep()
		usb.letGo()
		at(len(wholeParts) - 1)
		return w.host.asWhole().install(ctx)
	}))
}

func askWholePassword(win window, server *setup.Server, canGoBack bool) error {
	password, err := win.AskNewPassword(terminal.Page{Title: "Choose a password", CanGoBack: canGoBack,
		Text: "For the dashboard, and to start and stop the VPS. Write it down. Your password of Ubuntu stays as it is."}, config.MinPasswordLength, setup.MaxRootPassword)
	if err == nil {
		server.PasswordHash = config.HashPassword(password)
	}
	return err
}

// show makes the key and says where it is. What is in it never comes to the screen.
func (k *spareKey) show(canGoBack bool) error {
	steps := k.window.Work(terminal.Page{Title: "Making the SSH key"}, stepMakeKey)
	k.lock.Lock()
	err := terminal.ErrStopped
	if !k.isOver {
		err = steps.Run(stepMakeKey, k.makeKey)
	}
	k.lock.Unlock()
	steps.End()
	if err != nil {
		return err
	}
	return k.window.Confirm(terminal.Page{Title: "This PC has an SSH key now", CanGoBack: canGoBack,
		Text: "The commands to stop, start and update the VPS, and to set a new password, need it. Only root can open the file. Its content is secret, so it is not shown."},
		"copy it to a USB stick", terminal.Row{Name: "File", Text: k.store.KeyFile()}, terminal.Row{Name: "Fingerprint", Text: fingerprint(k.public)})
}

func (f wholeFacts) summary(public, spare string) []terminal.Row {
	dashboard := "opens on another device. At the end you get a key file for it"
	if f.hasDesktop {
		dashboard = "http://" + tunnel.LocalHost + " in the browser of this PC"
	}
	rows := []terminal.Row{
		{Name: "Name", Text: f.name},
		{Name: "Dashboard", Text: dashboard},
		{Name: "Other devices", Text: fmt.Sprintf("reach it at %s, UDP port %d", f.address, tunnel.Port)},
		{Name: "Spare key", Text: spare},
		{Name: "Fingerprint", Text: fingerprint(public)},
	}
	if len(f.missing) > 0 {
		rows = append(rows, terminal.Row{Name: "Installs", Text: strings.Join(f.missing, ", ") + ", and what they need"})
	}
	return rows
}

// begin writes down how the computer was, and all that the installation needs. After that it can go on without questions.
func (w whole) begin(ctx context.Context, server setup.Server, f wholeFacts) (free func(), err error) {
	wasThere := exists(w.settings)
	if err := os.MkdirAll(w.settings, 0o755); err != nil {
		return nil, err
	}
	if free, err = w.hold(); err != nil {
		return nil, err
	}
	letGo := free
	defer func() {
		if err != nil {
			if !wasThere && !w.isWhole() {
				_ = errors.Join(os.Remove(w.computerFile()), os.Remove(w.settings))
			}
			letGo()
		}
	}()
	// Another window can have made one while somebody has read the questions.
	if w.isWhole() && w.unfinished() == "" {
		return nil, errIsWhole
	}
	if err := w.noMachines(); err != nil {
		return nil, err
	}
	if !w.isWhole() {
		if err := w.writeBefore(ctx, f); err != nil {
			return nil, err
		}
	}
	files, device, agentClient, err := setup.NewState(w.data, server)
	if err != nil {
		return nil, err
	}
	at := netip.AddrPortFrom(f.address, tunnel.Port)
	files[deviceKey], files[agentKey] = []byte(device.AtPort(at).String()), []byte(agentClient.AtPort(at).String())
	temp, err := os.MkdirTemp(w.data, keysFolder+"new-")
	if err != nil {
		return nil, err
	}
	for name, content := range files {
		err = errors.Join(err, w.place(filepath.Join(temp, name), content, 0o600, ""))
	}
	if err == nil {
		err = os.Rename(temp, w.key(usualName, ""))
	}
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(temp))
	}
	return free, nil
}

// writeBefore comes before the first change. wholeFile is the last one, because it says that there is an installation.
func (w whole) writeBefore(ctx context.Context, f wholeFacts) error {
	n := wholeNote{Name: f.name, User: w.freeAccount(), Packages: f.missing}
	for _, folder := range leftByPackages {
		if !exists(w.pc.path(folder)) {
			n.New = append(n.New, folder)
		}
	}
	raw, _ := os.ReadFile(w.pc.path(cacheLimit))
	n.Cache = strings.TrimSpace(string(raw))
	c := computer{Packages: []string{}, Firewall: []string{}}
	if config := w.pc.path("/root/.config"); !exists(config) { // the command incus makes it
		c.Folders = append(c.Folders, config)
	}
	if exists(w.pc.path("/usr/sbin/ufw")) { // also when it is off: install.sh adds the rule when somebody has turned it on
		rule := fmt.Sprintf("%d/udp", tunnel.Port)
		if said, err := w.pc.run(ctx, "ufw", "show", "added"); err == nil && !strings.Contains(said, " "+rule) {
			c.Firewall = append(c.Firewall, "ufw "+rule)
		}
	}
	if err := w.writeComputer(c); err != nil {
		return err
	}
	return w.writeWhole(n)
}

const cacheLimit = "/sys/module/zfs/parameters/zfs_arc_max"

// freeAccount is the name for who runs the dashboard. In a virtual machine that is vps, and here it can be that of somebody.
func (w whole) freeAccount() string {
	passwd, _ := os.ReadFile(w.pc.path("/etc/passwd"))
	group, _ := os.ReadFile(w.pc.path("/etc/group"))
	names := "\n" + string(passwd) + "\n" + string(group)
	for n := 0; ; n++ {
		name := usualName
		if n > 0 {
			name = "vps-control-owner"
		}
		if n > 1 {
			name += strconv.Itoa(n)
		}
		if !strings.Contains(names, "\n"+name+":") && !exists(w.pc.path("/home/"+name)) {
			return name
		}
	}
}

// --- The installation

const (
	stepPackages = "Install Incus and ZFS"
	stepAccounts = "Make accounts and folders"
)

// install can run again after it was cut off at any moment. Each part looks at what is there already.
func (w whole) install(ctx context.Context) (*ready, error) {
	n, err := w.readWhole()
	if err != nil {
		return nil, err
	}
	before, _, err := w.computerBefore()
	if err != nil {
		return nil, err
	}
	needs := before.AccountsBefore != nil || slices.ContainsFunc(n.Packages, func(name string) bool { return !w.pc.hasPackage(ctx, name) })
	names := []string{stepAccounts, stepInside, stepComputer, stepCommand, stepConnect}
	if needs {
		names = append([]string{stepPackages}, names...)
	}
	steps := w.screen.Work(installPage(n.Name), names...)
	defer steps.End()
	r := &ready{name: n.Name}
	parts := []struct {
		name string
		work func(step *terminal.Step) error
	}{
		{stepPackages, func(step *terminal.Step) error { return w.pc.install(ctx, step.Detail, before, w.note) }},
		{stepAccounts, func(step *terminal.Step) error { return w.makePlaces(ctx, n) }},
		{stepInside, func(step *terminal.Step) error { return w.installSoftware(ctx, n, step) }},
		{stepComputer, func(step *terminal.Step) error { return w.setUpComputer(ctx, n, step) }},
		{stepCommand, func(step *terminal.Step) error { noteSetupSpare(w, mainVPS); w.lastSteps(ctx, step.Warn); return nil }},
		{stepConnect, func(step *terminal.Step) (err error) {
			r.rows, r.hasDashboard, err = w.setUpConnect(ctx, vm.Settings{Name: usualName, Port: tunnel.Port}, step)
			return err
		}},
	}
	for _, part := range parts {
		if part.name == stepPackages && !needs {
			continue
		}
		if err := steps.Run(part.name, part.work); err != nil {
			return nil, fmt.Errorf("%w\n\nTo go on where it stopped, run %s again. It also offers to remove everything", err, npx)
		}
	}
	steps.End()
	r.rows = append(r.rows, w.howToUse()...)
	n.IsReady = true
	if err := w.writeWhole(n); err != nil { // the end: nothing is unfinished any more
		return nil, err
	}
	return r, os.RemoveAll(w.key(usualName, ""))
}

func (w whole) howToUse() []terminal.Row {
	address := cmp.Or(tunnel.OwnAddress(tunnel.Port), fmt.Sprintf("port %d", tunnel.Port))
	return []terminal.Row{
		{Name: "From now on", Text: "Open a new terminal and type: " + w.typed()},
		{Name: "After a restart", Text: "The VPS comes back by itself when it ran before. When the PC is off, press its power button."},
		{Name: "Mac or phone", Text: "On the page Devices, press Add device. A computer gets VPS Connect, a phone the app WireGuard."},
		{Name: "From outside", Text: fmt.Sprintf("In your router, reserve the address of this PC and forward UDP port %d to it: %s", tunnel.Port, address)},
	}
}

const (
	ownerRule = "/etc/sudoers.d/vps-control-owner"
	awakeRule = "/etc/systemd/system/vps-control.service.d/whole.conf"
)

// makePlaces also makes the account that runs the dashboard. It has the rights of root, as in a virtual machine, because the
// dashboard manages all of this PC.
func (w whole) makePlaces(ctx context.Context, n wholeNote) error {
	if err := w.makeFolders(); err != nil {
		return err
	}
	if err := errors.Join(w.system.prepare(ctx), w.placeProgram("vps-agent"), w.placeProgram("vps-setup")); err != nil {
		return err
	}
	home := w.pc.path("/home/" + n.User)
	if _, _, err := w.pc.ids(n.User); err != nil {
		if _, err := w.pc.run(ctx, "useradd", "--system", "--user-group", "--create-home", "--home-dir", home, "--shell", "/bin/bash", "--comment", product, n.User); err != nil {
			return fmt.Errorf("Could not make the account %s: %w", n.User, err)
		}
	}
	rule, text := filepath.Join(w.key(usualName, ""), "sudoers"), []byte(n.User+" ALL=(ALL) NOPASSWD:ALL\n")
	if err := w.place(rule, text, 0o440, ""); err != nil {
		return err
	}
	if _, err := w.pc.run(ctx, "visudo", "-cqf", rule); err != nil { // a broken file can disable sudo
		return err
	}
	awake := "# Keeps this PC from going to sleep, for as long as the VPS runs on it.\n[Unit]\nWants=vps-awake.service\n"
	return errors.Join(
		w.place(w.pc.path(ownerRule), text, 0o440, ""),
		os.MkdirAll(filepath.Dir(w.pc.path(awakeRule)), 0o755), w.place(w.pc.path(awakeRule), []byte(awake), 0o644, ""),
		w.placeState(n.User))
}

// placeState brings the settings of the dashboard. One that has run already keeps its own.
func (w whole) placeState(user string) error {
	uid, gid, err := w.pc.ids(user)
	if err != nil {
		return err
	}
	folder := w.pc.path("/var/lib/vps-control")
	if err := os.Mkdir(folder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := os.Lchown(folder, uid, gid); err != nil {
		return err
	}
	for _, name := range setup.StateFiles {
		to := filepath.Join(folder, name)
		if info, err := os.Lstat(to); err == nil && info.Size() > 0 {
			continue
		}
		raw, err := os.ReadFile(w.key(usualName, name))
		if err == nil {
			err = w.place(to, raw, 0o600, user)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (w whole) installSoftware(ctx context.Context, n wholeNote, step *terminal.Step) error {
	step.Detail("Starting. All of this takes 5 to 15 minutes")
	files, err := w.filesForVPS()
	if err != nil {
		return err
	}
	folder := w.key(usualName, "install")
	if err := errors.Join(os.RemoveAll(folder), os.Mkdir(folder, 0o700)); err != nil {
		return err
	}
	for name, content := range files {
		if err := w.place(filepath.Join(folder, name), content, 0o600, ""); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, setupWithin)
	defer cancel()
	if err := runScript(ctx, func(line string) { step.Detail(strings.TrimSuffix(line, "…")) }, "sh", filepath.Join(folder, "install.sh"), n.User); err != nil {
		return err
	}
	step.Detail("Starting the dashboard")
	return w.waitForDashboard(ctx)
}

// runScript tells each line that the program says. A test can change it.
var runScript = func(ctx context.Context, each func(line string), program string, args ...string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = cleanEnvironment()
	cmd.WaitDelay = 5 * time.Second // a program that it has left behind can keep the pipe open
	out, in := io.Pipe()
	cmd.Stdout, cmd.Stderr = in, in
	said := make(chan string)
	go func() {
		var all strings.Builder
		for lines := bufio.NewScanner(out); lines.Scan(); {
			all.WriteString(lines.Text() + "\n")
			each(lines.Text())
		}
		_, _ = io.Copy(io.Discard, out) // a line can be too long for the scanner
		said <- all.String()
	}()
	err := cmd.Run()
	in.Close()
	if text := <-said; err != nil {
		return fmt.Errorf("The software could not be installed: %w\n%s", err, lastLines(text, 5))
	}
	return nil
}

const dashboardService = "vps-control.service"

// waitForDashboard waits until devices can connect.
func (w whole) waitForDashboard(ctx context.Context) error {
	for end := time.Now().Add(connectWithin); ; {
		if w.isListening() {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return errors.Join(errors.New("The dashboard does not start. "+lastLines(w.pc.journal(ctx, dashboardService), 5)), ctx.Err())
		}
		select {
		case <-ctx.Done():
		case <-time.After(lookEvery):
		}
	}
}

// isListening finds the UDP port in what the kernel says, so that nobody has to take it for a moment.
func (w whole) isListening() bool {
	want := fmt.Sprintf(":%04X", tunnel.Port)
	for _, file := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		raw, _ := os.ReadFile(w.pc.path(file))
		for line := range strings.Lines(string(raw)) {
			if fields := strings.Fields(line); len(fields) > 1 && strings.HasSuffix(fields[1], want) {
				return true
			}
		}
	}
	return false
}

// setUpComputer is like that of a computer with a virtual machine, but there is nothing to share out.
func (w whole) setUpComputer(ctx context.Context, n wholeNote, step *terminal.Step) error {
	if err := w.system.openPort(ctx, tunnel.Port, func(rule string) error {
		return w.note(func(c *computer) { c.Firewall = append(c.Firewall, rule) })
	}); err != nil {
		step.Warn("The firewall may keep other devices away from the VPS: " + err.Error())
	}
	step.Detail("Starting VPS Agent, which reads the temperature and updates the command vps")
	client, err := readKey(w.key(usualName, agentKey))
	if err != nil {
		return err
	}
	raw, err := json.Marshal(agent.Settings{VMName: n.Name, Whole: true})
	if err != nil {
		return err
	}
	err = errors.Join(
		w.makeAgentState(usualName), w.place(filepath.Join(w.agentConfig(usualName), agentSettings), raw, 0o644, ""),
		w.place(w.agentFile(usualName), []byte(here(client, tunnel.Port).String()), 0o400, agentAccount))
	if err == nil {
		err = w.system.restartAgent(ctx)
	}
	if err == nil {
		err = w.waitForAgent(ctx, agent.ConnectedTo(n.Name))
	}
	return err
}
