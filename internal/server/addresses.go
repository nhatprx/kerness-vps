package server

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/store"
)

// Doors are the names of the dashboard on the internet, under the main domain of the owner.
type Doors interface {
	Base() string
	DoorName(kind string) string // "" while it is off
	Taken() []string             // also what is kept for a door that is off
	Doors() []domains.Door
	SetBase(ctx context.Context, base string, labels map[string]string, takeOver bool) error
	SetDoor(ctx context.Context, kind string, isOn, takeOver bool) error
	RemoveBase(ctx context.Context) error
}

const (
	hereLife   = 10 * time.Minute
	hereWithin = 4 * time.Second
)

// here remembers the public addresses of the network of the VPS.
type here struct {
	mu   sync.Mutex
	at   time.Time
	list []netip.Addr
}

func (s *server) hereNow(ctx context.Context, isFresh bool) []netip.Addr {
	s.here.mu.Lock()
	defer s.here.mu.Unlock()
	if isFresh || time.Since(s.here.at) > hereLife {
		ctx, cancel := context.WithTimeout(ctx, hereWithin)
		defer cancel()
		s.here.list, s.here.at = s.PublicAddresses(ctx), time.Now()
	}
	return s.here.list
}

type doorView struct {
	Kind  string  `json:"kind"`
	Label string  `json:"label"`
	Name  string  `json:"name"`
	IsOn  bool    `json:"isOn"`
	State string  `json:"state"`
	Error *string `json:"error"`
}

type allowedView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Range    string `json:"range"`
	LastUsed *int64 `json:"lastUsed"`
	// IsHere is for the network of the VPS, and IsCurrent for the entry through which this very request came.
	IsHere    bool `json:"isHere"`
	IsCurrent bool `json:"isCurrent"`
}

func (s *server) addresses(_ http.ResponseWriter, r *http.Request) (any, error) {
	entries, hasStep := s.Allowed.Entries(), s.SecondSteps.IsOn(accounts.Owner)
	now := s.Domains.State()
	doors := []doorView{}
	for _, d := range s.Domains.Doors() {
		v := doorView{Kind: d.Kind, Label: d.Label, Name: d.Name, IsOn: d.IsOn, State: "ready"}
		switch {
		case !d.IsOn:
			v.State = "off"
		case d.Kind == domains.OwnerDoor && !hasStep:
			v.State = "needsSecondStep"
		case d.Kind == domains.OwnerDoor && len(entries) == 0:
			v.State = "needsAddress"
		case !now.Connected:
			v.State = "connecting"
		}
		if d.IsOn {
			v.Error = now.Error
		}
		doors = append(doors, v)
	}
	isNew := false
	if err := s.Store.FirstRun(&isNew); err != nil {
		return nil, err
	}
	here, current := s.hereNow(r.Context(), false), currentSession(r).from.entry
	list := []allowedView{}
	for _, e := range entries {
		v := allowedView{ID: e.ID, Name: e.Name, Range: e.Text(), IsHere: slices.ContainsFunc(here, e.Range.Contains), IsCurrent: e.ID == current}
		if !e.LastUsed.IsZero() {
			v.LastUsed = new(e.LastUsed.UnixMilli())
		}
		list = append(list, v)
	}
	zones := []string{}
	for _, z := range s.Cloudflare.State().Zones {
		zones = append(zones, z.Name)
	}
	var texts []string
	for _, ip := range here {
		texts = append(texts, ip.String())
	}
	return map[string]any{"base": s.Domains.Base(), "doors": doors, "allowed": list, "here": strings.Join(texts, ", "),
		"secondStep": hasStep, "zones": zones, "isNew": isNew}, nil
}

func (s *server) firstRunSeen(http.ResponseWriter, *http.Request) (any, error) {
	return nil, s.Store.SetFirstRun(false)
}

// nameOf is the name of a door, also while it is off.
func (s *server) nameOf(kind string) string {
	for _, d := range s.Domains.Doors() {
		if d.Kind == kind {
			return d.Name
		}
	}
	return ""
}

// leaveNames ends what browsers still have for the names of the doors from before. An instance can get such a name next, and
// then browsers send it their cookies for that name. before has the names by the kinds of the doors.
func (s *server) leaveNames(before map[string]string) error {
	var err error
	for kind, name := range before {
		if name == "" || s.nameOf(kind) == name {
			continue
		}
		s.closeDoors(kind)
		if kind == domains.OwnerDoor {
			err = s.Browsers.RemoveAll()
		}
	}
	return err
}

func (s *server) doorNames() map[string]string {
	return map[string]string{domains.OwnerDoor: s.nameOf(domains.OwnerDoor), domains.DevDoor: s.nameOf(domains.DevDoor)}
}

func (s *server) setBase(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Domain string `json:"domain"`
		VPS    string `json:"vps"`
		Dev    string `json:"dev"`
		takeOver
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	plain := func(text string) string { return strings.ToLower(strings.TrimSpace(text)) }
	base := plain(in.Domain)
	labels := map[string]string{domains.OwnerDoor: plain(in.VPS), domains.DevDoor: plain(in.Dev)}
	before := s.doorNames()
	err := s.logged(r, "Set the main domain to "+base, func(ctx context.Context) error {
		if err := s.Domains.SetBase(ctx, base, labels, in.TakeOver); err != nil {
			return err
		}
		return s.moveAddresses(ctx)
	})
	s.requests.checkAgain() // a door may have another name now
	return nil, errors.Join(err, s.leaveNames(before))
}

func (s *server) removeBase(_ http.ResponseWriter, r *http.Request) (any, error) {
	before := s.doorNames()
	err := s.logged(r, "Remove the main domain", func(ctx context.Context) error {
		err := s.Domains.RemoveBase(ctx)
		if s.Domains.Base() != "" {
			return err
		}
		return errors.Join(err, s.moveAddresses(ctx)) // which takes the projects and sites off the internet
	})
	if s.Domains.Base() == "" {
		s.closeDoors()
	}
	return nil, errors.Join(err, s.leaveNames(before))
}

func (s *server) setDoor(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		IsOn *bool `json:"isOn"`
		takeOver
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	kind := r.PathValue("door")
	if in.IsOn == nil || s.doors[kind] == nil {
		return nil, badRequest("The data sent is not valid")
	}
	label := map[bool]string{true: "Turn on", false: "Turn off"}[*in.IsOn] + " the address for " + map[string]string{domains.OwnerDoor: "the owner", domains.DevDoor: "developers"}[kind]
	err := s.logged(r, label, func(ctx context.Context) error { return s.Domains.SetDoor(ctx, kind, *in.IsOn, in.TakeOver) })
	if s.Domains.DoorName(kind) == "" {
		s.closeDoors(kind)
	}
	return nil, err
}

func (s *server) allowAddress(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name  string `json:"name"`
		Range string `json:"range"`
		Here  bool   `json:"here"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	ranges := []string{strings.TrimSpace(in.Range)}
	if in.Here {
		ranges = nil
		found := s.hereNow(r.Context(), true)
		if len(found) == 0 {
			return nil, failure{http.StatusBadGateway, "Could not find out the public address of the network of the VPS. Type it instead"}
		}
		for _, ip := range found {
			if _, ok := s.Allowed.Find(ip); !ok {
				ranges = append(ranges, ip.String())
			}
		}
		if len(ranges) == 0 {
			return nil, badRequest("This network is allowed already")
		}
	}
	for _, text := range ranges {
		if err := s.Allowed.Add(in.Name, text); err != nil {
			return nil, err
		}
		s.event(r, store.Auth, "Allowed "+text+" ("+strings.TrimSpace(in.Name)+") to open the dashboard through the internet", true)
	}
	return nil, nil
}

func (s *server) forbidAddress(_ http.ResponseWriter, r *http.Request) (any, error) {
	gone, err := s.Allowed.Remove(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	s.sessions.endWhere(func(one session) bool { return one.from.entry == gone.ID })
	s.requests.checkAgain()
	s.event(r, store.Auth, "Removed "+gone.Text()+" ("+gone.Name+") from the allowed addresses", true)
	return nil, nil
}
