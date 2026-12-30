package main

import (
	"cmp"
	"errors"
	"fmt"

	"vps-control/internal/config"
	"vps-control/internal/release"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

// window is what the questions of the setup need of terminal.Screen.
type window interface {
	Pick(p terminal.Page, choices []terminal.Choice, at int) (int, error)
	Fill(p terminal.Page, fields []terminal.Field, check func(values []string, at int) string) ([]string, error)
	AskNewPassword(p terminal.Page, least, most int) (string, error)
	Confirm(p terminal.Page, enter string, rows ...terminal.Row) error
	Work(p terminal.Page, names ...string) *terminal.Steps
}

// windowOf is another one in tests, where nobody can press Esc.
var windowOf = func(s *terminal.Screen) window { return s }

type question struct {
	ask        func(canGoBack bool) error
	isAnswered bool // in an earlier try, so nobody is asked again
}

// askAll asks one after the other. Esc goes one back, and at the first one it is terminal.ErrBack for the caller.
func askAll(at func(int), list []question) error {
	for i := 0; i < len(list); {
		if list[i].isAnswered {
			i++
			continue
		}
		before := i - 1
		for before >= 0 && list[before].isAnswered {
			before--
		}
		at(i)
		err := list[i].ask(before >= 0)
		switch {
		case errors.Is(err, terminal.ErrBack) && before >= 0:
			i = before
		case err != nil:
			return err
		default:
			i++
		}
	}
	return nil
}

const usualServer = "vps"

func askName(w window, server *setup.Server, canGoBack bool) error {
	page := terminal.Page{Title: "What is its name?", Text: "The dashboard shows it, and so does the terminal of the VPS.", CanGoBack: canGoBack}
	field := terminal.Field{Name: "Name", Start: cmp.Or(server.Name, usualServer), Note: func([]string) string { return "Small letters, digits and hyphens" }}
	values, err := w.Fill(page, []terminal.Field{field}, func(values []string, _ int) string { return errorText(setup.CheckName(values[0])) })
	if err == nil {
		server.Name = values[0]
	}
	return err
}

func askPasswords(w window, server *setup.Server, canGoBack bool) error {
	password, err := w.AskNewPassword(terminal.Page{Title: "Choose a password", CanGoBack: canGoBack,
		Text: "For the dashboard, and to start and stop " + server.Name + ". Write it down. The user root has the same one, for the screen of the VPS: vps console"},
		config.MinPasswordLength, setup.MaxRootPassword)
	if err != nil {
		return err
	}
	server.PasswordHash = config.HashPassword(password)
	server.RootHash, err = setup.HashRoot(password)
	return err
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ready is what the last page of an installation says.
type ready struct {
	name         string
	rows         []terminal.Row
	hasDashboard bool // on this computer
}

// inSetup runs work on the screen of the setup. ready is nil when there is no VPS yet, for example before a restart.
func inSetup(screen *terminal.Screen, names []string, open func() error, work func(at func(int)) (*ready, error)) error {
	return screen.Setup(cmp.Or(release.Version, "development"), names, func(f *terminal.Setup) error {
		r, err := work(f.At)
		if err != nil || r == nil {
			return err
		}
		f.At(len(names))
		enter := ""
		if r.hasDashboard {
			enter = "open the dashboard"
		}
		// The VPS runs, so nothing that happens on this page is a failure.
		if isEnter, _ := screen.Done(r.name+" runs", enter, r.rows...); isEnter {
			return open()
		}
		return nil
	})
}

func readyToInstall(canGoBack bool) terminal.Page {
	return terminal.Page{Title: "Ready to install", Text: "It takes 5 to 15 minutes, and you can use the computer meanwhile.", CanGoBack: canGoBack}
}

func installPage(name string) terminal.Page {
	return terminal.Page{Title: "Installing " + name, HasClock: true}
}

// useIt is for the last page. typed is what starts this program.
func useIt(typed string, v vps) []terminal.Row {
	return []terminal.Row{
		{Name: "From now on", Text: "Open a new terminal and type: " + typed},
		{Name: "With the computer", Text: "It stays off until you run: " + typed + " start" + v.words()},
		{Name: "Mac or phone", Text: "On the page Devices, press Add device."},
		{Name: "Next step", Text: "In the dashboard, give your VPS an address, such as vps.example.com."},
	}
}

// shownNow is about the address of the dashboard after another VPS than the main one was made.
func shownNow(typed string, v vps) string {
	if v.IsMain {
		return ""
	}
	return fmt.Sprintf(" shows this VPS now. To see the first one there, type: %s open %s, and for this one: %[1]s open%[3]s", typed, usualName, v.words())
}
