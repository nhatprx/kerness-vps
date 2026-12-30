package terminal

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// printable takes out what no field can show.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
}

// Choice is a row to choose from. With No, it can be reached like the others, and Enter says No in place of taking it.
type Choice struct {
	Light        Light
	Name, Detail string
	Tag          string // at the right, such as "safest"
	No           string // why it cannot be taken
}

// Pick returns the index of the row that somebody chose. It begins at the row with the index at. Esc is ErrBack.
func (s *Screen) Pick(p Page, choices []Choice, at int) (chosen int, err error) {
	if len(choices) == 0 {
		return 0, errors.New("There is nothing to choose from")
	}
	if !s.canAsk() {
		return s.pickByLine(p, choices)
	}
	chosen = max(0, min(at, len(choices)-1))
	err = s.ask(p, func() error {
		said, began := "", time.Now()
		for {
			k, err := s.next(func() []string { return s.choicePage(p, choices, chosen, said) })
			if err != nil {
				return err
			}
			said = ""
			switch {
			case k.name == "up":
				chosen = (chosen + len(choices) - 1) % len(choices)
			case k.name == "down":
				chosen = (chosen + 1) % len(choices)
			case k.name == "esc":
				return ErrBack
			case k.name == "enter" && p.Careful && time.Since(began) < tooFast:
				said = tooFastText
			case k.name == "enter" && choices[chosen].No == "":
				return nil
			case k.name == "enter":
				said = choices[chosen].No
			default:
				if n, err := strconv.Atoi(k.text); err == nil && n > 0 && n <= len(choices) {
					chosen = n - 1
				}
			}
		}
	})
	return chosen, err
}

func (s *Screen) choicePage(p Page, choices []Choice, chosen int, said string) []string {
	n, names, hasLight := s.pageRoom(), 0, false
	for _, c := range choices {
		names = max(names, width(c.Name))
		hasLight = hasLight || c.Light != NoLight
	}
	body := s.head(p, n)
	at := len(body) + chosen
	for i, c := range choices {
		sign, nameColor, detailColor := " ", muted, muted
		switch {
		case i == chosen:
			sign, nameColor, detailColor = s.paint(green, signMarker), bold+white, white
		case c.No != "":
			nameColor, detailColor = subtle, subtle
		}
		if hasLight {
			sign += " " + s.light(c.Light)
		}
		row := sign + " " + s.paint(nameColor, pad(c.Name, names)) + "   "
		row += s.paint(detailColor, cut(c.Detail, n-width(row)-1))
		tag := ""
		if width(row)+width(c.Tag)+2 <= n {
			tag = s.paint(green, c.Tag)
		}
		if row = between(row, tag+" ", n); i == chosen {
			row = s.raise(row, n)
		}
		body = append(body, row)
	}
	if said != "" {
		body = append(append(body, ""), s.said(yellow, said, n)...)
	}
	return s.compose(body, at, s.hints("↑↓", "choose", "Enter", "continue", "Esc", p.esc()))
}

// said is an answer to what somebody did, in the color of the light in front.
func (s *Screen) said(color, text string, room int) []string {
	list := lines(text, room-2)
	for i, line := range list {
		sign := "  "
		if i == 0 {
			sign = signLight + " "
		}
		list[i] = s.paint(color, sign+line)
	}
	return list
}

// Without a window, a question is a few lines of text, and the answer is one line.
func (s *Screen) pickByLine(p Page, choices []Choice) (int, error) {
	s.printPage(p)
	for i, c := range choices {
		s.print(strings.TrimSpace(fmt.Sprintf("%d  %s  %s", i+1, c.Name, c.Detail)))
	}
	for {
		answer, err := s.Ask("Number or name")
		if answer == "" {
			if err != nil {
				return 0, errors.Join(ErrNoWindow, err)
			}
			continue
		}
		why := fmt.Sprintf("There is no %q to choose", answer)
		for i, c := range choices {
			if answer == c.Name || answer == strconv.Itoa(i+1) {
				if why = c.No; why == "" {
					return i, nil
				}
				break
			}
		}
		if err != nil {
			return 0, errors.New(why)
		}
		s.Warn(why)
	}
}

func (s *Screen) printPage(p Page) {
	if p.Title != "" || p.Text != "" {
		s.Say(p.Title, p.Text)
	}
	for _, l := range p.Top {
		s.print(strings.TrimSpace(l.Text + "  " + l.Detail))
	}
}

// Field is one line to type in.
type Field struct {
	Name     string
	Start    string                       // is in the field already
	Hint     string                       // only while the field is empty
	IsSecret bool                         // shown as dots until somebody presses Tab
	Note     func(values []string) string // below the fields, new after every key

	strength int // the least number of characters, for the bar of a new password
}

const tooFastText = "That came too fast to be an answer. Please do it again."

// Fill returns what somebody typed into the fields. check says what is wrong with the value at this index, or "". Then the text
// stays, so that nobody types it again. Esc is ErrBack.
func (s *Screen) Fill(p Page, fields []Field, check func(values []string, at int) string) ([]string, error) {
	if check == nil {
		check = func([]string, int) string { return "" }
	}
	if !s.canAsk() {
		return s.fillByLine(p, fields, check)
	}
	f := &form{fields: fields}
	for _, one := range fields {
		f.values = append(f.values, one.Start)
		f.hasSecret = f.hasSecret || one.IsSecret
	}
	s.hasOldKeys = false // they are welcome here
	err := s.ask(p, func() error {
		defer s.hide(p, f)
		began := time.Now()
		for {
			k, err := s.next(func() []string { return s.fieldsPage(p, f) })
			if err != nil {
				return err
			}
			switch k.name {
			case "esc":
				return ErrBack
			case "tab":
				if f.hasSecret {
					s.show(f, !f.isSeen)
				}
			case "up":
				f.at = max(0, f.at-1)
			case "down":
				f.at = min(len(fields)-1, f.at+1)
			case "delete":
				if r := []rune(f.values[f.at]); len(r) > 0 {
					f.values[f.at], f.wrong = string(r[:len(r)-1]), ""
				}
			case "enter":
				if p.Careful && time.Since(began) < tooFast {
					f.values[f.at], f.wrong = fields[f.at].Start, tooFastText
					continue
				}
				if f.wrong = check(f.values, f.at); f.wrong != "" {
					continue
				}
				if f.at == len(fields)-1 {
					return nil
				}
				f.at++
			case "":
				f.values[f.at], f.wrong = f.values[f.at]+k.text, ""
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return f.values, nil
}

type form struct {
	fields     []Field
	values     []string
	at         int
	wrong      string
	hasSecret  bool
	isSeen     bool
	wasSeen    bool
	hasOtherOn bool // see show
}

// show makes a password readable. In the window of the shell that happens on the other screen, because there it could move up into
// the lines that the window keeps, for example when somebody changes its size.
func (s *Screen) show(f *form, isSeen bool) {
	f.isSeen, f.wasSeen = isSeen, true
	if isSeen == f.hasOtherOn || isSeen && s.isOnOther() {
		return
	}
	f.hasOtherOn = isSeen
	s.lock.Lock()
	defer s.lock.Unlock()
	if !s.isOver {
		drawn := s.drawn
		s.otherScreen(isSeen)
		if isSeen {
			s.below, s.drawn = drawn, nil
		} else {
			s.below, s.drawn = nil, s.below
		}
	}
}

// hide takes a password off the window at the end of the question.
func (s *Screen) hide(p Page, f *form) {
	if f.wasSeen {
		s.show(f, false)
		s.draw(s.fieldsPage(p, f))
	}
}

func (s *Screen) fieldsPage(p Page, f *form) []string {
	n, names := s.pageRoom(), 0
	for _, one := range f.fields {
		names = max(names, width(one.Name))
	}
	body, at := s.head(p, n), 0
	for i, one := range f.fields {
		sign, color, cursor := " ", muted, ""
		if i == f.at {
			sign, color, cursor, at = s.paint(green, signMarker), white, " ", len(body)
			if time.Now().UnixMilli()/450%2 == 0 {
				cursor = s.paint(green, signFull)
			}
		}
		value := f.values[i]
		if one.IsSecret && !f.isSeen {
			value = times(signDot, utf8.RuneCountInString(value))
		}
		field := " " + s.paint(white, last(value, n-names-8)) + cursor
		if value == "" {
			field += s.paint(subtle, one.Hint)
		}
		body = append(body, sign+" "+s.paint(color, pad(one.Name, names))+"  "+s.raise(field, max(3, n-names-5)), "")
	}
	if f.wrong != "" {
		body = append(body, s.said(red, f.wrong, n)...)
	} else {
		body = append(body, s.note(f, n))
	}
	enter := "continue"
	if f.at < len(f.fields)-1 {
		enter = "next"
	}
	keys := []string{"Enter", enter}
	if f.hasSecret && f.isSeen {
		keys = append(keys, "Tab", "hide")
	} else if f.hasSecret {
		keys = append(keys, "Tab", "show")
	}
	return s.compose(body, at, s.hints(append(keys, "Esc", p.esc())...))
}

func (s *Screen) note(f *form, room int) string {
	for i := range f.fields { // the one of this field, or else of the last that has one
		one := f.fields[(f.at+len(f.fields)-i)%len(f.fields)]
		if one.strength > 0 {
			return s.strength(f.values[0], one.strength)
		}
		if one.Note != nil {
			return s.paint(muted, cut(one.Note(f.values), room))
		}
	}
	return ""
}

func (s *Screen) strength(password string, least int) string {
	const enough, cells = 14, 12
	n := utf8.RuneCountInString(password)
	part := min(1, float64(n)/float64(2*least))
	switch {
	case n == 0:
		return s.paint(muted, fmt.Sprintf("At least %d characters", least))
	case n < least:
		more := fmt.Sprintf("%d more characters", least-n)
		if n == least-1 {
			more = "1 more character"
		}
		return s.bar(part, cells, yellow) + " " + s.paint(muted, more)
	case n < enough:
		return s.bar(part, cells, green) + " " + s.paint(muted, "enough")
	}
	return s.bar(part, cells, green) + " " + s.paint(muted, "strong")
}

func (s *Screen) bar(part float64, cells int, color string) string {
	full := int(part*float64(cells) + 0.5)
	return s.paint(color, times(signFull, full)) + s.paint(subtle, times(signEmpty, cells-full))
}

func (s *Screen) fillByLine(p Page, fields []Field, check func([]string, int) string) ([]string, error) {
	s.printPage(p)
	values := make([]string, len(fields))
	for i, one := range fields {
		label := one.Name
		if one.Start != "" {
			label += " (Enter for " + one.Start + ")"
		}
		for {
			var err error
			if one.IsSecret {
				values[i], err = s.hidden(label)
			} else {
				values[i], err = s.Ask(label)
			}
			if errors.Is(err, ErrStopped) {
				return nil, err
			}
			if values[i] == "" && err != nil {
				return nil, errors.Join(ErrNoWindow, err)
			}
			if values[i] == "" {
				values[i] = one.Start
			}
			why := check(values, i)
			if why == "" {
				break
			}
			if err != nil {
				return nil, errors.New(why)
			}
			s.Warn(why)
		}
	}
	return values, nil
}

// AskNewPassword asks for a new password twice, and shows how strong it is. least is in characters and most in bytes.
func (s *Screen) AskNewPassword(p Page, least, most int) (string, error) {
	values, err := s.Fill(p, []Field{{Name: "New password", IsSecret: true, strength: least}, {Name: "Once more", IsSecret: true, strength: least}}, func(values []string, at int) string {
		switch {
		case utf8.RuneCountInString(values[0]) < least:
			return fmt.Sprintf("It needs at least %d characters.", least)
		case len(values[0]) > most:
			return "That is too long."
		case at == 1 && values[0] != values[1]:
			return "The two are not the same."
		}
		return ""
	})
	if err != nil {
		return "", err
	}
	return values[0], nil
}

// Confirm shows rows and waits. enter is the word for what Enter does. Esc is ErrBack.
func (s *Screen) Confirm(p Page, enter string, rows ...Row) error {
	if !s.canAsk() {
		s.printPage(p)
		for _, r := range rows {
			s.print(strings.TrimSpace(r.Name + "  " + r.Text))
		}
		_, err := s.Ask("Press Enter to " + enter)
		if err != nil {
			return errors.Join(ErrNoWindow, err)
		}
		return nil
	}
	return s.ask(p, func() error {
		for began := time.Now(); ; {
			k, err := s.next(func() []string {
				n, names := s.pageRoom(), 0
				for _, r := range rows {
					names = max(names, width(r.Name))
				}
				body := s.head(p, n)
				for _, r := range rows {
					for i, line := range lines(r.Text, n-names-3) {
						name := ""
						if i == 0 {
							name = s.paint(muted, r.Name)
						}
						body = append(body, pad(name, names+3)+s.paint(white, line))
					}
				}
				return s.compose(body, 0, s.hints("Enter", enter, "Esc", p.esc()))
			})
			switch {
			case err != nil:
				return err
			case k.name == "esc":
				return ErrBack
			case k.name == "enter" && (!p.Careful || time.Since(began) >= tooFast):
				return nil
			}
		}
	})
}

// Done is the end. In the window of the shell it stays there, and nothing is asked. On a full screen it waits: true is Enter, and
// enter is the word for what that does. Without a word there is only one way to go on.
func (s *Screen) Done(title, enter string, rows ...Row) (bool, error) {
	if !s.isOnOther() {
		s.Success(title, rows...)
		return false, nil
	}
	warned := s.takeUnshown()
	isEnter := false
	err := s.ask(Page{}, func() error {
		for {
			k, err := s.next(func() []string {
				n := s.pageRoom()
				body := s.result(title, rows, n)
				for _, st := range warned {
					body = append(body, st.warnings(n)...)
				}
				if enter == "" {
					return s.compose(body, 0, s.hints("Enter", "done"))
				}
				return s.compose(body, 0, s.hints("Enter", enter, "Esc", "close"))
			})
			if err != nil {
				return err
			}
			if isEnter = k.name == "enter"; isEnter || k.name == "esc" {
				return nil
			}
		}
	})
	return isEnter && enter != "", err
}
