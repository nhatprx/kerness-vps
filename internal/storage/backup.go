package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// What follows is for the backups, which copy Dir themselves.

func (m *Manager) InUse() bool { return m.garage.isOn() }

// Prepare lets Garage save its list of files to meta/snapshots, and returns what else belongs to a copy.
func (m *Manager) Prepare(ctx context.Context) (any, error) {
	m.busy.Lock()
	defer m.busy.Unlock()
	var answer struct {
		Error map[string]string `json:"error"` // by node, in an answer that is a success otherwise
	}
	if err := m.garage.call(ctx, http.MethodPost, "CreateMetadataSnapshot?node=self", nil, &answer); err != nil {
		return nil, err
	}
	for _, reason := range answer.Error {
		return nil, fmt.Errorf("Storage could not save its list of files: %s", reason)
	}
	return m.current(), nil
}

// Restore replaces all buckets and keys with those of a copy. fill brings the files to Dir. It refuses while there are
// buckets, so nothing that exists is lost.
func (m *Manager) Restore(ctx context.Context, size uint64, description json.RawMessage, fill func(ctx context.Context) error) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	if m.garage.isOn() {
		buckets, err := m.garage.buckets(ctx)
		if err != nil {
			return err
		}
		if len(buckets) > 0 {
			return refuse("Storage has buckets, and restoring would replace them. Delete them first")
		}
	}
	var saved settings
	if err := json.Unmarshal(description, &saved); err != nil {
		return errors.New("The description of Storage in this copy is damaged")
	}
	free, err := m.free(ctx)
	if err != nil {
		return err
	}
	if int64(size) > free-reserve {
		return refuse("The files of Storage need %d GB, and the disk of the VPS does not have that much room", size/gib+1)
	}
	if m.garage.isOn() {
		if err := m.garage.stop(ctx); err != nil {
			return err
		}
	}
	if err := fill(ctx); err != nil {
		return err
	}
	if err := m.save(saved); err != nil {
		return err
	}
	return m.garage.start(ctx)
}
