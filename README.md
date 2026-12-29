# VPS Control

VPS Control turns a Windows PC into the home of your own Linux server, and gives that server a dashboard. Each of your projects gets a small Linux machine of its own, with its own CPU, memory, disk and network. The dashboard is reachable only through an encrypted tunnel that is part of the program: there is no account to create and no company in the middle.

- [How it works](#how-it-works)
- [Install](#install)
- [Connect a device](#connect-a-device)
- [Use the dashboard](#use-the-dashboard)
- [Operate the VPS](#operate-the-vps)
- [Security](#security)
- [Develop](#develop)
- [Handover: where the project stands](#handover-where-the-project-stands)

## How it works

```
Your computers:  vps-connect ── WireGuard, UDP 51820 ──> VPS: vps-control ──> projects (Incus)
                 http://localhost:8787                        │
Windows host:    vps-agent ──── WireGuard ────────────────────┘  changes the CPU and memory of the VPS
```

| Program | Runs on | Job |
|---|---|---|
| `vps-control` | The VPS | The dashboard, with WireGuard built in |
| `vps-connect` | Windows, macOS, Linux | Opens the dashboard at `http://localhost:8787` with the key file of a device |
| `vps-setup` | The Windows host | Installs, updates and removes everything |
| `vps-agent` | The Windows host | A Windows service. Reports CPU, memory, disk and temperature, and changes the resources of the VPS through Hyper-V |
| `vps-release` | Your development machine | Signs new versions |

The VPS is an Ubuntu 26.04 virtual machine in Hyper-V. Inside it, [Incus](https://linuxcontainers.org/incus/) runs the projects on ZFS, [Garage](https://garagehq.deuxfleurs.fr) stores files, [restic](https://restic.net) makes backups, and `cloudflared` brings visitors to public websites.

**What it depends on.** Private access needs nothing but your own programs. These parts use an outside service, and only when you turn them on:

| Part | Service |
|---|---|
| Public domain names, Auto-update IP | Cloudflare |
| Updates, Sites, installing Agent Pool | GitHub |
| Backups outside the VPS | Any S3-compatible storage |
| Alerts | Telegram |

## Install

**You need:** Windows 10 or 11 Pro (64-bit), virtualization turned on in the BIOS, 8 GB of memory, a built-in drive with 60 GB of free space, and a network cable.

1. Sign in to GitHub and download `vps-setup.exe` from the [releases](https://github.com/nhatprx/vps-setup/releases). The repository is private, so the link shows an error to everybody else. Take the release marked *Latest*.
2. Double-click it, and press **Yes** when Windows asks. If Windows warns about an unknown program, choose *More info*, *Run anyway*.
3. Answer the questions: the name of the server, the drive, a password for the dashboard, and a password for root.
4. Windows restarts once to turn on Hyper-V. Sign in again, and setup goes on by itself. It opens the dashboard when it is done.

The password of root is for the window of the VPS in Hyper-V Manager, in case the dashboard ever fails. SSH only accepts keys.

If the `vps-setup` repository is ever made public, this line in PowerShell does the same:

```powershell
irm https://raw.githubusercontent.com/nhatprx/vps-setup/main/cai.ps1 | iex
```

| To | Do this |
|---|---|
| Update the programs on Windows | Open a newer `vps-setup.exe` and choose *Update* |
| Update the VPS | In the dashboard: *Settings*, *Update*. See [Updates](#updates) |
| Try setup next to an existing VPS | In PowerShell as administrator: `.\vps-setup.exe -name vps-test` |
| Remove that trial VPS | `.\vps-setup.exe -remove -name vps-test` |
| Remove everything | Windows *Settings*, *Apps*, *VPS Control*, *Uninstall*. Or open `vps-setup.exe` and choose *Remove* |

**Removing deletes the VPS with all of its data**, the programs on Windows, the virtual network switch and the downloads. You have to type `delete` to agree. Hyper-V stays on, and Windows still does not go to sleep by itself: change both in the settings of Windows. Copies of your data outside the VPS stay.

## Connect a device

Every device needs a key file of its own. In the dashboard, open *Devices*, choose *Add device*, and download the file. It is shown only once. Move it to the device, for example with a USB stick, then delete the copy. Treat it like the key to your house: never send it in a chat, and never put it in git.

**Windows, macOS, Linux:** use `vps-connect`. The Windows host has it already. For another computer, build it from this repository (see [Develop](#develop)):

```sh
go build -o bin/vps-connect ./cmd/vps-connect
bin/vps-connect install DEVICE.conf    # Windows and macOS: runs in the background, always
bin/vps-connect DEVICE.conf            # Linux, or only until you close the window
```

Then open http://localhost:8787. Remove it with `vps-connect uninstall`.

**Phones and tablets:** install the official [WireGuard](https://www.wireguard.com/install/) app, import the key file, turn the connection on, and open `http://10.213.77.1`. The app is open source and needs no account.

**Away from home:**

1. Your internet provider has to give you a public IP. An address between `100.64.x.x` and `100.127.x.x` on your router is a shared one: ask the provider to change it.
2. On the router, reserve the IP of the VPS and forward **UDP 51820** to it. The VPS always uses the MAC address `00:15:5D:01:04:01`, so this survives a new installation.
3. On the page *Devices*, turn on *Auto-update IP* with a domain at Cloudflare, or enter your IP under *VPS address*.

Do this before you create key files, because the address is written into them. `vps-connect` and the agent learn new addresses by themselves. In the WireGuard app you have to change the line `Endpoint` by hand.

If your phone sometimes joins a Wi-Fi that is not yours, also turn on *On-Demand Activation* for the tunnel (iPhone, iPad), or *Always-on VPN* in the settings of Android. Leave *Block connections without VPN* off there: the tunnel leads to the VPS only, so nothing else would work. [Security](#security) says why.

**SSH** needs no open port. While `vps-connect` runs, the SSH server of the VPS is at `127.0.0.1`, port `8722`. A new VPS accepts no key yet: open *Terminal* in the dashboard and add your public key to `~/.ssh/authorized_keys`. Then put this into `~/.ssh/config`:

```
Host vps
  HostName 127.0.0.1
  Port 8722
  HostKeyAlias vps
  User vps
```

## Use the dashboard

### Resources of the VPS

They are on the page *Host*. The VPS gives memory back to Windows when it needs little, and takes more up to the maximum when it needs it. A wider range of memory works at once. Another number of vCPUs, or a smaller range, needs a restart of the VPS, and the dashboard asks first.

### Projects

- CPU, memory and disk can change while a project runs. The disk cannot get smaller than what is in use.
- A project reaches the internet, but not other projects, the VPS, its Docker containers or your home network. From outside, only ports with a domain name are open.
- Docker works inside a project. New projects download their system from images.linuxcontainers.org.
- Deleting a project deletes its data and all of its snapshots. Copies outside the VPS stay.

**Domain names:** *Projects*, menu *Domains*. Enter a name and the port of your app, for example `shop.example.com` and `3000`. Visitors use HTTPS, and your router needs no open port.

- The domain has to use Cloudflare. Free HTTPS covers `example.com` and one level below it, such as `shop.example.com`.
- The first time, it asks for a Cloudflare API token with three permissions: `Account, Cloudflare Tunnel, Edit`, `Zone, Zone, Read` and `Zone, DNS, Edit`. Limit it to the account and domain that you use.
- A name that is in use for something else is refused, never overwritten.
- The app may listen on `127.0.0.1` or `0.0.0.0`. The address of the visitor is in the header `CF-Connecting-IP`.

### Sites

Static websites from GitHub: *Sites*, *Add site*. The VPS looks at the repository every minute, builds each new commit and puts it online.

- For a private repository, the dashboard makes a read-only deploy key and shows where to paste it.
- When a build fails, visitors keep seeing the last version. The five newest versions are kept, and you can go back to one of them.
- Without a domain, *Open preview* shows the site to you alone, on a computer with `vps-connect`.
- Only for static sites. An app with a server, such as an API or Next.js with SSR, belongs in a project.
- Variables that begin with `VITE_` end up in the website, where everybody can read them.
- Limits: Node.js 24, 15 minutes per build, 500 MB and 20,000 files per site. No submodules and no Git LFS.

### Storage

An S3-compatible store for the files of your apps.

1. *Create bucket*, with a size limit.
2. *Keys*, *Create key*, with read or write access per bucket. The secret is shown once, next to the settings for your app.
3. *Projects*, *Connect*. Apps in that project then use `http://127.0.0.1:3900`, or `http://172.17.0.1:3900` from a Docker container in it.

- For uploads and downloads straight from a browser, add a domain on the tab *Public* and use it as the endpoint of signed links. Nothing opens without a key or a signed link.
- When the disk is nearly full, apps can only read, and you get an alert.
- After a power cut the store is intact, but files from the last half minute may be missing.
- Not there yet: a list of files in the dashboard, public buckets, and versions of files.

### Backups

| Layer | Helps after | Does not help after |
|---|---|---|
| **Snapshots on the VPS**, every night | A mistake, a broken app, a bad update | A dead disk or a lost PC: they are on the same disk |
| **Copies outside the VPS**, encrypted, in an S3 bucket | All of that, and the loss of the whole PC | The loss of the backup password |

Snapshots need no setup: 03:00 every night, kept for 7 days. Open the page *Backups* once, so that the VPS learns your time zone. *Restore* makes a new project from a snapshot, or takes the project itself back to it.

**Copies outside the VPS** (set this up soon):

1. Create a private bucket at Cloudflare R2, Backblaze B2 or another S3-compatible service, and a key that can read and write only this bucket.
2. On the tab *Outside the VPS*, choose *Set up* and enter them.
3. The dashboard shows the **encryption password**. Keep it somewhere else than on this PC. **Nobody can restore the copies without it.** Copies only start after you have typed it in again.

**After the loss of the whole PC:** install a new VPS, open *Backups*, *Set up*, enter the same bucket and folder and the password that you kept, and choose *Restore everything*. Projects, files, settings, domains, people and sites come back. The new VPS makes no copies of its own until that worked, or until you choose *Start new backups here*. By hand, you create new key files for your devices and sign in to Agent Pool again. Only do this when the old VPS is gone for good.

- A running database is saved as if the power had gone out. PostgreSQL, MySQL and SQLite recover from that.
- Not in the backups: Agent Pool, built files of sites, Docker containers directly on the VPS, and the history of the charts.
- Somebody who takes over the VPS also has the key of the bucket. To protect the copies from deletion, add *lock rules* at R2 for `vps/data/`, `vps/snapshots/` and `vps/keys/` (`vps` is the folder), or use a key without `deleteFiles` at Backblaze B2. Do not lock the whole bucket: restic has to delete files in `vps/locks/` and `vps/index/`.

### Agent Pool

[Agent Pool](https://github.com/Rokotix/agent-pool) shares your Claude and Codex accounts between your computers. It runs on the VPS as a service of its own.

1. Open the page *Agent Pool* and copy the key of the VPS.
2. Add it to the deploy keys of the Agent Pool repository at GitHub, without write access.
3. Choose *Install*. The first time takes a few minutes.
4. *Add account*, and sign in to Claude or Codex as the page describes.
5. *Create key* for each computer, and copy the settings into Claude Code, VS Code or Codex there. Computers reach it at `http://localhost:8789` through `vps-connect`.

Sign in on the VPS instead of copying the data of another Agent Pool: two places with the same sign-in lock each other out. Updates and removal are on the same page.

### People

*People*, *Add person*, then choose the access to each project:

| Access | Allows |
|---|---|
| *No access* | Nothing. The project is not visible |
| *View* | State, usage and domains |
| *Manage* | Also start, stop, restart, and a terminal with all rights inside the project |

Everything else is for the owner only. Give the person the temporary password and the key file over two different ways. They sign in within 3 days and choose a password of their own. Taking access away works at once, also for an open terminal. What the person left inside a project, such as a background program or an SSH key, stays: check the project afterwards.

## Operate the VPS

Commands with `sudo` run on the VPS.

| To | Do this |
|---|---|
| See the log of the dashboard | `sudo journalctl -u vps-control -n 50`, with `-f` to follow it |
| See the log of an update | `sudo journalctl -u "vps-control-update@*" -u vps-control-recover` |
| See the log of the installation | `/var/log/vps-setup.log` |
| See the log of the agent | `C:\Program Files\VPS Agent\agent.log`, as administrator |
| Give the agent a new key | Page *Host*: create a key file. Copy `vps-agent.exe` from `C:\Program Files\VPS Agent` next to it, and open the copy |
| Get in when the dashboard is broken | Hyper-V Manager, open the window of the VPS, sign in as `root` |

**A forgotten dashboard password:** sign in as root in the Hyper-V window, followed by `su - vps`. SSH and the terminal in the dashboard do not work for this, because both end with the service.

```sh
sudo systemctl stop vps-control
vps-control setup
sudo systemctl start vps-control
```

Data is in `/var/lib/vps-control` (settings, keys, tokens, history) and `/var/lib/vps-control-storage` (files of Storage). Never share these folders.

### Updates

The VPS looks for a new version every 6 hours and tells you in *Events*. It never installs one by itself. When you press *Update*:

- The dashboard is away for a moment, usually less than a minute, and you sign in again. Projects keep running.
- The VPS tries the new version for about 10 seconds. If it does not work, or the power goes out, the old version and its data come back.
- You have to wait while a project, site, backup or Agent Pool is being worked on.

While `vps-setup` is private, the VPS needs a key to read it. Do this once: *Settings*, *Create deploy key*, add it at GitHub to the repository `vps-setup` (*Settings*, *Deploy keys*, without write access), then *Check now*.

### Limits

- The dashboard cannot start a VPS that is off. Use Hyper-V Manager.
- Nobody sends an alert when the VPS itself is off or offline.
- The temperature comes from a sensor on the mainboard. Many desktop PCs have none, and then the dashboard shows "–".

## Security

- **Two checks:** the key file of a device, then the password of the person it belongs to. Five wrong passwords in a minute lock the device for a minute, and so do 20 sign-ins. Each person can have 20 sessions and 10 terminals at a time.
- **One open UDP port.** WireGuard does not answer without a valid key. The dashboard listens on no port of the VPS, so apps and containers there cannot reach it either. SSH comes through the tunnel too. A VPS from version 1611 or older still has TCP 22 open to your home network. Close it there with `sudo ufw delete allow 22/tcp`.
- **Other programs at `localhost`.** Browsers send the sign-in of the dashboard to every port of `localhost`, not only to 8787. So a program that answers at `http://localhost:3000`, for example out of a Docker container, can read it there and use the dashboard as you, with a terminal, for as long as you are signed in. It has to reach port 8787 of your computer for that, as containers of Docker Desktop can. You do not have to open the program yourself: any website can send your browser to `localhost:3000`. Opening it at `http://127.0.0.1:3000` does not help either, because it can send the browser on to `localhost`. Two things help. Use the dashboard in a browser profile of its own, and open nothing else in that profile. Or sign out of the dashboard before you start a program that you do not trust, and sign in again after it has ended.
- **Shared computers.** `vps-connect` takes both addresses that `localhost` stands for, or none. But while it has no connection to the VPS, another person on the same computer could take the port and show a false sign-in page. Installing then fails with a message. Later, only `vps-connect.log` says so. Do not install it on a computer that you share with people you do not trust.
- **Phones use plain HTTP inside the tunnel.** While WireGuard is on, nobody can listen in. While it is off, `http://10.213.77.1` goes to the Wi-Fi that the phone is in. Whoever controls that Wi-Fi can show a false sign-in page, and the browser may keep it and show it again when WireGuard is on. That page could then do all that you can do. Turn on *On-Demand Activation* or *Always-on VPN*, see [Connect a device](#connect-a-device), and never sign in while WireGuard is off. If you did, delete the data of the browser for this address, sign in again and change the password. Computers with `vps-connect` do not have this problem. Only HTTPS inside the tunnel will end it for phones, and that is not there yet.
- **The owner's account is as strong as root.** The user `vps` has `sudo` without a password, and is in the groups `docker` and `incus-admin`. Use a strong password.
- **The agent opens no port on Windows.** Its key does not open the dashboard. It changes one virtual machine, within limits that are set on Windows, even if the VPS is taken over.
- **Updates need your signature.** The VPS refuses a version that is not signed with the release key or that is older than its own. Somebody who takes over the release repository can hide a version, but not install one. `vps-setup.exe` itself has no signature: only take it from your own repository.
- **Projects share the Linux kernel with the VPS.** That is a weaker wall than a virtual machine. Do not let strangers run code in a project.
- **Public websites go through Cloudflare Tunnel.** `cloudflared` runs as a user without rights, and cannot reach the VPS or your home network. Somebody who takes over your Cloudflare account can change what visitors see.
- **Sites are built in containers** that are deleted afterwards, and that cannot see the VPS, your network, projects or keys.

## Develop

### Set up a Windows PC

Use **WSL 2 with Ubuntu**. The dashboard is a Linux program: on Windows it compiles, and its tests run without the parts that only Linux has, but it does not work there. Also, the release scripts need a Linux shell. The programs for Windows are built from there too.

```powershell
wsl --install -d Ubuntu
```

Then, inside Ubuntu, install Git, the [GitHub CLI](https://cli.github.com), Go 1.27.5 or newer and Node.js 24 or newer, and get the code. Keep it in the Linux home folder: `/mnt/c` is slow.

```sh
gh auth login
gh repo clone nhatprx/nhatprx-vps
cd nhatprx-vps
npm ci
npm run build     # first, because Go embeds web/dist
npm run check     # TypeScript, also of the tests
npm test          # the dashboard, against a stand-in for the server (web/test)
go vet ./...
GOOS=windows go vet ./cmd/vps-setup ./cmd/vps-agent ./cmd/vps-connect
go test ./...
```

Tests of the Hyper-V scripts run real PowerShell against a fake Hyper-V. On Linux they are skipped without `pwsh`: install [PowerShell for Linux](https://learn.microsoft.com/powershell/scripting/install/install-ubuntu) to include them. Also run them on Windows, with the PowerShell 5.1 that the programs use: `go test ./internal/agent ./internal/setup`. They take a few minutes, need no administrator rights, and cannot reach a real VPS, because `internal/fakewindows` stops a script that has any command without a fake.

To see the dashboard without a VPS (numbers and projects then show errors):

```sh
go build -o bin/vps-control ./cmd/vps-control
bin/vps-control -data bin/data setup                  # address: 127.0.0.1
bin/vps-control -data bin/data serve
go run ./cmd/vps-connect bin/data/first-device.conf   # in another window
```

`vps-connect` always uses port 8787. If the one on Windows is running, WSL may not be able to use that port: stop one of them.

To test the real programs with a real browser, run `e2e/run.sh`. It needs Docker, takes about two minutes, and leaves screenshots of every page in `e2e/out/shots`. It has no VPS: Incus is a stand-in, and pages about systemd, Docker and Storage only show that these are missing.

### Try a change on the VPS

`deploy/deploy.sh vps` builds the working tree and installs it over SSH. Data and passwords stay. `vps` is the name from [Connect a device](#connect-a-device), which leads through the tunnel. WSL usually does not see the ports of Windows at `127.0.0.1`, so run `vps-connect` in WSL too, with a key file of its own.

This is also the way to repair a VPS whose dashboard no longer starts. There is no tunnel then, so open SSH to your home network for that time: as root in the Hyper-V window, run `ufw allow 22/tcp`. Then run `deploy/deploy.sh vps@ADDRESS` with the address of the VPS in your home network, and afterwards `ufw delete allow 22/tcp` on the VPS.

There is no automatic way back here, unlike with the *Update* button.

### Release a version

1. Describe the changes in `deploy/notes.txt`, in simple English, one per line. The owner reads them before updating.
2. Commit, and run the checks above.
3. `deploy/release.sh` only builds into `bin/release`. `deploy/release.sh --publish` also uploads the installer and the signed update to `nhatprx/vps-setup`.

Every release is signed with `~/.vps-control/release.key`. **Bring this file from the old development machine by USB stick, and keep a second copy in a safe place.** It must be readable by you alone (`chmod 600`). Whoever has it can install anything on your VPS. If it is lost or leaked: delete it, run `go run ./cmd/vps-release key`, commit `internal/update/release.pub`, and install that version once with `deploy/deploy.sh`.

### Code map

| Folder | Content |
|---|---|
| `cmd/` | The programs from the table at the top |
| `internal/server` | The API. Every route names who may use it, see `access.go` |
| `internal/accounts` | People, passwords and access per project |
| `internal/tunnel` | WireGuard and the list of devices |
| `internal/project` | Projects and snapshots, through the API of Incus |
| `internal/domains`, `internal/cloudflare`, `internal/dyndns` | Domain names, the Cloudflare API, Auto-update IP |
| `internal/sites` | Static sites: watching, building, serving |
| `internal/storage` | S3 storage, through Garage |
| `internal/backups` | Schedule, and copies outside the VPS with restic |
| `internal/pool`, `internal/poolsetup` | The way to Agent Pool, and its installation |
| `internal/deploykey` | Reads repositories at GitHub |
| `internal/update` | Updates the VPS, and goes back when they fail |
| `internal/setup` | The parts of the installer that do not need Windows: disk image, first start, `setup.ps1` |
| `internal/fakewindows` | Lets tests run the PowerShell scripts without touching Windows |
| `internal/terminal` | The look of the programs in a terminal window |
| `internal/agent`, `internal/host` | Both ends of the conversation with the Windows host |
| `internal/system`, `internal/disk`, `internal/monitor`, `internal/store` | Reading and controlling Linux, its disk, alerts, SQLite |
| `web/` | The dashboard in React, Vite and Tailwind |
| `e2e/` | The test with a real browser |
| `deploy/` | `install.sh` and the systemd units for the VPS, and the release scripts. `deploy/public` is what the repository `vps-setup` shows |

### Rules worth knowing

- **What `deploy/install.sh` installs must be in `systemFiles`** in `internal/update/apply.go`. Otherwise an update that fails cannot be undone completely. Name systemd units `vps-control*`.
- `install.sh` runs on new and on existing VPSs. It has to work when it runs twice.
- The health check in `internal/update/health.go` is a contract between versions: older dashboards ask newer ones.
- `cloudflared`, Garage and restic are pinned by version and SHA-256 in `install.sh`. For Go: `go get -u ./... && go mod tidy`.
- PowerShell scripts stay ASCII-only, and get their request as data, never as part of a command.
- To back up another folder, add a `Folder` in `cmd/vps-control/main.go`.
- `.gitattributes` keeps Unix line endings. Scripts with Windows line endings break the VPS.

## Handover: where the project stands

*As of 29 December 2026, version 2026.12.29-1611.*

**Repositories**, both private:

| Repository | Content |
|---|---|
| `nhatprx/nhatprx-vps` | The code, all of it on `main` |
| `nhatprx/vps-setup` | Releases: the installer, and the signed updates that VPSs fetch. Keep it private until the project is ready for others |

**Tested:**

- Unit tests of all packages.
- Installing in an emulated PC, including a power cut, with version 1553. That covers all pages, a project, a site from GitHub and a storage bucket.
- The *Update* button from an older version to 1535, with a stand-in for GitHub.
- Backups, including the loss of the whole VPS, against a local S3 server.
- An early version of the installer on a real Windows PC.

**Not tested on real systems yet.** Look here first when something fails:

- Version 1611 on Windows: the new look, the choice of the drive, the password of root, and *Remove*.
- An update from the real GitHub repository with a deploy key.
- Cloudflare Tunnel with a real token, and copies to R2 or B2.
- Signing in to Claude and Codex in Agent Pool on the VPS.

**To do after the installation:**

1. *Settings*: create the deploy key for updates.
2. *Devices*: turn on *Auto-update IP* for `vps.example.com` with a new Cloudflare token, then add the other devices.
3. Router: check that UDP 51820 goes to the IP of the VPS.
4. *Backups*: open the page once, then set up copies outside the VPS.
5. *Agent Pool*: install it and sign in.
6. Test the connection from a phone without Wi-Fi.
7. Copy the release key to the new development machine.

**Known problems:**

- After an update you have to sign in again, because sessions are only in memory.

**Ideas for later:**

- A download of `vps-connect`, together with the key, on the page *Devices*. Today it has to be built for every computer except the Windows host.
- A list of files in *Storage*.
- Backups to a second drive in the PC.
- The versions of `vps-connect` and `vps-agent` in the list of devices.
- A code signature for `vps-setup.exe`, so that Windows does not warn.

## Licence

[MIT](LICENSE). Programs and libraries of others that VPS Control uses keep their own licences.
