package domains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/project"
	"vps-control/internal/system"
	"vps-control/internal/unixtest"
)

const allRights = "zone.read dns.write argotunnel.write"

type memory struct {
	raw    []byte
	failAt int // fails when it gets there, unless it is 0
	err    error
}

func (m *memory) Domains(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetDomains(v any) (err error) {
	if m.failAt--; m.failAt == 0 {
		return errors.New("disk full")
	}
	if m.err != nil {
		return m.err
	}
	m.raw, err = json.Marshal(v)
	return err
}

// connection stands for cloudflare.Connection.
type connection struct {
	client cloudflare.Client
	err    error
}

func (c *connection) Client(context.Context) (cloudflare.Client, error) { return c.client, c.err }

// fakeProjects knows shop and blog.
type fakeProjects struct {
	open map[string][]int
	err  error
}

func (f *fakeProjects) SetPorts(_ context.Context, name string, ports []int) error {
	if name == "" {
		return errors.New("asked for a project without a name")
	}
	if _, ok := f.open[name]; !ok {
		return project.ErrMissing
	}
	if f.err != nil {
		return f.err
	}
	f.open[name] = ports
	return nil
}

type fakeConnector struct {
	token   string
	err     error
	before  func() // something that happens elsewhere just before a start
	stopErr error
	doors   int // how often it was asked to open them
}

func (f *fakeConnector) Start(_ context.Context, token string) error {
	if f.before != nil {
		f.before()
	}
	if f.err == nil {
		f.token = token
	}
	return f.err
}
func (f *fakeConnector) OpenDoors(context.Context) error { f.doors++; return nil }
func (f *fakeConnector) Stop(context.Context) error {
	if f.stopErr == nil {
		f.token = ""
	}
	return f.stopErr
}

type fixture struct {
	*Manager
	t          *testing.T
	cloud      *cloudflaretest.Cloud
	connection *connection
	projects   *fakeProjects
	connector  *fakeConnector
	store      *memory
	alerts     []string
	events     []string
	here       []string // the names of all projects and sites
	answers    map[string]answer
}

// foreign is what is at Cloudflare already.
var foreign = []cloudflaretest.Record{
	{Zone: "z1", Type: "A", Name: "www.example.com", Content: "192.0.2.1"},
	{Zone: "z1", Type: "A", Name: "vps.example.com", Content: "192.0.2.2", Comment: cloudflare.Mark + " 0a1b2c3d"}, // from dyndns
	{Zone: "z1", Type: "CNAME", Name: "other.example.com", Content: "t2.cfargotunnel.com", Comment: cloudflare.Mark},
	{Zone: "z1", Type: "CNAME", Name: "theirs.example.com", Content: "t2.cfargotunnel.com", Comment: "by hand"},
	{Zone: "z1", Type: "MX", Name: "example.com", Content: "mail.example.com"},
}

// setup has example.com and example.net in one account, and example.org in another.
func setup(t *testing.T) *fixture {
	f := &fixture{t: t, cloud: cloudflaretest.New(t), projects: &fakeProjects{open: map[string][]int{"shop": nil, "blog": nil}}, connector: &fakeConnector{}, store: &memory{}}
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z1", Name: "example.com", Status: "active", Account: "a1"}, cloudflaretest.Zone{ID: "z2", Name: "example.net", Status: "active", Account: "a1"},
		cloudflaretest.Zone{ID: "z3", Name: "example.org", Status: "active", Account: "a2"}, cloudflaretest.Zone{ID: "z4", Name: "waiting.com", Status: "pending", Account: "a1"})
	for _, r := range foreign {
		f.cloud.AddRecord(r)
	}
	f.connection = &connection{client: cloudflare.Client{API: f.cloud.URL, Token: f.cloud.Token(allRights)}}
	f.open()
	return f
}

// open is a start of the dashboard.
func (f *fixture) open() {
	f.t.Helper()
	var err error
	f.Manager, err = New(f.store, f.connection, f.projects, f.connector, func(m string, ok bool) {
		if ok {
			f.events = append(f.events, m)
		} else {
			f.alerts = append(f.alerts, m)
		}
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.Names = func(context.Context) ([]string, error) { return f.here, nil }
	f.ask = func(_ context.Context, zone, name string) (answer, string) {
		if !strings.HasSuffix(name, zone) {
			f.t.Errorf("%s is not in %s", name, zone)
		}
		return f.answers[name], "missing"
	}
}

func (f *fixture) set(name, project string, port int) {
	f.t.Helper()
	f.setTo(Domain{Name: name, Project: project, Port: port})
}

func (f *fixture) setTo(d Domain) {
	f.t.Helper()
	if err := f.Set(f.t.Context(), d, false); err != nil {
		f.t.Fatalf("%s: %v", d.Name, err)
	}
}

// tunnel is the only one that is not deleted.
func (f *fixture) tunnel() cloudflaretest.Tunnel {
	f.t.Helper()
	live := slices.DeleteFunc(f.cloud.Tunnels(), func(t cloudflaretest.Tunnel) bool { return t.DeletedAt != nil })
	if len(live) != 1 {
		f.t.Fatalf("%d tunnels: %+v", len(live), live)
	}
	return live[0]
}

func (f *fixture) rules() []rule {
	f.t.Helper()
	var config struct {
		Ingress []rule `json:"ingress"`
	}
	if err := json.Unmarshal(f.tunnel().Config, &config); err != nil {
		f.t.Fatal(err)
	}
	return config.Ingress
}

// names lead to the tunnel.
func (f *fixture) names() (names []string) {
	f.t.Helper()
	tunnel := f.tunnel().ID
	for _, r := range f.cloud.Records() {
		if r.Content == tunnel+".cfargotunnel.com" {
			names = append(names, r.Name)
		}
	}
	slices.Sort(names)
	return names
}

// all records without their IDs.
func (f *fixture) records() (list []cloudflaretest.Record) {
	for _, r := range f.cloud.Records() {
		r.ID = ""
		list = append(list, r)
	}
	return list
}

func (f *fixture) isConnected() bool { return strings.HasPrefix(f.connector.token, "tunnel-") }

func TestDomainFromStartToEnd(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.set("example.com", "shop", 3000) // the domain itself, which also has a mail record
	f.set("blog.example.net", "blog", 80)
	want := []rule{{"shop.example.com", "unix:/var/lib/vps-control-web/shop.3000.sock"}, {"example.com", "unix:/var/lib/vps-control-web/shop.3000.sock"},
		{"blog.example.net", "unix:/var/lib/vps-control-web/blog.80.sock"}, {"", "http_status:404"}}
	if got := f.rules(); !reflect.DeepEqual(got, want) {
		t.Errorf("rules %v", got)
	}
	if got := f.names(); !slices.Equal(got, []string{"blog.example.net", "example.com", "shop.example.com"}) {
		t.Errorf("records %v", got)
	}
	for _, r := range f.cloud.Records() {
		if strings.HasPrefix(r.Content, f.tunnel().ID) && (!r.Proxied || r.Type != "CNAME" || r.Comment != cloudflare.Mark) {
			t.Errorf("record %+v", r)
		}
	}
	if !slices.Equal(f.projects.open["shop"], []int{3000}) || !f.isConnected() {
		t.Errorf("ports %v, connector %q", f.projects.open, f.connector.token)
	}

	f.set("shop.example.com", "shop", 4000)
	if !slices.Equal(f.projects.open["shop"], []int{4000, 3000}) || len(f.names()) != 3 {
		t.Errorf("ports %v, records %v", f.projects.open["shop"], f.names())
	}
	f.cloud.SetTunnels("healthy")
	f.check(t.Context())
	if s := f.State(); !s.Connected || s.Error != nil || len(s.Domains) != 3 {
		t.Errorf("state %+v", s)
	}
	state, _ := json.Marshal(f.State())
	for _, secret := range f.cloud.Secrets() {
		if strings.Contains(string(state), secret) || strings.Contains(string(f.store.raw), secret) {
			t.Errorf("a token got out: %s, %s", state, f.store.raw)
		}
	}

	delete(f.projects.open, "shop")
	if err := errors.Join(f.Remove(t.Context(), Domain{Name: "example.com", Project: "shop"}), f.RemoveAll(t.Context(), Domain{Project: "shop"})); err != nil {
		t.Fatal(err)
	}
	if left, err := f.Disconnect(t.Context()); err != nil || left != nil {
		t.Errorf("Disconnect: %q, %v", left, err)
	}
	if !reflect.DeepEqual(f.records(), foreign) || f.cloud.Tunnels()[0].DeletedAt == nil || f.connector.token != "" || len(f.projects.open["blog"]) != 0 ||
		len(f.State().Domains) != 0 || strings.Contains(string(f.store.raw), "example") {
		t.Errorf("left behind: %+v, %s", f.cloud.Records(), f.store.raw)
	}
}

func TestRefusals(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.setTo(Domain{Name: "agents.example.com", Pool: true})
	before := fmt.Sprint(f.records(), f.rules(), f.projects.open, f.State())
	for _, c := range []struct {
		d    Domain
		says string
	}{
		{Domain{Name: "www.example.com", Project: "shop", Port: 80}, "already used"},
		{Domain{Name: "vps.example.com", Project: "shop", Port: 80}, "already used"},
		{Domain{Name: "theirs.example.com", Project: "shop", Port: 80}, "already used"},
		{Domain{Name: "shop.example.com", Project: "blog", Port: 80}, "another instance"},
		{Domain{Name: "a.b.example.com", Project: "shop", Port: 80}, "Free HTTPS"},
		{Domain{Name: "a.example.org", Project: "shop", Port: 80}, "another Cloudflare account"},
		{Domain{Name: "a.waiting.com", Project: "shop", Port: 80}, "not active"},
		{Domain{Name: "a.unknown.com", Project: "shop", Port: 80}, "does not have the domain"},
		{Domain{Name: "a.example.com", Project: "shop", Port: 0}, "port"},
		{Domain{Name: "a.example.com", Project: "shop", Port: 65536}, "port"},
		{Domain{Name: "a.example.com"}, "port"},
		{Domain{Name: "a.example.com", Project: "missing", Port: 80}, "does not exist"},
		{Domain{Name: "*.example.com", Project: "shop", Port: 80}, "not valid"},
		{Domain{Name: "more.example.com", Pool: true}, "already has the name agents.example.com"},
	} {
		for _, takeOver := range []bool{false, true} {
			if err := f.Set(t.Context(), c.d, takeOver); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v: %v", c.d, err)
			}
		}
	}
	if after := fmt.Sprint(f.records(), f.rules(), f.projects.open, f.State()); after != before {
		t.Errorf("a refused request changed something:\n%s\n%s", before, after)
	}
	f.connection.err = cloudflare.ErrNotConnected
	if err := f.Set(t.Context(), Domain{Name: "a.example.com", Project: "shop", Port: 80}, false); !errors.Is(err, cloudflare.ErrNotConnected) {
		t.Errorf("without Cloudflare: %v", err)
	}
}

// Names of one kind must not be changed or removed as those of another, also when both have the same name here.
func TestKindsAreKeptApart(t *testing.T) {
	kinds := []Domain{{Project: "shop", Port: 3000}, {Site: "shop"}, {Storage: true}, {Pool: true}}
	sockets := []string{"/var/lib/vps-control-web/shop.3000.sock", "/var/lib/vps-control-web/sites/shop.sock", project.StorageSocket, "/run/vps-control-pool/share.sock"}
	f := setup(t)
	for i := range kinds {
		kinds[i].Name = fmt.Sprintf("n%d.example.com", i)
		f.setTo(kinds[i])
		if got := f.rules()[i]; got != (rule{kinds[i].Name, "unix:" + sockets[i]}) {
			t.Errorf("rule %v", got)
		}
	}
	for i, d := range kinds {
		for j, other := range append(kinds, Domain{Project: "blog", Port: 3000}, Domain{Site: "blog"}, Domain{}) {
			if i == j {
				continue
			}
			other.Name = d.Name
			if err := f.Remove(t.Context(), other); err == nil || !strings.Contains(err.Error(), d.Name+" does not lead to") {
				t.Errorf("%+v was removed as %+v: %v", d, other, err)
			}
			if err := f.Set(t.Context(), other, true); err == nil {
				t.Errorf("%+v was changed as %+v", d, other)
			}
		}
	}
	if err := f.RemoveAll(t.Context(), Domain{}); err != nil || len(f.State().Domains) != len(kinds) {
		t.Errorf("without saying of what: %v, %v", f.State().Domains, err)
	}
	for i, d := range kinds {
		if err := f.RemoveAll(t.Context(), d.target()); err != nil || !slices.Equal(f.State().Domains, kinds[i+1:]) || len(f.names()) != len(kinds)-i-1 || len(f.rules()) != len(kinds)-i {
			t.Errorf("without %+v: %v, %v, %v", d, f.State().Domains, f.names(), err)
		}
	}
	if len(f.projects.open["shop"]) != 0 {
		t.Errorf("ports %v", f.projects.open)
	}
}

func TestANameOfAnotherVPS(t *testing.T) {
	f := setup(t)
	d := Domain{Name: "other.example.com", Project: "shop", Port: 80}
	var other cloudflare.OtherVPSError
	if err := f.Set(t.Context(), d, false); !errors.As(err, &other) || len(f.State().Domains) != 0 || !reflect.DeepEqual(f.records(), foreign) {
		t.Errorf("without a word of the owner: %v, %+v", err, f.records())
	}
	if err := f.Set(t.Context(), d, true); err != nil || !slices.Equal(f.names(), []string{"other.example.com"}) || len(f.cloud.Records()) != len(foreign) {
		t.Errorf("%v, %+v", err, f.records())
	}
	// The mark alone does not say which one of two is meant.
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "CNAME", Name: "two.example.com", Content: "t2.cfargotunnel.com", Comment: cloudflare.Mark})
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "CNAME", Name: "two.example.com", Content: "t3.cfargotunnel.com", Comment: cloudflare.Mark})
	if err := f.Set(t.Context(), Domain{Name: "two.example.com", Project: "shop", Port: 80}, true); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("two records: %v", err)
	}
}

func TestARecordFromElsewhereJustNow(t *testing.T) {
	f := setup(t)
	f.connector.before = func() {
		f.connector.before = nil
		f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "shop.example.com", Content: "192.0.2.9"})
	}
	if err := f.Set(t.Context(), Domain{Name: "shop.example.com", Project: "shop", Port: 80}, true); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("%v", err)
	}
	if got := f.records(); got[len(got)-1].Content != "192.0.2.9" || len(f.State().Domains) != 0 {
		t.Errorf("changed a record of somebody else: %+v", got)
	}
}

func TestMissingRights(t *testing.T) {
	for right, scopes := range map[string]string{cloudflare.ZoneRight: "dns.write argotunnel.write", cloudflare.TunnelRight: "zone.read dns.write",
		cloudflare.DNSRight: "zone.read argotunnel.write"} {
		f := setup(t)
		f.connection.client.Token = f.cloud.Token(scopes)
		if err := f.Set(t.Context(), Domain{Name: "shop.example.com", Project: "shop", Port: 80}, false); err == nil || !strings.Contains(err.Error(), right) {
			t.Errorf("without %s: %v", right, err)
		}
		if len(f.State().Domains) != 0 {
			t.Errorf("without %s: the domain was kept", right)
		}
	}
}

func TestFailureIsUndone(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.connector.err = errors.New("no cloudflared")
	for _, d := range []Domain{{Name: "new.example.com", Project: "blog", Port: 80}, {Name: "shop.example.com", Project: "shop", Port: 4000}} {
		if err := f.Set(t.Context(), d, false); !errors.Is(err, f.connector.err) {
			t.Errorf("%v: %v", d, err)
		}
	}
	if s := f.State(); !reflect.DeepEqual(s.Domains, []Domain{{Name: "shop.example.com", Project: "shop", Port: 3000}}) || len(f.rules()) != 2 ||
		!slices.Equal(f.names(), []string{"shop.example.com"}) || len(f.projects.open["blog"]) != 0 || !slices.Equal(f.projects.open["shop"], []int{3000}) {
		t.Errorf("state %+v, rules %v, records %v, ports %v", s, f.rules(), f.names(), f.projects.open)
	}
}

func TestRemovalIsFinishedLater(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.cloud.SetDown(true)
	if err := f.Remove(t.Context(), Domain{Name: "shop.example.com", Project: "shop"}); err == nil {
		t.Error("no word about the failure")
	}
	if len(f.projects.open["shop"]) != 0 || len(f.State().Domains) != 0 {
		t.Error("the port stayed open")
	}
	// The dashboard restarts, and Cloudflare is back.
	f.cloud.SetDown(false)
	f.open()
	f.check(t.Context())
	if len(f.names()) != 0 || len(f.rules()) != 1 || len(f.settings.Leaving) != 0 {
		t.Errorf("records %v, rules %v", f.names(), f.rules())
	}
}

func TestLostConnectionIsReportedOnce(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.cloud.SetTunnels("down")
	f.check(t.Context())
	if s := f.State(); s.Error != nil || s.Connected {
		t.Errorf("too early: %+v", s)
	}
	for range 2 * toleratedFailures {
		f.check(t.Context())
	}
	if len(f.alerts) != 1 || f.State().Error == nil {
		t.Errorf("alerts %q", f.alerts)
	}
	f.cloud.SetTunnels("healthy")
	f.check(t.Context())
	if len(f.alerts) != 1 || !slices.Equal(f.events, []string{"Domains work again"}) || f.State().Error != nil {
		t.Errorf("alerts %q, events %q", f.alerts, f.events)
	}
}

// The owner hears that from the connection itself. The websites go on.
func TestAnEndedConnectionIsNotReportedAgain(t *testing.T) {
	for _, err := range []error{cloudflare.ErrEnded, cloudflare.ErrNotConnected, cloudflare.ErrPaused} {
		f := setup(t)
		f.set("shop.example.com", "shop", 3000)
		f.cloud.SetTunnels("healthy")
		f.check(t.Context())
		f.connection.err, f.checked = err, time.Time{}
		for range 2 * toleratedFailures {
			f.check(t.Context())
		}
		if s := f.State(); len(f.alerts) != 0 || s.Error != nil || !s.Connected || !f.isConnected() {
			t.Errorf("%v: alerts %q, state %+v", err, f.alerts, s)
		}
	}
}

func TestStorageDomainOutlivesProjects(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.setTo(Domain{Name: "files.example.com", Storage: true})
	if err := f.RemoveAll(t.Context(), Domain{Project: "shop"}); err != nil || !slices.Equal(f.names(), []string{"files.example.com"}) || len(f.rules()) != 2 {
		t.Errorf("%v, %v", f.names(), err)
	}
}

func TestAPortIsClosedAlsoWhenTheNameMovesOn(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.projects.err = errors.New("busy")
	if err := f.Remove(t.Context(), Domain{Name: "shop.example.com", Project: "shop"}); err == nil {
		t.Error("no word about the failure")
	}
	f.projects.err = nil
	f.set("shop.example.com", "blog", 80)
	f.check(t.Context())
	if len(f.projects.open["shop"]) != 0 || !slices.Equal(f.projects.open["blog"], []int{80}) || len(f.settings.Leaving) != 0 {
		t.Errorf("ports %v, leaving %v", f.projects.open, f.settings.Leaving)
	}
	if !slices.Equal(f.names(), []string{"shop.example.com"}) {
		t.Errorf("records %v", f.names())
	}
}

func TestTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), TokenFile)
	var did []string
	c := Cloudflared{Path: path, Program: os.Args[0], Act: func(_ context.Context, name string, verb system.Verb) error {
		did = append(did, string(verb)+" "+name)
		return nil
	}}
	for _, token := range []string{"one", "one", "two"} {
		if err := c.Start(t.Context(), token); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(path)
	info, err := os.Stat(path)
	if err != nil || string(raw) != "two" || !unixtest.HasMode(info, 0o600) {
		t.Errorf("%q, %v, %v", raw, info, err)
	}
	if err := errors.Join(c.Stop(t.Context()), c.Stop(t.Context())); err != nil {
		t.Error(err)
	}
	if want := "restart start restart stop stop"; strings.ReplaceAll(strings.Join(did, " "), " "+unit, "") != want {
		t.Errorf("did %q", did)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the token is still there")
	}
}
