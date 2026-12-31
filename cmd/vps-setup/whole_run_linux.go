//go:build linux

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// How a PC that is the VPS itself stops and starts it, and how all of it goes away again.

// wholeServices are what the VPS runs, in the order in which they stop. vps-control-recover stays on, because it repairs an
// update that was cut off.
var wholeServices = []string{dashboardService, "vps-control-web.service", "vps-control-traffic.service", "vps-control-sites.service", "vps-control-pool.service", "vps-control-storage.service", "vps-control-images.socket", "vps-control-address.service", "vps-control-firewall.service", "vps-control-reclaim.timer", "vps-control-trim.timer", "vps-control-swap.service"}

// stoppedFile says that somebody has stopped the VPS, and which projects ran then.
func (p places) stoppedFile() string { return filepath.Join(p.settings, "stopped_projects.json") }

type stopped struct {
	Projects []string `json:"projects"`
}

func (w whole) readStopped() (s stopped) {
	raw, _ := os.ReadFile(w.stoppedFile())
	_ = json.Unmarshal(raw, &s) // without the file, nothing was stopped
	return s
}

func (w whole) writeStopped(s stopped) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return w.place(w.stoppedFile(), raw, 0o644, "")
}

func (w whole) isRunning() bool {
	raw, _ := os.ReadFile(w.pc.path("/sys/fs/cgroup/system.slice/" + dashboardService + "/cgroup.events"))
	return strings.Contains(string(raw), "populated 1")
}

func (w whole) list(ctx context.Context) ([]vps, error) {
	n, err := w.readWhole()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := vps{Name: n.Name, Folder: "/", IsMain: true, State: "not complete", hasNoScreen: !w.hasDesktop(ctx)}
	if !n.IsReady {
		return []vps{v}, nil
	}
	v.ID, v.State, v.CPU = "whole", "off", runtime.NumCPU()
	if w.isRunning() {
		v.State = "running"
	}
	if bytes, err := w.system.memory(); err == nil {
		v.MemoryGB = float64(bytes) / gigabyte
	}
	return []vps{v}, nil
}

// there leaves out what this version does not have.
func (w whole) there(services []string) []string {
	return slices.DeleteFunc(slices.Clone(services), func(name string) bool { return !exists(w.pc.path(path.Join(unitFolder, name))) })
}

// stop leaves Ubuntu alone. What ran is written down first, so that start knows it. The services go last and in one order to
// systemd: when this window is a connection through the dashboard, it ends with them, and so does this program.
func (w whole) stop(ctx context.Context, _ vps) error {
	free, err := w.hold()
	if err != nil {
		return err
	}
	defer free()
	if err := errors.Join(w.isInDashboard(), w.isUpdating(ctx)); err != nil {
		return err
	}
	projects := w.projects()
	found, err := projects.Look(ctx)
	if err != nil {
		return err
	}
	s := stopped{Projects: slices.Concat(w.readStopped().Projects, found.Running)} // of one that was cut off, too
	slices.Sort(s.Projects)
	s.Projects = slices.Compact(s.Projects)
	if err := w.writeStopped(s); err != nil {
		return err
	}
	if err := projects.ShutDown(ctx, found.Running); err != nil {
		return err
	}
	// Without disable, they would come back with the computer.
	if err := w.pc.systemctl(ctx, append([]string{"disable", "--now"}, w.there(wholeServices)...)...); err != nil {
		return err
	}
	return projects.StopRest(ctx) // that the dashboard has started since
}

// isInDashboard is an error for a program that would end with the dashboard, in the middle of its work.
func (w whole) isInDashboard() error {
	raw, _ := os.ReadFile(w.pc.path("/proc/self/cgroup"))
	if strings.Contains(string(raw), "/"+dashboardService) {
		return errors.New("This terminal is a part of the dashboard, and would end together with it. Do this in a terminal of the PC itself, or over SSH in your home network")
	}
	return nil
}

// isUpdating is an error while something else would start or stop the same services.
func (w whole) isUpdating(ctx context.Context) error {
	updates, err := w.pc.awake(ctx, "vps-control-update@*.service")
	if err == nil && len(updates) > 0 {
		err = errors.New("An update of the VPS runs at this moment. Try again when it is done")
	}
	return err
}

func (w whole) start(ctx context.Context, _ vps) error {
	free, err := w.hold()
	if err != nil {
		return err
	}
	defer free()
	services := w.there(wholeServices)
	slices.Reverse(services)
	if err := w.pc.systemctl(ctx, append([]string{"enable", "--now"}, services...)...); err != nil {
		return err
	}
	if s := w.readStopped(); len(s.Projects) > 0 {
		if err := w.projects().StartAll(ctx, s.Projects); err != nil {
			return fmt.Errorf("The VPS runs, but not all of its instances: %w", err)
		}
	}
	// The folder with the keys is still there when the end of the installation was cut off.
	if err := errors.Join(removeFile(w.stoppedFile()), os.RemoveAll(w.key(usualName, ""))); err != nil {
		return err
	}
	return w.waitForDashboard(ctx)
}

func (w whole) autostart(context.Context, vps) (bool, error) {
	return exists(w.pc.path(path.Join(unitFolder, wantedAtBoot, dashboardService))), nil
}

func (w whole) setAutostart(context.Context, vps, bool) error {
	return errors.New("This PC is the VPS itself, so it comes back after a restart when it ran before, and stays off when you have stopped it. There is nothing to set")
}

func (w whole) console(context.Context, vps) error {
	return errors.New("This PC is the VPS itself, so there is no other screen. Use this terminal, or the one in the dashboard")
}

func (w whole) reach(ctx context.Context, _ vps, atStop func(putBack func())) (connection, error) {
	return w.reachAt(ctx, w.clientsOf(usualName), tunnel.Port, atStop)
}

// --- The removal

func (w whole) warning() string {
	return "This cannot be undone. All instances go with ALL data in them, and so do the settings, the files in the dashboard and the backups that are on this PC. Ubuntu, your own files and your programs stay.\n" + allKeysGo
}

func (w whole) obstacles(ctx context.Context, folder string) error {
	if folder != "" {
		return errors.New("This PC is the VPS itself, so it cannot be deleted. The command uninstall takes VPS Control and its instances away, and leaves Ubuntu as it is")
	}
	if !w.isRoot || !exists(w.settings) {
		return nil
	}
	return errors.Join(w.isInDashboard(), w.isUpdating(ctx))
}

func (w whole) tracesOf(vps) [][]trace { return nil }

func (w whole) traces() []trace {
	var list []trace
	for _, t := range w.host.traces() {
		if t.name == "Virtual machines" {
			list = append(list, w.projectsTrace(), w.programsTrace(), w.ownAccountsTrace())
			continue
		}
		list = append(list, t)
	}
	return list
}

func (w whole) projectsTrace() trace {
	return trace{
		name: "Projects",
		found: func(ctx context.Context) (list []finding, err error) {
			if !project.IsThere(w.pc.path(project.Socket)) {
				return nil, nil
			}
			all, err := w.projects().Look(ctx)
			if err != nil {
				return nil, err
			}
			for _, name := range all.Projects {
				list = append(list, finding{text: "the instance " + name + ", with all of its data"})
			}
			if n := len(all.Others) + len(all.Networks); n > 0 || all.HasACL {
				list = append(list, finding{text: "networks and machines for building sites"})
			}
			if all.HasPool {
				f := finding{text: "the disk of the instances"}
				if len(all.PoolUsers) > 0 && len(all.Projects)+len(all.Others) == 0 {
					f.stays = "It has something that VPS Control did not make: " + strings.Join(all.PoolUsers, ", ")
				}
				list = append(list, f)
			}
			return list, nil
		},
		remove: func(ctx context.Context, step *terminal.Step) error {
			if err := w.stopServices(ctx); err != nil { // the dashboard would make some of it again
				return err
			}
			return w.projects().RemoveAll(ctx, func(name string) { step.Detail("Deleting " + name) })
		},
	}
}

func (w whole) stopServices(ctx context.Context) error {
	awake, err := w.pc.awake(ctx, "vps-control*")
	for _, service := range awake {
		err = errors.Join(err, w.pc.systemctl(ctx, "stop", service))
	}
	return err
}

// wholeFiles are what deploy/install.sh and the dashboard have put on this PC. Each * stands for a part of a name.
var wholeFiles = []string{
	unitFolder + "/vps-control*", unitFolder + "/*.wants/vps-control*", "/run/systemd/system/vps-control*",
	"/usr/local/bin/vps-control", "/usr/local/bin/vps-control.new", "/usr/local/lib/vps-control",
	"/etc/sudoers.d/vps-control", "/etc/sudoers.d/vps-control.new", ownerRule, ownerRule + newFile,
	sshRule, "/etc/ssh/sshd_config.d/vps-control.conf.new", cacheRule, cacheRule + ".new",
	incusRules + "/vps-control.conf*",
	"/var/lib/vps-control", "/var/lib/vps-control-web", "/var/lib/vps-control-sites", "/var/lib/vps-control-pool", "/var/lib/vps-control-storage", "/var/lib/vps-control-update", "/var/lib/vps-control-swap",
	"/var/cache/vps-control", "/var/cache/vps-control-copy", "/var/cache/vps-control-images", "/var/cache/private/vps-control-images", "/run/vps-control*",
}

const (
	sshRule    = "/etc/ssh/sshd_config.d/vps-control.conf"
	cacheRule  = "/etc/modprobe.d/vps-control.conf"
	incusRules = unitFolder + "/incus.service.d"
)

func (w whole) ownPaths() (paths []string) {
	for _, pattern := range wholeFiles {
		found, _ := filepath.Glob(w.pc.path(pattern))
		paths = append(paths, found...)
	}
	return paths
}

func (w whole) programsTrace() trace {
	return trace{
		name: product,
		found: func(ctx context.Context) ([]finding, error) {
			return w.pc.foundServices(ctx, w.ownPaths(), []string{"vps-control*"})
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			err := w.stopServices(ctx)
			if err != nil {
				return err
			}
			// Before the files go: the next try looks at them too.
			if n, _ := w.readWhole(); exists(w.pc.path(cacheRule)) { // the module may be gone, and then the limit is too
				_ = os.WriteFile(w.pc.path(cacheLimit), []byte(cmp.Or(n.Cache, "0")), 0o644) // 0 is what it has without anybody
			}
			hadSSH := exists(w.pc.path(sshRule))
			for _, path := range w.ownPaths() {
				err = errors.Join(err, os.RemoveAll(path))
			}
			_ = os.Remove(w.pc.path(incusRules))                    // it stays when the owner has something in there
			_ = w.pc.systemctl(ctx, "reset-failed", "vps-control*") // nothing has to have failed
			if hadSSH {
				_ = w.pc.systemctl(ctx, "try-reload-or-restart", "ssh.service")
			}
			return errors.Join(err, w.pc.systemctl(ctx, "daemon-reload"))
		},
	}
}

// ownAccountsTrace is for those of the dashboard and its programs. The one of the dashboard has a name that was free here.
func (w whole) ownAccountsTrace() trace {
	n, _ := w.readWhole()
	home := w.pc.path("/home/" + n.User)
	is := func(kind, name string) bool {
		raw, _ := os.ReadFile(w.pc.path(map[string]string{"user": "/etc/passwd", "group": "/etc/group"}[kind]))
		return strings.Contains("\n"+string(raw), "\n"+name+":")
	}
	names := []string{"vps-control-web", "vps-control-traffic", "vps-control-pool", "vps-control-storage", "vps-control-sites", "vps-control-door"}
	if n.User != "" {
		names = append(names, n.User)
	}
	return trace{
		name: "Users",
		found: func(context.Context) (list []finding, err error) {
			for _, name := range names {
				if is("user", name) || is("group", name) {
					list = append(list, finding{text: name})
				}
			}
			if n.User == "" {
				return list, nil
			}
			files, err := findAll(home)
			return append(list, files...), err
		},
		remove: func(ctx context.Context, _ *terminal.Step) (err error) {
			for _, name := range names {
				if is("user", name) {
					_, _ = w.pc.run(ctx, "loginctl", "terminate-user", name) // userdel refuses one who is signed in
					err = errors.Join(err, w.deleteUser(ctx, name))
				}
				if is("group", name) { // on most systems it went with its user
					_, e := w.pc.run(ctx, "groupdel", name)
					err = errors.Join(err, e)
				}
			}
			if n.User != "" && err == nil {
				err = removeFolder(home)
			}
			return err
		},
	}
}

func (w whole) deleteUser(ctx context.Context, name string) (err error) {
	for range 5 { // its last program can need a moment
		if _, err = w.pc.run(ctx, "userdel", name); err == nil {
			return nil
		}
		time.Sleep(lookEvery)
	}
	return err
}

// questions leaves Incus and ZFS alone when somebody else uses them by now.
func (w whole) questions(ctx context.Context, isQuiet bool) ([]trace, []terminal.Row, error) {
	n, _ := w.readWhole()
	if others := w.othersThatNeed(ctx); len(n.Packages) > 0 && len(others) > 0 {
		return nil, []terminal.Row{{Name: w.pc.brings(), Text: "These programs stay, because you use them yourself: " + strings.Join(others, ", ") + "."}}, nil
	}
	work, stays, err := w.host.questions(ctx, isQuiet)
	for i := range work {
		purge := work[i].remove
		work[i].remove = func(ctx context.Context, step *terminal.Step) error {
			if left, err := w.projectsTrace().found(ctx); err != nil || len(left) > 0 { // without Incus, nobody could delete them any more
				return errors.Join(errors.New("The instances have to go first"), err)
			}
			if err := purge(ctx, step); err != nil {
				return err
			}
			var err error
			for _, folder := range n.New {
				err = errors.Join(err, w.removeLeft(ctx, w.pc.path(folder)))
			}
			return err
		}
	}
	return work, stays, err
}

func (w whole) othersThatNeed(ctx context.Context) (others []string) {
	if project.IsThere(w.pc.path(project.Socket)) {
		if all, err := w.projects().Look(ctx); err != nil {
			others = append(others, "Incus, which does not say what is in it ("+err.Error()+")")
		} else {
			theirs := all.Foreign
			if len(theirs) == 0 {
				theirs = all.PoolUsers
			}
			for _, name := range theirs {
				others = append(others, name+" in Incus")
			}
		}
	}
	for _, pool := range w.pc.pools(ctx) {
		if pool != "projects" {
			others = append(others, "the ZFS pool "+pool)
		}
	}
	return others
}

// removeLeft is for the folder of a package that is gone. Incus leaves mounts in its own, and nothing in a mount may be deleted
// from here.
func (w whole) removeLeft(ctx context.Context, folder string) error {
	mounts := func() (list []string) {
		raw, _ := os.ReadFile(w.pc.path("/proc/self/mountinfo"))
		for line := range strings.Lines(string(raw)) {
			if fields := strings.Fields(line); len(fields) > 4 && (fields[4] == folder || strings.HasPrefix(fields[4], folder+"/")) {
				list = append(list, fields[4])
			}
		}
		return list
	}
	for _, place := range slices.Backward(mounts()) {
		_, _ = w.pc.run(ctx, "umount", place)
	}
	if left := mounts(); len(left) > 0 {
		return fmt.Errorf("%s is still in use, so %s stays. Restart this PC, then delete it", left[0], folder)
	}
	return os.RemoveAll(folder)
}
