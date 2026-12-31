package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows/registry"

	"vps-control/internal/agent"
	"vps-control/internal/elevate"
	wire "vps-control/internal/host"
	"vps-control/internal/hostupdate"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// Removal finds what every version since 2026.12.29-1611 has left by these names. So they may get company, but never
// another name.
const (
	appsKey     = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\VPS Control`
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run` // from the Task Manager
	runValue    = "VPS Control"
	setupFile   = "vps-setup.exe"
	movedFiles  = "vps-setup-*.old" // see removeRunning
)

func (in installer) warning() string {
	return "This cannot be undone. A VPS goes with ALL data in it: instances, files, settings, and the backups that are on this PC.\n" + allKeysGo
}

func (in installer) elsewhere() []terminal.Row {
	return []terminal.Row{
		{Name: "In the router", Text: "Remove the forwarded UDP port and the reserved address of the VPS."},
		aboutSpareKey,
		{Name: "Elsewhere", Text: "Look for what you do not need any more: domains and the tunnel at Cloudflare, deploy keys at GitHub, copies in a bucket, WireGuard on phones. On other computers: " + npx + " disconnect"},
	}
}

func (in installer) mayUninstall() error { return nil }

func (in installer) traces() []trace {
	return []trace{
		in.taskTrace(),    // first, or a restart in the middle would start setup again
		in.updaterTrace(), // before what it could bring back
		in.temperatureTrace(),
		in.agentTrace(),
		in.connectTrace(everything),
		in.firewallTrace(false),
		{name: "Virtual machines", found: in.foundVPSs, remove: in.removeVPSs},
		in.switchTrace(in.homes()),
		in.commandTrace(), // after what can fail, so that somebody can type it again. Before the files, where a part of it can go
		{name: "Files", found: in.foundFiles, remove: in.removeFiles},
		{name: "Entry in Apps", isLast: true, found: in.foundPrograms, remove: in.removePrograms},
	}
}

func (in installer) tracesOf(v vps) [][]trace {
	itself := trace{
		name: "The VPS " + v.Name,
		found: func(ctx context.Context) ([]finding, error) {
			all, err := in.list(ctx)
			var list []finding
			for _, other := range all {
				// Its machine may be gone already, and the folder not.
				if other.Folder == v.Folder && (other.ID == v.ID || other.ID == "") {
					list = append(list, finding{text: other.String()})
					break
				}
			}
			if v.hasTwin || in.isForeign(in.dir) {
				return list, err
			}
			name := filepath.Base(v.Folder)
			files, e := findAll(filepath.Join(in.dir, keysFolder+name), in.driveFile(plan{Name: name}))
			key, e2 := findAll(in.sshFiles(name)...)
			files, e = append(files, key...), errors.Join(e, e2)
			if !v.IsMain && in.unfinished() == name {
				files = append(files, finding{text: "the plan of its installation, " + in.planFile()})
			}
			return append(list, files...), errors.Join(err, e)
		},
		remove: func(ctx context.Context, step *terminal.Step) error { return in.removeVPS(ctx, v, step) },
	}
	if v.hasTwin { // what has its name on Windows is for the other one
		return [][]trace{{itself}}
	}
	name := filepath.Base(v.Folder)
	// The agent goes after VPS Connect, because its key says which VPS this was.
	programs := []trace{in.updaterTrace(), in.temperatureTrace(), in.agentTrace(), in.firewallTrace(true)}
	if in.agentStays(name) || !v.IsMain && !exists(in.agentFolder(name)) { // a name that never was here must not cost the agent
		programs = []trace{in.agentPartTrace(name)}
	}
	if v.IsMain || !in.agentStays(name) { // the others need it too, and then nobody has to hear about it
		programs = append(programs, in.switchTrace([]string{v.Folder}))
	}
	return [][]trace{{itself}, {in.connectTrace(in.keysFor(v))}, append(programs, in.recordTrace(name))}
}

// agentStays says whether another VPS than this one needs VPS Agent, and the updater with it.
func (in installer) agentStays(name string) bool {
	return slices.ContainsFunc(append(in.othersWithAgent(), usualName), func(other string) bool {
		return !strings.EqualFold(other, name) && in.hasAgent(other)
	})
}

// agentPart are the files with which VPS Agent knows one VPS. Its program stays for the others.
func (in installer) agentPart(name string) (paths []string) {
	if name != usualName {
		return []string{in.agentFolder(name)}
	}
	key := filepath.Join(in.agentDir(), agentKey)
	paths = []string{key, tunnel.AddressesFile(key)}
	for _, file := range append(wire.OwnerFiles(), wire.OrderFile, wire.AnswerFile, wire.SpareFile, wire.NowFile, "agent.json", spareNoteFile) {
		paths = append(paths, filepath.Join(in.agentDir(), file))
	}
	return paths
}

func (in installer) agentPartTrace(name string) trace {
	return trace{
		name:  "VPS Agent",
		found: func(context.Context) ([]finding, error) { return findAll(in.agentPart(name)...) },
		remove: func(ctx context.Context, _ *terminal.Step) error {
			err := patiently(func() (err error) { // the agent can have one of them open
				for _, path := range in.agentPart(name) {
					err = errors.Join(err, os.RemoveAll(path)) // only administrators can change something there
				}
				return err
			})
			_ = os.Remove(filepath.Join(in.agentDir(), agent.OthersFolder)) // only when it is empty
			return errors.Join(err, in.pc.restartAgent(ctx))
		},
	}
}

// sshFiles are what is there of the SSH key for the VPS with this name.
func (in installer) sshFiles(name string) []string {
	if name == usualName {
		return hostKeyIn(in.dir)
	}
	return []string{in.sshDir(name)}
}

func (in installer) former(name string) vps {
	return vps{Name: name, Folder: filepath.Join(in.home(plan{Name: name}), name), IsMain: name == usualName}
}

func (in installer) taskTrace() trace {
	return trace{
		name: "Setup after a restart",
		found: func(ctx context.Context) ([]finding, error) {
			var isThere bool
			if err := in.do(ctx, request{Action: "task"}, &isThere); err != nil || !isThere {
				return nil, err
			}
			return []finding{{text: "the scheduled task VPS Setup"}}, nil
		},
		remove: func(ctx context.Context, _ *terminal.Step) error { return in.forget(ctx) },
	}
}

func (in installer) updaterTrace() trace {
	return trace{
		name: "Updates",
		found: func(context.Context) ([]finding, error) {
			state, err := in.pc.service(updaterService)
			if err != nil || state == "" {
				return nil, err
			}
			return []finding{{text: "the service " + updaterService + ", " + state}}, nil
		},
		remove: func(context.Context, *terminal.Step) error { return in.pc.removeUpdater() },
	}
}

const goesAtRestart = "Windows still has it open, and deletes it when you restart Windows. To shut down is not always enough"

func (in installer) agentTrace() trace {
	sid := elevate.ServiceSID(agentService)
	return trace{
		name: "VPS Agent",
		found: func(context.Context) (list []finding, err error) {
			state, err1 := in.pc.service(agentService)
			if state != "" {
				list = append(list, finding{text: "the service " + agentService + ", " + state})
			}
			// With the service there, somebody has installed it again since, and then the profile is not left over.
			goes, err5 := in.pc.profileGoes()
			goes = goes && state == ""
			isMember, err2 := in.pc.isInGroups()
			if isMember {
				list = append(list, finding{text: "the rights of its account, in two groups of Windows"})
			}
			hasProfile, err3 := in.pc.machine.has(profileList + `\` + sid)
			folder, err4 := findAll(filepath.Join(in.pc.profiles, agentService))
			if goes {
				folder = []finding{{text: "The profile of its account, " + filepath.Join(in.pc.profiles, agentService), stays: goesAtRestart}}
			} else if hasProfile {
				list = append(list, finding{text: `the profile of its account in the registry, ProfileList\` + sid})
			}
			files, err6 := findAll(in.agentDir())
			return append(append(list, files...), folder...), errors.Join(err1, err2, err3, err4, err5, err6)
		},
		remove: func(context.Context, *terminal.Step) error {
			return in.pc.runOwn(agentProgram, "-no-wait", "-uninstall")
		},
	}
}

const agentProgram = "vps-agent.exe"

// mayRemoveAgent is for a build for development. Without this, it would delete the VPS first and only then get stuck.
func (in installer) mayRemoveAgent(ctx context.Context) error {
	if in.pc.hasOwn(agentProgram) {
		return nil
	}
	isLeft := func(f finding) bool { return f.stays == "" }
	if list, err := in.agentTrace().found(ctx); err != nil || slices.ContainsFunc(list, isLeft) {
		return errors.Join(errors.New("VPS Agent is on this PC, and this is a build for development without "+agentProgram+" in it, so it cannot remove it. Use a released version"), err)
	}
	return nil
}

// firewallTrace is about rules that Windows made, when somebody allowed one of our programs to use the network. VPS Connect
// may stay, for a VPS on another computer, and then keeps its rules.
func (in installer) firewallTrace(mayStay bool) trace {
	find := func(ctx context.Context) ([]string, error) {
		var programs []string
		if err := in.do(ctx, request{Action: "firewall"}, &programs); err != nil {
			return nil, err
		}
		people, err := in.pc.people()
		// Each only once, because there can be many rules and a slow drive.
		folders := []string{realPath(in.agentDir()), realPath(in.programDir()), realPath(in.dir)}
		temps := []string{realPath(in.pc.programFiles)} // see elevate.NewFolder
		var roaming []string
		for _, p := range people {
			temps, roaming = append(temps, realPath(p.temp)), append(roaming, realPath(p.roaming))
			folders = append(folders, realPath(p.roaming), realPath(p.cache))
		}
		self := realPath(in.pc.self)
		var ours []string
		for _, program := range programs {
			if !strings.Contains(strings.ToLower(program), "vps") { // there can be hundreds, and the rest is slow
				continue
			}
			real := realPath(program)
			isIn := func(folder string) bool { return isInside(real, folder) }
			isFromUs := slices.ContainsFunc(folders, isIn) ||
				slices.ContainsFunc(temps, func(temp string) bool {
					rel, err := filepath.Rel(temp, real)
					first, _, isFolder := strings.Cut(rel, `\`)
					first = strings.ToLower(first)
					return err == nil && isFolder && (strings.HasPrefix(first, "vps-connect-") || strings.HasPrefix(first, temporary))
				})
			isFromUs = isFromUs || strings.EqualFold(real, self) // see leaveCloudflare
			if mayStay && exists(program) && slices.ContainsFunc(roaming, isIn) {
				continue
			}
			if isFromUs && !slices.ContainsFunc(ours, func(known string) bool { return strings.EqualFold(known, program) }) {
				ours = append(ours, program)
			}
		}
		return ours, err
	}
	return trace{
		name: "Windows Firewall",
		found: func(ctx context.Context) (list []finding, err error) {
			programs, err := find(ctx)
			for _, program := range programs {
				list = append(list, finding{text: "the rules for " + program})
			}
			return list, err
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			programs, err := find(ctx)
			if len(programs) > 0 {
				err = errors.Join(err, in.do(ctx, request{Action: "unblock", Programs: programs}, nil))
			}
			return err
		},
	}
}

// switchTrace is about the switch that no machine needs after those in these folders are gone.
func (in installer) switchTrace(folders []string) trace {
	return trace{
		name: "Network",
		found: func(ctx context.Context) (list []finding, err error) {
			var switches struct{ Ours, Shared, Unsure []string }
			if err := in.do(ctx, request{Action: "switches", Folders: folders}, &switches); err != nil {
				return nil, err
			}
			for _, name := range switches.Ours {
				list = append(list, finding{text: "the switch " + name + " of Hyper-V, between the network cable and the VPS"})
			}
			for _, name := range switches.Shared {
				list = append(list, finding{text: "The switch " + name + " of Hyper-V", stays: "Another virtual machine uses it"})
			}
			for _, name := range switches.Unsure {
				list = append(list, finding{text: "The switch " + name + " of Hyper-V", stays: "It may be from an early version of VPS Control, but nothing says so. You can remove it in Hyper-V Manager"})
			}
			return list, nil
		},
		remove: func(ctx context.Context, step *terminal.Step) error {
			step.Detail("Giving the network cable back to Windows. This PC may be offline for a few seconds")
			var adapter *string
			if err := in.do(ctx, request{Action: "network"}, &adapter); err != nil {
				return err
			}
			if adapter != nil {
				step.Warn(fmt.Sprintf("This PC has no way to the internet yet. If that stays, look at the network adapter %q: a fixed IP address may be missing", *adapter))
			}
			return nil
		},
	}
}

// --- The VPSs

const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// homes are all the folders that can have a VPS of ours, also on a drive that is not there now. A folder that somebody else
// has prepared does not count.
func (in installer) homes() []string {
	_, foreign := in.presentHomes()
	folders := []string{in.dir}
	for _, letter := range letters {
		folders = append(folders, filepath.Join(in.pc.root(string(letter)), product))
	}
	return slices.DeleteFunc(folders, func(folder string) bool { return slices.Contains(foreign, folder) })
}

// presentHomes are those that exist now. foreign are the ones of somebody else.
func (in installer) presentHomes() (ours, foreign []string) {
	folders := []string{in.dir}
	for _, letter := range letters {
		if in.pc.isPresent(string(letter)) {
			folders = append(folders, filepath.Join(in.pc.root(string(letter)), product))
		}
	}
	for _, folder := range folders {
		switch {
		case !exists(folder):
		case in.isForeign(folder):
			foreign = append(foreign, folder)
		default:
			ours = append(ours, folder)
		}
	}
	return ours, foreign
}

// isForeign is for what somebody sees. openOurs has the last word. Without administrator rights, Windows does not always
// say whose a folder is. With them it does for every folder that setup has made.
func (in installer) isForeign(folder string) bool {
	_, isOurs, err := in.pc.isOurs(folder)
	return !isOurs && (err == nil || errors.Is(err, fs.ErrPermission) && in.pc.isElevated())
}

type machines struct {
	Mine []struct {
		ID, Name, State, Path string
		CPU                   int
		Memory                int64
	}
	Strangers []string // somebody else's, with a disk in one of the folders
	Others    int
}

func (in installer) machines(ctx context.Context, folders []string) (m machines, err error) {
	return m, in.do(ctx, request{Action: "machines", Folders: folders}, &m)
}

// folderOf is the folder of a machine right below one of the homes, or the home itself if somebody has moved it there.
func folderOf(path string, homes []string) string {
	for _, home := range homes {
		rel, err := filepath.Rel(home, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		first, _, _ := strings.Cut(rel, `\`)
		return filepath.Join(home, first)
	}
	return path
}

// list has the machines, and the folders that a removal or an installation left without one.
func (in installer) list(ctx context.Context) ([]vps, error) {
	homes := in.homes()
	m, err := in.machines(ctx, homes)
	if err != nil {
		return nil, err
	}
	var all []vps
	for _, vm := range m.Mine {
		v := vps{Name: vm.Name, ID: vm.ID, State: strings.ToLower(vm.State), CPU: vm.CPU, MemoryGB: float64(vm.Memory) / gigabyte, Folder: folderOf(vm.Path, homes)}
		if disk, err := os.Stat(filepath.Join(v.Folder, setup.DiskFile)); err == nil {
			v.DiskGB = float64(disk.Size()) / gigabyte
		}
		all = append(all, v)
	}
	present, _ := in.presentHomes()
	for _, home := range present {
		folders, _, e := in.contents(home)
		err = errors.Join(err, e)
		for _, folder := range folders {
			if !slices.ContainsFunc(all, func(v vps) bool { return strings.EqualFold(v.Folder, folder) }) {
				all = append(all, vps{Name: filepath.Base(folder), State: "without a virtual machine", Folder: folder})
			}
		}
	}
	for i := range all {
		name := filepath.Base(all[i].Folder)
		isTwin := func(v vps) bool { return v.Folder != all[i].Folder && strings.EqualFold(filepath.Base(v.Folder), name) }
		// Somebody can rename a machine and make another VPS on another drive. The file with the drive is about the new one.
		all[i].hasTwin = slices.ContainsFunc(all, isTwin) && !strings.EqualFold(all[i].Folder, in.folder(plan{Name: name}))
		all[i].IsMain = strings.EqualFold(name, usualName) && !all[i].hasTwin
	}
	return all, err
}

// contents tells the folders of VPSs in home from everything else there.
func (in installer) contents(home string) (vpss, others []string, err error) {
	entries, err := os.ReadDir(home)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	for _, entry := range entries {
		path := filepath.Join(home, entry.Name())
		if isOrigin(entry.Name()) { // it goes with the folder, see removeHome
			continue
		}
		if entry.IsDir() && isVPSFolder(path) && !(home == in.dir && isPart(entry.Name())) {
			vpss = append(vpss, path)
		} else {
			others = append(others, path)
		}
	}
	return vpss, others, err
}

// isPart is for the folders that setup has next to those of the VPSs.
func isPart(name string) bool {
	return name == updateFolder || slices.ContainsFunc([]string{keysFolder, sshFolder, setup.SeedFolder, setup.AgentFolder}, func(own string) bool { return strings.HasPrefix(name, own) })
}

func isVPSFolder(path string) bool {
	for _, name := range []string{setup.DiskFile, "ubuntu.vhd", "setup.iso", "Virtual Machines", filepath.Join(filepath.Base(path), "Virtual Machines")} {
		if exists(filepath.Join(path, name)) {
			return true
		}
	}
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0 // cut off while it was deleted
}

func (in installer) obstacles(ctx context.Context, folder string) error {
	folders := in.homes()
	if folder != "" {
		folders = []string{folder}
	}
	if folder == "" || !in.agentStays(filepath.Base(folder)) {
		if err := in.mayRemoveAgent(ctx); err != nil {
			return err
		}
	}
	if folder == "" {
		_, foreign := in.presentHomes()
		switch list, err := in.machinesIn(ctx, foreign); {
		case err != nil:
			return err
		case len(list) > 0:
			return fmt.Errorf("There is %s, but nothing says that VPS Control made that folder, so it touches neither. Is it your VPS? Then copy your data out of it, "+
				"delete the machine in Hyper-V Manager and then the folder, and try again", strings.Join(list, ", and "))
		}
	}
	m, err := in.machines(ctx, folders)
	if err != nil {
		return err
	}
	if len(m.Strangers) > 0 {
		return fmt.Errorf("A virtual machine that is not from VPS Control has a disk in its folder, and would lose it: %s. Move that disk away or remove the machine in Hyper-V Manager, then try again",
			strings.Join(m.Strangers, ", "))
	}
	missing := map[string]string{} // the drive, and what is on it
	for _, letter := range letters {
		home := filepath.Join(in.pc.root(string(letter)), product)
		for _, vm := range m.Mine {
			if isBelow(vm.Path, home) && !in.pc.isPresent(string(letter)) {
				missing[string(letter)] = "the virtual machine " + vm.Name
			}
		}
	}
	var files []string
	if !in.isForeign(in.dir) {
		files, _ = filepath.Glob(filepath.Join(literal(in.dir), driveFile+"*")) // the pattern is fine
	}
	for _, file := range files {
		if folder != "" && !strings.EqualFold(filepath.Base(file), driveFile+filepath.Base(folder)) {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if letter := string(raw); validLetter.MatchString(letter) && !in.pc.isPresent(letter) {
			missing[letter] = cmp.Or(missing[letter], "the folder of a VPS") + ", see " + file
		}
	}
	for letter, what := range missing {
		return fmt.Errorf("The drive %s: is not connected or is locked, and has %s. Connect it, then try again. If that drive is gone for good, "+
			"first delete the machine in Hyper-V Manager, and the file that is named here", letter, what)
	}
	return nil
}

func (in installer) foundVPSs(ctx context.Context) (list []finding, err error) {
	all, err := in.list(ctx)
	for _, v := range all {
		list = append(list, finding{text: v.Name + ", " + v.String()})
	}
	homes, foreign := in.presentHomes()
	for _, home := range homes {
		vpss, others, e := in.contents(home)
		switch {
		case home == in.dir: // see foundFiles for the rest
			for _, path := range others {
				if name := filepath.Base(path); strings.HasPrefix(name, keysFolder) || strings.HasPrefix(name, sshFolder) || strings.HasPrefix(name, driveFile) || isHostKeyFile(name) {
					list = append(list, finding{text: path})
				}
			}
		case e != nil:
			list = append(list, finding{text: home}) // nobody can look into it without administrator rights
			err = errors.Join(err, e)
		case len(vpss)+len(others) == 0:
			list = append(list, finding{text: home})
		default:
			for _, path := range others {
				list = append(list, finding{text: path, stays: notOurs})
			}
			if len(vpss) == 0 {
				list = append(list, finding{text: home, stays: hasStrange + in.withSecret(home)})
			}
		}
	}
	inForeign, e := in.machinesIn(ctx, foreign)
	for _, vm := range inForeign {
		list = append(list, finding{text: vm})
	}
	for _, folder := range foreign {
		f := finding{text: folder, stays: "Nothing says that VPS Control made this folder, so perhaps somebody else has made it"}
		if disks := disksIn(folder); len(disks) > 0 {
			f.stays += ". " + holdsDisks(disks)
		}
		list = append(list, f)
	}
	return list, errors.Join(err, e)
}

const (
	notOurs    = "VPS Control did not put it there"
	hasStrange = "It has files in it that VPS Control did not put there"
)

// withSecret is about what stays together with a folder that has files of somebody else.
func (in installer) withSecret(home string) string {
	if !exists(filepath.Join(home, originFile)) {
		return ""
	}
	return `. So the file ` + originFile + ` in it and the key HKEY_LOCAL_MACHINE\` + originKey + ` stay too, and a new installation can use the folder. Without them, you can delete all three`
}

// machinesIn finds virtual machines that look like a VPS of ours, in folders that nothing says are ours. Nobody but an
// administrator can make a machine, so VPS Control is not gone while there is one.
func (in installer) machinesIn(ctx context.Context, foreign []string) (list []string, err error) {
	if len(foreign) == 0 {
		return nil, nil
	}
	m, err := in.machines(ctx, foreign)
	for _, vm := range m.Mine {
		if folder := folderOf(vm.Path, foreign); strings.EqualFold(vm.Name, usualName) || strings.EqualFold(filepath.Base(folder), usualName) {
			list = append(list, "the virtual machine "+vm.Name+" in "+folder)
		}
	}
	return list, err
}

func (in installer) removeVPSs(ctx context.Context, step *terminal.Step) error {
	all, err := in.list(ctx)
	if err != nil {
		return err // or the disks would be deleted under their machines
	}
	for _, v := range all {
		step.Detail(v.Name)
		err = errors.Join(err, in.removeVPS(ctx, v, step))
	}
	if err != nil {
		return err
	}
	for _, pattern := range []string{keysFolder + "*", sshFolder + "*", driveFile + "*"} { // of a VPS that is gone already
		files, _ := filepath.Glob(filepath.Join(in.dir, pattern))
		err = errors.Join(err, in.deleteOurs(files...))
	}
	err = errors.Join(err, in.deleteOurs(hostKeyIn(in.dir)...))
	homes, _ := in.presentHomes()
	for _, home := range homes {
		if home != in.dir {
			err = errors.Join(err, in.removeHome(home))
		}
	}
	return err
}

// removeVPS forgets the drive last. Without it, another try after a failure would not find the folder.
func (in installer) removeVPS(ctx context.Context, v vps, step *terminal.Step) error {
	homes := in.homes()
	home, name := filepath.Dir(v.Folder), filepath.Base(v.Folder)
	isInHome := slices.ContainsFunc(homes, func(one string) bool { return strings.EqualFold(home, one) })
	deleteFolder := func() error { return nil }
	if isInHome && (v.ID != "" && exists(v.Folder) || isVPSFolder(v.Folder)) {
		root, err := in.openOurs(home) // before the machine goes, or its files would stay alone
		if err != nil {
			return err
		}
		defer root.Close()
		deleteFolder = func() error {
			return errors.Join(patiently(func() error { return deleteIn(root, v.Folder) }), root.Close())
		}
	}
	if v.ID != "" {
		if err := in.do(ctx, request{Action: "remove", ID: v.ID, Folders: homes}, nil); err != nil {
			return err
		}
	} else if exists(filepath.Join(v.Folder, name, "Virtual Machines")) {
		step.Warn("Hyper-V did not show a virtual machine for " + v.Folder + ". If Hyper-V is off now, it may show the old one when you turn it on again. Delete it there")
	}
	if !isInHome {
		return nil // the machine was right in one of the homes, and other things are there too
	}
	err := deleteFolder()
	if !v.hasTwin {
		err = errors.Join(err, in.deleteOurs(append(in.sshFiles(name), filepath.Join(in.dir, keysFolder+name))...))
	}
	if err != nil {
		return err
	}
	if home != in.dir {
		if err := in.removeHome(home); err != nil {
			return err
		}
	}
	if v.hasTwin {
		return nil
	}
	if strings.EqualFold(in.unfinished(), name) {
		seeds, _ := filepath.Glob(filepath.Join(literal(in.dir), setup.SeedFolder+"*")) // they have its keys
		if name != usualName {                                                          // or its plan would look like one of the main VPS
			seeds = append(seeds, in.planFile())
		}
		if err := in.deleteOurs(seeds...); err != nil {
			return err
		}
		if !exists(in.planFile()) {
			if err := in.markFinished(name); err != nil { // there is nothing to go on with any more
				return err
			}
		}
	}
	return in.deleteOurs(in.driveFile(plan{Name: name}))
}

func (in installer) start(ctx context.Context, v vps) error { return in.power(ctx, "start", v) }
func (in installer) stop(ctx context.Context, v vps) error  { return in.power(ctx, "stop", v) }

func (in installer) power(ctx context.Context, action string, v vps) error {
	if v.ID == "" {
		return errors.New("Only the files of this VPS are left, and no virtual machine")
	}
	return in.do(ctx, request{Action: action, ID: v.ID}, nil)
}

// console is the window that Hyper-V Manager opens as well. It stays when this program ends.
func (in installer) console(_ context.Context, v vps) error {
	if v.ID == "" {
		return errors.New("Only the files of this VPS are left, and no virtual machine")
	}
	return exec.Command(filepath.Join(filepath.Dir(in.pc.profiles), "System32", "vmconnect.exe"), "localhost", "-G", v.ID).Start()
}

// --- Files

type file struct {
	path   string
	remove func() error
}

// files returns what setup and the launcher leave outside the folders of VPSs. strange is what somebody else has put into
// the folder of setup.
func (in installer) files() (ours []file, strange []string, err error) {
	find := func(remove func(path string) error, folder string, patterns ...string) {
		for _, pattern := range patterns {
			found, _ := filepath.Glob(filepath.Join(literal(folder), pattern)) // the patterns are fine, and there is no other error
			for _, path := range found {
				ours = append(ours, file{path, func() error { return remove(path) }})
			}
		}
	}
	find(os.RemoveAll, in.pc.programFiles, temporary+"*", movedFiles) // only administrators can change something there
	people, err := in.pc.people()
	for _, p := range people {
		_, e := os.ReadDir(p.temp) // Glob does not say when it cannot look
		if e != nil && !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
		find(p.delete, p.temp, setupFile, movedFiles, "vps-connect-*", temporary+"*")
		cache, e := findAll(p.cache)
		for range cache {
			ours = append(ours, file{p.cache, func() error { return p.delete(p.cache) }})
		}
		err = errors.Join(err, e)
	}
	if in.isForeign(in.dir) {
		return ours, nil, err
	}
	_, others, e := in.contents(in.dir)
	for _, path := range others {
		switch name := filepath.Base(path); {
		case name == updateFolder, isOldProgram(name), slices.Contains([]string{"ubuntu.img", "plan.json", "hyperv.ps1", "setup.ps1", setupFile}, strings.TrimSuffix(name, newFile)), name == filepath.Base(in.computerFile())+newFile,
			strings.HasPrefix(name, setup.SeedFolder), strings.HasPrefix(name, setup.AgentFolder):
			ours = append(ours, file{path, func() error { return in.deleteOurs(path) }})
		case strings.HasPrefix(name, keysFolder), strings.HasPrefix(name, sshFolder), strings.HasPrefix(name, driveFile), isHostKeyFile(name), path == in.computerFile():
			// They go with the VPSs and with the programs.
		default:
			strange = append(strange, path)
		}
	}
	return ours, strange, errors.Join(err, e)
}

// literal takes away the special meaning that a [ in the name of a person has for Glob.
func literal(folder string) string { return strings.ReplaceAll(folder, "[", "[[]") }

func (in installer) foundFiles(context.Context) (list []finding, err error) {
	ours, strange, err := in.files()
	for _, one := range ours {
		f := finding{text: one.path}
		switch goes, e := in.pc.goesAtRestart(one.path); {
		case e != nil:
			err = errors.Join(err, e)
		case goes:
			f.stays = "Windows deletes it at the next restart, because it still runs"
		case isBelow(in.pc.self, one.path):
			f.stays = "This program runs from there. The command that started it deletes the folder at the end"
		}
		list = append(list, f)
	}
	for _, path := range strange {
		list = append(list, finding{text: path, stays: notOurs})
	}
	return list, err
}

func (in installer) removeFiles(context.Context, *terminal.Step) error {
	ours, _, err := in.files()
	for _, one := range ours {
		if goes, e := in.pc.goesAtRestart(one.path); goes && e == nil || isBelow(in.pc.self, one.path) {
			continue
		}
		if strings.EqualFold(one.path, in.pc.self) {
			err = errors.Join(err, in.removeRunning(one.path))
		} else {
			err = errors.Join(err, one.remove())
		}
	}
	return err
}

// removeRunning moves a program out of the way that runs, such as this one, and Windows deletes it when it starts the next
// time. Under its old name it would also delete the one of a new installation.
func (in installer) removeRunning(program string) error {
	folder := filepath.Dir(program)
	if strings.EqualFold(folder, in.programDir()) || strings.EqualFold(folder, in.dir) || strings.EqualFold(folder, in.commandDir()) { // these have to go now
		folder = in.pc.programFiles
	}
	if strings.EqualFold(program, in.pc.self) {
		_ = in.pc.own.Close() // nothing is installed any more, see newPC
	}
	path := filepath.Join(folder, strings.Replace(movedFiles, "*", strings.ToLower(rand.Text()), 1))
	if err := os.Rename(program, path); err != nil {
		return err
	}
	return in.pc.atRestart(path)
}

// foundPrograms is about what somebody needs to start another removal, and what it needs to know.
func (in installer) foundPrograms(context.Context) (list []finding, err error) {
	hasEntry, err := in.pc.machine.has(appsKey)
	if hasEntry {
		list = append(list, finding{text: "VPS Control in the list of installed apps"})
	}
	noted, e := in.pc.machine.foldersNoted()
	if err = errors.Join(err, e); slices.ContainsFunc(noted, in.isGone) {
		list = append(list, finding{text: `folders of VPS Control that are gone, in the registry under HKEY_LOCAL_MACHINE\` + originKey})
	}
	programs, e := os.ReadDir(in.programDir())
	if e == nil {
		list = append(list, in.folderFinding(in.programDir(), programs, isProgramPart))
	} else if !errors.Is(e, fs.ErrNotExist) {
		err = errors.Join(err, e)
	}
	if in.isForeign(in.dir) {
		return list, err
	}
	switch entries, e := os.ReadDir(in.dir); {
	case errors.Is(e, fs.ErrNotExist):
	case e != nil:
		list = append(list, finding{text: in.dir})
		err = errors.Join(err, e)
	default:
		entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return isOrigin(e.Name()) }) // goes when nothing else is there
		f := in.folderFinding(in.dir, entries, func(name string) bool { return name == filepath.Base(in.computerFile()) })
		if f.stays != "" {
			f.stays += in.withSecret(in.dir)
		}
		list = append(list, f)
	}
	return list, err
}

// folderFinding is a folder that stays when it has more in it than own.
func (in installer) folderFinding(folder string, entries []os.DirEntry, isOwn func(name string) bool) finding {
	hasOwn := slices.ContainsFunc(entries, func(e os.DirEntry) bool { return isOwn(e.Name()) })
	if len(entries) == 0 || hasOwn {
		return finding{text: folder}
	}
	return finding{text: folder, stays: hasStrange}
}

// isProgramPart is about the program, and what the updater leaves next to it: how the last update went, and old programs that
// still ran then. See internal/hostupdate.
func isProgramPart(name string) bool {
	name = strings.TrimSuffix(name, newFile)
	return isOldProgram(name) || name == setupFile || name == hostupdate.StatusFile || name == updateFolder || name == temperatureFolder
}

func isOldProgram(name string) bool {
	isOld, _ := filepath.Match(setupFile+"-*.old", name)
	return isOld
}

func (in installer) removePrograms(context.Context, *terminal.Step) (err error) {
	if !in.isForeign(in.dir) {
		// Before the programs, so that everything is there for another try.
		if err := in.removeHome(in.dir, filepath.Base(in.computerFile())); err != nil {
			return err
		}
	}
	err = errors.Join(err, in.pc.machine.forgetFolders(func(_, folder string) bool { return in.isGone(folder) }))
	entries, _ := os.ReadDir(in.programDir())
	for _, e := range entries {
		path := filepath.Join(in.programDir(), e.Name())
		switch {
		case !isProgramPart(e.Name()):
		case e.Name() == updateFolder, e.Name() == temperatureFolder:
			err = errors.Join(err, patiently(func() error { return os.RemoveAll(path) }))
		case strings.EqualFold(path, in.pc.self):
			err = errors.Join(err, in.removeRunning(path))
		default:
			problem := patiently(func() error { return removeFile(path) }) // the updater ended only just now
			// It can still run in another window.
			if problem != nil && (isOldProgram(e.Name()) || e.Name() == setupFile) {
				problem = in.removeRunning(path)
			}
			err = errors.Join(err, problem)
		}
	}
	_ = os.Remove(in.programDir()) // the same
	if err != nil {
		return err // so that Apps still offers to try again
	}
	if err := registry.DeleteKey(in.pc.machine.key, in.pc.machine.path+appsKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func removeFile(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// runUnpacked runs one of our programs from a new folder, because a program cannot delete its own file.
func (p pc) runUnpacked(name string, args ...string) error {
	dir, err := p.newFolder()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := unpack(name, dir)
	if err != nil {
		return err
	}
	if out, err := exec.Command(program, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w %s", strings.TrimSuffix(name, ".exe"), err, bytes.TrimSpace(out))
	}
	return nil
}

// --- Settings of Windows

func (in installer) questions(ctx context.Context, isQuiet bool) (work []trace, stays []terminal.Row, err error) {
	before, isKnown, err := in.computerBefore()
	if err != nil {
		return nil, nil, err
	}
	for _, about := range []func(context.Context, bool, computer, bool) ([]trace, []terminal.Row, error){in.aboutHyperV, in.aboutSleep} {
		more, rows, err := about(ctx, isQuiet, before, isKnown)
		if err != nil {
			return nil, nil, err
		}
		work, stays = append(work, more...), append(stays, rows...)
	}
	return work, stays, nil
}

func (in installer) aboutHyperV(ctx context.Context, isQuiet bool, before computer, isKnown bool) ([]trace, []terminal.Row, error) {
	var f facts
	if err := in.do(ctx, request{Action: "facts"}, &f); err != nil {
		return nil, nil, err
	}
	if isKnown && before.HyperVWasOn || !isOn(f.Feature) {
		return nil, nil, nil
	}
	stays := []terminal.Row{{Name: "Hyper-V", Text: "It is a part of Windows and stays on. You can turn it off under \"Turn Windows features on or off\"."}}
	if isQuiet {
		return nil, stays, nil
	}
	m, err := in.machines(ctx, in.homes())
	if err != nil || m.Others > 0 {
		return nil, stays, err
	}
	who := "Setup turned it on for the VPS."
	if !isKnown {
		who = "Setup may have turned it on for the VPS. This version did not write it down."
	}
	in.screen.Say("Hyper-V", who+" No other virtual machine uses it, but other programs such as WSL and Docker can need parts of it.")
	chosen, err := in.screen.Choose([]terminal.Option{{Name: "Keep it on", Detail: "it does no harm"}, {Name: "Turn it off", Detail: "this needs a restart later"}})
	if err != nil || chosen == 0 {
		return nil, stays, err
	}
	off := trace{name: "Turn off Hyper-V", remove: func(ctx context.Context, step *terminal.Step) error {
		step.Detail("This takes a few minutes")
		return in.do(ctx, request{Action: "disable"}, nil)
	}}
	return []trace{off}, []terminal.Row{{Name: "Hyper-V", Text: "It is off after the next restart of Windows."}}, nil
}

const usualSleep = 15 * 60 // seconds, as Windows has it

func (in installer) aboutSleep(_ context.Context, isQuiet bool, before computer, isKnown bool) ([]trace, []terminal.Row, error) {
	if !isKnown {
		scheme, err := in.pc.sleep.scheme()
		if err != nil {
			return nil, nil, err
		}
		before = computer{PowerScheme: scheme, SleepAfter: usualSleep}
	}
	want := map[setting]uint32{}
	for id, seconds := range map[setting]uint32{sleepAfter: before.SleepAfter, hibernateAfter: before.HibernateAfter} {
		// Somebody may have chosen another value since, or deleted that power plan.
		if now, err := in.pc.sleep.read(before.PowerScheme, id); err == nil && now == 0 && seconds != 0 {
			want[id] = seconds
		}
	}
	if len(want) == 0 {
		return nil, nil, nil
	}
	stays := []terminal.Row{{Name: "Sleep", Text: "Windows does not go to sleep by itself while it has power. You can change that in Settings, System, Power."}}
	if isQuiet {
		return nil, stays, nil
	}
	if !isKnown {
		in.screen.Say("Sleep", "Setup turned it off, so that the VPS runs all the time. This version did not write down how it was before.")
		chosen, err := in.screen.Choose([]terminal.Option{{Name: "Sleep again", Detail: "after 15 minutes without anybody, as Windows does by default"}, {Name: "Never sleep", Detail: "leave it as it is"}})
		if err != nil || chosen == 1 {
			return nil, stays, err
		}
	}
	return []trace{{name: "Let Windows go to sleep again", remove: func(context.Context, *terminal.Step) (err error) {
		for id, seconds := range want {
			err = errors.Join(err, in.pc.sleep.write(before.PowerScheme, id, seconds))
		}
		return err
	}}}, nil, nil
}
