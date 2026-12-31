package stats

import (
	"math"
	"math/rand/v2"
	"testing"
)

func TestForecast(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	w := windows[1] // 72 points, one for each hour
	hours := func(of func(i float64) float64) (list []point) {
		for i := range w.span / w.step {
			list = append(list, point{float64(i * w.step), of(float64(i))})
		}
		return list
	}
	for name, tc := range map[string]struct {
		points []point
		want   float64 // hours after the first point, or 0 for no forecast
	}{
		"a disk that fills up":        {hours(func(i float64) float64 { return 100 + 5*i }), 180},
		"with noise":                  {hours(func(i float64) float64 { return 100 + 5*i + 20*r.Float64() - 10 }), 180},
		"with a few odd values":       {hours(func(i float64) float64 { return 100 + 5*i + 300*math.Floor(math.Mod(i, 20)/19) }), 180},
		"flat":                        {hours(func(float64) float64 { return 500 }), 0},
		"only noise":                  {hours(func(float64) float64 { return 500 + 100*r.Float64() }), 0},
		"shrinks":                     {hours(func(i float64) float64 { return 900 - 5*i }), 0},
		"every day the same":          {hours(func(i float64) float64 { return 500 + 200*math.Sin(i/24*2*math.Pi) }), 0},
		"cleaned up again and again":  {hours(func(i float64) float64 { return 100 + 40*math.Mod(i, 12) }), 0},
		"stopped growing":             {hours(func(i float64) float64 { return 100 + 10*math.Min(i, 40) }), 0},
		"too slow to say":             {hours(func(i float64) float64 { return 100 + 0.05*i }), 0},
		"a jump":                      {hours(func(i float64) float64 { return 100 + 500*math.Floor(i/36) }), 0},
		"grows, but for ever so long": {hours(func(i float64) float64 { return 100 + 1.5*i }), 0},
		"full already":                {hours(func(i float64) float64 { return 1000 + 5*i }), 0},
		"too little is known":         {hours(func(i float64) float64 { return 100 + 5*i })[40:], 0},
		"nothing is known":            {nil, 0},
	} {
		at, ok := runsOut(tc.points, w, 1000)
		if ok != (tc.want > 0) || ok && math.Abs(at/60-tc.want) > 0.05*tc.want {
			t.Errorf("%s: %v hours, %v; want %v", name, at/60, ok, tc.want)
		}
	}
	// What has begun only today is seen earlier by the short window, and the first date counts.
	fast := soonest(ofDisk, 1000, func(w window) (list []point) {
		for i := range w.span / w.step {
			list = append(list, point{float64(i * w.step), 100 + 500*float64(i*w.step)/float64(w.span)})
		}
		return list
	})
	if fast == nil || fast.window != windows[0] {
		t.Errorf("%+v", fast)
	}
}

func TestJudge(t *testing.T) {
	for name, tc := range map[string]struct {
		signs   signs
		state   string
		reasons int
	}{
		"all is well":             {signs{state: "running", requests: 1000, errors: 4, memory: 89, disk: 50}, Good, 0},
		"few requests, one fails": {signs{state: "running", requests: 2, errors: 1}, Good, 0},
		"many fail":               {signs{state: "running", requests: 100, errors: 10}, Trouble, 1},
		"nearly full":             {signs{state: "running", memory: 95, disk: 91}, Trouble, 2},
		"killed":                  {signs{state: "running", kills: 1}, Trouble, 1},
		"no answer is the worst":  {signs{state: "running", memory: 95, silent: []int{80}, requests: 10, errors: 10}, NoAnswer, 3},
		"off":                     {signs{state: "stopped", disk: 95, silent: []int{80}}, Stopped, 1},
		"in between":              {signs{state: "other"}, Unknown, 1},
		"a site":                  {signs{kind: "site", state: "running", hasLive: true}, Good, 0},
		"an empty site":           {signs{kind: "site", state: "running"}, Stopped, 1},
	} {
		if got := judge(tc.signs); got.State != tc.state || len(got.Reasons) != tc.reasons || got.Reasons == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
