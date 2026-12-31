// Package traffic counts the visitors of what is published. Those of a project come through a proxy of this package, the
// service vps-control-traffic, and the web server for static sites counts its own. Both write a file for each minute, which
// the dashboard reads, see internal/stats. It never writes down who came: from the addresses, only an estimate of how
// many different ones there were is left.
//
// The program vps-sites is built from this. So it must not contain the version of a release, or use packages that change
// with every one.
package traffic

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const (
	// Folder is made by deploy/vps-control-traffic.service. Only cloudflared and the dashboard can open the sockets in it.
	Folder = "/run/vps-control-traffic"
	// Ready is a socket that is there when the proxy works, also without any project.
	Ready = Folder + "/" + readyFile
	// Behind are the sockets of the projects, see WebSocket in internal/project.
	Behind = "/var/lib/vps-control-web"
	// CountsOfProjects and CountsOfSites hold the files with the counts.
	CountsOfProjects = Folder + "/counts"
	CountsOfSites    = "/run/vps-control-sites/counts"

	// KeptFor is how long the dashboard may be away before counts are lost.
	KeptFor = 2 * time.Hour

	OfProject = "project"
	OfSite    = "site"
)

const readyFile = "ready.sock"

// Socket is where the proxy answers for a port of a project.
func Socket(name string, port int) string { return fmt.Sprintf("%s/%s.%d.sock", Folder, name, port) }

var socketName = regexp.MustCompile(`^([a-z](?:[a-z0-9-]{0,28}[a-z0-9])?)\.([1-9][0-9]{0,4})\.sock$`)

// parse reads the name of a socket of a project. Those for the owner's own look at an app have other names.
func parse(file string) (name string, port int, ok bool) {
	found := socketName.FindStringSubmatch(file)
	if found == nil {
		return "", 0, false
	}
	port, _ = strconv.Atoi(found[2])
	return found[1], port, port <= 65535
}

// Target is what visitors come to. Port is 0 for a site.
type Target struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Port int    `json:"port,omitempty"`
}

// Steps is how many ranges the times have. The first one ends at 1 ms and each other one at twice the one before. The last
// one has no end.
const Steps = 17

func step(t time.Duration) int {
	i := 0
	for end := time.Millisecond; i < Steps-1 && t > end; end *= 2 {
		i++
	}
	return i
}

// Count is what came to a target within a minute.
type Count struct {
	Target
	Requests int64 `json:"requests"`
	// Status counts the answers by their first digit. The first number is for requests that ended without an answer because
	// the visitor went away.
	Status [6]int64 `json:"status"`
	// Millis is how long all requests together waited for the first byte of their answer, and Slow has how many were in
	// which range.
	Millis   float64      `json:"millis"`
	Slow     [Steps]int64 `json:"slow"`
	In       int64        `json:"in"`  // bytes from the visitors
	Out      int64        `json:"out"` // bytes to them
	Visitors Sketch       `json:"visitors"`
}

// Minute is the content of a file.
type Minute struct {
	Minute int64   `json:"minute"` // since 1970
	Counts []Count `json:"counts"`
}

// Quantile estimates the time, in milliseconds, within which a part of the requests got an answer.
func Quantile(slow [Steps]int64, part float64) float64 {
	total := int64(0)
	for _, n := range slow {
		total += n
	}
	if total == 0 {
		return 0
	}
	rest := part * float64(total)
	from, to := 0.0, 1.0
	for i, n := range slow {
		if rest <= float64(n) && n > 0 {
			if i == Steps-1 {
				return from
			}
			return from + (to-from)*rest/float64(n)
		}
		rest -= float64(n)
		from, to = to, to*2
	}
	return from
}
