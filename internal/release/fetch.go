package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// base is a variable so that a test build can have a server of its own, with -ldflags -X. The signature decides anyway.
var base = "https://github.com/nhatprx/vps-controller/releases"

// silence is how long GitHub may send nothing.
var silence = time.Minute

var (
	errSilent = errors.New("GitHub stopped answering. Try again later")
	errSlow   = errors.New("The download takes too long. Try again later")
	errLarge  = errors.New("The download is larger than it should be, so it is refused")
)

var client = &http.Client{
	Transport: transport(),
	// GitHub leads to another host, which may change. So only the way there is checked.
	CheckRedirect: func(next *http.Request, before []*http.Request) error {
		if len(before) > 5 {
			return errors.New("GitHub leads from one place to the next without an end")
		}
		if before[len(before)-1].URL.Scheme == "https" && next.URL.Scheme != "https" {
			return errors.New("GitHub leads to a place without HTTPS, so nothing was downloaded")
		}
		return nil
	},
}

func transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true // the size and the checksum are those of the file as it is
	return t
}

// UseForTest makes this program trust other keys, in the form of release.pub, and ask another address. It is only for
// the tests of packages that use this one. The function that it returns undoes it.
func UseForTest(keys, address string) (undo func()) {
	oldKeys, oldBase := publicKeys, base
	publicKeys, base = keys, address
	return func() { publicKeys, base = oldKeys, oldBase }
}

// Fetch writes the list of the newest version to out when version is empty, and otherwise one file of that version.
// Nothing about it is trusted yet: Open and Download do that.
func Fetch(ctx context.Context, version, file string, out io.Writer) error {
	address, within, most := base+"/latest/download/"+ManifestFile, time.Minute, int64(maxManifest)
	if version != "" {
		if !Valid(version) || !fileName.MatchString(file) {
			return errors.New("This version is not valid")
		}
		address, within, most = base+"/download/v"+version+"/"+file, 20*time.Minute, maxFile
	}
	ctx, cancel := context.WithTimeoutCause(ctx, within, errSlow)
	defer cancel()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	quiet := time.AfterFunc(silence, func() { stop(errSilent) })
	defer quiet.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", strings.TrimSuffix("vps-control/"+Version, "/"))
	res, err := client.Do(req)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err // without the address, which GitHub makes very long
		}
		return fmt.Errorf("Could not download from GitHub: %w", err)
	}
	defer res.Body.Close()
	switch status := res.StatusCode; {
	case status == http.StatusOK:
	case status == http.StatusNotFound && version == "":
		return errors.New("There is no version at GitHub yet")
	case status == http.StatusNotFound:
		return fmt.Errorf("GitHub does not have the file %s of version %s", file, version)
	case status == http.StatusForbidden, status == http.StatusTooManyRequests, status >= 500:
		return errors.New("GitHub is busy. Try again later")
	default:
		return fmt.Errorf("GitHub answered with the status %d", status)
	}
	_, err = io.Copy(&limited{out, most, func(int64) { quiet.Reset(silence) }}, res.Body)
	if cause := context.Cause(ctx); err != nil && cause != nil {
		return cause
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("The download from GitHub was cut off. Try again later")
	}
	return err
}

// Latest is the newest version at GitHub, which the owner signed. It can still be older than this program.
func Latest(ctx context.Context) (Release, error) {
	var raw bytes.Buffer
	if err := Fetch(ctx, "", "", &raw); err != nil {
		return Release{}, err
	}
	return Open(raw.Bytes())
}

// Download leaves the file at path only when it is the one that was signed. There must be nothing at path yet. Others
// cannot read the file, and nobody can start it. After a power cut, a part of it can be there. progress can be nil.
func (r Release) Download(ctx context.Context, file, path string, progress func(done, total int64)) error {
	want, ok := r.Files[file]
	if !ok {
		return ErrNoFile
	}
	target, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	err = Fetch(ctx, r.Version, file, &limited{io.MultiWriter(target, hash), want.Size, func(left int64) {
		if progress != nil {
			progress(want.Size-left, want.Size)
		}
	}})
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != want.SHA256 {
		err = errors.New("The downloaded file is damaged or was exchanged, so it is refused")
	}
	if err == nil {
		err = target.Sync() // it replaces another file soon, also when the power goes out then
	}
	if err = errors.Join(err, target.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// limited refuses what is longer than it should be. It calls wrote after each part.
type limited struct {
	out   io.Writer
	left  int64
	wrote func(left int64)
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, errLarge
	}
	n, err := l.out.Write(p)
	l.left -= int64(n)
	l.wrote(l.left)
	return n, err
}
