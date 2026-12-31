package sites

import (
	"context"
	"io/fs"
	"path/filepath"
	"time"

	"vps-control/internal/disk"
	"vps-control/internal/siteserver"
)

// Sites can belong to people who share the VPS. How much each may use is a matter of package server, which tells it here.

const (
	noLimit = -1
	gib     = 1 << 30
	// leastFree must be left on the disk before a build. One result with its smaller versions needs less than that.
	leastFree = gib
	block     = 4096 // the least that a file takes
)

// Share tells whose a site is, and how many bytes all its files may take, or a negative number for no limit. It has to come
// before Run.
func (m *Manager) Share(ownerOf func(site string) string, room func(ctx context.Context, site string) (int64, error)) {
	m.ownerOf, m.room = ownerOf, room
}

// isBefore decides what is built first: that of the person whose last build is the longest ago, so that nobody can keep
// the others waiting with many sites. It needs the lock.
func (m *Manager) isBefore(site string, d Deployment, otherSite string, other Deployment) bool {
	last, otherLast := m.built[m.ownerOf(site)], m.built[m.ownerOf(otherSite)]
	if !last.Equal(otherLast) {
		return last.Before(otherLast)
	}
	return d.CreatedAt < other.CreatedAt
}

func (m *Manager) hasBuilt(site string) { m.built[m.ownerOf(site)] = time.Now() }

func onDisk(size int64) int64 { return max(1, (size+block-1)/block) * block }

// used is what the files of all deployments that are kept take, in bytes.
func (s site) used() (sum int64) {
	for _, d := range s.Deployments {
		if d.Kept {
			sum += d.Size
		}
	}
	return sum
}

// diskGB is what a site counts for. It has a whole GB from the start, so that there is room for its first deployment.
func (s site) diskGB() int { return int(max(1, (s.used()+gib-1)/gib)) }

func isFull(dir string) bool {
	space, err := disk.Of(dir)
	return err == nil && space.Available < leastFree
}

// measure is for deployments from before their sizes were kept.
func (m *Manager) measure(s site) error {
	sizes := map[int]int64{}
	for _, d := range s.Deployments {
		if !d.Kept || d.Size > 0 {
			continue
		}
		var sum int64
		for _, folder := range []string{siteserver.FilesFolder, siteserver.GzipFolder} {
			err := filepath.WalkDir(filepath.Join(m.files(s.Name, d.Number), folder), func(_ string, e fs.DirEntry, err error) error {
				if err != nil || !e.Type().IsRegular() {
					return err
				}
				info, err := e.Info()
				if err == nil {
					sum += onDisk(info.Size())
				}
				return err
			})
			if err != nil {
				return err
			}
		}
		sizes[d.Number] = sum
	}
	if len(sizes) == 0 {
		return nil
	}
	return m.change(s.Name, func(s *site) error {
		for number, size := range sizes {
			if d := s.deployment(number); d != nil {
				d.Size = size
			}
		}
		return nil
	})
}
