package hostkey

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTakeBack(t *testing.T) {
	folder := t.TempDir()
	s := Store{Folder: filepath.Join(folder, "hidden"), Agent: folder}
	other := Store{Folder: filepath.Join(folder, "other"), Agent: folder}
	mine, foreign := filepath.Join(folder, SpareName), filepath.Join(folder, "foreign")
	for _, one := range []struct {
		Store
		file string
	}{{s, mine}, {other, foreign}} {
		if _, err := one.Make(); err != nil {
			t.Fatal(err)
		}
		if err := one.SaveSpare(one.file); err != nil {
			t.Fatal(err)
		}
	}
	if !s.IsSpare(mine) || s.IsSpare(foreign) || s.IsSpare(filepath.Join(folder, "missing")) {
		t.Error("does not know its own")
	}
	if err := s.RemoveSpare(foreign); err != nil || !other.IsSpare(foreign) {
		t.Errorf("the key of somebody else is gone: %v", err)
	}
	if err := s.RemoveSpare(filepath.Join(folder, "away", SpareName)); err == nil {
		t.Error("it says that the file on a stick that is away is deleted")
	}
	if err := s.RemoveSpare(mine); err != nil || s.IsSpare(mine) {
		t.Error("the spare key is still there", err)
	}
	if err := s.Remove(); err != nil {
		t.Error(err)
	}
	if list, err := os.ReadDir(s.Folder); err != nil || len(list) > 0 {
		t.Errorf("left %v, %v", list, err)
	}
}
