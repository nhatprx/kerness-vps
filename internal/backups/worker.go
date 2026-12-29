package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-control/internal/config"
)

// The files of a project belong to its own users, so only root can read and write them. The dashboard is not root.
// It asks systemd to start vps-control-copy.service, which runs Work below for one job and ends.

const (
	unit = "vps-control-copy.service"
	// jobFile is in the data directory. The unit names it too.
	jobFile = "copy.job"
	// The unit makes these two.
	runtimeDir = "/run/vps-control-copy"
	workCache  = "/var/cache/vps-control-copy"
)

// job is what the dashboard asks for.
type job struct {
	ID string `json:"id"`
	// Subject is the tag of the copy.
	Subject string `json:"subject"`
	// Dataset is the ZFS snapshot to copy, or the dataset to fill.
	Dataset string `json:"dataset,omitempty"`
	// Path is the folder to copy, when it is not about a project.
	Path string `json:"path,omitempty"`
	// Description goes into the copy of a project.
	Description json.RawMessage `json:"description,omitempty"`
	// Restore is the ID of the copy to bring back. "" makes a new copy.
	Restore    string     `json:"restore,omitempty"`
	From       string     `json:"from,omitempty"` // path inside that copy
	Repository repository `json:"repository"`
	UploadKBps int        `json:"uploadKBps"`
}

// status is how far a job is. It never contains a secret, because anyone on the VPS can read the file.
type status struct {
	ID       string `json:"id"`
	Done     uint64 `json:"done"` // bytes
	Total    uint64 `json:"total"`
	Finished bool   `json:"finished"`
	Error    string `json:"error"`
}

var (
	datasetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]*/containers/([a-z][a-z0-9-]*)(@snapshot-[A-Za-z0-9._-]+)?$`)
	copyID      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	subjectName = regexp.MustCompile(`^(project|folder):[a-z][a-z0-9-]*$`)
)

// check does not trust the job blindly: this side is root.
func (j job) check() error {
	bad := errors.New("The job is not valid")
	if !subjectName.MatchString(j.Subject) || !strings.HasPrefix(j.Repository.Endpoint, "http") {
		return bad
	}
	if j.Path != "" { // folders are only copied, never written
		if j.Dataset != "" || j.Restore != "" || !filepath.IsAbs(j.Path) || filepath.Clean(j.Path) != j.Path {
			return bad
		}
		return nil
	}
	parts := datasetName.FindStringSubmatch(j.Dataset)
	if parts == nil || strings.Contains(j.Dataset, "..") {
		return bad
	}
	isSnapshot := parts[2] != ""
	if j.Restore != "" && (isSnapshot || !copyID.MatchString(j.Restore) || !isInside(j.From, filepath.Join(runtimeDir, "data"))) {
		return bad
	}
	if j.Restore == "" && !isSnapshot {
		return bad
	}
	return nil
}

func isInside(path, dir string) bool {
	return filepath.Clean(path) == path && strings.HasPrefix(path, dir+"/") && !strings.ContainsAny(path, ":")
}

const (
	diskDir         = "disk"
	descriptionFile = "project.json"
)

// dataPath is where a project is while it is copied. The copies remember it.
func dataPath(project string) string { return filepath.Join(runtimeDir, "data", project) }

// Work is the root side. It runs one job, inside the unit.
func Work(ctx context.Context) error {
	raw, err := os.ReadFile(filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), "job"))
	if err != nil {
		return err
	}
	var j job
	if err := json.Unmarshal(raw, &j); err != nil {
		return errors.New("The job is not valid")
	}
	now := status{ID: j.ID}
	report := func() {
		raw, _ := json.Marshal(now)
		path := filepath.Join(runtimeDir, "status")
		if os.WriteFile(path+".new", raw, 0o644) == nil {
			_ = os.Rename(path+".new", path)
		}
	}
	report()
	err = j.check()
	if err == nil {
		err = j.work(ctx, func(done, total uint64) {
			now.Done, now.Total = done, total
			report()
		})
	}
	now.Finished = true
	if err != nil {
		now.Error = err.Error()
	}
	report()
	return err
}

func (j job) work(ctx context.Context, progress func(done, total uint64)) error {
	r := restic{program: Program, cache: workCache, repository: j.Repository, uploadKBps: j.UploadKBps}
	line := func(raw []byte) {
		var p struct {
			Type     string `json:"message_type"`
			Total    uint64 `json:"total_bytes"`
			Copied   uint64 `json:"bytes_done"`
			Restored uint64 `json:"bytes_restored"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Type == "status" {
			progress(p.Copied+p.Restored, p.Total)
		}
	}
	source := j.Path
	if j.Dataset != "" {
		_, name, _ := strings.Cut(j.Subject, ":")
		source = dataPath(name)
		disk := filepath.Join(source, diskDir)
		if err := os.MkdirAll(disk, 0o700); err != nil {
			return err
		}
		options := "ro,nosuid,nodev,noexec"
		if j.Restore != "" {
			options = "rw,nosuid,nodev,noexec"
		}
		// Only this unit sees the mount, so it is gone with the unit whatever happens.
		if out, err := exec.CommandContext(ctx, "mount", "-t", "zfs", "-o", options, j.Dataset, disk).CombinedOutput(); err != nil {
			return fmt.Errorf("Could not open the disk of the project: %s", strings.TrimSpace(string(out)))
		}
		defer func() { _ = exec.Command("umount", disk).Run() }()
		if j.Restore != "" {
			return r.run(ctx, true, line, "restore", j.Restore+":"+j.From, "--target", disk, "--sparse")
		}
		if err := os.WriteFile(filepath.Join(source, descriptionFile), j.Description, 0o600); err != nil {
			return err
		}
	}
	return r.run(ctx, false, line, "backup", source, "--host", host, "--tag", j.Subject, "--group-by", "host,tags",
		// Incus writes this file itself. One file at a time leaves the disk to the projects.
		"--exclude", filepath.Join(source, diskDir, "backup.yaml"), "--read-concurrency", "1")
}

// worker is the dashboard's side.
type worker interface {
	run(ctx context.Context, j job, progress func(done, total uint64)) error
	// stop ends what an earlier dashboard process may have left running.
	stop()
}

type unitWorker struct {
	dir string
	mu  sync.Mutex
}

func (w *unitWorker) systemctl(ctx context.Context, verb string) error {
	out, err := exec.CommandContext(ctx, "sudo", "-n", "/usr/bin/systemctl", verb, unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("Could not %s %s: %s", verb, unit, strings.TrimSpace(string(out)))
	}
	return nil
}

func (w *unitWorker) stop() { _ = w.systemctl(context.Background(), "stop") }

func (w *unitWorker) run(ctx context.Context, j job, progress func(done, total uint64)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	path := filepath.Join(w.dir, jobFile)
	if err := config.WriteJSON(path, j); err != nil {
		return err
	}
	defer os.Remove(path)
	ended := make(chan error, 1)
	go func() { ended <- w.systemctl(context.Background(), "start") }() // returns when the job is done
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	cancelled := ctx.Done()
	for {
		select {
		case <-cancelled:
			cancelled = nil
			go w.stop()
		case <-tick.C:
			if s, ok := readStatus(j.ID); ok {
				progress(s.Done, s.Total)
			}
		case err := <-ended:
			s, ok := readStatus(j.ID)
			switch {
			case ctx.Err() != nil:
				return context.Cause(ctx)
			case ok && s.Error != "":
				return errors.New(s.Error)
			case ok && s.Finished:
				return nil
			case err != nil:
				return err
			}
			return errors.New("The backup program ended before it was done. See the log of " + unit + " on the Services page")
		}
	}
}

func readStatus(id string) (s status, ok bool) {
	raw, err := os.ReadFile(filepath.Join(runtimeDir, "status"))
	return s, err == nil && json.Unmarshal(raw, &s) == nil && s.ID == id
}

func newID() string { return strconv.FormatInt(time.Now().UnixNano(), 36) }
