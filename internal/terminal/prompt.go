package terminal

import (
	"errors"
	"io"
	"strings"
	"time"

	"golang.org/x/term"
)

// tooFast is less time than anybody needs to read a question.
const tooFast = 300 * time.Millisecond

// HasKeyboard says whether somebody can answer.
func (s *Screen) HasKeyboard() bool { return s.hasKeyboard }

// Pause waits for Enter when the window closes together with the program, because nobody could read the end otherwise.
func (s *Screen) Pause(message string) {
	if s.hasKeyboard && s.ownsWindow() {
		s.Wait(message)
	}
}

// Prompt reads a command. Tab completes one of names, and the arrows bring back what was typed before.
func (s *Screen) Prompt(names []string) (string, error) {
	if !s.isLive || !s.hasKeyboard {
		return s.Ask("Command")
	}
	s.print("")
	if s.prompt == nil {
		s.prompt = term.NewTerminal(struct {
			io.Reader
			io.Writer
		}{s.in, s.out}, margin+s.colors(s.paint(green, signHere))+" ")
		if s.history == nil {
			s.history = s.prompt.History
		}
		s.prompt.History = s.history
		s.prompt.AutoCompleteCallback = func(line string, at int, key rune) (string, int, bool) { return complete(names, line, at, key) }
	}
	_ = s.prompt.SetSize(s.columns(), 1)
	restore, err := s.take(s.raw)
	if err != nil {
		return "", err
	}
	line, err := s.prompt.ReadLine()
	if err != nil {
		s.print("")
	}
	if errors.Is(err, io.EOF) { // Ctrl+C or Ctrl+D
		err = ErrStopped
	}
	return strings.TrimSpace(line), errors.Join(err, restore())
}

// complete finishes a command as far as only one way is left.
func complete(names []string, line string, at int, key rune) (string, int, bool) {
	if key != '\t' || at != len(line) || line == "" {
		return "", 0, false
	}
	found, count := "", 0
	for _, name := range names {
		if !strings.HasPrefix(name, line) {
			continue
		}
		if count++; count == 1 {
			found = name
		}
		for !strings.HasPrefix(name, found) {
			found = found[:len(found)-1]
		}
	}
	if count == 1 {
		found += " "
	}
	return found, len(found), count > 0
}

// AskNow is for a question that must not be answered by accident. It throws away what was typed or pasted before, and
// does not take an answer that nobody can have thought about: the rest of a paste arrives a moment later.
func (s *Screen) AskNow(label string) (string, error) {
	for {
		s.forget()
		asked := time.Now()
		answer, err := s.Ask(label)
		if err != nil || time.Since(asked) >= tooFast {
			return answer, err
		}
		s.Warn("That came too fast to be an answer. Please type it")
	}
}

func (s *Screen) forget() {
	s.discard()
	_, _ = s.in.Discard(s.in.Buffered())
	s.prompt = nil // it can hold the rest of a paste
}
