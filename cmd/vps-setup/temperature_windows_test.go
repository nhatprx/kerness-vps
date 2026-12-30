package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"

	"vps-control/internal/temperature"
)

// givePawnIO installs the driver, for us or for somebody else.
func (w *world) givePawnIO(version string, isOurs bool) {
	w.t.Helper()
	uninstaller := filepath.Join(w.pc.programFiles, pawnioFolder, "uninstall.exe")
	w.put(uninstaller)
	setValue(w.t, w.pc.machine, pawnioKey, "DisplayVersion", version)
	if isOurs {
		write(w.t, filepath.Join(w.temperatureDir(), madeByUs), version)
	}
	w.pc.reader.run = func(_ context.Context, program string, args ...string) (int, error) {
		if program != uninstaller || !slices.Equal(args, []string{"-uninstall", "-silent"}) {
			return 0, fmt.Errorf("ran %s %q", program, args)
		}
		if w.reader != "" {
			return 0, errors.New("the service still has the driver open")
		}
		w.takePawnIO()
		return 0, os.RemoveAll(filepath.Dir(uninstaller))
	}
}

func (w *world) takePawnIO() { deleteKey(w.pc.machine.path + pawnioKey) }

func (w *world) hasPawnIO() bool {
	version, err := w.pawnIO()
	if err != nil {
		w.t.Fatal(err)
	}
	return version != ""
}

// put a reading on the board, as the service does it.
func (w *world) reads(r temperature.Reading) {
	w.t.Helper()
	r.At = temperature.Now()
	board := w.pc.reader.board
	key, _, err := registry.CreateKey(board.Root, board.Path, registry.SET_VALUE)
	if err != nil {
		w.t.Fatal(err)
	}
	defer key.Close()
	text := fmt.Sprintf(`{"at":%d,"celsius":%v,"problem":%q}`, r.At, r.Celsius, r.Problem)
	if err := key.SetStringValue("Reading", text); err != nil {
		w.t.Fatal(err)
	}
}

func modulesZip(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, name := range []string{"IntelMSR.bin", "AMDFamily17.bin"} {
		file, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write([]byte("module " + name))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// newWarmWorld is a PC with a VPS, where turning it on works. ran has what was started.
func newWarmWorld(t *testing.T) (w *world, ran *[]string) {
	t.Helper()
	quick(t)
	w, ran = newWorld(t), new([]string)
	w.save()
	w.service = "running"
	w.put(filepath.Join(w.programDir(), setupFile))
	const cpu = `HARDWARE\DESCRIPTION\System\CentralProcessor\0`
	setValue(t, w.pc.machine, cpu, "VendorIdentifier", "GenuineIntel")
	setValue(t, w.pc.machine, cpu, "Identifier", "Intel64 Family 6 Model 183 Stepping 1")
	setValue(t, w.pc.machine, cpu, "ProcessorNameString", "Intel(R) Core(TM) i5-14600K")
	w.pc.reader.get = func(_ context.Context, d download) ([]byte, error) {
		if d == pawnioModules {
			return modulesZip(t), nil
		}
		return []byte("the installer"), nil
	}
	w.pc.reader.isSigned = func(path string) error {
		if raw, err := os.ReadFile(path); err != nil || string(raw) != "the installer" {
			return fmt.Errorf("%q, %v", raw, err)
		}
		return nil
	}
	w.pc.reader.run = func(_ context.Context, program string, args ...string) (int, error) {
		if args[0] == "-uninstall" {
			w.takePawnIO()
			return 0, nil
		}
		*ran = append(*ran, filepath.Base(program)+" "+strings.Join(args, " "))
		if !exists(filepath.Join(w.temperatureDir(), madeByUs)) {
			t.Error("a power cut now would leave a driver that nobody knows about")
		}
		w.givePawnIO(pawnioSetup.version, false)
		return 0, nil
	}
	w.pc.reader.register = func(program string) error {
		if program != filepath.Join(w.programDir(), setupFile) {
			return errors.New("registered " + program)
		}
		w.reader = "running"
		w.reads(temperature.Reading{Celsius: 47})
		return nil
	}
	return w, ran
}

const down, enter = "\x1b[B", "\r"

func (w *world) turn(args string, exchanges ...exchange) (code int, err error, shown string) {
	w.t.Helper()
	s, show := talk(w.t, exchanges...)
	w.screen = s
	code, err = appOn(w.installer, s).run(w.t.Context(), strings.Fields("temperature "+args))
	return code, err, show()
}

var agrees = exchange{"leave everything as it is", down + enter}

func TestTemperatureOnAndOff(t *testing.T) {
	w, ran := newWarmWorld(t)
	code, err, shown := w.turn("on", agrees)
	if code != exitDone || err != nil || !strings.Contains(shown, "Your CPU has 47 °C") || !strings.Contains(shown, "made by others") || !strings.Contains(shown, "kernel driver") {
		t.Fatalf("%d, %v\n%s", code, err, shown)
	}
	if !slices.Equal(*ran, []string{"PawnIO_setup.exe -install -silent"}) {
		t.Errorf("ran %q", *ran)
	}
	if raw, err := os.ReadFile(filepath.Join(w.temperatureDir(), "IntelMSR.bin")); string(raw) != "module IntelMSR.bin" {
		t.Errorf("the module: %q, %v", raw, err)
	}
	if left, _ := filepath.Glob(filepath.Join(literal(w.pc.programFiles), temporary+"*")); len(left) > 0 {
		t.Errorf("left %q", left)
	}
	if _, err, shown := w.turn(""); err != nil || !strings.Contains(shown, "47 °C") || !strings.Contains(shown, "installed by VPS Control") || !strings.Contains(shown, "i5-14600K") {
		t.Errorf("%v\n%s", err, shown)
	}
	if _, err, shown := w.turn("on"); err != nil || !strings.Contains(shown, "on already") {
		t.Errorf("again: %v\n%s", err, shown)
	}
	if code, err, shown := w.turn("off"); code != exitDone || err != nil || strings.Contains(shown, "It stays") {
		t.Errorf("off: %d, %v\n%s", code, err, shown)
	}
	if _, isThere := w.pc.reader.board.Latest(); w.hasPawnIO() || w.reader != "" || exists(w.temperatureDir()) || isThere {
		t.Error("something is left")
	}
	if _, err, shown := w.turn("off"); err != nil || !strings.Contains(shown, "off already") {
		t.Errorf("off again: %v\n%s", err, shown)
	}
}

func TestTemperatureWithoutAgreement(t *testing.T) {
	w, ran := newWarmWorld(t)
	if code, err, _ := w.turn("on", exchange{"leave everything as it is", enter}); code != exitDone || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	if w.hasPawnIO() || w.reader != "" || exists(w.temperatureDir()) || len(*ran) > 0 {
		t.Error("it did something without a yes")
	}
}

// Another program may need it, such as one that shows all sensors.
func TestAPawnIOOfSomebodyElseStays(t *testing.T) {
	w, ran := newWarmWorld(t)
	w.givePawnIO("2.1.0", false)
	if code, err, shown := w.turn("on", agrees); code != exitDone || err != nil || !strings.Contains(shown, "on this PC already (2.1.0)") {
		t.Fatalf("%d, %v\n%s", code, err, shown)
	}
	if _, err, shown := w.turn("off"); err != nil || !strings.Contains(shown, "It stays") || !w.hasPawnIO() || w.reader != "" || len(*ran) > 0 {
		t.Errorf("off: %v, ran %q\n%s", err, *ran, shown)
	}
	// Ours was replaced by a newer one.
	w.reader = "running"
	write(t, filepath.Join(w.temperatureDir(), madeByUs), pawnioSetup.version)
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || !w.hasPawnIO() || w.reader != "" || exists(w.temperatureDir()) {
		t.Errorf("uninstall: %d, %v\n%s", code, err, shown)
	}
}

func TestTemperatureThatDoesNotWorkIsUndone(t *testing.T) {
	for name, tc := range map[string]struct {
		breakIt func(*world)
		want    string
	}{
		"another file at GitHub": {func(w *world) {
			w.pc.reader.get = func(context.Context, download) ([]byte, error) { return nil, errors.New("is not the file") }
		}, "is not the file"},
		"a bad signature": {func(w *world) { w.pc.reader.isSigned = func(string) error { return errors.New("no signature") } }, "it was not started"},
		"the installer fails": {func(w *world) {
			w.pc.reader.run = func(context.Context, string, ...string) (int, error) { return 1603, nil }
		}, "code 1603"},
		"no number": {func(w *world) {
			w.pc.reader.register = func(string) error {
				w.reader = "running"
				w.reads(temperature.Reading{Problem: "The driver PawnIO does not answer"})
				return nil
			}
		}, "does not answer"},
		"no service": {func(w *world) { w.pc.reader.register = func(string) error { return errors.New("no more services") } }, "no more services"},
	} {
		t.Run(name, func(t *testing.T) {
			w, ran := newWarmWorld(t)
			tc.breakIt(w)
			code, err, _ := w.turn("on", agrees)
			wantError(t, err, tc.want)
			wantError(t, err, "is undone")
			if code != exitFailed || w.hasPawnIO() || w.reader != "" || exists(w.temperatureDir()) {
				t.Errorf("%d: something is left", code)
			}
			if name == "a bad signature" && len(*ran) > 0 {
				t.Errorf("ran %q", *ran)
			}
		})
	}
}

// Somebody without internet types the command again. What is there may still work after the next restart.
func TestTemperatureOnAgainWithoutInternet(t *testing.T) {
	w, _ := newWarmWorld(t)
	w.givePawnIO(pawnioSetup.version, true)
	w.reader = "running"
	w.pc.reader.get = func(context.Context, download) ([]byte, error) { return nil, errors.New("no internet") }
	_, err, _ := w.turn("on")
	wantError(t, err, "no internet")
	if !w.hasPawnIO() || w.reader == "" {
		t.Error("it is gone")
	}
}

func TestTemperatureAfterARestart(t *testing.T) {
	w, _ := newWarmWorld(t)
	install := w.pc.reader.run
	w.pc.reader.run = func(ctx context.Context, program string, args ...string) (int, error) {
		_, err := install(ctx, program, args...)
		return 3010, err
	}
	w.pc.reader.register = func(string) error { w.reader = "running"; return nil }
	if code, err, shown := w.turn("on", agrees); code != exitDone || err != nil || !strings.Contains(shown, "when you restart Windows") || !w.hasPawnIO() || w.reader == "" {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

func TestTemperatureNeedsAVPSAndACPU(t *testing.T) {
	w, _ := newWarmWorld(t)
	w.service = ""
	_, err, _ := w.turn("on")
	wantError(t, err, "no VPS on this PC")
	setValue(t, w.pc.machine, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "VendorIdentifier", "CentaurHauls")
	_, err, _ = w.turn("on")
	wantError(t, err, "this kind of CPU")
}

// A driver that does not go must not be forgotten.
func TestPawnIOThatDoesNotGo(t *testing.T) {
	w, _ := newWarmWorld(t)
	w.givePawnIO(pawnioSetup.version, true)
	w.pc.reader.run = func(context.Context, string, ...string) (int, error) { return 5, nil }
	_, err, _ := w.uninstall("--yes")
	wantError(t, err, "still there")
	if !w.isPawnIOOurs(pawnioSetup.version) {
		t.Error("nobody knows any more who has installed it")
	}
	w.takePawnIO()
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

func TestAnUpdateStartsTheReaderAgain(t *testing.T) {
	w := newWorld(t)
	restarts := 0
	w.pc.reader.restart = func(context.Context) error { restarts++; return nil }
	if err := w.renewReader(t.Context()); err != nil || restarts != 0 {
		t.Errorf("without it: %v, %d", err, restarts)
	}
	w.reader = "running"
	w.pc.restartAgent = func(context.Context) error { return nil }
	if err := errors.Join(w.renewReader(t.Context()), w.updateHost().Restart(t.Context())); err != nil || restarts != 2 {
		t.Errorf("%v, %d", err, restarts)
	}
}

func TestFetchTakesOnlyTheKnownFile(t *testing.T) {
	var answer []byte
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = w.Write(answer) }))
	defer server.Close()
	d := download{url: server.URL, size: 5, sha256: "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"}
	answer = []byte("hello")
	if raw, err := fetch(t.Context(), d); err != nil || string(raw) != "hello" {
		t.Errorf("%q, %v", raw, err)
	}
	for _, bad := range []string{"hellO", "hell", "hello and more"} {
		answer = []byte(bad)
		_, err := fetch(t.Context(), d)
		wantError(t, err, "is not the file")
	}
	status = http.StatusNotFound
	_, err := fetch(t.Context(), d)
	wantError(t, err, "404")
}

func TestCheckSignature(t *testing.T) {
	system := os.Getenv("SystemRoot")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkSignature(self); err == nil {
		t.Error("a program without a signature")
	}
	// Some file that has its signature inside. Most of Windows has it in a list instead.
	signed := filepath.Join(system, "System32", "ntoskrnl.exe")
	if err := checkSignature(signed); err != nil {
		t.Skipf("%s: %v", signed, err)
	}
	raw, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 1
	changed := filepath.Join(t.TempDir(), "changed.exe")
	if err := os.WriteFile(changed, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkSignature(changed); err == nil {
		t.Error("a program that somebody has changed")
	}
}
