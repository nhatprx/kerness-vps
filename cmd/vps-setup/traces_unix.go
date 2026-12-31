//go:build !windows

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vps-control/internal/agent"
	vm "vps-control/internal/machine"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

func (h host) warning() string {
	if !h.hasHost() {
		return h.guest.warning()
	}
	return "This cannot be undone. A VPS goes with ALL data in it: instances, files, settings, and the backups that are on this computer.\n" + allKeysGo
}

func (h host) elsewhere() []terminal.Row {
	if !h.isRoot {
		return nil
	}
	return []terminal.Row{
		{Name: "In the router", Text: "Remove the forwarded UDP port, and the reserved address if this computer does not need it."},
		aboutSpareKey,
		{Name: "Elsewhere", Text: "Look for what you do not need any more: domains and the tunnel at Cloudflare, deploy keys at GitHub, copies in a bucket, WireGuard on phones. On other computers: " + npx + " disconnect"},
	}
}

// mayUninstall lets sudo remove the VPS. On a computer that is only connected, nothing belongs to root.
func (h host) mayUninstall() error {
	owner, err := h.system.owner(context.Background())
	if err != nil {
		return err
	}
	if h.hasHost() || owner == nil || !exists(connectFolder(owner.home)) && !exists(h.system.connectUnit(owner.home)) {
		return nil
	}
	return errors.New("Run this without sudo. VPS Connect belongs to you, and not to root")
}

func (h host) traces() []trace {
	connect, downloads := h.guest.traces()[0], h.guest.traces()[1]
	if h.isRoot {
		connect, downloads = h.connectTrace(nil), h.downloadsTrace()
	}
	return []trace{
		connect, // it needs the key of the agent, to know the keys of this VPS
		h.system.agentTrace(h),
		{name: "Virtual machines", found: h.foundVPSs, remove: h.removeVPSs},
		h.system.firewallTrace(h),
		h.system.servicesTrace(),
		h.system.accountsTrace(),
		h.commandTrace(),
		{name: "Files", found: h.foundFiles, remove: h.removeFiles},
		downloads,
		// It has computer.json, which everything above may still need in the next try.
		{name: "Programs and settings", isLast: true, found: h.foundPrograms, remove: h.removePrograms},
	}
}

func (h host) tracesOf(v vps) [][]trace {
	itself := trace{
		name: "The VPS " + v.Name,
		found: func(ctx context.Context) ([]finding, error) {
			awake, err := h.system.awakeVPSs(ctx)
			list, e := h.leftOf(v.Name, awake)
			keys, e2 := findAll(append(h.sshFiles(v.Name), h.key(v.Name, ""))...)
			return append(list, keys...), errors.Join(err, e, e2)
		},
		remove: func(ctx context.Context, _ *terminal.Step) error { return h.removeVPS(ctx, v.Name) },
	}
	// The last part has what the next try needs, after one that failed.
	h.keepsPorts, _ = h.portsBut(v.Name) // see obstacles
	h.only = v.Name
	last := []trace{h.system.firewallTrace(h), h.recordTrace(v.Name)}
	if h.givesBack(v.Name) {
		last = append([]trace{{name: "The memory that " + usualName + " can have", remove: func(ctx context.Context, _ *terminal.Step) error { return h.limitMain(ctx) }}}, last...)
	}
	if h.agentStays(v.Name) || v.Name != usualName && !exists(h.agentConfig(v.Name)) { // a name that never was here must not cost the agent
		last = append([]trace{h.agentPartTrace(v.Name)}, last...)
	} else {
		last = append([]trace{h.system.agentTrace(h)}, last...)
	}
	return [][]trace{{itself}, {h.connectTrace(&v)}, last}
}

// obstacles stops a deletion that could take the port of another VPS.
func (h host) obstacles(_ context.Context, folder string) error {
	if folder == "" {
		return nil
	}
	_, err := h.portsBut(filepath.Base(folder))
	return err
}

func (h host) recordTrace(name string) trace {
	return trace{
		name:   "Its public key",
		found:  func(context.Context) ([]finding, error) { return findAll(h.record(name)) },
		remove: func(context.Context, *terminal.Step) error { return removeFile(h.record(name)) },
	}
}

func (h host) questions(ctx context.Context, isQuiet bool) ([]trace, []terminal.Row, error) {
	if !h.hasHost() || isMac { // there, everything that setup brings is in its own folder, or has its path
		return nil, nil, nil
	}
	before, isKnown, err := h.computerBefore()
	if err != nil {
		return nil, nil, err
	}
	if !isKnown {
		return nil, []terminal.Row{{Name: "Not known", Text: "Nothing says how this computer was before, so the programs for virtual machines and the settings of the firewall stay as they are."}}, nil
	}
	return h.system.aboutPackages(ctx, before, h.note, isQuiet, h.screen)
}

// allNames also has the VPSs that run without any file.
func (h host) allNames(ctx context.Context) (names, awake []string, err error) {
	names, err1 := h.names()
	awake, err2 := h.system.awakeVPSs(ctx)
	names = slices.Concat(names, awake)
	slices.Sort(names)
	return slices.Compact(names), awake, errors.Join(err1, err2)
}

func (h host) leftOf(name string, awake []string) ([]finding, error) {
	list, err := findAll(h.folder(name), h.settingsOf(name))
	if slices.Contains(awake, name) {
		list = append(list, finding{text: "the VPS " + name + ", which runs"})
	}
	return list, err
}

func (h host) foundVPSs(ctx context.Context) (list []finding, err error) {
	names, awake, err := h.allNames(ctx)
	for _, name := range names {
		found, e := h.leftOf(name, awake)
		list, err = append(list, found...), errors.Join(err, e)
	}
	return list, err
}

func (h host) removeVPSs(ctx context.Context, step *terminal.Step) error {
	names, _, err := h.allNames(ctx)
	for _, name := range names {
		step.Detail("Deleting " + name)
		err = errors.Join(err, h.removeVPS(ctx, name))
	}
	return err
}

// removeVPS cuts the power, because nothing of the disk stays. The settings go last: without them, only files are left.
func (h host) removeVPS(ctx context.Context, name string) error {
	if err := h.system.killVPS(ctx, name); err != nil {
		return err
	}

	if h.unfinished() == name { // what create would have deleted. The seed has keys of this VPS
		left, _ := filepath.Glob(filepath.Join(h.data, "seed-*"))
		for _, path := range append(left, filepath.Join(h.data, imageFile)) {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
	}
	err := cmp.Or(removeFolder(h.folder(name)), os.RemoveAll(h.key(name, "")))
	for _, path := range h.sshFiles(name) {
		err = cmp.Or(err, os.RemoveAll(path))
	}
	return cmp.Or(err, removeFile(h.settingsOf(name)))
}

// removeFolder does not take a link for a folder of ours. os.RemoveAll follows none below it.
func removeFolder(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a folder, so setup did not make it. Delete it, and what it leads to, yourself", path)
	}
	if err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func removeFile(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ownFiles are what setup keeps next to the folders of the VPSs. Something else there is not ours.
func (h host) ownFiles() (ours []string, others int, err error) {
	entries, err := os.ReadDir(h.data)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	for _, entry := range entries {
		name := entry.Name()
		isOurs := name == imageFile || isHostKeyFile(name) || slices.ContainsFunc([]string{keysFolder, sshFolder, "seed-", "agent-"}, func(own string) bool { return strings.HasPrefix(name, own) })
		switch {
		case isOurs:
			ours = append(ours, filepath.Join(h.data, name))
		case !entry.IsDir() || checkName(name) != nil: // the others are VPSs
			others++
		}
	}
	return ours, others, err
}

func (h host) foundFiles(context.Context) ([]finding, error) {
	ours, others, err := h.ownFiles()
	list, e := findAll(append(ours, h.data)...)
	if others > 0 && len(ours) == 0 {
		list[len(list)-1].stays = notOurs
	}
	return list, errors.Join(err, e)
}

func (h host) removeFiles(context.Context, *terminal.Step) error {
	ours, others, err := h.ownFiles()
	for _, path := range ours {
		err = errors.Join(err, os.RemoveAll(path))
	}
	if others == 0 && err == nil {
		err = removeFile(h.data) // only when it is empty: a VPS that could not be deleted has said why already
	}
	return err
}

func (h host) removePrograms(context.Context, *terminal.Step) error {
	before, _, err := h.computerBefore()
	if err = errors.Join(err, removeFolder(h.programs)); err != nil {
		return err
	}
	for _, folder := range before.Folders {
		_ = os.Remove(folder) // others may use it by now
	}
	if h.isOneFolder() {
		return h.removeSettings()
	}
	return removeFolder(h.settings)
}

// isOneFolder is so on macOS: the folder with the settings has everything else in it. What setup did not make there stays.
func (h host) isOneFolder() bool { return isInside(h.data, h.settings) }

func (h host) isOwn(name string) bool {
	for _, end := range []string{".json", ".conf", ".pub", newFile} {
		if strings.HasSuffix(name, end) {
			return true
		}
	}
	return name == decidedName || slices.Contains([]string{h.programs, h.data, h.updates, filepath.Dir(h.trigger), filepath.Join(h.settings, logFolder), filepath.Join(h.settings, offFolder), filepath.Join(h.settings, agent.OthersFolder)}, filepath.Join(h.settings, name))
}

const notOurs = "There is something in it that setup did not make"

func (h host) foundPrograms(ctx context.Context) ([]finding, error) {
	list, err := findAll(h.programs, h.settings)
	if err != nil || len(list) == 0 || !h.isOneFolder() {
		return list, err
	}
	entries, err1 := os.ReadDir(h.settings)
	files, err2 := h.foundFiles(ctx)
	isLeft := len(entries) == 0 // an empty folder is ours
	for _, entry := range entries {
		hasOthers := entry.Name() == filepath.Base(h.data) && len(files) > 0 && files[len(files)-1].stays != ""
		isLeft = isLeft || h.isOwn(entry.Name()) && !hasOthers
	}
	if !isLeft {
		list[len(list)-1].stays = notOurs
	}
	return list, errors.Join(err1, err2)
}

// removeSettings leaves the folders in it to the other traces.
func (h host) removeSettings() error {
	entries, err := os.ReadDir(h.settings)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		if !entry.IsDir() && h.isOwn(entry.Name()) {
			err = errors.Join(err, removeFile(filepath.Join(h.settings, entry.Name())))
		}
	}
	_ = os.Remove(h.settings) // when something is still in it, foundPrograms says so
	return err
}

func (h host) downloadsTrace() trace {
	folder := func(ctx context.Context) (path string, owner *person, err error) {
		owner, err = h.system.owner(ctx)
		if err != nil || owner == nil {
			return h.cache, owner, err
		}
		return h.system.cacheOf(owner.home), owner, nil
	}
	return trace{
		name: "Downloads",
		found: func(ctx context.Context) ([]finding, error) {
			path, _, err := folder(ctx)
			if err != nil {
				return nil, err
			}
			list, err := findAll(path)
			if len(list) > 0 && isBelow(h.self, path) {
				list[0].stays = staysInCache
			}
			return list, err
		},
		remove: func(ctx context.Context, _ *terminal.Step) error {
			path, owner, err := folder(ctx)
			if err != nil || owner == nil {
				return errors.Join(err, os.RemoveAll(path))
			}
			return deleteAtHome(*owner, path)
		},
	}
}

// deleteAtHome does not leave the home folder, wherever its owner has put a link.
func deleteAtHome(p person, path string) error {
	root, err := os.OpenRoot(p.home)
	if err != nil {
		return err
	}
	defer root.Close()
	rel, err := filepath.Rel(p.home, path)
	if err != nil {
		return err
	}
	return root.RemoveAll(rel)
}

// connectPart is what a person has of VPS Connect.
type connectPart struct {
	person person
	files  []string // of VPS Connect itself, when it goes
	copies []string // of the key, see giveKey
	stays  []finding
}

// connectTrace is about everybody who uses this computer. With a VPS, it is only about the keys for that one: a person can
// also have keys for others, and such a file may be the only copy.
func (h host) connectTrace(only *vps) trace {
	var ofVPS []tunnel.Client
	if only != nil {
		ofVPS = h.clientsOf(only.Name)
	} else {
		ofVPS = h.allClients()
	}
	parts := func(ctx context.Context) (list []connectPart, err error) {
		people, err := h.system.people(ctx)
		for _, p := range people {
			list = append(list, h.connectOf(p, ofVPS, only == nil))
		}
		return list, err
	}
	return trace{
		name: "VPS Connect",
		found: func(ctx context.Context) (list []finding, err error) {
			all, err := parts(ctx)
			for _, c := range all {
				for _, path := range append(c.files, c.copies...) {
					list = append(list, finding{text: path})
				}
				list = append(list, c.stays...)
			}
			return list, err
		},
		remove: func(ctx context.Context, step *terminal.Step) error {
			all, err := parts(ctx)
			for _, c := range all {
				for _, path := range c.copies {
					// Whoever has used the key has written the addresses of the VPS next to it.
					err = errors.Join(err, deleteAtHome(c.person, tunnel.AddressesFile(path)), deleteAtHome(c.person, path))
				}
				if len(c.files) == 0 {
					continue
				}
				step.Detail("Removing it for " + c.person.name)
				// Only with the rights of that person: every folder on the way is theirs, and could be a link.
				if said, code, e := h.connectAs(ctx, c.person, nil, "", "disconnect"); e != nil || code != exitGone {
					err = errors.Join(err, fmt.Errorf("Could not remove it for %s: %s", c.person.name, cmp.Or(errorText(e), lastLines(said, 5))))
				}
			}
			return err
		},
	}
}

func (h host) connectOf(p person, ofVPS []tunnel.Client, isAll bool) (c connectPart) {
	c.person = p
	root, err := os.OpenRoot(p.home)
	if errors.Is(err, fs.ErrNotExist) { // many accounts of the system have none
		return c
	}
	if err != nil {
		c.stays = []finding{{text: p.home, stays: "This folder does not let root look for VPS Connect. " + err.Error()}}
		return c
	}
	defer root.Close()
	for _, k := range keysIn(root, ".", keyCopy) {
		if k.isFor(ofVPS) {
			c.copies = append(c.copies, filepath.Join(p.home, k.name))
		} else {
			c.stays = append(c.stays, finding{text: filepath.Join(p.home, k.name), stays: "It is not a key of the VPS on this computer, or nothing says that it is"})
		}
	}
	folder := connectFolder(p.home)
	files, err := findAll(folder, h.system.connectUnit(p.home))
	if err != nil || len(files) == 0 {
		return c
	}
	rel, _ := filepath.Rel(p.home, folder)
	keys := keysIn(root, rel, "")
	others := slices.DeleteFunc(slices.Clone(keys), func(k keyFile) bool { return k.isFor(ofVPS) })
	switch {
	case isAll || len(others) == 0:
		for _, file := range files {
			c.files = append(c.files, file.text)
		}
	case len(others) < len(keys):
		current := currentIn(root, rel)
		for _, k := range keys {
			if k.isFor(ofVPS) && k.name != current { // without that one, VPS Connect would not start any more
				c.copies = append(c.copies, filepath.Join(folder, k.name))
			}
		}
		c.stays = append(c.stays, finding{text: folder, stays: "It has keys of other VPSs too, so it stays. To remove it: " + npx + " disconnect"})
	case len(ofVPS) == 0:
		c.stays = append(c.stays, finding{text: folder, stays: "Nothing says for which VPS its keys are, so it stays. To remove it: " + npx + " disconnect"})
	}
	return c
}

// keyFile is a key that a person has.
type keyFile struct {
	owner  person
	name   string
	client tunnel.Client
	err    error // when it is no key
}

func (k keyFile) isFor(ofVPS []tunnel.Client) bool {
	return k.err == nil && slices.ContainsFunc(ofVPS, func(one tunnel.Client) bool { return one.ServerKey == k.client.ServerKey })
}

// keysIn reads the key files with this beginning of the name.
func keysIn(root *os.Root, folder, begin string) (keys []keyFile) {
	entries, _ := fs.ReadDir(root.FS(), filepath.ToSlash(folder))
	for _, entry := range entries {
		if name := entry.Name(); strings.HasPrefix(name, begin) && strings.HasSuffix(name, ".conf") {
			raw, _ := readPlain(root, filepath.Join(folder, name))
			client, err := tunnel.ParseClient(string(raw))
			keys = append(keys, keyFile{name: name, client: client, err: err})
		}
	}
	return keys
}

// allClients are those of every VPS that is here, or of which only the record is left.
func (h host) allClients() (all []tunnel.Client) {
	names, _ := h.names()
	records, _ := filepath.Glob(h.record("*"))
	for _, file := range records {
		names = append(names, strings.TrimSuffix(filepath.Base(file), ".pub"))
	}
	for _, name := range append(names, usualName) {
		all = append(all, h.clientsOf(name)...)
	}
	return all
}

// clientsOf are the keys that this computer has for a VPS. Each VPS has another public key.
func (h host) clientsOf(name string) (ofVPS []tunnel.Client) {
	if client, isThere := h.recordedKey(name); isThere {
		ofVPS = append(ofVPS, client)
	}
	for _, file := range []string{h.key(name, agentKey), h.key(name, deviceKey), h.agentFile(name)} {
		raw, _ := os.ReadFile(file)
		if client, err := tunnel.ParseClient(string(raw)); err == nil {
			ofVPS = append(ofVPS, client)
		}
	}
	return ofVPS
}

// mostKeys is per person. Each one that does not answer takes time, and everybody can put files into his own folder.
const mostKeys = 4

// reach connects to the dashboard with a key that somebody here has for this VPS. A key can be revoked, or not be what it
// looks like, so it tries one after the other. That of the agent does not open the dashboard.
func (h host) reach(ctx context.Context, v vps, atStop func(putBack func())) (conn connection, err error) {
	s, err := vm.Load(h.settingsOf(v.Name))
	if err != nil {
		return conn, errNoKey
	}
	return h.reachAt(ctx, h.clientsOf(v.Name), s.Port, atStop)
}

func (h host) reachAt(ctx context.Context, ofVPS []tunnel.Client, port uint16, atStop func(putBack func())) (conn connection, err error) {
	if len(ofVPS) == 0 {
		return conn, errNoKey
	}
	people, err := h.system.people(ctx)
	if err != nil {
		return conn, err
	}
	var keys []keyFile
	for _, p := range people {
		root, err := os.OpenRoot(p.home)
		if err != nil {
			continue
		}
		rel, _ := filepath.Rel(p.home, connectFolder(p.home))
		mine, current := keysIn(root, rel, ""), currentIn(root, rel)
		isInUse := slices.ContainsFunc(mine, func(k keyFile) bool { return k.name == current && k.isFor(ofVPS) })
		of := slices.DeleteFunc(append(mine, keysIn(root, ".", keyCopy)...), func(k keyFile) bool { return !k.isFor(ofVPS) })
		root.Close()
		of = of[:min(len(of), mostKeys)]
		for i := range of {
			of[i].owner = p
		}
		if len(of) == 0 {
			continue
		}
		if isInUse { // with the key of another VPS it can run on, and nobody would start it again after a deletion
			if err := h.system.pauseConnect(ctx, p, atStop); err != nil {
				return conn, err
			}
		}
		keys = append(keys, of...)
	}
	if len(keys) == 0 {
		return conn, errNoKey
	}
	dir, err := os.MkdirTemp("", "vps-setup-")
	if err != nil {
		return conn, err
	}
	defer os.RemoveAll(dir)
	atStop(func() { _ = os.RemoveAll(dir) })
	for i, k := range keys {
		file := filepath.Join(dir, fmt.Sprint(i, ".conf"))
		if err := os.WriteFile(file, []byte(here(k.client, port).String()), 0o600); err != nil {
			return conn, err
		}
		conn, e := connectTo(ctx, file)
		if e == nil {
			return conn, nil
		}
		err = cmp.Or(err, e)
		if ctx.Err() != nil {
			break
		}
	}
	return conn, err
}
