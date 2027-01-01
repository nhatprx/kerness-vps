package accounts

import (
	"errors"
	"slices"
)

// Limits are what the projects and static sites of one member may have together. A site counts as a project, and with its
// disk. Each number is the sum of what they can use at most, not of what they do use. Without any projects, a member makes
// none, as before there were developers.
type Limits struct {
	Projects int `json:"projects"`
	CPU      int `json:"cpu"`
	MemoryGB int `json:"memoryGB"`
	DiskGB   int `json:"diskGB"`
}

// Usual is what somebody new gets, unless the owner says otherwise.
var Usual = Limits{Projects: 2, CPU: 2, MemoryGB: 4, DiskGB: 40}

// mostOfAnything only keeps sums far away from an overflow. What the VPS really has is checked for each project.
const mostOfAnything = 1_000_000

var (
	ErrBadLimits  = errors.New("These limits are not valid")
	ErrOwnProject = errors.New("Somebody always has full access to an instance of their own")
	ErrOwnSite    = errors.New("Somebody always has full access to a static site of their own")
)

func (l Limits) isValid() bool {
	return !slices.ContainsFunc([]int{l.Projects, l.CPU, l.MemoryGB, l.DiskGB}, func(n int) bool { return n < 0 || n > mostOfAnything })
}

// IsDeveloper says whether a member may make projects and sites.
func (p Person) IsDeveloper() bool {
	return !p.IsOwner() && p.ID != "" && !p.Disabled && !p.MustChoosePassword() && p.Limits.Projects > 0
}

// Owns says whether a project belongs to this member, or whether this is the owner of the VPS, who may do all.
func (p Person) Owns(project string) bool {
	return p.IsOwner() || p.May(Manage, project) && slices.Contains(p.Own, project)
}

func (m *Manager) SetLimits(id string, l Limits) error {
	if !l.isValid() {
		return ErrBadLimits
	}
	return m.change(id, func(a *account) {
		if a.FunctionLimits == nil { // what the owner saw until now stays as it is
			now := a.MayFunctions()
			a.FunctionLimits = &now
		}
		a.Limits = l
	})
}

// Give makes a new project the member's own. The right goes with it: a version from before there were developers only
// knows rights, and drops Own when it takes them away.
func (m *Manager) Give(id, project string) error {
	return m.change(id, func(a *account) {
		a.Rights = with(a.Rights, project)
		if !slices.Contains(a.Own, project) {
			a.Own = append(slices.Clone(a.Own), project)
		}
	})
}

func with(rights map[string]Right, project string) map[string]Right {
	all := map[string]Right{project: Manage}
	for name, right := range rights {
		if name != project {
			all[name] = right
		}
	}
	return all
}

func without(own []string, project string) []string {
	return slices.DeleteFunc(slices.Clone(own), func(name string) bool { return name == project })
}
