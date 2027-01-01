# Guide

Everything about installing and operating VPS Control. [The dashboard](dashboard.md) explains its pages, and [the README](../README.md) is the short version.

- [What you need](#what-you-need)
- [Install](#install)
- [The whole PC as the VPS](#the-whole-pc-as-the-vps)
- [Commands](#commands)
- [More than one VPS](#more-than-one-vps)
- [SSH key and password](#ssh-key-and-password)
- [Temperature of the CPU](#temperature-of-the-cpu)
- [Connect a device](#connect-a-device)
- [First steps in the dashboard](#first-steps-in-the-dashboard)
- [Without a domain](#without-a-domain)
- [Updates](#updates)
- [Operate the VPS](#operate-the-vps)
- [Forgot the password of the dashboard?](#forgot-the-password-of-the-dashboard)
- [Security](#security)
- [Not tried yet](#not-tried-yet)

## What you need

| Your computer | Needs |
|---|---|
| **Windows** 10 or 11 Pro, with an Intel or AMD processor | A network cable to your router. Setup turns on Hyper-V, a part of Windows |
| **Linux** with systemd | QEMU 7.2 or newer. Setup installs it with `apt` or `dnf`. Wi-Fi is fine |
| **Mac** with macOS 14 or newer, as a **preview** | Setup downloads [vfkit](https://github.com/crc-org/vfkit), which runs the VPS. Wi-Fi is fine |

All need 8 GB of memory and 60 GB of free disk space. Windows and Linux also need virtualization turned on in the BIOS (Intel VT-x or AMD SVM). On Windows the space has to be on a built-in drive.

The VPS is a virtual machine there, and you go on using the PC as before. A PC that is only a server can also be [the VPS itself](#the-whole-pc-as-the-vps): that needs Ubuntu 24.04 or newer, 4 GB of memory, 25 GB of free disk space and a USB stick, and no virtualization.

**The preview for a Mac:** nobody has tried it on a real Mac yet, only automatic tests. Do not keep the only copy of something there. The VPS keeps the Mac awake while it is plugged in. On its battery or with the lid closed, both can sleep. With FileVault, a VPS that starts with the Mac waits until somebody has signed in.

These **cannot** be the home of a VPS: Windows Home, Windows on Arm (setup refuses it), Linux inside Windows (WSL), and a Mac that is a virtual machine itself. Every Mac can open the dashboard of a VPS on another computer.

## Install

1. Install [Node.js](https://nodejs.org) 20 or newer.
2. Open a terminal and run:

   ```sh
   npx kerness
   ```

3. Agree when it asks for administrator rights, and answer the questions. The first one is how this PC runs the VPS: press Enter for a virtual machine. Then come a name, a password, and where to save the [spare key](#ssh-key-and-password). On Windows, setup first asks for the drive if more than one fits. The password has at least 10 characters. It is for the dashboard, and `root` in the VPS gets the same one. Write it down.
4. Windows restarts once to turn on Hyper-V. Sign in again, and setup goes on by itself.

Installing the software takes 5 to 15 minutes. Then press Enter, and the dashboard opens at http://localhost:8787. From now on, use the command `vps` in a new terminal, not `npx`. On a Linux server without a desktop, setup puts a key file called `vps-key.conf` into your home folder instead: [connect another computer](#connect-a-device) with it.

- PowerShell says that *running scripts is disabled*? Type `npx.cmd` instead of `npx`.
- On Linux, do not put `sudo` in front. Setup asks for your password when it needs it.
- The programs have no paid code signature. If Windows warns about an unknown program, choose *More info*, *Run anyway*. *Smart App Control*, if it is on, blocks them.
- Without Node.js: download the file that begins with `vps-setup` for your system from [Releases](https://github.com/nhatprx/kerness-vps/releases/latest) and start it. Nothing checks its signature then.
- Was setup cut off? Run the same command again. It offers to continue, or to remove everything.
- Setup says that it did not make a folder called *VPS Control*? Somebody else may have put it there. Look into it, then rename or delete it, and try again. Do not delete it when it has the disk of a VPS that you still need.
- Does another program on a Linux computer or a Mac use UDP port 51820? Choose another port: `npx kerness add --port 51821`

## The whole PC as the VPS

For a PC that is only a server. Install [Ubuntu](https://ubuntu.com/download) 24.04 or newer on it first, Server or Desktop. Then run `npx kerness` there, and choose **The whole PC is the VPS** in the first question. On Windows, macOS and other systems setup says why it cannot be chosen.

1. Setup looks whether everything fits. Until you press Enter on the last page, it changes nothing in Ubuntu.
2. Choose the password of the dashboard. The passwords of Ubuntu stay as they are.
3. Setup makes the [SSH key](#ssh-key-and-password), and shows in which file it is and its fingerprint. Never what is in it.
4. **Plug in a USB stick for the spare key.** This step cannot be left out: when the key on the disk is lost, only the stick can stop the VPS or set a new password. Setup writes one file, reads it back and compares it. What is on the stick stays. A folder is only accepted on another drive than the one of Ubuntu.
5. With a desktop, the dashboard opens at http://localhost:8787. Without one, take `vps-key.conf` from your home folder to [another computer](#connect-a-device), or make a key for your phone there.

| What | How it is on such a PC |
|---|---|
| Ubuntu, your files, your programs | Stay, and you can go on using them |
| New programs | Incus and ZFS, if they are not there. Setup does not install Docker and does not turn on a firewall. If `ufw` is on, it gets a rule for UDP port 51820 |
| `vps stop` | Stops the dashboard, the instances, the websites and the storage. The PC stays on. `vps start` brings back what ran |
| A restart of the PC | The VPS comes back if it ran before. So there is nothing to choose with `vps autostart` |
| Sleep | The PC does not go to sleep while the VPS runs |
| *Settings*, *VPS resources* | Shows this PC. There is no CPU or memory to change |
| `vps delete`, `vps console` | Are only for a virtual machine. Use `vps uninstall`, and the terminal of the PC |
| `vps uninstall` | Removes what VPS Control made, **with all instances**, after you type `delete`. Ubuntu and your files stay, and so do other machines in Incus and other ZFS pools |

- Type `vps stop` and `vps uninstall` on the PC itself or over SSH, not in *Terminal* of the dashboard: that would end in the middle.
- Setup only removes programs that it installed and that nothing else needs. When you use Incus or ZFS yourself, or another program needs a part of them, they stay, and `uninstall` names them.
- A PC is the VPS itself, or it has [VPSs in virtual machines](#more-than-one-vps), never both. So `vps add NAME` says no here. To change from one to the other, copy your data out, run `vps uninstall`, and start again.
- Setup says no when Incus or ZFS already has a storage called `projects`, or when another program, such as WireGuard, uses UDP port 51820.
- When MySQL from Ubuntu is installed on this PC, its AppArmor profile also counts in the instances, and a MySQL there may not start. PostgreSQL works.
- **The dashboard has all rights on this PC.** Read [Security](#security) before you put it on a PC with other things on it.

## Commands

![The home screen of the command vps: the VPS runs, and below it is a list of actions](images/terminal.png)

After the installation, open a new terminal and write each one after `vps`, for example `vps status`.

`vps` alone opens a home screen: it shows the VPS and a list of actions. Choose with the arrow keys and Enter, and close it with Q. Every action there is one of these commands.

| Command | Does |
|---|---|
| `status` | Shows how everything is |
| `start`, `stop`, `restart` | Turns the VPS on, shuts it down, or both. Needs the SSH key and the password of the dashboard |
| `reset-password` | Sets a new password for the dashboard, when you have forgotten it |
| `key` | Saves a [spare copy of the SSH key](#ssh-key-and-password) |
| `autostart on`, `autostart off` | Lets the VPS start together with the computer, or not. At first it does not: after a power cut, your websites stay away until you run `vps start`. `autostart` alone shows how it is |
| `open` | Opens the dashboard |
| `console` | Opens the screen of the VPS, for when the dashboard is broken. On Linux and macOS, Ctrl+] leaves it |
| `connect KEY_FILE.conf` | Opens the dashboard of a VPS on another computer |
| `disconnect` | Undoes `connect`, and deletes the keys on this computer |
| `update` | Brings the VPS, and then the programs on this computer, to the newest version. `update --older` [repairs the programs](#updates) |
| `temperature on`, `temperature off` | Only on Windows: shows the [temperature of the CPU](#temperature-of-the-cpu) in the dashboard, or stops that |
| `uninstall --check` | Shows what is on this computer, and changes nothing |
| `delete` | Deletes the VPS **with all of its data**, and keeps the programs |
| `uninstall` | Removes everything, **with all data of the VPS** |
| `add` | Makes a VPS, when there is none. `add NAME` makes [one more](#more-than-one-vps). `--port N` takes another UDP port, only on Linux and macOS |
| `help`, `version` | Shows all commands, or the version |

On a computer without a VPS there is no `vps`. Write the command after `npx kerness` there. This also works on the computer of the VPS, when `vps` is not found:

- On Windows, open a new terminal. If that is not enough, sign out and in again. This can be so after an update that you started in the dashboard.
- Setup never replaces another program called `vps`. It tells you where that is, and how to start this one.

You have to type `delete` before anything is deleted. Then you are asked for the password of the dashboard, so that the VPS can take back its domains and its tunnel at Cloudflare. Press Enter to leave them there.

## More than one VPS

`vps add web` makes one more VPS with the name `web`, next to the first one. It has a dashboard, a password, an SSH key and data of its own.

- It has 2 vCPU, 4 GB of memory and up to 40 GB of disk.
- The computer needs 8 GB of memory for each VPS, so 16 GB for two. On Linux and macOS, the first one may then get less than before.
- `vps open web` shows its dashboard at http://localhost:8787, and `vps open vps` goes back to the first one.
- `start`, `stop`, `restart`, `reset-password`, `key`, `update`, `console` and `delete` take the name as well, for example `vps stop web`. Without a name, they ask which one you mean. Each VPS has the password of its own dashboard.
- Its spare key is the file `vps-spare-key-web.txt`. All of them fit on one USB stick.
- For access from outside, each VPS needs a UDP port of its own in the router. Setup says which one at the end.
- `autostart` is for all of them together, and `uninstall` removes **all** of them.

## SSH key and password

The computer that runs the VPS has a hidden SSH key, and the VPS obeys only that one. No SSH port is opened for it. The commands look for the key first, and say `SSH key detected` and in which file. Only administrators can open it, and a copy of it is of no use on another Windows computer.

| To | You need |
|---|---|
| `start`, `stop`, `restart` | The key and the password of the dashboard |
| `reset-password`, `update`, `autostart on` or `off`, `key` | The key |
| `status`, `open`, `help`, `delete`, `uninstall` | No key |

After five wrong passwords you wait a minute, and longer after each further one, up to 15 minutes. The password is checked on the computer, also while the VPS is off. An administrator of that computer can still turn the VPS off with Hyper-V Manager, or with the tools of Linux.

**The spare copy** is a file called `vps-spare-key.txt`. Setup asks where to save it, and `vps key` saves another one. A USB stick that you put away is best. When the hidden key is lost, put the file into the top folder of a drive (on Linux also: the folder that you are in), and run the command again. **It is a normal private key without a password of its own:** whoever has it, and is administrator of that computer, can set a new password for your VPS. It is only for a lost key. It does not bring a VPS back after Windows was installed again.

At the end, `uninstall` says what you have to look at yourself, such as the port in your router and copies outside the VPS. On Windows, *Settings*, *Apps*, *VPS Control* does the same. Windows can still have something of VPS Control open, and then deletes it when it starts again: choose *Restart*, not *Shut down*. For the profile of its service account, one small task stays for that, and removes itself.

## Temperature of the CPU

Linux tells it by itself. Windows shows it only to a kernel driver, which can do everything on a PC, so it is off until you type `temperature on`. After you agree, this downloads and installs [PawnIO](https://pawnio.eu), a driver made by others under a licence of its own. It is not a part of VPS Control. `temperature off` and `uninstall` remove it again, unless it was on the PC before. Once VPS Control has installed it, other programs for sensors may use it too, and would then miss it.

It works with processors of Intel, and of AMD since Ryzen. Without a word behind it, `temperature` shows how it is.

## Connect a device

Every device needs a key file of its own. In the dashboard, open *Devices*, choose *Add device*, and download the file. It is shown only once. Take it to the device, for example with a USB stick, and delete the other copies. Treat it like the key of your house: never send it in a chat.

**Windows, macOS, Linux:** with Node.js there, run

```sh
npx kerness connect MY-LAPTOP.conf
```

and open http://localhost:8787. The connection stays in the background and keeps itself up to date. With `--window` at the end, it lasts only until you close the window.

On Linux it runs while you are signed in. To keep it running on a server, use `loginctl enable-linger`.

**Phones and tablets:** install the [WireGuard](https://www.wireguard.com/install/) app, import the key file, turn the tunnel on, and open `http://10.213.77.1`. Read [Security](#security) about phones first.

**Away from home,** do this before you make key files, because the address is written into them:

1. Your internet provider has to give you a public IP address. If your router shows one between `100.64.x.x` and `100.127.x.x`, ask them to change it.
2. In the router, forward **UDP port 51820** (or the one that you chose with `--port`), and always give the target the same address. With Windows, the target is the VPS, which has an address of its own in your network. With Linux, it is the computer. Setup shows the address at the end.
3. Connect [Cloudflare](dashboard.md#cloudflare), and turn on *Auto-update IP* on the page *Devices*. Or enter your public IP address there under *VPS address*, or a name of another DDNS service.

Computers learn a new address by themselves. In the WireGuard app you change the line `Endpoint` by hand.

**SSH** needs no open port either. While a computer is connected, the SSH server of the VPS is at `127.0.0.1`, port `8722`, for the user `vps`. It accepts no key yet: open *Terminal* in the dashboard, and add your public key to `~/.ssh/authorized_keys`.

## First steps in the dashboard

[The dashboard](dashboard.md) explains the pages. A new VPS first offers to [give itself an address](dashboard.md#the-dashboard-on-the-internet), such as `vps.example.com`. That can wait, and it is optional: see [Without a domain](#without-a-domain). Do these two things soon:

- **Copies outside the VPS** (*Backups*, *Outside the VPS*). Snapshots are on the same disk as the VPS, so they do not help when that disk dies. Keep the password of the copies somewhere else.
- **Alerts** (*Settings*). Enter a Telegram bot, and the VPS writes to you when something is wrong. Nobody tells you when the VPS itself is off.

**Agent Pool is for one person:** for your own accounts and devices. The terms of [Anthropic](https://code.claude.com/docs/en/legal-and-compliance) and [OpenAI](https://openai.com/policies/row-terms-of-use/) apply to every account in it, and sharing an account breaks them. A provider can end an account because of Agent Pool. [Read this](dashboard.md#agent-pool) before you turn it on.

## Without a domain

Cloudflare and a domain are optional. Without them, the VPS works on your connected devices: instances, apps from GitHub, databases, static sites, functions, Storage, backups, alerts and Agent Pool. Only what others should open on the internet needs a domain.

**To see your apps and static sites,** use a computer that is connected with `connect`, and open the dashboard at http://localhost:8787:

- *Open in browser*, in the menu of a running instance and on its page, opens a port of the instance.
- *Open preview*, in the menu of a static site, opens it.

Both are only for the owner. They do not work on a phone or tablet with the WireGuard app.

**What does not work without a domain:**

| What | Instead |
|---|---|
| Others open your instances. *Publish* and *Domains* need Cloudflare | Nothing. Only you see them, as above |
| `dev.example.com`, where developers sign in without a key file | Give each of their devices a [key file](#connect-a-device). They can manage their instances with it, but not open the apps in a browser |
| The dashboard without a key file, at `vps.example.com`, in browsers that you approve | A connected device |
| *Auto-update IP*, which writes a new IP address of your home to Cloudflare | Under *Devices*, *VPS address*, type your public IP address, or a name of another DDNS service that your router keeps up to date. You need this only away from home |
| Signed links of Storage, with which a browser uploads or downloads | Let your app send and receive the files itself |
| Programs that use Agent Pool on a device without `connect` | Run them on a connected computer, in the terminal of the VPS or in an instance |

**A domain can come later.** [Connect Cloudflare](dashboard.md#cloudflare) and choose the main domain. Instances, devices and people stay as they are. What you have made stays private until you press *Publish*.

## Updates

The VPS looks for a new version every 6 hours, and never installs one by itself. When you press *Update* under *Settings*:

- The dashboard is away for a moment, and you sign in again. Instances keep running.
- If the new version does not work, or the power goes out, the old one comes back with its data.
- Afterwards the VPS asks the computer that it runs on to update its programs too. They also go back when that fails.

On the computer that runs the VPS, `vps update` does the same without the dashboard, and needs the SSH key. While the VPS is off, it only updates the programs of the computer.

**From 1.0.0 to 1.0.1:** press *Update* under *Settings*. After that:

- The VPS no longer starts together with the computer. If you want that, run `vps autostart on`.
- *Restart* and *Shut down* are gone from the dashboard. Use `vps restart` and `vps stop`.
- `vps` is new. It may need a new terminal, or signing out and in again.
- Save a spare key with `vps key`.

An older version does not replace a newer one: `add`, `update` and `connect` change nothing then, and name both. If you want the older one, add `--older`.

**To repair the programs on the computer,** run `vps update --older`. It installs exactly the version that this computer has. `vps update` alone changes nothing when everything is up to date.

**There is no update from a version before 1.0.0.** Copy your data out of the old VPS, run `uninstall` with that old version, and install again. On Windows, a newer version does not touch the folders of these versions.

## Operate the VPS

| To | Do this |
|---|---|
| See the log of the dashboard | In the terminal of the VPS: `sudo journalctl -u vps-control -n 50` |
| See the log of an update of the VPS | There too: `sudo journalctl -u "vps-control-update@*" -u vps-control-recover` |
| See the log of the installation in the VPS | `/var/log/vps-setup.log` |
| See the logs on a Windows host, as administrator | `C:\Program Files\VPS Agent\agent.log`, and for updates `C:\Program Files\VPS Control\update\update.log` |
| See the logs on a Linux host | `sudo journalctl -u vps-agent -u vps-machine@vps -u vps-host-update` |
| See the logs when the whole PC is the VPS | `sudo journalctl -u "vps-*"` |
| See the log of a device that connects | Windows: `%APPDATA%\VPS Control\vps-connect.log`. macOS: `~/Library/Application Support/VPS Control/vps-connect.log`. Linux: `journalctl --user -u vps-connect` |

### Forgot the password of the dashboard?

Run `vps reset-password` on the computer that runs the VPS. It needs the SSH key, not the old password. A VPS that is off is turned on for it, and off again. Everybody who is signed in has to sign in again. `root` in the console keeps the password that it had.

**Lost the key too, and the spare one?** Then `start`, `stop` and `reset-password` do not work. While the VPS runs, `vps console` still does: sign in as `root`. When the whole PC is the VPS, use its own terminal and `sudo -i`, and the account that `ls -ld /var/lib/vps-control` shows if it is not `vps`. Then:

```sh
su - vps
sudo systemctl stop vps-control
vps-control setup
sudo systemctl start vps-control
```

`setup` also asks for the address of the VPS. Press Enter if it shows one. Otherwise type the first address that `hostname -I` shows.

## Security

- **The computer that runs the VPS is trusted.** Its administrator has the SSH key, and can set a new password with it. So guard that computer and the spare key like the password.
- **When the whole PC is the VPS,** there is no wall between them: whoever takes over the dashboard has the whole PC, with all files on it, the SSH key and what is in Docker or Incus. Use this way only for a PC that has no other job. In a virtual machine, your PC stays apart.
- **Two locks:** the key file of a device, and the password of its person. The owner of the dashboard can do everything on the VPS, so use a strong password. *Sign out* ends every session on that device.
- **One open port,** UDP 51820, which does not answer without a valid key.
- **Phones use plain HTTP inside the tunnel.** Never sign in while WireGuard is off: whoever controls the Wi-Fi could show you a false page and get your password. Turn on *On-Demand Activation* (iPhone, iPad) or *Always-on VPN* (Android, with *Block connections without VPN* off).
- **Instances are separated, but not as strongly as real virtual machines.** Do not let strangers run code in one.
- **Only the owner of this repository can release a version,** and every program checks the owner's signature before an update. So whoever takes over the owner's GitHub account can release one too.

[SECURITY.md](../SECURITY.md) has the details, the known limits, and how to **report a security problem in private**.

**Outside services:** npm and GitHub for the programs and their updates, and the makers of Ubuntu, Incus and the other parts for downloads. PawnIO comes from GitHub, only when you turn the temperature on. Cloudflare, Telegram, a bucket for backups, Anthropic and OpenAI only when you set them up.

## Not tried yet

There are automatic tests, but nobody has tried these things for real. Look here first when something fails.

- **The whole PC as the VPS:** on a real PC, with a real USB stick and with a desktop.
- **Windows:** setup of this version on a real PC. Only early versions were installed on one. Removing an early version from it worked completely.
- **The temperature of the CPU** on Windows, with the real driver.
- **Linux:** setup on a real computer, Fedora and other systems with SELinux, and Linux on Arm.
- **macOS:** everything on a real Mac, a VPS on it and `connect`. There were only automatic tests, on computers of GitHub and with a pretended Mac.
- **Several VPSs** on one real computer, with any system.
- **The SSH key, the spare key and `vps reset-password`** on a real PC, and going from 1.0.0 to 1.0.1.
- **Updates** from a real release, of the VPS and of the programs around it.
- **Cloudflare:** *Connect with Cloudflare* with one click. An API token, the tunnel, the address of the owner and *Disconnect* worked with a real account.
- **The code from the phone** with a real app. The tests make the codes themselves.
- **Copies** to Cloudflare R2 or Backblaze B2. They were tested with a small S3 server.
- **Agent Pool** with real accounts of Claude and Codex on a VPS.
- **Functions** on a VPS with little memory, and with many people who have some.
- **Phones,** and access from outside through a real router.

## Names and pictures

VPS Control is not made or endorsed by Jason A. Donenfeld, who owns the trademark WireGuard, nor by Anthropic, OpenAI, Cloudflare or the others named here. The pictures show made-up data. To change the [picture of the architecture](images/architecture.svg), open [architecture.excalidraw](architecture.excalidraw) at [excalidraw.com](https://excalidraw.com). It contains parts of the font [Excalifont](https://plus.excalidraw.com/excalifont), (c) 2024 Excalidraw, under the [OFL 1.1](https://openfontlicense.org). Programs and libraries of others keep their own licences, see [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
