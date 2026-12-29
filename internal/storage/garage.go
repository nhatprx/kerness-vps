package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"vps-control/internal/system"
)

const (
	// unit, Program and the socket come from deploy/install.sh.
	unit        = "vps-control-storage.service"
	Program     = "/usr/local/lib/vps-control/garage"
	AdminSocket = "/run/vps-control-storage/admin.sock"
	Dir         = "/var/lib/vps-control-storage"
	// TokenFile is in the data directory. The unit names it too.
	TokenFile = "storage.token"

	startWithin  = 30 * time.Second
	answerWithin = 30 * time.Second
)

// Garage is the S3 server. It runs as a system service, as long as there is a token file.
type Garage struct {
	Token   string // path of the file
	Program string
	Admin   string // path of the socket
	Act     func(ctx context.Context, service string, verb system.Verb) error
}

func (g Garage) isOn() bool {
	_, err := os.Stat(g.Token)
	return err == nil
}

func (g Garage) start(ctx context.Context) error {
	if _, err := os.Stat(g.Program); err != nil {
		return errors.New("Garage, the S3 server, is not installed on the VPS. Run deploy/deploy.sh again")
	}
	isNew := !g.isOn()
	if isNew {
		token := make([]byte, 32)
		rand.Read(token)
		if err := os.WriteFile(g.Token+".new", []byte(hex.EncodeToString(token)), 0o600); err != nil {
			return err
		}
		if err := os.Rename(g.Token+".new", g.Token); err != nil {
			return err
		}
	}
	err := g.launch(ctx)
	if err != nil && isNew { // or it would count as in use, and every request would wait for its answer
		err = errors.Join(err, g.stop(context.WithoutCancel(ctx)))
	}
	return err
}

// launch waits until Garage answers.
func (g Garage) launch(ctx context.Context) error {
	if err := g.Act(ctx, unit, "start"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, startWithin)
	defer cancel()
	for {
		_, err := g.buckets(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (g Garage) stop(ctx context.Context) error {
	if err := g.Act(ctx, unit, "stop"); err != nil {
		return err
	}
	if err := os.Remove(g.Token); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func over(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
	}}
}

// garageError is an answer of Garage, as opposed to a failure to reach it.
type garageError struct {
	status  int
	message string
}

func (e garageError) Error() string { return "Garage: " + e.message }

func isMissing(err error) bool {
	var e garageError
	return errors.As(err, &e) && e.status == http.StatusNotFound
}

// call uses the admin API: https://garagehq.deuxfleurs.fr/documentation/reference-manual/admin-api/
func (g Garage) call(ctx context.Context, method, path string, body, into any) error {
	token, err := os.ReadFile(g.Token)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://garage/v2/"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	res, err := over(g.Admin).Do(req)
	if err != nil {
		return fmt.Errorf("Storage does not answer. See the log of %s on the Services page: %w", unit, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var answer struct {
			Message string `json:"message"`
		}
		if json.NewDecoder(res.Body).Decode(&answer) != nil || answer.Message == "" {
			answer.Message = res.Status
		}
		return garageError{res.StatusCode, answer.Message}
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(into)
}

type permissions struct {
	Read  bool `json:"read"`
	Write bool `json:"write"`
	Owner bool `json:"owner"`
}

type bucketInfo struct {
	ID            string     `json:"id"`
	Created       time.Time  `json:"created"`
	GlobalAliases []string   `json:"globalAliases"`
	CORS          []corsRule `json:"corsRules"`
	Keys          []struct {
		ID          string      `json:"accessKeyId"`
		Permissions permissions `json:"permissions"`
	} `json:"keys"`
	Objects         int64  `json:"objects"`
	Bytes           int64  `json:"bytes"`
	UnfinishedBytes int64  `json:"unfinishedMultipartUploadBytes"`
	Quotas          quotas `json:"quotas"`
}

func (b bucketInfo) name() string {
	if len(b.GlobalAliases) == 0 {
		return ""
	}
	return b.GlobalAliases[0]
}

// stored includes uploads that are not complete, which Garage does not count towards the limit.
func (b bucketInfo) stored() int64 { return b.Bytes + b.UnfinishedBytes }

type quotas struct {
	MaxSize    *int64 `json:"maxSize"`
	MaxObjects *int64 `json:"maxObjects"`
}

type corsRule struct {
	Origins []string `json:"AllowedOrigin"`
	Methods []string `json:"AllowedMethod"`
	Headers []string `json:"AllowedHeader"`
	Expose  []string `json:"ExposeHeader"`
}

type lifecycleRule struct {
	ID     string `json:"ID"`
	Status string `json:"Status"`
	Abort  struct {
		Days int `json:"DaysAfterInitiation"`
	} `json:"AbortIncompleteMultipartUpload"`
}

type keyInfo struct {
	ID      string     `json:"accessKeyId"`
	Created *time.Time `json:"created"`
	Name    string     `json:"name"`
	Secret  string     `json:"secretAccessKey"`
	Buckets []struct {
		ID            string      `json:"id"`
		GlobalAliases []string    `json:"globalAliases"`
		Permissions   permissions `json:"permissions"`
	} `json:"buckets"`
}

func (g Garage) buckets(ctx context.Context) (list []bucketInfo, err error) {
	return list, g.call(ctx, http.MethodGet, "ListBucketsInfo", nil, &list)
}

func (g Garage) keys(ctx context.Context) (list []keyInfo, err error) {
	return list, g.call(ctx, http.MethodGet, "ListKeysInfo", nil, &list)
}

// grant gives a key rights to a bucket, or takes them away.
func (g Garage) grant(ctx context.Context, allow bool, key, bucket string, p permissions) error {
	path := "DenyBucketKey"
	if allow {
		path = "AllowBucketKey"
	}
	return g.call(ctx, http.MethodPost, path, map[string]any{"accessKeyId": key, "bucketId": bucket, "permissions": p}, nil)
}

func (g Garage) abortUploads(ctx context.Context, bucket string) error {
	return g.call(ctx, http.MethodPost, "CleanupIncompleteUploads", map[string]any{"bucketId": bucket, "olderThanSecs": 0}, nil)
}

func (g Garage) deleteKey(ctx context.Context, id string) error {
	return g.call(ctx, http.MethodPost, "DeleteKey?id="+url.QueryEscape(id), nil, nil)
}
