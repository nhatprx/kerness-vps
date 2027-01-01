package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Reading is what a project uses at one moment. What only grows starts again when the project does.
type Reading struct {
	Name      string
	State     string // as in Project
	CreatedAt int64
	StartedAt int64 // 0 while it does not run
	Limits    Limits
	CPU       time.Duration // used since the start
	Memory    uint64        // without what Linux can take back at once
	Disk      *uint64
	RX, TX    uint64
	Kills     uint64 // programs that Linux ended because memory was missing
	OverLimit uint64 // how often the project wanted more than its limit, and got nothing
	Ports     []int  // that domains lead to
}

// Readings asks Incus once for all projects.
func (m *Manager) Readings(ctx context.Context) ([]Reading, error) {
	return m.readings(ctx, func(i instance) (string, bool) { return i.Name, i.isOurs() })
}

// readings is for the instances that which names.
func (m *Manager) readings(ctx context.Context, which func(instance) (name string, ok bool)) ([]Reading, error) {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=2", nil, &found); err != nil {
		return nil, err
	}
	list := []Reading{}
	for _, i := range found {
		name, ok := which(i)
		if !ok {
			continue
		}
		r := Reading{Name: name, State: "other", CreatedAt: i.CreatedAt.UnixMilli(), Limits: i.limits()}
		for device := range i.Devices {
			for _, prefix := range []string{webDevice, ownWebDevice} { // never both for one port
				if number, ok := strings.CutPrefix(device, prefix); ok {
					if port, err := strconv.Atoi(number); err == nil {
						r.Ports = append(r.Ports, port)
					}
				}
			}
		}
		slices.Sort(r.Ports)
		if i.State != nil {
			if root, ok := i.State.Disk["root"]; ok {
				r.Disk = &root.Usage
			}
		}
		switch i.Status {
		case "Stopped":
			r.State = "stopped"
		case "Running":
			r.State = "running"
			r.StartedAt = i.LastUsedAt.UnixMilli()
			if i.State != nil {
				r.CPU, r.Memory = time.Duration(i.State.CPU.Usage), i.usedMemory()
				net := i.State.Network["eth0"].Counters
				r.RX, r.TX = net.Received, net.Sent
			}
			events := i.counters("memory.events")
			r.Kills, r.OverLimit = events["oom_kill"], events["oom"]
		}
		list = append(list, r)
	}
	return list, nil
}

// Pool is the disk that all projects share, and how much of it they really use, in bytes.
func (m *Manager) Pool(ctx context.Context) (used, total uint64, err error) {
	free, total, err := m.Space(ctx)
	return total - free, total, err
}

// cgroups is where Linux counts for each project. Everybody may read it.
var cgroups = "/sys/fs/cgroup"

func (i instance) counters(file string) map[string]uint64 {
	raw, _ := os.ReadFile(filepath.Join(cgroups, "lxc.payload."+i.Name, file))
	list := map[string]uint64{}
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) == 2 {
			list[f[0]], _ = strconv.ParseUint(f[1], 10, 64)
		}
	}
	return list
}

// usedMemory leaves out the files that Linux keeps in memory only because it has room. With them, every project looks full
// after a while.
func (i instance) usedMemory() uint64 {
	of := i.counters("memory.stat")
	return i.State.Memory.Usage - min(i.State.Memory.Usage, of["inactive_file"]+of["active_file"]+of["slab_reclaimable"])
}

// Inner is a Docker container in a project. The project says so, and that is not to be trusted: it is for looking at only.
type Inner struct {
	Name   string  `json:"name"`
	Image  string  `json:"image"`
	State  string  `json:"state"`
	Status string  `json:"status"`
	CPU    float64 `json:"cpu"` // percent of one core
	Memory uint64  `json:"memory"`
}

const (
	innerWithin = 15 * time.Second
	mostInner   = 100
	// What Docker says about that many is much smaller.
	mostSaid = 512 << 10
)

// innerScript ends by itself, because ending "incus exec" from here can leave the program in the project. It does not wake
// Docker when that sleeps, see ready.sh: then nothing runs.
const innerScript = `command -v docker >/dev/null || exit 0
! systemctl is-active -q docker.socket 2>/dev/null || systemctl is-active -q docker.service || exit 0
timeout -k 1 5 docker ps -a --format '{{json .}}' && timeout -k 1 8 docker stats --no-stream --format '{{json .}}'`

// Containers asks Docker in a project. Without Docker there are none.
func (m *Manager) Containers(ctx context.Context, name string) ([]Inner, error) {
	ctx, cancel := context.WithTimeout(ctx, innerWithin)
	defer cancel()
	var said bytes.Buffer
	err := m.Run(ctx, name, nil, &limited{&said, mostSaid}, io.Discard, "sh", "-c", innerScript)
	if err != nil && (errors.Is(err, ErrStopped) || errors.Is(err, ErrMissing)) {
		return nil, err
	}
	list := parseInner(said.String())
	if err != nil && len(list) == 0 {
		return nil, errors.New("Docker in this instance does not answer")
	}
	return list, nil
}

// limited forgets what is too much.
type limited struct {
	to   *bytes.Buffer
	left int
}

func (l *limited) Write(p []byte) (int, error) {
	kept := p[:min(len(p), l.left)]
	l.left -= len(kept)
	l.to.Write(kept)
	return len(p), nil
}

func parseInner(said string) []Inner {
	list, at := []Inner{}, map[string]int{}
	for line := range strings.Lines(said) {
		var row struct{ Names, Image, State, Status, Name, CPUPerc, MemUsage string }
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		if row.Names != "" {
			if _, isKnown := at[row.Names]; !isKnown && len(list) < mostInner {
				at[row.Names] = len(list)
				list = append(list, Inner{Name: plain(row.Names), Image: plain(row.Image), State: plain(row.State), Status: plain(row.Status)})
			}
			continue
		}
		if i, ok := at[row.Name]; ok {
			if cpu, err := strconv.ParseFloat(strings.TrimSuffix(row.CPUPerc, "%"), 64); err == nil && cpu >= 0 && cpu < 1e6 {
				list[i].CPU = cpu
			}
			used, _, _ := strings.Cut(row.MemUsage, " ")
			list[i].Memory = parseSize(used)
		}
	}
	return list
}

// plain keeps a text short and without anything that changes how a line looks.
func plain(text string) string {
	text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, text)
	if letters := []rune(text); len(letters) > 120 {
		return string(letters[:119]) + "…"
	}
	return text
}

// parseSize reads what Docker writes, such as 12.5MiB.
func parseSize(text string) uint64 {
	units := map[string]float64{"B": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40, "kB": 1e3, "MB": 1e6, "GB": 1e9}
	at := strings.IndexFunc(text, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
	if at < 0 {
		return 0
	}
	value, err := strconv.ParseFloat(text[:at], 64)
	if size := value * units[text[at:]]; err == nil && size < 1<<50 {
		return uint64(size)
	}
	return 0
}
