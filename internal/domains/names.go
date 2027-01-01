package domains

import (
	"context"
	"errors"
	"slices"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/project"
)

// Whoever makes something here waits for this, and Cloudflare may not answer at all.
const nameWithin = 10 * time.Second

func (m *Manager) names(ctx context.Context) ([]string, error) {
	if m.Names == nil {
		return nil, nil
	}
	return m.Names(ctx)
}

// CheckName says why a new project, site or function cannot have this name, or nil. The name is also its address under the main
// domain, so it has to be free there too. A TakenError may tell about things that are not for everybody.
func (m *Manager) CheckName(ctx context.Context, name string) error {
	_, err := m.LookUpName(ctx, name)
	return err
}

// LookUpName is CheckName with a note for a name that Cloudflare could not be asked about. That is no reason to refuse it:
// the VPS works without the internet too, and Publish asks again.
func (m *Manager) LookUpName(ctx context.Context, name string) (note string, err error) {
	others, err := m.names(ctx)
	if err != nil {
		return "", err
	}
	s := m.current()
	if why := s.taken(Domain{}, name, others); why != "" {
		return "", TakenError(why + ". Choose another name")
	}
	if s.Base == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, nameWithin)
	defer cancel()
	address := name + "." + s.Base
	why, err := m.takenAtCloudflare(ctx, s, address)
	switch {
	case err != nil:
		return "Cloudflare could not be asked whether " + address + " is free. If it is not, Publish will say so", nil
	case why != "":
		return "", TakenError(why + ". Choose another name")
	}
	return "", nil
}

// taken says what on this VPS has a label, or "". What belongs to of itself is not in its way. Without of, it is about
// something new, which may get back the address of a project that is gone.
func (s settings) taken(of Domain, label string, others []string) string {
	isNew := of.target() == Domain{}
	isOwn := func(d Domain) bool {
		if isNew {
			return d.called() == label
		}
		return d.target() == of.target()
	}
	isElse := func(d Domain) bool { return !isOwn(d) }
	switch {
	case IsReserved(label):
		return "The name " + label + " is reserved"
	case (isNew || label != of.called()) && slices.Contains(others, label):
		return label + " is already the name of an instance"
	case slices.ContainsFunc(s.reservations(), func(d Domain) bool { return d.Name == label+"."+s.Base && isElse(d) }):
		return label + "." + s.Base + " is already used here for something else"
	}
	return ""
}

// reservations are all names that nothing else can get: also those of the doors while they are off, and those that come
// back when something is published again.
func (s settings) reservations() []Domain {
	list := slices.Clip(s.Domains)
	if s.Base == "" {
		return list
	}
	for _, kind := range DoorKinds {
		if _, isOn := s.door(kind); !isOn {
			list = append(list, Domain{Name: s.label(kind) + "." + s.Base, Door: kind})
		}
	}
	for _, k := range s.Kept {
		k.Name += "." + s.Base
		list = append(list, k)
	}
	return list
}

// Taken are the names that nothing new can get, as far as the VPS knows.
func (m *Manager) Taken() (names []string) {
	for _, d := range m.current().reservations() {
		names = append(names, d.Name)
	}
	return names
}

// takenAtCloudflare says what a record that is there already is for, or "". It is never changed.
func (m *Manager) takenAtCloudflare(ctx context.Context, s settings, name string) (why string, err error) {
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	client, err := m.cloud.Client(ctx)
	if err != nil {
		return "", err
	}
	zone, err := findZone(ctx, client, name)
	if err != nil {
		return "", err
	}
	_, err = s.find(ctx, client, zone.ID, name, false)
	var other cloudflare.OtherVPSError
	switch {
	case errors.As(err, &other):
		return other.Error() + ". Its DNS record is still at Cloudflare, and can be deleted there", nil
	case errors.As(err, new(project.InputError)):
		return name + " is already used for something else at Cloudflare", nil
	}
	return "", err
}

// forgetKept is for something that was deleted: a new one of this name gets the usual address.
func (m *Manager) forgetKept(of Domain) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	isIt := func(k Domain) bool { return k.target() == of.target() }
	if !slices.ContainsFunc(s.Kept, isIt) {
		return nil
	}
	s.Kept = slices.DeleteFunc(s.Kept, isIt)
	return m.save(s)
}
