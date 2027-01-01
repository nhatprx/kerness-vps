package project

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// All functions of one person are in one machine, see internal/functions. Nobody sees it: it has no imageKey, so it is no
// project. But it has the walls of one, and a network of its own, so that people cannot reach each other.

const (
	// The names are longer than a project's may be, so that the two never meet.
	functionsPrefix        = "vps-control-functions-of-person-" // and the ID of the person
	functionTemplatePrefix = "vps-control-functions-template-"
	functionPreparePrefix  = "vps-control-functions-prepare-"
	functionsKey           = "user.vps-control.functions"

	// FunctionPort is what stands for the door of a function on the VPS, as in WebSocket(name, FunctionPort). A project and a
	// function never have the same name, see internal/server/names.go.
	FunctionPort = 80
	// A machine that has just started needs a moment until systemd answers.
	functionsStartWithin = time.Minute
)

//go:embed functions.sh
var prepareFunctions string

var functionMachines = purpose{functionPreparePrefix, functionTemplatePrefix, begin + installNode + prepareFunctions, "2048", minDiskGB}

var validPerson = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,29}[a-z0-9])?$`) // Linux has room for 64 letters in the name of a machine

// Door leads from the VPS to a function.
type Door struct {
	Name   string // of the function
	Port   int    // in its machine
	IsOpen bool   // for cloudflared: domains lead to it
	IsSeen bool   // for the dashboard, see OpenView
}

func functionsOf(person string) (string, error) {
	if !validPerson.MatchString(person) {
		return "", fmt.Errorf("The ID %.50q of this person is not valid", person)
	}
	return functionsPrefix + person, nil
}

// EnsureFunctions makes the machine for the functions of a person, if there is none, gives it these limits, and starts it.
// They are ceilings, so 0 and everything that the VPS does not have stand for all that it has.
// It says whether the machine is new, and then it is empty. One change of a machine at a time: the caller sees to that.
func (m *Manager) EnsureFunctions(ctx context.Context, person string, limits Limits, log io.Writer) (isNew bool, err error) {
	name, err := functionsOf(person)
	if err != nil {
		return false, err
	}
	most, err := m.capacity(ctx)
	if err != nil {
		return false, err
	}
	limits = limits.within(most)
	if err := m.check(ctx, limits); err != nil {
		return false, err
	}
	end, err := m.begin(name, job{label: "Preparing"})
	if err != nil {
		return false, err
	}
	defer end()
	var now instance
	err = m.incus.call(ctx, http.MethodGet, instancePath(name)+"?recursion=1", nil, &now)
	switch {
	case isStatus(err, http.StatusNotFound):
		return true, m.newFunctions(ctx, name, person, limits, log)
	case err != nil:
		return false, err
	}
	if now.limits() != limits {
		if now.State != nil {
			if used := now.State.Disk["root"].Usage; used > uint64(limits.DiskGB)*gib {
				return false, InputError(fmt.Sprintf("The functions use %.1f GB of disk, so they cannot shrink to %d GB", float64(used)/gib, limits.DiskGB))
			}
		}
		err := m.incus.call(ctx, http.MethodPatch, instancePath(name), object{"config": limits.config(), "devices": object{"root": limits.root()}}, nil)
		if err != nil {
			return false, err
		}
	}
	if now.Status == "Running" {
		return false, nil
	}
	return false, m.startFunctions(ctx, name)
}

func (l Limits) within(most Capacity) Limits {
	size := func(wanted, most int) int {
		if wanted == 0 || wanted > most {
			return most
		}
		return wanted
	}
	return Limits{size(l.CPU, most.CPU), size(l.MemoryGB, most.MemoryGB), size(l.DiskGB, most.DiskGB)}
}

func (m *Manager) newFunctions(ctx context.Context, name, person string, limits Limits, log io.Writer) error {
	done, err := m.Turn(ctx, person, func() { fmt.Fprintln(log, "A build is running on the VPS. This waits for its turn") }) // for the template, which needs memory like a build
	if err != nil {
		return err
	}
	template, err := m.buildTemplate(ctx, functionMachines, log)
	done()
	if err != nil {
		return fmt.Errorf("Could not prepare the machine for functions: %w", err)
	}
	err = m.build(ctx, name, buildImage, limits, object{"type": "copy", "source": template, "instance_only": true},
		map[string]string{imageKey: "", functionsKey: person, "limits.processes": functionMachines.processes}, nil)
	if err != nil {
		return err
	}
	return m.orRemove(ctx, name, m.startFunctions(ctx, name))
}

func (m *Manager) startFunctions(ctx context.Context, name string) error {
	if err := m.setState(ctx, name, "start", false); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, functionsStartWithin, errors.New("The machine for functions does not start"))
	defer cancel()
	err := m.exec(ctx, name, root, nil, io.Discard, "sh", "-c", "until systemctl list-units --type=target >/dev/null 2>&1; do sleep 0.1; done")
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

// DeleteFunctions deletes the machine with all functions of a person. It is no error when there is none.
func (m *Manager) DeleteFunctions(ctx context.Context, person string) error {
	name, err := functionsOf(person)
	if err != nil {
		return err
	}
	end, err := m.begin(name, job{label: "Deleting"})
	if err != nil {
		return err
	}
	defer end()
	return m.remove(ctx, name)
}

// RunInFunctions runs a program as root in the machine of a person, as Run does in a project.
func (m *Manager) RunInFunctions(ctx context.Context, person string, in io.Reader, out, log io.Writer, command ...string) error {
	name, err := functionsOf(person)
	if err != nil {
		return err
	}
	cmd := m.command(ctx, name, root, command...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, log
	return cmd.Run()
}

// SetFunctionDoors leads WebSocket and ViewSocket of these functions to their ports, and takes all other doors away.
func (m *Manager) SetFunctionDoors(ctx context.Context, person string, doors []Door) error {
	name, err := functionsOf(person)
	if err != nil {
		return err
	}
	next := map[string]map[string]string{}
	for _, d := range doors {
		if !validName.MatchString(d.Name) || d.Port < 1 || d.Port > 65535 {
			return fmt.Errorf("The door %.50q is not valid", d.Name)
		}
		to := "tcp:127.0.0.1:" + strconv.Itoa(d.Port)
		if d.IsOpen {
			group, err := m.webGroup()
			if err != nil {
				return err
			}
			open := webProxy(d.Name, FunctionPort, group)
			open["connect"] = to
			next[webDevice+d.Name] = open
		}
		if d.IsSeen {
			next[viewDevice+d.Name] = map[string]string{
				"type": "proxy", "bind": "host", "listen": "unix:" + ViewSocket(d.Name, FunctionPort), "connect": to,
				"uid": strconv.Itoa(os.Getuid()), "gid": "0", "mode": "0600",
			}
		}
	}
	end, err := m.begin(name, job{label: "Changing domains"})
	if err != nil {
		return err
	}
	defer end()
	return m.changeDevices(ctx, name, func(devices map[string]map[string]string) error {
		maps.DeleteFunc(devices, func(device string, _ map[string]string) bool {
			return strings.HasPrefix(device, webDevice) || strings.HasPrefix(device, viewDevice)
		})
		maps.Copy(devices, next)
		return nil
	})
}

// PeopleWithFunctions are those who have such a machine.
func (m *Manager) PeopleWithFunctions(ctx context.Context) ([]string, error) {
	readings, err := m.FunctionReadings(ctx)
	people := []string{}
	for _, r := range readings {
		people = append(people, r.Name)
	}
	slices.Sort(people)
	return people, err
}

// FunctionReadings is Readings for the machines with functions. The names are the IDs of the people.
func (m *Manager) FunctionReadings(ctx context.Context) ([]Reading, error) {
	return m.readings(ctx, func(i instance) (string, bool) { return strings.CutPrefix(i.Name, functionsPrefix) })
}

// CleanFunctionBuilds deletes what was left behind when the VPS stopped in the middle. No function may be being built.
func (m *Manager) CleanFunctionBuilds(ctx context.Context) error {
	return m.discard(ctx, func(name string) bool {
		return strings.HasPrefix(name, functionBuildPrefix) || strings.HasPrefix(name, functionPreparePrefix)
	})
}
