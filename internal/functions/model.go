package functions

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"vps-control/internal/deploykey"
	"vps-control/internal/github"
	"vps-control/internal/project"
	"vps-control/internal/schedule"
	"vps-control/internal/sites"
	"vps-control/internal/siteserver"
)

const (
	keptVersions = 5  // with their code, so that one can go back
	keptHistory  = 20 // with their logs
	keptRuns     = 20
	maxSchedules = 10
	maxCode      = 256 << 10 // that is written in the dashboard
	maxVariables = 100 << 10 // all together. Linux does not start a program with too many
)

type Runtime string

const (
	Node   Runtime = "node"
	Python Runtime = "python"
)

// Config is what the person decides whose function it is. Its code is either in Code or in a repository at GitHub.
type Config struct {
	Runtime     Runtime    `json:"runtime"`
	Code        string     `json:"code"`
	Repository  string     `json:"repository"` // OWNER/NAME
	Branch      string     `json:"branch"`
	Folder      string     `json:"folder"` // "." for the whole repository
	Private     bool       `json:"private"`
	Via         string     `json:"via"`      // github.Via, or "" for a deploy key or a public repository
	Entry       string     `json:"entry"`    // the file that has the function
	MemoryMB    int        `json:"memoryMB"` // for all calls at a time
	Timeout     int        `json:"timeout"`  // of one call, in seconds
	Concurrency int        `json:"concurrency"`
	Schedules   []Schedule `json:"schedules"`
}

type Schedule struct {
	Cron string `json:"cron"`
	Zone string `json:"zone"`
	Path string `json:"path"`
}

type State string

const (
	None      State = "none"
	Deploying State = "deploying" // only in View
	Waiting   State = "waiting"
	Building  State = "building"
	Ready     State = "ready"
	Failed    State = "failed"
)

// Deployment is one try to bring code to visitors. Each has the code in a folder of its own.
type Deployment struct {
	Number    int     `json:"number"`
	From      int     `json:"from"` // the one whose code it has, with the settings of now. 0 for new code
	State     State   `json:"state"`
	At        int64   `json:"at"` // when somebody asked for it
	StartedAt int64   `json:"startedAt"`
	MS        int64   `json:"ms"` // how long it took from then on
	Error     string  `json:"error"`
	Commit    string  `json:"commit"`
	Message   string  `json:"message"`
	Runtime   Runtime `json:"runtime"`
	Entry     string  `json:"entry"`
	Kept      bool    `json:"isKept"` // its code is still there
	Restarted bool    `json:"restarted"`
}

func (d Deployment) goesOn() bool { return d.State == Waiting || d.State == Building }

// Run is one call that the VPS has made.
type Run struct {
	At     int64  `json:"at"`
	By     string `json:"by"` // "schedule" or "try"
	Path   string `json:"path"`
	Status int    `json:"status"` // 0 when there was no answer
	MS     int64  `json:"ms"`
	Error  string `json:"error"`
}

type function struct {
	Config
	Name        string            `json:"name"`
	Person      string            `json:"person"`
	Env         map[string]string `json:"env"`
	Key         string            `json:"key"`    // the public half
	Seen        string            `json:"seen"`   // the newest commit that got a deployment, "" to deploy again
	IsOpen      bool              `json:"isOpen"` // domains lead to it
	Live        int               `json:"live"`
	Last        int               `json:"last"`
	Deployments []Deployment      `json:"deployments"` // the newest first
	// Room is what the machine of the person may take. It is here for the time after they were removed, also in a backup.
	Room project.Limits `json:"room"`
	// Grant is for a repository that comes through the GitHub App. It is never taken from a request.
	Grant *github.Grant `json:"grant,omitempty"`
}

// View is a function without its secrets.
type View struct {
	Name        string       `json:"name"`
	Owner       string       `json:"owner,omitempty"` // the ID of the person
	Config      Config       `json:"config"`
	State       State        `json:"state"`
	Live        int          `json:"live"`
	Deployments []Deployment `json:"deployments"`
	LastRuns    []Run        `json:"lastRuns"` // the newest first
	Env         []string     `json:"env"`      // only the names
	Key         string       `json:"key"`
	Error       string       `json:"error"` // why the VPS cannot look for new commits
}

const (
	errMissing     = project.InputError("This function does not exist")
	errTaken       = project.InputError("A function with this name already exists")
	errOldVersion  = project.InputError("This version is not stored any more")
	errNotLive     = project.InputError("This function has no version that runs. Deploy it first")
	errNoVariables = project.InputError("There are no variables in this request")
	errBusy        = project.InputError("This function is being asked by others already. Try again in a moment")
	errRestarted   = "The VPS or its dashboard restarted during this deployment. Deploy again"
	errDeleted     = "The function was deleted"
)

func (f function) clone() function {
	f.Env, f.Deployments, f.Schedules = maps.Clone(f.Env), slices.Clone(f.Deployments), slices.Clone(f.Schedules)
	return f
}

func (f *function) deployment(number int) *Deployment {
	if i := slices.IndexFunc(f.Deployments, func(d Deployment) bool { return d.Number == number }); i >= 0 {
		return &f.Deployments[i]
	}
	return nil
}

func (f function) newest() Deployment {
	if len(f.Deployments) == 0 {
		return Deployment{}
	}
	return f.Deployments[0]
}

// add asks for a deployment. One that still waits is replaced, because nobody needs both.
func (f *function) add(d Deployment) {
	if f.newest().State == Waiting {
		d.Number = f.newest().Number
		f.Deployments = f.Deployments[1:]
	} else {
		f.Last++
		d.Number = f.Last
	}
	d.State, d.At = Waiting, time.Now().UnixMilli()
	f.Deployments = slices.Insert(f.Deployments, 0, d)
}

// goTo asks for the code of an earlier deployment once more.
func (f *function) goTo(number int) error {
	old := f.deployment(number)
	if old == nil || !old.Kept {
		return errOldVersion
	}
	f.add(Deployment{From: old.Number, Commit: old.Commit, Message: old.Message, Runtime: old.Runtime, Entry: old.Entry})
	return nil
}

// fresh asks for the newest code. For a repository, looking for it does the rest.
func (f *function) fresh() {
	if f.Seen = ""; f.Repository == "" {
		f.add(Deployment{})
	}
}

// renew brings changed settings to visitors, without a new build if there is a version that works.
func (f *function) renew() {
	if f.newest().State == Ready && f.goTo(f.Live) == nil {
		return
	}
	if f.newest().State != Waiting && f.Last > 0 { // one that waits takes the settings of then
		f.fresh()
	}
}

func (f *function) prune() (gone []int) {
	kept := 0
	for i := range f.Deployments {
		if d := &f.Deployments[i]; d.Kept {
			kept++
			d.Kept = kept <= keptVersions || d.Number == f.Live
		}
	}
	for i := len(f.Deployments) - 1; i >= keptHistory; i-- {
		if d := f.Deployments[i]; !d.Kept {
			gone = append(gone, d.Number)
			f.Deployments = slices.Delete(f.Deployments, i, i+1)
		}
	}
	return gone
}

func (f function) state() State {
	switch d := f.newest(); {
	case d.goesOn():
		return Deploying
	case d.State == "":
		return None
	default:
		return d.State
	}
}

// complete fills in what the person has left out.
func (c Config) complete() Config {
	entry := "index.mjs"
	if c.Runtime == Python {
		entry = "main.py"
	}
	c.Entry = cmp.Or(c.Entry, entry)
	c.MemoryMB, c.Timeout, c.Concurrency = cmp.Or(c.MemoryMB, 128), cmp.Or(c.Timeout, 30), cmp.Or(c.Concurrency, 10)
	c.Schedules = append([]Schedule{}, c.Schedules...)
	for i := range c.Schedules {
		c.Schedules[i].Path = cmp.Or(c.Schedules[i].Path, "/")
	}
	if c.Repository == "" {
		c.Branch, c.Folder, c.Private, c.Via = "", "", false, ""
		return c
	}
	c.Folder = cmp.Or(c.Folder, ".")
	c.Private = c.Private && c.Via == ""
	return c
}

// Narrow, because it becomes a word in a unit of systemd.
var validEntry = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]{0,199}$`)

var endings = map[Runtime][]string{Node: {".mjs", ".js", ".cjs", ".ts", ".mts"}, Python: {".py"}}

var validPath = regexp.MustCompile(`^/[!-~]{0,999}$`)

func (c Config) check() error {
	switch {
	case endings[c.Runtime] == nil:
		return project.InputError("Choose Node.js or Python")
	case !validEntry.MatchString(c.Entry) || path.Clean(c.Entry) != c.Entry || !filepath.IsLocal(c.Entry):
		return project.InputError("The file must be one inside the code, such as index.mjs. Its name has letters, digits, and the signs . _ - /")
	case !slices.Contains(endings[c.Runtime], path.Ext(c.Entry)):
		return project.InputError("The name of the file must end with " + strings.Join(endings[c.Runtime], ", "))
	case c.MemoryMB < 64 || c.MemoryMB > 1024:
		return project.InputError("A function can have 64 to 1024 MB of memory")
	case c.Timeout < 1 || c.Timeout > 300:
		return project.InputError("A call can take 1 to 300 seconds")
	case c.Concurrency < 1 || c.Concurrency > 100:
		return project.InputError("A function can answer 1 to 100 calls at a time")
	case len(c.Schedules) > maxSchedules:
		return project.InputError(fmt.Sprintf("A function can have at most %d schedules", maxSchedules))
	}
	for _, s := range c.Schedules {
		if err := (schedule.Entry{Cron: s.Cron, Zone: s.Zone}).Check(); err != nil {
			return project.InputError(err.Error())
		}
		if !validPath.MatchString(s.Path) {
			return errBadPath
		}
	}
	if c.Repository == "" {
		return c.checkCode()
	}
	switch {
	case c.Code != "":
		return project.InputError("The code comes either from a repository or from here, not from both")
	case deploykey.Check(c.Repository) != nil:
		return project.InputError(deploykey.ErrBadRepository.Error())
	case deploykey.CheckBranch(c.Branch) != nil:
		return project.InputError(deploykey.ErrBadBranch.Error())
	case c.Via != "" && c.Via != github.Via:
		return project.InputError("Choose how the VPS reads the repository")
	case len(c.Folder) > 200 || deploykey.Printable(c.Folder) != c.Folder || strings.ContainsAny(c.Folder, `\:`) || path.Clean(c.Folder) != c.Folder || !filepath.IsLocal(c.Folder):
		return project.InputError(`The folder must be one inside the repository, such as api. Use "." for the whole repository`)
	}
	return nil
}

const errBadPath = project.InputError("A path starts with / and has no spaces, such as /daily?full=1")

func (c Config) checkCode() error {
	switch {
	case strings.TrimSpace(c.Code) == "":
		return project.InputError("The function needs code")
	case len(c.Code) > maxCode:
		return project.InputError(fmt.Sprintf("The code can have at most %d KB. Use a repository for more", maxCode>>10))
	case !utf8.ValidString(c.Code) || strings.Contains(c.Code, "\x00"):
		return project.InputError("The code is not text")
	}
	return nil
}

// isSameCode says whether two settings lead to the same files.
func (c Config) isSameCode(other Config) bool {
	return c.Runtime == other.Runtime && c.Code == other.Code && c.Entry == other.Entry && c.isSameSource(other) && c.Folder == other.Folder && c.Branch == other.Branch
}

func (c Config) isSameSource(other Config) bool {
	return c.Repository == other.Repository && c.Private == other.Private && c.Via == other.Via
}

func (c Config) isSameLimits(other Config) bool {
	return c.MemoryMB == other.MemoryMB && c.Timeout == other.Timeout && c.Concurrency == other.Concurrency
}

func checkName(name string) error {
	if !siteserver.ValidName.MatchString(name) {
		return project.InputError("The name of a function has lowercase letters, digits and hyphens, starts with a letter, and has at most 30 characters")
	}
	return nil
}

// merge returns the variables that are wanted. A nil value keeps the one that is stored.
func merge(stored map[string]string, wanted map[string]*string) (map[string]string, error) {
	merged, err := sites.Merge(stored, wanted)
	if err != nil {
		return nil, err
	}
	size := 0
	for name, value := range merged {
		size += len(name) + len(value)
		switch {
		case strings.HasPrefix(name, "KERNESS_") || strings.HasPrefix(name, "LISTEN_"):
			return nil, project.InputError("Variables that begin with KERNESS_ or LISTEN_ belong to the VPS")
		case !utf8.ValidString(value):
			return nil, project.InputError("The value of " + name + " is not text")
		}
	}
	if size > maxVariables {
		return nil, project.InputError(fmt.Sprintf("All variables together can have at most %d KB", maxVariables>>10))
	}
	return merged, nil
}

var quoted = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`)

// envFile is what systemd reads as EnvironmentFile.
func envFile(env map[string]string) string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(env)) {
		fmt.Fprintf(&b, "%s=\"%s\"\n", name, quoted.Replace(env[name]))
	}
	return b.String()
}
