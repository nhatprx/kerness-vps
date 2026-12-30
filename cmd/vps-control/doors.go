package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/secondstep"
	"vps-control/internal/store"
)

// listenAtDoor makes the socket where cloudflared brings the visitors of a door. The dashboard believes what comes in
// there, so the folder decides who may: vps-control.service makes it for a group that only cloudflared is in, and the
// socket gets that group from it.
func listenAtDoor(socket string) (net.Listener, error) {
	folder, err := os.Lstat(filepath.Dir(socket))
	if err != nil {
		return nil, err
	}
	if !folder.IsDir() || folder.Mode().Perm()&0o027 != 0 {
		return nil, fmt.Errorf("%s has the rights %v, so others could get in there", filepath.Dir(socket), folder.Mode())
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) { // from the last run
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0o660); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

// openDoors never keeps the dashboard from starting: the way in through WireGuard does not need them.
func openDoors(serve func(kind string, listener net.Listener), notice func(message string, ok bool)) {
	if _, err := os.Lstat(domains.DoorFolder); err != nil {
		return // not as a service, or with the units of an older version
	}
	for _, kind := range domains.DoorKinds {
		listener, err := listenAtDoor(domains.DoorSocket(kind))
		if err != nil {
			notice("The dashboard cannot be opened through the internet: "+err.Error(), false)
			continue
		}
		go serve(kind, listener)
	}
}

const database = "dashboard.db"

// openStore remembers whether this is the first start of a new VPS. One that was updated has a database from before.
func openStore(dir string) (*store.Store, error) {
	path := filepath.Join(dir, database)
	_, missing := os.Stat(path)
	st, err := store.Open(path)
	if err != nil || !errors.Is(missing, fs.ErrNotExist) {
		return st, err
	}
	if err := st.SetFirstRun(true); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// forgetSecondStep goes with a new password for the owner that was set without the old one.
func forgetSecondStep(dir string) error {
	path := filepath.Join(dir, database)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil // the first time
	}
	st, err := store.Open(path)
	if err != nil {
		return err
	}
	defer st.Close()
	steps, err := secondstep.New(st)
	if err != nil {
		return err
	}
	return steps.Remove(accounts.Owner)
}
