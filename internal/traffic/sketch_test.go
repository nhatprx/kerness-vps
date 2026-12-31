package traffic

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestSketch(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{0, 1, 2, 5, 50, 1000, 3000, 100_000} {
		var first, second Sketch
		for i := range n {
			hash := r.Uint64()
			if i%2 == 0 {
				first.Add(hash)
			}
			if i%3 != 0 || i%2 != 0 { // some are in both
				second.Add(hash)
				second.Add(hash)
			}
		}
		raw, err := json.Marshal(second)
		if err != nil {
			t.Fatal(err)
		}
		var back Sketch
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		first.Merge(back)
		if got := first.Estimate(); math.Abs(float64(got)-float64(n)) > 0.1*float64(n)+0.5 {
			t.Errorf("%d different ones count as %d", n, got)
		}
		if n <= 50 && len(raw) > 250 {
			t.Errorf("%d take %d bytes", n, len(raw))
		}
	}
	for _, bad := range [][]byte{{1}, make([]byte, cells+1), {255, 255, 1}, {0, 1, 200}} {
		if _, err := ReadSketch(bad); err == nil {
			t.Errorf("%d bytes are taken for a sketch", len(bad))
		}
	}
}

func TestQuantile(t *testing.T) {
	var slow [Steps]int64
	if Quantile(slow, 0.9) != 0 {
		t.Error("nothing took some time")
	}
	for range 95 {
		slow[step(30*time.Millisecond)]++
	}
	for range 5 {
		slow[step(5*time.Second)]++
	}
	if got := Quantile(slow, 0.9); got < 16 || got > 32 {
		t.Errorf("p90 = %v ms", got)
	}
	if got := Quantile(slow, 0.99); got < 4096 || got > 8192 {
		t.Errorf("p99 = %v ms", got)
	}
	if step(time.Hour) != Steps-1 || step(0) != 0 || step(time.Millisecond) != 0 || step(time.Millisecond+1) != 1 {
		t.Error("the ranges have moved")
	}
}

func TestNamesOfSockets(t *testing.T) {
	for file, want := range map[string]bool{"shop.3000.sock": true, "a.1.sock": true, "shop.3000.view.sock": false, "sites": false, "shop.70000.sock": false, "shop.080.sock": false, "../x.80.sock": false, "shop.80.sock.123": false} {
		if name, port, ok := parse(file); ok != want || ok && Socket(name, port) != Folder+"/"+file {
			t.Errorf("%s: %s %d %v", file, name, port, ok)
		}
	}
}
