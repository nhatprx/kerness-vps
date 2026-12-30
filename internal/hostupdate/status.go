package hostupdate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

type Stage string

const (
	Downloading Stage = "downloading"
	Installing  Stage = "installing"

	Done    Stage = "done"
	Refused Stage = "refused" // before anything was changed
	Undone  Stage = "undone"
)

// StatusFile is in Host.Folder.
const StatusFile = "update.json"

// Status is how far the last update came. The agent reads it, and can be of another version. So fields may be added but
// not changed.
type Status struct {
	Stage   Stage  `json:"stage"`
	Version string `json:"version"` // "" when it was refused before anybody asked for the newest one
	From    string `json:"from"`
	Error   string `json:"error,omitempty"`
	At      int64  `json:"at"` // in milliseconds
}

func (s Status) ended() bool { return s.Stage == Done || s.Stage == Refused || s.Stage == Undone }

// ReadStatus returns nil when there never was an update.
func ReadStatus(folder string) (*Status, error) {
	raw, err := os.ReadFile(filepath.Join(folder, StatusFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Status
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Refuse is for when an update cannot even begin. Without it, whoever asked for one would wait for nothing.
func Refuse(folder, installed string, why error) error {
	return writeStatus(folder, Status{Stage: Refused, From: installed, Error: why.Error()})
}

func writeStatus(folder string, s Status) error {
	s.At = time.Now().UnixMilli()
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := filepath.Join(folder, StatusFile)
	if err = writeFile(path+".new", raw, 0o644); err == nil {
		err = patiently(func() error { return os.Rename(path+".new", path) })
	}
	if err != nil {
		_ = os.Remove(path + ".new")
	}
	return err
}
