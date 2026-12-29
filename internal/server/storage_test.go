package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/storage"
)

type fakeStorage struct{ *fakeMachine }

func (fakeStorage) State(context.Context) (storage.State, error) { return storage.State{}, nil }
func (f fakeStorage) CreateBucket(_ context.Context, name string, limitGB int, origins []string) error {
	return f.record("create bucket", name, limitGB, origins)
}
func (f fakeStorage) ConfigureBucket(_ context.Context, name string, limitGB int, origins []string) error {
	return f.record("configure bucket", name, limitGB, origins)
}
func (f fakeStorage) DeleteBucket(_ context.Context, name string, withFiles bool) error {
	return f.record("delete bucket", name, withFiles)
}
func (f fakeStorage) CreateKey(_ context.Context, name string, rights map[string]storage.Right) (string, string, error) {
	return "GK1", "the-secret", f.record("create key", name, rights)
}
func (f fakeStorage) SetRights(_ context.Context, id string, rights map[string]storage.Right) error {
	return f.record("rights", id, rights)
}
func (f fakeStorage) DeleteKey(_ context.Context, id string) error { return f.record("delete key", id) }

func TestStorage(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(200, "POST", "/api/storage/buckets", `{"name":"photos","limitGB":5,"origins":["https://a.example"]}`)
	f.expect(400, "DELETE", "/api/storage/buckets/photos", `{"confirm":"photo","withFiles":true}`)
	f.expect(200, "DELETE", "/api/storage/buckets/photos", `{"confirm":"photos"}`)
	f.expect(200, "PUT", "/api/projects/shop/storage", `{"on":true}`)
	f.expect(200, "PUT", "/api/storage/domains/files.example.com", `{}`)
	f.expect(200, "DELETE", "/api/storage/domains/files.example.com", "")
	if got := f.expect(200, "POST", "/api/storage/keys", `{"name":"app","rights":{"photos":"read"}}`); !strings.Contains(got, "the-secret") {
		t.Errorf("the new key was not shown: %s", got)
	}
	want := []string{"create bucket photos 5 [https://a.example]\n", "delete bucket photos false\n", "storage of shop true\n",
		"domain {files.example.com  0 true  false}\n", "remove domain {files.example.com  0 true  false}\n", "create key app map[photos:read]\n"}
	if got := f.machine.recorded(); !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	if events := f.expect(200, "GET", "/api/events", ""); strings.Contains(events, "the-secret") {
		t.Error("the secret is in the events")
	}
}
