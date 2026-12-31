// Package project runs each project as an Incus instance: a small Linux machine with its own CPU, RAM, disk and network.
package project

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	Socket = "/var/lib/incus/unix.socket"

	// pool is created by deploy/install.sh.
	pool = "projects"
	acl  = "vps-control"
	// imageKey marks an instance as ours and records what it was made from.
	imageKey = "user.vps-control.image"
	// unfinishedKey marks an instance whose data is still coming back from a backup.
	unfinishedKey = "user.vps-control.unfinished"
	imageServer   = "https://images.linuxcontainers.org"
	// guestAPIKey is about the socket /dev/incus in a machine. Nothing here needs it, and one request to it can make
	// Incus use up the memory of the VPS (GHSA-23fc-ggg4-5r2r).
	guestAPIKey = "security.guestapi"

	gib         = 1 << 30
	minDiskGB   = 5
	stopTimeout = 30 // seconds, before a machine that does not shut down is cut off
)

type Image struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var images = []Image{{"ubuntu/26.04", "Ubuntu 26.04"}, {"debian/13", "Debian 13"}}

type Limits struct {
	CPU      int `json:"cpu"`
	MemoryGB int `json:"memoryGB"`
	DiskGB   int `json:"diskGB"`
}

type Usage struct {
	CPU    float64 `json:"cpu"` // percent of the project's own limit
	Memory uint64  `json:"memory"`
	Disk   *uint64 `json:"disk"`
}

type Project struct {
	Name      string  `json:"name"`
	State     string  `json:"state"` // running, stopped or other
	Busy      *string `json:"busy"`
	Image     string  `json:"image"`
	IP        *string `json:"ip"`
	CreatedAt int64   `json:"createdAt"`
	Limits    Limits  `json:"limits"`
	Usage     *Usage  `json:"usage"`
	Storage   bool    `json:"storage"` // whether it can reach Storage
	Pool      bool    `json:"pool"`    // whether it can reach Agent Pool
}

type Capacity struct {
	CPU         int     `json:"cpu"`
	MemoryGB    int     `json:"memoryGB"`    // the most that the VPS can have
	MemoryNowGB float64 `json:"memoryNowGB"` // what it has at this moment, or 0 when that is not known
	DiskGB      int     `json:"diskGB"`
	DiskFreeGB  int     `json:"diskFreeGB"`
}

type List struct {
	Projects []Project `json:"projects"`
	Capacity Capacity  `json:"capacity"`
	Images   []Image   `json:"images"`
}

func (l List) Has(name string) bool {
	return slices.ContainsFunc(l.Projects, func(p Project) bool { return p.Name == name })
}

// InputError is a request that cannot be carried out as asked. Its text is for the user.
type InputError string

func (e InputError) Error() string { return string(e) }

const (
	ErrBadName = InputError("An instance name has lowercase letters, digits and hyphens, starts with a letter, and has at most 30 characters")
	errTaken   = InputError("An instance with this name already exists")
	ErrMissing = InputError("This instance does not exist")
	ErrBusy    = InputError("The instance is busy. Wait until it is done, then try again")
	ErrStopped = InputError("The instance is stopped")
)

// MaxName is how long a name can be, see validName.
const MaxName = 30

var validName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,28}[a-z0-9])?$`)

// Manager carries out one action per project at a time.
type Manager struct {
	incus   *incus
	program string // the command line of Incus
	// memoryBytes is the most memory that the VPS can have.
	memoryBytes func() uint64
	// MemoryNow is the memory that the VPS has at this moment. It may be missing, and is set before the first use.
	MemoryNow func() uint64
	// Count is the socket on the VPS that counts the visitors of a port and passes them on to WebSocket. Without it,
	// those of own domains get to the port directly, see owntunnel.go. It is set before the first use.
	Count     func(name string, port int) string
	webGroup  func() (id string, err error)
	zfs       func(ctx context.Context, args ...string) ([]byte, error)
	kernelLog func(ctx context.Context) ([]byte, error)

	turn chan struct{} // see Turn

	mu      sync.Mutex
	jobs    map[string]job
	readers map[string]reader
	samples map[string]sample
}

type job struct {
	label string
	// draft is what List shows until Incus knows the project.
	draft *Project
}

// sample turns the CPU time that Incus counts into a percentage.
type sample struct {
	at      time.Time
	used    int64 // nanoseconds
	percent float64
}

func New(socket string, memoryBytes func() uint64) *Manager {
	return &Manager{incus: newIncus(socket), program: "incus", memoryBytes: memoryBytes, webGroup: webGroup, zfs: runZFS, kernelLog: readKernelLog, turn: make(chan struct{}, 1), jobs: map[string]job{}, readers: map[string]reader{}, samples: map[string]sample{}}
}

// begin reserves a project for one action. The returned function ends it.
func (m *Manager) begin(name string, j job) (end func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, busy := m.jobs[name]; busy {
		return nil, ErrBusy
	}
	m.jobs[name] = j
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.jobs, name)
	}, nil
}

// IsBusy says whether any project is being created or changed.
func (m *Manager) IsBusy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.jobs) > 0
}

type instance struct {
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	// LastUsedAt is the time of the last start.
	LastUsedAt time.Time                    `json:"last_used_at"`
	Config     map[string]string            `json:"config"`
	Devices    map[string]map[string]string `json:"devices"`
	Snapshots  []moment                     `json:"snapshots"`
	State      *struct {
		CPU struct {
			Usage int64 `json:"usage"`
		} `json:"cpu"`
		Memory struct {
			Usage uint64 `json:"usage"`
		} `json:"memory"`
		Disk map[string]struct {
			Usage uint64 `json:"usage"`
		} `json:"disk"`
		Network map[string]struct {
			Addresses []struct {
				Family  string `json:"family"`
				Address string `json:"address"`
				Scope   string `json:"scope"`
			} `json:"addresses"`
			Counters struct {
				Received uint64 `json:"bytes_received"`
				Sent     uint64 `json:"bytes_sent"`
			} `json:"counters"`
		} `json:"network"`
	} `json:"state"`
}

func (i instance) limits() Limits {
	return Limits{CPU: atoi(i.Config["limits.cpu"]), MemoryGB: atoi(i.Config["limits.memory"]), DiskGB: atoi(i.Devices["root"]["size"])}
}

func (i instance) isOurs() bool { return i.Config[imageKey] != "" && i.Config[unfinishedKey] == "" }

func (m *Manager) List(ctx context.Context) (List, error) {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=2", nil, &found); err != nil {
		return List{}, err
	}
	capacity, err := m.capacity(ctx)
	if err != nil {
		return List{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []Project{}
	known := map[string]bool{}
	for _, i := range found {
		if !i.isOurs() {
			continue
		}
		known[i.Name] = true
		p := m.describe(i, time.Now())
		if j, busy := m.jobs[i.Name]; busy {
			p.Busy = &j.label
		}
		list = append(list, p)
	}
	for name, j := range m.jobs {
		if j.draft != nil && !known[name] {
			p := *j.draft
			p.Busy = &j.label
			list = append(list, p)
		}
	}
	for name := range m.samples {
		if !known[name] {
			delete(m.samples, name)
		}
	}
	slices.SortFunc(list, func(a, b Project) int { return cmp.Compare(a.Name, b.Name) })
	return List{Projects: list, Capacity: capacity, Images: images}, nil
}

// describe needs the lock.
func (m *Manager) describe(i instance, now time.Time) Project {
	p := Project{
		Name: i.Name, State: "other", Image: imageLabel(i.Config[imageKey]), CreatedAt: i.CreatedAt.UnixMilli(),
		Limits: i.limits(),
	}
	_, p.Storage = i.Devices[storageDevice]
	_, p.Pool = i.Devices[poolDevice]
	switch i.Status {
	case "Stopped":
		p.State = "stopped"
	case "Running":
		p.State = "running"
	}
	if p.State != "running" || i.State == nil {
		delete(m.samples, i.Name)
		return p
	}
	p.Usage = &Usage{CPU: m.cpuPercent(i.Name, i.State.CPU.Usage, p.Limits.CPU, now), Memory: i.usedMemory()}
	if root, ok := i.State.Disk["root"]; ok {
		p.Usage.Disk = &root.Usage
	}
	for _, a := range i.State.Network["eth0"].Addresses {
		if a.Family == "inet" && a.Scope == "global" {
			p.IP = &a.Address
		}
	}
	return p
}

// cpuPercent compares with the previous reading. Several viewers may ask at nearly the same time, and
// readings too close together are not accurate, so those get the previous answer.
func (m *Manager) cpuPercent(name string, used int64, cores int, now time.Time) float64 {
	before, ok := m.samples[name]
	elapsed := now.Sub(before.at)
	if ok && elapsed < 2*time.Second {
		return before.percent
	}
	percent := 0.0
	if ok && cores > 0 && used >= before.used {
		percent = min(100, float64(used-before.used)/float64(elapsed.Nanoseconds())/float64(cores)*100)
	}
	m.samples[name] = sample{now, used, percent}
	return percent
}

// Space is the disk that all projects share, in bytes.
func (m *Manager) Space(ctx context.Context) (free, total uint64, err error) {
	var disk struct {
		Space struct {
			Used  uint64 `json:"used"`
			Total uint64 `json:"total"`
		} `json:"space"`
	}
	err = m.incus.call(ctx, http.MethodGet, "/1.0/storage-pools/"+pool+"/resources", nil, &disk)
	return disk.Space.Total - min(disk.Space.Used, disk.Space.Total), disk.Space.Total, err
}

func (m *Manager) capacity(ctx context.Context) (Capacity, error) {
	free, total, err := m.Space(ctx)
	if err != nil {
		return Capacity{}, err
	}
	c := Capacity{
		CPU: runtime.NumCPU(),
		// Rounded, because Linux reports slightly less than the machine has.
		MemoryGB:   int((m.memoryBytes() + gib/2) / gib),
		DiskGB:     int(total / gib),
		DiskFreeGB: int(free / gib),
	}
	if m.MemoryNow != nil {
		c.MemoryNowGB = math.Round(float64(m.MemoryNow())/gib*10) / 10
	}
	return c, nil
}

func (m *Manager) check(ctx context.Context, l Limits) error {
	most, err := m.capacity(ctx)
	if err != nil {
		return err
	}
	switch {
	case l.CPU < 1 || l.CPU > most.CPU:
		return InputError(fmt.Sprintf("CPU must be from 1 to %d", most.CPU))
	case l.MemoryGB < 1 || l.MemoryGB > most.MemoryGB:
		return InputError(fmt.Sprintf("RAM must be from 1 to %d GB", most.MemoryGB))
	case l.DiskGB < minDiskGB || l.DiskGB > most.DiskGB:
		return InputError(fmt.Sprintf("The disk must be from %d to %d GB", minDiskGB, most.DiskGB))
	}
	return nil
}

type object = map[string]any

func (l Limits) config() map[string]string {
	return map[string]string{"limits.cpu": strconv.Itoa(l.CPU), "limits.memory": gibibytes(l.MemoryGB)}
}

func (l Limits) root() map[string]string {
	return map[string]string{"type": "disk", "path": "/", "pool": pool, "size": gibibytes(l.DiskGB)}
}

func gibibytes(n int) string { return strconv.Itoa(n) + "GiB" }
func atoi(s string) int      { n, _ := strconv.Atoi(strings.TrimSuffix(s, "GiB")); return n }

func imageLabel(id string) string {
	if i := slices.IndexFunc(images, func(i Image) bool { return i.ID == id }); i >= 0 {
		return images[i].Label
	}
	return id
}

// bridge names the project's network. Linux allows 15 characters, so the name itself does not fit.
func bridge(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "vc-" + hex.EncodeToString(sum[:5])
}

// Create makes and starts a project. It leaves nothing behind when it fails.
func (m *Manager) Create(ctx context.Context, name, image string, limits Limits) error {
	if !validName.MatchString(name) {
		return ErrBadName
	}
	if !slices.ContainsFunc(images, func(i Image) bool { return i.ID == image }) {
		return InputError("This operating system is not available")
	}
	if err := m.check(ctx, limits); err != nil {
		return err
	}
	draft := &Project{Name: name, State: "other", Image: imageLabel(image), CreatedAt: time.Now().UnixMilli(), Limits: limits}
	end, err := m.begin(name, job{"Creating", draft})
	if err != nil {
		return err
	}
	defer end()

	err = m.build(ctx, name, image, limits, object{"type": "image", "protocol": "simplestreams", "server": imageServer, "alias": image}, nil, nil)
	if err != nil {
		return err
	}
	return m.orRemove(ctx, name, m.setState(ctx, name, "start", false))
}

// build makes a stopped machine with a network of its own, and with what is in extra and devices on top of the usual.
// It leaves nothing behind when it fails.
func (m *Manager) build(ctx context.Context, name, image string, limits Limits, source object, extra map[string]string, devices map[string]map[string]string) error {
	err := m.incus.call(ctx, http.MethodGet, instancePath(name), nil, nil)
	if err == nil {
		return errTaken
	}
	if !isStatus(err, http.StatusNotFound) {
		return err
	}
	if err := m.ensureACL(ctx); err != nil {
		return err
	}
	// Each project has its own network, so that projects cannot see each other.
	err = m.createNetwork(ctx, name, "Project "+name)
	if isStatus(err, http.StatusConflict) {
		// There is no project with this name, so a power cut left the network behind.
		if err = m.incus.call(ctx, http.MethodDelete, networkPath(bridge(name)), nil, nil); err == nil {
			err = m.createNetwork(ctx, name, "Project "+name)
		}
	}
	if err != nil {
		return m.orRemove(ctx, name, err)
	}
	config := limits.config()
	config[imageKey] = image
	config["limits.processes"] = "8192"        // a runaway project must not use up the process numbers of the VPS
	config["security.nesting"] = "true"        // Docker inside the project
	config["security.idmap.isolated"] = "true" // no two projects share user numbers on the VPS
	config[guestAPIKey] = "false"
	maps.Copy(config, extra)
	all := map[string]map[string]string{
		"root": limits.root(),
		"eth0": {"type": "nic", "name": "eth0", "network": bridge(name)},
	}
	maps.Copy(all, devices)
	return m.orRemove(ctx, name, m.incus.call(ctx, http.MethodPost, "/1.0/instances", object{
		"name": name, "type": "container", "profiles": []string{}, "config": config, "source": source, "devices": all,
	}, nil))
}

// orRemove clears up after a project that could not be made, if there is an error.
func (m *Manager) orRemove(ctx context.Context, name string, err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(err, m.remove(context.WithoutCancel(ctx), name))
}

func (m *Manager) createNetwork(ctx context.Context, name, description string) error {
	return m.incus.call(ctx, http.MethodPost, "/1.0/networks", object{
		"name": bridge(name), "type": "bridge", "description": description,
		"config": map[string]string{
			"ipv4.address": "auto", "ipv4.nat": "true", "ipv6.address": "none",
			"security.acls": acl, "security.acls.default.egress.action": "allow", "security.acls.default.ingress.action": "reject",
		},
	}, nil)
}

// ensureACL keeps projects away from every private network: each other, the VPS, its containers and the owner's home.
func (m *Manager) ensureACL(ctx context.Context) error {
	rules := object{
		"description": "Projects reach the internet only",
		"egress": []object{{
			"action": "reject", "state": "enabled",
			"destination": "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,169.254.0.0/16,198.18.0.0/15",
		}},
	}
	err := m.incus.call(ctx, http.MethodPut, "/1.0/network-acls/"+acl, rules, nil)
	if isStatus(err, http.StatusNotFound) {
		rules["name"] = acl
		err = m.incus.call(ctx, http.MethodPost, "/1.0/network-acls", rules, nil)
	}
	return err
}

// own returns a project, and refuses instances that were not made here.
func (m *Manager) own(ctx context.Context, name string) (instance, error) {
	var i instance
	if !validName.MatchString(name) {
		return i, ErrMissing
	}
	err := m.incus.call(ctx, http.MethodGet, instancePath(name)+"?recursion=1", nil, &i)
	if isStatus(err, http.StatusNotFound) || (err == nil && !i.isOurs()) {
		return i, ErrMissing
	}
	return i, err
}

// Configure changes the limits at once, also while the project runs.
func (m *Manager) Configure(ctx context.Context, name string, limits Limits) error {
	i, err := m.own(ctx, name)
	if err != nil {
		return err
	}
	if err := m.check(ctx, limits); err != nil {
		return err
	}
	if i.State != nil {
		if used := i.State.Disk["root"].Usage; used > uint64(limits.DiskGB)*gib {
			return InputError(fmt.Sprintf("The instance uses %.1f GB of its disk, so it cannot shrink to %d GB", float64(used)/gib, limits.DiskGB))
		}
	}
	end, err := m.begin(name, job{label: "Changing resources"})
	if err != nil {
		return err
	}
	defer end()
	return m.incus.call(ctx, http.MethodPatch, instancePath(name), object{
		"config": limits.config(), "devices": object{"root": limits.root()},
	}, nil)
}

func (m *Manager) Start(ctx context.Context, name string) error {
	return m.act(ctx, name, "Starting", func() error { return m.setState(ctx, name, "start", false) })
}
func (m *Manager) Stop(ctx context.Context, name string) error {
	return m.act(ctx, name, "Stopping", func() error { return m.shutDown(ctx, name) })
}
func (m *Manager) Restart(ctx context.Context, name string) error {
	return m.act(ctx, name, "Restarting", func() error {
		if err := m.shutDown(ctx, name); err != nil {
			return err
		}
		return m.setState(ctx, name, "start", false)
	})
}

// Delete removes a project with all its data.
func (m *Manager) Delete(ctx context.Context, name string) error {
	return m.act(ctx, name, "Deleting", func() error {
		m.endRead(name)
		return m.remove(ctx, name)
	})
}

func (m *Manager) act(ctx context.Context, name, label string, work func() error) error {
	if _, err := m.own(ctx, name); err != nil {
		return err
	}
	end, err := m.begin(name, job{label: label})
	if err != nil {
		return err
	}
	defer end()
	return work()
}

func (m *Manager) shutDown(ctx context.Context, name string) error {
	if m.setState(ctx, name, "stop", false) == nil {
		return nil
	}
	return m.setState(ctx, name, "stop", true)
}

func (m *Manager) setState(ctx context.Context, name, action string, force bool) error {
	return m.incus.call(ctx, http.MethodPut, instancePath(name)+"/state", object{"action": action, "timeout": stopTimeout, "force": force}, nil)
}

// remove also clears up a project that was only partly made.
func (m *Manager) remove(ctx context.Context, name string) error {
	_ = m.setState(ctx, name, "stop", true) // fails when it is off, and then the deletion succeeds anyway
	for _, path := range []string{instancePath(name), networkPath(bridge(name))} {
		if err := m.incus.call(ctx, http.MethodDelete, path, nil, nil); err != nil && !isStatus(err, http.StatusNotFound) {
			return err
		}
	}
	return nil
}

// CloseGuestAPI is for projects from before these two protections: it takes the guest API away from them, and root's
// rights from their way to Storage. It works while they run, but connections to Storage end once.
func (m *Manager) CloseGuestAPI(ctx context.Context) error {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=1", nil, &found); err != nil {
		return err
	}
	var failed error
	for _, i := range found {
		if !i.isOurs() || !dropRights(i.Devices) && i.Config[guestAPIKey] == "false" {
			continue
		}
		err := m.act(ctx, i.Name, "Protecting the VPS", func() error {
			return m.edit(ctx, i.Name, func(s *settings) error {
				s.Config[guestAPIKey] = "false"
				dropRights(s.Devices)
				return nil
			})
		})
		// One that is busy or gone can wait: the next start of the dashboard looks again.
		if err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrMissing) {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", i.Name, err))
		}
	}
	return failed
}

// Shell returns the command that opens a root shell inside a project.
func (m *Manager) Shell(ctx context.Context, name string) ([]string, error) {
	i, err := m.own(ctx, name)
	if err != nil {
		return nil, err
	}
	if i.Status != "Running" {
		return nil, ErrStopped
	}
	return []string{"incus", "exec", name, "--", "su", "-l"}, nil
}
