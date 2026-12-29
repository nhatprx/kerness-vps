package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"vps-control/internal/unixtest"
)

var now = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addCPU(t *testing.T, s *Store, at time.Time, cpu float64) {
	t.Helper()
	if err := s.AddMetrics(Point{TS: at.UnixMilli(), CPU: &cpu}); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryAveragesBucketsAndLeavesGapsNull(t *testing.T) {
	s := open(t)
	bucket := now.Add(-10 * time.Minute)
	addCPU(t, s, bucket, 20)
	addCPU(t, s, bucket.Add(10*time.Second), 40)

	points, err := s.History("1h", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 120 {
		t.Fatalf("got %d points, want 120", len(points))
	}
	for i, p := range points {
		if want := now.Add(-time.Hour + time.Duration(i)*30*time.Second).UnixMilli(); p.TS != want {
			t.Fatalf("point %d has ts %d, want %d", i, p.TS, want)
		}
		if p.TS == bucket.UnixMilli() {
			if p.CPU == nil || *p.CPU != 30 {
				t.Errorf("cpu = %v, want the average 30", p.CPU)
			}
		} else if p.CPU != nil {
			t.Errorf("point %d is %v, want null", i, *p.CPU)
		}
		if p.Mem != nil {
			t.Errorf("point %d has memory that was never recorded", i)
		}
	}
	if _, err := s.History("1y", now); !errors.Is(err, ErrBadRange) {
		t.Errorf("unknown range: err = %v, want ErrBadRange", err)
	}
}

func TestSettingsAndTokenSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.Settings(); err != nil || v.CPUPercent == 0 || v.Sites == nil {
		t.Errorf("defaults = %+v, %v", v, err)
	}
	want := Settings{CPUPercent: 11, MemPercent: 22, DiskPercent: 33, SustainMinutes: 4, TelegramChatID: "-100", Sites: []string{"https://a.example"}}
	if err := errors.Join(s.SaveSettings(want), s.SetTelegramToken("1:a"), s.Close()); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Settings(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("settings = %+v, %v; want %+v", got, err, want)
	}
	if token, err := s.TelegramToken(); err != nil || token != "1:a" {
		t.Errorf("token = %q, %v", token, err)
	}
}

func TestDatabaseFilesArePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, file := range []string{path, path + "-wal"} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if !unixtest.HasMode(info, 0o600) {
			t.Errorf("%s: mode = %v, want 600", filepath.Base(file), info.Mode())
		}
	}
}

func TestPrune(t *testing.T) {
	s := open(t)
	addCPU(t, s, now.AddDate(0, 0, -9), 1)
	addCPU(t, s, now.AddDate(0, 0, -7), 2)
	old, err := s.AddEvent(Action, "lan", "old", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE events SET ts = ? WHERE id = ?`, now.AddDate(0, 0, -91).UnixMilli(), old.ID); err != nil {
		t.Fatal(err)
	}
	recent, err := s.AddEvent(Alert, "", "recent", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(now); err != nil {
		t.Fatal(err)
	}
	var metrics int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM metrics`).Scan(&metrics); err != nil || metrics != 1 {
		t.Errorf("%d metrics left (%v), want 1", metrics, err)
	}
	if events, err := s.Events(); err != nil || !reflect.DeepEqual(events, []Event{recent}) {
		t.Errorf("events = %+v, %v; want only %+v", events, err, recent)
	}
}

// A database from before there were members gets the new column, and only once.
func TestOldEventsAreKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE events (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL, ok INTEGER NOT NULL);
		INSERT INTO events (ts, kind, message, ok) VALUES (1, 'action', 'old', 1)`)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if events, err := s.Events(); err != nil || !reflect.DeepEqual(events, []Event{{ID: 1, TS: 1, Kind: Action, Message: "old", OK: true}}) {
			t.Errorf("events = %+v, %v", events, err)
		}
		s.Close()
	}
}

func TestImportTakesOnlyWhatFitsAnotherVPS(t *testing.T) {
	dir := t.TempDir()
	old, err1 := Open(filepath.Join(dir, "old.db"))
	now, err2 := Open(filepath.Join(dir, "now.db"))
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	defer now.Close()
	copied := filepath.Join(dir, "copy.db")
	if err := errors.Join(old.SetTelegramToken("1:old"), old.SetPeople([]string{"old"}), old.SetBackups("old"), old.SetHost("old"),
		now.SetTelegramToken("2:now"), now.SetPeople([]string{"now"}), now.SetBackups("now"),
		old.SaveCopy(copied), now.Import(copied)); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(copied); err != nil || !unixtest.HasMode(info, 0o600) {
		t.Errorf("the copy: %v, %v", info, err)
	}
	var people []string
	var place, host string
	token, err := now.TelegramToken()
	if err := errors.Join(err, now.People(&people), now.Backups(&place), now.Host(&host)); err != nil {
		t.Fatal(err)
	}
	if token != "1:old" || people[0] != "now" || place != "now" || host != "" {
		t.Errorf("token %q, people %v, place %q, host %q", token, people, place, host)
	}
	if now.Import(filepath.Join(dir, "missing.db")) == nil {
		t.Error("imported a missing file")
	}
	if err := now.BackupsIn(copied, &place); err != nil || place != "old" {
		t.Errorf("the backups in the copy: %q, %v", place, err)
	}
	if now.BackupsIn(filepath.Join(dir, "missing.db"), &place) == nil {
		t.Error("read a missing file")
	}
}
