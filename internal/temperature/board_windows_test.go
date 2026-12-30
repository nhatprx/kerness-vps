package temperature

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func newBoard(t *testing.T) Board {
	t.Helper()
	b := Board{Root: registry.CURRENT_USER, Path: fmt.Sprintf(`Software\vps-control-test-%d-%d`, os.Getpid(), time.Now().UnixNano())}
	t.Cleanup(func() { _ = b.Clear() })
	return b
}

func TestBoard(t *testing.T) {
	b := newBoard(t)
	if r, ok := b.Latest(); ok {
		t.Errorf("an empty board has %+v", r)
	}
	for name, tc := range map[string]struct {
		r  Reading
		ok bool
	}{
		"new":           {Reading{At: Now(), Celsius: 47}, true},
		"a problem":     {Reading{At: Now(), Problem: "no driver"}, true},
		"a while ago":   {Reading{At: Now() - 15_000, Celsius: 47}, true},
		"old":           {Reading{At: Now() - 21_000, Celsius: 47}, false},
		"an old reason": {Reading{At: Now() - 21_000, Problem: "no driver"}, false},
		"from later":    {Reading{At: Now() + 60_000, Celsius: 47}, false},
		"too hot":       {Reading{At: Now(), Celsius: 500}, false},
		"no number":     {Reading{At: Now()}, false},
	} {
		if err := b.write(tc.r); err != nil {
			t.Fatal(err)
		}
		if r, ok := b.Latest(); ok != tc.ok || ok && r != tc.r {
			t.Errorf("%s: %+v, %v", name, r, ok)
		}
	}
	key, err := registry.OpenKey(b.Root, b.Path, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	for _, text := range []string{"", "{", `{"at":"x"}`} {
		if err := key.SetStringValue(valueName, text); err != nil {
			t.Fatal(err)
		}
		if r, ok := b.Latest(); ok {
			t.Errorf("%q: %+v", text, r)
		}
	}
	// Windows keeps a key like this in memory only, and refuses one below it that would be on the disk.
	if below, _, err := registry.CreateKey(b.Root, b.Path+`\below`, registry.SET_VALUE); err == nil {
		below.Close()
		_ = registry.DeleteKey(b.Root, b.Path+`\below`)
		t.Error("the board is on the disk")
	}
	if err := errors.Join(b.Clear(), b.Clear()); err != nil {
		t.Error(err)
	}
}

// Everybody may read it, and only administrators and Windows may write. A person who runs this test is not one of them.
func TestRightsOfTheBoard(t *testing.T) {
	b := newBoard(t)
	b.Rights = Public.Rights
	t.Cleanup(func() { // or nobody but an administrator could delete it
		all, err1 := windows.SecurityDescriptorFromString("D:(A;;KA;;;WD)")
		list, _, err2 := all.DACL()
		err3 := windows.SetNamedSecurityInfo("CURRENT_USER\\"+b.Path, windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION, nil, nil, list, nil)
		if err := errors.Join(err1, err2, err3, b.Clear()); err != nil {
			t.Error(err)
		}
	})
	key, err := b.create()
	if err != nil {
		t.Fatal(err)
	}
	err = key.SetStringValue(valueName, fmt.Sprintf(`{"at":%d,"celsius":47}`, Now()))
	key.Close()
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := b.Latest(); !ok || r.Celsius != 47 {
		t.Errorf("nobody can read it: %+v", r)
	}
	if !strings.HasPrefix(b.Rights, "D:P") {
		t.Error("the key above it can add rights")
	}
	again, err := registry.OpenKey(b.Root, b.Path, registry.SET_VALUE)
	if err == nil {
		again.Close()
	}
	if err == nil && !windows.GetCurrentProcessToken().IsElevated() {
		t.Error("everybody can write")
	} else if err == nil {
		t.Log("this test has administrator rights, so it cannot see that others may not write")
	}
}

func TestWatch(t *testing.T) {
	b := newBoard(t)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	for _, problem := range []error{nil, errors.New("no driver")} {
		hasEnded := false
		err := watch(ctx, b, func() (float64, error) { return 47, problem }, func() { hasEnded = true })
		r, ok := b.Latest()
		if err != nil || !ok || !hasEnded || (problem == nil) != (r.Celsius == 47) || (problem != nil) != (r.Problem == "no driver") {
			t.Errorf("%+v, %v, %v, %v", r, ok, hasEnded, err)
		}
	}
	// On a computer without the module it says why.
	if err := Watch(ctx, CPU{Vendor: "GenuineIntel", Family: 6}, b.Path+`\IntelMSR.bin`, b); err != nil {
		t.Error(err)
	}
	if r, ok := b.Latest(); !ok || r.Problem == "" {
		t.Errorf("%+v, %v", r, ok)
	}
}

// These numbers are the contract with the driver.
func TestQuestion(t *testing.T) {
	in := question("ioctl_read_msr", 0x1B1)
	if string(in[:15]) != "ioctl_read_msr\x00" || in[31] != 0 || binary.LittleEndian.Uint64(in[32:]) != 0x1B1 || len(in) != 40 {
		t.Errorf("%q", in)
	}
	if loadModule != 0xA1B22084 || callModule != 0xA1B22104 {
		t.Errorf("%X %X", loadModule, callModule)
	}
}

func TestThisCPU(t *testing.T) {
	if c := ThisCPU(); c.Vendor == "" || c.Family == 0 || c.Name == "" {
		t.Errorf("%+v", c)
	}
}

// Without the driver this only shows that Windows understands the question. With it, only administrators get further.
func TestOpenWithoutTheDriver(t *testing.T) {
	d, err := open([]byte("not a module"), true)
	if err == nil {
		d.close()
		t.Error("the driver took something that is not a module")
	} else if !errors.Is(err, windows.STATUS_OBJECT_NAME_NOT_FOUND) {
		t.Logf("PawnIO is on this computer: %v", err)
	}
	lock, err := sharedLock()
	if err != nil {
		t.Fatal(err)
	}
	_ = windows.CloseHandle(lock)
}
