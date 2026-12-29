package backups

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	// PoolDir is where Agent Pool keeps its accounts, keys and settings. deploy/install.sh makes it. Only the user of
	// Agent Pool can look into it, not the dashboard.
	PoolDir = "/var/lib/vps-control-pool"
	// poolSwitch is in the data directory while Agent Pool is turned on. Its unit names it too.
	poolSwitch = "pool.on"
	// poolUnfinished is there while the first files come to an empty PoolDir. After a power cut it says that what is
	// there now is nothing.
	poolUnfinished = "pool.unfinished"
	// poolConfig has the accounts. It is in PoolDir.
	poolConfig = "data/agent-pool.json"
	// poolIncoming is where the files of a copy wait in PoolDir until all of them are there.
	poolIncoming = "incoming"
)

// downloads is where the files come first. The unit has its own one, on the disk. Whatever ends the job, systemd deletes
// what is there: when the unit ends, or after a power cut at the next start of the VPS.
var downloads = "/var/tmp"

const errAccounts = "Agent Pool has accounts, and restoring would replace them. Choose Delete everything on the Agent Pool page first"

// AgentPool is what it takes to back up Agent Pool.
type AgentPool struct {
	Dir string // of the dashboard's data
	// Accounts is how many there are. It is only asked while Agent Pool is on, and may say 0 when it does not know.
	Accounts func(ctx context.Context) int
	// Hold keeps the owner from turning it on or off, and from deleting everything, until release.
	Hold func() (release func())
	// TurnOn and TurnOff are only used in between. TurnOff returns when the service has ended.
	TurnOn, TurnOff func(ctx context.Context) error
}

func (p AgentPool) Folder() Folder {
	return Folder{Name: "pool", Label: "Agent Pool", Path: PoolDir, InUse: func() bool { return p.isInUse(PoolDir) },
		Restore: func(ctx context.Context, _ uint64, _ json.RawMessage, fill func(ctx context.Context) error) error {
			return p.restore(ctx, PoolDir, fill)
		}}
}

func (p AgentPool) isOn() bool { return exists(filepath.Join(p.Dir, poolSwitch)) }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isInUse is true from the first time that Agent Pool was turned on until everything of it is deleted.
func (p AgentPool) isInUse(dir string) bool {
	unfinished := filepath.Join(p.Dir, poolUnfinished)
	if p.isOn() { // so the owner has started afresh instead of restoring again
		_ = os.Remove(unfinished)
	}
	return hasFolders(dir) && !exists(unfinished)
}

// restore refuses while there are accounts, so nothing that exists is lost. The worker checks that too, because only root
// can when Agent Pool is off. It comes back as it was, on or off: on a new VPS the owner turns it on, as the old one may
// still run, and an account that two of them use loses its sign-in.
func (p AgentPool) restore(ctx context.Context, dir string, fill func(ctx context.Context) error) error {
	if !exists(dir) {
		return refuse("This version of VPS Control has no Agent Pool, so its files have no place to go")
	}
	defer p.Hold()()
	isOn := p.isOn()
	if isOn && p.Accounts(ctx) > 0 {
		return refuse(errAccounts)
	}
	isNew := !p.isInUse(dir)
	if isOn {
		if err := p.TurnOff(ctx); err != nil {
			return err
		}
	}
	unfinished := filepath.Join(p.Dir, poolUnfinished)
	var err error
	if isNew {
		err = os.WriteFile(unfinished, nil, 0o600)
	}
	if err == nil {
		err = fill(ctx)
	}
	// The mark also goes when nothing came. Otherwise accounts that the owner then adds could count as such a rest.
	if err == nil || !hasFolders(dir) {
		if left := os.Remove(unfinished); !errors.Is(left, fs.ErrNotExist) {
			err = errors.Join(err, left)
		}
	}
	if isOn { // also when the rest failed, because then nothing has changed
		err = errors.Join(err, p.TurnOn(context.WithoutCancel(ctx)))
	}
	return err
}

// workOnPool is the root side. Agent Pool goes on working during a copy: it never changes a file that counts, but puts a
// new one in its place. Its history of use is a database, for which that is not true, and is not worth stopping it.
func (j job) workOnPool(ctx context.Context, r restic, line func([]byte)) error {
	if err := confine(j.Path, r.cache, downloads); err != nil {
		return err
	}
	incoming := filepath.Join(j.Path, poolIncoming)
	if err := os.RemoveAll(incoming); err != nil { // from a power cut
		return err
	}
	if j.Restore == "" {
		args := []string{"--exclude", incoming}
		for _, name := range []string{"*.usage.db*", "*.tmp", "*.tmp-*", "*.lock", "*.lock.steal", "*.refresh"} { // the last three come and go while it works
			args = append(args, "--exclude", name)
		}
		return r.backup(ctx, line, j.Subject, j.Path, args...)
	}
	if err := refuseAccounts(j.Path); err != nil {
		return err
	}
	// Not into PoolDir, because restic writes as root. If the job was killed, the user of Agent Pool could not delete that,
	// and "Delete everything" has only the rights of this user.
	download, err := os.MkdirTemp(downloads, "pool-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(download)
	if err := r.run(ctx, true, line, "restore", j.Restore+":"+j.From, "--target", download); err != nil {
		return err
	}
	defer os.RemoveAll(incoming)
	if err := bringIn(ctx, download, j.Path, poolIncoming); err != nil {
		return err
	}
	// Until here nothing was replaced. The download may have taken a while, so look again.
	if err := refuseAccounts(j.Path); err != nil {
		return err
	}
	return replaceBy(incoming, j.Path)
}

// refuseAccounts also refuses when it cannot tell.
func refuseAccounts(dir string) error {
	path := filepath.Join(dir, filepath.FromSlash(poolConfig))
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var config struct {
		Accounts []json.RawMessage `json:"accounts"`
	}
	if err == nil && info.Mode().IsRegular() {
		raw, _ := os.ReadFile(path)
		if json.Unmarshal(raw, &config) == nil && config.Accounts != nil && len(config.Accounts) == 0 {
			return nil
		}
	}
	return refuse(errAccounts)
}

// replaceBy puts what is in incoming, a folder in dir, in the place of everything else there. What has the name of
// incoming itself stays out: it has no place, and would end this halfway.
func replaceBy(incoming, dir string) error {
	old, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	files, err := os.ReadDir(incoming)
	if err != nil {
		return err
	}
	for _, e := range old {
		if e.Name() != filepath.Base(incoming) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for _, e := range files {
		if e.Name() == filepath.Base(incoming) {
			continue
		}
		if err := os.Rename(filepath.Join(incoming, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
