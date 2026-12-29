package dyndns

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
)

type memory struct{ raw []byte }

func (m *memory) DynDNS(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetDynDNS(v any) (err error) { m.raw, err = json.Marshal(v); return err }

type network struct{ list string }

func (n *network) Endpoint() string           { return n.list }
func (n *network) SetEndpoint(s string) error { n.list = s; return nil }

// connection stands for cloudflare.Connection.
type connection struct {
	client cloudflare.Client
	err    error
}

func (c *connection) Client(context.Context) (cloudflare.Client, error) { return c.client, c.err }

type fixture struct {
	*Updater
	t          *testing.T
	cloud      *cloudflaretest.Cloud
	connection *connection
	network    *network
	store      *memory
	trace      string
	notices    []string

	mu sync.Mutex
	ip string
}

var website = cloudflaretest.Record{Zone: "z1", Type: "CNAME", Name: "www.example.com", Content: "x"}

// setup is a VPS at home, with a website at Cloudflare that is not from here.
func setup(t *testing.T) *fixture {
	cloud := cloudflaretest.New(t)
	cloud.AddRecord(website)
	return at(t, cloud)
}

// at is another VPS with the same Cloudflare.
func at(t *testing.T, cloud *cloudflaretest.Cloud) *fixture {
	f := &fixture{t: t, cloud: cloud, network: &network{"203.0.113.5:51820, 100.64.0.9:51820"}, store: &memory{}, ip: "203.0.113.5"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		io.WriteString(w, "fl=1\nip="+f.ip+"\nts=1\n")
	}))
	t.Cleanup(srv.Close)
	f.trace = srv.URL
	f.connection = &connection{client: cloudflare.Client{API: cloud.URL, Token: cloud.Token("zone.read dns.write")}}
	f.open()
	return f
}

// open is a start of the dashboard.
func (f *fixture) open() {
	f.t.Helper()
	var err error
	if f.Updater, err = New(f.store, f.connection, f.network, func(m string, _ bool) { f.notices = append(f.notices, m) }); err != nil {
		f.t.Fatal(err)
	}
	f.Updater.trace = f.trace
}

func (f *fixture) moveTo(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ip = ip
}

func (f *fixture) configure(name string) {
	f.t.Helper()
	if err := f.Configure(f.t.Context(), name, false); err != nil {
		f.t.Fatal(err)
	}
}

// record is the last one.
func (f *fixture) record() cloudflaretest.Record {
	list := f.cloud.Records()
	return list[len(list)-1]
}

func TestFollowsTheAddress(t *testing.T) {
	f := setup(t)
	f.configure("vps.example.com")
	if want := "vps.example.com:51820, 100.64.0.9:51820"; f.network.list != want {
		t.Errorf("addresses %q, want %q", f.network.list, want)
	}
	if r := f.record(); r.Content != "203.0.113.5" || r.Proxied || r.Type != "A" || r.Name != "vps.example.com" || !strings.HasPrefix(r.Comment, cloudflare.Mark+" ") || len(r.Comment) != len(cloudflare.Mark)+9 {
		t.Errorf("record %+v", r)
	}
	before := f.cloud.Total()
	f.update(t.Context())
	if f.cloud.Total() != before {
		t.Error("asked Cloudflare again for the same address")
	}
	f.moveTo("198.51.100.7")
	f.update(t.Context())
	if r := f.record(); r.Content != "198.51.100.7" || len(f.notices) != 1 || len(f.cloud.Records()) != 2 {
		t.Errorf("after a change: %+v, notices %q", f.cloud.Records(), f.notices)
	}

	// After a restart it goes on by itself, and a failure is reported once.
	f.open()
	f.Updater.trace = "http://127.0.0.1:1/"
	f.update(t.Context())
	f.update(t.Context())
	if s := f.State(); s.Error == nil || len(f.notices) != 2 {
		t.Errorf("state %+v, notices %q", s, f.notices)
	}
	f.Updater.trace = f.trace
	f.update(t.Context())
	if s := f.State(); s.Error != nil || s.IP != "198.51.100.7" {
		t.Errorf("state %+v", s)
	}
}

func TestRefusals(t *testing.T) {
	f := setup(t)
	before := f.network.list
	for _, name := range []string{
		"www.example.com", // the owner's website
		"vps.example.org", // another domain
		"example", "a/b.example.com",
	} {
		for _, takeOver := range []bool{false, true} {
			err := f.Configure(t.Context(), name, takeOver)
			if !errors.As(err, new(cloudflare.InputError)) {
				t.Errorf("%q: %v", name, err)
			}
		}
	}
	f.connection.client.Token = "wrong"
	if err := f.Configure(t.Context(), "vps.example.com", true); err == nil || strings.Contains(err.Error(), "wrong token") {
		t.Errorf("wrong token: %v", err)
	}
	f.connection.err = cloudflare.ErrNotConnected
	if err := f.Configure(t.Context(), "vps.example.com", true); err != cloudflare.ErrNotConnected {
		t.Errorf("without Cloudflare: %v", err)
	}
	if len(f.cloud.Records()) != 1 || f.network.list != before || f.State().Name != "" {
		t.Errorf("a refused request changed something: %+v, %q, %+v", f.cloud.Records(), f.network.list, f.State())
	}
}

func TestTwoVPSsDoNotTakeEachOthersName(t *testing.T) {
	home := setup(t)
	home.configure("vps.example.com")
	trial := at(t, home.cloud)
	trial.moveTo("198.51.100.7")
	var other cloudflare.OtherVPSError
	if err := trial.Configure(t.Context(), "vps.example.com", false); !errors.As(err, &other) || home.record().Content != "203.0.113.5" || trial.State().Name != "" {
		t.Errorf("%v, %+v", err, home.record())
	}

	// The owner wants that, and then the first one does not take it back.
	if err := trial.Configure(t.Context(), "vps.example.com", true); err != nil {
		t.Fatal(err)
	}
	home.moveTo("192.0.2.44")
	home.update(t.Context())
	home.update(t.Context())
	if r := home.record(); r.Content != "198.51.100.7" || len(home.cloud.Records()) != 2 || len(home.notices) != 1 || !strings.Contains(home.notices[0], "on another VPS") {
		t.Errorf("records %+v, notices %q", home.cloud.Records(), home.notices)
	}

	// The mark of the domains is the same everywhere, so it does not say that a record is ours.
	home.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "old.example.com", Content: "192.0.2.1", Comment: cloudflare.Mark})
	home.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "CNAME", Name: "shop.example.com", Content: "t1.cfargotunnel.com", Comment: cloudflare.Mark})
	if err := home.Configure(t.Context(), "old.example.com", false); !errors.As(err, &other) {
		t.Errorf("a record without a number: %v", err)
	}
	if err := home.Configure(t.Context(), "shop.example.com", true); err == nil || errors.As(err, &other) {
		t.Errorf("a record of the domains: %v", err)
	}
	home.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "old.example.com", Content: "192.0.2.2", Comment: cloudflare.Mark})
	if err := home.Configure(t.Context(), "old.example.com", true); err == nil || errors.As(err, &other) {
		t.Errorf("two records: %v", err)
	}
}

func TestTheMarkSurvivesTurningOff(t *testing.T) {
	f := setup(t)
	f.configure("vps.example.com")
	f.configure("")
	if s := f.State(); s.Name != "" || len(f.cloud.Records()) != 2 || f.network.list != "vps.example.com:51820, 100.64.0.9:51820" {
		t.Errorf("after turning off: %+v, %+v, %q", s, f.cloud.Records(), f.network.list)
	}
	f.open()
	f.configure("vps.example.com") // its own record, not that of another VPS
	if left, err := f.Disconnect(t.Context(), false); left != "" || err != nil || f.State().Name != "" || len(f.cloud.Records()) != 2 {
		t.Errorf("%q, %v, %+v", left, err, f.cloud.Records())
	}
	f.store.raw = []byte(`{"name":""}`) // a backup from before the first time
	if err := f.Reload(); err != nil {
		t.Fatal(err)
	}
	f.configure("vps.example.com")
}

// The mark is on the disk before the first record has it, or a crash would make that the record of a stranger.
func TestTheMarkIsSavedFirst(t *testing.T) {
	f := setup(t)
	f.cloud.Fail("/zones/z1/dns_records", cloudflaretest.Fault{}, cloudflaretest.Fault{Lost: true})
	if err := f.Configure(t.Context(), "vps.example.com", false); err == nil || len(f.cloud.Records()) != 2 {
		t.Errorf("%v, %+v", err, f.cloud.Records())
	}
	f.open()
	f.configure("vps.example.com")
}

func TestTheNameKeepsThePort(t *testing.T) {
	for before, want := range map[string]string{
		"203.0.113.5:443":                            "vps.example.com:443",
		"100.64.0.9:51820, 203.0.113.5:443":          "vps.example.com:443, 100.64.0.9:51820",
		"vps.example.com:443":                        "vps.example.com:443",
		"vps.example.com:51820, 203.0.113.5:51820":   "vps.example.com:51820",
		"vps.example.com:443, 203.0.113.5:51820":     "vps.example.com:443, vps.example.com:51820",
		"198.51.100.7:51820, home.example.org:51820": "vps.example.com, 198.51.100.7:51820, home.example.org:51820",
		"": "vps.example.com",
	} {
		f := setup(t)
		f.network.list = before
		if f.configure("vps.example.com"); f.network.list != want {
			t.Errorf("%q became %q, want %q", before, f.network.list, want)
		}
	}
}

func TestALostAnswerIsCheckedAgain(t *testing.T) {
	f := setup(t)
	f.configure("vps.example.com")
	home := f.ip
	f.moveTo("198.51.100.7")
	f.cloud.Fail("/zones/z1/dns_records/"+f.record().ID, cloudflaretest.Fault{Lost: true})
	f.update(t.Context())
	if f.State().Error == nil || f.record().Content == home {
		t.Error("no word about the failure")
	}
	f.moveTo(home) // the line goes back to the address from before
	f.update(t.Context())
	if r := f.record(); r.Content != home || f.State().Error != nil {
		t.Errorf("the name leads to %s, but home is %s", r.Content, home)
	}
}

// The owner hears that from the connection itself.
func TestAnEndedConnectionIsNotReportedAgain(t *testing.T) {
	f := setup(t)
	f.configure("vps.example.com")
	f.moveTo("198.51.100.7")
	for _, err := range []error{cloudflare.ErrEnded, cloudflare.ErrNotConnected, cloudflare.ErrPaused} {
		f.connection.err = err
		f.update(t.Context())
		if s := f.State(); len(f.notices) != 0 || s.Error == nil || *s.Error != err.Error() {
			t.Errorf("%v: state %+v, notices %q", err, s, f.notices)
		}
	}
	f.connection.err = nil
	f.update(t.Context())
	if f.record().Content != "198.51.100.7" || f.State().Error != nil {
		t.Errorf("after connecting again: %+v, %+v", f.record(), f.State())
	}
}

func TestRefreshLooksNow(t *testing.T) {
	f := setup(t)
	f.configure("vps.example.com")
	if err := f.connection.client.Delete(t.Context(), "z1", f.record().ID); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); f.Run(ctx) }()
	f.Refresh()
	for deadline := time.Now().Add(10 * time.Second); len(f.cloud.Records()) != 2 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-ended
	if len(f.cloud.Records()) != 2 {
		t.Error("the record did not come back")
	}
}

func TestAnotherAccount(t *testing.T) {
	f := setup(t)
	zones := []cloudflare.Zone{{Name: "example.org"}}
	if err := f.Accepts(t.Context(), cloudflare.Client{}, zones); err != nil {
		t.Errorf("while it is off: %v", err)
	}
	f.configure("vps.example.com")
	if err := f.Accepts(t.Context(), cloudflare.Client{}, zones); err == nil || !strings.Contains(err.Error(), "vps.example.com") {
		t.Errorf("%v", err)
	}
	if err := f.Accepts(t.Context(), cloudflare.Client{}, append(zones, cloudflare.Zone{Name: "example.com"})); err != nil {
		t.Errorf("%v", err)
	}
}

func TestDisconnectRemovesTheRecords(t *testing.T) {
	f := setup(t)
	f.configure("old.example.com") // stays when the name changes
	f.configure("vps.example.com")
	home := at(t, f.cloud)
	home.configure("home.example.com")
	f.network.list = "vps.example.com:443, old.example.com:443, 100.64.0.9:51820"
	left, err := f.Disconnect(t.Context(), true)
	var names []string
	for _, r := range f.cloud.Records() {
		names = append(names, r.Name)
	}
	if err != nil || left != "" || !reflect.DeepEqual(names, []string{"www.example.com", "home.example.com"}) || f.State().Name != "" {
		t.Errorf("%q, %v, %v", left, err, names)
	}
	// The name leads nowhere now, so the devices have to know the address itself.
	if want := "203.0.113.5:443, old.example.com:443, 100.64.0.9:51820"; f.network.list != want {
		t.Errorf("addresses %q, want %q", f.network.list, want)
	}

	// It never was on here.
	never := at(t, f.cloud)
	never.connection.err = cloudflare.ErrNotConnected
	if left, err := never.Disconnect(t.Context(), true); left != "" || err != nil {
		t.Errorf("%q, %v", left, err)
	}
}

func TestDisconnectNamesWhatStays(t *testing.T) {
	for name, breaks := range map[string]func(f *fixture){
		"Cloudflare is away":   func(f *fixture) { f.cloud.SetDown(true) },
		"the connection ended": func(f *fixture) { f.connection.err = cloudflare.ErrEnded },
		"the records only":     func(f *fixture) { f.cloud.Fail("/zones/z1/dns_records", cloudflaretest.Fault{Status: 500}) },
		"deleting only": func(f *fixture) {
			f.cloud.Fail("/zones/z1/dns_records/"+f.record().ID, cloudflaretest.Fault{Status: 500})
		},
	} {
		f := setup(t)
		f.configure("vps.example.com")
		breaks(f)
		if left, err := f.Disconnect(t.Context(), true); err != nil || !strings.HasSuffix(left, ": vps.example.com") || f.State().Name != "" {
			t.Errorf("%s: %q, %v", name, left, err)
		}
	}
	f := setup(t)
	f.configure("vps.example.com")
	mark := f.record().Comment
	f.configure("")
	f.cloud.SetDown(true)
	if left, err := f.Disconnect(t.Context(), true); err != nil || !strings.Contains(left, mark) {
		t.Errorf("turned off before: %q, %v", left, err)
	}
}

func TestWithoutName(t *testing.T) {
	f := setup(t)
	f.network.list = "vps.example.com, 100.64.0.9:51820"
	f.configure("vps.example.com")
	f.network.list = "vps.example.com, 203.0.113.5, vps.example.com:443"
	if _, err := f.Disconnect(t.Context(), true); err != nil || f.network.list != "203.0.113.5, 203.0.113.5:443" {
		t.Errorf("%q, %v", f.network.list, err)
	}
}

// The backup of another VPS brings its own mark, but the record of this one is still there.
func TestDisconnectAfterARestoreWithAnotherMark(t *testing.T) {
	f := setup(t)
	f.configure("vps.example.com")
	f.store.raw = []byte(`{"name":"","mark":"vps-control 0a1b2c3d"}`)
	if err := f.Reload(); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.configure("vps.example.com") // no other VPS has it
	f.configure("")
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "old.example.com", Content: "203.0.113.5", Comment: f.settings.Old[0]})
	if left, err := f.Disconnect(t.Context(), true); left != "" || err != nil || len(f.cloud.Records()) != 1 {
		t.Errorf("%q, %v, %+v", left, err, f.cloud.Records())
	}
}
