# The code

```
devices: vps-connect ── WireGuard ──> VPS: vps-control ──> projects (Incus)
                                           │
host:    vps-agent ──── WireGuard ─────────┘   changes the CPU and memory of the VPS
```

The host is the computer that runs the VPS, with Hyper-V on Windows and QEMU on Linux. The VPS is Ubuntu 26.04. In it, [Incus](https://linuxcontainers.org/incus/) runs the projects on ZFS, [Garage](https://garagehq.deuxfleurs.fr) is Storage, [restic](https://restic.net) makes the copies outside, and `cloudflared` brings visitors.

A PC with Ubuntu can also be both: `vps-setup` then runs `deploy/install.sh` on it instead of making a virtual machine, and VPS Agent speaks to the dashboard on the same computer. Everything else is the same.

| Program | Runs on | Job |
|---|---|---|
| `vps-control` | The VPS | The dashboard, with WireGuard in it |
| `vps-sites` | The VPS | The web server for static sites |
| `vps-connect` | Devices | Brings the dashboard to `http://localhost:8787` |
| `vps-setup` | The host | Installs, updates and removes everything |
| `vps` | A Windows host | What somebody types: starts the installed `vps-setup.exe`. On Linux, a link to `vps-setup` does that |
| `vps-agent` | The host | A service: figures of the host, and changes of the VPS. On Linux it also runs the VPS |
| `vps-release` | GitHub | Signs new versions |

## Where things are

| Folder | Content |
|---|---|
| `cmd/` | The programs. In `vps-setup`: `commands.go` has the commands, `remove.go` the removal, `traces_*.go` the list of what may be there, `command_*.go` the command `vps` and the PATH, `units/` the services of a Linux host. `whole.go` asks how the computer runs the VPS, and `whole_*linux.go` has the way without a virtual machine. In `vps-connect`: `update.go` gets new versions of itself and tries them |
| `internal/server` | The API. Every route names who may use it, see `access.go` |
| `internal/accounts` | People, passwords, access per project, and the limits of developers |
| `internal/secondstep`, `internal/allowed` | Codes of authenticator apps, and the addresses from which the owner may come through the internet |
| `internal/tunnel` | WireGuard and the list of devices |
| `internal/project` | Projects and snapshots, through the API of Incus |
| `internal/cloudflare` | The connection to the Cloudflare account. `cloudflaretest` in it is a small Cloudflare for tests |
| `internal/domains`, `internal/dyndns` | Domain names, also the automatic ones in `automatic.go`, and Auto-update IP |
| `internal/sites`, `internal/siteserver`, `internal/deploykey` | Static sites, the server that shows them, and reading their repositories at GitHub |
| `internal/storage`, `internal/backups` | Storage, and backups with restic |
| `internal/pool` | Agent Pool on and off, and the way to it |
| `internal/update` | Updates the VPS, and goes back when they fail |
| `internal/hostupdate` | The same for the programs on the host |
| `internal/release` | What a version consists of, its signed list, and how to get it from GitHub |
| `internal/setup` | Parts of the installer: disk image, first start, `setup.ps1` |
| `internal/machine`, `internal/usernet` | Run a VPS on Linux, later on macOS, and its network card, which needs no rights |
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

## Exit codes

`0` done, `1` failed, `2` wrong use, `130` Ctrl+C. `10` means that everything is removed: the npm launcher then deletes its downloads, and ends with 0. `uninstall --check` ends with `0` when nothing is there, `3` when something is, and `1` when it could not look. `uninstall --yes` asks nothing. It leaves Cloudflare as it is, and on Windows also Hyper-V and the settings for sleep. On Linux it removes the packages of QEMU if setup installed them and nothing else needs them.

## Rules

**The VPS**

- What `deploy/install.sh` installs must be in `systemFiles` in `internal/update/apply.go`. Otherwise an update that fails cannot be undone completely. Name the services `vps-control*`.
- `install.sh` runs on new and on existing VPSs, and has to work when it runs twice.
- It pins `cloudflared`, Garage, restic and Node.js by version and SHA-256.
- An update only restarts what has changed. So nothing in `vps-sites` and `agent-pool.tar` may name the version of a release, and a new `vps-sites` answers before the old one ends.
- To back up another folder, add a `Folder` in `cmd/vps-control/main.go`.
- `vps-control-pool.service` may not make links. The dashboard connects to its sockets, and has the rights for Docker and Incus.

**A PC that is the VPS itself**

- `/etc/vps-host/whole_pc.json` says that a computer is one, and what was there before: missing packages, folders, the limit for the cache of ZFS. It is written before the first change, and goes last. A removal goes by it.
- `whole` in `cmd/vps-setup` is a `host` with other answers. What it does not answer itself is the same as with a virtual machine. So a new method of `host` that touches the virtual machine needs one in `whole` too.
- `install.sh` cannot know which way it runs, and must not: what it changes on a computer that has things of others needs a look before, as for the cache of ZFS. A new file of it also has to get into `wholeFiles`, or a removal leaves it.
- In Incus and ZFS only what VPS Control made may be touched: `internal/project/whole.go` tells it from the rest.
- The account of the dashboard is `vps`, or `vps-control-owner` when somebody has that name already.

**The SSH key**

- The agent keeps what the VPS tells of its owner in `vps.json`. A program of the administrator writes `order.json`, the agent sends it on and writes `answer.json`. See `internal/host/owner.go` and `internal/hostkey`.
- An order is signed over its challenge, action and body, and each challenge works once. Only the first key comes without a signature, to a VPS that has none.
- The private key stays on the host. The password goes to the VPS as a hash, never as text.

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
- Everything at a door says that Cloudflare must not cache it. Otherwise scripts would reach people who are not allowed.
- `domains.Domain` without a known goal is dropped at the start. That is what a door is after an older version has saved the settings.
- An order of the host counts by its signature, never because the agent brought it. The agent only sees the password as a hash, and can hold orders back, but not make them or use them twice.
- On a Linux host, `/var/lib/vps-host-agent/orders` belongs to the agent. What writes there with all rights follows no link, as `internal/hostkey`.
- `internal/release` and `cmd/vps-release` use only the standard library, so that no code of others runs next to the key. In the workflows, only the job `sign` of `release.yml` sees it.
- The supervisor of a VPS on Linux (`internal/machine`) checks the limits again, although the agent did, because the agent talks to the VPS. It only ends an old virtual machine that runs as its own user.
- `10.213.76.0/24` is the network between a Linux host and its VPS. It must never get into a key file. The port in `tunnel.json` is the one outside. Inside the VPS it is always UDP 51820.
- PowerShell scripts are ASCII only, and get their request as data, never as part of a command.
- `.gitattributes` keeps Unix line endings. Scripts with those of Windows break the VPS.
