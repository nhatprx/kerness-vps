package accounts

import (
	"maps"
	"slices"
)

// The rights on static sites are apart from those on projects, because a site from before both had to have names of their
// own can be called like a project of somebody else.

// MaySite is May for a static site.
func (p Person) MaySite(right Right, site string) bool { return p.may(right, p.SiteRights[site]) }

// OwnsSite is Owns for a static site.
func (p Person) OwnsSite(site string) bool {
	return p.IsOwner() || p.MaySite(Manage, site) && slices.Contains(p.OwnSites, site)
}

// SiteOwner is the person whose site it is. Without another one, that is the owner of the VPS.
func (m *Manager) SiteOwner(site string) Person {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.members {
		if slices.Contains(a.OwnSites, site) {
			return a.Person
		}
	}
	return m.owner.Person
}

// ProjectOwner is the same for a project.
func (m *Manager) ProjectOwner(project string) Person {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.members {
		if slices.Contains(a.Own, project) {
			return a.Person
		}
	}
	return m.owner.Person
}

// GiveSite makes a new site the person's own.
func (m *Manager) GiveSite(id, site string) error {
	return m.change(id, func(a *account) {
		a.SiteRights = with(a.SiteRights, site)
		if !slices.Contains(a.OwnSites, site) {
			a.OwnSites = append(slices.Clone(a.OwnSites), site)
		}
	})
}

func (m *Manager) SetSiteRights(id string, rights map[string]Right) error {
	p, _ := m.Find(id)
	if err := checkRights(rights, p.OwnSites, ErrOwnSite); err != nil {
		return err
	}
	return m.change(id, func(a *account) {
		a.SiteRights = maps.Clone(rights)
		for _, site := range a.OwnSites { // also one that was made while the owner had the page open
			a.SiteRights = with(a.SiteRights, site)
		}
	})
}

// ForgetSite takes the rights on a site from everyone, so that a later one with the same name starts without them.
func (m *Manager) ForgetSite(site string) error {
	return m.forget(func(a *account) bool {
		if _, ok := a.SiteRights[site]; !ok && !slices.Contains(a.OwnSites, site) {
			return false
		}
		a.SiteRights = maps.Clone(a.SiteRights)
		delete(a.SiteRights, site)
		a.OwnSites = without(a.OwnSites, site)
		return true
	})
}
