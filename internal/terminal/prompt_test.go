package terminal

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// console gives one part for each read, after a pause.
type console struct {
	parts  []string
	pauses []time.Duration
}

func (c *console) Read(p []byte) (int, error) {
	if len(c.parts) == 0 {
		return 0, io.EOF
	}
	time.Sleep(c.pauses[0])
	n := copy(p, c.parts[0])
	if c.parts[0] = c.parts[0][n:]; c.parts[0] == "" {
		c.parts, c.pauses = c.parts[1:], c.pauses[1:]
	} else {
		c.pauses[0] = 0
	}
	return n, nil
}

// A paste can arrive in one read or in several. Neither may answer a question that came up after it.
func TestAPasteDoesNotConfirm(t *testing.T) {
	const thinking = tooFast + 100*time.Millisecond
	for _, tc := range []struct {
		name string
		c    console
		want string
		err  error
	}{
		{"in one part", console{[]string{"/uninstall\ndelete\n"}, []time.Duration{0}}, "", io.EOF},
		{"in two parts", console{[]string{"/uninstall\n", "delete\n"}, []time.Duration{0, 0}}, "", io.EOF},
		{"in two parts, and then a real answer", console{[]string{"/uninstall\n", "delete\n", "no\n"}, []time.Duration{0, 0, thinking}}, "no", nil},
		{"a real answer", console{[]string{"/uninstall\n", "delete\n"}, []time.Duration{0, thinking}}, "delete", nil},
	} {
		for _, isLive := range []bool{true, false} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				c := console{append([]string(nil), tc.c.parts...), append([]time.Duration(nil), tc.c.pauses...)}
				s, _, _ := window("", isLive)
				s.in = bufio.NewReader(&c)
				if got, err := s.Ask("Command"); got != "/uninstall" || err != nil {
					t.Fatalf("the first question: %q, %v", got, err)
				}
				if got, err := s.AskNow("Type delete"); got != tc.want || !errors.Is(err, tc.err) {
					t.Errorf("%q, %v", got, err)
				}
			})
		}
	}
}

// What the console holds back goes first of all, so that a slow program does not take it for an answer.
func TestAskNowEmptiesTheConsole(t *testing.T) {
	c := console{[]string{"delete\n"}, []time.Duration{2 * tooFast}}
	s, _, _ := window("", true)
	s.in = bufio.NewReader(&c)
	s.discard = func() { c = console{[]string{"no\n"}, []time.Duration{2 * tooFast}} }
	if got, err := s.AskNow("Type delete"); got != "no" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
}

func TestPause(t *testing.T) {
	for _, tc := range []struct{ hasKeyboard, ownsWindow, waits bool }{{true, true, true}, {true, false, false}, {false, true, false}} {
		s, out, _ := window("\n", true)
		s.hasKeyboard, s.ownsWindow = tc.hasKeyboard, func() bool { return tc.ownsWindow }
		s.Pause("Press Enter to close.")
		if strings.Contains(out.String(), "Press Enter") != tc.waits {
			t.Errorf("%+v: %q", tc, out)
		}
	}
}
