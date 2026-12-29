package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"vps-control/internal/tunnel"
)

// reach connects to the dashboard of v with a key that VPS Connect has for it. VPS Connect has to end for that: the VPS
// answers only one of two programs with the same key. goBack starts it again.
func (in installer) reach(ctx context.Context, v vps) (conn connection, goBack func(), err error) {
	owner, name, ofVPS, err := in.keyOf(v)
	if err != nil {
		return conn, nil, err
	}
	root, err := owner.open(owner.roaming)
	if err != nil {
		return conn, nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(root.Name(), owner.roaming)
	if err != nil {
		return conn, nil, err
	}
	key, err := root.ReadFile(filepath.Join(rel, name))
	if err != nil {
		return conn, nil, inRoot(err, owner.roaming)
	}
	if c, err := owner.connectFor(ofVPS); err != nil {
		return conn, nil, err
	} else if !c.isInUse { // otherwise it runs with the key of another VPS
		folder, err := realFolder(root, owner.roaming)
		if err == nil {
			err = endProgramsIn(folder)
		}
		if err != nil {
			return conn, nil, inRoot(err, owner.roaming)
		}
		goBack = in.startConnect
	}
	// A copy, since the tunnel writes next to its key file, and the folder belongs to a person who has fewer rights.
	dir, err := in.pc.newFolder()
	if err != nil {
		return conn, goBack, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, firstKey)
	if err := os.WriteFile(file, key, 0o600); err != nil {
		return conn, goBack, err
	}
	if learned, err := root.ReadFile(tunnel.AddressesFile(filepath.Join(rel, name))); err == nil {
		if err := os.WriteFile(tunnel.AddressesFile(file), learned, 0o600); err != nil {
			return conn, goBack, err
		}
	}
	conn, err = in.pc.connectTo(ctx, file)
	return conn, goBack, err
}

// keyOf finds a key for v at VPS Connect. The one of the agent does not open the dashboard.
func (in installer) keyOf(v vps) (owner person, name string, ofVPS []tunnel.Client, err error) {
	ofVPS = in.clientsOf(v)
	people, err := in.pc.people()
	if err != nil {
		return owner, "", nil, err
	}
	for _, p := range people {
		root, err := p.open(p.roaming)
		if err != nil {
			continue
		}
		rel, _ := filepath.Rel(root.Name(), p.roaming)
		files, _ := filepath.Glob(filepath.Join(literal(p.roaming), "*.conf"))
		for _, file := range files {
			raw, _ := root.ReadFile(filepath.Join(rel, filepath.Base(file)))
			key, err := tunnel.ParseClient(string(raw))
			if err == nil && slices.ContainsFunc(ofVPS, func(one tunnel.Client) bool { return one.ServerKey == key.ServerKey }) {
				root.Close()
				return p, filepath.Base(file), ofVPS, nil
			}
		}
		root.Close()
	}
	return owner, "", nil, errNoKey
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
