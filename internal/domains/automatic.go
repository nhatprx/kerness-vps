package domains

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vps-control/internal/cloudflare"
	"vps-control/internal/project"
)

// Automatic says why a project or a site has a name under the main domain of the VPS that nobody typed. For the project
// shop that is shop.example.com, and shop-8080.example.com for a second port.
//
// Two of them can want the same name: the project shop with its port 8080, and a project called shop-8080. The rule is:
// a name that something else has or is called is taken, and a number is added until one is free. So what is published
// never moves, whatever is made later.
type Automatic string

const (
	Main    Automatic = "main"
	OfAPort Automatic = "port"
)

const (
	mostNames = 10 // of one project, because each is a record at Cloudflare
	mostTries = 9  // shop-9 is the last
)

// These are for everybody who may publish. They tell nothing about the rest of the VPS.
const (
	ErrNoBase       = project.InputError("The VPS has no main domain yet. The owner sets it on the page Cloudflare")
	ErrBadPort      = project.InputError("The port must be from 1 to 65535")
	ErrManyNames    = project.InputError("A project can have at most 10 public ports")
	ErrNoFreeName   = project.InputError("All addresses that begin with this name are reserved or in use. Choose another name")
	ErrNotPublished = project.InputError("This port is not public")
)

// reserved labels look like a part of the VPS or of the owner's company, or mail programs and browsers trust them.
var reserved = strings.Fields(`vps dev www mail smtp imap pop ftp ns ns1 ns2 api admin administrator login signin auth sso
	account accounts support help status billing pay secure webmail autodiscover autoconfig mx root cloudflare dashboard`)

// IsReserved says whether a label is never given to a project or a site by itself.
func IsReserved(label string) bool {
	// Browsers show xn-- as letters of other alphabets, which can look like any other name.
	return slices.Contains(reserved, label) || strings.HasPrefix(label, "_") || strings.HasPrefix(label, "xn--")
}

func (d Domain) called() string { return d.Project + d.Site } // one of them is always ""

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

// candidates are the names that a new port of a project, or a site, can get now. others are the names of all projects
// and sites.
func candidates(list []Domain, of Domain, base string, others []string) (names []string, kind Automatic) {
	first, kind := of.called(), Main
	if slices.ContainsFunc(automatic(list, of, base), func(d Domain) bool { return d.Automatic == Main }) {
		first, kind = first+"-"+strconv.Itoa(of.Port), OfAPort
	}
	for i := 1; i <= mostTries; i++ {
		label := first
		if i > 1 {
			label += "-" + strconv.Itoa(i)
		}
		name := label + "." + base
		isElsewhere := label != of.called() && slices.Contains(others, label)
		if !isElsewhere && !IsReserved(label) && !slices.ContainsFunc(list, func(d Domain) bool { return d.Name == name }) {
			names = append(names, name)
		}
	}
	return names, kind
}

// AddressOf is the automatic name of a project or a site, also when it is not public yet. Only when it is published,
// Cloudflare is asked whether the name is really free. It is "" when there is none.
func AddressOf(list []Domain, of Domain, base string, others []string) (name string, isPublic bool) {
	if base == "" {
		return "", false
	}
	now := automatic(list, of, base)
	for _, d := range now {
		if d.Automatic == Main {
			return d.Name, true
		}
	}
	if names, _ := candidates(list, of, base, others); len(names) > 0 {
		name = names[0]
	}
	return name, len(now) > 0
}

// Publish gives a port of a project, or a site, its automatic name. wanted is the name that it would have got if that
// was free. A record that somebody else made is never changed, the next name is taken instead.
func (m *Manager) Publish(ctx context.Context, base string, of Domain, others []string) (name, wanted string, err error) {
	switch {
	case base == "":
		return "", "", ErrNoBase
	case of.Project != "" && (of.Port < 1 || of.Port > 65535):
		return "", "", ErrBadPort
	}
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	if s.Base != base { // it was changed since it was asked for, and what follows such a change is over
		return "", "", ErrNoBase
	}
	list := s.taken()
	now := automatic(list, of, base)
	if at := slices.IndexFunc(now, func(d Domain) bool { return d.Port == of.Port }); at >= 0 {
		return now[at].Name, now[at].Name, m.set(ctx, now[at], false) // once more, in case something is missing
	}
	if len(now) >= mostNames {
		return "", "", ErrManyNames
	}
	names, kind := candidates(list, of, base, others)
	wanted = of.called()
	if kind == OfAPort {
		wanted += "-" + strconv.Itoa(of.Port)
	}
	of.Automatic = kind
	if of.Name, err = m.firstFree(ctx, base, names); err != nil {
		return "", "", err
	}
	return of.Name, wanted + "." + base, m.set(ctx, of, false)
}

func (m *Manager) firstFree(ctx context.Context, base string, names []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	client, err := m.cloud.Client(ctx)
	if err != nil {
		return "", err
	}
	zone, err := findZone(ctx, client, base)
	if err != nil {
		return "", err
	}
	s := m.current()
	for _, name := range names {
		_, err := s.find(ctx, client, zone.ID, name, false)
		if err == nil {
			return name, nil
		}
		if !errors.As(err, new(project.InputError)) && !errors.As(err, new(cloudflare.OtherVPSError)) {
			return "", err
		}
	}
	return "", ErrNoFreeName
}

// Unpublish takes the automatic name of a port, or of a site, off the internet. Names that were typed stay.
func (m *Manager) Unpublish(ctx context.Context, of Domain) error {
	isIt := func(d Domain) bool { return d.Automatic != "" && d.target() == of.target() && d.Port == of.Port }
	if !slices.ContainsFunc(m.State().Domains, isIt) {
		return ErrNotPublished
	}
	return m.leave(ctx, isIt)
}

// MoveAutomatic follows a change of the main domain: what is public gets its name under the new one before it loses the
// old one. Without a new one, it is not public any more. One failure does not keep the others from moving.
func (m *Manager) MoveAutomatic(ctx context.Context, base string, others []string) error {
	var old []Domain
	for _, d := range m.State().Domains {
		if d.Automatic != "" && !isUnder(d.Name, base) {
			old = append(old, d)
		}
	}
	slices.SortStableFunc(old, func(a, b Domain) int { return strings.Compare(string(a.Automatic), string(b.Automatic)) }) // main before port
	var failed error
	for _, d := range old {
		if base != "" {
			if _, _, err := m.Publish(ctx, base, Domain{Project: d.Project, Site: d.Site, Port: d.Port}, others); err != nil {
				failed = errors.Join(failed, fmt.Errorf("%s keeps its address: %w", d.Name, err))
				continue
			}
		}
		failed = errors.Join(failed, m.leave(ctx, func(o Domain) bool { return o == d }))
	}
	return failed
}
