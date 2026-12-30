package host

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func keyLine(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) + " vps-control", private
}

func TestParseKey(t *testing.T) {
	line, private := keyLine(t)
	o := Order{Action: OrderUpdate, Body: "1.0.1", Challenge: "c"}
	o.Signature = ed25519.Sign(private, []byte("vps-control order v1\nc\nupdate\n1.0.1"))
	if key, err := ParseKey(line); err != nil || !o.IsSignedBy(key) {
		t.Errorf("%v", err)
	}
	for _, bad := range []string{"", "ssh-ed25519", "ssh-ed25519 AAAA", `command="x" ` + line, line + "\n" + line, "\x1b[2J" + line, line + strings.Repeat("x", 400),
		"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQC7"} {
		if _, err := ParseKey(bad); !errors.Is(err, ErrBadKey) {
			t.Errorf("%.50q: %v", bad, err)
		}
	}
}

func TestNothingElseHasTheSameSignature(t *testing.T) {
	line, private := keyLine(t)
	key, _ := ParseKey(line)
	o := Order{Action: OrderUpdate, Body: "1.0.1", Challenge: "c"}
	o.Signature = ed25519.Sign(private, o.SignedText())
	for _, other := range []Order{{Action: OrderPassword, Body: o.Body, Challenge: o.Challenge}, {Action: o.Action, Body: "1.0.2", Challenge: o.Challenge}, {Action: o.Action, Body: o.Body, Challenge: "d"}} {
		if other.Signature = o.Signature; other.IsSignedBy(key) {
			t.Errorf("%+v", other)
		}
	}
	if o.Signature = nil; o.IsSignedBy(key) || o.IsSignedBy(nil) {
		t.Error("without a signature")
	}
}

// saved is what internal/hostkey reads.
func saved(t *testing.T, f Folder) (o Owner) {
	t.Helper()
	raw, err := os.ReadFile(f.path(OwnerFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatalf("%v in %.100q", err, raw)
	}
	return o
}

func put(t *testing.T, f Folder, name, content string) {
	t.Helper()
	if err := os.WriteFile(f.path(name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerFile(t *testing.T) {
	f := Folder(t.TempDir())
	long := Owner{PasswordHash: "hash", HostKey: "key", Challenge: "one", Version: "1.0.1", Update: &UpdateStatus{Stage: "undone", Error: strings.Repeat("e", 5000)}}
	short := Owner{PasswordHash: "hash2", HostKey: "key", Challenge: "two", Version: "1.0.1"}
	for _, want := range []Owner{long, short} {
		if err := f.SaveOwner(want); err != nil {
			t.Fatal(err)
		}
		if got := saved(t, f); !reflect.DeepEqual(got, want) {
			t.Errorf("%+v", got)
		}
	}
	if err := f.SaveOwner(Owner{Version: strings.Repeat("x", 20<<10)}); err == nil {
		t.Error("saved far more than an owner needs")
	}
}

// A power cut can leave half of a file, but only one of the two is written at a time.
func TestOwnerSurvivesAPowerCut(t *testing.T) {
	for _, damaged := range OwnerFiles() {
		for _, content := range []string{"", `{"passwordHash":"ne`, "\x00\x00\x00\x00"} {
			f := Folder(t.TempDir())
			if err := f.SaveOwner(Owner{PasswordHash: "hash"}); err != nil {
				t.Fatal(err)
			}
			put(t, f, damaged, content)
			if err := f.Repair(); err != nil {
				t.Fatal(err)
			}
			if got := saved(t, f); got.PasswordHash != "hash" {
				t.Errorf("%s with %q: %+v", damaged, content, got)
			}
		}
	}
	f := Folder(t.TempDir())
	if err := f.Repair(); err != nil { // the first start
		t.Error(err)
	}
	for _, name := range OwnerFiles() { // as an installer makes them
		put(t, f, name, "")
	}
	if err := f.Repair(); err != nil {
		t.Error(err)
	}
}

func TestOrderFile(t *testing.T) {
	f := Folder(t.TempDir())
	if o, _, err := f.Order(); o != nil || err != nil {
		t.Errorf("%+v, %v", o, err)
	}
	put(t, f, OrderFile, `{"id":"1","action":"update"}`)
	for range 2 {
		if o, at, err := f.Order(); err != nil || o == nil || o.ID != "1" || time.Since(at) > time.Minute {
			t.Errorf("%+v, %v, %v", o, at, err)
		}
	}
	if err := f.RemoveOrder(); err != nil {
		t.Fatal(err)
	}
	if o, _, err := f.Order(); o != nil || err != nil {
		t.Errorf("a second time: %+v, %v", o, err)
	}
	if err := f.RemoveOrder(); err == nil {
		t.Error("who took it back does not want it to be sent")
	}
}

func TestOnlyASanePlainFileIsAnOrder(t *testing.T) {
	f := Folder(t.TempDir())
	for _, content := range []string{"", "{", "null{", strings.Repeat(" ", MaxOrderBytes) + "{}"} {
		put(t, f, OrderFile, content)
		if o, _, err := f.Order(); o != nil || err == nil {
			t.Errorf("%.10q: %+v, %v", content, o, err)
		}
	}
	if err := os.Remove(f.path(OrderFile)); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte(`{"id":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{OrderFile, OwnerFile} {
		if err := os.Symlink(secret, f.path(name)); err != nil {
			t.Skip("This account may not make links")
		}
	}
	if o, _, _ := f.Order(); o != nil {
		t.Errorf("followed a link: %+v", o)
	}
	if err := f.SaveOwner(Owner{}); err == nil {
		t.Error("wrote through a link")
	}
	if raw, _ := os.ReadFile(secret); string(raw) != `{"id":"1"}` {
		t.Errorf("changed the other file to %q", raw)
	}
}

func TestAnswerFile(t *testing.T) {
	f := Folder(t.TempDir())
	if err := f.PutAnswer(OrderDone{ID: "1"}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(f.path(AnswerFile)); err == nil {
		t.Error("made a file for an answer that nobody waits for")
	}
	put(t, f, AnswerFile, "")
	if err := f.PutAnswer(OrderDone{ID: "1", Error: "no"}); err != nil {
		t.Fatal(err)
	}
	var d OrderDone
	if raw, err := os.ReadFile(f.path(AnswerFile)); err != nil || json.Unmarshal(raw, &d) != nil || d != (OrderDone{ID: "1", Error: "no"}) {
		t.Errorf("%q, %v", raw, err)
	}
}
