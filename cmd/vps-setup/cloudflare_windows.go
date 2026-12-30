package main

import (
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

	"vps-control/internal/tunnel"
)

// keyFile is a key that VPS Connect of one person has.
type keyFile struct {
	owner        person
	name         string
	key, learned []byte
	isInUse      bool
}

// reach connects to the dashboard of v with a key that VPS Connect has for it. A key can be revoked, or not be what it
// looks like, so it tries one after the other.
func (in installer) reach(ctx context.Context, v vps, atStop func(putBack func())) (conn connection, err error) {
	keys, err := in.keysOf(v)
	if err != nil {
		return conn, err
	}
	if len(keys) == 0 {
		return conn, errNoKey
	}
	// Copies, since the tunnel writes next to its key file, and the folder belongs to a person who has fewer rights. Everybody
	// can read what is in Program Files, so newFolder is not good enough for them.
	dir := filepath.Join(in.pc.programFiles, temporary+strings.ToLower(rand.Text()))
	clean := func() { _ = os.RemoveAll(dir) }
	atStop(clean)
	defer clean()
	if err := in.pc.privateDir(dir, ""); err != nil {
		return conn, err
	}
	for i, k := range keys {
		conn, e := in.reachWith(ctx, k, filepath.Join(dir, fmt.Sprint(i, ".conf")), atStop)
		if e == nil {
			return conn, nil
		}
		err = cmp.Or(err, e) // the first key is the best one, so its error says most
		if ctx.Err() != nil {
			break
		}
	}
	return conn, err
}

// reachWith writes the key into file. VPS Connect has to end when it uses the same key: the VPS answers only one of two
// programs with it.
func (in installer) reachWith(ctx context.Context, k keyFile, file string, atStop func(putBack func())) (connection, error) {
	if k.isInUse {
		if k.owner.sid == in.pc.sid { // nobody can start a program for another person
			atStop(in.startConnect)
		}
		if err := k.owner.endConnect(); err != nil {
			return connection{}, err
		}
	}
	if err := os.WriteFile(file, k.key, 0o600); err != nil {
		return connection{}, err
	}
	if k.learned != nil {
		if err := os.WriteFile(tunnel.AddressesFile(file), k.learned, 0o600); err != nil {
			return connection{}, err
		}
	}
	return in.pc.connectTo(ctx, file)
}

func (p person) endConnect() error {
	root, err := p.open(p.roaming)
	if err != nil {
		return err
	}
	defer root.Close()
	folder, err := realFolder(root, p.roaming)
	if err == nil {
		err = endProgramsIn(folder)
	}
	return inRoot(err, p.roaming)
}

// keysOf finds the keys for v at VPS Connect, the most likely one first. The one of the agent does not open the dashboard.
func (in installer) keysOf(v vps) (keys []keyFile, err error) {
	ofVPS := in.clientsOf(v)
	if len(ofVPS) == 0 {
		return nil, nil
	}
	people, err := in.pc.people()
	if err != nil {
		return nil, err
	}
	first := func(is bool) int { // for sorting
		if is {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(people, func(a, b person) int { return first(a.sid == in.pc.sid) - first(b.sid == in.pc.sid) })
	for _, p := range people {
		ofPerson := p.keysOf(ofVPS)
		slices.SortStableFunc(ofPerson, func(a, b keyFile) int { return first(a.isInUse) - first(b.isInUse) })
		keys = append(keys, ofPerson[:min(len(ofPerson), mostKeys)]...)
	}
	return keys, nil
}

// mostKeys is per person. Each one that does not answer takes time, and everybody can put files into his own folder.
const mostKeys = 4

// keysOf leaves out what it cannot read.
func (p person) keysOf(ofVPS []tunnel.Client) (keys []keyFile) {
	root, err := p.open(p.roaming)
	if err != nil {
		return nil
	}
	defer root.Close()
	folder, err := filepath.Rel(root.Name(), p.roaming)
	if err != nil {
		return nil
	}
	entries, _ := fs.ReadDir(root.FS(), filepath.ToSlash(folder))
	current := currentIn(root, folder)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.EqualFold(filepath.Ext(name), ".conf") {
			continue
		}
		raw, _ := root.ReadFile(filepath.Join(folder, name))
		key, err := tunnel.ParseClient(string(raw))
		if err != nil || !slices.ContainsFunc(ofVPS, func(one tunnel.Client) bool { return one.ServerKey == key.ServerKey }) {
			continue
		}
		learned, _ := root.ReadFile(tunnel.AddressesFile(filepath.Join(folder, name)))
		keys = append(keys, keyFile{p, name, raw, learned, strings.EqualFold(name, current)})
	}
	return keys
}

// startConnect opens VPS Connect like a double click does: without administrator rights, and it goes on with its key.
func (in installer) startConnect() {
	if folder, err := connectDir(); err == nil && in.hasConnect() {
		_ = in.pc.openProgram(filepath.Join(folder, "vps-connect.exe"))
	}
}

func openInExplorer(program string) error {
	err := exec.Command("explorer.exe", program).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) { // it reports failure even when it worked
		return nil
	}
	return err
}
