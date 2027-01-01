package stats

import (
	"errors"

	"vps-control/internal/project"
	"vps-control/internal/traffic"
)

// OfFunction is the kind of a function. The proxy does not know that kind: it takes the door of a function for one of a
// project. The two never have the same name, so what it says is put right here.
const OfFunction = "function"

// Function is one of them. All functions of a person are in one machine.
type Function struct {
	Name, Person string
	IsReady      bool // has a version that answers
	IsPublished  bool
}

func functionName(name string) string { return "f:" + name }

// takeFunctions does not look whether they answer: that would start each of them every minute.
func (c *Collector) takeFunctions(readings []project.Reading, minute int64) error {
	list := []Function{}
	if c.Functions != nil {
		list = c.Functions()
	}
	full := map[string]float64{} // by person
	c.mu.Lock()
	defer c.mu.Unlock()
	kills := map[string]uint64{}
	for _, r := range readings {
		if r.Disk != nil {
			full[r.Name] = percent(float64(*r.Disk), float64(int64(r.Limits.DiskGB)<<30))
		}
		// One that takes more than it may is ended, and says so in its own output. Here it only counts as no matter of the VPS.
		kills[r.Name] = r.Kills
		if before, isKnown := c.functionKills[r.Name]; isKnown {
			c.kills.projects += r.Kills - min(before, r.Kills)
		}
	}
	if readings != nil {
		c.functionKills = kills
	}
	var errs []error
	found := map[Key]bool{}
	for _, f := range list {
		key := Key{OfFunction, f.Name}
		found[key] = true
		i := c.instances[key]
		if i == nil {
			i = &instance{Summary: Summary{Key: key, State: "running"}, missed: map[int]int{}}
			c.instances[key] = i
		}
		i.hasLive, i.IsPublished = f.IsReady, f.IsReady && f.IsPublished
		if readings != nil {
			i.fullDisk = full[f.Person]
		}
		errs = append(errs, c.db.addUsage(key.name(), usage{at: minute})) // from then on its visitors are counted
	}
	for key := range c.instances {
		if key.Kind == OfFunction && !found[key] {
			delete(c.instances, key)
		}
	}
	return errors.Join(errs...)
}

// counted says what a count of the proxies is about. It needs the lock.
func (c *Collector) counted(t traffic.Target) Key {
	key := Key{t.Kind, t.Name}
	if t.Kind == traffic.OfProject && t.Port == project.FunctionPort && c.instances[key] == nil {
		if function := (Key{OfFunction, t.Name}); c.instances[function] != nil {
			return function
		}
	}
	return key
}
