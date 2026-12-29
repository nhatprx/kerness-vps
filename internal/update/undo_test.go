package update

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Going back can get stuck after the data is back. The dashboard then runs again, and what the owner changes from then on
// must survive every later try.
func TestUndoThatGetsStuckNeverReplacesNewerData(t *testing.T) {
	key := owner(t)
	content := archive(t, map[string]string{"install.sh": "x"})
	const stuck = "/stuck"
	for name, tc := range map[string]struct {
		block, unblock func(v *vps)
		isOff          bool // the dashboard, until the next try works
	}{
		"a unit": {
			func(v *vps) { v.write(unitFolder+"vps-control-web.service.new/x", "in the way") },
			func(v *vps) { os.RemoveAll(v.path(unitFolder + "vps-control-web.service.new")) }, false,
		},
		"systemd": {
			func(v *vps) { v.write(stuck, "") },
			func(v *vps) { os.Remove(v.path(stuck)) }, false,
		},
		"the status": {
			func(v *vps) { v.write(folder+"/status.json.new/x", "in the way") },
			func(v *vps) { os.RemoveAll(v.folder("status.json.new")) }, false,
		},
		// The new program would change the data, and the old one gets that data later.
		"the program": {
			func(v *vps) { v.write(program+".new/x", "in the way") },
			func(v *vps) { os.RemoveAll(v.path(program + ".new")) }, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			v := newVPS(t, releaseOf(newVersion, content), content, key)
			run := v.run
			v.run = func(ctx context.Context, name string, args ...string) (string, error) {
				if args[0] == "daemon-reload" && v.exists(stuck) {
					return "", errors.New("no answer")
				}
				return run(ctx, name, args...)
			}
			v.works = func(context.Context, string) error { tc.block(v); return errors.New("it is broken") }
			if err := v.apply(t.Context(), newVersion); err == nil {
				t.Fatal("no error")
			}
			check := func(when, data string) {
				t.Helper()
				if v.started == tc.isOff || !v.exists(folder+"/previous") || v.read(dataFolder+"/dashboard.db") != data {
					t.Errorf("%s: started %v, data %q", when, v.started, v.read(dataFolder+"/dashboard.db"))
				}
			}
			check("after the first try", "old data")
			want := "old data"
			if !tc.isOff {
				want = "three weeks of changes"
				v.write(dataFolder+"/dashboard.db", want)
			}
			v.started = true // systemd has it on its list at every start of the VPS
			if err := v.recover(t.Context()); err == nil {
				t.Error("the second try has no error")
			}
			check("after the second try", want)
			tc.unblock(v)
			v.started = true
			if err := v.recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := v.state(); got != strings.Replace(allOld, "old data", want, 1) || !v.started || v.exists(folder+"/previous") {
				t.Errorf("in the end: started %v, %s", v.started, got)
			}
		})
	}
}

// A dashboard that runs while its old data still waits would lose everything with the next try.
func TestNoDashboardRunsBeforeItsDataIsBack(t *testing.T) {
	key := owner(t)
	content := archive(t, map[string]string{"install.sh": "x"})
	v := newVPS(t, releaseOf(newVersion, content), content, key)
	v.works = func(context.Context, string) error { panic(powerCut{}) }
	v.survives(func() error { return v.apply(t.Context(), newVersion) })
	files, away := v.previous("files"), v.folder("away")
	if err := os.Rename(files, away); err != nil { // stands for a disk that cannot be read
		t.Fatal(err)
	}
	if err := v.recover(t.Context()); err == nil || v.started || !exists(v.previous("data")) {
		t.Errorf("%v, started %v", err, v.started)
	}
	if err := os.Rename(away, files); err != nil {
		t.Fatal(err)
	}
	if err := v.recover(t.Context()); err != nil || v.state() != allOld || !v.started {
		t.Errorf("the next try: %v, %s", err, v.state())
	}
}

// A dashboard that still runs would go on writing to the data that was just put back, and the next try would leave that
// to the old program.
func TestUndoTouchesNothingUnderARunningDashboard(t *testing.T) {
	key := owner(t)
	content := archive(t, map[string]string{"install.sh": "x"})
	for name, tc := range map[string]struct {
		state    string // that systemd tells about the dashboard, "" when it does not answer
		mutedFor time.Duration
		isStuck  bool
	}{
		"systemd is away":                  {"", time.Hour, true},
		"the dashboard goes on":            {"active", time.Hour, true},
		"the dashboard starts again":       {"activating", time.Hour, true},
		"systemd was only busy":            {"", time.Minute, false},
		"the new unit cannot be loaded":    {"inactive", time.Hour, false},
		"the dashboard was killed instead": {"failed", time.Hour, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { // its clock does not really wait
				v := newVPS(t, releaseOf(newVersion, content), content, key)
				v.patience = stopsWithin
				var muted time.Time // until then
				run := v.run
				v.run = func(ctx context.Context, name string, args ...string) (string, error) {
					if time.Now().Before(muted) {
						switch {
						case args[0] == "show" && tc.state != "":
							return "ActiveState=" + tc.state + "\n", nil
						case args[0] == "show", args[0] == "stop" && args[1] == dashboardUnit, args[0] == "daemon-reload" && tc.state == "":
							return "", errors.New("Connection timed out")
						}
					}
					return run(ctx, name, args...)
				}
				v.works = func(context.Context, string) error {
					muted = time.Now().Add(tc.mutedFor)
					return errors.New("it is broken")
				}
				err := v.apply(t.Context(), newVersion)
				if !tc.isStuck {
					if err != nil || v.state() != allOld || !v.started || v.exists(folder+"/previous") {
						t.Errorf("%v, started %v, %s", err, v.started, v.state())
					}
					return
				}
				// Then once more, as systemd does after a failure.
				for _, try := range []func() error{func() error { return err }, func() error { return v.recover(t.Context()) }} {
					if err := try(); err == nil || v.state() != allNew || !v.started || !exists(v.previous("data")) {
						t.Fatalf("%v, started %v, %s", err, v.started, v.state())
					}
					s, err := readStatus(v.folder())
					if err != nil || s.Stage != Undone || strings.Count(s.Error, "could not be stopped") != 1 || !strings.HasPrefix(s.Error, "it is broken. ") {
						t.Errorf("%+v, %v", s, err)
					}
				}
				v.write(dataFolder+"/dashboard.db", "data that only the new version understands")
				muted = time.Time{}
				if err := v.recover(t.Context()); err != nil || v.state() != allOld || !v.started || v.exists(folder+"/previous") {
					t.Errorf("the next start: %v, started %v, %s", err, v.started, v.state())
				}
				if s, err := readStatus(v.folder()); err != nil || s.Error != "it is broken" {
					t.Errorf("still warns: %+v, %v", s, err)
				}
			})
		})
	}
}

func (v *vps) exists(path string) bool { return exists(v.path(path)) }
