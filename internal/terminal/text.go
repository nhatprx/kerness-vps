package terminal

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	accent = "\x1b[38;5;209m"
	border = "\x1b[38;5;240m"
	muted  = "\x1b[38;5;244m"
	subtle = "\x1b[38;5;238m"
	white  = "\x1b[38;5;255m"
	green  = "\x1b[38;5;114m"
	yellow = "\x1b[38;5;221m"
	red    = "\x1b[38;5;203m"
)

// signs are the characters that not every font has.
type signs struct {
	star, prompt, done, failed, warning, waiting string
	bar, dot, dash                               string
	corners                                      [4]string // from the top left, like reading
	spinner                                      []string
}

var (
	modern = signs{"✻", "❯", "✓", "✕", "▲", "○", "━", "•", "·", [4]string{"╭", "╮", "╰", "╯"},
		[]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}}
	// The older window of Windows shows an empty box for what its font does not have. Its fonts have these.
	classic = signs{"*", ">", "√", "x", "!", "·", "─", "•", "·", [4]string{"┌", "┐", "└", "┘"},
		[]string{"-", `\`, "|", "/"}}
)

var control = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

func width(s string) int { return utf8.RuneCountInString(control.ReplaceAllString(s, "")) }

func pad(s string, to int) string { return s + strings.Repeat(" ", max(0, to-width(s))) }

// cut shortens plain text. A line that is too long would wrap, and then drawing over it goes wrong.
func cut(s string, to int) string {
	r := []rune(s)
	if len(r) <= to {
		return s
	}
	return string(r[:max(0, to-1)]) + "…"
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

func duration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func megabytes(n int64) string { return fmt.Sprintf("%d MB", n/1e6) }
