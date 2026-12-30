package host

import (
	"crypto/ed25519"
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

func TestOwnerFile(t *testing.T) {
	f := Folder(t.TempDir())
	if _, err := f.Owner(); !errors.Is(err, ErrNoOwner) {
		t.Error(err)
	}
	for _, name := range FileNames() { // as an installer does it
		if err := os.WriteFile(f.path(name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Owner(); !errors.Is(err, ErrNoOwner) {
		t.Error(err)
	}
	long := Owner{PasswordHash: "hash", HostKey: "key", Challenge: "one", Version: "1.0.1", Update: &UpdateStatus{Stage: "undone", Error: strings.Repeat("e", 5000)}}
	short := Owner{PasswordHash: "hash2", HostKey: "key", Challenge: "two", Version: "1.0.1"}
	for _, want := range []Owner{long, short} {
		if err := f.SaveOwner(want); err != nil {
			t.Fatal(err)
		}
		if got, err := f.Owner(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%+v, %v", got, err)
		}
	}
}

// A power cut can leave half of a file, but only one of the two is written at a time.
func TestOwnerSurvivesAPowerCut(t *testing.T) {
	for _, damaged := range FileNames()[:2] {
		for _, content := range []string{"", `{"passwordHash":"ne`, "\x00\x00\x00\x00"} {
			f := Folder(t.TempDir())
			if err := f.SaveOwner(Owner{PasswordHash: "hash"}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.path(damaged), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := f.Owner(); err != nil || got.PasswordHash != "hash" {
				t.Errorf("%s with %q: %+v, %v", damaged, content, got, err)
			}
		}
	}
	f := Folder(t.TempDir())
	if err := os.WriteFile(f.path(ownerFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Owner(); err == nil || errors.Is(err, ErrNoOwner) { // that would mean that no password is needed
		t.Errorf("a damaged file: %v", err)
	}
}

func TestOwnerCannotDrawOnTheScreen(t *testing.T) {
	f := Folder(t.TempDir())
	if err := f.SaveOwner(Owner{Version: "1.0.1\x1b[2J", Update: &UpdateStatus{Error: "a\r\nb"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Owner(); err != nil || got.Version != "1.0.1[2J" || got.Update.Error != "ab" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestOrderFile(t *testing.T) {
	f := Folder(t.TempDir())
	order := Order{ID: "1", Action: OrderUpdate, Body: "1.0.2", Challenge: "c", Signature: []byte("s")}
	if err := f.PutOrder(order); !errors.Is(err, ErrNoFolder) { // it would be readable for everybody
		t.Errorf("without the file of the installer: %v", err)
	}
	if o, _, err := f.TakeOrder(); o != nil || err != nil {
		t.Errorf("%+v, %v", o, err)
	}
	if err := os.WriteFile(f.path(orderFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if o, _, err := f.TakeOrder(); o != nil || err != nil {
		t.Errorf("%+v, %v", o, err)
	}
	if err := f.PutOrder(order); err != nil {
		t.Fatal(err)
	}
	if o, at, err := f.TakeOrder(); err != nil || o == nil || !reflect.DeepEqual(*o, order) || time.Since(at) > time.Minute {
		t.Errorf("%+v, %v, %v", o, at, err)
	}
	if o, _, err := f.TakeOrder(); o != nil || err != nil {
		t.Errorf("a second time: %+v, %v", o, err)
	}
}

func TestOnlyASanePlainFileIsAnOrder(t *testing.T) {
	f := Folder(t.TempDir())
	for _, content := range []string{"{", "null{", strings.Repeat(" ", maxFile+1)} {
		if err := os.WriteFile(f.path(orderFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if o, _, err := f.TakeOrder(); o != nil || err == nil {
			t.Errorf("%.10q: %+v, %v", content, o, err)
		}
		if info, err := os.Stat(f.path(orderFile)); err != nil || info.Size() != 0 {
			t.Errorf("%.10q is still there: %v", content, err)
		}
	}
	if err := os.Remove(f.path(orderFile)); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte(`{"id":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, f.path(orderFile)); err != nil {
		t.Skip("This account may not make links")
	}
	if o, _, _ := f.TakeOrder(); o != nil {
		t.Errorf("followed a link: %+v", o)
	}
	if err := f.PutOrder(Order{ID: "2"}); err == nil {
		t.Error("wrote through a link")
	}
	if raw, _ := os.ReadFile(secret); string(raw) != `{"id":"1"}` {
		t.Errorf("changed the other file to %q", raw)
	}
}

func TestAnswerFile(t *testing.T) {
	f := Folder(t.TempDir())
	if d, err := f.Answer("1"); d != nil || err != nil {
		t.Errorf("%+v, %v", d, err)
	}
	if err := f.PutAnswer(OrderDone{ID: "1", Error: "no"}); err != nil {
		t.Fatal(err)
	}
	if d, err := f.Answer("1"); err != nil || d == nil || d.Error != "no" {
		t.Errorf("%+v, %v", d, err)
	}
	if d, err := f.Answer("2"); d != nil || err != nil {
		t.Errorf("an old answer: %+v, %v", d, err)
	}
}
