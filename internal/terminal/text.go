package terminal

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	green  = "\x1b[38;2;94;224;138m"
	yellow = "\x1b[38;2;247;190;84m"
	red    = "\x1b[38;2;255;112;112m"
	white  = "\x1b[38;2;232;236;240m"
	muted  = "\x1b[38;2;142;152;163m"
	subtle = "\x1b[38;2;66;75;86m"
	raised = "\x1b[48;2;34;43;52m" // behind the chosen row and the fields
)

// fewer has the nearest of the 256 colors that every terminal knows. The one of macOS shows wrong ones for the others.
var fewer = strings.NewReplacer(green, "\x1b[38;5;78m", yellow, "\x1b[38;5;215m", red, "\x1b[38;5;203m", white, "\x1b[38;5;255m",
	muted, "\x1b[38;5;246m", subtle, "\x1b[38;5;240m", raised, "\x1b[48;5;236m")

// The signs are only those that Consolas also has. The older window of Windows shows an empty box for others.
const (
	signLight, signNoLight = "●", "○"
	signHere, signMarker   = "►", "▌"
	signFull, signEmpty    = "█", "░"
	signDot, signDash      = "•", "·"
)

var control = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// width is the number of columns.
func width(s string) (n int) {
	for _, r := range control.ReplaceAllString(s, "") {
		n += columnsOf(r)
	}
	return n
}

// columnsOf knows the signs that take no column of their own, and those of East Asia and emoji, which take two.
func columnsOf(r rune) int {
	switch {
	case r < 0x300:
		return 1
	case unicode.In(r, unicode.Mn, unicode.Me) || r == 0x200b || r == 0x200d:
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

func pad(s string, to int) string { return s + times(" ", to-width(s)) }

func times(s string, n int) string { return strings.Repeat(s, max(0, n)) }

// between puts a at the left and b at the right.
func between(a, b string, to int) string { return a + times(" ", max(1, to-width(a)-width(b))) + b }

// cut shortens plain text. A line that is too long would wrap, and then drawing over it goes wrong.
func cut(s string, to int) string {
	if width(s) <= to {
		return s
	}
	return first(s, to-1) + "…"
}

// first is what fits into so many columns.
func first(s string, to int) string {
	n := 0
	for i, r := range s {
		if n += columnsOf(r); n > to {
			return s[:i]
		}
	}
	return s
}

// last is the end of it that fits into so many columns.
func last(s string, to int) string {
	n, r := 0, []rune(s)
	for i := len(r) - 1; i >= 0; i-- {
		if n += columnsOf(r[i]); n > to {
			return string(r[i+1:])
		}
	}
	return s
}

// clip shortens text with colors in it.
func clip(s string, to int) string {
	if width(s) <= to {
		return s
	}
	var b strings.Builder
	for s != "" && to > 0 {
		at := control.FindStringIndex(s)
		if at == nil {
			at = []int{len(s), len(s)}
		}
		part := first(s[:at[0]], to)
		b.WriteString(part)
		if to -= width(part); part != s[:at[0]] {
			break
		}
		b.WriteString(s[at[0]:at[1]])
		s = s[at[1]:]
	}
	return b.String() + reset
}

// clean takes out what would move the cursor. Text can come from other programs.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// wrap breaks plain text between words. A line that begins with a space is something to copy, and stays whole.
func wrap(text string, to int) []string {
	var out []string
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, " ") {
			out = append(out, line)
			continue
		}
		now := ""
		for _, word := range strings.Fields(line) {
			if now != "" && width(now)+1+width(word) > to {
				out = append(out, now)
				now = ""
			}
			now = strings.TrimPrefix(now+" "+word, " ")
		}
		out = append(out, now)
	}
	return out
}

// lines is wrap for a place with a fixed width: a word that is longer goes on in the next line, and nothing gets lost.
func lines(text string, to int) (list []string) {
	to = max(2, to)
	for _, line := range wrap(text, to) {
		for width(line) > to {
			part := first(line, to)
			list, line = append(list, part), line[len(part):]
		}
		list = append(list, line)
	}
	return list
}

func duration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func clock(d time.Duration) string {
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func megabytes(n int64) string { return fmt.Sprintf("%d MB", n/1e6) }
