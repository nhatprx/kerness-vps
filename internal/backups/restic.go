package backups

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vps-control/internal/system"
)

// Program comes from deploy/install.sh. Restic encrypts everything before it leaves the VPS.
const Program = "/usr/local/lib/vps-control/restic"

// repository is a folder in an S3-compatible bucket, and what it takes to use it.
type repository struct {
	Endpoint  string `json:"endpoint"` // with https://
	Region    string `json:"region"`   // "" when the service does not need it
	Bucket    string `json:"bucket"`
	Folder    string `json:"folder"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
	Password  string `json:"password"` // encrypts the copies
}

type restic struct {
	program string
	cache   string // directory
	repository
	// uploadKBps limits the upload, unless it is 0.
	uploadKBps int
	// tries is after how many failed requests to give up, or 0 to do as restic does and go on for a quarter of an hour.
	tries int
}

var (
	errNoCopies      = errors.New("There are no backups at this place yet")
	errWrongPassword = errors.New("The backups at this place have another encryption password")
	errIncomplete    = errors.New("Some files could not be read, so this copy is not complete")
)

// run gives low priority to work that nobody waits for. line gets the output, line by line.
func (r restic) run(ctx context.Context, isUrgent bool, line func([]byte), args ...string) error {
	all := []string{r.program, "--json", "--option", "s3.connections=4"}
	if r.uploadKBps > 0 {
		all = append(all, "--limit-upload", strconv.Itoa(r.uploadKBps))
	}
	all = append(all, args...)
	if !isUrgent {
		all = append([]string{"nice", "-n", "19"}, all...)
	}
	if _, err := os.Stat(r.program); err != nil {
		return errors.New("Restic is not installed on the VPS. Run deploy/deploy.sh again")
	}
	all = system.Ordinary(all)
	ctx, giveUp := context.WithCancelCause(ctx)
	defer giveUp(nil)
	cmd := exec.CommandContext(ctx, all[0], all[1:]...)
	// Secrets go through the environment, which only this user and root can read.
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "RESTIC_CACHE_DIR=" + r.cache, "RESTIC_PROGRESS_FPS=0.5",
		"RESTIC_REPOSITORY=s3:" + r.Endpoint + "/" + r.Bucket + "/" + r.Folder, "RESTIC_PASSWORD=" + r.Password,
		"AWS_ACCESS_KEY_ID=" + r.AccessKey, "AWS_SECRET_ACCESS_KEY=" + r.SecretKey,
	}
	if r.Region != "" {
		cmd.Env = append(cmd.Env, "AWS_DEFAULT_REGION="+r.Region)
	}
	// Restic then takes its lock away before it ends.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 20 * time.Second
	var stderr complaints
	stderr.each = func(count int, reason string) {
		if count == r.tries {
			giveUp(requestError(reason))
		}
	}
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewReader(stdout)
	for {
		text, err := lines.ReadBytes('\n')
		if len(text) > 0 && line != nil {
			line(text)
		}
		if err != nil {
			break
		}
	}
	err = cmd.Wait()
	if ctx.Err() == context.DeadlineExceeded {
		return errors.New(strings.TrimSpace("The place for the backups did not answer in time. " + stderr.reason))
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	switch exit.ExitCode() {
	case 3:
		return errIncomplete
	case 10:
		return errNoCopies
	case 12:
		return errWrongPassword
	}
	return errors.New("Backup program: " + cmp.Or(lastMessage(stderr.all.String()), stderr.reason, err.Error()))
}

// requestError is why restic was told to give up.
type requestError string

func (e requestError) Error() string { return "The place for the backups does not work: " + string(e) }

// isProtected says whether the place refused to delete something because of a rule that the owner made there.
func isProtected(err error) bool {
	var refused requestError
	return errors.As(err, &refused) && strings.Contains(strings.ToLower(string(refused)), "lock")
}

// complaints collects what restic writes to stderr. Restic says there why a request failed before it tries again, and
// forgets the reason when it gives up.
type complaints struct {
	all    bytes.Buffer
	seen   int // bytes
	count  int
	reason string // of the last failed request
	each   func(count int, reason string)
}

var failedRequest = regexp.MustCompile(`returned error, retrying after [^:]+: (?:\w+: )?(.*)`)

func (c *complaints) Write(p []byte) (int, error) {
	c.all.Write(p)
	for {
		line, _, isWhole := bytes.Cut(c.all.Bytes()[c.seen:], []byte("\n"))
		if !isWhole {
			return len(p), nil
		}
		c.seen += len(line) + 1
		if match := failedRequest.FindSubmatch(line); match != nil {
			c.count++
			c.reason = string(match[1][:min(len(match[1]), 300)])
			c.each(c.count, c.reason)
		}
	}
}

// lastMessage finds what went wrong in the output of restic, which is JSON for the most part.
func lastMessage(output string) string {
	last := ""
	for text := range strings.Lines(output) {
		var message struct {
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		text = strings.TrimSpace(text)
		if json.Unmarshal([]byte(text), &message) == nil {
			text = message.Message + message.Error.Message
		}
		text, _, _ = strings.Cut(text, "\n")
		if text != "" && !failedRequest.MatchString(text) {
			last = text
		}
	}
	return strings.TrimPrefix(last[:min(len(last), 500)], "Fatal: ")
}

// unlock takes away the locks of programs that are gone, for example after a power cut. Only deleting needs that.
func (r restic) unlock(ctx context.Context, isUrgent bool) error {
	return r.run(ctx, isUrgent, nil, "unlock")
}

// output is run for a command that answers with one JSON document.
func (r restic) output(ctx context.Context, isUrgent bool, into any, args ...string) error {
	var all bytes.Buffer
	if err := r.run(ctx, isUrgent, func(line []byte) { all.Write(line) }, args...); err != nil {
		return err
	}
	if err := json.Unmarshal(all.Bytes(), into); err != nil {
		return fmt.Errorf("Could not read the answer of the backup program: %w", err)
	}
	return nil
}

const (
	// host is the same on every VPS, so that a new one goes on with the copies of the old one.
	host = "vps-control"
	// Tags say what a copy is of.
	projectTag = "project:"
	folderTag  = "folder:"
)

// Copy is the state of a project or folder at one moment, at the place outside the VPS.
type Copy struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	Size      uint64 `json:"size"` // of the files, before compression

	subject string // the tag
	path    string
}

// used asks ZFS how much of the disk the files of a snapshot take.
func used(ctx context.Context, snapshot string) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "zfs", "get", "-Hp", "-o", "value", "referenced", snapshot).Output()
	if err != nil {
		return 0, fmt.Errorf("Could not read the size of the instance: %w", err)
	}
	return strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
}

// size is how much everything at the place takes, in bytes.
func (r restic) size(ctx context.Context) (uint64, error) {
	var stats struct {
		Size uint64 `json:"total_size"`
	}
	err := r.output(ctx, false, &stats, "stats", "--mode", "raw-data")
	return stats.Size, err
}

func (r restic) copies(ctx context.Context, isUrgent bool) ([]Copy, error) {
	var found []struct {
		ID      string    `json:"id"`
		Time    time.Time `json:"time"`
		Tags    []string  `json:"tags"`
		Paths   []string  `json:"paths"`
		Summary struct {
			Size uint64 `json:"total_bytes_processed"`
		} `json:"summary"`
	}
	if err := r.output(ctx, isUrgent, &found, "snapshots", "--host", host); err != nil {
		return nil, err
	}
	copies := []Copy{}
	for _, f := range found {
		if len(f.Tags) == 1 && len(f.Paths) == 1 {
			copies = append(copies, Copy{ID: f.ID, CreatedAt: f.Time.UnixMilli(), Size: f.Summary.Size, subject: f.Tags[0], path: f.Paths[0]})
		}
	}
	slices.SortFunc(copies, func(a, b Copy) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	return copies, nil
}
