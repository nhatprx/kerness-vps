package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

const (
	imageDir = "https://cloud-images.ubuntu.com/releases/26.04/release/"

	attempts = 5
	pause    = 10 * time.Second
)

var stalled = time.Minute // tests do not wait that long

// imageFor is Ubuntu for a processor, as Go calls it. The VPS always has the same one as the computer that runs it.
func imageFor(processor string) (string, error) {
	switch processor {
	case "amd64", "arm64": // Ubuntu has the same names
		return "ubuntu-26.04-server-cloudimg-" + processor + ".img", nil
	}
	return "", fmt.Errorf("The VPS does not run on this kind of processor (%s)", processor)
}

// Download fetches Ubuntu for the processor of this computer from its makers, and compares it with the checksum they publish.
func Download(ctx context.Context, path string, progress func(done, total int64)) error {
	image, err := imageFor(runtime.GOARCH)
	if err != nil {
		return err
	}
	var want string
	err = retry(func() (err error) {
		want, err = checksum(ctx, imageDir+"SHA256SUMS", image)
		return err
	})
	if err != nil {
		return err
	}
	if got, err := hashFile(path); err == nil && got == want {
		return nil // from an earlier try
	}
	if err := retry(func() error { return fetch(ctx, imageDir+image, path, progress) }); err != nil {
		return fmt.Errorf("Could not download Ubuntu: %w", err)
	}
	got, err := hashFile(path)
	if err != nil {
		return err
	}
	if got != want {
		return errors.Join(errors.New("The Ubuntu download is damaged. Please run this again"), os.Remove(path))
	}
	return nil
}

// retry gives the network time: right after the computer starts it may not be there yet.
func retry(work func() error) error {
	for try := 1; ; try++ {
		err := work()
		if err == nil || try == attempts {
			return err
		}
		time.Sleep(pause)
	}
}

func get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s answered with %d", req.URL.Host, res.StatusCode)
	}
	return res, nil
}

func checksum(ctx context.Context, url, file string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, stalled)
	defer cancel()
	res, err := get(ctx, url)
	if err != nil {
		return "", fmt.Errorf("Could not download the checksum of Ubuntu: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, megabyte))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(raw)) {
		if sum, name, ok := strings.Cut(strings.TrimSpace(line), " *"); ok && name == file && len(sum) == 2*sha256.Size {
			return sum, nil
		}
	}
	return "", errors.New("There is no checksum for " + file)
}

func fetch(ctx context.Context, url, path string, progress func(done, total int64)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timeout := time.AfterFunc(stalled, cancel) // a server that does not answer, or stops sending, would otherwise be waited for for ever
	defer timeout.Stop()
	res, err := get(ctx, url)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_ = os.Remove(path) // a file that is there already would keep its owner and its rights
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	defer file.Close()
	var done int64
	buffer := make([]byte, megabyte)
	for {
		n, err := res.Body.Read(buffer)
		timeout.Reset(stalled)
		if _, err := file.Write(buffer[:n]); err != nil {
			return err
		}
		done += int64(n)
		progress(done, res.ContentLength)
		if errors.Is(err, io.EOF) {
			return file.Close()
		}
		if err != nil {
			return err
		}
	}
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
