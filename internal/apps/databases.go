package apps

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"vps-control/internal/buildlog"
	"vps-control/internal/project"
)

// Database is one that the VPS runs in a project. Only the project can reach it.
type Database struct {
	Kind      string        `json:"kind"`
	State     DatabaseState `json:"state"`
	Error     string        `json:"error"`
	CreatedAt int64         `json:"createdAt"`
}

type database struct {
	Database
	Password string `json:"password"`
}

type DatabaseState string

const (
	Making   DatabaseState = "making"
	Running  DatabaseState = "running"
	Broken   DatabaseState = "failed"
	Deleting DatabaseState = "deleting"
)

const databaseWithin = 10 * time.Minute // mostly the download

// engine is a kind of database. The password never is an argument of a program: everybody on the VPS can read those.
type engine struct {
	label, variable, address string
	service                  object // without its password
	password                 []string
}

var engines = map[string]engine{
	"postgres": {"PostgreSQL", "POSTGRES_URL", "postgres://app:%s@vps-postgres:5432/app", object{
		"image": "postgres:18", "environment": object{"POSTGRES_USER": "app", "POSTGRES_DB": "app"},
		"volumes":     []object{{"type": "volume", "source": "data", "target": "/var/lib/postgresql"}},
		"healthcheck": healthy("pg_isready -q -h 127.0.0.1 -U app -d app"),
	}, []string{"POSTGRES_PASSWORD"}},
	"mysql": {"MySQL", "MYSQL_URL", "mysql://app:%s@vps-mysql:3306/app", object{
		"image": "mysql:8.4", "environment": object{"MYSQL_USER": "app", "MYSQL_DATABASE": "app"},
		"volumes": []object{{"type": "volume", "source": "data", "target": "/var/lib/mysql"}},
		// Over the network, because during its setup it only answers at a socket.
		"healthcheck": healthy(`MYSQL_PWD="$$MYSQL_PASSWORD" mysqladmin ping --silent -h 127.0.0.1 -u app`),
	}, []string{"MYSQL_PASSWORD", "MYSQL_ROOT_PASSWORD"}},
	"redis": {"Redis", "REDIS_URL", "redis://:%s@vps-redis:6379", object{
		"image": "redis:8", "environment": object{},
		"command":     []string{"sh", "-c", "exec docker-entrypoint.sh redis-server - <<END\nrequirepass $$REDIS_PASSWORD\nappendonly yes\nEND\n"},
		"volumes":     []object{{"type": "volume", "source": "data", "target": "/data"}},
		"healthcheck": healthy(`REDISCLI_AUTH="$$REDIS_PASSWORD" redis-cli ping | grep -q PONG`),
	}, []string{"REDIS_PASSWORD"}},
}

func healthy(command string) object {
	return object{"test": []string{"CMD-SHELL", command}, "interval": "3s", "timeout": "5s", "retries": 100}
}

func (e engine) model(kind, password string) object {
	service := maps.Clone(e.service)
	env := maps.Clone(service["environment"].(object))
	for _, name := range e.password {
		env[name] = password
	}
	service["environment"], service["restart"], service["logging"] = env, "unless-stopped", logging()
	service["networks"] = object{network: object{"aliases": []string{"vps-" + kind}}}
	return object{
		"services": object{"database": service}, "networks": networks(),
		"volumes": object{"data": object{"name": "vps-db-" + kind}},
	}
}

// variables are those of the owner of the app, and the addresses of the databases that run. The first ones win.
func (a app) variables() map[string]string {
	all := map[string]string{}
	for _, kind := range []string{"redis", "mysql", "postgres"} { // the last one is DATABASE_URL
		i := slices.IndexFunc(a.Databases, func(d database) bool { return d.Kind == kind && d.State == Running })
		if i < 0 {
			continue
		}
		e := engines[kind]
		address := fmt.Sprintf(e.address, a.Databases[i].Password)
		all[e.variable] = address
		if kind != "redis" {
			all["DATABASE_URL"] = address
		}
	}
	maps.Copy(all, a.Env)
	return all
}

// secrets are the values that no log may show.
func (a app) secrets() map[string]string {
	all := a.variables()
	for _, d := range a.Databases {
		all["password of "+d.Kind] = d.Password
	}
	return all
}

// AddDatabase starts to make one. It also tries one again that failed.
func (m *Manager) AddDatabase(ctx context.Context, name, kind string) error {
	if _, ok := engines[kind]; !ok {
		return project.InputError("There is no such kind of database")
	}
	if err := m.mustRun(ctx, name); err != nil {
		return err
	}
	return m.changeOrAdd(name, func(a *app) error {
		if i := a.database(kind); i < 0 {
			a.Databases = append(a.Databases, database{Database{Kind: kind, State: Making, CreatedAt: time.Now().UnixMilli()}, rand.Text()})
		} else if a.Databases[i].State != Broken {
			return project.InputError("The instance has this database already")
		} else {
			a.Databases[i].State, a.Databases[i].Error = Making, ""
		}
		return nil
	})
}

// DropDatabase starts to delete one, with all its data.
func (m *Manager) DropDatabase(ctx context.Context, name, kind string) error {
	if err := m.mustRun(ctx, name); err != nil {
		return err
	}
	return m.change(name, func(a *app) error {
		i := a.database(kind)
		if i < 0 {
			return project.InputError("The instance has no such database")
		}
		a.Databases[i].State, a.Databases[i].Error = Deleting, ""
		return nil
	})
}

func (a *app) database(kind string) int {
	return slices.IndexFunc(a.Databases, func(d database) bool { return d.Kind == kind })
}

// lastWords keeps the end of what a step says. A database has no log of its own, so its page shows this when it fails.
type lastWords struct{ lines []string }

func (l *lastWords) Write(p []byte) (int, error) {
	for line := range strings.Lines(string(p)) {
		if line = strings.TrimSpace(line); line != "" {
			l.lines = append(l.lines, line[:min(len(line), 300)])
		}
	}
	l.lines = l.lines[max(0, len(l.lines)-12):]
	return len(p), nil
}

func (l *lastWords) after(err error) string {
	text := strings.TrimSuffix(err.Error(), " See the log")
	if len(l.lines) == 0 {
		return text
	}
	return strings.TrimSuffix(text, ".") + ". The last output:\n" + strings.ToValidUTF8(strings.Join(l.lines, "\n"), "")
}

// workOn makes or deletes a database. The app then starts again, because its variables are others.
func (m *Manager) workOn(ctx context.Context, a app, d database) {
	var said lastWords
	log := buildlog.New(&said, a.secrets())
	s := steps{m.machine, a.Project, log, ""}
	var err error
	if d.State == Making {
		if err = s.setUp(ctx); err == nil {
			said.lines = nil // that worked, so it is no reason
			_, err = s.send(ctx, databaseWithin+time.Minute, engines[d.Kind].model(d.Kind, d.Password), "database", d.Kind, fmt.Sprint(int(databaseWithin.Seconds())))
		}
	} else {
		_, err = s.run(ctx, stopWithin, nil, "drop", d.Kind)
	}
	if ctx.Err() != nil {
		return
	}
	_ = log.Close()
	label := engines[d.Kind].label
	saved := m.change(a.Project, func(a *app) error {
		i := a.database(d.Kind)
		switch {
		case i < 0:
			return nil
		case err != nil:
			a.Databases[i].State, a.Databases[i].Error = Broken, said.after(err)
			return nil
		case d.State == Making:
			a.Databases[i].State = Running
		default:
			a.Databases = slices.Delete(a.Databases, i, i+1)
		}
		a.again()
		return nil
	})
	switch {
	case saved != nil:
		m.pause(ctx, a.Project, saved)
	case err != nil:
		m.notice(fmt.Sprintf("Instance %s: %s failed: %v", a.Project, label, err), false)
	case d.State == Making:
		m.notice(fmt.Sprintf("Instance %s: %s runs", a.Project, label), true)
	default:
		m.notice(fmt.Sprintf("Instance %s: %s and its data are deleted", a.Project, label), true)
	}
}
