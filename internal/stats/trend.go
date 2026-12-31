package stats

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// A forecast is an estimate from what has grown evenly until now. It says nothing when that is not so: a wrong date is
// worse than none.

const (
	ofMemory = "memory"
	ofDisk   = "disk"
)

// Forecast says when something is full if it goes on like this.
type Forecast struct {
	What string `json:"what"` // memory or disk
	At   int64  `json:"at"`
	// Fastest is the instance that grows most, if it has a good part in it. Only for the VPS.
	Fastest *Key `json:"fastest,omitempty"`

	window window
}

// Key names an instance.
type Key struct {
	Kind string `json:"kind"` // project or site
	Name string `json:"name"`
}

type window struct{ span, step int64 } // in minutes

// The longer something has grown, the further one can look ahead. Less than half a day shows only what a day is like.
var windows = []window{{12 * hour, 15}, {3 * day, hour}, {7 * day, 2 * hour}}

const (
	lookAhead   = 4   // times the window
	complete    = 0.8 // of the points have to be there
	steady      = 0.8 // of all pairs of points have to grow
	stillGrows  = 0.3 // of the usual speed, in the last third
	leastGrowth = 0.01
)

type point struct{ at, value float64 }

// slopeOf is the median of the slopes of all pairs (Theil-Sen): a few odd values do not change it. growing is the part of the
// pairs in which the later one is larger.
func slopeOf(points []point) (slope, growing float64) {
	var slopes []float64
	up := 0.0
	for i, a := range points {
		for _, b := range points[i+1:] {
			if b.at == a.at {
				continue
			}
			s := (b.value - a.value) / (b.at - a.at)
			slopes = append(slopes, s)
			if s > 0 {
				up++
			}
		}
	}
	if len(slopes) == 0 {
		return 0, 0
	}
	return median(slopes), up / float64(len(slopes))
}

func median(list []float64) float64 {
	list = slices.Clone(list)
	slices.Sort(list)
	if n := len(list); n%2 == 0 {
		return (list[n/2-1] + list[n/2]) / 2
	}
	return list[len(list)/2]
}

// runsOut returns the minute at which the value reaches limit. points are in order, from one window that ends now.
func runsOut(points []point, w window, limit float64) (at float64, ok bool) {
	if float64(len(points)) < complete*float64(w.span/w.step) || limit <= 0 {
		return 0, false
	}
	slope, growing := slopeOf(points)
	if slope <= 0 || growing < steady {
		return 0, false
	}
	recent, _ := slopeOf(points[len(points)*2/3:])
	if recent < stillGrows*slope {
		return 0, false
	}
	var starts, off []float64
	for _, p := range points {
		starts = append(starts, p.value-slope*p.at)
	}
	start := median(starts)
	for _, s := range starts {
		off = append(off, math.Abs(s-start))
	}
	if growth := slope * float64(w.span); growth < leastGrowth*limit || growth < 3*median(off) {
		return 0, false
	}
	now := points[len(points)-1]
	at = (limit - start) / slope
	if left := at - now.at; left <= 0 || left > lookAhead*float64(w.span) {
		return 0, false
	}
	return at, true
}

// soonest looks at all windows. read gives the points of one.
func soonest(what string, limit float64, read func(w window) []point) *Forecast {
	var found []Forecast
	for _, w := range windows {
		if at, ok := runsOut(read(w), w, limit); ok {
			found = append(found, Forecast{What: what, At: int64(at) * time.Minute.Milliseconds(), window: w})
		}
	}
	if len(found) == 0 {
		return nil
	}
	first := slices.MinFunc(found, func(a, b Forecast) int { return cmp.Compare(a.At, b.At) })
	return &first
}
