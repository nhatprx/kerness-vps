package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/monitor"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/tunnel"
)

// overview is the answer for the page, once or all the time. NewVersion is "" when there is nothing newer.
type overview struct {
	monitor.Snapshot
	NewVersion string `json:"newVersion"`
}

func (s *server) overview() (overview, error) {
	now, err := s.Monitor.Snapshot()
	return overview{now, s.Updates.NewVersion()}, err
}

func (s *server) snapshot(http.ResponseWriter, *http.Request) (any, error) {
	return s.overview()
}
func (s *server) history(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Store.History(r.FormValue("range"), time.Now())
}

// events are the newest ones, or with "before" those older than the event with that ID. "person" and "kind" leave out all
// others, so that somebody who causes many events cannot hide what else happened.
func (s *server) events(_ http.ResponseWriter, r *http.Request) (any, error) {
	filter := store.EventFilter{Kind: store.EventKind(r.FormValue("kind"))}
	if before := r.FormValue("before"); before != "" {
		var err error
		if filter.Before, err = strconv.ParseInt(before, 10, 64); err != nil || filter.Before < 1 {
			return nil, badRequest("The data sent is not valid")
		}
	}
	if r.Form.Has("person") { // empty stands for what happened by itself
		filter.Person = new(r.FormValue("person"))
	}
	return s.Store.FindEvents(filter)
}
func (s *server) eventPeople(http.ResponseWriter, *http.Request) (any, error) {
	return s.Store.EventPeople()
}

// deviceView shows the name of the person, not the ID.
type deviceView struct {
	tunnel.Device
	Person string `json:"person"`
}

func (s *server) devices(_ http.ResponseWriter, r *http.Request) (any, error) {
	devices, err := s.Network.Devices(r.Context(), r.RemoteAddr)
	if err != nil {
		return nil, err
	}
	list := []deviceView{}
	for _, d := range devices {
		p, _ := s.Accounts.Find(d.Person)
		list = append(list, deviceView{d, p.Name})
	}
	return list, nil
}

func (s *server) addDevice(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name   string `json:"name"`
		Person string `json:"person"` // the ID
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, ok := s.Accounts.Find(in.Person)
	if !ok {
		return nil, accounts.ErrNoPerson
	}
	file, err := s.Network.AddDevice(p.ID, in.Name)
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Added device "+in.Name+" of "+p.Name, true)
	return map[string]string{"file": file}, nil
}

func (s *server) removeDevice(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	devices, err := s.Network.Devices(r.Context(), r.RemoteAddr)
	if err != nil {
		return nil, err
	}
	for _, d := range devices {
		if d.Name == name && d.Current {
			return nil, badRequest("You cannot delete the device you are using")
		}
	}
	err = s.Network.RemoveDevice(name)
	// Its address can go to another device now, which must not get what was still open. Also after an error: the device
	// may be gone all the same, and its owner wants it out in any case.
	s.sessions.endWhere(func(one session) bool { return one.device == name })
	s.requests.checkAgain()
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Deleted device "+name, true)
	return nil, nil
}

func (s *server) dynDNS(http.ResponseWriter, *http.Request) (any, error) {
	return s.DynDNS.State(), nil
}

func (s *server) setDynDNS(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name string `json:"name"`
		takeOver
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.DynDNS.Configure(r.Context(), in.Name, in.TakeOver); err != nil {
		return nil, err
	}
	message := "Turned off Auto-update IP"
	if in.Name != "" {
		message = "Turned on Auto-update IP for " + in.Name
	}
	s.event(r, store.Auth, message, true)
	return s.dynDNS(w, r)
}

type endpoint struct {
	Endpoint string `json:"endpoint"`
}

func (s *server) endpoint(http.ResponseWriter, *http.Request) (any, error) {
	return endpoint{s.Network.Endpoint()}, nil
}

func (s *server) setEndpoint(w http.ResponseWriter, r *http.Request) (any, error) {
	var in endpoint
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.Network.SetEndpoint(in.Endpoint); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Changed the VPS address to "+s.Network.Endpoint(), true)
	return s.endpoint(w, r)
}

func (s *server) containers(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Machine.Containers(r.Context(), true)
}
func (s *server) services(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Machine.Services(r.Context())
}
func (s *server) processes(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Machine.Processes(r.Context())
}

type logText struct {
	Text string `json:"text"`
}

func (s *server) containerLogs(_ http.ResponseWriter, r *http.Request) (any, error) {
	text, err := s.Machine.ContainerLogs(r.Context(), r.FormValue("name"))
	return logText{text}, err
}
func (s *server) serviceLogs(_ http.ResponseWriter, r *http.Request) (any, error) {
	text, err := s.Machine.ServiceLogs(r.Context(), r.FormValue("name"))
	return logText{text}, err
}

// logged records the outcome of an action. The work outlives the request: closing the tab must not abort it.
func (s *server) logged(r *http.Request, label string, work func(context.Context) error) error {
	err := work(context.WithoutCancel(r.Context()))
	if err != nil {
		label += ": " + err.Error()
	}
	s.event(r, store.Action, label, err == nil)
	return err
}

func (s *server) power(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Action  system.PowerAction `json:"action"`
		Confirm string             `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	label, ok := map[system.PowerAction]string{system.Restart: "Restart VPS", system.Shutdown: "Shut down VPS"}[in.Action]
	if !ok {
		return nil, badRequest("This action is not valid")
	}
	// Nothing on the VPS can turn it back on, so shutting down needs its name, checked here and not only in the UI.
	if in.Action == system.Shutdown && in.Confirm != s.Monitor.Name() {
		return nil, badRequest("The VPS name you typed does not match")
	}
	return nil, s.logged(r, label, func(ctx context.Context) error { return s.Machine.Power(ctx, in.Action) })
}

type target struct {
	Name string      `json:"name"`
	Verb system.Verb `json:"verb"`
}

var verbLabel = map[system.Verb]string{"start": "Start", "stop": "Stop", "restart": "Restart"}

func decodeTarget(r *http.Request) (target, error) {
	var t target
	if err := decode(r, &t); err != nil {
		return t, err
	}
	if !t.Verb.Valid() {
		return t, badRequest("This action is not valid")
	}
	return t, nil
}

func (s *server) containerAction(_ http.ResponseWriter, r *http.Request) (any, error) {
	t, err := decodeTarget(r)
	if err != nil {
		return nil, err
	}
	s.Monitor.ExpectContainer(t.Name, t.Verb == "stop")
	err = s.logged(r, verbLabel[t.Verb]+" container "+t.Name, func(ctx context.Context) error {
		return s.Machine.ContainerAction(ctx, t.Name, t.Verb)
	})
	switch {
	case t.Verb != "stop":
	case err != nil:
		s.Monitor.ExpectContainer(t.Name, false)
	default:
		s.Monitor.ContainerStopped(t.Name)
	}
	return nil, err
}

const ownService = "vps-control.service"

func (s *server) serviceAction(_ http.ResponseWriter, r *http.Request) (any, error) {
	t, err := decodeTarget(r)
	if err != nil {
		return nil, err
	}
	if t.Name == ownService && t.Verb == "stop" {
		return nil, badRequest("This is the dashboard itself. Without it nobody could get into the VPS to start it again")
	}
	return nil, s.logged(r, verbLabel[t.Verb]+" service "+t.Name, func(ctx context.Context) error {
		return s.Machine.ServiceAction(ctx, t.Name, t.Verb)
	})
}

// settingsView never contains the Telegram token itself.
type settingsView struct {
	store.Settings
	HasTelegramToken bool `json:"hasTelegramToken"`
}

func (s *server) settings(http.ResponseWriter, *http.Request) (any, error) {
	settings, err := s.Store.Settings()
	if err != nil {
		return nil, err
	}
	token, err := s.Store.TelegramToken()
	return settingsView{Settings: settings, HasTelegramToken: token != ""}, err
}

var telegramToken = regexp.MustCompile(`^\d+:[A-Za-z0-9_-]+$`)

func validate(v store.Settings) error {
	for _, p := range []int{v.CPUPercent, v.MemPercent, v.DiskPercent} {
		if p < 10 || p > 100 {
			return badRequest("Alert limits must be from 10 to 100")
		}
	}
	if v.SustainMinutes < 1 || v.SustainMinutes > 60 {
		return badRequest("The time for high CPU or RAM must be from 1 to 60 minutes")
	}
	if len(v.TelegramChatID) > 64 || len(v.Sites) > 50 {
		return badRequest("The chat ID is too long, or there are too many website addresses")
	}
	for _, site := range v.Sites {
		u, err := url.Parse(site)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(site) > 500 {
			return badRequest("This website address is not valid: " + site)
		}
	}
	return nil
}

func (s *server) saveSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		store.Settings
		// Absent keeps the stored token, null removes it.
		TelegramToken json.RawMessage `json:"telegramToken"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := validate(in.Settings); err != nil {
		return nil, err
	}
	var token *string
	if in.TelegramToken != nil {
		if err := json.Unmarshal(in.TelegramToken, &token); err != nil || (token != nil && !telegramToken.MatchString(*token)) {
			return nil, badRequest("The bot token is not valid")
		}
		if token == nil {
			token = new("")
		}
	}
	slices.Sort(in.Sites)
	in.Sites = append([]string{}, slices.Compact(in.Sites)...)
	if err := s.Store.SaveSettings(in.Settings); err != nil {
		return nil, err
	}
	if token != nil {
		if err := s.Store.SetTelegramToken(*token); err != nil {
			return nil, err
		}
	}
	s.event(r, store.Action, "Saved settings", true)
	go s.Monitor.CheckSites(s.sessions.base)
	return s.settings(w, r)
}

func (s *server) testTelegram(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.Monitor.SendTelegram(r.Context(), "✅ ["+s.Monitor.Name()+"] Test message from the dashboard")
}
