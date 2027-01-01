// Package schedule says when something has to run, in the words of cron, and starts it then. It does not know what runs.
package schedule

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // a small VPS can come without the time zones
)

// Spec is a schedule of five fields: minute, hour, day of the month, month and day of the week.
type Spec struct {
	minutes, hours, days, months, weekdays uint64 // a bit for each number
	// With both kinds of days, cron runs on each day that fits one of them.
	isEither bool
}

type field struct {
	name     string
	min, max int
	names    []string // for min and what comes after it
}

var fields = [5]field{
	{"minute", 0, 59, nil},
	{"hour", 0, 23, nil},
	{"day of the month", 1, 31, nil},
	{"month", 1, 12, []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{"day of the week", 0, 7, []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}}, // Sunday is 0 and 7
}

var words = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *",
}

const maxText = 200

// Parse reads a schedule such as "*/15 8-18 * * mon-fri".
func Parse(text string) (Spec, error) {
	if len(text) > maxText {
		return Spec{}, errors.New("The schedule is too long")
	}
	text = strings.ToLower(strings.TrimSpace(text))
	if longer, ok := words[text]; ok {
		text = longer
	}
	parts := strings.Fields(text)
	if len(parts) != len(fields) {
		return Spec{}, errors.New(`A schedule has five parts: minute, hour, day of the month, month and day of the week. For example, "0 3 * * *" is each day at 3:00`)
	}
	var sets [5]uint64
	for i, part := range parts {
		var err error
		if sets[i], err = fields[i].parse(part); err != nil {
			return Spec{}, err
		}
	}
	s := Spec{sets[0], sets[1], sets[2], sets[3], sets[4], false}
	if s.weekdays&(1<<7) != 0 {
		s.weekdays = s.weekdays&^(1<<7) | 1
	}
	s.isEither = !strings.HasPrefix(parts[2], "*") && !strings.HasPrefix(parts[4], "*")
	if s.Next(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		return Spec{}, errors.New("There is no such day, so this would never run")
	}
	return s, nil
}

func (f field) parse(text string) (set uint64, err error) {
	wrong := fmt.Errorf("%q is not valid for the %s", text, f.name)
	for part := range strings.SplitSeq(text, ",") {
		part, step, hasStep := strings.Cut(part, "/")
		every := 1
		if hasStep {
			if every, err = strconv.Atoi(step); err != nil || every < 1 || every > f.max {
				return 0, wrong
			}
		}
		from, to := f.min, f.max
		if f.max == 7 {
			to = 6 // or Sunday would count twice
		}
		if part != "*" {
			first, last, isRange := strings.Cut(part, "-")
			var ok bool
			if from, ok = f.number(first); !ok {
				return 0, wrong
			}
			if isRange {
				if to, ok = f.number(last); !ok || to < from {
					return 0, wrong
				}
			} else if !hasStep {
				to = from
			}
		}
		for n := from; n <= to; n += every {
			set |= 1 << n
		}
	}
	return set, nil
}

func (f field) number(text string) (int, bool) {
	if i := slices.Index(f.names, text); i >= 0 {
		return f.min + i, true
	}
	if text == "" || strings.Trim(text, "0123456789") != "" { // Atoi also takes a sign
		return 0, false
	}
	n, err := strconv.Atoi(text)
	return n, err == nil && n >= f.min && n <= f.max
}

func has(set uint64, n int) bool { return set&(1<<n) != 0 }

func (s Spec) fits(year int, month time.Month, day int) bool {
	if !has(s.months, int(month)) {
		return false
	}
	byDay, byWeek := has(s.days, day), has(s.weekdays, int(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Weekday()))
	if s.isEither {
		return byDay || byWeek
	}
	return byDay && byWeek
}

// isOften is for schedules that run in every hour. They go by the time that passes, and the others by the clock on the wall.
func (s Spec) isOften() bool { return bits.OnesCount64(s.hours) == 24 }

// Next is the first time after this one, in its time zone, or zero when there is none. When the clocks change, what would be
// in the hour that is missing runs an hour later, and what is in the hour that comes twice runs once. What runs each hour
// goes on as if nothing was.
func (s Spec) Next(after time.Time) time.Time {
	zone := after.Location()
	year, month, day := after.Date()
	for range 366 * 9 { // from one 29 February to the next can be eight years
		if s.fits(year, month, day) {
			if at := s.onDay(after, year, month, day, zone); !at.IsZero() {
				return at
			}
		}
		year, month, day = time.Date(year, month, day+1, 12, 0, 0, 0, time.UTC).Date()
	}
	return time.Time{}
}

func (s Spec) onDay(after time.Time, year int, month time.Month, day int, zone *time.Location) time.Time {
	if s.isOften() {
		at := time.Date(year, month, day, 0, 0, 0, 0, zone)
		if !at.After(after) {
			at = after.Truncate(time.Second).Add(time.Duration(60-after.Second()) * time.Second)
		}
		for ; at.Day() == day; at = at.Add(time.Minute) {
			if has(s.minutes, at.Minute()) && at.After(after) {
				return at
			}
		}
		return time.Time{}
	}
	var first time.Time
	for hour := range 24 {
		if !has(s.hours, hour) {
			continue
		}
		for minute := range 60 {
			if !has(s.minutes, minute) {
				continue
			}
			// One in the missing hour can come after one in the next hour, so the first is not always the earliest.
			if at := time.Date(year, month, day, hour, minute, 0, 0, zone); at.After(after) && (first.IsZero() || at.Before(first)) {
				first = at
			}
		}
	}
	return first
}
