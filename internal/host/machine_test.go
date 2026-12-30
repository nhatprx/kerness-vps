package host

import "testing"

func TestHottest(t *testing.T) {
	for _, tc := range []struct {
		in   []float64
		want float64 // 0 means unknown
	}{
		{nil, 0}, {[]float64{0}, 0}, {[]float64{-128}, 0}, {[]float64{727}, 0}, {[]float64{30, 50, 0, 727}, 50},
	} {
		got := Hottest(tc.in)
		if (got == nil) != (tc.want == 0) || (got != nil && (*got != tc.want)) {
			t.Errorf("Hottest(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestCPUPercent(t *testing.T) {
	for _, tc := range [][3]uint64{{0, 0, 0}, {75, 100, 25}, {0, 100, 100}, {5, 3, 0}} {
		if got := CPUPercent(tc[0], tc[1]); got != float64(tc[2]) {
			t.Errorf("CPUPercent(%d, %d) = %v, want %d", tc[0], tc[1], got, tc[2])
		}
	}
}
