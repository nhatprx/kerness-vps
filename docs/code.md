# The code

```
devices: vps-connect ── WireGuard ──> VPS: vps-control ──> projects (Incus)
                                           │
host:    vps-agent ──── WireGuard ─────────┘   changes the CPU and memory of the VPS
```

The host is the computer that runs the VPS, with Hyper-V on Windows, QEMU on Linux and vfkit on macOS. A VPS on a Mac is a preview: no person has tried it on a real one. The VPS is Ubuntu 26.04. In it, [Incus](https://linuxcontainers.org/incus/) runs the projects on ZFS, [Garage](https://garagehq.deuxfleurs.fr) is Storage, [restic](https://restic.net) makes the copies outside, and `cloudflared` brings visitors.

| Program | Runs on | Job |
|---|---|---|
| `vps-control` | The VPS | The dashboard, with WireGuard in it |
| `vps-connect` | Devices | Brings the dashboard to `http://localhost:8787` |
| `vps-setup` | The host | Installs, updates and removes everything |
| `vps-agent` | The host | A service: figures of the host, and changes of the VPS. On Linux and macOS it also runs the VPS |
| `vps-release` | GitHub | Signs new versions |

## Where things are

| Folder | Content |
|---|---|
| `cmd/` | The programs. In `vps-setup`: `commands.go` has the commands, `remove.go` the removal, `traces_*.go` the list of what may be there, `units/` the services of a host with Linux or macOS. In `vps-connect`: `update.go` gets new versions of itself and tries them |
| `internal/server` | The API. Every route names who may use it, see `access.go` |
| `internal/accounts` | People, passwords and access per project |
| `internal/tunnel` | WireGuard and the list of devices |
| `internal/project` | Projects and snapshots, through the API of Incus |
| `internal/cloudflare` | The connection to the Cloudflare account. `cloudflaretest` in it is a small Cloudflare for tests |
| `internal/domains`, `internal/dyndns` | Domain names, Auto-update IP |
| `internal/sites`, `internal/deploykey` | Static sites, and reading their repositories at GitHub |
| `internal/storage`, `internal/backups` | Storage, and backups with restic |
| `internal/pool` | Agent Pool on and off, and the way to it |
| `internal/update` | Updates the VPS, and goes back when they fail |
| `internal/hostupdate` | The same for the programs on the host |
| `internal/release` | What a version consists of, its signed list, and how to get it from GitHub |
| `internal/setup` | Parts of the installer: disk image, first start, `setup.ps1` |
| `internal/machine`, `internal/usernet` | Run a VPS on Linux and macOS, and its network card, which needs no rights |
| `internal/agent`, `internal/host` | Both ends of the conversation between the host and the VPS |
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
- To back up another folder, add a `Folder` in `cmd/vps-control/main.go`.
- `vps-control-pool.service` may not make links. The dashboard connects to its sockets, and has the rights for Docker and Incus.

**Several VPSs on one host**

- `vps` is the main one, and the programs on the host are for it. Only this one has a VPS Agent, so no other VPS can change anything on the host.
- `add NAME` changes no program: the installed ones have the same version as `vps-setup`, or it refuses.
- A new file or folder of setup next to those of the VPSs needs its name in `ownNames` or `ownStarts` in `cmd/vps-setup/machine.go`.
- The host writes down the public key of each VPS (Windows: `Key of NAME` in the registry, Linux and macOS: `NAME.pub` next to the settings). By it, `open` and `delete` find the right key file of VPS Connect.
- Whatever makes or removes a VPS takes the lock of `hold` after its last question, and then looks again at everything that the questions can have outlived.
- On Linux, all VPSs run as the user `vps-host`. `vps-machine@.service` hides the disks, sockets and processes of the others, also from somebody who broke out of QEMU. That is not a full wall: a user can still send signals to its own processes, so he could end the other VPSs. Only one user for each VPS would close that. `PrivateUsers` looks needless there and is not: without it, `/proc/PID/root` leads to the disk of another VPS.
- On a Mac there is no such wall: the programs that run the VPSs are all root, because macOS asks somebody at the screen before another user reaches the network at home. Whoever breaks out of one has the Mac.
- On a Mac, macOS starts every service that has a file in `/Library/LaunchDaemons`. So those of the agent are only there together with the main VPS. The firewall there has one rule for all VPSs, and it goes with the last one.
- On Linux and macOS, `limits_unix.go` lowers what the dashboard can give the main VPS when others come, so that the computer keeps some memory for itself.

**Between versions**

- `internal/update/health.go`, `vps-connect try KEY_FILE` and the messages in `internal/host` are contracts between an old and a new version. Fields of messages are only ever added.
- `vps-connect.before` next to the installed program is the version from before, during a try. Whoever finds it puts it back first.
- Programs that `internal/hostupdate` replaces have to be in its list `Keep` in `cmd/vps-setup`.
- The names of files, services and accounts that setup makes may get company, but never change. A removal finds by them what older versions left.
- `npm/release.pub` is a copy of `internal/release/release.pub`, and `npm/LICENSE` one of `LICENSE`.

**Security**

- `internal/release` and `cmd/vps-release` use only the standard library, so that no code of others runs next to the key. In the workflows, only the job `sign` of `release.yml` sees it.
- The supervisor of a VPS on Linux (`internal/machine`) checks the limits again, although the agent did, because the agent talks to the VPS. It only ends an old virtual machine that runs as its own user.
- `10.213.76.0/24` is the network between a host with Linux or macOS and its VPS. It must never get into a key file. The port in `tunnel.json` is the one outside. Inside the VPS it is always UDP 51820.
- PowerShell scripts are ASCII only, and get their request as data, never as part of a command.
- `.gitattributes` keeps Unix line endings. Scripts with those of Windows break the VPS.
