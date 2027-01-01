package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/functions"
	"vps-control/internal/project"
	"vps-control/internal/sites"
	"vps-control/internal/stats"
	"vps-control/internal/store"
)

// Functions are small programs that only run while somebody calls them. Each belongs to one person, and cannot be shared:
// whoever can change one can read its variables. They count for nothing else that the person may have.
type Functions interface {
	List(person string) []functions.View // all for ""
	Get(name string) (functions.View, error)
	Exists(name string) bool
	PersonOf(name string) string
	Count(person string) int
	Create(ctx context.Context, person, name string, c functions.Config, env map[string]*string) error
	Update(ctx context.Context, name string, c functions.Config) error
	SetEnv(ctx context.Context, name string, env map[string]*string) error
	Deploy(ctx context.Context, name string) error
	Back(name string, number int) error
	Delete(ctx context.Context, name string) error
	Fit(ctx context.Context, person string) error
	Log(name string, number int) (string, error)
	Output(ctx context.Context, name string) (string, error)
	Try(ctx context.Context, name, method, path, contentType, body string) (functions.Answer, error)
}

// FunctionLimits is what functions.Manager asks for. Somebody who is gone had others, which the manager of functions
// still knows. The functions that are left count for nobody. Without room for new ones, what somebody has already still needs a machine.
func FunctionLimits(people *accounts.Manager) func(person string) functions.Limits {
	return func(person string) functions.Limits {
		usual := accounts.UsualFunctions
		p := people.FunctionOwner(person)
		switch {
		case p.ID != person:
			return functions.Limits{Count: -1, IsGone: true, Limits: project.Limits{CPU: usual.CPU, MemoryGB: usual.MemoryGB, DiskGB: usual.DiskGB}}
		case p.IsOwner():
			return functions.Limits{Count: -1}
		}
		l := p.MayFunctions()
		return functions.Limits{Count: l.Count, Limits: project.Limits{CPU: cmp.Or(l.CPU, usual.CPU), MemoryGB: cmp.Or(l.MemoryGB, usual.MemoryGB), DiskGB: cmp.Or(l.DiskGB, usual.DiskGB)}}
	}
}

func functionMaker(p accounts.Person, _ *http.Request) bool { return p.IsMaker() }

// functionHolder is for everything about one function, also for looking at it.
func (s *server) functionHolder(p accounts.Person, r *http.Request) bool {
	return p.OwnsFunction(s.Functions.PersonOf(r.PathValue("name")))
}

// functionView is a function with its person and its automatic name.
type functionView struct {
	functions.View
	URL      string `json:"url"` // also before it is public. "" without a main domain
	IsPublic bool   `json:"isPublic"`
	// Progress is nil once the address works.
	Progress *domains.Progress `json:"progress,omitempty"`
}

type functionList struct {
	Functions []functionView           `json:"functions"`
	Limits    *accounts.FunctionLimits `json:"limits"` // nil for the owner
	Used      struct {
		Count int `json:"count"`
	} `json:"used"`
}

func (s *server) listFunctions(_ http.ResponseWriter, r *http.Request) (any, error) {
	p, key := visitor(r), agentOf(r)
	out := functionList{Functions: []functionView{}}
	if !p.IsOwner() {
		out.Limits = new(p.MayFunctions())
	}
	names := s.Domains.State()
	for _, one := range s.Functions.List("") {
		owner := s.Accounts.FunctionOwner(one.Owner)
		if owner.ID == p.ID {
			out.Used.Count++
		}
		if !p.OwnsFunction(one.Owner) || key != nil && !s.covers(*key, p, one.Name) {
			continue
		}
		out.Functions = append(out.Functions, s.viewFunction(one, owner, names))
	}
	return out, nil
}

func (s *server) viewFunction(one functions.View, owner accounts.Person, names domains.State) functionView {
	one.Owner = owner.Name
	one.Deployments = slices.Clone(one.Deployments)
	for i := range one.Deployments { // the page does not tell waiting from building
		if d := &one.Deployments[i]; d.State == functions.Waiting || d.State == functions.Building {
			d.State = functions.Deploying
		}
	}
	v := functionView{View: one}
	address, isPublic := s.Domains.AddressOf(domains.Domain{Function: one.Name})
	if v.IsPublic = isPublic; address != "" {
		v.URL = "https://" + address
	}
	if isPublic {
		v.Progress = progressOf(names, address)
	}
	return v
}

func (s *server) createFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name   string             `json:"name"`
		Config functions.Config   `json:"config"`
		Env    map[string]*string `json:"env"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.mayStill(r, functionMaker); err != nil {
		return nil, err
	}
	if err := checkName(in.Name, sites.ErrBadName); err != nil {
		return nil, err
	}
	if err := mayRead(r, nil, ofFunction(in.Config)); err != nil {
		return nil, err
	}
	note := ""
	err := s.logged(r, "Create function "+in.Name, func(ctx context.Context) error {
		found, releaseName, err := s.newName(r, in.Name)
		note = found
		isTaken := errors.Is(err, errNameTaken)
		if err != nil && !isTaken {
			return err
		}
		defer releaseName()
		release, err := s.reserveFunction(r, in.Name, isTaken)
		if err != nil {
			return err
		}
		defer release()
		if !s.Functions.Exists(in.Name) { // or the figures of one that is there would go before it is refused
			if err := errors.Join(s.Stats.Forget(stats.OfFunction, in.Name), s.AgentKeys.ForgetProject(in.Name)); err != nil {
				return err
			}
		}
		return s.Functions.Create(asVisitor(ctx, r), visitor(r).ID, in.Name, in.Config, in.Env)
	})
	if err == nil {
		s.requests.checkAgain()
	}
	if key := agentOf(r); err == nil && key != nil {
		err = s.AgentKeys.Include(key.ID, in.Name)
	}
	return created{true, note}, appError(r, err)
}

// reserveFunction keeps the name of a new function, if its person may have one more. isRefused is as for reserveName.
func (s *server) reserveFunction(r *http.Request, name string, isRefused bool) (release func(), err error) {
	s.changes.checking.Lock()
	defer s.changes.checking.Unlock()
	list, err := s.Projects.List(r.Context())
	if err != nil {
		return nil, err
	}
	p, ok := s.Accounts.Find(visitor(r).ID)
	if !ok || !p.IsMaker() {
		return nil, errNotAllowed
	}
	one := change{person: p.ID, isFunction: true}
	if !p.IsOwner() {
		// The limits come first, so that nobody without room can try out which names there are.
		if most, has := p.MayFunctions().Count, s.Functions.Count(p.ID)+s.changes.functionsOf(p.ID); has >= most {
			return nil, badRequest(fmt.Sprintf("You can have %d functions, and you have %d", most, has))
		}
		return s.reserveName(r.Context(), name, list, one, isRefused)
	}
	if isRefused {
		return nil, errNameTaken
	}
	if release, ok = s.changes.begin(name, one); !ok {
		return nil, errFunctionWorking
	}
	return release, nil
}

var errFunctionWorking = failure{http.StatusConflict, "The function is busy. Wait until it is done, then try again"}

// holdFunction is hold for a function.
func (s *server) holdFunction(r *http.Request) (release func(), err error) {
	release, err = s.hold(r, r.PathValue("name"), s.functionHolder)
	if err == errWorking {
		err = errFunctionWorking
	}
	return release, err
}

// changeFunction keeps the function for one change, and asks the rule again.
func (s *server) changeFunction(r *http.Request, label string, work func(ctx context.Context, name string) error) (any, error) {
	release, err := s.holdFunction(r)
	if err != nil {
		return nil, err
	}
	defer release()
	name := r.PathValue("name")
	return nil, appError(r, s.logged(r, label+" "+name, func(ctx context.Context) error { return work(ctx, name) }))
}

func (s *server) updateFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Config functions.Config `json:"config"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if agentOf(r) != nil {
		now, err := s.functionNow(r)
		if err != nil {
			return nil, err
		}
		if err := mayRead(r, ofFunction(now.Config), ofFunction(in.Config)); err != nil {
			return nil, err
		}
	}
	return s.changeFunction(r, "Change function", func(ctx context.Context, name string) error {
		return s.Functions.Update(asVisitor(ctx, r), name, in.Config)
	})
}

// functionNow asks the rule again, because the body of the request may have taken a while.
func (s *server) functionNow(r *http.Request) (functions.View, error) {
	if err := s.mayStill(r, s.functionHolder); err != nil {
		return functions.View{}, err
	}
	return s.Functions.Get(r.PathValue("name"))
}

// ofFunction is the repository that comes through the GitHub App, if there is one.
func ofFunction(c functions.Config) []string {
	if c.Via == "" {
		return nil
	}
	return []string{c.Repository}
}

func (s *server) deleteFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	if err := confirmed(r, name, "The function name you typed does not match"); err != nil {
		return nil, err
	}
	release, err := s.holdFunction(r)
	if err != nil {
		return nil, err
	}
	defer release() // when nothing of it is left that a new one of this name could get
	if err := s.logged(r, "Delete function "+name, func(ctx context.Context) error { return s.Functions.Delete(ctx, name) }); err != nil {
		return nil, appError(r, err)
	}
	if err := s.AgentKeys.ForgetProject(name); err != nil {
		s.event(r, store.Alert, "Keys for agents of function "+name+": "+err.Error(), false)
	}
	s.requests.checkAgain()
	if err := s.Stats.Forget(stats.OfFunction, name); err != nil {
		s.event(r, store.Alert, "The statistics of "+name+": "+err.Error(), false)
	}
	// The function is gone either way, so this is reported on its own.
	if err := s.Domains.RemoveAll(context.WithoutCancel(r.Context()), domains.Domain{Function: name}); err != nil {
		s.event(r, store.Alert, "Domains of "+name+": "+err.Error(), false)
	}
	return nil, nil
}

func (s *server) deployFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.changeFunction(r, "Deploy function", s.Functions.Deploy)
}

func (s *server) functionBack(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Number int `json:"number"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changeFunction(r, fmt.Sprintf("Go to deployment %d of function", in.Number), func(_ context.Context, name string) error {
		return s.Functions.Back(name, in.Number)
	})
}

// functionEnv has the names only. No value ever comes back.
func (s *server) functionEnv(_ http.ResponseWriter, r *http.Request) (any, error) {
	now, err := s.functionNow(r)
	return map[string][]string{"env": now.Env}, err
}

func (s *server) setFunctionEnv(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Env map[string]*string `json:"env"` // null keeps the stored value, and what is left out goes
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changeFunction(r, "Set variables of function", func(ctx context.Context, name string) error {
		if agentOf(r) != nil {
			now, err := s.Functions.Get(name)
			if err != nil {
				return err
			}
			in.Env = keepVariables(now.Env, in.Env)
		}
		return s.Functions.SetEnv(ctx, name, in.Env)
	})
}

// tryFunction calls it once, also while it is private. The manager notes that in the last runs.
func (s *server) tryFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Method      string `json:"method"`
		Path        string `json:"path"`
		ContentType string `json:"contentType"` // without one, it is told from the body
		Body        string `json:"body"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if _, err := s.functionNow(r); err != nil {
		return nil, err
	}
	if in.Body != "" && in.ContentType == "" {
		in.ContentType = "text/plain; charset=utf-8"
		if json.Valid([]byte(in.Body)) {
			in.ContentType = "application/json"
		}
	}
	// It ends with the request, and so when somebody loses the function.
	answer, err := s.Functions.Try(r.Context(), r.PathValue("name"), cmp.Or(in.Method, http.MethodGet), cmp.Or(in.Path, "/"), in.ContentType, in.Body)
	if err != nil {
		return nil, appError(r, err)
	}
	return answer, nil
}

func (s *server) functionLog(_ http.ResponseWriter, r *http.Request) (any, error) {
	number, _ := strconv.Atoi(r.FormValue("number")) // 0 does not exist
	text, err := s.Functions.Log(r.PathValue("name"), number)
	return logText{text}, appError(r, err)
}

func (s *server) functionOutput(_ http.ResponseWriter, r *http.Request) (any, error) {
	text, err := s.Functions.Output(r.Context(), r.PathValue("name"))
	return logText{text}, appError(r, err)
}

func (s *server) functionStats(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Stats.Report(stats.OfFunction, r.PathValue("name"), r.URL.Query().Get("range"))
}

func (s *server) publishFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	release, err := s.holdFunction(r)
	if err != nil {
		return nil, err
	}
	defer release()
	name := r.PathValue("name")
	if !s.Functions.Exists(name) {
		return nil, errNoFunction
	}
	var out published
	err = s.logged(r, "Publish function "+name, func(ctx context.Context) (err error) {
		out.Address, err = s.Domains.Publish(ctx, s.Domains.Base(), domains.Domain{Function: name})
		return err
	})
	return out, forVisitor(r, err)
}

func (s *server) unpublishFunction(_ http.ResponseWriter, r *http.Request) (any, error) {
	release, err := s.holdFunction(r)
	if err != nil {
		return nil, err
	}
	defer release()
	name := r.PathValue("name")
	return nil, forVisitor(r, s.logged(r, "Take the automatic address of function "+name+" off the internet", func(ctx context.Context) error {
		return s.Domains.Unpublish(ctx, domains.Domain{Function: name})
	}))
}

const errNoFunction = project.InputError("This function does not exist")

// setFunctionDomain is for the owner, as with a site.
func (s *server) setFunctionDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in takeOver
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	d := domains.Domain{Name: r.PathValue("domain"), Function: r.PathValue("name")}
	release, err := s.holdFunction(r)
	if err != nil {
		return nil, err
	}
	defer release()
	if !s.Functions.Exists(d.Function) {
		return nil, errNoFunction
	}
	return nil, s.logged(r, fmt.Sprintf("Connect %s to function %s", d.Name, d.Function), func(ctx context.Context) error {
		return s.Domains.Set(ctx, d, in.TakeOver)
	})
}

func (s *server) removeFunctionDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	d := domains.Domain{Name: r.PathValue("domain"), Function: r.PathValue("name")}
	return nil, s.logged(r, "Remove domain "+d.Name+" of function "+d.Function, func(ctx context.Context) error { return s.Domains.Remove(ctx, d) })
}

// setFunctionLimits saves nothing that the functions of now do not fit into, or their machine could not start again.
func (s *server) setFunctionLimits(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in accounts.FunctionLimits
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	if err := s.Accounts.SetFunctionLimits(p.ID, in); err != nil {
		return nil, err
	}
	if err := s.Functions.Fit(context.WithoutCancel(r.Context()), p.ID); err != nil {
		return nil, errors.Join(err, s.Accounts.SetFunctionLimits(p.ID, p.MayFunctions()))
	}
	s.requests.checkAgain()
	s.event(r, store.Auth, fmt.Sprintf("Set the limits of %s for functions: %d functions, %d CPU cores, %d GB of RAM, %d GB of disk", p.Name, in.Count, in.CPU, in.MemoryGB, in.DiskGB), true)
	return nil, nil
}
