package server

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/backups"
)

type fakeBackups struct{ *fakeMachine }

func (f fakeBackups) State(context.Context) (backups.State, error) {
	return backups.State{Items: f.saved}, nil
}
func (f fakeBackups) SaveSettings(s backups.Settings) error {
	return f.record("backup settings", s.Time)
}
func (f fakeBackups) IsBusy() bool { return f.isSaving }
func (f fakeBackups) RunNow()      { _ = f.record("backup now") }
func (fakeBackups) Versions(context.Context, string, string) (backups.Versions, error) {
	return backups.Versions{}, nil
}
func (f fakeBackups) TakeSnapshot(_ context.Context, project string) error {
	return f.record("snapshot", project)
}
func (f fakeBackups) DeleteSnapshot(_ context.Context, project, snapshot string) error {
	return f.record("delete snapshot", project, snapshot)
}
func (f fakeBackups) RestoreSnapshot(_ context.Context, project, snapshot, as string) error {
	if f.saveFails != nil {
		if f.appears != "" {
			f.moreProjects = append(f.moreProjects, f.appears)
		}
		return f.saveFails
	}
	return f.record("restore snapshot", project, snapshot, as)
}
func (f fakeBackups) RestoreCopy(_ context.Context, project, id, as string) error {
	return f.record("restore copy", project, id, as)
}
func (f fakeBackups) RestoreFolder(_ context.Context, name, snapshot, id string) error {
	return f.record("restore folder", name, snapshot, id)
}
func (f fakeBackups) RestoreEverything(context.Context) error { return f.record("restore everything") }
func (f fakeBackups) DeleteCopies(_ context.Context, project string) error {
	return f.record("delete copies", project)
}
func (f fakeBackups) DeleteFolderCopies(_ context.Context, name string) error {
	return f.record("delete copies of folder", name)
}
func (f fakeBackups) Connect(_ context.Context, p backups.NewPlace) (string, error) {
	return "AAAAA-BBBBB", f.record("connect", p.Bucket)
}
func (f fakeBackups) Confirm(context.Context, string) error { return f.record("confirm") }
func (f fakeBackups) StartHere() error                      { return f.record("start here") }
func (fakeBackups) Password() (string, error)               { return "AAAAA-BBBBB", nil }
func (f fakeBackups) Test(context.Context) error            { return f.record("test place") }
func (f fakeBackups) Disconnect(context.Context) error      { return f.record("disconnect place") }

func TestRestoreNeedsConfirmation(t *testing.T) {
	f := newLoggedInServer(t)
	for _, body := range []string{
		`{}`, `{"as":"shop","confirm":"shop"}`, `{"snapshot":"a","copy":"b","as":"new"}`,
		`{"snapshot":"a","as":"shop"}`, `{"snapshot":"a","as":"shop","confirm":"shpo"}`,
		`{"snapshot":"a"}`, `{"copy":"b","as":""}`, `{"copy":"b","as":".."}`, `{"copy":"b","as":"../sites"}`, `{"copy":"b","as":"/"}`,
	} {
		f.expect(400, "POST", "/api/projects/shop/restore", body)
	}
	f.expect(400, "DELETE", "/api/projects/shop/copies", `{"confirm":"other"}`)
	f.expect(400, "DELETE", "/api/backups/folders/pool/copies", `{"confirm":"pool"}`)
	if len(f.machine.actions) != 0 {
		t.Fatalf("refused requests still did %q", f.machine.actions)
	}
	f.expect(200, "POST", "/api/projects/shop/restore", `{"snapshot":"a","as":"shop","confirm":"shop"}`)
	f.expect(200, "POST", "/api/projects/shop/restore", `{"copy":"b","as":"other"}`)
	f.expect(200, "DELETE", "/api/backups/folders/pool/copies", `{"confirm":"delete"}`)
	if got := strings.Join(f.machine.actions, "|"); !strings.Contains(got, "restore snapshot") || !strings.Contains(got, "restore copy") || !strings.Contains(got, "delete copies of folder pool") {
		t.Errorf("actions %q", got)
	}
}

func TestTheOwnerCanStartNewBackupsAtAnOldPlace(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(200, "POST", "/api/backups/place/start", "")
	if got := strings.Join(f.machine.actions, "|"); !strings.Contains(got, "start here") {
		t.Errorf("actions %q", got)
	}
}

func TestShowingTheBackupPasswordLeavesATrace(t *testing.T) {
	f := newLoggedInServer(t)
	if got := f.expect(200, "POST", "/api/backups/place/password", ""); !strings.Contains(got, "AAAAA-BBBBB") {
		t.Errorf("answer %s", got)
	}
	var events []struct{ Message, Person string }
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/events", "")), &events); err != nil {
		t.Fatal(err)
	}
	if events[0].Message != "Showed the backup password" || events[0].Person != accounts.Owner {
		t.Errorf("last event %+v", events[0])
	}
	if slices.ContainsFunc(events, func(e struct{ Message, Person string }) bool { return strings.Contains(e.Message, "AAAAA") }) {
		t.Error("an event has the password")
	}
}

// A project under a new name must not come with the rights on a former project of that name.
func TestRestoringUnderANewNameStartsWithoutPeople(t *testing.T) {
	f := newLoggedInServer(t)
	_, id := f.newMember("lan", `{}`)
	if err := f.server.Accounts.SetRights(id, map[string]accounts.Right{"gone": accounts.Manage}); err != nil { // as after a restore
		t.Fatal(err)
	}
	f.expect(200, "POST", "/api/projects/shop/restore", `{"copy":"b","as":"gone"}`)
	if p, _ := f.server.Accounts.Find(id); len(p.Rights) != 0 {
		t.Errorf("rights %v", p.Rights)
	}
}
