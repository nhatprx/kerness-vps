package accounts

import "slices"

// FunctionLimits are what all functions of one member may take together. They are apart from Limits: a function is not one
// of their projects, and only takes CPU and memory while somebody calls it.
type FunctionLimits struct {
	Count    int `json:"count"`
	CPU      int `json:"cpu"`
	MemoryGB int `json:"memoryGB"`
	DiskGB   int `json:"diskGB"`
}

// UsualFunctions is what a developer gets, unless the owner says otherwise.
var UsualFunctions = FunctionLimits{Count: 10, CPU: 1, MemoryGB: 1, DiskGB: 5}

// isValid also keeps sizes out that no machine can have. Without any functions, the sizes say nothing.
func (l FunctionLimits) isValid() bool {
	sizes := []int{l.CPU, l.MemoryGB, l.DiskGB}
	if l.Count > 0 && (slices.Min(sizes) < 1 || l.DiskGB < UsualFunctions.DiskGB) {
		return false
	}
	return !slices.ContainsFunc(append(sizes, l.Count), func(n int) bool { return n < 0 || n > mostOfAnything })
}

// MayFunctions is how much a member may have. Who was here before there were functions has the usual limits as a developer, and
// otherwise none. The owner has no limits, so it says nothing about them.
func (p Person) MayFunctions() FunctionLimits {
	switch {
	case p.FunctionLimits != nil:
		return *p.FunctionLimits
	case p.Limits.Projects > 0:
		return UsualFunctions
	}
	return FunctionLimits{}
}

// IsMaker says whether somebody may make functions.
func (p Person) IsMaker() bool { return p.IsOwner() || p.isActive() && p.MayFunctions().Count > 0 }

// OwnsFunction says whether somebody may do all with a function that belongs to owner. The functions of a person who is gone are
// those of the owner of the VPS, as with projects. Nobody can share one.
func (p Person) OwnsFunction(owner string) bool { return p.IsOwner() || p.isActive() && p.ID == owner }

// isActive is false for the zero value, and for a member who cannot do anything now.
func (p Person) isActive() bool { return p.ID != "" && !p.Disabled && !p.MustChoosePassword() }

func (m *Manager) SetFunctionLimits(id string, l FunctionLimits) error {
	if !l.isValid() {
		return ErrBadLimits
	}
	return m.change(id, func(a *account) { a.FunctionLimits = &l })
}

// FunctionOwner is the person with this ID, or the owner of the VPS when there is none.
func (m *Manager) FunctionOwner(id string) Person {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.find(id); ok {
		return a.Person
	}
	return m.owner.Person
}
