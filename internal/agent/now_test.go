package agent

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/host"
	"vps-control/internal/hostkey"
)

func nowOf(t *testing.T, path string, isRight func(host.Now) bool) host.Now {
	t.Helper()
	var n host.Now
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if n = host.ReadNow(path); isRight(n) {
			return n
		}
	}
	t.Fatalf("it stays %+v", n)
	return n
}

func TestEverybodySeesHowTheVPSIs(t *testing.T) {
	readBefore, askBefore := readEvery, askOften
	readEvery, askOften = 5*time.Millisecond, 20*time.Millisecond
	path := filepath.Join(t.TempDir(), host.NowFile)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var a *Agent
	ctx, stop := context.WithCancel(context.Background())
	var showing sync.WaitGroup
	t.Cleanup(func() { stop(); showing.Wait(); readEvery, askOften = readBefore, askBefore })
	f := connect(t, func(made *Agent) {
		a = made
		a.NowFile, a.Files = path, host.Folder(t.TempDir())
	})
	showing.Go(func() { a.showNow(ctx) })

	n := nowOf(t, path, func(n host.Now) bool { return n.Answers })
	if n.Name != "vps" || n.State != host.IsRunning || n.MemTotal != 16<<30 || len(n.CPU) > 0 || n.NeedsSpareKey {
		t.Errorf("before the first figures: %+v", n)
	}
	for i := range 20 {
		a.see(host.Guest{CPU: float64(i * 10), MemUsed: 3 << 30, DiskUsed: 31 << 30, DiskTotal: 205 << 30, UptimeSec: 3600})
	}
	f.hub.SetGuest(host.Guest{CPU: 42, MemUsed: 3 << 30, DiskUsed: 31 << 30, DiskTotal: 205 << 30, UptimeSec: 3600})
	n = nowOf(t, path, func(n host.Now) bool { return len(n.CPU) > 0 && n.CPU[len(n.CPU)-1] == 42 })
	if since := time.Since(time.UnixMilli(n.Since)); len(n.CPU) != mostFigures || n.CPU[0] != 70 || n.CPU[mostFigures-2] != 100 || since < 59*time.Minute || since > 61*time.Minute || n.MemUsed != 3<<30 {
		t.Errorf("%+v", n)
	}

	// Old figures are not shown as if they were new.
	a.mu.Lock()
	a.seen.at = time.Now().Add(-guestLife)
	a.mu.Unlock()
	nowOf(t, path, func(n host.Now) bool { return n.Answers && len(n.CPU) == 0 && n.MemUsed == 0 && n.DiskUsed == 31<<30 })
}

func TestWhatIsSeenOfAVPSThatIsOff(t *testing.T) {
	readBefore := readEvery
	readEvery = 5 * time.Millisecond
	path := filepath.Join(t.TempDir(), host.NowFile)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.SaveNow(path, host.Now{Until: time.Now().Add(time.Minute).UnixMilli(), Name: "vps", DiskUsed: 31, DiskTotal: 205}); err != nil {
		t.Fatal(err)
	}
	vm := &missingVM{}
	a := New(Settings{VMName: "vps"}, vm, brokenSensors{})
	a.NowFile, a.Files = path, host.Folder(t.TempDir())
	ctx, stop := context.WithCancel(context.Background())
	var showing sync.WaitGroup
	t.Cleanup(func() { stop(); showing.Wait(); readEvery = readBefore })
	showing.Go(func() { a.showNow(ctx) })
	if n := nowOf(t, path, func(n host.Now) bool { return n.State == host.IsOff }); n.Answers || n.DiskUsed != 31 || n.DiskTotal != 205 {
		t.Errorf("%+v", n)
	}
	time.Sleep(20 * readEvery)
	if n := vm.asked.Load(); n != 1 {
		t.Errorf("PowerShell was started %d times", n)
	}
}

func TestNeedsSpareKey(t *testing.T) {
	a := New(Settings{VMName: "vps"}, nil, nil)
	a.Files = host.Folder(t.TempDir())
	needs := func() bool { n, _ := a.now(host.Now{}); return n.NeedsSpareKey }
	store := hostkey.Store{Folder: filepath.Join(t.TempDir(), "own"), Agent: string(a.Files)}
	public, err := store.Make()
	if err != nil {
		t.Fatal(err)
	}
	if needs() {
		t.Error("the VPS has no key yet")
	}
	if err := a.Files.SaveOwner(host.Owner{HostKey: public + " a comment"}); err != nil {
		t.Fatal(err)
	}
	if !needs() {
		t.Error("nobody has saved one")
	}
	if err := store.SaveSpare(filepath.Join(t.TempDir(), hostkey.SpareName)); err != nil {
		t.Fatal(err)
	}
	if needs() {
		t.Error("there is one now")
	}
	other := hostkey.Store{Folder: filepath.Join(t.TempDir(), "own"), Agent: t.TempDir()}
	if public, err = other.Make(); err != nil {
		t.Fatal(err)
	}
	if err := a.Files.SaveOwner(host.Owner{HostKey: public}); err != nil {
		t.Fatal(err)
	}
	if !needs() {
		t.Error("the spare one is of another key")
	}
}

// missingVM is as on Linux, when nothing runs that could answer.
type missingVM struct {
	fakeVM
	asked atomic.Int32
}

func (m *missingVM) Status(context.Context) (host.Status, bool, error) {
	m.asked.Add(1)
	return host.Status{}, false, fmt.Errorf("no answer: %w", fs.ErrNotExist)
}
