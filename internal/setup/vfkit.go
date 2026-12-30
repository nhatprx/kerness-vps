package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// program is a file of others, at one place and with one content.
type program struct {
	url, sum string
	size     int64
}

// vfkit runs a VPS on macOS, on both kinds of processors. This is the last version for macOS 14. Its makers publish no
// checksum. This one is of the file with a signature of Red Hat, Inc. (HYSCB8KRL2) that leads to the root certificate of Apple.
var vfkit = program{
	url:  "https://github.com/crc-org/vfkit/releases/download/v0.6.1/vfkit",
	sum:  "751fb934d8234c0fa0e6558d86010eb36f156a92547f791c5573767af38a2936",
	size: 37655488,
}

// IsVfkit is false for half a file, a changed one, and another version.
func IsVfkit(path string) bool { return vfkit.isAt(path) }

// DownloadVfkit gives the file its name when it is complete and checked, because root runs it. So the folder has to be one
// where only root can write.
func DownloadVfkit(ctx context.Context, path string, progress func(done, total int64)) error {
	if err := vfkit.download(ctx, path, progress); err != nil {
		return fmt.Errorf("Could not download vfkit, which runs virtual machines: %w", err)
	}
	return nil
}

func (p program) isAt(path string) bool {
	sum, err := hashFile(path)
	return err == nil && sum == p.sum
}

var (
	errTooLong = errors.New("the server sends more than it should")
	errDamaged = errors.New("the file is not the one that it should be. Please run this again")
)

func (p program) download(ctx context.Context, path string, progress func(done, total int64)) error {
	if p.isAt(path) {
		return nil
	}
	making := path + ".new"
	defer os.Remove(making)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	err := retry(func() error {
		err := fetch(ctx, p.url, making, func(done, _ int64) {
			if done > p.size { // it would fill the disk
				cancel(errTooLong)
			}
			progress(done, p.size)
		})
		if ctx.Err() != nil { // another try would not help
			return nil
		}
		return err
	})
	if err = errors.Join(err, context.Cause(ctx)); err != nil {
		return err
	}
	if !p.isAt(making) {
		return errDamaged
	}
	return errors.Join(os.Chmod(making, 0o755), os.Rename(making, path))
}
