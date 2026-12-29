package host

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// oldStatus is what an agent of 2026 says, word for word.
const oldStatus = `{"vmName":"vps","cpu":4,"dynamicMemory":true,"minGB":2,"maxGB":16,"memoryAssigned":8589934592,` +
	`"hostCPU":20,"hostMemory":34359738368,"limitCPU":16,"limitMemoryGB":24}`

const newStatus = `{"vmName":"vps","cpu":2,"dynamicMemory":false,"minGB":4,"maxGB":4,"memoryAssigned":4294967296,` +
	`"hostCPU":8,"hostMemory":17179869184,"limitCPU":4,"limitMemoryGB":8,"os":"linux","fixedMemory":true,` +
	`"addresses":["127.0.0.1:51820","192.0.2.9:51821","10.213.76.2:51820","vps.example.com:51820"],"version":"1.0.0","canUpdate":true,` +
	`"update":{"stage":"undone","version":"1.1.0","from":"1.0.0","error":"it did not start","at":1},"fromTheFuture":[1]}`

// say sends text as the agent.
func say(t *testing.T, conn *websocket.Conn, text string) {
	t.Helper()
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

// reply waits for one request, checks it word for word, and answers with text.
func reply(t *testing.T, conn *websocket.Conn, want, text string) {
	go func() {
		if _, got, err := conn.Read(t.Context()); err != nil || string(got[:len(got)-1]) != want { // it ends with a new line
			t.Errorf("asked %q, %v; want %s", got, err, want)
		}
		_ = conn.Write(t.Context(), websocket.MessageText, []byte(text))
	}()
}

func TestOldAgent(t *testing.T) {
	h, _ := NewHub(&fakeMemory{}, nil)
	if h.Programs() != nil || h.Addresses() != nil {
		t.Error("it knows a computer that was never there")
	}
	conn := dial(t, h)
	say(t, conn, `{"id":0,"status":`+oldStatus+`}`)
	until(t, func() bool { return h.Programs() != nil })
	if got := *h.Programs(); !reflect.DeepEqual(got, Programs{IsConnected: true}) || h.Addresses() != nil {
		t.Errorf("programs %+v, addresses %q", got, h.Addresses())
	}
	if s, err := h.State(t.Context()); err != nil || s.Status.CPU != 4 || s.Status.LimitMemoryGB != 24 || s.Status.FixedMemory || s.Status.OS != "" {
		t.Errorf("status %+v, %v", s.Status, err)
	}
	// It does not know this request, and takes it as a question for the status.
	reply(t, conn, `{"id":1,"update":true}`, `{"id":1,"status":`+oldStatus+`}`)
	if err := h.UpdatePrograms(t.Context()); !errors.Is(err, ErrNoUpdater) {
		t.Errorf("update: %v", err)
	}
	// It gets the same words as always for what it knows.
	reply(t, conn, `{"id":2,"config":{"cpu":2,"minGB":3,"maxGB":4},"restart":true}`, `{"id":2,"restarting":true}`)
	if restarting, err := h.Configure(t.Context(), Config{2, 3, 4}, true); err != nil || !restarting {
		t.Errorf("configure: %v, %v", restarting, err)
	}
}

func TestNewAgent(t *testing.T) {
	memory := &fakeMemory{}
	h, _ := NewHub(memory, nil)
	conn := dial(t, h)
	say(t, conn, `{"id":0,"status":`+newStatus+`,"fromTheFuture":{}}`)
	until(t, func() bool { return h.Programs() != nil })
	want := Programs{IsConnected: true, Version: "1.0.0", CanUpdate: true, Run: &UpdateStatus{Stage: "undone", Version: "1.1.0", From: "1.0.0", Error: "it did not start", At: 1}}
	check := func(when string, h *Hub) {
		t.Helper()
		if got := *h.Programs(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: programs %+v", when, got)
		}
		if got := h.Addresses(); !slices.Equal(got, []string{"192.0.2.9:51821"}) {
			t.Errorf("%s: addresses %q", when, got)
		}
	}
	check("connected", h)
	if s, err := h.State(t.Context()); err != nil || !s.Status.FixedMemory || s.Status.OS != "linux" || len(s.Status.Addresses) != 1 {
		t.Errorf("status %+v, %v", s.Status, err)
	}
	for _, tc := range []struct{ name, answer, err string }{
		{"started", `{"id":1,"updating":true}`, ""},
		{"busy", `{"id":2,"error":"later"}`, "later"},
		{"no updater", `{"id":3,"status":` + newStatus + `}`, ErrNoUpdater.Error()},
	} {
		reply(t, conn, `{"id":`+tc.answer[6:7]+`,"update":true}`, tc.answer)
		if err := h.UpdatePrograms(t.Context()); (err == nil) != (tc.err == "") || err != nil && err.Error() != tc.err {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// A key that is made while the agent is off still needs the right address, also after a restart of the dashboard.
	conn.CloseNow()
	want.IsConnected = false
	until(t, func() bool { return !h.Programs().IsConnected })
	check("offline", h)
	if err := h.UpdatePrograms(t.Context()); !errors.Is(err, ErrOffline) {
		t.Errorf("offline: %v", err)
	}
	again, _ := NewHub(memory, nil)
	check("after a restart", again)
}

// A dashboard from before the new fields reads what an agent says today, and the status that this one saved: an update can go back.
func TestOldDashboard(t *testing.T) {
	var now Status
	if err := json.Unmarshal([]byte(newStatus), &now); err != nil {
		t.Fatal(err)
	}
	said, err := json.Marshal(Reply{Status: &now, Updating: true})
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		ID     int64 `json:"id"`
		Status *struct {
			VMName         string  `json:"vmName"`
			CPU            int     `json:"cpu"`
			DynamicMemory  bool    `json:"dynamicMemory"`
			MinGB          float64 `json:"minGB"`
			MaxGB          float64 `json:"maxGB"`
			MemoryAssigned uint64  `json:"memoryAssigned"`
			HostCPU        int     `json:"hostCPU"`
			HostMemory     uint64  `json:"hostMemory"`
			LimitCPU       int     `json:"limitCPU"`
			LimitMemoryGB  int     `json:"limitMemoryGB"`
		} `json:"status"`
	}
	if err := json.Unmarshal(said, &old); err != nil || old.Status == nil || old.Status.VMName != "vps" || old.Status.CPU != 2 ||
		old.Status.MaxGB != 4 || old.Status.MemoryAssigned != 4<<30 || old.Status.HostCPU != 8 || old.Status.LimitCPU != 4 || old.Status.LimitMemoryGB != 8 {
		t.Errorf("%s: %+v, %v", said, old.Status, err)
	}
}

// The agent tells by itself how an update went, without a question of the dashboard.
func TestNewsOfAnUpdate(t *testing.T) {
	h, _ := NewHub(&fakeMemory{}, nil)
	conn := dial(t, h)
	for _, stage := range []string{"downloading", "done"} {
		if err := wsjson.Write(t.Context(), conn, Reply{Status: &Status{Version: "1.0.0", Update: &UpdateStatus{Stage: stage, At: time.Now().UnixMilli()}}}); err != nil {
			t.Fatal(err)
		}
		until(t, func() bool { p := h.Programs(); return p != nil && p.Run != nil && p.Run.Stage == stage })
	}
}
