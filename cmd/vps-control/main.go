// Command vps-control is a dashboard for the Linux machine it runs on, reachable only through its own WireGuard tunnel.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/allowed"
	"vps-control/internal/apps"
	"vps-control/internal/backups"
	"vps-control/internal/browsers"
	"vps-control/internal/cloudflare"
	"vps-control/internal/config"
	"vps-control/internal/domains"
	"vps-control/internal/dyndns"
	"vps-control/internal/functions"
	"vps-control/internal/github"
	"vps-control/internal/host"
	"vps-control/internal/monitor"
	"vps-control/internal/owndomains"
	"vps-control/internal/pool"
	"vps-control/internal/project"
	"vps-control/internal/secondstep"
	"vps-control/internal/server"
	"vps-control/internal/sites"
	"vps-control/internal/siteserver"
	"vps-control/internal/stats"
	"vps-control/internal/storage"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
	"vps-control/internal/update"
	"vps-control/web"
)

func main() {
	log.SetFlags(0) // journald adds timestamps
	dir := flag.String("data", "/var/lib/vps-control", "folder with the data")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [options] setup|serve\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch flag.Arg(0) {
	case "setup":
		stop() // so that Ctrl+C ends it at any question
		err = setup(*dir)
	case "serve":
		err = serve(ctx, *dir)
	case "copy": // only for vps-control-copy.service
		err = backups.Work(ctx)
	case "reclaim": // only for vps-control-reclaim.service
		err = takeBack(ctx, os.Getenv("RUNTIME_DIRECTORY"))
	case "images": // only for vps-control-images.service
		err = serveImages(ctx, os.Getenv("CACHE_DIRECTORY"))
	// Units of systemd use these, see internal/update.
	case "update":
		stop() // systemd ends it at once, and has it undone by the next one
		err = update.Apply(context.Background(), flag.Arg(1))
	case "recover-update":
		err = update.Recover(context.Background())
	case "fetch-release":
		if err := update.Fetch(ctx, flag.Arg(1), os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatalf("Error: %v", err)
	}
}

// firstKey is the key file that setup makes when the owner has no device yet. A VPS from vps-setup has some already.
const firstKey = "first-device.conf"

func setup(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	current, _ := config.Load(dir) // empty on first use
	state, err := tunnel.LoadState(dir)
	if err != nil {
		return err
	}
	screen := terminal.Open("VPS Control")
	defer screen.Close()
	screen.Say("Password of the dashboard", "")
	keep := ""
	if current.PasswordHash != "" {
		keep = "Press Enter to keep the one you have."
	}
	password, err := screen.NewPassword(config.MinPasswordLength, config.MaxPasswordLength, keep)
	if err != nil {
		return err
	}
	if err := askEndpoint(screen, state); err != nil {
		return err
	}
	if !state.HasDeviceOf(accounts.Owner) {
		file, err := state.AddDevice(tunnel.OwnersFirst)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, firstKey), []byte(file), 0o600); err != nil {
			return err
		}
	}
	if err := state.Save(); err != nil {
		return err
	}
	if password != "" {
		if err := forgetWaysIn(dir); err != nil {
			return err
		}
		current.PasswordHash = config.HashPassword(password)
	}
	return config.Save(dir, current)
}

func askEndpoint(screen *terminal.Screen, state *tunnel.State) error {
	hint := "An IP address or a domain, where your devices reach the VPS. Put commas between several."
	if state.Endpoint != "" {
		hint += " Press Enter to keep " + state.Endpoint + "."
	}
	screen.Say("Address of the VPS", hint)
	for {
		answer, err := screen.Ask("Address")
		if answer == "" && err != nil {
			return fmt.Errorf("There is no address: %w", err)
		}
		if answer == "" && state.Endpoint != "" {
			return nil
		}
		err = state.SetEndpoint(answer)
		if err == nil {
			return nil
		}
		screen.Warn(err.Error())
	}
}

func serve(ctx context.Context, dir string) error {
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	st, err := openStore(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	ui, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return err
	}
	name, err := os.Hostname()
	if err != nil {
		return err
	}
	state, err := tunnel.LoadState(dir)
	if err != nil {
		return err
	}
	tun, err := tunnel.Listen(state, tunnel.Port)
	if err != nil {
		return err
	}
	defer tun.Close()
	listener, err1 := tun.HTTP()
	poolListener, err2 := tun.Pool()
	apiListener, err3 := tun.PoolAPI()
	previewListener, err4 := tun.Sites()
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return err
	}

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var mon *monitor.Monitor
	notice := func(message string, ok bool) {
		kind := store.Action
		if !ok { // nobody is waiting for the answer any more, so it has to draw attention itself
			kind = store.Alert
		}
		mon.Event(kind, message, ok)
	}
	windows, err := host.NewHub(st, notice)
	if err != nil {
		return err
	}
	tun.UseHome(windows.Addresses)
	var updates *update.Updater
	cloud := cloudflare.Open(dir, cloudflare.Real, func() bool { return updates.IsRunning() }, notice)
	defer cloud.Close()
	hub := github.Open(dir, github.Real, func() bool { return updates.IsRunning() }, notice)
	defer hub.Close()
	names, err := dyndns.New(st, cloud, tun, notice)
	if err != nil {
		return err
	}
	machine := system.New(windows.MemoryCeiling)
	projects := project.New(project.Socket, machine.MemoryTotal)
	projects.MemoryNow = machine.MemoryNow
	webs, err := domains.New(st, cloud, projects, domains.Cloudflared{Path: filepath.Join(dir, domains.TokenFile), Program: domains.Program, Act: machine.ServiceAction, HasDoors: domains.RunsWithDoors}, notice)
	if err != nil {
		return err
	}
	webs.CountRequests()
	projects.Count = webs.Way
	updates, err = update.New(st, machine.Begin, notice)
	if err != nil {
		return err
	}
	files, err := storage.New(st, projects, storage.Garage{
		Token: filepath.Join(dir, storage.TokenFile), Program: storage.Program, Admin: storage.AdminSocket, Act: machine.ServiceAction,
	}, notice)
	if err != nil {
		return err
	}
	settings := config.Keep(dir, cfg)
	people, err := accounts.New(st, cfg.PasswordHash, settings.SetPasswordHash)
	if err != nil {
		return err
	}
	// What happens there is up to the developers, so it writes no alerts either.
	own, err := owndomains.New(owndomains.Parts{
		Store: st, Projects: projects, People: people, Dir: dir, Cloud: cloudflare.Real, IsPaused: func() bool { return updates.IsRunning() }, Way: webs.Way,
		Notice: func(message string, ok bool) { mon.Event(store.Action, message, ok) }, IsOwners: server.NamesOfOwner(cloud, webs, names),
	})
	if err != nil {
		return err
	}
	steps, err1 := secondstep.New(st)
	addresses, err2 := allowed.New(st)
	agents, err3 := agentkeys.New(st, people.Stamp)
	known, err4 := browsers.New(st)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return err
	}
	// As with apps below, what a developer pushes writes no alerts.
	static, err := sites.New(st, projects, filepath.Join(dir, "sites"), siteserver.Public, func(site, message string, ok bool) {
		if people.SiteOwner(site).IsOwner() {
			notice(message, ok)
		} else {
			mon.Event(store.Action, message, ok)
		}
	})
	if err != nil {
		return err
	}
	// The same for functions.
	var calls *functions.Manager
	calls, err = functions.New(st, projects, filepath.Join(dir, "functions"), server.FunctionLimits(people), func(name, message string, ok bool) {
		if people.FunctionOwner(calls.PersonOf(name)).IsOwner() {
			notice(message, ok)
		} else {
			mon.Event(store.Action, message, ok)
		}
	})
	if err != nil {
		return err
	}
	calls.GitHub = hub
	webs.Functions = calls
	webs.Names = server.Names(projects, static, calls)
	static.GitHub = hub
	// Those who may push to a project write no alerts: these are for the owner, and reach a phone.
	running, err := apps.New(st, projects, projects, filepath.Join(dir, "apps"), func(message string, ok bool) { mon.Event(store.Action, message, ok) })
	if err != nil {
		return err
	}
	running.GitHub = hub
	running.OwnerOf = func(project string) string { return people.ProjectOwner(project).ID }
	mon = monitor.New(name, st, machine, windows)
	// In the cache, because it is large and nobody needs it to go on. An update copies all other data, and a backup saves it.
	statistics, err := stats.New(filepath.Join(cacheFolder(dir), stats.File), stats.Parts{
		Projects: projects, Machine: func() *system.Metrics {
			now, err := mon.Snapshot()
			if err != nil {
				return nil
			}
			return now.Guest
		},
		Sites: func() (list []stats.Site) {
			for _, site := range static.List() {
				list = append(list, stats.Site{Name: site.Name, Live: site.Live})
			}
			return list
		},
		Functions: func() (list []stats.Function) {
			public := webs.State().Domains
			for _, one := range calls.List("") {
				list = append(list, stats.Function{Name: one.Name, Person: one.Owner, IsReady: one.Live > 0, IsPublished: slices.ContainsFunc(public, func(d domains.Domain) bool { return d.Function == one.Name })})
			}
			return list
		},
		Alert: mon.Report,
		DiskPercent: func() int {
			s, err := st.Settings()
			if err != nil {
				log.Printf("Could not read the settings: %v", err)
				return 100
			}
			return s.DiskPercent
		},
	})
	if err != nil {
		return err
	}
	defer statistics.Close()
	agentPool := pool.New(dir, machine)
	poolFiles := poolFolder(dir, agentPool)
	poolAccess, err := server.NewPoolAccess(server.PoolAccessParts{
		Store: st, Projects: projects, Pool: agentPool, Accounts: people, Notice: notice,
		HasData: func() bool { return agentPool.IsOn() || poolFiles.InUse() },
	})
	if err != nil {
		return err
	}
	programs, err := newHostPrograms(windows, updates, st, notice)
	if err != nil {
		return err
	}
	saver, err := backups.New(backups.Parts{
		Store: st, Projects: projects, Dir: dir, Alert: mon.Report, Event: notice, Reconnect: webs.Reconnect,
		Cache: cacheFolder(dir), IsPaused: updates.IsRunning,
		Folders: []backups.Folder{
			{Name: "storage", Label: "Storage", Path: storage.Dir, InUse: files.InUse, Prepare: files.Prepare, Restore: files.Restore},
			withoutOldKeys(poolFiles, poolAccess),
		},
		IsFunction: calls.Exists,
		Export: func(dir string) error {
			return errors.Join(static.Save(filepath.Join(dir, "sites")), running.Export(filepath.Join(dir, "apps")), calls.Export(filepath.Join(dir, "functions")))
		},
		Import: func(saved string) error {
			old, err := store.Open(filepath.Join(saved, "dashboard.db"))
			if err != nil {
				return err
			}
			defer old.Close()
			// Before the people, because only those who are not here yet get theirs back.
			isHere := func(person string) bool { _, ok := people.Find(person); return ok }
			if err := steps.Restore(old, isHere); err != nil {
				return err
			}
			list, err := projects.List(ctx)
			if err != nil {
				return err
			}
			isTaken := func(name string) bool { return list.Has(name) || static.Exists(name) }
			// The names of now are only in memory after the import, so they are saved before all that takes longer. Functions come
			// before them, because a door can only be opened for a function that is here, and after the people, who have its limits.
			if err := errors.Join(st.Import(filepath.Join(saved, "dashboard.db")), names.Reload(), people.Restore(old), calls.Restore(old, filepath.Join(saved, "functions"), isTaken), webs.Reload(),
				poolAccess.Import(ctx, old), static.Restore(old, filepath.Join(saved, "sites"), calls.Exists), running.Restore(old, filepath.Join(saved, "apps"), list.Has), own.Restore(old)); err != nil {
				return err
			}
			missingCloudflare(cloud.State(), names.State(), webs.State(), notice)
			return missingDevices(saved, tun, people, notice)
		},
	})
	if err != nil {
		return err
	}
	handlers := server.New(ctx, server.Parts{
		Network: tun, Machine: machine, Projects: projects, Windows: programs, Cloudflare: cloud, GitHub: hub, DynDNS: names, Domains: webs, OwnDomains: own, StaticSites: static, Apps: running, Functions: calls, Storage: files, Backups: saver, Updates: updates,
		Pool: agentPool, PoolAccess: poolAccess, Store: st, Monitor: mon, Stats: statistics, Accounts: people, HostKey: settings, UI: ui,
		SecondSteps: steps, AgentKeys: agents, Allowed: addresses, Browsers: known, PublicAddresses: dyndns.PublicAddresses,
	})
	monitoring := make(chan struct{})
	go func() {
		defer close(monitoring)
		var both sync.WaitGroup
		both.Go(func() { mon.Run(ctx) })
		both.Go(func() { statistics.Run(ctx) })
		both.Wait()
	}()
	saving := make(chan struct{})
	go func() {
		defer close(saving)
		updates.WaitForEnd(ctx)
		saver.Run(ctx)
	}()
	go updates.Run(ctx)
	go func() {
		// What these change is outside of the data, so it would not go back if this version has to.
		updates.WaitForEnd(ctx)
		go cloud.Run(ctx)
		go names.Run(ctx)
		go webs.Run(ctx)
		go static.Run(ctx)
		go running.Run(ctx)
		go calls.Run(ctx)
		go own.Run(ctx)
		go files.Run(ctx)
		go programs.Run(ctx)
		go poolAccess.Run(ctx)
		go keepReady(ctx, projects)
		protect(ctx, time.Minute, projects.CloseGuestAPI, notice)
	}()
	if dir := os.Getenv("RUNTIME_DIRECTORY"); dir != "" { // only as a service
		go func() {
			err := update.ServeHealth(ctx, dir, func(ctx context.Context) error {
				_, err := mon.Snapshot()
				return errors.Join(err, tun.Answers(ctx))
			})
			if ctx.Err() == nil {
				log.Printf("Updates cannot check this dashboard: %v", err)
			}
		}()
	}
	go func() {
		if err := tun.ServeSSH("127.0.0.1:22"); ctx.Err() == nil {
			log.Printf("SSH over WireGuard has ended: %v", err)
		}
	}()
	go serveHTTP(ctx, poolListener, handlers.PoolUI)
	go serveHTTP(ctx, apiListener, handlers.PoolAPI)
	go serveHTTP(ctx, previewListener, handlers.Previews)
	doors := map[string]http.Handler{domains.OwnerDoor: handlers.OwnerDoor, domains.DevDoor: handlers.DevDoor}
	openDoors(func(kind string, listener net.Listener) { serveHTTP(ctx, listener, doors[kind]) }, notice)
	log.Printf("Waiting for devices on UDP port %d", tunnel.Port)
	err = serveHTTP(ctx, listener, handlers.Dashboard)
	stop()
	<-monitoring
	<-saving
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func cacheFolder(dir string) string {
	return cmp.Or(os.Getenv("CACHE_DIRECTORY"), filepath.Join(dir, "cache"))
}

// poolFolder is the backup of Agent Pool, which the dashboard keeps off while its files come back.
func poolFolder(dir string, p *pool.Pool) backups.Folder {
	turn := func(on bool) func(context.Context) error {
		return func(ctx context.Context) error { return p.Switch(ctx, on) }
	}
	return backups.AgentPool{Dir: dir, Accounts: p.Accounts, Hold: p.Hold, TurnOn: turn(true), TurnOff: turn(false)}.Folder()
}

// poolHasAccounts begins the refusal of package backups to replace accounts. When Agent Pool is off, only root can see them,
// and from there an error comes as nothing but a text. It is always said before the first file is replaced.
const poolHasAccounts = "Agent Pool has accounts, "

// withoutOldKeys has the keys of projects end that come back together with the files of Agent Pool. After any other failure
// than that refusal, some of the files may be there.
func withoutOldKeys(f backups.Folder, access *server.PoolAccess) backups.Folder {
	restore := f.Restore
	f.Restore = func(ctx context.Context, size uint64, description json.RawMessage, fill func(ctx context.Context) error) error {
		return access.Restore(ctx, func(begins func() (undo func())) error {
			return restore(ctx, size, description, func(ctx context.Context) error {
				undo := begins()
				err := fill(ctx)
				if err != nil && strings.HasPrefix(err.Error(), poolHasAccounts) {
					undo()
				}
				return err
			})
		})
	}
	return f
}

// protect gives projects from before a protection the same as new ones. Incus may still be starting with the VPS, so it
// tries more than once before the owner hears of it.
func protect(ctx context.Context, pause time.Duration, work func(context.Context) error, notice func(string, bool)) {
	const tries = 5
	for i := 1; ; i++ {
		err := work(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		if i == tries {
			notice("Some instances could not be protected better from outside. The next start of the dashboard tries again: "+err.Error(), false)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// missingDevices tells the owner which devices of a backup need a new key file. They cannot come back by themselves:
// their files only fit the key of the VPS that is gone.
func missingDevices(saved string, tun *tunnel.Server, people *accounts.Manager, notice func(string, bool)) error {
	old, err := tunnel.LoadState(saved)
	if err != nil {
		return err
	}
	var list []string
	for device, id := range tun.Missing(old) {
		if p, ok := people.Find(id); ok {
			list = append(list, device+" of "+p.Name)
		}
	}
	if len(list) > 0 {
		slices.Sort(list)
		notice("These devices from the backup need a new key file. Add each on the Devices page, for the same person: "+strings.Join(list, ", "), true)
	}
	return nil
}

// missingCloudflare tells the owner that the domains of a backup wait. The connection to Cloudflare is not in there, because
// a copy of it would end the connection of the VPS that it is from.
func missingCloudflare(cloud cloudflare.State, address dyndns.State, webs domains.State, notice func(string, bool)) {
	if cloud.Kind == "" && (address.Name != "" || len(webs.Domains) > 0) {
		notice("Connect Cloudflare on the page Cloudflare. The domains of the backup then come back by themselves", true)
	}
}

// serveHTTP answers until ctx ends. What is being answered then gets a moment to finish.
func serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	srv := &http.Server{Handler: inTime(handler, bodyWithin), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: mostHeaders}
	finished := make(chan struct{})
	keep := context.AfterFunc(ctx, func() {
		defer close(finished)
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(deadline)
	})
	err := srv.Serve(listener) // returns before Shutdown does
	if !keep() {
		<-finished
	}
	return err
}
