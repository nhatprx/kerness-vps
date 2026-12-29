package backups

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/project"
	"vps-control/internal/unixtest"
)

// fakePool turns on and off as the dashboard does, with the file that the real one uses.
type fakePool struct {
	AgentPool
	folder   string // in the place of PoolDir
	accounts int
	isHeld   bool
	did      []string
	failure  error // of TurnOff
}

func newFakePool(t *testing.T) *fakePool {
	t.Helper()
	f := &fakePool{folder: filepath.Join(t.TempDir(), "pool")}
	on := filepath.Join(t.TempDir(), poolSwitch)
	f.AgentPool = AgentPool{
		Dir:      filepath.Dir(on),
		Accounts: func(context.Context) int { return f.accounts },
		Hold:     func() func() { f.isHeld = true; return func() { f.isHeld = false } },
		TurnOn: func(ctx context.Context) error {
			f.did = append(f.did, "on")
			return errors.Join(ctx.Err(), os.WriteFile(on, nil, 0o600))
		},
		TurnOff: func(context.Context) error {
			f.did = append(f.did, "off")
			if f.failure != nil {
				return f.failure
			}
			return os.Remove(on)
		},
	}
	if err := os.Mkdir(f.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakePool) fill(t *testing.T) func(context.Context) error {
	return func(context.Context) error {
		if f.isOn() || !f.isHeld {
			t.Error("Agent Pool was on while its files were replaced, or could be turned on")
		}
		f.did = append(f.did, "fill")
		return os.MkdirAll(filepath.Join(f.folder, "data"), 0o700)
	}
}

func TestThePoolIsInUseUntilItIsDeleted(t *testing.T) {
	f := newFakePool(t)
	if f.isInUse(f.folder) || f.isInUse(filepath.Join(f.folder, "missing")) {
		t.Error("in use before it was ever on")
	}
	data := filepath.Join(f.folder, "data")
	if err := errors.Join(f.TurnOn(t.Context()), os.Mkdir(data, 0o700)); err != nil {
		t.Fatal(err)
	}
	if !f.isInUse(f.folder) {
		t.Error("not in use while it is on")
	}
	if err := f.TurnOff(t.Context()); err != nil || !f.isInUse(f.folder) {
		t.Errorf("turned off, its accounts are not backed up any more: %v", err)
	}
	if err := os.Remove(data); err != nil || f.isInUse(f.folder) {
		t.Errorf("in use after everything was deleted: %v", err)
	}
}

func TestRestoringThePool(t *testing.T) {
	f := newFakePool(t)
	// On a new VPS it stays off.
	if err := f.restore(t.Context(), f.folder, f.fill(t)); err != nil || !slices.Equal(f.did, []string{"fill"}) || !f.isInUse(f.folder) {
		t.Errorf("a new VPS: %v, did %v", err, f.did)
	}
	// One that is on stops for it and comes back, also when the restore was cancelled.
	if err := f.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.did = nil
	ctx, cancel := context.WithCancel(t.Context())
	err := f.restore(ctx, f.folder, func(ctx context.Context) error { cancel(); return errors.Join(f.fill(t)(ctx), ctx.Err()) })
	if !errors.Is(err, context.Canceled) || !slices.Equal(f.did, []string{"off", "fill", "on"}) || !f.isOn() || !f.isInUse(f.folder) {
		t.Errorf("cancelled: %v, did %v", err, f.did)
	}

	var input project.InputError
	f.did, f.accounts = nil, 1
	if err := f.restore(t.Context(), f.folder, f.fill(t)); !errors.As(err, &input) || len(f.did) != 0 {
		t.Errorf("with accounts: %v, did %v", err, f.did)
	}
	f.accounts, f.failure = 0, errors.New("no luck")
	if err := f.restore(t.Context(), f.folder, f.fill(t)); !errors.Is(err, f.failure) || !slices.Equal(f.did, []string{"off"}) {
		t.Errorf("does not turn off: %v, did %v", err, f.did)
	}
	if err := f.restore(t.Context(), filepath.Join(f.folder, "missing"), f.fill(t)); !errors.As(err, &input) {
		t.Errorf("a release without Agent Pool: %v", err)
	}
	if f.isHeld {
		t.Error("the owner cannot change it any more")
	}
}

// After a restore for which the network was away, the owner starts afresh instead.
func TestARestoreThatBroughtNothingLeavesNoMark(t *testing.T) {
	unixtest.Needs(t, "the names of a folder")
	f := newFakePool(t)
	away := errors.New("the network is away")
	if err := f.restore(t.Context(), f.folder, func(context.Context) error { return away }); !errors.Is(err, away) {
		t.Fatalf("%v", err)
	}
	if err := os.Mkdir(filepath.Join(f.folder, "data"), 0o700); err != nil || !f.isInUse(f.folder) {
		t.Errorf("new accounts are not backed up: %v", err)
	}
}

// Otherwise "Restore everything" would skip it as something that is here already, and say that all is back.
func TestAPowerCutWhileThePoolComesBack(t *testing.T) {
	f := newFakePool(t)
	partly := func(context.Context) error {
		return errors.Join(os.Mkdir(filepath.Join(f.folder, poolIncoming), 0o700), errors.New("power cut"))
	}
	if f.restore(t.Context(), f.folder, partly) == nil || f.isInUse(f.folder) {
		t.Error("half of a copy counts as Agent Pool")
	}
	if err := f.restore(t.Context(), f.folder, f.fill(t)); err != nil || !f.isInUse(f.folder) {
		t.Errorf("the second try: %v", err)
	}

	f = newFakePool(t)
	_ = f.restore(t.Context(), f.folder, partly)
	if err := f.TurnOn(t.Context()); err != nil || !f.isInUse(f.folder) {
		t.Errorf("the owner started afresh, but that is not backed up: %v", err)
	}
	if err := f.TurnOff(t.Context()); err != nil || !f.isInUse(f.folder) {
		t.Errorf("and it is forgotten once it is off: %v", err)
	}
}

func TestOnlyAPoolWithoutAccountsIsReplaced(t *testing.T) {
	for config, isFree := range map[string]bool{
		"": true, `{"accounts":[],"proxy":{}}`: true,
		`{"accounts":[{"name":"me"}]}`: false, `{"accounts":[{"na`: false, `{"proxy":{}}`: false, `{"accounts":null}`: false, `[]`: false,
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "data", "agent-pool.json")
		if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if config != "" {
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := refuseAccounts(dir); (err == nil) != isFree {
			t.Errorf("%q: %v", config, err)
		}
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data", "agent-pool.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if refuseAccounts(dir) == nil {
		t.Error("accepted something that is not a file")
	}
}

func TestTheJobOfThePool(t *testing.T) {
	unixtest.Needs(t, "the paths of the VPS")
	good := job{Subject: "folder:pool", Path: PoolDir, Restore: strings.Repeat("a", 64), From: PoolDir, Repository: repository{Endpoint: "https://s3.example.com"}}
	if err := good.check(); err != nil {
		t.Error(err)
	}
	other := good
	other.Path = "/var/lib/vps-control-web"
	if other.check() == nil {
		t.Error("root would replace any folder")
	}
}
