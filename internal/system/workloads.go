package system

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Container struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Image  string  `json:"image"`
	State  string  `json:"state"`
	Status string  `json:"status"`
	Ports  string  `json:"ports"`
	CPU    *string `json:"cpu"`
	Mem    *string `json:"mem"`
}

type Service struct {
	Name        string `json:"name"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

type Process struct {
	PID     int     `json:"pid"`
	User    string  `json:"user"`
	CPU     float64 `json:"cpu"`
	Mem     float64 `json:"mem"`
	RSS     uint64  `json:"rss"`
	Command string  `json:"command"`
}

const (
	readTimeout   = 25 * time.Second
	actionTimeout = 90 * time.Second
	logLines      = "400"
)

// Names must not start with "-", so they can never be read as an option.
var (
	containerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	serviceName   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9@._:\\-]{0,240}\.service$`)

	ErrBadName = errors.New("This name is not valid")
)

func (*Machine) Containers(ctx context.Context, withStats bool) ([]Container, error) {
	ps, err := run(ctx, readTimeout, "docker", "ps", "-a", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	stats := ""
	if withStats {
		// Usage figures are optional: the list is still useful without them.
		stats, _ = run(ctx, readTimeout, "docker", "stats", "--no-stream", "--format", "{{json .}}")
	}
	return parseContainers(ps, stats)
}

func parseContainers(ps, stats string) ([]Container, error) {
	type usage struct{ Name, CPUPerc, MemUsage string }
	byName := map[string]usage{}
	for line := range strings.Lines(stats) {
		var u usage
		if json.Unmarshal([]byte(line), &u) == nil {
			byName[u.Name] = u
		}
	}
	list := []Container{}
	for line := range strings.Lines(ps) {
		var row struct{ ID, Names, Image, State, Status, Ports string }
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, err
		}
		c := Container{ID: row.ID, Name: row.Names, Image: row.Image, State: row.State, Status: row.Status, Ports: row.Ports}
		if u, ok := byName[c.Name]; ok {
			c.CPU, c.Mem = &u.CPUPerc, &u.MemUsage
		}
		list = append(list, c)
	}
	return list, nil
}

func (*Machine) ContainerAction(ctx context.Context, name string, verb Verb) error {
	if !containerName.MatchString(name) || !verb.Valid() {
		return ErrBadName
	}
	_, err := run(ctx, actionTimeout, "docker", string(verb), name)
	return err
}

func (*Machine) ContainerLogs(ctx context.Context, name string) (string, error) {
	if !containerName.MatchString(name) {
		return "", ErrBadName
	}
	return runCombined(ctx, readTimeout, "docker", "logs", "--tail", logLines, "--timestamps", name)
}

func (*Machine) Services(ctx context.Context) ([]Service, error) {
	out, err := run(ctx, readTimeout, "systemctl", "list-units", "--type=service", "--all", "--plain", "--no-legend", "--no-pager")
	if err != nil {
		return nil, err
	}
	return parseServices(out), nil
}

func parseServices(out string) []Service {
	list := []Service{}
	for line := range strings.Lines(out) {
		// UNIT LOAD ACTIVE SUB DESCRIPTION...
		f := strings.Fields(line)
		if len(f) < 4 || !strings.HasSuffix(f[0], ".service") || f[1] == "not-found" {
			continue
		}
		list = append(list, Service{Name: f[0], Active: f[2], Sub: f[3], Description: strings.Join(f[4:], " ")})
	}
	return list
}

func (*Machine) ServiceAction(ctx context.Context, name string, verb Verb) error {
	if !serviceName.MatchString(name) || !verb.Valid() {
		return ErrBadName
	}
	_, err := run(ctx, actionTimeout, "sudo", "-n", "/usr/bin/systemctl", string(verb), name)
	return err
}

// Begin starts a service without waiting for it, for work that goes on while the dashboard itself restarts.
func (*Machine) Begin(ctx context.Context, name string) error {
	if !serviceName.MatchString(name) {
		return ErrBadName
	}
	_, err := run(ctx, actionTimeout, "sudo", "-n", "/usr/bin/systemctl", "start", "--no-block", name)
	return err
}

// ServiceState also counts how often systemd started the service again since somebody last did.
func (*Machine) ServiceState(ctx context.Context, name string) (active string, restarts int, err error) {
	if !serviceName.MatchString(name) {
		return "", 0, ErrBadName
	}
	out, err := run(ctx, readTimeout, "systemctl", "show", "--property=ActiveState,NRestarts", name)
	if err != nil {
		return "", 0, err
	}
	for line := range strings.Lines(out) {
		switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
		case "ActiveState":
			active = value
		case "NRestarts":
			restarts, _ = strconv.Atoi(value)
		}
	}
	return active, restarts, nil
}

func (*Machine) ServiceLogs(ctx context.Context, name string) (string, error) {
	if !serviceName.MatchString(name) {
		return "", ErrBadName
	}
	return runCombined(ctx, readTimeout, "journalctl", "-u", name, "-n", logLines, "--no-pager")
}

func (*Machine) Processes(ctx context.Context) ([]Process, error) {
	out, err := run(ctx, readTimeout, "ps", "-eo", "pid=,user:32=,pcpu=,pmem=,rss=,comm=", "--sort=-pcpu")
	if err != nil {
		return nil, err
	}
	return parseProcesses(out, 25), nil
}

func parseProcesses(out string, limit int) []Process {
	list := []Process{}
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		if len(list) == limit {
			break
		}
		p := Process{User: f[1], Command: strings.Join(f[5:], " ")}
		p.PID, _ = strconv.Atoi(f[0])
		p.CPU, _ = strconv.ParseFloat(f[2], 64)
		p.Mem, _ = strconv.ParseFloat(f[3], 64)
		p.RSS, _ = strconv.ParseUint(f[4], 10, 64)
		p.RSS *= 1024
		list = append(list, p)
	}
	return list
}
