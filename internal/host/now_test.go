package host

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
)

func TestNow(t *testing.T) {
	path := filepath.Join(t.TempDir(), NowFile)
	n := Now{Until: time.Now().Add(time.Minute).UnixMilli(), Name: "vps", State: IsRunning, CPU: []float64{1, 2}, MemUsed: 5}
	if err := SaveNow(path, n); err == nil {
		t.Error("the agent makes no file: setup decides who may read it")
	}
	if got := ReadNow(path); !reflect.DeepEqual(got, Now{}) {
		t.Errorf("without a file: %+v", got)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadNow(path); !reflect.DeepEqual(got, Now{}) {
		t.Errorf("an empty one: %+v", got)
	}
	for _, tc := range []struct {
		left    time.Duration
		isKnown bool
	}{{time.Minute, true}, {-time.Second, false}, {time.Hour, false}, {time.Second, true}} { // each one over the one before
		n.Until = time.Now().Add(tc.left).UnixMilli()
		if err := SaveNow(path, n); err != nil {
			t.Fatal(err)
		}
		want := Now{Name: "vps"}
		if tc.isKnown {
			want = n
		}
		if got := ReadNow(path); !reflect.DeepEqual(got, want) {
			t.Errorf("%v left: %+v", tc.left, got)
		}
	}
}

func TestOnlyAnAgentThatAsksGetsTheFigures(t *testing.T) {
	h, err := NewHub(&fakeMemory{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.SetGuest(Guest{CPU: 1}) // nobody is there
	conn := dial(t, h)
	h.SetGuest(Guest{CPU: 2})
	h.SetOwner(Owner{Challenge: "one"})
	if r := heard(t, conn); r.Guest != nil || r.Owner == nil {
		t.Errorf("an old agent would start PowerShell for this: %+v", r)
	}
	if err := wsjson.Write(t.Context(), conn, Reply{WantsGuest: true, Machine: &Machine{}}); err != nil {
		t.Fatal(err)
	}
	until(t, func() bool { return h.Machine() != nil })
	h.SetGuest(Guest{CPU: 3})
	if r := heard(t, conn); r.ID != 0 || r.Guest == nil || r.Guest.CPU != 3 {
		t.Errorf("%+v", r)
	}
}
