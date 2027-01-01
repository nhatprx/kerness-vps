package agent

import (
	"testing"

	"vps-control/internal/host"
)

// Setup makes the VPS with this share, and the agent takes it as its limit. So VPS resources in the dashboard must accept it.
func TestShareIsWithinItself(t *testing.T) {
	for _, tc := range []struct{ threads, memoryGB, cpu, maxGB int }{
		{4, 8, 2, 4}, {2, 8, 2, 4}, {8, 10, 4, 4}, {5, 16, 2, 8}, {20, 32, 16, 24}, {32, 128, 28, 96},
	} {
		cpu, maxGB := Share(tc.threads, tc.memoryGB)
		if cpu != tc.cpu || maxGB != tc.maxGB {
			t.Errorf("%d threads, %d GB: %d vCPU, %d GB", tc.threads, tc.memoryGB, cpu, maxGB)
		}
		now := host.Status{CPU: cpu, MinGB: 2, MaxGB: float64(maxGB), DynamicMemory: true}
		a := New(Settings{LimitCPU: cpu, LimitMemoryGB: maxGB}, &fakeVM{now: now}, fakeSensors{})
		if got := a.answer(t.Context(), host.Request{Config: &host.Config{CPU: cpu, MinGB: 2, MaxGB: maxGB}}); got.Error != "" {
			t.Errorf("%d threads, %d GB: %s", tc.threads, tc.memoryGB, got.Error)
		}
	}
}
