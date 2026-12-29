package agent

import (
	"strings"
	"testing"

	"vps-control/internal/host"
)

// The VPS may be taken over, so the limits of the installer hold whatever it asks for.
func TestLimits(t *testing.T) {
	for _, tc := range []struct {
		c       host.Config
		refused string // part of the reason
	}{
		{host.Config{CPU: 8, MinGB: 1, MaxGB: 32}, ""},
		{host.Config{CPU: 1, MinGB: 32, MaxGB: 32}, ""},
		{host.Config{CPU: 0, MinGB: 1, MaxGB: 2}, "vCPU must be from 1 to 8"},
		{host.Config{CPU: -1, MinGB: 1, MaxGB: 2}, "vCPU"},
		{host.Config{CPU: 9, MinGB: 1, MaxGB: 2}, "vCPU"},
		{host.Config{CPU: 1, MinGB: 0, MaxGB: 2}, "RAM must be from 1 to 32 GB"},
		{host.Config{CPU: 1, MinGB: 5, MaxGB: 4}, "RAM"},
		{host.Config{CPU: 1, MinGB: 1, MaxGB: 33}, "RAM"},
		{host.Config{CPU: 1, MinGB: -2, MaxGB: -1}, "RAM"},
	} {
		vm := &fakeVM{now: host.Status{CPU: tc.c.CPU, MinGB: float64(tc.c.MinGB), MaxGB: float64(tc.c.MaxGB), DynamicMemory: true}}
		a := New(Settings{LimitCPU: 8, LimitMemoryGB: 32}, vm, fakeSensors{})
		got := a.answer(t.Context(), host.Request{Config: &tc.c, Restart: true})
		changed := len(vm.calls) == 1
		if tc.refused == "" && (got.Error != "" || !changed) || tc.refused != "" && (!strings.Contains(got.Error, tc.refused) || changed) {
			t.Errorf("%+v: %q, changed = %v", tc.c, got.Error, changed)
		}
		if got.Status != nil && (got.Status.LimitCPU != 8 || got.Status.LimitMemoryGB != 32) {
			t.Errorf("limits in the status: %+v", got.Status)
		}
	}
}

func TestNeedsRestart(t *testing.T) {
	now := host.Status{CPU: 4, MinGB: 4, MaxGB: 8, DynamicMemory: true}
	static := now
	static.DynamicMemory = false
	for _, tc := range []struct {
		name string
		now  host.Status
		c    host.Config
		want bool
	}{
		{"the same", now, host.Config{CPU: 4, MinGB: 4, MaxGB: 8}, false},
		{"a wider range", now, host.Config{CPU: 4, MinGB: 2, MaxGB: 16}, false},
		{"fewer vCPU", now, host.Config{CPU: 2, MinGB: 4, MaxGB: 8}, true},
		{"more vCPU", now, host.Config{CPU: 6, MinGB: 4, MaxGB: 8}, true},
		{"a higher minimum", now, host.Config{CPU: 4, MinGB: 5, MaxGB: 8}, true},
		{"a lower maximum", now, host.Config{CPU: 4, MinGB: 4, MaxGB: 7}, true},
		{"fixed memory", static, host.Config{CPU: 4, MinGB: 4, MaxGB: 8}, true},
	} {
		if got := needsRestart(tc.now, tc.c); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
