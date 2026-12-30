package terminal

import (
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"
)

// Setup is a full screen for several questions. The list of their names is at the left, with how far it is.
type Setup struct {
	s     *Screen
	names []string
	at    atomic.Int32
}

// Setup runs work on that screen. Without a window it only runs work.
func (s *Screen) Setup(version string, names []string, work func(*Setup) error) error {
	f := &Setup{s: s, names: names}
	return s.within(&frame{version: version, isRuled: true, status: f.status, list: f.list}, func() error { return work(f) })
}

// At says which name it is at now, from 0. The number of names means that everything is done.
func (f *Setup) At(i int) { f.at.Store(int32(i)) }

func (f *Setup) status() string {
	at, all := int(f.at.Load()), len(f.names)
	text := "  done"
	if at < all {
		text = fmt.Sprintf("  %d of %d", at+1, all)
	}
	return f.s.paint(muted, "Setup  ") + f.s.bar(min(1, float64(at+1)/float64(max(1, all))), 14, green) + f.s.paint(muted, text)
}

func (f *Setup) list() (list []string) {
	s, at := f.s, int(f.at.Load())
	for i, name := range f.names {
		name = cut(name, listWidth-3)
		switch {
		case i < at:
			name = s.light(On) + " " + s.paint(muted, name)
		case i == at && i == len(f.names)-1: // the last one is work, and not a question
			name = s.light(Busy) + " " + s.paint(white+bold, name)
		case i == at:
			name = s.paint(green, signHere) + " " + s.paint(white+bold, name)
		default:
			name = s.light(Off) + " " + s.paint(subtle, name)
		}
		list = append(list, name)
	}
	return list
}

// VPS is what the home screen shows of one. Whatever is empty is shown as unknown.
type VPS struct {
	Name, Address string    // such as localhost:8787
	Light         Light     // On, Off, or Busy while it starts or stops
	Doing         string    // the word for Busy, such as "Starting"
	Since         time.Time // when it was turned on
	CPU           []float64 // from 0 to 1, the newest last
	UsedRAM, RAM  float64   // GB
	UsedDisk      float64
	Disk          float64
}

// Action is a row of the home screen. Do says in one sentence what came out, or "" when there is nothing to say.
type Action struct {
	Name, Detail string
	IsNew        bool // the detail is worth seeing
	Do           func() (string, error)
}

// Home is the screen with everything on it.
type Home struct {
	Version string
	// Look gets the figures, again a second after the last answer. It runs next to everything else, and an old call can
	// still be on its way while Do runs.
	Look func() ([]VPS, error)
	// Actions is for the chosen VPS, or for an empty one when there is none.
	Actions func(VPS) []Action
}

// ErrLeave is for an action after which there is nothing to come back to.
var ErrLeave = errors.New("Leave")

const lookAgain = time.Second

// ShowVPS is the same boxes, to stay in the window. Without a window it writes nothing, and is false.
func (s *Screen) ShowVPS(list []VPS) bool {
	if !s.isLive {
		return false
	}
	s.print("")
	for _, one := range list {
		s.print(s.rack(one, s.pageWidth(), false)...)
	}
	return true
}

// view is what the home screen knows.
type view struct {
	list     []VPS
	err      error
	isKnown  bool
	seen     chan sight
	isAsking bool
	isOld    bool // the answer on its way is from before an action
	next     time.Time

	name      string // of the chosen VPS
	at        int    // the chosen action
	said      string
	saidColor string
}

type sight struct {
	list  []VPS
	err   error
	crash string
}

// Home shows it until somebody closes it, which is no error. Ctrl+C is ErrStopped.
func (s *Screen) Home(h Home) error {
	if !s.canAsk() {
		return ErrNoWindow
	}
	v := &view{seen: make(chan sight, 1)}
	return s.within(&frame{version: h.Version, isRuled: true, status: func() string { return s.count(v) }}, func() error {
		for {
			do, err := s.atHome(h, v)
			if do == nil || err != nil {
				return err
			}
			home := s.frame
			s.frame = &frame{version: h.Version}
			said, err := do()
			s.frame = home
			if errors.Is(err, ErrStopped) {
				return err
			}
			if errors.Is(err, ErrLeave) {
				return nil
			}
			s.takeUnshown()
			v.said, v.saidColor = said, yellow
			if err != nil && !errors.Is(err, ErrBack) {
				v.said, v.saidColor = err.Error(), red
			}
			v.isKnown, v.isOld, v.next = false, v.isAsking, time.Time{}
		}
	})
}

// look asks for new figures when it is time, and takes those that came. A panic there would leave the window as it is, so it goes
// on here, where the window is put right first.
func (v *view) look(h Home, wait time.Duration) {
	if !v.isAsking && !time.Now().Before(v.next) {
		v.isAsking = true
		go func() {
			var got sight
			defer func() {
				if why := recover(); why != nil {
					got.crash = fmt.Sprintf("%v\n%s", why, debug.Stack())
				}
				v.seen <- got
			}()
			got.list, got.err = h.Look()
		}()
	}
	var got sight
	select {
	case got = <-v.seen:
	case <-time.After(wait):
		return
	}
	if got.crash != "" {
		panic(got.crash)
	}
	v.isAsking = false
	if v.isOld {
		v.isOld = false
		return
	}
	v.list, v.err, v.isKnown, v.next = got.list, got.err, true, time.Now().Add(lookAgain)
}

func (v *view) chosen() int {
	for i, one := range v.list {
		if one.Name == v.name {
			return i
		}
	}
	return 0
}

func (h Home) actions(v *view) []Action {
	if !v.isKnown {
		return nil
	}
	var one VPS
	if len(v.list) > 0 {
		one = v.list[v.chosen()]
	}
	return h.Actions(one)
}

// atHome waits for an action. nil means that somebody closes the screen.
func (s *Screen) atHome(h Home, v *view) (do func() (string, error), err error) {
	v.look(h, redraw) // so that a quick answer comes without a flash of "Looking"
	err = s.ask(Page{}, func() error {
		for {
			todo := h.actions(v) // not only when it is drawn: several keys can come at once
			k, err := s.next(func() []string {
				v.look(h, 0)
				todo = h.actions(v)
				v.at = max(0, min(v.at, len(todo)-1))
				return s.homePage(v, todo)
			})
			v.at = max(0, min(v.at, len(todo)-1))
			if err != nil {
				return err
			}
			v.said = ""
			switch {
			case k.name == "up" && len(todo) > 0:
				v.at = (v.at + len(todo) - 1) % len(todo)
			case k.name == "down" && len(todo) > 0:
				v.at = (v.at + 1) % len(todo)
			case (k.name == "tab" || k.name == "right" || k.name == "left") && len(v.list) > 1:
				step := 1
				if k.name == "left" {
					step = len(v.list) - 1
				}
				v.name, v.at = v.list[(v.chosen()+step)%len(v.list)].Name, 0
			case k.name == "esc" || k.text == "q" || k.text == "Q":
				return nil
			case k.name == "enter" && len(todo) > 0:
				if len(v.list) > 0 {
					v.name = v.list[v.chosen()].Name
				}
				do = todo[v.at].Do
				return nil
			}
		}
	})
	return do, err
}

func (s *Screen) count(v *view) string {
	if !v.isKnown || v.err != nil {
		return ""
	}
	running, off, unknown := 0, 0, 0
	for _, one := range v.list {
		switch one.Light {
		case On:
			running++
		case Off:
			off++
		default:
			unknown++
		}
	}
	text := s.light(On) + s.paint(muted, fmt.Sprintf(" %d running   ", running)) + s.light(Off) + s.paint(muted, fmt.Sprintf(" %d off", off))
	if unknown > 0 {
		text += s.paint(yellow, fmt.Sprintf("   %d other", unknown))
	}
	return text
}

func (s *Screen) homePage(v *view, todo []Action) []string {
	w := s.pageWidth()
	var body []string
	switch {
	case !v.isKnown:
		body = []string{s.light(Busy) + " " + s.paint(muted, "Looking")}
	case v.err != nil:
		body = s.problem(red, v.err.Error(), w)
	case len(v.list) == 0:
		body = []string{s.light(Off) + " " + s.paint(muted, "There is no VPS on this computer")}
	}
	if v.isKnown && v.err == nil {
		_, rows := s.size()
		isTight := 5*len(v.list)+len(todo)+9 > rows // then the others get one line
		for i, one := range v.list {
			if chosen := i == v.chosen(); chosen || !isTight {
				body = append(body, s.rack(one, w, chosen)...)
			} else {
				body = append(body, "  "+s.power(one)+" "+s.paint(muted, one.Name))
			}
		}
	}
	body = append(body, "")
	at, names := len(body)+v.at, 26
	for _, a := range todo {
		names = max(names, width(a.Name)+2)
	}
	for i, a := range todo {
		sign, nameColor, detailColor := " ", muted, muted
		if i == v.at {
			sign, nameColor, detailColor = s.paint(green, signMarker), white+bold, white
		}
		if a.IsNew {
			detailColor = green
		}
		row := sign + " " + s.paint(nameColor, pad(a.Name, names)) + s.paint(detailColor, cut(a.Detail, w-names-3))
		if i == v.at {
			row = s.raise(row, w)
		}
		body = append(body, row)
	}
	if v.said != "" {
		said := s.said(v.saidColor, v.said, w)
		body = append(append(body, ""), said...)
		at = max(at, len(body)-1) // it is new, and must not be below the window
	}
	keys := []string{"↑↓", "choose"}
	if len(v.list) > 1 {
		keys = append(keys, "Tab", "other VPS")
	}
	return s.compose(body, at, s.hints(append(keys, "Enter", "do it", "Q", "close")...))
}

func (s *Screen) power(v VPS) string {
	if v.Light == NoLight {
		return s.paint(yellow, "?")
	}
	return s.light(v.Light)
}

const cpuCells = 14

// rack is the box of one VPS.
func (s *Screen) rack(v VPS, w int, isChosen bool) []string {
	color := subtle
	if isChosen {
		color = green
	}
	inner := w - 2
	half := max(26, inner*46/100)
	row := func(left, right string) string {
		return s.paint(color, "│") + pad(clip(pad(clip(left, half-1), half)+right, inner), inner) + s.paint(color, "│")
	}
	unknown := s.paint(muted, "unknown")
	state := s.paint(muted, "State unknown")
	switch v.Light {
	case On:
		state = s.paint(white, "Running") + s.paint(muted, "  since unknown")
		if !v.Since.IsZero() {
			state = s.paint(white, "Running") + s.paint(muted, " "+since(time.Since(v.Since)))
		}
	case Off:
		state = s.paint(muted, "Off")
	case Busy:
		state = s.paint(white, v.Doing)
	case Bad:
		state = s.paint(red, v.Doing)
	}
	address := unknown
	if v.Address != "" {
		address = s.paint(muted, v.Address)
	}
	ram := s.amount(v.UsedRAM, v.RAM)
	if v.Light == Off {
		if ram = unknown; v.RAM > 0 {
			ram = s.paint(muted, gigabytes(v.RAM)+" GB when it runs")
		}
	}
	return []string{
		s.paint(color, "┌"+times("─", inner)+"┐"),
		row(" "+s.power(v)+" "+s.paint(white+bold, v.Name), s.paint(muted, "CPU  ")+s.cpu(v)),
		row("   "+state, s.paint(muted, "RAM  ")+ram),
		row("   "+address, s.paint(muted, "Disk ")+s.amount(v.UsedDisk, v.Disk)),
		s.paint(color, "└"+times("─", inner)+"┘"),
	}
}

// cpu is a cell for each of the last figures, and the newest as a number.
func (s *Screen) cpu(v VPS) string {
	if v.Light == Off {
		return s.paint(subtle, times(signEmpty, cpuCells)) + s.paint(muted, "   off")
	}
	if len(v.CPU) == 0 {
		return s.paint(muted, "unknown")
	}
	list := v.CPU[max(0, len(v.CPU)-cpuCells):]
	var b strings.Builder
	b.WriteString(times(" ", cpuCells-len(list)))
	for _, part := range list {
		switch {
		case part > 0.72:
			b.WriteString(s.paint(green, signFull))
		case part > 0.5:
			b.WriteString(s.paint(muted, "▓"))
		case part > 0.28:
			b.WriteString(s.paint(muted, "▒"))
		default:
			b.WriteString(s.paint(muted, signEmpty))
		}
	}
	return b.String() + s.paint(white, fmt.Sprintf("%4d%%", int(list[len(list)-1]*100+0.5)))
}

func (s *Screen) amount(used, of float64) string {
	switch {
	case used <= 0 && of <= 0:
		return s.paint(muted, "unknown")
	case used <= 0:
		return s.paint(muted, "unknown of "+gigabytes(of)+" GB")
	case of <= 0:
		return s.paint(white, gigabytes(used)) + s.paint(muted, " GB")
	}
	return s.paint(white, gigabytes(used)) + s.paint(muted, " of "+gigabytes(of)+" GB")
}

func gigabytes(n float64) string {
	if n >= 10 {
		return fmt.Sprintf("%.0f", n)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", n), ".0")
}

// since is short, because it moves all the time.
func since(d time.Duration) string {
	minutes := int(d.Minutes())
	hours := minutes / 60
	switch {
	case hours >= 24:
		return fmt.Sprintf("for %d d %d h", hours/24, hours%24)
	case hours > 0:
		return fmt.Sprintf("for %d h %d min", hours, minutes%60)
	case minutes > 0:
		return fmt.Sprintf("for %d min", minutes)
	}
	return "since just now"
}
