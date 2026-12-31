package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"vps-control/internal/store"
	"vps-control/internal/system"
)

func TestAlertSteps(t *testing.T) {
	start := time.Unix(1000, 0)
	a := newAlerts()
	for i, step := range []struct {
		after   time.Duration
		bad     bool
		message string
		want    change
		text    string
	}{
		{0, false, "a", unchanged, ""},
		{0, true, "a", unchanged, ""},
		{59 * time.Second, true, "a", unchanged, ""},
		{time.Minute, true, "first", fired, "first"},
		{2 * time.Minute, true, "second", unchanged, ""},
		{3 * time.Minute, false, "third", recovered, "Resolved: first"}, // names what was announced
		{4 * time.Minute, false, "a", unchanged, ""},
		{5 * time.Minute, true, "again", unchanged, ""}, // the hold time starts over
		{5*time.Minute + 30*time.Second, false, "a", unchanged, ""},
		{6 * time.Minute, true, "again", unchanged, ""},
		{6*time.Minute + 59*time.Second, true, "again", unchanged, ""},
		{7 * time.Minute, true, "again", fired, "again"},
	} {
		got, text := a.check("k", step.bad, time.Minute, step.message, start.Add(step.after))
		if got != step.want || text != step.text {
			t.Errorf("step %d: %v %q, want %v %q", i, got, text, step.want, step.text)
		}
	}
}

func TestAlertRetainAndActive(t *testing.T) {
	a := newAlerts()
	for key, message := range map[string]string{"site:a": "2", "site:b": "1", "container:a": "3", "cpu": "0"} {
		a.check(key, true, 0, message, time.Now())
	}
	a.check("waiting", true, time.Hour, "not yet", time.Now())
	if got := a.active(); !slices.Equal(got, []string{"0", "1", "2", "3"}) {
		t.Errorf("active = %v", got)
	}
	a.retain("site:", map[string]bool{"b": true})
	if got := a.active(); !slices.Equal(got, []string{"0", "1", "3"}) {
		t.Errorf("after retain: %v", got)
	}
	if what, _ := a.check("site:a", false, 0, "", time.Now()); what != unchanged {
		t.Error("a dropped alert announced a recovery")
	}
}

// web makes every request of the default client go to answer.
func web(t *testing.T, answer roundTrip) {
	old := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	http.DefaultClient.Transport = answer
}

func respond(status int) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestProbe(t *testing.T) {
	for _, tc := range []struct {
		status int
		ok     bool
	}{{200, true}, {204, true}, {399, true}, {400, false}, {404, false}, {500, false}} {
		web(t, func(*http.Request) (*http.Response, error) { return respond(tc.status) })
		site, reason := probe(t.Context(), "http://shop.example")
		if *site.OK != tc.ok || site.Status == nil || *site.Status != tc.status || site.LatencyMS == nil || site.Error != nil || reason == "" {
			t.Errorf("status %d: ok = %v, %+v, %q", tc.status, *site.OK, site, reason)
		}
	}
}

func TestProbeFailureDoesNotRepeatTheAddress(t *testing.T) {
	web(t, func(*http.Request) (*http.Response, error) { return nil, errors.New("network down") })
	for address, want := range map[string]string{
		"http://shop.example/?key=1": "network down",
		"http://bad host/":           "invalid character",
	} {
		site, reason := probe(t.Context(), address)
		if *site.OK || site.Status != nil || site.Error == nil || *site.Error != reason || !strings.Contains(reason, want) {
			t.Errorf("%s: %+v, %q", address, site, reason)
		}
		if strings.Contains(reason, "key=1") {
			t.Errorf("the reason repeats the address: %q", reason)
		}
	}
}

func TestSnapshotFollowsTheListOfSites(t *testing.T) {
	web(t, func(*http.Request) (*http.Response, error) { return respond(200) })
	st := openStore(t)
	m := New("box", st, &fakeMachine{}, noWindows{})
	save := func(sites ...string) {
		t.Helper()
		if err := st.SaveSettings(store.Settings{Sites: sites}); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() Snapshot {
		t.Helper()
		s, err := m.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	updates, cancel := m.Subscribe()
	defer cancel()
	save("http://b", "http://a")
	if s := snapshot(); len(s.Sites) != 2 || s.Sites[0].URL != "http://b" || s.Sites[0].OK != nil {
		t.Errorf("before a check: %+v", s.Sites)
	}
	m.CheckSites(t.Context())
	select {
	case <-updates:
	default:
		t.Error("subscribers were not told")
	}
	if s := snapshot(); len(s.Sites) != 2 || s.Sites[1].OK == nil || !*s.Sites[1].OK || s.VMName != "box" {
		t.Errorf("after a check: %+v", s)
	}
	save("http://a")
	m.CheckSites(t.Context())
	save("http://a", "http://b")
	if s := snapshot(); s.Sites[1].OK != nil {
		t.Error("kept the old result of a removed site")
	}
}

func TestPollThresholds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		metrics system.Metrics
		want    []string
	}{
		{"calm", system.Metrics{CPU: 79.9, MemUsed: 69, MemTotal: 100}, nil},
		{"cpu at the limit", system.Metrics{CPU: 80}, []string{"VPS CPU above 80%"}},
		{"memory at the limit", system.Metrics{MemUsed: 70, MemTotal: 100}, []string{"VPS RAM above 70%"}},
		{"a full disk waits a minute", system.Metrics{DiskUsed: 100, DiskTotal: 100}, nil},
	} {
		synctest.Test(t, func(t *testing.T) {
			st := openStore(t)
			if err := st.SaveSettings(store.Settings{CPUPercent: 80, MemPercent: 70, DiskPercent: 60}); err != nil {
				t.Fatal(err)
			}
			m := New("vps", st, &fakeMachine{metrics: tc.metrics}, noWindows{})
			m.poll(context.Background())
			synctest.Wait()
			if got := m.alerts.active(); !slices.Equal(got, tc.want) {
				t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// Hyper-V gives the VPS memory in small steps. That is no reason for an alert, but a computer that has none left is.
func TestMemoryAlert(t *testing.T) {
	const gb = 1 << 30
	const growing, out = "gets no more", "runs out of RAM"
	for _, tc := range []struct {
		name    string
		metrics system.Metrics
		after   time.Duration
		want    string
	}{
		{"has its usual reserve", system.Metrics{MemUsed: 85 * gb / 10, MemTotal: 10 * gb, MemCeiling: 16 * gb}, time.Hour, ""},
		{"gets the next part in a moment", system.Metrics{MemUsed: 97 * gb / 10, MemTotal: 10 * gb, MemCeiling: 16 * gb}, 2 * time.Minute, ""},
		{"gets nothing", system.Metrics{MemUsed: 97 * gb / 10, MemTotal: 10 * gb, MemCeiling: 16 * gb}, 6 * time.Minute, growing},
		{"has all that it can have", system.Metrics{MemUsed: 14 * gb, MemTotal: 16*gb - gb/4, MemCeiling: 16 * gb}, 6 * time.Minute, "VPS RAM above 80%"},
		{"swap is full too", system.Metrics{MemUsed: 9 * gb, MemTotal: 10 * gb, MemCeiling: 16 * gb, SwapUsed: 9, SwapTotal: 10}, 2 * time.Minute, out},
		{"old data in swap is no harm", system.Metrics{MemUsed: 3 * gb, MemTotal: 10 * gb, SwapUsed: 9, SwapTotal: 10}, time.Hour, ""},
		{"programs wait", system.Metrics{MemUsed: 3 * gb, MemTotal: 10 * gb, MemWaiting: 20}, 2 * time.Minute, out},
	} {
		synctest.Test(t, func(t *testing.T) {
			m := New("vps", openStore(t), &fakeMachine{}, noWindows{})
			for range tc.after/pollEvery + 1 {
				m.checkMemory(tc.metrics, 80, 5*time.Minute)
				time.Sleep(pollEvery)
			}
			synctest.Wait()
			got := strings.Join(m.alerts.active(), "|")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) || strings.Contains(got, "|") {
				t.Errorf("%s: %q", tc.name, got)
			}
		})
	}
}

func TestSendTelegram(t *testing.T) {
	st := openStore(t)
	if err := errors.Join(st.SetTelegramToken("123:abc"), st.SaveSettings(store.Settings{TelegramChatID: "42"})); err != nil {
		t.Fatal(err)
	}
	m := New("vps", st, &fakeMachine{}, noWindows{})
	for _, status := range []int{200, 401} {
		var address string
		var sent map[string]string
		web(t, func(r *http.Request) (*http.Response, error) {
			address = r.URL.String()
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			return respond(status)
		})
		err := m.SendTelegram(t.Context(), "hi")
		if (err == nil) != (status == 200) || (err != nil && (!strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "abc"))) {
			t.Errorf("status %d: %v", status, err)
		}
		if address != "https://api.telegram.org/bot123:abc/sendMessage" || sent["chat_id"] != "42" || sent["text"] != "hi" {
			t.Errorf("sent %v to %s", sent, address)
		}
	}
}
