package project

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A new project is a copy of a machine that has Docker already. The dashboard makes one for each operating system in the
// background, and again each month for the security updates. While there is none, a project starts from the plain image,
// and Docker comes with its first app.

const (
	// The name is longer than one of a project may be, so that the two never meet.
	readyPrefix = "vps-control-instance-template-"
	// readyKey has the operating system. Only a machine that is complete has it.
	readyKey = "user.vps-control.ready"
	// recipeKey says what it was made from.
	recipeKey = "user.vps-control.recipe"

	readyDiskGB = 10
	readyFreeGB = 20 // of the disk of all projects. With less, new projects go on without
)

//go:embed ready.sh
var prepareReady string

func plainImage(image string) object {
	return object{"type": "image", "protocol": "simplestreams", "server": imageServer, "alias": image}
}

// buildNew makes the stopped machine of a new project, from the best that there is.
func (m *Manager) buildNew(ctx context.Context, name, image string, limits Limits) error {
	copied, err := m.copyReady(ctx, name, image, limits)
	if copied {
		return nil
	}
	if refused := InputError(""); errors.As(err, &refused) || ctx.Err() != nil {
		return err
	}
	return m.build(ctx, name, image, limits, plainImage(image), nil, nil)
}

func (m *Manager) copyReady(ctx context.Context, name, image string, limits Limits) (copied bool, err error) {
	m.ready.RLock() // KeepReady deletes none of them now
	defer m.ready.RUnlock()
	all, err := m.readyMachines(ctx)
	if err != nil {
		return false, err
	}
	for _, i := range all {
		if i.Config[readyKey] == image {
			err := m.build(ctx, name, image, limits, object{"type": "copy", "source": i.Name, "instance_only": true},
				map[string]string{readyKey: "", recipeKey: ""}, nil)
			return err == nil, err
		}
	}
	return false, nil
}

// readyMachines has the newest first, and also those that are not complete.
func (m *Manager) readyMachines(ctx context.Context) ([]instance, error) {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=1", nil, &found); err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(i instance) bool { return !strings.HasPrefix(i.Name, readyPrefix) })
	slices.SortFunc(found, func(a, b instance) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return found, nil
}

// KeepReady makes the machines that are missing or too old, one after the other, and deletes the old ones. Only one of it
// may run at a time.
func (m *Manager) KeepReady(ctx context.Context, log io.Writer) error {
	all, err := m.readyMachines(ctx)
	if err != nil {
		return err
	}
	for _, i := range all {
		if i.Config[readyKey] == "" { // of one that was cut off
			err = errors.Join(err, m.remove(ctx, i.Name))
		}
	}
	for _, image := range images {
		sum := sha256.Sum256([]byte(image.ID + prepareReady + time.Now().UTC().Format("2006-01")))
		recipe := hex.EncodeToString(sum[:6])
		isGood := func(i instance) bool { return i.Config[readyKey] == image.ID && i.Config[recipeKey] == recipe }
		if !slices.ContainsFunc(all, isGood) {
			free, _, e := m.Space(ctx)
			if e != nil {
				return errors.Join(err, e)
			}
			if free < readyFreeGB*gib {
				continue
			}
			done, e := m.Turn(ctx, "the VPS", nil) // like a build, it needs memory
			if e != nil {
				return errors.Join(err, e)
			}
			e = m.makeReady(ctx, image.ID, recipe, log)
			done()
			if e != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", image.Label, e))
				continue // an old one is better than none
			}
		}
		err = errors.Join(err, m.dropReady(ctx, func(i instance) bool { return i.Config[readyKey] == image.ID && i.Config[recipeKey] != recipe }))
	}
	// Of an operating system that is not offered any more.
	return errors.Join(err, m.dropReady(ctx, func(i instance) bool {
		return !slices.ContainsFunc(images, func(one Image) bool { return one.ID == i.Config[readyKey] })
	}))
}

func (m *Manager) dropReady(ctx context.Context, isOld func(instance) bool) error {
	m.ready.Lock()
	defer m.ready.Unlock()
	all, err := m.readyMachines(ctx)
	for _, i := range all {
		if isOld(i) {
			err = errors.Join(err, m.remove(ctx, i.Name))
		}
	}
	return err
}

// makeReady makes one just like a project, so that its copies are projects without any difference.
func (m *Manager) makeReady(ctx context.Context, image, recipe string, log io.Writer) (err error) {
	suffix := make([]byte, 6)
	rand.Read(suffix)
	name := readyPrefix + hex.EncodeToString(suffix)
	limits := Limits{CPU: max(1, runtime.NumCPU()/2), MemoryGB: min(2, max(1, int(m.memoryBytes()/gib))), DiskGB: readyDiskGB}
	const priority = "limits.cpu.priority" // projects go first
	ctx, cancel := context.WithTimeoutCause(ctx, prepareWithin, errors.New("The downloads took too long"))
	defer cancel()
	// Without the key of a project, nobody sees it.
	if err := m.build(ctx, name, image, limits, plainImage(image), map[string]string{imageKey: "", priority: "1"}, nil); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanWithin)
			defer cancel()
			err = errors.Join(cmp.Or(context.Cause(ctx), err), m.remove(clean, name))
		}
	}()
	if err := m.setState(ctx, name, "start", false); err != nil {
		return err
	}
	if err := m.exec(ctx, name, root, strings.NewReader(prepareReady), log, "sh", "-s"); err != nil {
		return m.whyNoNetwork(ctx, name, log, err)
	}
	if err := m.shutDown(ctx, name); err != nil {
		return err
	}
	// Its network goes, because each copy gets one of its own.
	err = m.edit(ctx, name, func(s *settings) error {
		delete(s.Devices, "eth0")
		delete(s.Config, priority)
		delete(s.Config, imageKey)
		s.Config[readyKey], s.Config[recipeKey] = image, recipe
		return nil
	})
	if err != nil {
		return err
	}
	return m.incus.call(ctx, http.MethodDelete, networkPath(bridge(name)), nil, nil)
}
