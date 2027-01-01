# The code

```
devices: vps-connect ── WireGuard ──> VPS: vps-control ──> projects (Incus)
                                           │
host:    vps-agent ──── WireGuard ─────────┘   changes the CPU and memory of the VPS
```

The host is the computer that runs the VPS, with Hyper-V on Windows, QEMU on Linux and vfkit on macOS. A VPS on a Mac is a preview: no person has tried it on a real one. The VPS is Ubuntu 26.04. In it, [Incus](https://linuxcontainers.org/incus/) runs the projects on ZFS, [Garage](https://garagehq.deuxfleurs.fr) is Storage, [restic](https://restic.net) makes the copies outside, and `cloudflared` brings visitors.

A PC with Ubuntu can also be both: `vps-setup` then runs `deploy/install.sh` on it instead of making a virtual machine, and VPS Agent speaks to the dashboard on the same computer. Everything else is the same.

| Program | Runs on | Job |
|---|---|---|
| `vps-control` | The VPS | The dashboard, with WireGuard in it |
| `vps-sites` | The VPS | The web server for static sites. Installed a second time as `vps-traffic`, which counts the visitors of projects |
| `vps-connect` | Devices | Brings the dashboard to `http://localhost:8787` |
| `vps-setup` | The host | Installs, updates and removes everything |
| `vps` | A Windows host | What somebody types: starts the installed `vps-setup.exe`. On Linux and macOS, a link to `vps-setup` does that |
| `vps-agent` | The host | A service: figures of the host, and changes of the VPS. On Linux and macOS it also runs the VPS |
| `vps-release` | GitHub | Signs new versions |

## Where things are

| Folder | Content |
|---|---|
| `cmd/` | The programs. In `vps-setup`: `commands.go` has the commands, `remove.go` the removal, `traces_*.go` the list of what may be there, `command_*.go` the command `vps` and the PATH, `units/` the services of a host with Linux or macOS, `agents_unix.go` the folders of VPS Agent for each VPS. `whole.go` asks how the computer runs the VPS, and `whole_*linux.go` has the way without a virtual machine. In `vps-connect`: `update.go` gets new versions of itself and tries them |
| `internal/server` | The API. Every route names who may use it, see `access.go` |
| `internal/accounts` | People, passwords, access per project and site, and the limits of developers |
| `internal/secondstep`, `internal/allowed` | Codes of authenticator apps, and the addresses from which the owner may come through the internet |
| `internal/browsers` | The browsers that the owner has approved for that, and those that ask for it. What they get until then is in `internal/server/browsers.go` |
| `internal/agentkeys` | Keys with which AI coding agents deploy for a person. Their guide and script are in `internal/server/guide` |
| `internal/tunnel` | WireGuard and the list of devices |
| `internal/project` | Projects and snapshots, through the API of Incus. `ready.go` makes the machines with Docker that new ones are copied from |
| `internal/reclaim` | Takes memory back from idle projects. A timer runs `vps-control reclaim` as root |
| `internal/imagecache` | Public images for Docker in the projects. systemd starts `vps-control images` when a project asks, and it ends by itself |
| `internal/cloudflare` | The connection to the Cloudflare account. `cloudflaretest` in it is a small Cloudflare for tests |
| `internal/github` | The GitHub App of the VPS, the accounts that people connect with it, and reading repositories through it. `githubtest` in it is a small GitHub for tests |
| `internal/domains`, `internal/dyndns` | Domain names, also the automatic ones in `automatic.go`, and Auto-update IP |
| `internal/owndomains` | Domains of developers in their own Cloudflare accounts. The part inside a project is `owntunnel.go` and `owntunnel.sh` in `internal/project` |
| `internal/sites`, `internal/siteserver`, `internal/deploykey` | Static sites, the server that shows them, and reading their repositories at GitHub |
| `internal/traffic`, `internal/handover` | The proxy that counts requests to projects, the same counting for `vps-sites`, and exchanging a web server without closing its door |
| `internal/stats` | The statistics: collects what is used once a minute, reads the files of the counters, judges the health and estimates when something runs out |
| `internal/apps`, `internal/buildlog` | Apps from GitHub and databases in projects, and the log of a build, also for sites. `app.sh` is what runs inside the project, one step at a time, and `image.sh` the same in the machine of a build |
| `internal/functions` | Small pieces of code that only take memory while somebody calls them, in a hidden machine for each person. `step.sh` is what runs inside that machine, one step at a time, and `run.mjs` and `run.py` are what runs a function there |
| `internal/schedule` | Says when something has to run, in the words of cron, and starts it. It knows nothing of functions |
| `internal/detect` | What a repository is built with, from its files alone |
| `internal/storage`, `internal/backups` | Storage, and backups with restic |
| `internal/pool` | Agent Pool on and off, and the way to it |
| `internal/update` | Updates the VPS, and goes back when they fail |
| `internal/hostupdate` | The same for the programs on the host |
| `internal/release` | What a version consists of, its signed list, and how to get it from GitHub |
| `internal/setup` | Parts of the installer: disk image, first start, `setup.ps1` |
| `internal/machine`, `internal/usernet` | Run a VPS on Linux and macOS, and its network card, which needs no rights |
| `internal/agent`, `internal/host` | Both ends of the conversation between the host and the VPS, and the files through which the agent passes orders |
| `internal/hostkey` | The SSH key of the host, the check of the password while the VPS is off, and signed orders to the VPS |
| `internal/temperature` | The temperature of the CPU on Windows, through the driver PawnIO. A mode of `vps-setup` runs it as the service `vps-temperature`, and VPS Agent finds the number in the registry |
| `internal/system`, `internal/disk`, `internal/monitor` | Reading and controlling Linux, its disk, alerts |
| `internal/store`, `internal/config` | History, events and settings in SQLite, and the few values that must be there before |
| `internal/terminal`, `internal/elevate` | The look of the programs in a terminal, and administrator rights for them |
| `internal/fakewindows`, `internal/unixtest` | Help for tests |
| `agent-pool/` | Agent Pool, with [a README of its own](../agent-pool/README.md). Nothing else needs this folder |
| `web/`, `e2e/` | The dashboard in React, Vite and Tailwind, and its test with a real browser |
| `npm/` | The package at npm: gets, checks and starts the newest programs. `VPS_RELEASES` gives it another server for tests |
| `deploy/` | `install.sh` and the services of the VPS, and the scripts that build, update and test |
| `.github/workflows/` | Tests, the search for known holes, the release and the npm package |

On the VPS, data is in `/var/lib/vps-control` (settings, keys, history), `/var/lib/vps-control-storage` and `/var/lib/vps-control-pool`.

What people see as an instance has three names in the code, the API and the stored data. Older versions and scripts know the first two: a `project` is a machine, with or without an app, a static site is a `site`, and a function is a `function`. In what people read, all are instances. The dashboard joins the three lists in `web/src/pages/InstanceParts.tsx`.

## Exit codes

`0` done, `1` failed, `2` wrong use, `130` Ctrl+C. `10` means that everything is removed: the npm launcher then deletes its downloads, and ends with 0. `uninstall --check` ends with `0` when nothing is there, `3` when something is, and `1` when it could not look. `uninstall --yes` asks nothing. It leaves Cloudflare as it is, and on Windows also Hyper-V and the settings for sleep. On Linux it removes the packages of QEMU if setup installed them and nothing else needs them.

## Rules

**The VPS**

- What `deploy/install.sh` installs must be in `systemFiles` in `internal/update/apply.go`. Otherwise an update that fails cannot be undone completely. Name the services `vps-control*`.
- `install.sh` runs on new and on existing VPSs, and has to work when it runs twice.
- It pins `cloudflared`, Garage, restic and Node.js by version and SHA-256.
- `internal/project/appbuild.sh` pins Railpack: the program by SHA-256, and its frontend by digest. Both need the same version. After a change, run `TestRealRailpack` as `deploy/test-vps.sh` does.
- Railpack needs the image store of containerd (`containerd-snapshotter`) in the machine of a build. Projects do not have it, and get finished images.
- An update only restarts what has changed. So nothing in `vps-sites` and `agent-pool.tar` may name the version of a release, and a new `vps-sites` answers before the old one ends.
- `app.sh` stays in a project as it was at the last deployment, for the start of the project. So a new version of it has to understand the file `live` of an old one.
- `192.0.2.1` is the address of the images for Docker, on the VPS itself. It is one for documentation, so the network rules of the projects can go on to refuse all private addresses. It is in `daemon.json` of the projects, which nobody can change later, so it stays.
- `ready.sh` and the step `setup` of `app.sh` write the same settings for Docker, and a test compares them. They leave a `daemon.json` that is there alone.
- `internal/reclaim` asks for files only (`swappiness=0`). A kernel that does not know this refuses, and then nothing is taken.
- To back up another folder, add a `Folder` in `cmd/vps-control/main.go`.
- The dashboard is among the last to end when the memory runs out, and what it starts would inherit that. So a program that can need much memory gets `system.Ordinary`.
- The key of the first repository of an app is the file `key`. The others are named by their repository, see `internal/apps/sources.go`.
- `vps-control-pool.service` may not make links. The dashboard connects to its sockets, and has the rights for Docker and Incus.

**Statistics**

- Visitors go from `cloudflared` to `traffic.Socket(name, port)`, from there to the socket of Incus, `project.WebSocket`, and into the project. The proxy finds the sockets of Incus by itself, within half a second.
- A counter must never keep a visitor from an answer. When the proxy does not answer, `internal/domains/counting.go` leads the visitors straight to the sockets of Incus. For the domains of developers, `Way` does the same.
- `vps-traffic` and `vps-sites` are one program with two services. An update exchanges each only when the program has changed. So `internal/traffic` and `internal/siteserver` may not import a package that often changes, or that has the version in it.
- All projects share the proxy. `internal/traffic/limits.go` gives each one a part of it, over all its ports: connections, WebSockets and events, large headers, requests in a second. Whoever changes a number there has to measure the memory at the limit again: with 3000 connections that nobody reads, it was about 760 MB of the 1 GB in `MemoryMax`. Static sites share `vps-sites` in the same way, with numbers of their own: about 320 of 512 MB with 1500 connections.
- A server that leaves must not use `Shutdown` of Go: it closes connections that a request has just reached. `internal/handover/visitor.go` ends them without losing one.
- The counters write a file for each minute into `counts` of their folder in `/run`, and delete it after two hours. The dashboard reads each file once. It takes over numbers only, and only for what exists. The fields of these files can get more, but not change: the other side can be older.
- The sockets of the proxy are for the group `vps-control-web`: `cloudflared`, and Incus for the domains of developers.
- `stats.db` is in the cache folder of the dashboard. A damaged one is made anew, so nothing that anybody needs may go in there.
- What a project uses of its memory leaves out files, see `usedMemory`. What the VPS has now and what it can get are two numbers: `MemTotal` and `MemCeiling`.

**Tunnels of developers**

- Whoever holds a Cloudflare account decides where its tunnels lead. So the tunnel of a developer runs only inside the project, never on the VPS.
- The program and the key come into the project as read-only devices from the VPS. So no snapshot, copy or backup has them, and a copy never runs the tunnel of another project. Its service stays off without them.
- The images turn `LoadCredential` of systemd off in containers. That is why the service copies its key itself.
- Visitors go through a socket in the project (device `count-PORT`) and one on the VPS (`ownweb-PORT`, or `web-PORT` of the owner) when `Count` of `project.Manager` is set. Without it, the tunnel goes straight to the port.
- The records have a mark of their own, `cloudflare.OwnMark`. Without it, *Repair* or another VPS could take them over.
- A new `cloudflared` reaches a project at its next start.
- New names are followed until they work, as those of the owner: `follow.go`, with the `Follower` of `internal/domains`.

**A PC that is the VPS itself**

- `/etc/vps-host/whole_pc.json` says that a computer is one, and what was there before: missing packages, folders, the limit for the cache of ZFS. It is written before the first change, and goes last. A removal goes by it.
- `whole` in `cmd/vps-setup` is a `host` with other answers. What it does not answer itself is the same as with a virtual machine. So a new method of `host` that touches the virtual machine needs one in `whole` too.
- `install.sh` cannot know which way it runs, and must not: what it changes on a computer that has things of others needs a look before, as for the cache of ZFS. A new file of it also has to get into `wholeFiles`, or a removal leaves it.
- In Incus and ZFS only what VPS Control made may be touched: `internal/project/whole.go` tells it from the rest.
- Both ways use the same places of the main VPS (key, port, part of the agent). So `noMachines` and `mayMake` refuse the other way, once more after the questions, under the lock.
- The account of the dashboard is `vps`, or `vps-control-owner` when somebody has that name already.

**The SSH key**

- The agent keeps what the VPS tells of its owner in `vps.json`. A program of the administrator writes `order.json`, the agent sends it on and writes `answer.json`. See `internal/host/owner.go` and `internal/hostkey`.
- An order is signed over its challenge, action and body, and each challenge works once. Only the first key comes without a signature, to a VPS that has none.
- The private key stays on the host. The password goes to the VPS as a hash, never as text.

**Several VPSs on one host**

- `vps` is the main one. Its files are where 1.0.0 has put them, and those of any other VPS have its name in them.
- There is one VPS Agent for all. It runs a loop of its own for each VPS, with a key, limits and files that no other one sees. For VPS `web` they are in `others/web` below the folder of the agent (Windows), or below its two folders (Linux and macOS, see `agents_unix.go`).
- Each VPS has an SSH key of its own: `ssh-web` in the private folder of setup. Its spare key is `vps-spare-key-web.txt`, so that all of them fit on one USB stick.
- Deleting a VPS takes its part away from the agent. The agent, the updater and the command `vps` go with the last one, also when that is not the main one.
- An update of the programs is good when the agent has reached one of the VPSs. The others can be off.
- `add NAME` changes no program: the installed ones have the same version as `vps-setup`, or it refuses.
- A new file or folder of setup next to those of the VPSs needs its name in `ownNames` or `ownStarts` in `cmd/vps-setup/machine.go`.
- The host writes down the public key of each VPS (Windows: `Key of NAME` in the registry, Linux and macOS: `NAME.pub` next to the settings). By it, `open` and `delete` find the right key file of VPS Connect.
- Whatever makes or removes a VPS takes the lock of `hold` after its last question, and then looks again at everything that the questions can have outlived.
- On Linux, all VPSs run as the user `vps-host`. `vps-machine@.service` hides the disks, sockets and processes of the others, also from somebody who broke out of QEMU. That is not a full wall: a user can still send signals to its own processes, so he could end the other VPSs. Only one user for each VPS would close that. `PrivateUsers` looks needless there and is not: without it, `/proc/PID/root` leads to the disk of another VPS.
- On a Mac there is no such wall: the programs that run the VPSs are all root, because macOS asks somebody at the screen before another user reaches the network at home. Whoever breaks out of one has the Mac.
- On a Mac, macOS starts every service that has a file in `/Library/LaunchDaemons`. So the service of a VPS that stays off is in the folder `off` of setup. The firewall there has one rule for all VPSs, and it goes with the last one.
- On Linux and macOS, `limits_unix.go` lowers what the dashboard can give the main VPS when others come, so that the computer keeps some memory for itself.

**Between versions**

- `internal/update/health.go`, `vps-connect try KEY_FILE` and the messages in `internal/host` are contracts between an old and a new version. Fields of messages are only ever added.
- `vps-connect.before` next to the installed program is the version from before, during a try. Whoever finds it puts it back first.
- Programs that `internal/hostupdate` replaces have to be in its list `Keep` in `cmd/vps-setup`. The updater that runs is the old one, with its own list. So what a new version adds comes last, in `lastSteps`, when nothing can fail any more, and a failure there is only a warning.
- `temperature_windows.go` in `cmd/vps-setup` pins PawnIO and its modules by version and SHA-256. Its uninstaller goes by the version that `pawnio.txt` names, so never change that file for a PawnIO of somebody else.
- Only the owner decides whether the VPS starts with the computer (`vps autostart`). Nothing else may switch it on.
- The names of files, services and accounts that setup makes may get company, but never change. A removal finds by them what older versions left.
- `npm/release.pub` is a copy of `internal/release/release.pub`, and `npm/LICENSE` one of `LICENSE`.

**Security**

- The dashboard has two doors to the internet, `internal/server/doors.go`. The socket tells which door a request came through, never a header or the name. Only there `CF-Connecting-IP` is believed, so nothing but `cloudflared` may get the group `vps-control-door`, and no kind of domain may lead to `/run/vps-control-door` but `Door`. Not even the web server for static sites has that group.
- A handler that asks `s.caller` works only for devices. One for both asks `s.cameFrom`. What decides about a session has to be in `enter` or `mayUseDoor`: they run for every request, and again while one is answered. After a change of what they look at, call `checkAgain`.
- A key for an agent (`internal/agentkeys`) is refused by every route that is not in `agentRoutes` in `internal/server/agents.go`. A new line there needs one in `openToKeys` in the test, and an example in `internal/server/guide/agents.md`, which the test sends. Name the subject of such a route `{project}` or `{name}`: `subjectOf` reads it. A handler that is open to keys leaves out what `agentOf(r)` may not see, and asks `mayStill` before it changes something.
- `visitor(r)` is the person also when a key asks. What only a person may do needs no check in the handler, because the route is closed.
- `internal/apps` runs nothing from a repository on the VPS. Git reads it there, `internal/detect` looks at some of its files as data, and all else is a step of `image.sh` in the machine of a build or of `app.sh` in the project. What a step answers is not to be trusted, a Compose file is only read by Docker in one of the two, and an image passes the VPS as a stream that nothing reads. Secrets go through its input, never as an argument.
- `Draft` of an app (`internal/apps`) is a setup that a person has not finished in the dashboard. Nothing is looked for or built until it is saved without it, and an app that was deployed once can never be a draft again. So whatever fails while an instance is made, what is there can be continued or deleted.
- A function belongs to the person whose ID is stored with it, and nobody else has a right on it: whoever can change one can read its variables. `functionHolder` in `internal/server/functions.go` is the rule for every route of one. When the person is gone, `accounts.FunctionOwner` says the owner. The machine and the stored ID stay, so that code of the two never comes into one machine.
- In that machine, each function has two doors that only root can open, one for visitors and *Try it*, one for its schedules. It has no port, because all functions of the machine could reach that. What its programs are compiled to is made by the check of each version, and the function cannot write there: otherwise one call could leave code for all later ones.
- A function is called only by visitors, by its schedules and by *Try it*. Whatever looks at it, such as the health, must not call it. Only following a new address does (`internal/domains/follow.go`).
- `internal/functions` has the code of each deployment in a folder of its own, also when one goes back or only a setting changes: then it is made of hard links. So what visitors get never changes under them. A new version has to start once before it replaces the old one. The machine holds nothing that is only there: one that is lost is made again from the database and the repositories. The machine, the doors and the changes of a person each have a lock of their own, see `person` in `manager.go`.
- `GET /api/health` answers for all instances at once, and only for those that the person may see. It is not open to keys for agents.
- What builds keep (`vps-control-app-cache-NAME` in Incus) belongs to one project. A build can put anything into it, so another project would run what the first one wants.
- All people share one GitHub App. So `internal/github` asks GitHub with the account of a person before it reads a repository for them, and again for each new token. The ID of an installation is never taken from a request, and neither is a `Grant`. Who changes an app or a site comes with the context, see `github.ForPerson`.
- `github.json` holds the key of the App, and is not in the backups. A `Grant` in the database names only a person and a repository, so it works again after a restore as soon as that person has connected.
- `internal/imagecache` answers all projects, so it must stay a program that only reads: no account for a registry, no private image, nothing stored before its checksum is right, and no address on the VPS or at home, wherever a registry sends it.
- Everything at a door says that Cloudflare must not cache it. Otherwise scripts would reach people who are not allowed.
- `domains.Domain` without a known goal is dropped at the start. That is what a door is after an older version has saved the settings.
- An order of the host counts by its signature, never because the agent brought it. The agent only sees the password as a hash, and can hold orders back, but not make them or use them twice.
- On a Linux host, `/var/lib/vps-host-agent/orders` belongs to the agent. What writes there with all rights follows no link, as `internal/hostkey`.
- `internal/release` and `cmd/vps-release` use only the standard library, so that no code of others runs next to the key. In the workflows, only the job `sign` of `release.yml` sees it.
- The supervisor of a VPS on Linux (`internal/machine`) checks the limits again, although the agent did, because the agent talks to the VPS. It only ends an old virtual machine that runs as its own user.
- `10.213.76.0/24` is the network between a host with Linux or macOS and its VPS. It must never get into a key file. The port in `tunnel.json` is the one outside. Inside the VPS it is always UDP 51820.
- PowerShell scripts are ASCII only, and get their request as data, never as part of a command.
- `.gitattributes` keeps Unix line endings. Scripts with those of Windows break the VPS.
