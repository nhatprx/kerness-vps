package machine

import (
	"errors"
	"os"
	"runtime/debug"
	"sync"
)

const longestLog = 5 << 20

// LogFile is where the supervisor writes on macOS, which only appends to a file for ever. It begins a new one in time, and
// keeps the one before as FILE.old. On Linux the journal does all that.
type LogFile struct {
	path string

	mu   sync.Mutex
	file *os.File
	size int64
}

func OpenLog(path string) (*LogFile, error) {
	l := &LogFile{path: path}
	return l, l.open()
}

// CatchCrashes also has the last words of this program in the file. Go writes them past everything else.
func (l *LogFile) CatchCrashes() error {
	file, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	return errors.Join(debug.SetCrashOutput(file, debug.CrashOptions{}), file.Close()) // it keeps a copy that is open
}

func (l *LogFile) open() error {
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	l.file, l.size = file, info.Size()
	return nil
}

func (l *LogFile) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(b)) > longestLog {
		l.file.Close() // before the rename, for Windows, where the tests run too
		_ = os.Rename(l.path, l.path+".old")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Close()
}
