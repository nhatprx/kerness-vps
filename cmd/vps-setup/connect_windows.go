package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// connect is what goes and what stays of VPS Connect of one person.
type connect struct {
	goes    []string
	stays   []finding
	isInUse bool // with a key that stays, so it goes on
}

// connectTrace is about everybody who uses this PC. Another person than the owner may have pressed Uninstall.
func (in installer) connectTrace(partOf func(person) (connect, error)) trace {
	keys := []string{runKey, approvedKey}
	return trace{
		name: "VPS Connect",
		found: func(context.Context) (list []finding, err error) {
			people, err := in.pc.people()
			for _, p := range people {
				c, e := partOf(p)
				files, e2 := findAll(c.goes...)
				list, err = append(append(list, files...), c.stays...), errors.Join(err, e, e2)
				if c.isInUse {
					continue
				}
				for _, key := range keys { // only of those who are signed in
					isThere, e := in.pc.users.hasValue(p.sid+`\`+key, runValue)
					if isThere {
						list = append(list, finding{text: fmt.Sprintf(`the value "%s" in the registry of %s, %s`, runValue, p.name, key)})
					}
					err = errors.Join(err, e)
				}
			}
			return list, err
		},
		remove: func(_ context.Context, step *terminal.Step) error {
			people, err := in.pc.people()
			for _, p := range people {
				c, e := partOf(p)
				if e != nil {
					err = errors.Join(err, e)
					continue
				}
				if !c.isInUse {
					if isSignedIn, e := in.pc.users.has(p.sid); e == nil && !isSignedIn && slices.ContainsFunc(c.goes, exists) {
						step.Warn(fmt.Sprintf(`%s is not signed in, so the value "%s" stays in the registry of that person, in %s. It does nothing any more`, p.name, runValue, runKey))
					}
					for _, key := range keys { // before the program ends, or it could come back
						err = errors.Join(err, in.pc.users.deleteValue(p.sid+`\`+key, runValue))
					}
				}
				err = errors.Join(err, p.deleteConnect(c))
			}
			return err
		},
	}
}

func everything(p person) (connect, error) { return connect{goes: []string{p.roaming}}, nil }

// keysFor finds what VPS Connect has for this VPS. A person can also have keys for VPSs on other computers, and such a file
// may be the only copy. Each VPS has another public key, and the agent and an unfinished installation know the one of v.
func (in installer) keysFor(v vps) func(person) (connect, error) {
	ofVPS, ofOthers := in.clientsOf(v), in.recordedKeys(filepath.Base(v.Folder))
	return func(p person) (connect, error) { return p.connectFor(ofVPS, ofOthers) }
}

// clientsOf returns nothing when it is not certain that a key is for v: with the wrong one, another VPS would be asked to
// take back its domains.
func (in installer) clientsOf(v vps) (ofVPS []tunnel.Client) {
	if v.hasTwin {
		return nil
	}
	read := func(files ...string) {
		for _, file := range files {
			raw, _ := os.ReadFile(file)
			if client, err := tunnel.ParseClient(string(raw)); err == nil {
				ofVPS = append(ofVPS, client)
			}
		}
	}
	// While these are there, the installation is not complete, and the agent can still be for the VPS before this one.
	if p := (plan{Name: filepath.Base(v.Folder)}); exists(in.key(p, "")) && !in.isForeign(in.dir) {
		read(in.key(p, agentKey), in.key(p, windowsKey))
	} else if v.IsMain { // the agent is only for this one
		read(filepath.Join(in.agentDir(), agentKey))
	}
	if client, isThere := in.recordedKey(filepath.Base(v.Folder)); isThere && len(ofVPS) == 0 {
		ofVPS = append(ofVPS, client)
	}
	return ofVPS
}

// These names are from cmd/vps-connect.
const (
	currentKey = "current"     // a file with the name of the key that is in use
	firstKey   = "device.conf" // in use when there is no such file
)

// currentIn is the name of the key file that VPS Connect in this folder uses.
func currentIn(root *os.Root, folder string) string {
	raw, err := root.ReadFile(filepath.Join(folder, currentKey))
	if err != nil {
		return firstKey
	}
	return filepath.Base(strings.TrimSpace(string(raw)))
}

// connectFor says nothing about the keys of the other VPSs on this PC, which of course stay.
func (p person) connectFor(ofVPS, ofOthers []tunnel.Client) (c connect, err error) {
	info, err := os.Lstat(p.roaming)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil || !info.IsDir() { // of a link, only the link goes
		return connect{goes: []string{p.roaming}}, err
	}
	root, err := p.open(p.roaming)
	if err != nil {
		return c, err
	}
	defer root.Close()
	rel, err := filepath.Rel(root.Name(), p.roaming)
	if err != nil {
		return c, err
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(rel))
	if err != nil {
		return c, inRoot(err, p.roaming)
	}
	isFor := func(key tunnel.Client, these []tunnel.Client) bool {
		return slices.ContainsFunc(these, func(one tunnel.Client) bool { return one.ServerKey == key.ServerKey })
	}
	var ours, stays, others []string
	for _, entry := range entries {
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".conf") {
			continue
		}
		raw, _ := root.ReadFile(filepath.Join(rel, entry.Name()))
		key, err := tunnel.ParseClient(string(raw))
		if err == nil && isFor(key, ofVPS) {
			ours = append(ours, entry.Name())
			continue
		}
		stays = append(stays, entry.Name())
		if err == nil && isFor(key, ofOthers) {
			others = append(others, entry.Name())
		}
	}
	if len(stays) == 0 {
		return connect{goes: []string{p.roaming}}, nil
	}
	current := currentIn(root, rel)
	contains := func(list []string, name string) bool {
		return slices.ContainsFunc(list, func(one string) bool { return strings.EqualFold(one, name) })
	}
	c.isInUse = contains(stays, current)
	why := "It is the key of a VPS on another computer, so it stays"
	if len(ofVPS) == 0 {
		why = "Nothing says for which VPS this key is, so it stays. To remove VPS Connect with all of its keys: " + npx + " disconnect"
	}
	for _, entry := range entries {
		key := strings.TrimSuffix(entry.Name(), tunnel.AddressesFile("")) // or something else
		path := filepath.Join(p.roaming, entry.Name())
		switch {
		case contains(others, entry.Name()):
		case contains(stays, entry.Name()):
			c.stays = append(c.stays, finding{text: path, stays: why})
		case contains(ours, key), !c.isInUse && !contains(stays, key): // without a key, the program goes too
			c.goes = append(c.goes, path)
		}
	}
	return c, nil
}

// deleteConnect also ends what runs there, because Windows keeps the file of a program that runs.
func (p person) deleteConnect(c connect) error {
	if !slices.ContainsFunc(c.goes, exists) {
		return nil
	}
	root, err := p.open(p.roaming)
	if err != nil {
		return err
	}
	defer root.Close()
	if !c.isInUse {
		folder, e := realFolder(root, p.roaming)
		if e == nil {
			err = endProgramsIn(folder)
		} else if link, e2 := os.Lstat(p.roaming); e2 == nil && link.IsDir() {
			return inRoot(e, p.roaming)
		} // otherwise it is a link itself, and only that goes
	}
	return errors.Join(err, patiently(func() error { return deleteIn(root, c.goes...) }))
}
