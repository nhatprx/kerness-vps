package owndomains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/domains"
	"vps-control/internal/project"
)

const (
	scopes = "zone.read dns.read dns.write argotunnel.read argotunnel.write"
	lan    = "m-lanlanlanlan"
	minh   = "m-minhminhminh"
)

type fakeStore struct {
	mu    sync.Mutex
	raw   []byte
	fails error
}

func (s *fakeStore) OwnDomains(value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.raw == nil {
		return nil
	}
	return json.Unmarshal(s.raw, value)
}
func (s *fakeStore) SetOwnDomains(value any) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails != nil {
		return s.fails
	}
	s.raw, err = json.Marshal(value)
	return err
}

// fakeProjects remembers which tunnel runs where.
type fakeProjects struct {
	mu      sync.Mutex
	tunnels map[string]project.OwnTunnel
	calls   int
	fails   map[string]error
	hangs   map[string]bool
}

func (f *fakeProjects) SetOwnTunnel(ctx context.Context, name string, t project.OwnTunnel) error {
	f.mu.Lock()
	hangs := f.hangs[name]
	f.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if err := f.fails[name]; err != nil {
		return err
	}
	f.tunnels[name] = t
	return nil
}
func (f *fakeProjects) DropOwnTunnel(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tunnels, name)
	return nil
}
func (f *fakeProjects) OwnTunnels(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := map[string]string{}
	for name, t := range f.tunnels {
		keys[name] = filepath.Base(t.Key)
	}
	return keys, nil
}
func (*fakeProjects) TunnelAddress(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

func (f *fakeProjects) running() map[string]project.OwnTunnel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.tunnels)
}

type fakePeople struct {
	mu   sync.Mutex
	list map[string]accounts.Person
}

func (f *fakePeople) Find(id string) (accounts.Person, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.list[id]
	return p, ok
}

type fixture struct {
	*Manager
	t        *testing.T
	cloud    *cloudflaretest.Cloud
	store    *fakeStore
	projects *fakeProjects
	people   *fakePeople
	token    string
	said     []string
	visitors visitors
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, cloud: cloudflaretest.New(t), store: &fakeStore{}, projects: &fakeProjects{tunnels: map[string]project.OwnTunnel{}, fails: map[string]error{}, hangs: map[string]bool{}},
		people: &fakePeople{list: map[string]accounts.Person{lan: {ID: lan, Name: "lan", Own: []string{"app", "blog"}}, minh: {ID: minh, Name: "minh", Own: []string{"web"}}}}}
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z2", Name: "lan.dev", Status: "active", Account: "a2"}, cloudflaretest.Zone{ID: "z3", Name: "minh.dev", Status: "active", Account: "a3"},
		cloudflaretest.Zone{ID: "z5", Name: "lan.org", Status: "active", Account: "a5"}, cloudflaretest.Zone{ID: "z6", Name: "new.dev", Status: "pending", Account: "a2"})
	f.open(t.TempDir())
	f.token = f.cloud.TokenFor(scopes, "z2", "z5", "z6")
	if err := f.Connect(t.Context(), lan, f.token); err != nil {
		t.Fatal(err)
	}
	return f
}

// open starts the manager, or starts it again as after a restart of the dashboard.
func (f *fixture) open(dir string) {
	f.t.Helper()
	m, err := New(Parts{Store: f.store, Projects: f.projects, People: f.people, Dir: dir, Cloud: cloudflare.Endpoints{API: f.cloud.URL, Login: f.cloud.URL},
		IsPaused: func() bool { return false }, Notice: func(message string, _ bool) { f.said = append(f.said, message) }, IsOwners: func(name string) bool { return strings.HasSuffix(name, "example.com") }})
	if err != nil {
		f.t.Fatal(err)
	}
	m.follower = &f.visitors
	f.Manager = m
}

// visitors says of each name what is there, and never asks the internet.
type visitors struct {
	works    []string
	progress domains.Progress
	asked    map[string]domains.Fresh
}

func (v *visitors) Progress(names map[string]domains.Fresh, _ time.Time) map[string]domains.Progress {
	list := map[string]domains.Progress{}
	for name := range names {
		if !slices.Contains(v.works, name) {
			list[name] = v.progress
		}
	}
	return list
}
func (v *visitors) Check(_ context.Context, names map[string]domains.Fresh, _ time.Time) (working []string) {
	v.asked = names
	for name := range names {
		if slices.Contains(v.works, name) {
			working = append(working, name)
		}
	}
	return working
}

func (f *fixture) set(project, domain string, port int) error {
	return f.Set(f.t.Context(), lan, project, domain, port)
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// again does everything that Run would, now.
func (f *fixture) again() {
	f.t.Helper()
	f.mu.Lock()
	for called, c := range f.checks {
		c.next = time.Time{}
		f.checks[called] = c
	}
	for _, p := range f.Manager.people {
		p.next = time.Time{}
	}
	f.mu.Unlock()
	var working sync.WaitGroup
	f.round(f.t.Context(), &working)
	working.Wait()
}

func (f *fixture) records() map[string]string {
	all := map[string]string{}
	for _, r := range f.cloud.Records() {
		all[r.Name] = r.Content
	}
	return all
}

// alive are the tunnels that were not deleted.
func (f *fixture) alive() (list []cloudflaretest.Tunnel) {
	for _, t := range f.cloud.Tunnels() {
		if t.DeletedAt == nil {
			list = append(list, t)
		}
	}
	return list
}

func (f *fixture) state(domain string) Domain {
	f.t.Helper()
	s, err := f.State(lan)
	f.must(err)
	for _, d := range s.Domains {
		if d.Name == domain {
			return d
		}
	}
	f.t.Fatalf("%s is not there: %+v", domain, s)
	return Domain{}
}

// isEmpty checks that nothing is left anywhere.
func (f *fixture) isEmpty(when string) {
	f.t.Helper()
	keys, _ := filepath.Glob(filepath.Join(f.Dir, Folder, "tunnel-*"))
	if s := f.current(); len(s.Tunnels)+len(s.Remains)+len(f.alive())+len(f.records())+len(f.projects.running())+len(keys) != 0 {
		f.t.Errorf("%s: left %+v, at Cloudflare %v %v, running %v, keys %v", when, s, f.records(), f.alive(), f.projects.running(), keys)
	}
}

func TestAName(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "shop.lan.dev", 3000))
	f.must(f.set("app", "lan.dev", 8080))
	tunnels := f.alive()
	if len(tunnels) != 1 || tunnels[0].Account != "a2" || string(tunnels[0].Config) != `{"ingress":[{"hostname":"shop.lan.dev","service":"http://127.0.0.1:3000"},{"hostname":"lan.dev","service":"http://127.0.0.1:8080"},{"service":"http_status:404"}]}` {
		t.Fatalf("tunnels %+v", tunnels)
	}
	for _, r := range f.cloud.Records() {
		if r.Type != "CNAME" || r.Content != tunnels[0].ID+tunnelHost || !r.Proxied || r.Comment != cloudflare.OwnMark {
			t.Errorf("record %+v", r)
		}
	}
	runs := f.projects.running()["app"]
	if token, err := os.ReadFile(runs.Key); err != nil || !strings.HasPrefix(string(token), "tunnel-") || runs.ID != tunnels[0].ID {
		t.Errorf("runs %+v, %v", runs, err)
	}
	if got := f.state("lan.dev").State; got != connecting {
		t.Errorf("before the first connection: %s", got)
	}
	f.cloud.SetTunnels("healthy")
	f.again()
	if got := f.state("lan.dev").State; got != connected {
		t.Errorf("connected: %s", got)
	}
	// Then it asks nothing more than whether that is still so, and leaves the project alone.
	calls, asked := f.projects.calls, f.cloud.Total()
	if f.again(); f.projects.calls != calls || f.cloud.Total() != asked+1 {
		t.Errorf("%d more calls of the project, %d of Cloudflare", f.projects.calls-calls, f.cloud.Total()-asked)
	}
	// Each project has its own tunnel.
	f.must(f.set("blog", "blog.lan.dev", 80))
	if len(f.alive()) != 2 {
		t.Errorf("tunnels %v", f.alive())
	}
	f.must(f.Remove(t.Context(), "app", "shop.lan.dev"))
	if got := f.records(); len(got) != 2 || got["shop.lan.dev"] != "" {
		t.Errorf("records %v", got)
	}
	f.must(f.Remove(t.Context(), "app", "lan.dev"))
	f.must(f.Remove(t.Context(), "blog", "blog.lan.dev"))
	f.isEmpty("after the last name")
}

func TestSecretsStayInTheirFiles(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	s, err := f.State(lan)
	raw, _ := json.Marshal(s)
	for _, secret := range f.cloud.Secrets() {
		if err != nil || strings.Contains(string(raw)+string(f.store.raw)+strings.Join(f.said, " "), secret) {
			t.Errorf("a secret in %s or %s, %v", raw, f.store.raw, err)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	for path, want := range map[string]os.FileMode{"": 0o700, lan + ".json": 0o600} {
		if info, err := os.Stat(f.path(path)); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", path, info.Mode(), err)
		}
	}
}

func TestNamesThatAreRefused(t *testing.T) {
	f := newFixture(t)
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "A", Name: "www.lan.dev", Content: "192.0.2.1"})
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "CNAME", Name: "other.lan.dev", Content: "another" + tunnelHost, Comment: cloudflare.OwnMark})
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "CNAME", Name: "vps.lan.dev", Content: "another" + tunnelHost, Comment: cloudflare.Mark})
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "TXT", Name: "lan.dev", Content: "v=spf1"})
	f.must(f.set("app", "lan.dev", 80)) // goes together with that
	before := f.cloud.Records()
	for domain, want := range map[string]string{
		"www.lan.dev": "already used", "other.lan.dev": "already used", "vps.lan.dev": "already used", // also a name of another VPS
		"a.minh.dev": "does not have the domain", "a.b.lan.dev": "Free HTTPS", "a.new.dev": "not active", "shop.example.com": "only its owner", "*.lan.dev": "not valid",
		"a.lan.org": "another Cloudflare account",
	} {
		if err := f.set("app", domain, 80); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", domain, err, want)
		}
	}
	if err := f.set("blog", "lan.dev", 80); err == nil || !strings.Contains(err.Error(), "already used on this VPS") {
		t.Errorf("a name of another project: %v", err)
	}
	if after := f.cloud.Records(); !slices.Equal(before, after) || len(f.alive()) != 1 || f.Has("blog") {
		t.Errorf("records %v, tunnels %v", after, f.alive())
	}
	if err := f.Set(t.Context(), "../../etc", "app", "a.lan.dev", 80); !errors.Is(err, accounts.ErrNoPerson) {
		t.Errorf("a person who is a path: %v", err)
	}
}

// Somebody else makes the record between the look and the change. Cloudflare refuses the second one, and nothing is left.
func TestARecordThatComesInBetween(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "a.lan.dev", 80))
	p, _ := f.person(lan)
	client, err := p.connection.Client(t.Context())
	f.must(err)
	own := f.current().Tunnels[0]
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "A", Name: "b.lan.dev", Content: "192.0.2.1"})
	if err := f.putRecord(t.Context(), client, own, "b.lan.dev"); err == nil || f.records()["b.lan.dev"] != "192.0.2.1" {
		t.Errorf("%v, records %v", err, f.records())
	}
}

// The line can break at each request. After that it either has not happened, or the next round finishes it.
func TestAddingIsCutOffAnywhere(t *testing.T) {
	for _, fault := range []cloudflaretest.Fault{{Status: 502}, {Lost: true}} {
		for call := 1; ; call++ {
			f := newFixture(t)
			before := f.cloud.Total()
			f.cloud.FailCall(call, fault)
			err := f.set("app", "lan.dev", 80)
			if f.cloud.Total() < before+call {
				break
			}
			f.open(f.Dir)
			f.again()
			if err == nil {
				if len(f.alive()) != 1 || f.records()["lan.dev"] != f.alive()[0].ID+tunnelHost {
					t.Errorf("%+v at call %d: it said yes, but %v %v", fault, call, f.records(), f.alive())
				}
				continue
			}
			f.isEmpty(fmt.Sprintf("%+v at call %d (%v)", fault, call, err))
		}
	}
}

func TestRemovingIsCutOffAnywhere(t *testing.T) {
	for _, fault := range []cloudflaretest.Fault{{Status: 502}, {Lost: true}} {
		for call := 1; ; call++ {
			f := newFixture(t)
			f.must(f.set("app", "lan.dev", 80))
			before := f.cloud.Total()
			f.cloud.FailCall(call, fault)
			err := f.Remove(t.Context(), "app", "lan.dev")
			if f.cloud.Total() < before+call {
				break
			}
			if len(f.projects.running()) != 0 {
				t.Errorf("call %d (%v): the tunnel still runs", call, err)
			}
			f.open(f.Dir)
			f.again()
			f.isEmpty(fmt.Sprintf("%+v at call %d (%v)", fault, call, err))
		}
	}
}

func TestCloudflareIsDownWhileAProjectGoes(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	f.cloud.SetDown(true)
	f.must(f.RemoveProject("app"))
	f.again()
	if s, _ := f.State(lan); f.Has("app") || !slices.Equal(s.Leaving, []string{"lan.dev"}) {
		t.Errorf("state %+v", s)
	}
	f.cloud.SetDown(false)
	// The name can be used again at once, and what is still to be removed does not take it away.
	f.must(f.set("blog", "lan.dev", 81))
	f.again()
	if len(f.alive()) != 1 || f.records()["lan.dev"] != f.alive()[0].ID+tunnelHost {
		t.Errorf("records %v, tunnels %v", f.records(), f.alive())
	}
}

func TestATokenThatWasTakenAway(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	f.cloud.SetTunnels("healthy")
	f.cloud.Revoke(f.token)
	f.again()
	s, err := f.State(lan)
	f.must(err)
	if !strings.Contains(s.Error, "Your domains keep working") || s.Domains[0].State != unknown || len(f.projects.running()) != 1 {
		t.Errorf("state %+v, running %v", s, f.projects.running())
	}
	// It cannot be changed or removed at Cloudflare, but here it goes.
	if err := f.set("app", "b.lan.dev", 80); err == nil {
		t.Error("a new name without a token")
	}
	if err := f.Remove(t.Context(), "app", "lan.dev"); err == nil || !strings.Contains(err.Error(), "keep trying") || len(f.projects.running()) != 0 {
		t.Errorf("%v, running %v", err, f.projects.running())
	}
	// Another account could never clear up.
	if err := f.Connect(t.Context(), lan, f.cloud.TokenFor(scopes, "z3")); err == nil || !strings.Contains(err.Error(), "account that has lan.dev") {
		t.Errorf("another account: %v", err)
	}
	f.must(f.Connect(t.Context(), lan, f.cloud.TokenFor(scopes, "z2")))
	f.again()
	f.isEmpty("with a new token")
}

func TestDisconnecting(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	left, err := f.Disconnect(t.Context(), lan)
	if err != nil || strings.Contains(left, "lan.dev") || !strings.Contains(left, "The API token still exists") {
		t.Errorf("left %q, %v", left, err)
	}
	f.isEmpty("disconnected")
	if s, _ := f.State(lan); s.IsConnected {
		t.Error("still connected")
	}

	f.must(f.Connect(t.Context(), lan, f.token))
	f.must(f.set("app", "lan.dev", 80))
	called := f.current().Tunnels[0].Name
	f.cloud.SetDown(true)
	left, err = f.Disconnect(t.Context(), lan)
	if err != nil || !strings.Contains(left, "lan.dev") || !strings.Contains(left, called) || len(f.projects.running()) != 0 {
		t.Errorf("left %q, %v, running %v", left, err, f.projects.running())
	}
	if _, err := os.Stat(f.path(lan + ".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the token is still here: %v", err)
	}
}

func TestSomebodyWhoIsGone(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	// Removed, and the power went out before their names were.
	f.people.mu.Lock()
	delete(f.people.list, lan)
	f.people.mu.Unlock()
	f.open(f.Dir)
	f.again()
	f.again() // the first one takes it off the project
	f.isEmpty("removed")
	if files, _ := os.ReadDir(f.path("")); len(files) != 0 {
		t.Errorf("files %v", files)
	}
}

func TestAProjectThatBelongsToSomebodyElseNow(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	f.people.mu.Lock()
	f.people.list[lan] = accounts.Person{ID: lan, Name: "lan", Own: []string{"blog"}, Disabled: true}
	f.people.mu.Unlock()
	f.again()
	f.again()
	f.isEmpty("not theirs any more")
}

func TestACopyDoesNotRunTheSameTunnel(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	f.projects.tunnels["app-copy"] = f.projects.tunnels["app"]
	f.again()
	if got := f.projects.running(); len(got) != 1 || got["app"].ID == "" {
		t.Errorf("running %v", got)
	}
	if _, err := os.Stat(f.projects.tunnels["app"].Key); err != nil {
		t.Error("the first one lost its token")
	}
}

func TestATunnelThatWasDeletedAtCloudflare(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	old := f.alive()[0].ID
	f.cloud.DeleteTunnels()
	f.again()
	now := f.alive()
	if len(now) != 1 || now[0].ID == old || f.records()["lan.dev"] != now[0].ID+tunnelHost || f.projects.running()["app"].ID != now[0].ID || len(f.current().Tunnels[0].Old) != 0 {
		t.Errorf("tunnels %v, records %v, running %v, %+v", now, f.records(), f.projects.running(), f.current())
	}
}

func TestAProjectThatIsOffOrBroken(t *testing.T) {
	f := newFixture(t)
	f.projects.fails["app"] = project.ErrStopped
	f.must(f.set("app", "lan.dev", 80))
	if got := f.state("lan.dev"); got.State != off || f.records()["lan.dev"] == "" {
		t.Errorf("off: %+v, %v", got, f.records())
	}
	f.projects.fails["blog"] = project.InputError("no systemd there")
	f.must(f.set("blog", "b.lan.dev", 80))
	if got := f.state("b.lan.dev"); got.State != failed || got.Error != "no systemd there" || f.records()["b.lan.dev"] != "" {
		t.Errorf("broken: %+v, %v", got, f.records())
	}
	if got := f.List(); got[1].Error != "" {
		t.Errorf("others see %+v", got)
	}
	clear(f.projects.fails)
	f.again()
	if f.records()["b.lan.dev"] == "" || len(f.projects.running()) != 2 {
		t.Errorf("records %v, running %v", f.records(), f.projects.running())
	}
}

// A developer has all rights in their project, so what runs there can hang for ever.
func TestAProjectThatHangsHoldsUpNobodyElse(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	f.projects.hangs["app"] = true
	f.mu.Lock()
	clear(f.checks)
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	var working sync.WaitGroup
	f.round(ctx, &working)
	defer working.Wait()
	defer cancel()
	f.must(f.Connect(t.Context(), minh, f.cloud.TokenFor(scopes, "z3")))
	f.must(f.Set(t.Context(), minh, "web", "minh.dev", 80))
}

func TestABackup(t *testing.T) {
	f := newFixture(t)
	f.must(f.set("app", "lan.dev", 80))
	f.must(f.set("blog", "b.lan.dev", 80))
	old, before := f.store, f.alive()
	// A new VPS, where only the people and one of the projects have come back.
	f.store, f.projects.tunnels = &fakeStore{}, map[string]project.OwnTunnel{}
	f.people.list[lan] = accounts.Person{ID: lan, Name: "lan", Own: []string{"app"}}
	f.open(t.TempDir())
	f.must(f.Restore(old))
	f.again()
	if got := f.state("lan.dev"); f.Has("blog") || len(f.projects.running()) != 0 || !strings.Contains(got.Error, "Connect Cloudflare") {
		t.Errorf("it waits: %+v", got)
	}
	f.must(f.Connect(t.Context(), lan, f.token))
	f.again()
	runs := f.projects.running()["app"].ID
	if runs == "" || runs == before[0].ID || f.records()["lan.dev"] != runs+tunnelHost || slices.ContainsFunc(f.alive(), func(t cloudflaretest.Tunnel) bool { return t.ID == before[0].ID }) {
		t.Errorf("runs %q, records %v, tunnels %v", runs, f.records(), f.alive())
	}
}

func TestNothingChangesWithoutTheDisk(t *testing.T) {
	f := newFixture(t)
	f.store.fails = errors.New("the disk is full")
	if err := f.set("app", "lan.dev", 80); err == nil || f.Has("app") || f.cloud.Calls("/accounts/a2/cfd_tunnel") > 1 {
		t.Errorf("%v, %+v", err, f.current())
	}
}

// The way changes when the counter stops working. The project hears of it at once, and only then.
func TestAnotherWayToTheApp(t *testing.T) {
	f := newFixture(t)
	way := "/counter"
	f.Way = func(project string, port int) string { return fmt.Sprintf("%s/%s.%d", way, project, port) }
	f.must(f.set("app", "lan.dev", 80))
	look := func() int {
		var working sync.WaitGroup
		f.round(t.Context(), &working)
		working.Wait()
		return f.projects.calls
	}
	f.cloud.SetTunnels("healthy")
	f.again()
	before := look()
	if look() != before {
		t.Error("nothing has changed, but the project was asked again")
	}
	way = "/around"
	if look() != before+1 || look() != before+1 {
		t.Errorf("the project was changed %d times", f.projects.calls-before)
	}
}
