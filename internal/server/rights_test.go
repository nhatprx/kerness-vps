package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"vps-control/internal/apps"
	"vps-control/internal/detect"
	"vps-control/internal/github"
	"vps-control/internal/store"
)

// lookingApps notes when somebody gets to look into a repository.
type lookingApps struct {
	fakeApps
	looked chan string
}

func (a lookingApps) Detect(_ context.Context, _, project string, _ apps.Source) (detect.Answer, error) {
	a.looked <- project
	return detect.Answer{}, nil
}

// slowly sends a request whose body comes only after meanwhile has run. The request has passed its rule by then.
func (f *fixture) slowly(method, path, body string, meanwhile func()) (status int, answer string) {
	f.t.Helper()
	reader, writer := io.Pipe()
	r := f.request(method, path, "")
	r.Body, r.GetBody, r.ContentLength = reader, nil, -1
	go func() {
		_, _ = io.WriteString(writer, body[:1])
		for range 200 { // until the handler waits for the rest
			f.server.requests.mu.Lock()
			open := len(f.server.requests.open)
			f.server.requests.mu.Unlock()
			if open > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		meanwhile()
		_, _ = io.WriteString(writer, body[1:])
		writer.Close()
	}()
	res, answer := f.send(r)
	return res.StatusCode, answer
}

// The deploy key of a project is for those who have it now, and not for whoever had one of the same name when the request began.
func TestLookingAsksForTheRightAgain(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newDeveloper("lan", 2)
	minh, _ := f.newDeveloper("minh", 2)
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	key, _ := lan.agent("claude", `"projects":["app"],"mayCreate":true`, memberPassword)
	looked := make(chan string, 9)
	f.server.Apps = lookingApps{fakeApps{f.machine}, looked}
	body := `{"repository":"minh/secret","branch":"main","private":true,"project":"app"}`
	exchange := func(from, to *fixture) func() {
		return func() {
			from.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
			to.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
		}
	}
	for who, one := range map[string]*fixture{"lan": lan, "the key of lan": key} {
		status, answer := one.slowly("POST", "/api/detect", body, exchange(lan, minh))
		if status != 403 || len(looked) > 0 {
			t.Errorf("%s = %d %s, and looked %d times with the key of minh", who, status, answer, len(looked))
		}
		for len(looked) > 0 {
			<-looked
		}
		exchange(minh, lan)()
	}
}

// A restored backup brings a person back with the password of before, but not what was made with it.
func TestKeysOfARemovedPersonStayGone(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newMember("lan", `{"shop":"manage"}`)
	key, _ := lan.agent("claude", `"projects":["shop"]`, memberPassword)
	key.expect(200, "GET", "/api/projects/shop/app", "")
	backup, err := store.Open(filepath.Join(t.TempDir(), "backup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	var people any
	if err := errors.Join(f.store.People(&people), backup.SetPeople(people)); err != nil {
		t.Fatal(err)
	}
	f.expect(200, "DELETE", "/api/people/"+id, "")
	if err := f.server.Accounts.Restore(backup); err != nil {
		t.Fatal(err)
	}
	if got := f.server.AgentKeys.Of(id); len(got) > 0 {
		t.Errorf("%+v works again", got)
	}
}

// Somebody can be removed while GitHub still answers about their account.
func TestNoGitHubAccountIsLeftOfARemovedPerson(t *testing.T) {
	f := newLoggedInServer(t)
	h := f.atHub()
	// GitHub, which takes its time to say who somebody is.
	asked, goOn := make(chan struct{}), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/user" {
			close(asked)
			<-goOn
		}
		h.Config.Handler.ServeHTTP(w, r)
	}))
	defer slow.Close()
	f.server.GitHub = github.Open(t.TempDir(), github.Endpoints{API: slow.URL + "/api", Web: slow.URL}, func() bool { return false }, func(string, bool) {})
	var start github.Start
	f.read(&start, f.expect(200, "POST", "/api/github/app", `{"organization":""}`))
	f.expect(200, "POST", "/api/github/finish", address(h.Create(start.URL, start.Manifest)))

	lan, id := f.newMember("lan", `{}`)
	back := lan.connectAs(h, "lan")
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := lan.request("POST", "/api/github/finish", address(back))
		if res, err := lan.client.Do(r); err == nil {
			res.Body.Close()
		}
	}()
	<-asked
	f.expect(200, "DELETE", "/api/people/"+id, "")
	close(goOn)
	<-done
	if got := f.server.GitHub.State(id, false, nil).Account; got != nil || h.People() != 0 {
		t.Errorf("the VPS still has the account %+v, and %d tokens work", got, h.People())
	}
}
