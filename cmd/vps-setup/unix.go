//go:build !windows

package main

import (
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
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"vps-control/internal/agent"
	"vps-control/internal/elevate"
	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	vm "vps-control/internal/machine"
	"vps-control/internal/release"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// guest is a computer that has no VPS. It can only connect to one.
type guest struct {
	config, cache string // folders of this person
	unit          string // the file that starts VPS Connect
	self          string
	runConnect    func(args ...string) (int, error)
}

// newGuest needs the folder for caches of this person, and the file that starts VPS Connect. They differ per system.
func newGuest(cache, unit string) guest {
	config, _ := os.UserConfigDir()
	self, _ := os.Executable()
	return guest{config: filepath.Join(config, product), cache: filepath.Join(cache, "vps-controller"), unit: unit, self: self, runConnect: runConnect}
}

var (
	errNotYet = errors.New("This computer cannot have a VPS of its own yet. Today, only Windows with Hyper-V and Linux with KVM can.\n" +
		"To open the dashboard of a VPS that you have, use its key file:\n  " + npx + " connect KEY_FILE.conf")
	errNone = errors.New("There is no VPS on this computer")
)

func (g guest) isHere() bool                                     { return exists(g.config) || exists(g.unit) }
func (g guest) isUnfinished() bool                               { return false }
func (g guest) needsRights() bool                                { return false }
func (g guest) list(context.Context) ([]vps, error)              { return nil, nil }
func (g guest) installed(context.Context) string                 { return "" } // VPS Connect compares by itself
func (g guest) add(context.Context, options, func(func())) error { return errNotYet }
func (g guest) resume(context.Context, func(func())) error       { return errNotYet }
func (g guest) installPrograms(context.Context) error            { return errNotYet }
func (g guest) start(context.Context, vps) error                 { return errNone }
func (g guest) stop(context.Context, vps) error                  { return errNone }
func (g guest) console(context.Context, vps) error               { return errNone }
func (g guest) tracesOf(vps) [][]trace                           { return nil }
func (g guest) former(name string) vps                           { return vps{Name: name} }
func (g guest) obstacles(context.Context, string) error          { return nil }
func (g guest) reach(context.Context, vps, func(func())) (connection, error) {
	return connection{}, errNoKey
}
func (g guest) connect(context.Context, string) (bool, error) { return false, nil }

func (g guest) questions(context.Context, bool) ([]trace, []terminal.Row, error) {
	return nil, nil, nil
}

// update brings VPS Connect up to date, which is all there is.
func (g guest) update(context.Context) error {
	if !g.isHere() {
		return errors.New("There is nothing of VPS Control on this computer")
	}
	code, err := g.runConnect("connect") // it keeps its key
	if err == nil && code != exitDone {
		err = errors.New("Could not update VPS Connect")
	}
	return err
}

func (g guest) elsewhere() []terminal.Row { return nil }

func (g guest) warning() string {
	return "The VPS itself stays as it is. " + allKeysGo
}

func (g guest) status() []terminal.Row {
	text := "not installed"
	if g.isHere() {
		text = "installed"
	}
	return []terminal.Row{{Name: "VPS Connect", Text: text}}
}

func (g guest) open(address string) error { return exec.Command(browser(), address).Run() }

func browser() string {
	if runtime.GOOS == "darwin" {
		return "open"
	}
	return "xdg-open"
}

func (g guest) mayUninstall() error {
	if person, err := elevate.Person(); err != nil || person != nil {
		return errors.Join(errors.New("Run this without sudo. VPS Connect belongs to you, and not to root"), err)
	}
	return nil
}

func (g guest) traces() []trace {
	return []trace{
		{
			name:  "VPS Connect",
			found: func(context.Context) ([]finding, error) { return findAll(g.config, g.unit) },
			remove: func(context.Context, *terminal.Step) error {
				if code, err := g.runConnect("disconnect"); err != nil || code != exitGone {
					return errors.Join(errors.New("Could not remove it"), err)
				}
				return nil
			},
		},
		{
			name: "Downloads",
			found: func(context.Context) ([]finding, error) {
				list, err := findAll(g.cache)
				if len(list) > 0 && isBelow(g.self, g.cache) {
					list[0].stays = staysInCache
				}
				return list, err
			},
			remove: func(context.Context, *terminal.Step) error { return os.RemoveAll(g.cache) },
		},
	}
}

const staysInCache = "This program runs from there. The command that started it deletes the folder at the end"

// host is a computer that runs its VPS with programs of ours. Hyper-V does all that by itself on Windows. What differs
// between Linux and macOS is in system.
type host struct {
	guest
	places
	system
	screen      *terminal.Screen
	payload     fs.FS
	supervisor  func(name string) vm.Client
	download    func(ctx context.Context, path string, progress func(done, total int64)) error
	isRoot      bool
	isSmall     bool // for the test on a small computer
	sparePlaces func() []place
}

// places are the folders of the computer. Only root can write there.
type places struct {
	programs string // vps-setup and vps-agent
	settings string
	data     string // one folder for each VPS, and what setup needs until it is done
	updates  string // how the last update of the programs went
	trigger  string // the agent touches this file when it wants an update
	command  string // the link that somebody types
}

func (p places) program(name string) string    { return filepath.Join(p.programs, name) }
func (p places) settingsOf(name string) string { return filepath.Join(p.settings, name+".json") }
func (p places) folder(name string) string     { return filepath.Join(p.data, name) }

// key is a file that an installation keeps until it is complete. Without these keys nobody gets into the VPS. While the
// folder is there, the installation is not complete.
func (p places) key(name, file string) string {
	return filepath.Join(p.data, keysFolder+name, file)
}

const (
	keysFolder = "keys-"
	agentKey   = "agent.conf"
	deviceKey  = "device.conf" // of this computer
	planFile   = "plan.json"   // what the owner answered, until the VPS is made
	diskFile   = "disk.raw"
	seedFile   = "seed.iso"
	imageFile  = "ubuntu.img"
	newFile    = ".new" // the end of a file that is not complete yet

	// keyCopy is for the owner to take to another computer, when this one has no desktop.
	keyCopy = "vps-key"

	leastMemory = 8  // GB
	leastDisk   = 60 // GB
	gigabyte    = 1 << 30

	// smallTest makes the smallest VPS, on any computer. It is only for deploy/test-host.sh.
	smallTest = "VPS_TEST_SMALL"
)

// These can wait shorter in tests.
var (
	setupWithin   = time.Hour // inside the VPS; mostly downloads
	connectWithin = 2 * time.Minute
	beginsWithin  = 30 * time.Second
	lookEvery     = time.Second
)

// person is an account of this computer.
type person struct {
	name, home string
	uid, gid   int
}

// system is what the parts below need from Linux or macOS.
type system interface {
	check(ctx context.Context) error // whether a VPS can run here
	memory() (int64, error)
	hypervisor(ctx context.Context) (program, firmware string, err error)
	// install gets the hypervisor. With note it writes down what will be new, before that changes.
	install(ctx context.Context, detail func(string), before computer, note func(add func(*computer)) error) error
	missing() string // what install is going to do, for the owner

	prepare(ctx context.Context) error // accounts, services and folders. It may run again
	ids(account string) (uid, gid int, err error)
	serviceFiles() []string // their paths
	startVPS(ctx context.Context, name string) error
	startsAtBoot(name string) bool
	setStartsAtBoot(ctx context.Context, name string, isOn bool) error // leaves one that runs as it is
	killVPS(ctx context.Context, name string) error                    // it does not start again
	awakeVPSs(ctx context.Context) (names []string, err error)
	lastWords(ctx context.Context, name string) string
	restartAgent(ctx context.Context) error // also starts it with the computer from now on
	agentSaid(ctx context.Context) string   // since its last start
	openPort(ctx context.Context, port uint16, note func(rule string) error) error

	owner(ctx context.Context) (*person, error) // who started sudo, or nil when root did it
	people(ctx context.Context) ([]person, error)
	// as is a command with the rights of this person, and the surroundings of their desktop when they have one.
	as(ctx context.Context, p person, program string, args ...string) (cmd *exec.Cmd, hasDesktop bool)
	connectUnit(home string) string // the file that starts VPS Connect of a person
	cacheOf(home string) string

	// pauseConnect stops VPS Connect of a person, because the VPS answers only one of two programs with the same key. Before
	// that, it tells atStop how to start it again.
	pauseConnect(ctx context.Context, p person, atStop func(goOn func())) error

	// What install, prepare and openPort have made, for a removal.
	agentTrace(h host) trace
	firewallTrace(h host) trace
	servicesTrace() trace
	accountsTrace() trace
	aboutPackages(ctx context.Context, before computer, note func(func(*computer)) error, isQuiet bool, screen *terminal.Screen) ([]trace, []terminal.Row, error)
}

func (h host) hasHost() bool {
	return h.hasCommand() || exists(h.programs) || exists(h.settings) || exists(h.data) || slices.ContainsFunc(h.system.serviceFiles(), exists)
}

func (h host) isHere() bool       { return h.hasHost() || h.guest.isHere() }
func (h host) isUnfinished() bool { return exists(h.key(usualName, "")) }

// needsRights is false on a computer that is only connected to a VPS, which can also be that of somebody without sudo.
func (h host) needsRights() bool { return h.hasHost() || !h.guest.isHere() }

// installed is the version of the programs of root. Everything replaces the agent before vps-setup, so when that was cut off,
// the agent is the newer one.
func (h host) installed(ctx context.Context) string {
	if version := hostupdate.Proven(h.workFolder()); version != "" {
		return version // of what works. The programs are those of an update that is not finished, or can be
	}
	version, agent := hostupdate.VersionOf(ctx, h.program("vps-setup")), hostupdate.VersionOf(ctx, h.program("vps-agent"))
	if version == "" || release.IsNewer(agent, version) {
		return agent
	}
	return version
}

func (h host) status() []terminal.Row {
	if owner, err := h.system.owner(context.Background()); err == nil && owner != nil { // VPS Connect is not that of root
		h.guest.config, h.guest.unit = connectFolder(owner.home), h.system.connectUnit(owner.home)
	}
	if !h.hasHost() {
		return h.guest.status()
	}
	installed := "not known"
	if out, err := exec.Command(h.program("vps-setup"), "version").Output(); err == nil {
		installed = strings.TrimSpace(string(out))
	}
	if h.isUnfinished() {
		installed += ", but the installation did not get to its end"
	}
	rows := []terminal.Row{{Name: "Installed", Text: "version " + installed}}
	return append(rows, h.guest.status()...)
}

func (h host) add(ctx context.Context, o options, atStop func(putBack func())) error {
	if !h.isRoot { // see needsRights
		h.screen.Say("Administrator rights", "This needs the rights of root.")
		args := []string{"add"}
		if o.port != 0 {
			args = append(args, "--port", fmt.Sprint(o.port))
		}
		code, err := elevate.AndWait(args...)
		switch {
		case err != nil || code == exitDone:
			return err
		case code == exitInterrupted:
			return terminal.ErrStopped
		}
		return errors.New("The installation did not get to its end")
	}
	if exists(h.settingsOf(usualName)) {
		return errHasVPS
	}
	return h.run(ctx, plan{Server: setup.Server{Port: uint16(o.port)}}, atStop)
}

// plan is what the owner decided.
type plan struct{ setup.Server }

var (
	errHasVPS = errors.New("This computer has a VPS already, and cannot have several yet. To bring its programs up to date, use the command update")
	errBusy   = errors.New("Another window installs the VPS at this moment. Wait until it is done, or stop it there with Ctrl+C")
)

// hold keeps an installation for this process, for as long as the file is open. The system lets go of it when the process
// ends, however that happens. The keys are the only folder that is there from the first change to the last one.
func (h host) hold() (*os.File, error) {
	keys := h.key(usualName, "")
	folder, err := os.Open(keys)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(folder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		err = errBusy
	}
	if err == nil { // the other one may have ended just now, and deleted the folder
		var opened, now fs.FileInfo
		opened, err = folder.Stat()
		if err == nil {
			now, err = os.Stat(keys)
		}
		if err == nil && !os.SameFile(opened, now) {
			err = errBusy
		}
	}
	if err != nil {
		folder.Close()
		return nil, err
	}
	return folder, nil
}

// obstacles keeps a removal away from an installation that still runs.
func (h host) obstacles(context.Context, string) error {
	if !h.isRoot {
		return nil
	}
	held, err := h.hold()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return held.Close()
}

// resume goes on with an installation, and asks only what nobody has answered yet.
func (h host) resume(ctx context.Context, atStop func(putBack func())) error {
	if !h.isUnfinished() {
		return errors.New("There is no installation to go on with. The command add makes a VPS")
	}
	held, err := h.hold()
	if err != nil {
		return err
	}
	defer held.Close()
	if s, err := vm.Load(h.settingsOf(usualName)); err == nil { // the VPS is made
		return inSetup(h.screen, setupParts, h.openDashboard, func(at func(int)) (*ready, error) {
			at(len(setupParts) - 1)
			steps := h.screen.Work(installing(s.Name), stepInside, stepComputer, stepCommand, stepConnect)
			defer steps.End()
			return h.finish(ctx, s, steps)
		})
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var p plan
	raw, err := os.ReadFile(h.key(usualName, planFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if json.Unmarshal(raw, &p) != nil { // damaged, so somebody is asked again
		p = plan{}
	}
	held.Close() // there may be questions, and run takes it again after them
	return h.run(ctx, p, atStop)
}

func (h host) openDashboard() error { return h.open("http://" + tunnel.LocalHost) }

// facts are what setup needs to know of this computer.
type facts struct {
	threads, memoryGB int
	freeGB            int // where the VPS will be
	address           netip.Addr
	hasHypervisor     bool
}

var setupParts = []string{"Computer", "Name", "Password", "Spare key", "Ready", "Install"}

func (h host) run(ctx context.Context, p plan, atStop func(putBack func())) error {
	spare := h.newSpareKey()
	atStop(func() { spare.cancel() })
	return spare.end(h.screen, inSetup(h.screen, setupParts, h.openDashboard, func(at func(int)) (*ready, error) { return h.setUp(ctx, at, spare, p) }))
}

func (h host) setUp(ctx context.Context, at func(int), spare *spareKey, p plan) (*ready, error) {
	steps := h.screen.Work(terminal.Page{Title: "Is this computer ready?", Text: "Nothing is changed yet."}, looks...)
	f, err := h.look(ctx, cmp.Or(p.Port, tunnel.Port), func(name string, work func() (string, error)) error {
		return steps.Run(name, func(step *terminal.Step) error {
			text, err := work()
			step.Result(text)
			return err
		})
	})
	steps.End()
	if err != nil {
		return nil, err
	}
	hasKey := spare.has(p.HostKey)
	err = askAll(func(i int) { at(i + 1) }, []question{
		{isAnswered: p.Name != "", ask: func(canGoBack bool) error { return askName(spare.window, &p.Server, canGoBack) }},
		{isAnswered: p.RootHash != "", ask: func(canGoBack bool) error { return askPasswords(spare.window, &p.Server, canGoBack) }},
		{isAnswered: hasKey, ask: func(canGoBack bool) error {
			err := spare.ask(p.Name, canGoBack)
			p.HostKey = spare.public
			return err
		}},
		{isAnswered: p.Name != "" && p.RootHash != "" && hasKey, ask: func(canGoBack bool) error {
			return spare.window.Confirm(readyToInstall(canGoBack), "install", h.summary(p, f, spare.saved)...)
		}},
	})
	if err != nil {
		return nil, err
	}
	at(len(setupParts) - 1)
	if !spare.has(p.HostKey) {
		return nil, errKeyIsGone
	}
	p.Computer = f.address // the last one, if the first try was at another place
	held, err := h.begin(p)
	if err != nil {
		return nil, err
	}
	defer held.Close()
	spare.keep()
	return h.install(ctx, p, f)
}

func (h host) summary(p plan, f facts, spare string) []terminal.Row {
	share, _, _ := h.share(f)
	rows := []terminal.Row{
		{Name: "Name", Text: p.Name},
		{Name: "Folder", Text: fmt.Sprintf("%s, up to %d GB, %d vCPU, %d GB of memory", h.folder(usualName), h.diskGB(f), share.CPU, share.MemoryGB)},
	}
	if spare != "" {
		rows = append(rows, terminal.Row{Name: "Spare key", Text: spare})
	}
	rows = append(rows, terminal.Row{Name: "With the computer", Text: "stays off until you type " + commandName + " start"})
	if !f.hasHypervisor {
		rows = append(rows, terminal.Row{Name: "Also", Text: h.system.missing()})
	}
	return rows
}

// share is what the VPS gets at first, and the most that it can get later.
func (h host) share(f facts) (first vm.Share, limitCPU, limitGB int) {
	limitCPU, limitGB = agent.Share(f.threads, f.memoryGB)
	if h.isSmall {
		return vm.Share{CPU: 1, MemoryGB: agent.LeastMemoryGB}, limitCPU, limitGB
	}
	return vm.Share{CPU: limitCPU, MemoryGB: min(max(agent.LeastMemoryGB, f.memoryGB/2), limitGB)}, limitCPU, limitGB
}

func (h host) newSpareKey() *spareKey {
	wasThere := exists(h.data)
	return &spareKey{
		window: windowOf(h.screen), plugIn: "plug it in and mount it, then press Enter here", example: "/media/me/STICK",
		open: func() (hostkey.Store, error) {
			if err := os.MkdirAll(h.data, 0o755); err != nil {
				return hostkey.Store{}, err
			}
			return h.keys(vps{})
		},
		places: h.sparePlaces,
		notPlace: func(folder string) string {
			if !filepath.IsAbs(folder) {
				return "Type the whole path, beginning with /"
			}
			return ""
		},
		isBegun: func(public string) bool {
			var p plan
			raw, _ := os.ReadFile(h.key(usualName, planFile))
			return json.Unmarshal(raw, &p) == nil && p.HostKey == public || exists(h.settingsOf(usualName))
		},
		tidy: func() error {
			if wasThere {
				return nil
			}
			return removeFile(h.data) // it is empty
		},
	}
}

// mediaFolders are where systems put the drives that somebody plugs in, or that he mounts himself.
var mediaFolders = []string{"/media/", "/run/media/", "/mnt/", "/Volumes/"}

// sparePlaces are the drives for a spare key: USB sticks first.
func sparePlaces() (list []place) {
	for _, folder := range hostkey.Spares() {
		isMedia := slices.ContainsFunc(mediaFolders, func(media string) bool { return strings.HasPrefix(folder+"/", media) })
		device, isMount := mountedAt(folder)
		if !isMedia || !isMount || unix.Access(folder, unix.W_OK) != nil {
			continue
		}
		if path, _ := filepath.EvalSymlinks(fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(device), unix.Minor(device))); strings.Contains(path, "/usb") {
			list = append(list, place{name: stick + " " + folder, detail: "unplug it and put it away", folder: folder, isStick: true})
		} else {
			list = append(list, place{name: "Drive " + folder, detail: "another drive or partition", folder: folder})
		}
	}
	sticksFirst(list)
	return list
}

// mountedAt is false for a folder that is only a part of a drive.
func mountedAt(folder string) (device uint64, isMount bool) {
	var this, above unix.Stat_t
	if unix.Stat(folder, &this) != nil || unix.Stat(filepath.Dir(folder), &above) != nil {
		return 0, false
	}
	return uint64(this.Dev), this.Dev != above.Dev
}

const (
	lookSystem = "This system"
	lookPower  = "Processor and memory"
	lookRoom   = "Free space"
	lookLine   = "Network"
	lookVM     = "Virtual machines"
)

var looks = []string{lookSystem, lookPower, lookRoom, lookLine, lookVM}

// look finds out whether a VPS can run here. It changes nothing. each runs one part, whose text is what was found.
func (h host) look(ctx context.Context, port uint16, each func(name string, part func() (string, error)) error) (f facts, err error) {
	err = each(lookSystem, func() (string, error) { return "fits", h.system.check(ctx) })
	if err != nil {
		return f, err
	}
	err = each(lookPower, func() (string, error) {
		bytes, err := h.system.memory()
		f.threads, f.memoryGB = runtime.NumCPU(), int((bytes+gigabyte/2)/gigabyte)
		if err == nil && !h.isSmall && f.memoryGB < leastMemory {
			err = fmt.Errorf("This computer needs at least %d GB of memory, and has %d GB", leastMemory, f.memoryGB)
		}
		return fmt.Sprintf("%d threads, %d GB", f.threads, f.memoryGB), err
	})
	if err != nil {
		return f, err
	}
	err = each(lookRoom, func() (string, error) {
		var disk syscall.Statfs_t
		parent := h.data
		for !exists(parent) {
			parent = filepath.Dir(parent)
		}
		if err := syscall.Statfs(parent, &disk); err != nil {
			return "", fmt.Errorf("Could not look at the disk: %w", err)
		}
		if f.freeGB = int(disk.Bavail * uint64(disk.Bsize) / gigabyte); !h.isSmall && f.freeGB < leastDisk {
			return "", fmt.Errorf("The VPS needs at least %d GB of free disk space in %s, and there are %d GB", leastDisk, parent, f.freeGB)
		}
		return fmt.Sprintf("%d GB", f.freeGB), nil
	})
	if err != nil {
		return f, err
	}
	err = each(lookLine, func() (string, error) {
		address, err := netip.ParseAddrPort(tunnel.OwnAddress(port))
		if err != nil {
			return "", errors.New("This computer has no network. Connect it, then try again")
		}
		f.address = address.Addr()
		conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: int(port)})
		if err != nil {
			return "", fmt.Errorf("Another program uses UDP port %d of this computer, perhaps WireGuard. Stop that program, or choose another port: %s add --port %d (%w)", port, npx, port+1, err)
		}
		return "connected", conn.Close()
	})
	if err != nil {
		return f, err
	}
	return f, each(lookVM, func() (string, error) {
		program, _, err1 := h.system.hypervisor(ctx)
		before, _, err2 := h.computerBefore()
		f.hasHypervisor = program != "" && before.AccountsBefore == nil // QEMU can answer when its packages are only half there
		text := "QEMU is there"
		if !f.hasHypervisor {
			text = "setup installs QEMU"
		}
		return text, errors.Join(err1, err2)
	})
}

func (h host) diskGB(f facts) int {
	if h.isSmall {
		return 15
	}
	return f.freeGB * 4 / 5
}

// begin comes before the first change. Whatever stops the installation after this, it can go on, or be removed.
//
// The questions can have waited for hours. So it looks again whether there is a VPS: create deletes what is in its folder.
func (h host) begin(p plan) (held *os.File, err error) {
	if exists(h.settingsOf(usualName)) {
		return nil, errHasVPS
	}
	if left, _ := os.ReadDir(h.folder(usualName)); len(left) > 0 && !h.isUnfinished() {
		return nil, fmt.Errorf("There are files in %s that no installation here has left behind, perhaps the disk of an earlier VPS. Move away what you still need, and delete the rest. The command uninstall also deletes them", h.folder(usualName))
	}
	if err := errors.Join(os.MkdirAll(h.settings, 0o755), os.MkdirAll(h.data, 0o755)); err != nil {
		return nil, err
	}
	if !exists(h.computerFile()) && !exists(h.settingsOf(usualName)) {
		if err := h.writeComputer(computer{Packages: []string{}, Firewall: []string{}}); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(h.key(usualName, ""), 0o700); err != nil {
		return nil, err
	}
	if held, err = h.hold(); err != nil {
		return nil, err
	}
	if exists(h.settingsOf(usualName)) { // made since the look above
		_ = os.Remove(h.key(usualName, "")) // only when it is empty, so when it is from here
		held.Close()
		return nil, errHasVPS
	}
	raw, err := json.Marshal(p)
	if err == nil {
		err = h.place(h.key(usualName, planFile), raw, 0o600, "")
	}
	if err != nil {
		held.Close()
		return nil, err
	}
	return held, nil
}

// computer is what setup has added to the computer. Only that goes in a removal.
type computer struct {
	Packages []string `json:"packages"`
	Accounts []string `json:"accounts,omitempty"` // that the packages have made. The system leaves them when it removes those
	// AccountsBefore are those that were there, for as long as the installation of the packages is not complete. From them, the
	// next try finds out which ones are new.
	AccountsBefore []string `json:"accountsBefore,omitempty"`
	Firewall       []string `json:"firewall"`
	Folders        []string `json:"folders,omitempty"` // that were not there before, and are not for us alone
}

func (p places) computerFile() string { return p.settingsOf("computer") }

// computerBefore is not known when the file is missing. Then nobody can tell what was there before.
func (p places) computerBefore() (c computer, isKnown bool, err error) {
	raw, err := os.ReadFile(p.computerFile())
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	return c, err == nil, err
}

// writeComputer lets everybody read it, so that uninstall --check works without rights.
func (h host) writeComputer(c computer) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return h.place(h.computerFile(), raw, 0o644, "")
}

// note adds to the list before the change is made. More than there really is does no harm, and less would leave something.
func (h host) note(add func(*computer)) error {
	c, isKnown, err := h.computerBefore()
	if err != nil || !isKnown {
		return err
	}
	add(&c)
	for _, list := range []*[]string{&c.Packages, &c.Accounts, &c.Firewall, &c.Folders} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
	}
	return h.writeComputer(c)
}

// place writes a file that is either the old one or the new one, also when the power goes. account is "" for root.
func (h host) place(path string, content []byte, mode fs.FileMode, account string) error {
	uid, gid := os.Getuid(), os.Getgid()
	if account != "" {
		var err error
		if uid, gid, err = h.system.ids(account); err != nil {
			return err
		}
	}
	_ = os.Remove(path + newFile)
	file, err := os.OpenFile(path+newFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err := errors.Join(err, file.Chown(uid, gid), file.Chmod(mode), file.Sync(), file.Close()); err != nil {
		return errors.Join(err, os.Remove(path+newFile))
	}
	return os.Rename(path+newFile, path)
}

// placeProgram also works for the program that runs right now. In an update it takes itself for vps-setup, and otherwise too:
// that is the one with everything in it.
func (h host) placeProgram(name string) error {
	if name == "vps-setup" {
		if realPath(h.self) == realPath(h.program(name)) {
			return nil
		}
		raw, err := os.ReadFile(h.self)
		if err != nil {
			return err
		}
		return h.place(h.program(name), raw, 0o755, "")
	}
	raw, err := h.ownFile(name)
	if err != nil {
		return err
	}
	return h.place(h.program(name), raw, 0o755, "")
}

// ownFile is one of those that deploy/build.sh puts into this program.
func (h host) ownFile(name string) ([]byte, error) {
	raw, err := fs.ReadFile(h.payload, "payload/"+name)
	if err != nil {
		return nil, errors.New("This is a build for development, without " + name + " in it")
	}
	return raw, nil
}

const (
	stepHypervisor = "Install the virtual machine program"
	stepDownload   = "Download Ubuntu"
	stepCreate     = "Create the virtual machine"
	stepInside     = "Install the software"
	stepComputer   = "Set up this computer"
	stepCommand    = "Add the command vps"
	stepConnect    = "Connect this computer"
)

// install makes the VPS. When it was cut off, everything until the last file of create is made again. finish does the rest.
func (h host) install(ctx context.Context, p plan, f facts) (*ready, error) {
	names := []string{stepDownload, stepCreate, stepInside, stepComputer, stepCommand, stepConnect}
	if !f.hasHypervisor {
		names = append([]string{stepHypervisor}, names...)
	}
	steps := h.screen.Work(installing(p.Name), names...)
	defer steps.End()
	if !f.hasHypervisor {
		err := steps.Run(stepHypervisor, func(step *terminal.Step) error {
			before, _, err := h.computerBefore()
			if err != nil {
				return err
			}
			return h.system.install(ctx, step.Detail, before, h.note)
		})
		if err != nil {
			return nil, err
		}
	}
	image := filepath.Join(h.data, imageFile)
	if err := steps.Run(stepDownload, func(step *terminal.Step) error { return h.download(ctx, image, step.Transfer) }); err != nil {
		return nil, err
	}
	var s vm.Settings
	if err := steps.Run(stepCreate, func(step *terminal.Step) (err error) { s, err = h.create(ctx, p, f, image, step); return err }); err != nil {
		return nil, err
	}
	r, err := h.finish(ctx, s, steps)
	if err == nil {
		r.name = p.Name
	}
	return r, err
}

func (h host) create(ctx context.Context, p plan, f facts, image string, step *terminal.Step) (s vm.Settings, err error) {
	program, firmware, err := h.system.hypervisor(ctx)
	if err == nil && program == "" {
		err = errors.New("The virtual machine program is installed, but it cannot be found")
	}
	if err != nil {
		return s, err
	}
	step.Detail("Making accounts and services")
	if err := h.makeFolders(); err != nil {
		return s, err
	}
	if err := errors.Join(h.system.prepare(ctx), h.placeProgram("vps-agent"), h.placeProgram("vps-setup")); err != nil {
		return s, err
	}
	uid, gid, err := h.system.ids(machineAccount)
	if err != nil {
		return s, err
	}
	folder := h.folder(usualName)
	// The settings are the last file, so what is here comes from a try that was cut off, and nobody has used it.
	if err := errors.Join(os.RemoveAll(folder), os.Mkdir(folder, 0o700), os.Chown(folder, uid, gid)); err != nil {
		return s, err
	}
	disk := filepath.Join(folder, diskFile)
	if err := writeDisk(image, disk, int64(h.diskGB(f))*gigabyte, step.Progress); err != nil {
		return s, err
	}
	step.Detail("Making the virtual machine")
	files, err := h.filesForVPS()
	if err != nil {
		return s, err
	}
	seed, err := setup.NewSeed(h.data, p.Server, files)
	if err != nil {
		return s, err
	}
	share, cpu, limitGB := h.share(f)
	s = vm.Settings{
		Name: usualName, Port: cmp.Or(p.Port, tunnel.Port), Folder: folder, Hypervisor: program, Firmware: firmware,
		LimitCPU: cpu, LimitMemoryGB: limitGB,
	}
	rawShare, err1 := json.Marshal(share)
	rawSettings, err2 := json.Marshal(s)
	err = errors.Join(err1, err2,
		os.Chown(disk, uid, gid),
		h.place(filepath.Join(folder, "share.json"), rawShare, 0o600, machineAccount),
		h.place(filepath.Join(folder, seedFile), seed.CD, 0o600, machineAccount),
		h.place(h.key(usualName, agentKey), []byte(seed.Agent.String()), 0o600, ""),
		h.place(h.key(usualName, deviceKey), []byte(seed.Windows.String()), 0o600, ""))
	if err == nil {
		err = h.place(h.settingsOf(usualName), rawSettings, 0o640, machineAccount)
	}
	if err != nil {
		return s, err
	}
	for _, file := range []string{h.key(usualName, planFile), image} { // from here on, the keys say what is still to do
		if err := os.Remove(file); err != nil {
			step.Warn("Could not delete a file that is not needed any more: " + err.Error())
		}
	}
	step.Result(fmt.Sprintf("in %s, up to %d GB", folder, h.diskGB(f)))
	return s, nil
}

// The accounts that own what a VPS needs. On macOS both are root.
const (
	machineAccount = "vps-host"
	agentAccount   = "vps-agent"
)

// makeFolders notes the ones above ours that this system does not have, because others may use them later.
func (h host) makeFolders() error {
	for _, parent := range []string{filepath.Dir(h.programs), filepath.Dir(h.command)} {
		if exists(parent) {
			continue
		}
		if err := h.note(func(c *computer) { c.Folders = append(c.Folders, parent) }); err != nil {
			return err
		}
	}
	return errors.Join(os.MkdirAll(filepath.Dir(h.command), 0o755), os.MkdirAll(h.programs, 0o755), os.MkdirAll(h.updates, 0o755), os.MkdirAll(h.workFolder(), 0o700), os.MkdirAll(filepath.Dir(h.trigger), 0o755))
}

// writeDisk gives the disk its name when it is complete.
func writeDisk(image, disk string, size int64, progress func(done, total int64)) error {
	in, err := os.Open(image)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(disk+newFile, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	err = setup.WriteRaw(in, out, progress)
	if info, e := out.Stat(); err == nil && e == nil && info.Size() < size { // Ubuntu fills it at its first start
		err = out.Truncate(size)
	}
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(disk+newFile, disk)
}

// filesForVPS is what deploy/install.sh needs. A build without the folder agent-pool has no agent-pool.tar.
func (h host) filesForVPS() (map[string][]byte, error) {
	units, err := fs.Glob(h.payload, "payload/*.service")
	if err != nil {
		return nil, err
	}
	names := []string{"vps-control", "vps-sites", "install.sh"}
	for _, unit := range units {
		names = append(names, path.Base(unit))
	}
	if _, err := fs.Stat(h.payload, "payload/agent-pool.tar"); err == nil {
		names = append(names, "agent-pool.tar")
	}
	files := map[string][]byte{}
	for _, name := range names {
		if files[name], err = h.ownFile(name); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// finish may run again after it failed, and then does every part again. That is quick for what is done.
func (h host) finish(ctx context.Context, s vm.Settings, steps *terminal.Steps) (*ready, error) {
	err := steps.Run(stepInside, func(step *terminal.Step) error {
		step.Detail("Starting. All of this takes 5 to 15 minutes")
		if err := h.system.startVPS(ctx, s.Name); err != nil {
			return err
		}
		if err := h.supervised(ctx, s.Name, vm.Client.Start); err != nil { // somebody may have turned it off
			return err
		}
		if err := h.follow(ctx, s.Name, step); err != nil {
			return fmt.Errorf("%w\n\nTo go on, run %s again. It also offers to remove everything", err, npx)
		}
		// It has the private key of the VPS. QEMU keeps it open until the next restart.
		if err := os.Remove(filepath.Join(s.Folder, seedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			step.Warn("Could not delete the installation CD: " + err.Error())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = steps.Run(stepComputer, func(step *terminal.Step) error {
		if err := h.system.openPort(ctx, s.Port, func(rule string) error {
			return h.note(func(c *computer) { c.Firewall = append(c.Firewall, rule) })
		}); err != nil {
			step.Warn("The firewall may keep other devices away from the VPS: " + err.Error())
		}
		return h.setUpAgent(ctx, s, step)
	})
	r := &ready{name: s.Name}
	if err == nil {
		_ = steps.Run(stepCommand, func(step *terminal.Step) error { h.lastSteps(ctx, step.Warn); return nil })
		err = steps.Run(stepConnect, func(step *terminal.Step) (err error) {
			r.rows, r.hasDashboard, err = h.setUpConnect(ctx, s, step)
			return err
		})
	}
	if err != nil {
		return nil, fmt.Errorf("%w\n\nThe VPS itself is ready, and its keys are safe. To go on, run %s again", err, npx)
	}
	steps.End()
	address := cmp.Or(tunnel.OwnAddress(s.Port), fmt.Sprintf("port %d", s.Port))
	r.rows = append(append(r.rows, useIt(h.typed())...),
		terminal.Row{Name: "From outside", Text: fmt.Sprintf("In your router, reserve the address of this computer and forward UDP port %d to it: %s", s.Port, address)})
	return r, os.RemoveAll(h.key(s.Name, "")) // the end: nothing is unfinished any more
}

// supervised does something with the program that runs the VPS, which needs a moment after its start.
func (h host) supervised(ctx context.Context, name string, do func(vm.Client, context.Context) error) error {
	for end := time.Now().Add(beginsWithin); ; {
		_, err := h.supervisor(name).Now(ctx)
		if err == nil {
			return do(h.supervisor(name), ctx)
		}
		if ctx.Err() != nil || time.Now().After(end) {
			if words := h.system.lastWords(ctx, name); words != "" {
				err = errors.New(words)
			}
			return fmt.Errorf("The VPS does not start: %w", err)
		}
		time.Sleep(lookEvery)
	}
}

// follow shows what the VPS reports over its console until it is ready.
func (h host) follow(ctx context.Context, name string, step *terminal.Step) error {
	ctx, cancel := context.WithTimeout(ctx, setupWithin)
	defer cancel()
	client := h.supervisor(name)
	console, err := client.Console(ctx, true)
	if err != nil {
		return err
	}
	defer console.Close()
	done := make(chan error, 1)
	go func() {
		_, err := setup.Follow(console, step.Detail) // the address inside is of no use to anybody
		done <- err
	}()
	look := time.NewTicker(5 * lookEvery)
	defer look.Stop()
	for failures := 0; ; {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return fmt.Errorf("The VPS is still not ready after %.0f minutes", setupWithin.Minutes())
		case <-look.C:
			// A virtual machine that cannot start says nothing on its console.
			now, err := client.Now(ctx)
			if err == nil && (now.State != vm.Starting || now.Error == "") {
				failures = 0
			} else if failures++; failures == 4 {
				return fmt.Errorf("The VPS does not start: %w", cmp.Or(err, errors.New(now.Error)))
			}
		}
	}
}

func (h host) setUpAgent(ctx context.Context, s vm.Settings, step *terminal.Step) error {
	step.Detail("Starting VPS Agent, which lets the dashboard change CPU and memory")
	client, err := readKey(h.key(s.Name, agentKey))
	if err != nil {
		return err
	}
	raw, err := json.Marshal(agent.Settings{VMName: s.Name, LimitCPU: s.LimitCPU, LimitMemoryGB: s.LimitMemoryGB, Port: s.Port})
	if err != nil {
		return err
	}
	err = errors.Join(
		h.place(filepath.Join(h.settings, agentKey), []byte(here(client, s.Port).String()), 0o400, agentAccount),
		h.place(h.settingsOf("agent"), raw, 0o644, ""))
	if err == nil {
		err = h.system.restartAgent(ctx)
	}
	if err == nil {
		err = h.waitForAgent(ctx)
	}
	return err
}

func readKey(file string) (tunnel.Client, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return tunnel.Client{}, err
	}
	return tunnel.ParseClient(string(raw))
}

// here is a key for use on this computer. Its address at home can change, and this one cannot.
func here(client tunnel.Client, port uint16) tunnel.Client {
	return client.AtPort(netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), port))
}

func (h host) waitForAgent(ctx context.Context) error {
	for end := time.Now().Add(connectWithin); ; {
		said := h.system.agentSaid(ctx)
		if strings.Contains(said, agent.ConnectedLog) {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return errors.Join(errors.New("VPS Agent cannot reach the VPS. "+lastLines(said, 3)), ctx.Err())
		}
		select {
		case <-ctx.Done():
		case <-time.After(lookEvery):
		}
	}
}

// setUpConnect connects the owner's desktop to the VPS. A server has none, so its owner gets the key for another computer.
func (h host) setUpConnect(ctx context.Context, s vm.Settings, step *terminal.Step) (rows []terminal.Row, isConnected bool, err error) {
	owner, err := h.ownerOrRoot(ctx)
	if err != nil {
		return nil, false, err
	}
	client, err := readKey(h.key(s.Name, deviceKey))
	if err != nil {
		return nil, false, err
	}
	if _, hasDesktop := h.system.as(ctx, owner, "true"); hasDesktop && owner.uid != 0 {
		step.Detail("Installing VPS Connect, which opens the dashboard")
		said, code, err := h.connectAs(ctx, owner, []byte(here(client, s.Port).String()), "connect", keepNewer)
		if err == nil && code == exitDone {
			return []terminal.Row{{Name: "Dashboard", Text: "http://" + tunnel.LocalHost}}, true, nil
		}
		step.Warn("This computer is not connected to the VPS: " + cmp.Or(errorText(err), lastLines(said, 5)))
	}
	file, err := giveKey(owner, []byte(client.String()))
	if err != nil {
		return nil, false, fmt.Errorf("Could not write the key file: %w", err)
	}
	return []terminal.Row{{Name: "Dashboard", Text: "Copy the file " + file + " to your own computer, and run there: " + npx + " connect FILE. Then delete both copies"}}, false, nil
}

func (h host) ownerOrRoot(ctx context.Context) (person, error) {
	owner, err := h.system.owner(ctx)
	if err != nil || owner != nil {
		return *cmp.Or(owner, &person{}), err
	}
	people, err := h.system.people(ctx)
	for _, p := range people {
		if p.uid == os.Getuid() {
			return p, nil
		}
	}
	return person{}, errors.Join(errors.New("This computer does not know its own user"), err)
}

// giveKey writes the key into the home folder. Its owner could have put a link there, and an os.Root does not leave the
// folder. A file that is there may be the only key of another VPS.
func giveKey(p person, key []byte) (path string, err error) {
	root, err := os.OpenRoot(p.home)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for n := 1; ; n++ {
		name := keyCopy + ".conf"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.conf", keyCopy, n)
		}
		file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			if raw, _ := readPlain(root, name); string(raw) == string(key) {
				return filepath.Join(p.home, name), nil
			}
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = file.Write(key)
		return filepath.Join(p.home, name), errors.Join(err, file.Chown(p.uid, p.gid), file.Sync(), file.Close())
	}
}

// readPlain reads a small file of somebody else, and does not wait for a pipe that has its name.
func readPlain(root *os.Root, name string) ([]byte, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(errors.New(name+" is not a plain file"), err)
	}
	return io.ReadAll(io.LimitReader(file, 64<<10))
}

// keepNewer is for VPS Connect. It updates itself, so that of a person can be ahead of this program. Then it stays, and only
// takes the key.
const keepNewer = "--keep-newer"

// connectAs runs VPS Connect with the rights of a person and not those of root. With a key, that is its last argument.
func (h host) connectAs(ctx context.Context, p person, key []byte, args ...string) (said string, code int, err error) {
	raw, err := h.ownFile("vps-connect")
	if err != nil {
		return "", exitFailed, err
	}
	dir, err := os.MkdirTemp("", "vps-connect-")
	if err != nil {
		return "", exitFailed, err
	}
	defer os.RemoveAll(dir)
	program := filepath.Join(dir, "vps-connect")
	err = errors.Join(os.WriteFile(program, raw, 0o755), os.Chmod(program, 0o755))
	if key != nil {
		file := filepath.Join(dir, deviceKey)
		err = errors.Join(err, os.WriteFile(file, key, 0o600), os.Chown(file, p.uid, p.gid))
		args = append(args, file)
	}
	// Only now, because that person could put a link in the place of a file that root is going to write.
	if err = errors.Join(err, os.Chown(dir, p.uid, p.gid)); err != nil {
		return "", exitFailed, err
	}
	cmd, _ := h.system.as(ctx, p, program, args...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.Exited() {
		return string(out), exit.ExitCode(), nil
	}
	return string(out), exitDone, err
}

// connect is for sudo: VPS Connect belongs to the person, and not to root.
func (h host) connect(ctx context.Context, keyFile string) (isDone bool, err error) {
	if !h.isRoot {
		return false, nil
	}
	owner, err := h.system.owner(ctx)
	if err != nil || owner == nil {
		return false, err
	}
	var key []byte
	if keyFile != "" {
		if key, err = os.ReadFile(keyFile); err != nil {
			return true, err
		}
	}
	const connecting = "Connect this computer to the VPS"
	steps := h.screen.Steps(connecting)
	defer steps.End()
	return true, steps.Run(connecting, func(*terminal.Step) error {
		said, code, err := h.connectAs(ctx, *owner, key, "connect", keepNewer)
		if err == nil && code != exitDone {
			err = errors.New(lastLines(said, 5))
		}
		return err
	})
}

func (h host) open(address string) error {
	owner, err := h.system.owner(context.Background())
	if err != nil || owner == nil {
		return h.guest.open(address)
	}
	cmd, _ := h.system.as(context.Background(), *owner, browser(), address)
	return cmd.Run()
}

func (h host) update(ctx context.Context) error {
	if !h.hasHost() {
		return h.guest.update(ctx)
	}
	if err := h.isComplete(); err != nil {
		return err
	}
	if err := h.makeFolders(); err != nil {
		return err
	}
	done, err := hostupdate.TakeOver(h.workFolder())
	if err != nil {
		return err
	}
	defer done()
	const updating = "Update the programs on this computer"
	steps := h.screen.Steps(updating)
	defer steps.End()
	err = steps.Run(updating, func(step *terminal.Step) error {
		now, err := h.supervisor(usualName).Now(ctx)
		isOn := err == nil && now.State == vm.Running // nobody can connect to one that is off
		if err := h.replacePrograms(ctx, step.Detail, isOn); err != nil {
			return err
		}
		h.lastSteps(ctx, step.Warn)
		owner, err := h.system.owner(ctx)
		if err != nil || owner == nil || !exists(connectFolder(owner.home)) {
			return err
		}
		step.Detail("Updating VPS Connect")
		if said, code, err := h.connectAs(ctx, *owner, nil, "connect", keepNewer); err != nil || code != exitDone {
			step.Warn("Could not update VPS Connect: " + cmp.Or(errorText(err), lastLines(said, 5)))
		}
		return nil
	})
	if err != nil {
		return err
	}
	steps.End()
	h.screen.Success("Everything is up to date", terminal.Row{Name: "The VPS", Text: "It has an Update button of its own, on the page Settings. The program that runs it takes effect when it restarts."})
	return nil
}

// connectFolder is where VPS Connect of a person is.
func connectFolder(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", product)
	}
	return filepath.Join(home, ".config", product)
}

// names are those of all VPSs, also when only files are left of one. Everybody can see them.
func (h host) names() (names []string, err error) {
	settings, err1 := os.ReadDir(h.settings)
	data, err2 := os.ReadDir(h.data)
	for _, err := range []error{err1, err2} {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	for _, entry := range settings {
		name, isSettings := strings.CutSuffix(entry.Name(), ".json")
		if isSettings && checkName(name) == nil && name != "agent" && name != "computer" {
			names = append(names, name)
		}
	}
	for _, entry := range data {
		if entry.IsDir() && checkName(entry.Name()) == nil {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func (h host) list(ctx context.Context) (list []vps, err error) {
	names, err := h.names()
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		v := h.former(name)
		v.State = "only files are left"
		s, err := vm.Load(h.settingsOf(name))
		switch {
		case errors.Is(err, fs.ErrPermission):
			return nil, err
		case !errors.Is(err, fs.ErrNotExist): // also when they are damaged: it can still run
			v.ID, v.State = name, "off"
			if now, err := h.supervisor(name).Now(ctx); err == nil {
				v.State, v.CPU, v.MemoryGB = now.State, now.CPU, float64(now.MemoryGB)
				if now.Error != "" {
					v.State += " (" + now.Error + ")"
				}
			}
			if info, err := os.Stat(filepath.Join(cmp.Or(s.Folder, v.Folder), diskFile)); err == nil {
				if stat, ok := info.Sys().(*syscall.Stat_t); ok { // most of the file can be a hole
					v.DiskGB = float64(stat.Blocks) * 512 / gigabyte
				}
			}
		}
		list = append(list, v)
	}
	return list, nil
}

func (h host) former(name string) vps {
	return vps{Name: name, Folder: h.folder(name), IsMain: name == usualName}
}

func (h host) start(ctx context.Context, v vps) error {
	if v.ID == "" {
		return errors.New("Only files are left of this VPS")
	}
	if err := h.system.startVPS(ctx, v.Name); err != nil {
		return err
	}
	return h.supervised(ctx, v.Name, vm.Client.Start)
}

// stop leaves the program that runs the VPS alone. Whether both start with the computer is something else, see autostart.
func (h host) stop(ctx context.Context, v vps) error {
	if _, err := h.supervisor(v.Name).Now(ctx); err != nil {
		return nil // that program is not there, and so neither is the VPS
	}
	return h.supervisor(v.Name).Stop(ctx)
}

// console puts vps-agent in the place of this program, because the console needs the whole window. When it works, it does not
// return.
func (h host) console(ctx context.Context, v vps) error {
	if _, err := h.supervisor(v.Name).Now(ctx); err != nil {
		return err
	}
	if !h.screen.HasKeyboard() {
		return errors.New("The screen of a VPS needs a terminal")
	}
	return syscall.Exec(h.program("vps-agent"), []string{"vps-agent", "console", v.Name}, os.Environ())
}

// lastLines are the end of what a program has said, on one line.
func lastLines(text string, most int) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' })
	lines = slices.DeleteFunc(lines, func(line string) bool { return strings.TrimSpace(line) == "" })
	return strings.Join(lines[max(0, len(lines)-most):], "\n")
}

// cleanEnvironment keeps what somebody has set for himself away from programs with all rights.
func cleanEnvironment() []string {
	return []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "HOME=/root", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1"}
}
