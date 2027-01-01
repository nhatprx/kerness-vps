package domains

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vps-control/internal/project"
)

// Automatic says why a project, a site or a function has a name under the main domain of the VPS that nobody typed. For the project
// shop that is shop.example.com, and shop-8080.example.com for a second port.
//
// The name is exactly that, or none. Two of them can want the same one: the project shop with its port 8080, and a project
// called shop-8080. Whoever comes later is refused, see names.go. So what is published never moves.
type Automatic string

const (
	Main    Automatic = "main"
	OfAPort Automatic = "port"
)

const mostNames = 10 // of one project, because each is a record at Cloudflare

// These are for everybody who may publish. They tell nothing about the rest of the VPS.
const (
	ErrNoBase       = project.InputError("The VPS has no main domain yet. The owner sets it on the page Cloudflare")
	ErrBadPort      = project.InputError("The port must be from 1 to 65535")
	ErrManyNames    = project.InputError("An instance can have at most 10 public ports")
	ErrNotPublished = project.InputError("This port is not public")
)

// reserved labels look like a part of the VPS or of the owner's company, or mail programs and browsers trust them.
var reserved = strings.Fields(`vps dev www mail smtp imap pop ftp ns ns1 ns2 api admin administrator login signin auth sso
	account accounts support help status billing pay secure webmail autodiscover autoconfig mx root cloudflare dashboard`)

// IsReserved says whether a label is never given to an instance by itself.
func IsReserved(label string) bool {
	// Browsers show xn-- as letters of other alphabets, which can look like any other name.
	return slices.Contains(reserved, label) || strings.HasPrefix(label, "_") || strings.HasPrefix(label, "xn--")
}

func (d Domain) called() string { return d.Project + d.Site + d.Function } // all but one are always ""

func isUnder(name, base string) bool {
	_, parent, _ := strings.Cut(name, ".")
	return base != "" && parent == base
}

// automatic finds the names of one thing that were given to it here.
func automatic(list []Domain, of Domain, base string) (names []Domain) {
	for _, d := range list {
		if d.Automatic != "" && d.target() == of.target() && isUnder(d.Name, base) {
			names = append(names, d)
		}
	}
	return names
}

// labelOf is the first part of the name that a port of a project, a site or a function gets when it is published now.
func (s settings) labelOf(of Domain, base string) (label string, kind Automatic) {
	port := 0
	label, kind = of.called(), Main
	if slices.ContainsFunc(automatic(s.Domains, of, base), func(d Domain) bool { return d.Automatic == Main }) {
		port, kind = of.Port, OfAPort
		label += "-" + strconv.Itoa(port)
	}
	if at := slices.IndexFunc(s.Kept, func(k Domain) bool { return k.target() == of.target() && k.Port == port }); at >= 0 {
		label = s.Kept[at].Name
	}
	return label, kind
}

// keepLabels remembers the addresses that are not what they would be today, such as shop-2.example.com: versions up to
// 1.3.0 added a number when a name was taken. They stay the same also after another port is published, or under another
// main domain.
func (s *settings) keepLabels() {
	for _, d := range s.Domains {
		label, _, _ := strings.Cut(d.Name, ".")
		usual, k := d.called(), d.target()
		if d.Automatic == OfAPort {
			usual, k.Port = usual+"-"+strconv.Itoa(d.Port), d.Port
		}
		isKept := slices.ContainsFunc(s.Kept, func(o Domain) bool { return o.target() == k.target() && o.Port == k.Port })
		if d.Automatic != "" && label != usual && !isKept {
			k.Name = label
			s.Kept = append(s.Kept, k)
		}
	}
}

// AddressOf is the automatic name of a project, a site or a function, also when it is not public yet. Only when it is published,
// Cloudflare is asked whether the name is really free. It is "" without a main domain.
func (m *Manager) AddressOf(of Domain) (name string, isPublic bool) {
	s := m.current()
	if s.Base == "" {
		return "", false
	}
	now := automatic(s.Domains, of, s.Base)
	for _, d := range now {
		if d.Automatic == Main {
			return d.Name, true
		}
	}
	label, _ := s.labelOf(of, s.Base)
	return label + "." + s.Base, len(now) > 0
}

// Publish gives a port of a project, a site or a function its automatic name. When something else has it, that is a TakenError.
func (m *Manager) Publish(ctx context.Context, base string, of Domain) (name string, err error) {
	others, err := m.names(ctx)
	if err != nil {
		return "", err
	}
	return m.publishNext(ctx, base, of, others)
}

func (m *Manager) publishNext(ctx context.Context, base string, of Domain, others []string) (name string, err error) {
	switch {
	case base == "":
		return "", ErrNoBase
	case of.Project != "" && (of.Port < 1 || of.Port > 65535):
		return "", ErrBadPort
	}
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	if s.Base != base { // it was changed since it was asked for, and what follows such a change is over
		return "", ErrNoBase
	}
	now := automatic(s.Domains, of, base)
	if at := slices.IndexFunc(now, func(d Domain) bool { return d.Port == of.Port }); at >= 0 {
		return now[at].Name, m.set(ctx, now[at], false) // once more, in case something is missing
	}
	if len(now) >= mostNames {
		return "", ErrManyNames
	}
	label, kind := s.labelOf(of, base)
	why := s.taken(of, label, others)
	if why == "" {
		if why, err = m.takenAtCloudflare(ctx, s, label+"."+base); err != nil {
			return "", err
		}
	}
	if why != "" {
		return "", TakenError(why + ". So this cannot be published at " + label + "." + base + ". The owner can give it another address under Domains")
	}
	of.Name, of.Automatic = label+"."+base, kind
	return of.Name, m.set(ctx, of, false)
}

// Unpublish takes the automatic name of a port, a site or a function off the internet. Names that were typed stay.
func (m *Manager) Unpublish(ctx context.Context, of Domain) error {
	isIt := func(d Domain) bool { return d.Automatic != "" && d.target() == of.target() && d.Port == of.Port }
	if !slices.ContainsFunc(m.State().Domains, isIt) {
		return ErrNotPublished
	}
	return m.leave(ctx, isIt)
}

// MoveAutomatic follows a change of the main domain: what is public gets its name under the new one before it loses the
// old one. Without a new one, it is not public any more. One failure does not keep the others from moving.
func (m *Manager) MoveAutomatic(ctx context.Context, base string) error {
	var old []Domain
	for _, d := range m.State().Domains {
		if d.Automatic != "" && !isUnder(d.Name, base) {
			old = append(old, d)
		}
	}
	slices.SortStableFunc(old, func(a, b Domain) int { return strings.Compare(string(a.Automatic), string(b.Automatic)) }) // main before port
	var others []string
	if base != "" && len(old) > 0 { // taking them off the internet needs no names
		var err error
		if others, err = m.names(ctx); err != nil {
			return err
		}
	}
	var failed error
	for _, d := range old {
		if base != "" {
			if _, err := m.publishNext(ctx, base, Domain{Project: d.Project, Site: d.Site, Function: d.Function, Port: d.Port}, others); err != nil {
				failed = errors.Join(failed, fmt.Errorf("%s keeps its address: %w", d.Name, err))
				continue
			}
		}
		failed = errors.Join(failed, m.leave(ctx, func(o Domain) bool { return o == d }))
	}
	return failed
}
