package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/hostkey"
)

func newWizard(t *testing.T) wizard {
	p, _ := newPretend(t)
	p.download = func(context.Context, string, func(done, total int64)) error {
		return errors.New("The download is damaged")
	}
	return wizard{
		add: func() (int, error, string) {
			s, shown := talk(t)
			p.host.screen = s
			code, err := appOn(p.host, s).run(t.Context(), []string{"add"})
			return code, err, shown()
		},
		tree: p.tree, hidden: p.data, places: &p.sparePlaces,
		public: func() string {
			var saved plan
			raw, _ := os.ReadFile(p.key(usualName, planFile))
			_ = json.Unmarshal(raw, &saved)
			return saved.HostKey
		},
	}
}

func TestLinuxTheVPSGetsThePublicKey(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers})
	p.console = "@@vps failed\n" // the CD stays until the end
	_ = p.do(exitFailed, "add")
	key, err := (hostkey.Store{Folder: p.data, Agent: p.data}).Find(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cd, _ := os.ReadFile(filepath.Join(p.folder(usualName), seedFile)); !strings.Contains(string(cd), key.Public) {
		t.Error("the CD does not have the key " + key.Public)
	}
	if !hostkey.Store.IsSpare(hostkey.Store{Folder: p.data}, filepath.Join(p.sparePlaces()[0].folder, hostkey.SpareName)) {
		t.Error("no spare key")
	}
}
