package terminal

import (
	"time"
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
}
