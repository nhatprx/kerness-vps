package main

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func newWizard(t *testing.T) wizard {
	noUbuntu(t)
	w, _ := newWorldToInstall(t)
	w.state.Feature = "Enabled"
	w.save()
	return wizard{
		add:    func() (int, error, string) { return w.run("add") },
		hidden: w.dir, places: &w.pc.sparePlaces,
		public: func() string { p, _, _ := w.savedPlan(); return p.HostKey },
		tree: func() string {
			var all strings.Builder
			for _, folder := range []string{filepath.Dir(w.dir), w.pc.root("V")} {
				_ = filepath.WalkDir(folder, func(path string, _ fs.DirEntry, err error) error {
					if name := filepath.Base(path); name != "requests" && name != "out" { // what the tests write down
						all.WriteString(path + "\n")
					}
					return err
				})
			}
			for _, key := range []string{appsKey, originKey} {
				if has, _ := w.pc.machine.has(key); has {
					all.WriteString(key + "\n")
				}
			}
			return all.String()
		},
	}
}
