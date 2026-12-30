package domains

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"vps-control/internal/cloudflare"
	"vps-control/internal/project"
)

// The doors are names under the owner's main domain through which the dashboard can be reached from the internet: one for
// the owner, and one for the members, who are developers. Who gets in is a matter of package server.
const (
	OwnerDoor = "owner"
	DevDoor   = "dev"

	// DoorFolder is made by deploy/vps-control.service. Only the dashboard and cloudflared can open it: what comes through
	// the sockets in it is believed when it names the address of the visitor.
	DoorFolder = "/run/vps-control-door"
)

// DoorKinds are all doors, in the order in which the owner sees them.
var DoorKinds = []string{OwnerDoor, DevDoor}

var usualLabels = map[string]string{OwnerDoor: "vps", DevDoor: "dev"}

// DoorSocket is where the dashboard answers for a door.
func DoorSocket(door string) string { return DoorFolder + "/" + door + ".sock" }

// Door is what the owner sees of one.
type Door struct {
	Kind, Label string
	Name        string // "" without a main domain
	IsOn        bool
}

// TakenError says that a name is in use for something else, and that another first part would help.
type TakenError string

func (e TakenError) Error() string { return string(e) }

var validLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// closeUnknown takes a name off the internet that leads to nothing that is known here. A version from before the doors
// does not keep what it does not know, so that is what a door is after going back to one and forward again.
func (s *settings) closeUnknown() {
	for _, d := range s.Domains {
		if d.target() == (Domain{}) {
			s.Leaving = append(s.Leaving, d)
		}
	}
	s.Domains = slices.DeleteFunc(s.Domains, func(d Domain) bool { return d.target() == (Domain{}) })
}

func (s settings) label(door string) string {
	if label := s.Labels[door]; label != "" {
		return label
	}
	return usualLabels[door]
}

func (s settings) door(kind string) (Domain, bool) {
	i := slices.IndexFunc(s.Domains, func(d Domain) bool { return d.Door == kind })
	if kind == "" || i < 0 {
		return Domain{}, false
	}
	return s.Domains[i], true
}

// Base is the main domain, or "" when the owner has not chosen one.
func (m *Manager) Base() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings.Base
}

// DoorName is the name of a door that is on, or "".
func (m *Manager) DoorName(kind string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, _ := m.settings.door(kind)
	return d.Name
}

// taken are all names that nothing else can get: also those of the doors while they are off.
func (s settings) taken() []Domain {
	list := s.Domains
	for _, kind := range DoorKinds {
		if _, isOn := s.door(kind); !isOn && s.Base != "" {
			list = append(slices.Clip(list), Domain{Name: s.label(kind) + "." + s.Base, Door: kind})
		}
	}
	return list
}

// Taken is for AddressOf.
func (m *Manager) Taken() []Domain { return m.current().taken() }

func (m *Manager) Doors() (list []Door) {
	s := m.current()
	for _, kind := range DoorKinds {
		d := Door{Kind: kind, Label: s.label(kind)}
		if s.Base != "" {
			d.Name = d.Label + "." + s.Base
			_, d.IsOn = s.door(kind)
		}
		list = append(list, d)
	}
	return list
}

func (m *Manager) keepBase(base string, labels map[string]string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	s.Base, s.Labels = base, labels
	return m.save(s)
}

// SetBase chooses the main domain, which has to be in the connected account, and publishes the doors under it. With the
// same domain, it gives the doors that are on other names.
func (m *Manager) SetBase(ctx context.Context, base string, labels map[string]string, takeOver bool) error {
	m.doors.Lock()
	defer m.doors.Unlock()
	before := m.current()
	next := before
	next.Base, next.Labels = base, map[string]string{}
	for _, kind := range DoorKinds {
		label := labels[kind]
		if label == "" {
			label = usualLabels[kind]
		}
		if !validLabel.MatchString(label) {
			return refuse("The first part of a name can only have the letters a to z, numbers and hyphens, for example %s", usualLabels[kind])
		}
		next.Labels[kind] = label
	}
	if next.label(OwnerDoor) == next.label(DevDoor) {
		return refuse("The two names must be different")
	}
	if before.Base != "" && before.Base != base {
		return refuse("The main domain is %s. Remove it first", before.Base)
	}
	if err := cloudflare.CheckName(base); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	client, err := m.cloud.Client(ctx)
	if err != nil {
		return err
	}
	zone, err := findZone(ctx, client, base)
	if errors.Is(err, cloudflare.ErrNoZone) || err == nil && zone.Name != base {
		return missingBase(ctx, client, base)
	}
	if err != nil {
		return err
	}
	var wanted []Domain
	for _, kind := range DoorKinds {
		if _, isOn := before.door(kind); isOn || before.Base == "" {
			wanted = append(wanted, Domain{Name: next.label(kind) + "." + base, Door: kind})
		}
	}
	// All of them first: with only one in the way, nothing shall have changed.
	for _, d := range wanted {
		if at := before.index(d.Name); at >= 0 && before.Domains[at].Door == "" {
			return TakenError(d.Name + " is already used here for something else. Choose another name")
		}
		_, err := before.find(ctx, client, zone.ID, d.Name, takeOver)
		var used project.InputError
		if errors.As(err, &used) {
			return TakenError(used.Error())
		}
		if err != nil {
			return err
		}
	}
	// What the doors have now would be in their own way when they exchange their names.
	stale := func(d Domain) bool { return d.Door != "" && !slices.Contains(wanted, d) }
	if err := m.leave(ctx, stale); err != nil {
		return err
	}
	if err := m.keepBase(base, next.Labels); err != nil {
		return err
	}
	for _, d := range wanted {
		if err := m.Set(ctx, d, takeOver); err != nil {
			if before.Base == "" { // it never was one
				undo := context.WithoutCancel(ctx)
				_ = m.leave(undo, func(d Domain) bool { return d.Door != "" }) // Run goes on when this fails
				return errors.Join(err, m.keepBase("", nil))
			}
			return err
		}
	}
	return nil
}

func missingBase(ctx context.Context, client cloudflare.Client, base string) error {
	zones, err := client.Zones(ctx)
	if err != nil {
		return cloudflare.Lacks(cloudflare.ZoneRight, err)
	}
	var names []string
	for _, z := range zones {
		names = append(names, z.Name)
	}
	slices.Sort(names)
	if len(names) == 0 {
		return refuse("The Cloudflare account that is connected does not have %s, or any other domain", base)
	}
	return refuse("The Cloudflare account that is connected does not have %s. It has: %s", base, strings.Join(names, ", "))
}

// SetDoor turns one door on or off. Its name stays reserved for it.
func (m *Manager) SetDoor(ctx context.Context, kind string, isOn, takeOver bool) error {
	m.doors.Lock()
	defer m.doors.Unlock()
	s := m.current()
	if s.Base == "" {
		return refuse("Choose the main domain first")
	}
	if !slices.Contains(DoorKinds, kind) {
		return refuse("There is no such address")
	}
	if !isOn {
		return m.RemoveAll(ctx, Domain{Door: kind})
	}
	return m.Set(ctx, Domain{Name: s.label(kind) + "." + s.Base, Door: kind}, takeOver)
}

// RemoveBase also takes the doors off the internet. With an error, that goes on in the background.
func (m *Manager) RemoveBase(ctx context.Context) error {
	m.doors.Lock()
	defer m.doors.Unlock()
	if err := m.keepBase("", nil); err != nil {
		return err
	}
	return m.leave(ctx, func(d Domain) bool { return d.Door != "" })
}
