# VPS Control

VPS Control turns a Windows PC into the home of your own Linux server, and gives that server a dashboard. Each of your projects gets a small Linux machine of its own, with its own CPU, memory, disk and network. The dashboard is reachable only through an encrypted tunnel that is part of the program: there is no account to create and no company in the middle.

> **There is no release yet.** Version 1.0.0 is being prepared. Until then nothing can be downloaded and installed, the npm package is not published, and updates do not come by themselves. You can [build it from source](#install) and try it. Not everything has been tried on real systems yet: [Known problems and ideas](#known-problems-and-ideas) says what.

- [How it works](#how-it-works)
- [Install](#install)
- [Connect a device](#connect-a-device)
- [Use the dashboard](#use-the-dashboard)
- [Operate the VPS](#operate-the-vps)
- [Security](#security)
- [Develop](#develop)
- [Known problems and ideas](#known-problems-and-ideas)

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
| `vps-setup` | The Windows host | Installs, updates and removes everything. It has commands such as `status` and `uninstall` |
| `vps-agent` | The Windows host | A Windows service. Reports CPU, memory, disk and temperature, and changes the resources of the VPS through Hyper-V |
| `vps-release` | Where a release is made | Signs new versions |

The VPS is an Ubuntu 26.04 virtual machine in Hyper-V. Inside it, [Incus](https://linuxcontainers.org/incus/) runs the projects on ZFS, [Garage](https://garagehq.deuxfleurs.fr) stores files, [restic](https://restic.net) makes backups, and `cloudflared` brings visitors to public websites.

**What it depends on.** Private access needs nothing but your own programs. These parts use an outside service, and only when you turn them on:

| Part | Service |
|---|---|
| Public domain names, Auto-update IP | Cloudflare |
| Sites, and updates once there are releases | GitHub |
| Agent Pool | Anthropic and OpenAI |
| Backups outside the VPS | Any S3-compatible storage |
| Alerts | Telegram |

## Install

**You need:** Windows 10 or 11 Pro (64-bit), virtualization turned on in the BIOS, 8 GB of memory, a built-in drive with 60 GB of free space, and a network cable.

1. Build the installer from source, as long as there is no release. Do this in WSL or on Linux, with the tools from [Develop](#develop):

   ```sh
   git clone https://github.com/nhatprx/vps-controller
   cd vps-controller
   deploy/build.sh     # makes bin/release/vps-setup-windows-amd64.exe
   ```

   Copy it under the name `vps-setup.exe` to a folder of Windows, such as *Downloads*.
2. Double-click it, and press **Yes** when Windows asks. If Windows warns about an unknown program, choose *More info*, *Run anyway*: the program has no signature.
3. Answer the questions: the name of the server, the drive, a password for the dashboard, and a password for root.
4. Windows restarts once to turn on Hyper-V. Sign in again, and setup goes on by itself. It opens the dashboard when it is done.

The password of root is for the window of the VPS in Hyper-V Manager, in case the dashboard ever fails. SSH only accepts keys.

| To | Do this |
|---|---|
| See all commands | `.\vps-setup.exe help`. Without a command, the program asks what you want to do |
| Update the programs on Windows | Build a newer `vps-setup.exe` and run `.\vps-setup.exe update` |
| Update the VPS | For now with `deploy/deploy.sh`, see [Try a change on the VPS](#try-a-change-on-the-vps) |
| See how everything is | `.\vps-setup.exe status` |
| Turn the VPS on or off | `.\vps-setup.exe start`, or `stop` |
| See what is on this PC, and change nothing | `.\vps-setup.exe uninstall --check`. As administrator it sees more. It ends with 0 when nothing is there, 3 when something is, and 1 when it could not look |
| Delete the VPS, and keep the programs | `.\vps-setup.exe delete` |
| Remove everything | Windows *Settings*, *Apps*, *VPS Control*, *Uninstall*. Or `.\vps-setup.exe uninstall` |

**Both delete the VPS with all of its data.** You have to type `delete` to agree. Copies of your data outside the VPS stay.

- `delete` leaves the keys that VPS Connect has for VPSs on other computers. `uninstall` takes them too.
- `uninstall` stops before it deletes anything when a drive with a VPS is not connected, or when a virtual machine of yours has a disk in our folder. It asks whether to turn off Hyper-V, and whether Windows may sleep again. `--yes` asks nothing and leaves both as they are.
- When it finds a link on the way to one of our folders, it leaves what is behind it alone, and says so. Delete the link yourself, then run it again.
- It cannot remove domains and the tunnel at Cloudflare, the port in the router, deploy keys at GitHub, copies in a bucket, and WireGuard on phones. It names them at the end. Files are deleted, not overwritten.

## Connect a device

Every device needs a key file of its own. In the dashboard, open *Devices*, choose *Add device*, and download the file. It is shown only once. Move it to the device, for example with a USB stick, then delete the copy. Treat it like the key to your house: never send it in a chat, and never put it in git.

**Windows, macOS, Linux:** use `vps-connect`. The Windows host has it already. For another computer, build it from this repository (see [Develop](#develop)). For example, with `GOOS=darwin GOARCH=arm64` in front, the first line builds it for a Mac with Apple silicon.

```sh
go build -o bin/vps-connect ./cmd/vps-connect
bin/vps-connect connect DEVICE.conf             # runs in the background, always
bin/vps-connect connect DEVICE.conf --window    # only until you close the window
```

Then open http://localhost:8787.

- `vps-connect connect` without a file updates the installed copy with this program, and keeps the key. `vps-connect disconnect` removes everything.
- The key of another VPS never takes the place of an older one. The last one connected is in use.
- On Linux it is a service of your user in systemd, and runs while you are signed in. On a server, `loginctl enable-linger` keeps it running. Its log is in `journalctl --user -u vps-connect`. Without systemd only `--window` works.

**Phones and tablets:** install the official [WireGuard](https://www.wireguard.com/install/) app, import the key file, turn the connection on, and open `http://10.213.77.1`. The app is open source and needs no account.

**Away from home:**

1. Your internet provider has to give you a public IP. An address between `100.64.x.x` and `100.127.x.x` on your router is a shared one: ask the provider to change it.
2. On the router, reserve the IP of the VPS and forward **UDP 51820** to it. The VPS always uses the MAC address `00:15:5D:01:04:01`, so this survives a new installation.
3. Connect your Cloudflare account on the page [*Cloudflare*](#cloudflare), and turn on *Auto-update IP* on the page *Devices*. Or enter your IP there under *VPS address*.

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

### Cloudflare

Domain names and *Auto-update IP* use your Cloudflare account. You connect it once, on the page *Cloudflare*. It asks for three rights: `Zone, Zone, Read`, `Zone, DNS, Edit` and `Account, Cloudflare Tunnel, Edit`.

- **With an API token:** the page opens the right form at Cloudflare. Check that all three rights are there, create the token, and paste it.
- **With one click:** make an OAuth client of your own at Cloudflare. *Use your own OAuth client* shows the values and takes its ID. Afterwards, *Connect with Cloudflare* is enough. This works best on a computer with `vps-connect`. On a phone you copy an address at the end.
- *Repair* puts the tunnel and the records back as the VPS needs them. It never changes a record that VPS Control did not make.
- *Disconnect* deletes the tunnel and the records, and ends the permission. It shows which names stop working, and names what it could not delete. For *Auto-update IP* you choose whether its record stays.
- When Cloudflare ends the connection, you get an alert. Websites keep working. New domains and *Auto-update IP* wait until you connect again.

### Projects

- CPU, memory and disk can change while a project runs. The disk cannot get smaller than what is in use.
- A project reaches the internet, but not other projects, the VPS, its Docker containers or your home network. From outside, only ports with a domain name are open.
- Docker works inside a project. New projects download their system from images.linuxcontainers.org.
- Deleting a project deletes its data and all of its snapshots. Copies outside the VPS stay.

**Domain names:** *Projects*, menu *Domains*. Enter a name and the port of your app, for example `shop.example.com` and `3000`. Visitors use HTTPS, and your router needs no open port.

- The domain has to use Cloudflare. Free HTTPS covers `example.com` and one level below it, such as `shop.example.com`.
- The first time, it leads you to the page *Cloudflare*. Afterwards you are back at your projects.
- A name that is in use for something else is refused, never overwritten. A name that VPS Control on another VPS made is only taken over after a question.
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

**After the loss of the whole PC:** install a new VPS, open *Backups*, *Set up*, enter the same bucket and folder and the password that you kept, and choose *Restore everything*. Projects, files, settings, domains, people, sites and the accounts of Agent Pool come back. The new VPS makes no copies of its own until that worked, or until you choose *Start new backups here*. By hand, you create new key files for your devices, connect Cloudflare again, and turn Agent Pool on. Some of its sign-ins may be too old and ask you to sign in again. The domains then come back by themselves. Only do this when the old VPS is gone for good.

- Restoring the settings of the dashboard also takes domain names off the internet that the backup does not have.
- A running database is saved as if the power had gone out. PostgreSQL, MySQL and SQLite recover from that.
- Agent Pool is only in the copies outside the VPS, with its sign-ins and keys. A sign-in from an older copy can be too old, and then you sign in again.
- Not in the backups: the connection to Cloudflare, built files of sites, Docker containers directly on the VPS, and the history of the charts.
- Somebody who takes over the VPS also has the key of the bucket. To protect the copies from deletion, add *lock rules* at R2 for `vps/data/`, `vps/snapshots/` and `vps/keys/` (`vps` is the folder), or use a key without `deleteFiles` at Backblaze B2. Do not lock the whole bucket: restic has to delete files in `vps/locks/` and `vps/index/`.

### Agent Pool

Agent Pool puts your Claude and Codex accounts behind one address, spreads the work over them, and moves on when one runs out of quota. It is a part of this repository, in the folder [agent-pool](agent-pool/README.md).

**It is for the accounts and devices of one person.** The [terms of Anthropic](https://code.claude.com/docs/en/legal-and-compliance) and those of OpenAI apply to every account in it. Sharing a personal subscription with other people breaks them, and a provider can end an account. So people of the dashboard never get access to it.

It is installed and updated together with the VPS, and is off until you press *Turn on* on the page *Agent Pool*. The dashboard works fully without it. *Delete everything* deletes its accounts and keys from the VPS. The copies outside the VPS stay until you choose *Delete outside copies* on the page *Backups*. [agent-pool/README.md](agent-pool/README.md) says how to try and test it by itself.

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
| Get in when the dashboard is broken | `.\vps-setup.exe console` opens the screen of the VPS. Sign in as `root` |

**A forgotten dashboard password:** sign in as root in the Hyper-V window, followed by `su - vps`. SSH and the terminal in the dashboard do not work for this, because both end with the service.

```sh
sudo systemctl stop vps-control
vps-control setup
sudo systemctl start vps-control
```

Data is in `/var/lib/vps-control` (settings, keys, tokens, history) and `/var/lib/vps-control-storage` (files of Storage). Never share these folders.

### Updates

There is no release yet, so the VPS finds no new version, and *Settings* may show an error about that. For now, update the VPS with `deploy/deploy.sh`, see [Try a change on the VPS](#try-a-change-on-the-vps).

From version 1.0.0 on, the VPS looks for a new version every 6 hours and tells you in *Events*. It never installs one by itself. When you press *Update*:

- The dashboard is away for a moment, usually less than a minute, and you sign in again. Projects keep running.
- The VPS tries the new version for about 10 seconds. If it does not work, or the power goes out, the old version and its data come back.
- You have to wait while a project, site, backup or Agent Pool is being worked on.

### Limits

- The dashboard cannot start a VPS that is off. Use `vps-setup.exe start` on the PC.
- Nobody sends an alert when the VPS itself is off or offline.
- The temperature comes from a sensor on the mainboard. Many desktop PCs have none, and then the dashboard shows "–".

## Security

- **Two checks:** the key file of a device, then the password of the person it belongs to. Five wrong passwords in a minute lock the device for a minute, and so do 20 sign-ins. Each person can have 20 sessions and 10 terminals at a time.
- **One open UDP port.** WireGuard does not answer without a valid key. The dashboard listens on no port of the VPS, so apps and containers there cannot reach it either. SSH comes through the tunnel too. A VPS that was installed before 30 December 2026 still has TCP 22 open to your home network. Close it there with `sudo ufw delete allow 22/tcp`.
- **Other programs at `localhost`.** Browsers send the sign-in of the dashboard to every port of `localhost`, not only to 8787. So a program that answers at `http://localhost:3000`, for example out of a Docker container, can read it there and use the dashboard as you, with a terminal, for as long as you are signed in. It has to reach port 8787 of your computer for that, as containers of Docker Desktop can. You do not have to open the program yourself: any website can send your browser to `localhost:3000`. Opening it at `http://127.0.0.1:3000` does not help either, because it can send the browser on to `localhost`. Two things help. Use the dashboard in a browser profile of its own, and open nothing else in that profile. Or sign out of the dashboard before you start a program that you do not trust, and sign in again after it has ended.
- **Shared computers.** `vps-connect` takes both addresses that `localhost` stands for, or none. But while it has no connection to the VPS, another person on the same computer could take the port and show a false sign-in page. Installing then fails with a message. Later, only its log says so. Do not install it on a computer that you share with people you do not trust.
- **Phones use plain HTTP inside the tunnel.** While WireGuard is on, nobody can listen in. While it is off, `http://10.213.77.1` goes to the Wi-Fi that the phone is in. Whoever controls that Wi-Fi can show a false sign-in page, and the browser may keep it and show it again when WireGuard is on. That page could then do all that you can do. Turn on *On-Demand Activation* or *Always-on VPN*, see [Connect a device](#connect-a-device), and never sign in while WireGuard is off. If you did, delete the data of the browser for this address, sign in again and change the password. Computers with `vps-connect` do not have this problem. Only HTTPS inside the tunnel will end it for phones, and that is not there yet.
- **The owner's account is as strong as root.** The user `vps` has `sudo` without a password, and is in the groups `docker` and `incus-admin`. Use a strong password.
- **The agent opens no port on Windows.** Its key does not open the dashboard. It changes one virtual machine, within limits that are set on Windows, even if the VPS is taken over.
- **Updates need a signature.** The VPS refuses a version that is not signed with the release key or that is older than its own. Somebody who takes over the place of the releases can hide a version, but not install one. `vps-setup.exe` itself has no signature: only take it from this repository, or build it yourself.
- **Projects share the Linux kernel with the VPS.** That is a weaker wall than a virtual machine. Do not let strangers run code in a project.
- **Public websites go through Cloudflare Tunnel.** `cloudflared` runs as a user without rights, and cannot reach the VPS or your home network. Somebody who takes over your Cloudflare account can change what visitors see. The connection to your account is in `/var/lib/vps-control/cloudflare.json`, which only the dashboard can read, and in no backup.
- **Sites are built in containers** that are deleted afterwards, and that cannot see the VPS, your network, projects or keys.

## Develop

### Set up a Windows PC

Use **WSL 2 with Ubuntu**. The dashboard is a Linux program: on Windows it compiles, and its tests run without the parts that only Linux has, but it does not work there. Also, the release scripts need a Linux shell. The programs for Windows are built from there too.

```powershell
wsl --install -d Ubuntu
```

Then, inside Ubuntu, install Git, Go 1.27.5 or newer and Node.js 24 or newer, and get the code. Keep it in the Linux home folder: `/mnt/c` is slow.

```sh
git clone https://github.com/nhatprx/vps-controller
cd vps-controller
npm ci
npm run build     # first, because Go embeds web/dist
npm run check     # TypeScript, also of the tests
npm test          # the dashboard, against a stand-in for the server (web/test)
go vet ./...
GOOS=windows go vet ./cmd/vps-setup ./cmd/vps-agent ./cmd/vps-connect
go test ./...
(cd npm && npm test)
```

Tests of the Hyper-V scripts run real PowerShell against a fake Hyper-V. On Linux they are skipped without `pwsh`: install [PowerShell for Linux](https://learn.microsoft.com/powershell/scripting/install/install-ubuntu) to include them. Also run them on Windows, with the PowerShell 5.1 that the programs use: `go test ./internal/agent ./internal/setup`. They take a few minutes, need no administrator rights, and cannot reach a real VPS, because `internal/fakewindows` stops a script that has any command without a fake.

To see the dashboard without a VPS (numbers and projects then show errors):

```sh
go build -o bin/vps-control ./cmd/vps-control
bin/vps-control -data bin/data setup                  # address: 127.0.0.1
bin/vps-control -data bin/data serve
go run ./cmd/vps-connect connect bin/data/first-device.conf --window   # in another one
```

`vps-connect` always uses port 8787. If the one on Windows is running, WSL may not be able to use that port: stop one of them.

To test the real programs with a real browser, run `e2e/run.sh`. It needs Docker, takes about two minutes, and leaves screenshots of every page in `e2e/out/shots`. It has no VPS and no internet: Incus and Cloudflare are stand-ins, and pages about systemd, Docker and Storage only show that these are missing.

The tests of Agent Pool need Linux and Node.js 24, see [agent-pool/README.md](agent-pool/README.md#test-it).

### Try a change on the VPS

`deploy/deploy.sh vps` builds the working tree and installs it over SSH. Data and passwords stay. `vps` is the name from [Connect a device](#connect-a-device), which leads through the tunnel. WSL usually does not see the ports of Windows at `127.0.0.1`, so run `vps-connect` in WSL too, with a key file of its own.

This is also the way to repair a VPS whose dashboard no longer starts. There is no tunnel then, so open SSH to your home network for that time: as root in the Hyper-V window, run `ufw allow 22/tcp`. Then run `deploy/deploy.sh vps@ADDRESS` with the address of the VPS in your home network, and afterwards `ufw delete allow 22/tcp` on the VPS.

There is no automatic way back here, unlike with the *Update* button.

### Release a version

No version is out yet. The workflow *Release* makes one from the version in `package.json`, and only after the owner has approved it. It does nothing until the environment `release` is set up at GitHub: with the owner as the only reviewer, without a way around for administrators, for the branch `main` only, and with the secret `RELEASE_KEY`. The parts for it:

- `internal/release` says what a version consists of: files, and one signed list of them. Versions look like `1.0.0`.
- `vps-release` signs that list and checks it. It takes the secret key from `VPS_RELEASE_KEY`, from `-key FILE`, or from `~/.vps-control/release.key`, one key per line. `go run ./cmd/vps-release check` says which of them this version trusts.
- `npm/` is the launcher `npx @nhatprx/vps-controller`, which will get, check and start the newest programs.

**Whoever has the secret key can install anything on every VPS.** Keep it readable by you alone (`chmod 600`), and a second copy in a safe place. For a new key, run `go run ./cmd/vps-release -key NEW_FILE key` and commit both copies of `release.pub`. Sign with the old and the new key from then on, because computers with an older version only know the old one. If the old key is lost, they need a new installation.

### Code map

| Folder | Content |
|---|---|
| `cmd/` | The programs from the table at the top |
| `internal/server` | The API. Every route names who may use it, see `access.go` |
| `internal/accounts` | People, passwords and access per project |
| `internal/tunnel` | WireGuard and the list of devices |
| `internal/project` | Projects and snapshots, through the API of Incus |
| `internal/cloudflare` | The connection to the Cloudflare account, and the API. `cloudflaretest` in it is a small Cloudflare for tests |
| `internal/domains`, `internal/dyndns` | Domain names, Auto-update IP |
| `internal/sites` | Static sites: watching, building, serving |
| `internal/storage` | S3 storage, through Garage |
| `internal/backups` | Schedule, and copies outside the VPS with restic |
| `internal/pool` | Agent Pool on and off, and the way to it |
| `internal/deploykey` | Reads repositories at GitHub |
| `internal/update` | Updates the VPS, and goes back when they fail |
| `internal/usernet` | A network card for a VPS on Linux and macOS that needs no rights. Not used yet |
| `internal/release` | What a version consists of, its signed list, and how to get it from GitHub |
| `cmd/vps-setup` | `commands.go` has the commands, `remove.go` the removal, `traces_windows.go` the list of what may be there, and `delete_windows.go` deletes files with administrator rights without following links |
| `internal/setup` | The parts of the installer that do not need Windows: disk image, first start, `setup.ps1` |
| `internal/fakewindows`, `internal/unixtest` | Let tests run the PowerShell scripts without touching Windows, and tests of the programs on the VPS run on Windows too |
| `internal/terminal`, `internal/elevate` | The look of the programs in a terminal window, and administrator rights for them |
| `internal/agent`, `internal/host` | Both ends of the conversation with the Windows host |
| `internal/system`, `internal/disk`, `internal/monitor` | Reading and controlling Linux, its disk, alerts |
| `internal/store`, `internal/config` | History, events and settings in SQLite, and the few values that must be there before |
| `agent-pool/` | Agent Pool, with a README of its own. Nothing else needs this folder |
| `web/` | The dashboard in React, Vite and Tailwind |
| `e2e/` | The test with a real browser |
| `npm/` | The package at npm: gets, checks and starts the newest programs. Not published yet |
| `deploy/` | `install.sh` and the systemd units for the VPS, and the scripts that build the installer and update a VPS |

### Rules worth knowing

- **What `deploy/install.sh` installs must be in `systemFiles`** in `internal/update/apply.go`. Otherwise an update that fails cannot be undone completely. Name systemd units `vps-control*`.
- `install.sh` runs on new and on existing VPSs. It has to work when it runs twice.
- The health check in `internal/update/health.go` is a contract between versions: older dashboards ask newer ones.
- `cloudflared`, Garage and restic are pinned by version and SHA-256 in `install.sh`. For Go: `go get -u ./... && go mod tidy`.
- `internal/release` and `cmd/vps-release` use only the standard library, so that no code of others runs next to the key.
- `npm/release.pub` is a copy of `internal/release/release.pub`, and `npm/LICENSE` one of `LICENSE`.
- `10.213.76.0/24` is the network between a Linux or macOS computer and its VPS. It must never get into a key file. The port in `tunnel.json` is the one outside; inside the VPS it is always UDP 51820.
- The names in `cmd/vps-setup/traces_windows.go` may get company, but never change: removal finds what older versions left by them.
- PowerShell scripts stay ASCII-only, and get their request as data, never as part of a command.
- To back up another folder, add a `Folder` in `cmd/vps-control/main.go`.
- `.gitattributes` keeps Unix line endings. Scripts with Windows line endings break the VPS.

## Known problems and ideas

**Not tested on real systems yet.** Look here first when something fails:

- Setup on Windows with the choice of the drive and the password of root, and *Remove*. Only an early version was installed on a real PC.
- A real Cloudflare account: signing in, its rights and renewal, the tunnel, and *Disconnect*.
- Copies to Cloudflare R2 or Backblaze B2. They were tested with a local S3 server.
- An update from a real release.
- Signing in to Claude and Codex in Agent Pool on a VPS.

**Known problems:**

- After an update you have to sign in again, because sessions are only in memory.

**Ideas for later:**

- A download of `vps-connect`, together with the key, on the page *Devices*. Today it has to be built for every computer except the Windows host.
- A list of files in *Storage*.
- Backups to a second drive in the PC.
- The versions of `vps-connect` and `vps-agent` in the list of devices.
- A code signature for `vps-setup.exe`, so that Windows does not warn.

## Licence

[MIT](LICENSE). Programs and libraries of others that VPS Control uses keep their own licences, also the proxy in [agent-pool/engine](agent-pool/engine/LICENSE). WireGuard is a registered trademark of Jason A. Donenfeld.
