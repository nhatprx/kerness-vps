package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

// NowFile is what everybody on the computer that runs the VPS may see of it, without administrator rights. The agent writes it.
// Setup makes it, because the agent can make no file there, see Folder.
const NowFile = "now.json"

// Guest is how busy the VPS is. It tells that to an agent that wants to know, every few seconds.
type Guest struct {
	CPU       float64 `json:"cpu"` // percent
	MemUsed   uint64  `json:"memUsed"`
	MemTotal  uint64  `json:"memTotal"`
	DiskUsed  uint64  `json:"diskUsed"`
	DiskTotal uint64  `json:"diskTotal"`
	UptimeSec int64   `json:"uptimeSec"`
}

// Now is NowFile. There is nothing secret in it. What is not known is empty.
type Now struct {
	Until     int64     `json:"until"` // in milliseconds. After that nothing but the name counts
	Name      string    `json:"name"`
	State     string    `json:"state,omitempty"`     // IsRunning or IsOff
	Answers   bool      `json:"answers,omitempty"`   // the VPS talks with the agent
	Since     int64     `json:"since,omitempty"`     // when it was turned on, in milliseconds
	CPU       []float64 `json:"cpu,omitempty"`       // percent, the newest last
	MemUsed   uint64    `json:"memUsed,omitempty"`   // bytes
	MemTotal  uint64    `json:"memTotal,omitempty"`  // the most that it can get, also while it is off
	DiskUsed  uint64    `json:"diskUsed,omitempty"`  // also while it is off
	DiskTotal uint64    `json:"diskTotal,omitempty"` // also while it is off
	Version   string    `json:"version,omitempty"`   // of the VPS
	// NeedsSpareKey says that this computer has the SSH key of the VPS, and that nobody has saved a spare one.
	NeedsSpareKey bool `json:"needsSpareKey,omitempty"`
}

const (
	IsRunning = "running"
	IsOff     = "off"
)

const (
	mostNowBytes = 2 * block
	// longestNow is more than any agent promises. After that, somebody has set the clock back.
	longestNow = 10 * time.Minute
)

// SaveNow writes into the file that is there, in one go. It does not wait for the disk: after a power cut, all of it is old.
func SaveNow(path string, n Now) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if len(raw) > block {
		return fmt.Errorf("%s would be too long", NowFile)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err = file.WriteAt(append(raw, bytes.Repeat([]byte(" "), block-len(raw))...), 0); err != nil {
		return err
	}
	return file.Close()
}

// ReadNow leaves out what is too old to be true.
func ReadNow(path string) (n Now) {
	for range 3 { // the agent may be writing it right now
		raw, err := readStart(path, mostNowBytes)
		if err != nil {
			return Now{}
		}
		if n = (Now{}); json.Unmarshal(raw, &n) == nil {
			break
		}
		n = Now{}
		time.Sleep(20 * time.Millisecond)
	}
	if left := time.Until(time.UnixMilli(n.Until)); left < 0 || left > longestNow {
		return Now{Name: n.Name}
	}
	return n
}

func readStart(path string, most int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, most))
}
