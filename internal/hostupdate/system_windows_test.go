package hostupdate

import (
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestFlushVolume(t *testing.T) {
	err := flushVolume(filepath.VolumeName(t.TempDir()))
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Skip("needs administrator rights")
	}
	if err != nil {
		t.Error(err)
	}
}
