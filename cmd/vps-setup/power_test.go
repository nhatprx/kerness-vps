package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/config"
	orders "vps-control/internal/host"
	"vps-control/internal/hostkey"
)

func init() { // for all tests, because they run side by side
	newsWithin, dashboardWithin, orderWithin, oneOrder, offWithin = 200*time.Millisecond, 100*time.Millisecond, 3*time.Second, time.Second, 100*time.Millisecond
	findPlaces = func() []place { return nil }
}

const ownPassword = "the right one"

var rightHash = sync.OnceValue(func() string { return config.HashPassword(ownPassword) })

func storeFor(t *testing.T) hostkey.Store {
	t.Helper()
	return hostkey.Store{Folder: filepath.Join(t.TempDir(), "own"), Agent: t.TempDir()}
}

// tells is what the agent does with the news of the VPS.
func tells(t *testing.T, store hostkey.Store, owner orders.Owner) {
	t.Helper()
	if err := orders.Folder(store.Agent).SaveOwner(owner); err != nil {
		t.Fatal(err)
	}
}

// isKnown gives this computer a key that the VPS obeys, and the password.
func isKnown(t *testing.T, store hostkey.Store) (owner orders.Owner) {
	t.Helper()
	public, err := store.Make()
	if err != nil {
		t.Fatal(err)
	}
	owner = orders.Owner{PasswordHash: rightHash(), HostKey: public, Challenge: "first", Version: "1.0.1"}
	tells(t, store, owner)
	return owner
}

// living is a computer with one VPS that has an agent. The VPS takes orders while it is on.
type living struct {
	*computerOf
	files   hostkey.Store // of the VPS that takes orders
	t       *testing.T
	lock    sync.Mutex
	owner   orders.Owner
	refuses string
	said    []string // the orders that it got
	onStop  func() error
	onStart func() error
	isOn    bool
}

func live(t *testing.T, state string, owner orders.Owner) *living {
	files := storeFor(t)
	l := &living{t: t, files: files, computerOf: &computerOf{store: files, vpss: []vps{{Name: "vps", ID: "1", State: state, IsMain: true}}}, owner: owner, isOn: state == "running"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		files := orders.Folder(l.files.Agent)
		for ; ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
			l.lock.Lock()
			if order, _, err := files.Order(); l.isOn && err == nil && order != nil && files.RemoveOrder() == nil {
				_ = files.PutAnswer(orders.OrderDone{ID: order.ID, Error: l.obey(*order)})
			}
			l.lock.Unlock()
		}
	}()
	return l
}

func (l *living) obey(order orders.Order) string {
	l.said = append(l.said, order.Action)
	if l.owner.HostKey == "" && order.Action == orders.OrderKey {
		l.owner.HostKey = order.Body
	} else if key, err := orders.ParseKey(l.owner.HostKey); err != nil || !order.IsSignedBy(key) || order.Challenge != l.owner.Challenge {
		return "not signed"
	}
	if l.refuses != "" {
		return l.refuses
	}
	if order.Action == orders.OrderPassword {
		l.owner.PasswordHash = order.Body
	}
	l.owner.Challenge += "+"
	tells(l.t, l.files, l.owner)
	return ""
}

func (l *living) turn(isOn bool) {
	l.lock.Lock()
	defer l.lock.Unlock()
	if l.isOn = isOn; isOn && l.owner.PasswordHash != "" {
		tells(l.t, l.files, l.owner)
	}
}

func (l *living) start(ctx context.Context, v vps) error {
	_ = l.computerOf.start(ctx, v)
	if l.onStart != nil {
		if err := l.onStart(); err != nil {
			return err
		}
	}
	l.turn(true)
	return nil
}

func (l *living) stop(ctx context.Context, v vps) error {
	_ = l.computerOf.stop(ctx, v)
	if l.onStop != nil {
		if err := l.onStop(); err != nil {
			return err
		}
	}
	l.turn(false)
	return nil
}

func (l *living) got() string { l.lock.Lock(); defer l.lock.Unlock(); return strings.Join(l.said, " ") }

// types runs a command, and lines are what somebody types.
func (l *living) types(command, lines string) (code int, err error, shown string) {
	l.t.Helper()
	l.did = nil
	s, all := talk(l.t, exchange{"", lines})
	a := appOn(l, s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		l.lock.Lock()
		defer l.lock.Unlock()
		if !l.isOn {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer server.Close()
	a.dashboard = server.URL
	code, err = a.run(l.t.Context(), strings.Fields(command))
	if err == nil && len(a.undo.list) > 0 {
		l.t.Errorf("%s: Ctrl+C would still turn it off later", command)
	}
	return code, err, strings.Join(strings.Fields(all()), " ")
}

func (l *living) does(command, lines string, wantCode int, wantDid, says string) {
	l.t.Helper()
	code, err, shown := l.types(command, lines)
	if err != nil {
		shown += " " + err.Error()
	}
	if got := strings.Join(l.did, "|"); code != wantCode || got != wantDid || !strings.Contains(shown, says) {
		l.t.Errorf("%s: %d %v, did %q, want %q and %q in\n%s", command, code, err, got, wantDid, says, shown)
	}
}

func TestPowerNeedsKeyAndPassword(t *testing.T) {
	for _, tc := range []struct{ command, state, did, says string }{
		{"start", "off", "start 1", "vps runs Dashboard"},
		{"start vps", "saved", "start 1", "vps runs Dashboard"},
		{"stop", "running", "stop 1", "vps is off Data"},
		{"restart", "running", "stop 1|start 1", "vps runs again"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			l := live(t, tc.state, orders.Owner{})
			l.owner = isKnown(t, l.store)
			l.does(tc.command, ownPassword+"\n", exitDone, tc.did, "SSH key detected "+l.store.KeyFile())
			l.does(tc.command, "wrong\n"+ownPassword+"\n", exitDone, tc.did, tc.says)

			// Nothing happens without the right password, and after some tries nobody looks at it any more.
			l.does(tc.command, "", exitFailed, "", "terminal window")
			l.does(tc.command, "wrong\n", exitFailed, "", "That is not the password. You have 4 more tries")
			l.does(tc.command, "w2\nw3\nw4\nw5\n"+ownPassword+"\n", exitFailed, "", "There were too many wrong passwords. Wait ")

			// Without the key, nobody is asked for a password.
			if err := os.Remove(filepath.Join(l.store.Folder, "host-key")); err != nil {
				t.Fatal(err)
			}
			code, err, shown := l.types(tc.command, ownPassword+"\n")
			if wantError(t, err, "No SSH key detected on this computer"); code != exitFailed || len(l.did) > 0 || strings.Contains(shown, "It is needed") {
				t.Errorf("%d, did %q\n%s", code, l.did, shown)
			}
		})
	}
}

// Each VPS has an SSH key, a password and tries of its own. Whatever is done with web, nothing of the main one changes, and
// what fits the main one is worth nothing for web.
func TestPowerOfTheSecondVPS(t *testing.T) {
	const ofMain, fresh = "that of the main one", "a new password"
	l := live(t, "running", orders.Owner{})
	l.files.Spare = spareNameFor("web")
	l.store, l.stores = storeFor(t), map[string]hostkey.Store{"web": l.files}
	l.vpss = append(l.vpss, vps{Name: "web", ID: "2", State: "running"})
	l.owner = isKnown(t, l.files)
	main := isKnown(t, l.store)
	main.PasswordHash = config.HashPassword(ofMain)
	tells(t, l.store, main)
	content := func() string {
		var all strings.Builder
		for _, folder := range []string{l.store.Folder, l.store.Agent} {
			entries, _ := os.ReadDir(folder)
			for _, entry := range entries {
				raw, _ := os.ReadFile(filepath.Join(folder, entry.Name()))
				all.WriteString(entry.Name() + " " + string(raw) + "\n")
			}
		}
		return all.String()
	}
	before := content()
	l.does("stop web", ofMain+"\n", exitFailed, "", "That is not the password")
	l.does("restart web", ownPassword+"\n", exitDone, "stop 2|start 2", "web runs again")
	l.does("reset-password web", fresh+"\n"+fresh+"\n", exitDone, "", "The new password works")
	l.does("stop web", fresh+"\n", exitDone, "stop 2", "web is off")
	l.vpss[1].State = "off"
	l.does("start web", fresh+"\n", exitDone, "start 2", "web runs")
	l.does("start web", "w1\nw2\nw3\nw4\nw5\nw6\n", exitFailed, "", "There were too many wrong passwords")
	if after := content(); after != before || l.got() != orders.OrderPassword {
		t.Errorf("orders %s, the files of the main VPS before:\n%s\nafter:\n%s", l.got(), before, after)
	}
	l.does("stop vps", ofMain+"\n", exitDone, "stop 1", "vps is off")
	if err := os.Remove(l.files.KeyFile()); err != nil {
		t.Fatal(err)
	}
	l.does("start web", fresh+"\n", exitFailed, "", "vps-spare-key-web.txt")
	l.does("stop vps", ofMain+"\n", exitDone, "stop 1", "vps is off")
}

// Without it, the VPS would go on or off although the state is right already.
func TestPowerWithNothingToDo(t *testing.T) {
	l := live(t, "running", orders.Owner{})
	l.does("start", "", exitDone, "", "vps runs already")
	l.vpss = append(l.vpss, vps{Name: "web", ID: "2", State: "running"}, vps{Name: "left"})
	l.does("start", "", exitDone, "", "Everything runs already")
	l.vpss[0].State, l.vpss[1].State = "off", "off"
	l.does("stop", "", exitDone, "", "Everything is off already")
	l.does("restart vps", "", exitDone, "", "vps is off")
	l.does("stop left", "", exitFailed, "", "Only files are left")
	l.vpss[1].State = "running"
	l.owner = isKnown(t, l.store)
	l.stores = map[string]hostkey.Store{"web": l.store}
	l.does("stop", "web\n"+ownPassword+"\n", exitDone, "stop 2", "web is off")
	l.does("start", "web\nvps\n"+ownPassword+"\n", exitDone, "start 1", "web is running already. Choose another one")
}

// A VPS of version 1.0.0 has told nobody its password.
func TestPowerOfTheFirstVersion(t *testing.T) {
	l := live(t, "off", orders.Owner{})
	l.does("start", "", exitDone, "start 1", "Nobody was asked for it")
	if _, err := l.store.Find(nil); err != nil {
		t.Errorf("the key for later: %v", err)
	}
	for _, state := range []string{"running", "off"} {
		l.vpss[0].State = state
		for _, command := range []string{"stop", "restart", "reset-password", "autostart on", "key"} {
			if state == "off" && (command == "stop" || command == "restart") {
				continue
			}
			l.does(command, "a new password\na new password\n", exitFailed, "", "Update")
		}
	}
	if l.got() != "" {
		t.Errorf("orders: %s", l.got())
	}

	// The VPS was updated while it was off here, and says it at the next start. Then it gets the key.
	l.owner, l.vpss[0].State = orders.Owner{PasswordHash: rightHash(), Challenge: "first"}, "off"
	l.turn(false)
	code, err, shown := l.types("start", "")
	if code != exitDone || err != nil || l.got() != "key" || l.owner.HostKey == "" || strings.Contains(shown, "Nobody was asked") {
		t.Errorf("%d, %v, orders %s\n%s", code, err, l.got(), shown)
	}
	l.vpss[0].State = "running"
	l.does("stop", ownPassword+"\n", exitDone, "stop 1", "vps is off")
}

// The VPS knows its password, but the key could not be given in the update.
func TestKeyIsGivenLater(t *testing.T) {
	l := live(t, "off", orders.Owner{PasswordHash: rightHash(), Challenge: "first"})
	tells(t, l.store, l.owner)
	l.does("start", ownPassword+"\n", exitDone, "start 1", "vps runs")
	if l.got() != "key" {
		t.Errorf("orders: %s", l.got())
	}

	l = live(t, "running", orders.Owner{PasswordHash: rightHash(), Challenge: "first"})
	tells(t, l.store, l.owner)
	l.does("stop", ownPassword+"\n", exitDone, "stop 1", "vps is off")
	if l.got() != "key" {
		t.Errorf("orders: %s", l.got())
	}
}

func TestResetPassword(t *testing.T) {
	const fresh = "a new password"
	l := live(t, "running", orders.Owner{})
	l.owner = isKnown(t, l.store)
	for range 5 { // whoever has forgotten it has tried some
		_ = l.store.CheckPassword("wrong")
	}
	l.does("reset-password", "short\n"+fresh+"\n"+fresh+"\n", exitDone, "", "The new password works")
	if err := l.store.CheckPassword(fresh); err != nil || l.got() != orders.OrderPassword || strings.Contains(l.owner.PasswordHash, fresh) || !strings.HasPrefix(l.owner.PasswordHash, "argon2id:") {
		t.Errorf("%v, orders %s, hash %s", err, l.got(), l.owner.PasswordHash)
	}
	l.does("reset-password", fresh+"\nanother one\n", exitFailed, "", "The two are not the same")

	// One that is off is on only for this.
	const other = "another password"
	l.vpss[0].State = "off"
	l.turn(false)
	l.does("reset-password", other+"\n"+other+"\n", exitDone, "start 1|stop 1", "Turn it on")
	if err := l.store.CheckPassword(other); err != nil {
		t.Error(err)
	}
	l.refuses = "The disk is full"
	l.does("reset-password", fresh+"\n"+fresh+"\n", exitFailed, "start 1|stop 1", "The disk is full")
	l.refuses = ""
	l.onStart = func() error { return errors.New("no memory") }
	l.does("reset-password", fresh+"\n"+fresh+"\n", exitFailed, "start 1|stop 1", "no memory")
	l.onStart = nil
	stops := 0
	l.onStop = func() error { // Ubuntu does not listen yet
		if stops++; stops == 1 {
			return errors.New("The device is not ready")
		}
		return nil
	}
	l.does("reset-password", fresh+"\n"+fresh+"\n", exitDone, "start 1|stop 1|stop 1", "The new password works")
	if err := l.store.CheckPassword(fresh); err != nil {
		t.Error(err)
	}
}

// Ctrl+C ends the program while the VPS is on only for this.
func TestResetPasswordIsStopped(t *testing.T) {
	l := live(t, "off", orders.Owner{})
	l.owner = isKnown(t, l.store)
	s, _ := talk(t)
	a := appOn(l, s)
	started, end := make(chan struct{}), make(chan struct{})
	l.onStart = func() error { close(started); <-end; return nil }
	go func() { _ = a.changePassword(context.Background(), l.vpss[0], l.store, "hash") }()
	<-started
	stopped := make(chan struct{})
	go func() { a.undo.stop(); close(stopped) }() // as main does it, and then the program ends
	time.Sleep(50 * time.Millisecond)
	select {
	case <-stopped:
		t.Error("it was turned off before it was on, and so it stays on")
	default:
	}
	close(end)
	<-stopped
	l.lock.Lock()
	defer l.lock.Unlock()
	if l.isOn || l.owner.PasswordHash != rightHash() {
		t.Errorf("on: %v, did %q", l.isOn, l.did)
	}
}

func TestAutostartNeedsTheKey(t *testing.T) {
	l := live(t, "off", orders.Owner{})
	l.owner = isKnown(t, l.store)
	l.does("autostart on", "", exitDone, "autostart 1 true", "SSH key detected, and it fits")
	if err := os.Remove(filepath.Join(l.store.Folder, "host-key")); err != nil {
		t.Fatal(err)
	}
	l.does("autostart off", "", exitFailed, "", "No SSH key detected")
	l.does("autostart", "", exitDone, "", "vps on") // a look needs nothing
}

func TestSpareKey(t *testing.T) {
	stick, folder := t.TempDir(), t.TempDir()
	before := findPlaces
	findPlaces = func() []place { return []place{{"USB stick D:", "", "safest", stick}} }
	defer func() { findPlaces = before }()
	l := live(t, "off", orders.Owner{})
	l.note = filepath.Join(t.TempDir(), spareNoteFile)
	l.owner = isKnown(t, l.store)
	if hasSpare(l, mainVPS) {
		t.Error("nobody has saved one")
	}
	l.does("key", "1\n", exitDone, "", "The spare key is saved")
	if !hasSpare(l, mainVPS) {
		t.Error("nobody will know that there is one")
	}
	l.does("key", "2\nrelative\n"+filepath.Join(folder, "gone")+"\n"+folder+"\n", exitDone, "", "There is no folder")
	for _, place := range []string{stick, folder} { // it brings the key back
		if err := os.Remove(filepath.Join(l.store.Folder, "host-key")); err != nil {
			t.Fatal(err)
		}
		if found, err := l.store.Find([]string{place}); err != nil || found.Public != l.owner.HostKey {
			t.Error(found, err)
		}
	}
	l.does("key", "1\n", exitFailed, "", "already, and it was not changed")
}

// offerKey runs in each update, also of a computer whose VPS is off or old.
func TestOfferKey(t *testing.T) {
	old := &computerOf{store: storeFor(t)}
	for range 2 { // it comes again
		if err := offerKey(t.Context(), old); err != nil {
			t.Error(err)
		}
	}
	if _, err := old.store.Find(nil); err != nil {
		t.Errorf("the key for later: %v", err)
	}
	tells(t, old.store, orders.Owner{PasswordHash: "hash", Challenge: "first"}) // the VPS was updated, and is off
	short, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := offerKey(short, old); err != nil {
		t.Error(err)
	}
	if left, _, _ := orders.Folder(old.store.Agent).Order(); left != nil {
		t.Error("an order was left behind")
	}

	on := live(t, "running", orders.Owner{PasswordHash: "hash", Challenge: "first"})
	tells(t, on.store, on.owner)
	for range 2 {
		if err := offerKey(t.Context(), on); err != nil {
			t.Error(err)
		}
	}
	if on.got() != "key" || on.owner.HostKey == "" {
		t.Errorf("orders %s", on.got())
	}

	// A VPS that obeys another key, for example that of a spare file, is left alone.
	other := storeFor(t)
	tells(t, other, on.owner)
	if err := offerKey(t.Context(), &computerOf{store: other}); err != nil {
		t.Error(err)
	}
	if _, err := other.Find(nil); !errors.Is(err, hostkey.ErrNoKey) {
		t.Errorf("a key that is of no use: %v", err)
	}
	nobody := hostkey.Store{Folder: filepath.Join(t.TempDir(), "own"), Agent: filepath.Join(t.TempDir(), "gone")}
	if err := offerKey(t.Context(), &computerOf{store: nobody}); err != nil || exists(nobody.Folder) {
		t.Errorf("a computer without an agent: %v", err)
	}
	if err := offerKey(t.Context(), noKeys{}); err == nil {
		t.Error("nobody hears that the folder is not ours")
	}
}

type noKeys struct{}

func (noKeys) keys(vps) (hostkey.Store, error) { return hostkey.Store{}, errors.New(madeBySomebody) }

const madeBySomebody = "somebody else has made this folder"

func TestIsOff(t *testing.T) {
	for state, want := range map[string]bool{"off": true, "saved": true, "stopped": true, "stopped (no memory)": true, "running": false, "starting": false, "stopping": false, "paused": false, "": false} {
		if got := (vps{State: state}).isOff(); got != want {
			t.Errorf("%q: %v", state, got)
		}
	}
}
