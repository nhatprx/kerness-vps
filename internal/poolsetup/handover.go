// Package poolsetup installs, updates and removes Agent Pool on the VPS. Setup is the part in the dashboard, which
// runs as an ordinary user: it downloads a release and asks for the rest. Installer is the part that needs root, and
// runs as vps-control-pool.service. They only share the files below.
package poolsetup

import (
	"errors"
	"regexp"
	"strconv"
)

const (
	// Folder is in the data directory of the dashboard. Everything in it is a mere request to the installer.
	Folder      = "agent-pool"
	requestFile = "request.json"
	codeFile    = "code.tar"

	service   = "agent-pool.service"
	installer = "vps-control-pool.service"
	program   = "/opt/agent-pool"
	accounts  = "/var/lib/agent-pool"
	// statusFile belongs to root. It is gone after a restart, like the work that it tells about.
	statusFile = "/run/vps-control-pool/status.json"
)

// request is what the dashboard asks root to do.
type request struct {
	Action         action `json:"action"`
	DeleteAccounts bool   `json:"deleteAccounts"` // for remove
}

type action string

const (
	install action = "install"
	remove  action = "remove"
)

// status is what root tells the dashboard: what it is doing, or why the last request failed.
type status struct {
	Step  string `json:"step"`
	Error string `json:"error"`
}

// contents are the parts of the repository that run on a VPS.
var contents = []string{"package.json", "src", "engine", "assets/logo.svg"}

var release = regexp.MustCompile(`^v(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})$`)

type version [3]int

func parseVersion(tag string) (v version, ok bool) {
	found := release.FindStringSubmatch(tag)
	if found == nil {
		return v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(found[i+1])
	}
	return v, true
}

var errNoRelease = errors.New("This repository has no release yet. A release is a tag such as v1.2.3")
