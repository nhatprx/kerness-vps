package storage

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/system"
	"vps-control/internal/unixtest"
)

type memory struct{ raw []byte }

func (m *memory) Storage(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetStorage(v any) (err error) { m.raw, err = json.Marshal(v); return err }

type fakeProjects uint64

func (f fakeProjects) DiskFree(context.Context) (uint64, error) { return uint64(f), nil }

type fakeBucket struct {
	id, name          string
	limit             int64
	bytes, unfinished int64
	files             []string
	rights            map[string]permissions
}

// fakeGarage answers both APIs like Garage 2.6 does. The real one was tried by hand, with real S3 clients.
type fakeGarage struct {
	next    int
	buckets []*fakeBucket
	keys    map[string]string // names by ID
	fail    string            // the admin call that fails
	broken  bool              // it does not answer at all
}

func (f *fakeGarage) bucket(id string) *fakeBucket {
	at := slices.IndexFunc(f.buckets, func(b *fakeBucket) bool { return b.id == id || b.name == id })
	if at < 0 {
		return nil
	}
	return f.buckets[at]
}

func (f *fakeGarage) admin(w http.ResponseWriter, r *http.Request) {
	call := strings.TrimPrefix(r.URL.Path, "/v2/")
	var in struct {
		GlobalAlias, Name, AccessKeyID, BucketID string
		Permissions                              permissions
		Quotas                                   struct{ MaxSize int64 }
	}
	json.NewDecoder(r.Body).Decode(&in)
	refuse := func(status int) { w.WriteHeader(status); w.Write([]byte(`{"message":"no"}`)) }
	id := r.URL.Query().Get("id")
	f.next++
	var answer any
	switch {
	case !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || len(r.Header.Get("Authorization")) != 7+64:
		refuse(403)
		return
	case f.broken, call == f.fail:
		refuse(500)
		return
	case call == "ListBucketsInfo":
		list := []any{}
		for _, b := range f.buckets {
			keys := []any{}
			for key, p := range b.rights {
				keys = append(keys, map[string]any{"accessKeyId": key, "permissions": p})
			}
			list = append(list, map[string]any{"id": b.id, "created": "2026-12-29T10:00:00Z", "globalAliases": []string{b.name}, "objects": len(b.files), "bytes": b.bytes,
				"unfinishedMultipartUploadBytes": b.unfinished, "quotas": map[string]any{"maxSize": b.limit}, "keys": keys})
		}
		answer = list
	case call == "ListKeysInfo":
		list := []any{}
		for key, name := range f.keys {
			mine := []any{}
			for _, b := range f.buckets {
				if p, ok := b.rights[key]; ok && p != (permissions{}) {
					mine = append(mine, map[string]any{"id": b.id, "globalAliases": []string{b.name}, "permissions": p})
				}
			}
			list = append(list, map[string]any{"accessKeyId": key, "name": name, "buckets": mine})
		}
		answer = list
	case call == "CreateBucket":
		b := &fakeBucket{id: "b" + strconv.Itoa(f.next), name: in.GlobalAlias, rights: map[string]permissions{}}
		f.buckets = append(f.buckets, b)
		answer = map[string]any{"id": b.id}
	case call == "UpdateBucket":
		f.bucket(id).limit = in.Quotas.MaxSize
	case call == "DeleteBucket":
		if len(f.bucket(id).files) > 0 {
			refuse(409)
			return
		}
		f.buckets = slices.DeleteFunc(f.buckets, func(b *fakeBucket) bool { return b.id == id })
	case call == "CreateKey":
		key := "GK" + strings.Repeat("0", 24-len(strconv.Itoa(f.next))) + strconv.Itoa(f.next)
		f.keys[key] = in.Name
		answer = map[string]any{"accessKeyId": key, "secretAccessKey": "secret-of-" + in.Name}
	case call == "DeleteKey":
		delete(f.keys, id)
	case call == "CleanupIncompleteUploads":
		f.bucket(in.BucketID).unfinished = 0
	case call == "AllowBucketKey", call == "DenyBucketKey":
		b := f.bucket(in.BucketID)
		if b == nil || f.keys[in.AccessKeyID] == "" {
			refuse(404)
			return
		}
		p, allow := b.rights[in.AccessKeyID], call == "AllowBucketKey"
		for asked, now := range map[*bool]*bool{&in.Permissions.Read: &p.Read, &in.Permissions.Write: &p.Write, &in.Permissions.Owner: &p.Owner} {
			if *asked {
				*now = allow
			}
		}
		b.rights[in.AccessKeyID] = p
	default:
		refuse(400)
		return
	}
	json.NewEncoder(w).Encode(answer)
}

func (f *fakeGarage) s3(w http.ResponseWriter, r *http.Request) {
	_, id, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	id, _, _ = strings.Cut(id, "/")
	name, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	b := f.bucket(name)
	if b == nil || !b.rights[id].Write {
		w.WriteHeader(403)
		return
	}
	if r.Method == http.MethodDelete {
		b.files = slices.DeleteFunc(b.files, func(file string) bool { return file == key })
		w.WriteHeader(204)
		return
	}
	type file struct{ Key string }
	var page struct {
		XMLName  xml.Name `xml:"ListBucketResult"`
		Contents []file
	}
	for _, one := range b.files[:min(2, len(b.files))] {
		page.Contents = append(page.Contents, file{url.QueryEscape(one)})
	}
	xml.NewEncoder(w).Encode(page)
}

type fixture struct {
	*Manager
	fake    *fakeGarage
	store   *memory
	acts    []system.Verb
	notices []string
	disk    int64
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "s3") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fixture{fake: &fakeGarage{keys: map[string]string{}}, store: &memory{}, disk: 100 * gib}
	serve := func(name string, handler http.HandlerFunc) string {
		path := filepath.Join(dir, name)
		listener, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: handler}
		go srv.Serve(listener)
		t.Cleanup(func() { srv.Close() })
		return path
	}
	program := filepath.Join(dir, "garage")
	if err := os.WriteFile(program, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	garage := Garage{Token: filepath.Join(dir, TokenFile), Program: program, Admin: serve("admin", f.fake.admin), Act: func(_ context.Context, service string, verb system.Verb) error {
		f.acts = append(f.acts, verb)
		return nil
	}}
	// The projects may still write 45 GB, and 5 are kept free. So there is room for 50.
	f.Manager, err = New(f.store, fakeProjects(45*gib), garage, func(message string, _ bool) { f.notices = append(f.notices, message) })
	if err != nil {
		t.Fatal(err)
	}
	f.files = over(serve("s3", f.fake.s3))
	f.diskFree = func() (int64, error) { return f.disk, nil }
	return f
}

func (f *fixture) state(t *testing.T) State {
	t.Helper()
	state, err := f.State(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func mustRefuse(t *testing.T, what string, err error) {
	t.Helper()
	var input project.InputError
	if !errors.As(err, &input) {
		t.Errorf("%s: err = %v, want an InputError", what, err)
	}
}

func TestRunsOnlyWhenNeeded(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if s := f.state(t); s.RoomGB != 50 || len(s.Buckets) != 0 || f.garage.isOn() {
		t.Errorf("%+v", s)
	}
	must(t, f.CreateBucket(ctx, "photos", 10, nil))
	if info, err := os.Stat(f.garage.Token); err != nil || !unixtest.HasMode(info, 0o600) {
		t.Errorf("token file: %v, %v", info, err)
	}
	id, _, err := f.CreateKey(ctx, "app", map[string]Right{"photos": Read})
	must(t, err)
	must(t, f.DeleteBucket(ctx, "photos", false))
	if !f.garage.isOn() {
		t.Error("turned off while there is a key")
	}
	must(t, f.DeleteKey(ctx, id))
	must(t, f.check(ctx))
	if !f.garage.isOn() || f.InUse() {
		t.Error("Garage has to go on for a while, or the files of the bucket stay on the disk")
	}
	f.unusedSince = f.unusedSince.Add(-2 * idleFor)
	must(t, f.CreateBucket(ctx, "photos", 10, nil)) // used again after all
	must(t, f.check(ctx))
	if !f.InUse() {
		t.Error("turned off while there is a bucket")
	}
	must(t, f.DeleteBucket(ctx, "photos", false))
	f.unusedSince = f.unusedSince.Add(-2 * idleFor)
	must(t, f.check(ctx))
	if f.garage.isOn() || !slices.Equal(f.acts, []system.Verb{"start", "start", "stop"}) {
		t.Errorf("did %v", f.acts)
	}
	f.fake.fail = "UpdateBucket" // sets the limit
	if err := f.CreateBucket(ctx, "photos", 10, nil); err == nil || len(f.fake.buckets) != 0 || f.garage.isOn() {
		t.Errorf("a bucket without a limit stayed: %v, %v", err, f.fake.buckets)
	}
}

func TestRefusals(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	for _, name := range []string{"", "ab", "Photos", "-photos", "photos-", "a.b.c", "../x", "a/b", strings.Repeat("a", 64)} {
		mustRefuse(t, name, f.CreateBucket(ctx, name, 1, nil))
	}
	for _, limit := range []int{-1, 0, 51} {
		mustRefuse(t, strconv.Itoa(limit), f.CreateBucket(ctx, "photos", limit, nil))
	}
	for _, origin := range []string{"*", "https://*.example.com", "https://a.example/", "a.example", "ftp://a.example", "https://a.example,https://b.example"} {
		mustRefuse(t, origin, f.CreateBucket(ctx, "photos", 1, []string{origin}))
	}
	if f.garage.isOn() || len(f.acts) != 0 {
		t.Error("a refused request started Garage")
	}
	must(t, f.CreateBucket(ctx, "photos", 30, []string{"https://a.example", "http://localhost:3000"}))
	mustRefuse(t, "taken", f.CreateBucket(ctx, "photos", 1, nil))
	mustRefuse(t, "more than all limits together allow", f.CreateBucket(ctx, "more", 21, nil))
	must(t, f.CreateBucket(ctx, "more", 20, nil))

	f.fake.bucket("photos").bytes = 25 * gib
	f.disk -= 25 * gib
	mustRefuse(t, "less than it holds", f.ConfigureBucket(ctx, "photos", 24, nil))
	mustRefuse(t, "more than there is", f.ConfigureBucket(ctx, "photos", 31, nil))
	must(t, f.ConfigureBucket(ctx, "photos", 25, nil))
	must(t, f.ConfigureBucket(ctx, "photos", 30, nil))
	mustRefuse(t, "missing", f.ConfigureBucket(ctx, "other", 1, nil))

	for name, rights := range map[string]map[string]Right{"": {"photos": Read}, "app": {}, "vps-control": {"photos": Read}, "a": {"nope": Read}, "b": {"photos": "owner"}, "c\n": {"nope": Read}} {
		_, _, err := f.CreateKey(ctx, name, rights)
		mustRefuse(t, name, err)
	}
	for _, id := range []string{"", "GK1", "../x", "GK" + strings.Repeat("0", 24)} {
		mustRefuse(t, id, f.DeleteKey(ctx, id))
		mustRefuse(t, id, f.SetRights(ctx, id, nil))
	}
	if len(f.fake.keys) != 0 {
		t.Errorf("keys %v", f.fake.keys)
	}
}

func TestRights(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	must(t, f.CreateBucket(ctx, "photos", 1, nil))
	must(t, f.CreateBucket(ctx, "mail", 1, nil))
	id, secret, err := f.CreateKey(ctx, "app", map[string]Right{"photos": Write})
	if err != nil || secret != "secret-of-app" {
		t.Fatal(secret, err)
	}
	for _, rights := range []map[string]Right{{"photos": Read}, {"photos": Read, "mail": Write}, {"mail": Read}, {}} {
		must(t, f.SetRights(ctx, id, rights))
		s := f.state(t)
		if !reflect.DeepEqual(s.Keys[0].Rights, rights) {
			t.Errorf("rights %v, want %v", s.Keys[0].Rights, rights)
		}
	}
	for _, b := range f.fake.buckets {
		if b.rights[id] != (permissions{}) {
			t.Errorf("%s: %+v is left", b.name, b.rights[id])
		}
	}
}

func TestDeleteWithFiles(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	must(t, f.CreateBucket(ctx, "photos", 1, nil))
	id, _, err := f.CreateKey(ctx, "app", map[string]Right{"photos": Write})
	must(t, err)
	b := f.fake.bucket("photos")
	b.files, b.unfinished = []string{"a b+%.txt", "x//y", "../z", "tab\there", "đẹp"}, 5
	mustRefuse(t, "files", f.DeleteBucket(ctx, "photos", false))
	if len(b.files) != 5 || !b.rights[id].Write {
		t.Fatal("a refused deletion changed something")
	}
	must(t, f.DeleteBucket(ctx, "photos", true))
	if len(b.files) != 0 || len(f.fake.buckets) != 0 || b.rights[id].Read || len(f.fake.keys) != 1 {
		t.Errorf("left: %q, keys %v", b.files, f.fake.keys)
	}
}

func TestGuard(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	must(t, f.CreateBucket(ctx, "photos", 1, nil))
	must(t, f.CreateBucket(ctx, "mail", 1, nil))
	id, _, err := f.CreateKey(ctx, "app", map[string]Right{"photos": Write, "mail": Write})
	must(t, err)
	photos, mail := f.fake.bucket("photos"), f.fake.bucket("mail")

	photos.unfinished, mail.unfinished = gib+1, gib
	must(t, f.check(ctx))
	must(t, f.check(ctx))
	if photos.unfinished != 0 || mail.unfinished == 0 || len(f.notices) != 1 {
		t.Errorf("only uploads that do not fit must end: %d, %d, %q", photos.unfinished, mail.unfinished, f.notices)
	}

	f.disk = 46 * gib // 1 more than the projects may still write
	f.fake.fail = "DenyBucketKey"
	if f.check(ctx) == nil {
		t.Error("a failed pause was not reported")
	}
	f.fake.fail = ""
	must(t, f.check(ctx))
	must(t, f.check(ctx))
	if p := photos.rights[id]; p.Write || !p.Read || mail.rights[id].Write || mail.unfinished != 0 {
		t.Errorf("can still write: %+v, %+v", p, mail.rights[id])
	}
	if s := f.state(t); !s.Paused || s.Keys[0].Rights["photos"] != Write || s.RoomGB != 0 {
		t.Errorf("%+v", s)
	}
	mustRefuse(t, "rights while paused", f.SetRights(ctx, id, map[string]Right{"photos": Write}))
	must(t, f.DeleteBucket(ctx, "mail", false))

	// The dashboard may start again in between.
	if f.Manager.settings = (settings{}); f.store.Storage(&f.Manager.settings) != nil {
		t.Fatal("cannot read the settings")
	}
	f.disk = 47*gib + gib/2
	must(t, f.check(ctx))
	if !f.state(t).Paused {
		t.Error("went on too soon")
	}
	f.disk = 49 * gib
	must(t, f.check(ctx))
	if f.state(t).Paused || !photos.rights[id].Write {
		t.Error("did not go on")
	}
}

func TestEscape(t *testing.T) {
	if got := escape("/b/a b+%é~_.-/x"); got != "/b/a%20b%2B%25%C3%A9~_.-/x" {
		t.Error(got)
	}
}

func TestRestoreNeverReplacesBuckets(t *testing.T) {
	f := setup(t)
	must(t, f.CreateBucket(t.Context(), "photos", 10, nil))
	filled := false
	fill := func(context.Context) error { filled = true; return nil }
	mustRefuse(t, "with a bucket", f.Restore(t.Context(), 1, []byte("{}"), fill))
	must(t, f.DeleteBucket(t.Context(), "photos", false))
	mustRefuse(t, "without room", f.Restore(t.Context(), 100*gib, []byte("{}"), fill))
	if filled {
		t.Fatal("brought files anyway")
	}
	must(t, f.Restore(t.Context(), 1, []byte("{}"), fill))
	if !filled {
		t.Fatal("brought no files")
	}
}

// A token that stays would make Storage count as in use, and nothing could start or restore it any more.
func TestAFailedStartLeavesNoToken(t *testing.T) {
	f := setup(t)
	act := f.garage.Act
	f.garage.Act = func(ctx context.Context, service string, verb system.Verb) error {
		if verb == "start" {
			return errors.New("no luck")
		}
		return act(ctx, service, verb)
	}
	if err := f.CreateBucket(t.Context(), "photos", 1, nil); err == nil || f.InUse() {
		t.Fatalf("err = %v, in use: %v", err, f.InUse())
	}
	f.garage.Act, f.fake.broken = act, true
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := f.CreateBucket(ctx, "photos", 1, nil); err == nil || f.InUse() || !slices.Equal(f.acts, []system.Verb{"stop", "start", "stop"}) {
		t.Fatalf("err = %v, in use: %v, did %v", err, f.InUse(), f.acts)
	}
	f.fake.broken = false
	must(t, f.CreateBucket(t.Context(), "photos", 1, nil))
}

func TestACutOffRestoreIsNotUsed(t *testing.T) {
	f := setup(t)
	ctx, copied := t.Context(), []byte(`{"taken":[{"Key":"a","Bucket":"b"}]}`)
	if f.Restore(ctx, 1, copied, func(context.Context) error { return errors.New("no luck") }) == nil {
		t.Fatal("no error")
	}
	// The dashboard starts again.
	again, err := New(f.store, f.projects, f.garage, f.notice)
	must(t, err)
	again.diskFree = f.diskFree
	mustRefuse(t, "half of the files", again.CreateBucket(ctx, "photos", 1, nil))
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if again.Run(stopped); len(f.notices) != 1 {
		t.Errorf("the owner was told %q", f.notices)
	}
	must(t, again.Restore(ctx, 1, copied, func(context.Context) error { return nil }))
	if now := again.current(); now.Restoring || len(now.Taken) != 1 {
		t.Errorf("%+v", now)
	}
	must(t, again.CreateBucket(ctx, "photos", 1, nil))
}

func TestAnEmptyFolderCanBeUsedAfterAFailedRestore(t *testing.T) {
	f := setup(t)
	if f.Restore(t.Context(), 1, []byte("{}"), func(context.Context) error { return Emptied{errors.New("no luck")} }) == nil {
		t.Fatal("no error")
	}
	must(t, f.CreateBucket(t.Context(), "photos", 1, nil))
}

func TestNothingIsPausedWithoutBuckets(t *testing.T) {
	f := setup(t)
	must(t, f.CreateBucket(t.Context(), "photos", 1, nil))
	f.disk = 46 * gib
	must(t, f.check(t.Context()))
	must(t, f.DeleteBucket(t.Context(), "photos", false))
	must(t, f.check(t.Context()))
	if f.current().Paused || len(f.notices) != 1 {
		t.Errorf("paused: %v, %q", f.current().Paused, f.notices)
	}
}
