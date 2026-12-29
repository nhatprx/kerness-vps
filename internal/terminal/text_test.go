package terminal

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWidthAndPad(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{{"", 0}, {"abc", 3}, {"mật khẩu", 8}, {"✓ ok", 4}, {bold + white + "ab" + reset, 2}, {"\x1b[?25la\x1b[2Ab\x1b[K", 2}} {
		if got := width(tc.in); got != tc.want {
			t.Errorf("width(%q) = %d, want %d", tc.in, got, tc.want)
		}
		if got := width(pad(tc.in, 10)); got != 10 {
			t.Errorf("pad(%q, 10) is %d wide", tc.in, got)
		}
		if pad(tc.in, 1) != tc.in && tc.want > 0 {
			t.Errorf("pad(%q, 1) changed it", tc.in)
		}
	}
}

func TestCut(t *testing.T) {
	for _, tc := range []struct {
		in   string
		to   int
		want string
	}{{"", 3, ""}, {"abc", 3, "abc"}, {"abcd", 3, "ab…"}, {"mật khẩu", 4, "mật…"}, {"abc", 1, "…"}, {"abc", -5, "…"}} {
		if got := cut(tc.in, tc.to); got != tc.want {
			t.Errorf("cut(%q, %d) = %q, want %q", tc.in, tc.to, got, tc.want)
		}
	}
}

func TestWrap(t *testing.T) {
	for _, tc := range []struct {
		in   string
		to   int
		want []string
	}{
		{"", 5, nil},
		{"ab cd", 5, []string{"ab cd"}},
		{"ab cde", 5, []string{"ab", "cde"}},
		{"  ab   cd  ef", 3, []string{"  ab   cd  ef"}},
		{"abcdefgh ij", 4, []string{"abcdefgh", "ij"}},
		{"a\r\n\nb\n", 5, []string{"a", "", "b"}},
		{"mật khẩu", 8, []string{"mật khẩu"}},
	} {
		if got := wrap(tc.in, tc.to); !slices.Equal(got, tc.want) {
			t.Errorf("wrap(%q, %d) = %q, want %q", tc.in, tc.to, got, tc.want)
		}
	}
}

// Errors from other programs go through wrap: no word may get lost, and only one long word may stick out.
func FuzzWrap(f *testing.F) {
	f.Add("Could not run PowerShell: exit status 1\n  .\\vps-setup.exe -remove", 10)
	f.Add("a \x1b[31m b\x1b[0m\tc\u00a0d\r\n\xff", 1)
	f.Fuzz(func(t *testing.T, text string, to int) {
		lines := wrap(text, to)
		if got := strings.Fields(strings.Join(lines, "\n")); !slices.Equal(got, strings.Fields(text)) {
			t.Errorf("words changed: %q became %q", text, lines)
		}
		for _, line := range lines {
			if !strings.HasPrefix(line, " ") && width(line) > to && len(strings.Fields(line)) > 1 {
				t.Errorf("%q is wider than %d", line, to)
			}
		}
	})
}

func FuzzCut(f *testing.F) {
	f.Add("mật khẩu\xff", 3)
	f.Fuzz(func(t *testing.T, s string, to int) {
		got := cut(s, to)
		if utf8.RuneCountInString(s) <= to && got != s {
			t.Errorf("cut(%q, %d) = %q changed a short text", s, to, got)
		}
		if to >= 1 && utf8.RuneCountInString(got) > to {
			t.Errorf("cut(%q, %d) = %q is too long", s, to, got)
		}
	})
}

func TestNumbers(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0s", 400 * time.Millisecond: "0s", 59 * time.Second: "59s", 59500 * time.Millisecond: "1m 00s",
		61 * time.Second: "1m 01s", time.Hour + 5*time.Second: "60m 05s",
	} {
		if got := duration(d); got != want {
			t.Errorf("duration(%v) = %q, want %q", d, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0 MB", 999_999: "0 MB", 1_000_000: "1 MB", 2_500_000_000: "2500 MB"} {
		if got := megabytes(n); got != want {
			t.Errorf("megabytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestProgressBar(t *testing.T) {
	s, _, _ := window("", true)
	for _, tc := range []struct {
		now, total int64
		percent    string // empty without a bar
		full       int
	}{{0, 100, "0%", 0}, {50, 100, "50%", barWidth / 2}, {100, 100, "100%", barWidth}, {300, 100, "100%", barWidth}, {5, 0, "", 0}} {
		p := &Step{of: &Steps{s: s}, name: "Download", state: running, part: -1, started: time.Now()}
		p.Progress(tc.now, tc.total)
		lines := p.lines(s.room())
		if tc.percent == "" {
			if len(lines) != 1 {
				t.Errorf("%d of %d: %q", tc.now, tc.total, lines)
			}
			continue
		}
		if len(lines) != 2 {
			t.Fatalf("%d of %d: %q", tc.now, tc.total, lines)
		}
		full, rest, _ := strings.Cut(lines[1], subtle) // a full bar has no empty part to paint
		if !strings.Contains(plain(lines[1]), " "+tc.percent) || strings.Count(full, s.signs.bar) != tc.full || strings.Count(rest, s.signs.bar) != barWidth-tc.full {
			t.Errorf("%d of %d: %q", tc.now, tc.total, lines[1])
		}
	}
}
