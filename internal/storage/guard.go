package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	checkEvery = 10 * time.Second
	// Garage keeps to the limits, except for uploads that are not complete and files deleted in the last ten minutes.
	// And other programs fill the disk as well. When less than this is left, no app can write until there is more again.
	pauseBelow  = 2 * gib
	resumeAbove = 3 * gib

	// idleFor is how long Garage goes on when nothing uses it any more. It only removes the files of what was deleted
	// after ten minutes, one by one.
	idleFor = 2 * time.Hour

	toleratedFailures = 6
	repeatNotice      = 24 * time.Hour
)

// Run keeps Storage from filling the disk of the VPS, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	m.busy.Lock() // a restore may have begun already
	isCutOff := m.current().Restoring
	m.busy.Unlock()
	if isCutOff {
		m.notice("Restoring Storage was interrupted, so its files are not complete. Restore it again on the Backups page", false)
	}
	for {
		if m.garage.isOn() {
			m.report(ctx, m.check(ctx))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Manager) report(ctx context.Context, err error) {
	switch {
	case ctx.Err() != nil:
	case err == nil:
		if m.failures >= toleratedFailures {
			m.notice("Storage works again", true)
		}
		m.failures = 0
	default:
		if m.failures++; m.failures == toleratedFailures {
			m.notice("Storage: "+err.Error(), false)
		}
	}
}

func (m *Manager) check(ctx context.Context) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	if !m.garage.isOn() { // turned off while this waited
		return nil
	}
	buckets, err := m.garage.buckets(ctx)
	if err != nil {
		return err
	}
	if len(buckets) == 0 {
		if err := m.stopIfUnused(ctx, idleFor); err != nil || !m.InUse() {
			return err
		}
	} else {
		m.setUnused(false)
	}
	for _, b := range buckets {
		if b.UnfinishedBytes == 0 || b.Quotas.MaxSize == nil || b.stored() <= *b.Quotas.MaxSize {
			continue
		}
		// They could not be completed anyway.
		if err := m.garage.abortUploads(ctx, b.ID); err != nil {
			return err
		}
		if time.Since(m.overfull[b.ID]) > repeatNotice {
			m.overfull[b.ID] = time.Now()
			m.notice(fmt.Sprintf("Storage: an upload to the bucket %s was stopped, because it did not fit in the size limit", b.name()), false)
		}
	}
	free, err := m.free(ctx)
	if err != nil {
		return err
	}
	paused := m.current().Paused
	switch {
	case free < pauseBelow:
		return m.pause(ctx, buckets)
	case paused && free > resumeAbove:
		return m.resume(ctx)
	}
	return nil
}

// pause takes the right to write from all keys. Apps can still read. It may run again to finish what failed.
func (m *Manager) pause(ctx context.Context, buckets []bucketInfo) error {
	keys, err := m.garage.keys(ctx)
	if err != nil {
		return err
	}
	now := m.current()
	next := settings{Paused: true, Taken: now.Taken}
	var take []grant
	for _, k := range keys {
		for _, b := range k.Buckets {
			if k.Name != cleaner && b.Permissions.Write {
				take = append(take, grant{k.ID, b.ID})
			}
		}
	}
	for _, g := range take {
		if !slices.Contains(next.Taken, g) {
			next.Taken = append(next.Taken, g)
		}
	}
	if !now.Paused || len(take) > 0 {
		if err := m.save(next); err != nil { // first, so that no right is forgotten
			return err
		}
	}
	for _, g := range take {
		if err := m.garage.grant(ctx, false, g.Key, g.Bucket, permissions{Write: true}); err != nil {
			return err
		}
	}
	for _, b := range buckets {
		if b.UnfinishedBytes > 0 {
			if err := m.garage.abortUploads(ctx, b.ID); err != nil {
				return err
			}
		}
	}
	if !now.Paused {
		m.notice("The disk of the VPS is nearly full. Apps can read their files in Storage, but not write until there is more space", false)
	}
	return nil
}

func (m *Manager) resume(ctx context.Context) error {
	var errs error
	for _, g := range m.current().Taken {
		if err := m.garage.grant(ctx, true, g.Key, g.Bucket, permissions{Write: true}); err != nil && !isMissing(err) {
			errs = errors.Join(errs, err)
		}
	}
	if errs != nil {
		return errs
	}
	if err := m.save(settings{}); err != nil {
		return err
	}
	m.notice("There is space on the disk again, so apps can write to Storage", true)
	return nil
}
