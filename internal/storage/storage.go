// Package storage gives apps a place for files that they reach in the S3 language. Garage does the work, and this
// package decides who may use it and how much it may hold.
package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"vps-control/internal/project"
)

const (
	// Region is what garage.toml in deploy/install.sh says. With a region of Amazon, such as us-east-1, some
	// libraries sign links in the old way, which Garage refuses.
	Region = "garage"

	gib = 1 << 30
	// The rest of the VPS lives on the same disk, so this much of it is never promised to buckets.
	reserve = 5 * gib
	// cleaner names the key that empties a bucket. It is never shown.
	cleaner      = "vps-control"
	cleanWithin  = 24 * time.Hour
	maxOrigins   = 20
	maxKeyName   = 40
	maxS3Buckets = 1000 // as many as Garage lists at once
)

type Store interface {
	Storage(value any) error
	SetStorage(value any) error
}

type Projects interface {
	// DiskFree is how much more the projects can still write, in bytes.
	DiskFree(ctx context.Context) (uint64, error)
}

type Right string

const (
	Read  Right = "read"
	Write Right = "write" // and read
)

type Bucket struct {
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	Bytes     int64  `json:"bytes"` // with unfinished uploads
	Objects   int64  `json:"objects"`
	LimitGB   int    `json:"limitGB"`
	// Origins are the websites whose pages may use the bucket directly from a browser.
	Origins []string `json:"origins"`
}

type Key struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	CreatedAt int64            `json:"createdAt"`
	Rights    map[string]Right `json:"rights"` // by the name of the bucket
}

// State is what the owner sees. It never contains a secret.
type State struct {
	Buckets []Bucket `json:"buckets"`
	Keys    []Key    `json:"keys"`
	// RoomGB is how much can still be promised to buckets.
	RoomGB int `json:"roomGB"`
	// Paused is true while no app can write, because the disk is nearly full.
	Paused bool   `json:"paused"`
	Region string `json:"region"`
}

// settings are saved. The rest is known to Garage.
type settings struct {
	Paused bool    `json:"paused"`
	Taken  []grant `json:"taken"` // the rights to write that come back after the pause
	// Restoring is true from before the files of a copy arrive until all of them are here.
	Restoring bool `json:"restoring"`
}

type grant struct{ Key, Bucket string }

type Manager struct {
	garage   Garage
	files    *http.Client
	store    Store
	projects Projects
	notice   func(message string, ok bool)
	diskFree func() (int64, error)

	busy sync.Mutex // one change at a time

	mu       sync.Mutex
	settings settings
	// unusedSince is when the last bucket or key went, while Garage still runs to remove their files. Otherwise it is zero.
	unusedSince time.Time

	failures int
	overfull map[string]time.Time // when it was last said that uploads to a bucket were stopped
}

func New(store Store, projects Projects, garage Garage, notice func(message string, ok bool)) (*Manager, error) {
	m := &Manager{garage: garage, files: over(project.StorageSocket), store: store, projects: projects, notice: notice, diskFree: diskFree, overfull: map[string]time.Time{}}
	return m, store.Storage(&m.settings)
}

func diskFree() (int64, error) {
	var disk syscall.Statfs_t
	err := syscall.Statfs(Dir, &disk)
	return int64(disk.Bavail) * int64(disk.Bsize), err
}

func refuse(format string, args ...any) error {
	return project.InputError(fmt.Sprintf(format, args...))
}

func (m *Manager) current() settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.settings
	now.Taken = slices.Clone(now.Taken)
	return now
}

func (m *Manager) save(s settings) error {
	if err := m.store.SetStorage(s); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings = s
	return nil
}

// free is what is left of the disk when the projects have written all that they can. It may be less than nothing.
func (m *Manager) free(ctx context.Context) (int64, error) {
	left, err := m.diskFree()
	if err != nil {
		return 0, errors.New("Storage is not installed on the VPS yet. Run deploy/deploy.sh again")
	}
	projects, err := m.projects.DiskFree(ctx)
	return left - int64(projects), err
}

// room is how many bytes can still be promised to buckets, next to what they were promised before.
func room(free int64, buckets []bucketInfo) int64 {
	left := free - reserve
	for _, b := range buckets {
		if b.Quotas.MaxSize != nil {
			left -= max(0, *b.Quotas.MaxSize-b.stored())
		}
	}
	return max(0, left)
}

func (m *Manager) State(ctx context.Context) (State, error) {
	state := State{Buckets: []Bucket{}, Keys: []Key{}, Region: Region}
	free, err := m.free(ctx)
	if err != nil {
		return state, err
	}
	var buckets []bucketInfo
	if m.garage.isOn() {
		var keys []keyInfo
		if buckets, err = m.garage.buckets(ctx); err != nil {
			return state, err
		}
		if keys, err = m.garage.keys(ctx); err != nil {
			return state, err
		}
		saved := m.current()
		state.Paused = saved.Paused
		for _, b := range buckets {
			state.Buckets = append(state.Buckets, describe(b))
		}
		for _, k := range keys {
			if k.Name != cleaner {
				state.Keys = append(state.Keys, describeKey(k, saved.Taken))
			}
		}
	}
	state.RoomGB = int(room(free, buckets) / gib)
	slices.SortFunc(state.Buckets, func(a, b Bucket) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(state.Keys, func(a, b Key) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return state, nil
}

func describe(b bucketInfo) Bucket {
	out := Bucket{Name: b.name(), CreatedAt: b.Created.UnixMilli(), Bytes: b.stored(), Objects: b.Objects, Origins: []string{}}
	if b.Quotas.MaxSize != nil {
		out.LimitGB = int(*b.Quotas.MaxSize / gib)
	}
	for _, rule := range b.CORS {
		out.Origins = append(out.Origins, rule.Origins...)
	}
	return out
}

func describeKey(k keyInfo, taken []grant) Key {
	out := Key{ID: k.ID, Name: k.Name, Rights: map[string]Right{}}
	if k.Created != nil {
		out.CreatedAt = k.Created.UnixMilli()
	}
	for _, b := range k.Buckets {
		if len(b.GlobalAliases) == 0 {
			continue
		}
		if b.Permissions.Write || slices.Contains(taken, grant{k.ID, b.ID}) {
			out.Rights[b.GlobalAliases[0]] = Write
		} else if b.Permissions.Read {
			out.Rights[b.GlobalAliases[0]] = Read
		}
	}
	return out
}

var (
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	origin     = regexp.MustCompile(`^https?://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	keyID      = regexp.MustCompile(`^GK[0-9a-f]{24}$`)
)

func checkOrigins(origins []string) error {
	if len(origins) > maxOrigins {
		return refuse("At most %d websites are possible", maxOrigins)
	}
	for _, one := range origins {
		if !origin.MatchString(one) {
			return refuse("Enter each website like https://shop.example.com, without a path")
		}
	}
	return nil
}

// checkLimit is for a bucket that holds `stored` bytes. Without a limit so far, before is 0.
func (m *Manager) checkLimit(ctx context.Context, limitGB, before int, stored int64, others []bucketInfo) error {
	if limitGB < 1 {
		return refuse("The size limit must be at least 1 GB")
	}
	if int64(limitGB) < (stored+gib-1)/gib {
		return refuse("The bucket already holds %.1f GB, so its limit cannot be %d GB", float64(stored)/gib, limitGB)
	}
	if limitGB <= before { // a smaller one is fine even when the disk is full
		return nil
	}
	free, err := m.free(ctx)
	if err != nil {
		return err
	}
	// What the bucket holds is already gone from the disk, so that needs no room again.
	most := max(before, int((room(free, others)+stored)/gib))
	if most < 1 {
		return refuse("The disk has no room for another bucket. What is left is kept free for your projects and the VPS")
	}
	if limitGB > most {
		return refuse("There is only room for a limit of %d GB. The rest of the disk is kept free for your projects and the VPS", most)
	}
	return nil
}

func (m *Manager) configure(ctx context.Context, id string, limitGB int, origins []string) error {
	size := int64(limitGB) * gib
	stale := lifecycleRule{ID: "unfinished-uploads", Status: "Enabled"}
	stale.Abort.Days = 1
	cors := []corsRule{}
	if len(origins) > 0 {
		cors = append(cors, corsRule{Origins: origins, Methods: []string{"GET", "HEAD", "PUT", "POST"}, Headers: []string{"*"}, Expose: []string{"ETag"}})
	}
	return m.garage.call(ctx, http.MethodPost, "UpdateBucket?id="+url.QueryEscape(id), map[string]any{
		"quotas": quotas{MaxSize: &size}, "corsRules": cors, "lifecycleRules": []lifecycleRule{stale},
	}, nil)
}

// CreateBucket also starts Garage if this is the first one.
func (m *Manager) CreateBucket(ctx context.Context, name string, limitGB int, origins []string) (err error) {
	m.busy.Lock()
	defer m.busy.Unlock()
	if !bucketName.MatchString(name) {
		return refuse("A bucket name has 3 to 63 lowercase letters, digits and hyphens, and starts and ends with a letter or digit")
	}
	if m.current().Restoring {
		return refuse("Restoring Storage was interrupted, so its files are not complete. Restore it again on the Backups page")
	}
	var buckets []bucketInfo
	wasOn := m.garage.isOn()
	if wasOn {
		if buckets, err = m.garage.buckets(ctx); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(buckets, func(b bucketInfo) bool { return b.name() == name }) {
		return refuse("A bucket with this name already exists")
	}
	if len(buckets) >= maxS3Buckets {
		return refuse("There cannot be more than %d buckets", maxS3Buckets)
	}
	if err := errors.Join(checkOrigins(origins), m.checkLimit(ctx, limitGB, 0, 0, buckets)); err != nil {
		return err
	}
	if err := m.garage.start(ctx); err != nil {
		return err
	}
	var made bucketInfo
	if err = m.garage.call(ctx, http.MethodPost, "CreateBucket", map[string]string{"globalAlias": name}, &made); err == nil {
		if err = m.configure(ctx, made.ID, limitGB, origins); err != nil { // without a limit it must not stay
			err = errors.Join(err, m.garage.call(ctx, http.MethodPost, "DeleteBucket?id="+url.QueryEscape(made.ID), nil, nil))
		}
	}
	if err != nil && !wasOn { // it holds no files of a deleted bucket
		return errors.Join(err, m.stopIfUnused(ctx, 0))
	}
	if err == nil {
		m.setUnused(false)
	}
	return err
}

// find returns a bucket, and all the others.
func (m *Manager) find(ctx context.Context, name string) (found bucketInfo, others []bucketInfo, err error) {
	missing := refuse("This bucket does not exist")
	if !m.garage.isOn() {
		return found, nil, missing
	}
	all, err := m.garage.buckets(ctx)
	if err != nil {
		return found, nil, err
	}
	at := slices.IndexFunc(all, func(b bucketInfo) bool { return b.name() == name })
	if name == "" || at < 0 {
		return found, nil, missing
	}
	return all[at], slices.Delete(slices.Clone(all), at, at+1), nil
}

func (m *Manager) ConfigureBucket(ctx context.Context, name string, limitGB int, origins []string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	b, others, err := m.find(ctx, name)
	if err != nil {
		return err
	}
	if err := errors.Join(checkOrigins(origins), m.checkLimit(ctx, limitGB, describe(b).LimitGB, b.stored(), others)); err != nil {
		return err
	}
	return m.configure(ctx, b.ID, limitGB, origins)
}

// DeleteBucket refuses a bucket with files unless they may be deleted too.
func (m *Manager) DeleteBucket(ctx context.Context, name string, withFiles bool) error {
	b, err := m.closeBucket(ctx, name, withFiles)
	if err != nil {
		return err
	}
	// This can take long, so other changes do not wait for it.
	if b.Objects > 0 || b.UnfinishedBytes > 0 {
		if err := m.empty(ctx, b); err != nil {
			return fmt.Errorf("The bucket is not empty yet, and no app can use it any more. Delete it again to go on: %w", err)
		}
	}
	m.busy.Lock()
	defer m.busy.Unlock()
	if err := m.garage.call(ctx, http.MethodPost, "DeleteBucket?id="+url.QueryEscape(b.ID), nil, nil); err != nil {
		return err
	}
	return m.stopIfUnused(ctx, idleFor)
}

// closeBucket takes away the rights of all keys, so that no app fills the bucket again while it is emptied.
func (m *Manager) closeBucket(ctx context.Context, name string, withFiles bool) (bucketInfo, error) {
	m.busy.Lock()
	defer m.busy.Unlock()
	b, _, err := m.find(ctx, name)
	if err != nil {
		return b, err
	}
	if b.Objects > 0 && !withFiles {
		return b, refuse("This bucket still has %d files", b.Objects)
	}
	saved := m.current()
	saved.Taken = slices.DeleteFunc(saved.Taken, func(g grant) bool { return g.Bucket == b.ID })
	if err := m.save(saved); err != nil {
		return b, err
	}
	for _, k := range b.Keys {
		if err := m.garage.grant(ctx, false, k.ID, b.ID, permissions{true, true, true}); err != nil {
			return b, err
		}
	}
	return b, nil
}

func (m *Manager) empty(ctx context.Context, b bucketInfo) error {
	if err := m.garage.abortUploads(ctx, b.ID); err != nil {
		return err
	}
	var key keyInfo
	// It expires in case the VPS loses power before it is deleted.
	err := m.garage.call(ctx, http.MethodPost, "CreateKey", map[string]any{"name": cleaner, "expiration": time.Now().Add(cleanWithin).UTC()}, &key)
	if err != nil {
		return err
	}
	defer func() { _ = m.garage.deleteKey(ctx, key.ID) }()
	if err := m.garage.grant(ctx, true, key.ID, b.ID, permissions{Read: true, Write: true}); err != nil {
		return err
	}
	return s3{m.files, key.ID, key.Secret}.empty(ctx, b.name())
}

// stopIfUnused turns Garage off when there has been neither a bucket nor a key for some time.
func (m *Manager) stopIfUnused(ctx context.Context, after time.Duration) error {
	buckets, err := m.garage.buckets(ctx)
	if err != nil {
		return err
	}
	keys, err := m.garage.keys(ctx)
	if err != nil {
		return err
	}
	isUnused := len(buckets) == 0 && !slices.ContainsFunc(keys, func(k keyInfo) bool { return k.Name != cleaner })
	since := m.setUnused(isUnused)
	if !isUnused {
		return nil
	}
	if m.current().Paused { // there is nothing left to pause
		if err := m.save(settings{}); err != nil {
			return err
		}
	}
	if time.Since(since) < after {
		return nil
	}
	if err := m.garage.stop(ctx); err != nil {
		return err
	}
	m.setUnused(false)
	return nil
}

// setUnused returns since when nothing uses Storage.
func (m *Manager) setUnused(isUnused bool) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !isUnused {
		m.unusedSince = time.Time{}
	} else if m.unusedSince.IsZero() {
		m.unusedSince = time.Now()
	}
	return m.unusedSince
}

// CreateKey makes a key for an app. Its secret is only shown this once.
func (m *Manager) CreateKey(ctx context.Context, name string, rights map[string]Right) (id, secret string, err error) {
	m.busy.Lock()
	defer m.busy.Unlock()
	name = strings.TrimSpace(name)
	if name == "" || name == cleaner || len(name) > maxKeyName || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", "", refuse("Enter a name of at most %d characters", maxKeyName)
	}
	wanted, err := m.resolve(ctx, rights)
	if err != nil {
		return "", "", err
	}
	if len(wanted) == 0 {
		return "", "", refuse("Choose at least one bucket for the key")
	}
	var key keyInfo
	if err := m.garage.call(ctx, http.MethodPost, "CreateKey", map[string]any{"name": name, "neverExpires": true}, &key); err != nil {
		return "", "", err
	}
	for bucket, right := range wanted {
		if err := m.garage.grant(ctx, true, key.ID, bucket, permissions{Read: true, Write: right == Write}); err != nil {
			return "", "", errors.Join(err, m.garage.deleteKey(ctx, key.ID))
		}
	}
	return key.ID, key.Secret, nil
}

// resolve checks the rights that somebody asks for, and returns them by the ID of the bucket.
func (m *Manager) resolve(ctx context.Context, rights map[string]Right) (map[string]Right, error) {
	if m.current().Paused {
		return nil, refuse("The disk is nearly full, so rights cannot be changed now. Free some space first")
	}
	wanted := map[string]Right{}
	for name, right := range rights {
		if right != Read && right != Write {
			return nil, refuse("This right is not valid")
		}
		b, _, err := m.find(ctx, name)
		if err != nil {
			return nil, err
		}
		wanted[b.ID] = right
	}
	return wanted, nil
}

func (m *Manager) findKey(ctx context.Context, id string) (keyInfo, error) {
	missing := refuse("This key does not exist")
	if !keyID.MatchString(id) || !m.garage.isOn() {
		return keyInfo{}, missing
	}
	keys, err := m.garage.keys(ctx)
	if err != nil {
		return keyInfo{}, err
	}
	at := slices.IndexFunc(keys, func(k keyInfo) bool { return k.ID == id && k.Name != cleaner })
	if at < 0 {
		return keyInfo{}, missing
	}
	return keys[at], nil
}

// SetRights replaces all rights of a key.
func (m *Manager) SetRights(ctx context.Context, id string, rights map[string]Right) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	key, err := m.findKey(ctx, id)
	if err != nil {
		return err
	}
	wanted, err := m.resolve(ctx, rights)
	if err != nil {
		return err
	}
	for _, b := range key.Buckets { // first what it may no longer do
		right, stays := wanted[b.ID]
		if err := m.garage.grant(ctx, false, id, b.ID, permissions{Read: !stays, Write: right != Write, Owner: true}); err != nil {
			return err
		}
	}
	for bucket, right := range wanted {
		if err := m.garage.grant(ctx, true, id, bucket, permissions{Read: true, Write: right == Write}); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) DeleteKey(ctx context.Context, id string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	if _, err := m.findKey(ctx, id); err != nil {
		return err
	}
	if err := m.garage.deleteKey(ctx, id); err != nil {
		return err
	}
	return m.stopIfUnused(ctx, idleFor)
}
