package schedule

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestNext(t *testing.T) {
	const layout = "2006-01-02 15:04 MST"
	for _, c := range []struct {
		cron, zone, after string
		want              []string
	}{
		{"*/15 * * * *", "", "2027-01-01 10:07", []string{"2027-01-01 10:15 UTC", "2027-01-01 10:30 UTC"}},
		{"0 3 * * *", "", "2027-01-01 03:00", []string{"2027-01-02 03:00 UTC"}},
		{"0 3 * * *", "Asia/Ho_Chi_Minh", "2027-01-01 00:00", []string{"2027-01-01 03:00 +07"}},
		{"30 8-9 * * mon-fri", "", "2027-01-01 08:30", []string{"2027-01-01 09:30 UTC", "2027-01-04 08:30 UTC"}},
		{"0 0 29 2 *", "", "2027-01-01 00:00", []string{"2028-02-29 00:00 UTC", "2032-02-29 00:00 UTC"}},
		{"0 0 13 * fri", "", "2027-01-02 00:00", []string{"2027-01-08 00:00 UTC", "2027-01-13 00:00 UTC"}}, // one of the two is enough
		{"0 0 * * 7", "", "2027-01-01 00:00", []string{"2027-01-03 00:00 UTC"}},
		{"0 0 * * 5-7", "", "2027-01-01 00:00", []string{"2027-01-02 00:00 UTC", "2027-01-03 00:00 UTC", "2027-01-08 00:00 UTC"}},
		{"5/20 0 1 Jan,JUL *", "", "2027-01-01 00:05", []string{"2027-01-01 00:25 UTC", "2027-01-01 00:45 UTC", "2027-07-01 00:05 UTC"}},
		{"@weekly", "", "2027-01-01 00:00", []string{"2027-01-03 00:00 UTC"}},
		{"59 23 31 12 *", "", "2027-12-31 23:59", []string{"2028-12-31 23:59 UTC"}},
		// The clocks go forward from 2:00 to 3:00, and back from 3:00 to 2:00.
		{"30 2 * * *", "Europe/Berlin", "2027-03-27 12:00", []string{"2027-03-28 03:30 CEST", "2027-03-29 02:30 CEST"}},
		{"0 2,3 * * *", "Europe/Berlin", "2027-03-27 12:00", []string{"2027-03-28 03:00 CEST", "2027-03-29 02:00 CEST"}},
		{"30 2 * * *", "Europe/Berlin", "2027-10-30 12:00", []string{"2027-10-31 02:30 CET", "2027-11-01 02:30 CET"}},
		{"30 * * * *", "Europe/Berlin", "2027-10-31 01:45", []string{"2027-10-31 02:30 CEST", "2027-10-31 02:30 CET", "2027-10-31 03:30 CET"}},
		{"*/30 * * * *", "Europe/Berlin", "2027-03-28 01:15", []string{"2027-03-28 01:30 CET", "2027-03-28 03:00 CEST"}},
		// Where the day itself begins at 1:00.
		{"0 * * * *", "Africa/Cairo", "2027-04-29 23:30", []string{"2027-04-30 01:00 EEST"}},
	} {
		e := Entry{Cron: c.cron, Zone: c.zone}
		_, zone, err := e.parse()
		if err != nil {
			t.Errorf("%s: %v", c.cron, err)
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", c.after, zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range c.want {
			if at = e.Next(at); at.Format(layout) != want {
				t.Errorf("%s in %s after %s: %s, want %s", c.cron, c.zone, c.after, at.Format(layout), want)
				break
			}
		}
	}
}

func TestWrongSchedules(t *testing.T) {
	for _, text := range []string{
		"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 13 * ", "* * * * 8", "-1 * * * *", "+1 * * * *", "5-1 * * * *", "*/0 * * * *",
		"*/99 * * * *", "a * * * *", "1, * * * *", ",1 * * * *", "1-2-3 * * * *", "1//2 * * * *", "* * * mon *", "0 0 31 2 *", "0 0 31 4,6 *", "@reboot", "99999999999999999999 * * * *",
	} {
		if _, err := Parse(text); err == nil {
			t.Errorf("%q is a schedule", text)
		}
	}
	for _, zone := range []string{"Nowhere/City", "../../etc/passwd", "Local", "/etc/passwd", "Europe/Berlin/", "UTC "} {
		if (Entry{Cron: "@daily", Zone: zone}).Check() == nil {
			t.Errorf("%q is a time zone", zone)
		}
	}
}

func TestLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		entries := []Entry{{"often", "* * * * *", ""}, {"slow", "*/2 * * * *", ""}, {"never", "broken", ""}}
		ran, skipped := map[string]int{}, map[string]int{}
		l := Loop{
			Entries: func() []Entry { mu.Lock(); defer mu.Unlock(); return slices.Clone(entries) },
			Run: func(ctx context.Context, key string) {
				mu.Lock()
				ran[key]++
				mu.Unlock()
				if key == "slow" {
					select {
					case <-ctx.Done():
					case <-time.After(3 * time.Minute):
					}
				}
			},
			Skipped: func(key string) { mu.Lock(); defer mu.Unlock(); skipped[key]++ },
		}
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { l.Start(ctx); close(ended) }()
		time.Sleep(10*time.Minute + time.Second)
		mu.Lock()
		if ran["often"] != 10 || ran["slow"] != 3 || skipped["slow"] != 2 || ran["never"] != 0 {
			t.Errorf("ran %v, skipped %v", ran, skipped)
		}
		entries = []Entry{{"often", "0 0 1 1 *", ""}, {"new", "11 0 * * *", ""}}
		mu.Unlock()
		time.Sleep(10 * time.Minute)
		mu.Lock()
		if ran["often"] != 10 || ran["new"] != 1 {
			t.Errorf("after a change: %v", ran)
		}
		mu.Unlock()
		cancel()
		<-ended
	})
}

// After a long sleep, and when the clock was wrong, it goes on from now.
func TestClockJumps(t *testing.T) {
	l := Loop{Entries: func() []Entry { return []Entry{{"a", "0 * * * *", ""}} }}
	plan := map[string]planned{}
	start := time.Date(2027, 1, 1, 0, 30, 0, 0, time.UTC)
	l.plan(plan, start)
	if due := l.due(plan, start.Add(30*time.Minute)); len(due) != 1 {
		t.Error("not at its time")
	}
	if due := l.due(plan, start.Add(5*time.Hour)); len(due) != 0 || !plan["a"].at.Equal(start.Add(5*time.Hour+30*time.Minute)) {
		t.Errorf("after a sleep: %v, next at %v", due, plan["a"].at)
	}
	l.due(plan, start.Add(-24*time.Hour))
	if want := start.Add(-24*time.Hour + 30*time.Minute); !plan["a"].at.Equal(want) {
		t.Errorf("next at %v, want %v", plan["a"].at, want)
	}
}
