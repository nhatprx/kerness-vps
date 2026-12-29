package update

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
	Starting    Stage = "starting"
	Downloading Stage = "downloading"
	Installing  Stage = "installing" // the parts around the dashboard, which still runs
	Switching   Stage = "switching"  // to the new dashboard
	Checking    Stage = "checking"

	Done    Stage = "done"
	Refused Stage = "refused" // before anything was changed
	Undone  Stage = "undone"
)

// Status is how far the last update came. Root writes it and the dashboard reads it. The two can be of different
// versions, so fields may be added but not changed.
type Status struct {
	Stage   Stage  `json:"stage"`
	Version string `json:"version"`
	From    string `json:"from"`
	Error   string `json:"error,omitempty"`
	At      int64  `json:"at"`
}

func (s Status) ended() bool { return s.Stage == Done || s.Stage == Refused || s.Stage == Undone }

// folder belongs to root, and everybody may look into it. The parts with secrets are private.
const folder = "/var/lib/vps-control-update"

func statusFile(folder string) string { return filepath.Join(folder, "status.json") }

// readStatus returns nil when there never was an update.
func readStatus(folder string) (*Status, error) {
	raw, err := os.ReadFile(statusFile(folder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Status
	return &s, json.Unmarshal(raw, &s)
}

func writeStatus(folder string, s Status) error {
	s.At = time.Now().UnixMilli()
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := statusFile(folder)
	if err := os.WriteFile(path+".new", raw, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
