# VPS Control

VPS Control turns your own PC into the home of a Linux server (a VPS), with a dashboard that you open from your devices through an encrypted tunnel.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/overview-dark.png">
  <img alt="The dashboard: what the VPS and its computer use, charts, and watched websites" src="docs/images/overview-light.png">
</picture>

*The pictures show made-up data.*

## What you get

- **Projects:** small Linux machines with their own CPU, memory and disk. Docker works in them.
- **Websites and domain names:** static sites built from GitHub, and domains for your apps through Cloudflare, without an open web port at home.
- **Storage** for the files of your apps, like Amazon S3.
- **Backups:** snapshots every night, and encrypted copies to a place outside your home.
- **People:** give others access to single projects.
- **Agent Pool:** your own Claude and Codex accounts behind one address. Off until you turn it on. It is for one person, and a provider can end an account because of it: [read this first](docs/dashboard.md#agent-pool).

![The page Projects, with five projects](docs/images/projects.png)

## Quick start

You need **Windows 10 or 11 Pro** with an Intel or AMD processor and a network cable, or **Linux** with systemd. Both need 8 GB of memory, 60 GB of free disk space, and virtualization turned on in the BIOS. [More about this](docs/guide.md#what-you-need)

1. Install [Node.js](https://nodejs.org) 20 or newer.
2. Run this once, in a terminal:

   ```sh
   npx @nhatprx/vps-controller
   ```

3. Agree to administrator rights. Choose a name, a password, and a place for the [spare key](docs/guide.md#ssh-key-and-password). On Windows it may also ask for a drive, and Windows restarts once if Hyper-V is off.

After 5 to 15 minutes, the dashboard is at http://localhost:8787. From then on, open a new terminal and type `vps`.

Always type the whole name: `vps-controller` without `@nhatprx/` is a package of somebody else. Is [Releases](https://github.com/nhatprx/vps-controller/releases) still empty? Then it is not out yet, and this does not work. Trouble? See [Install](docs/guide.md#install).

## The command `vps`

`vps` alone opens a home screen with everything that you can do:

![The home screen in a terminal: the VPS runs, and below it is a list of actions](docs/images/terminal.png)

| Command | Does | Needs |
|---|---|---|
| `vps status` | Shows how everything is | |
| `vps open` | Opens the dashboard | |
| `vps start`, `stop`, `restart` | Turns the VPS on or off | SSH key and password |
| `vps update` | Updates the VPS and the programs on the PC | SSH key |
| `vps reset-password` | Sets a new password for the dashboard | SSH key |
| `vps key` | Saves a spare copy of the SSH key | SSH key |
| `vps autostart on` | Starts the VPS with the PC. At first this is off | SSH key |
| `vps uninstall` | Removes everything, **with all data of the VPS**. Asks first | |

The SSH key is hidden on the PC, and the commands find it by themselves. `vps help` shows the rest, and so does [the guide](docs/guide.md#commands).

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg">
  <img alt="Devices reach vps-control in the VPS through WireGuard. The VPS is a virtual machine on your PC, with projects, sites, Storage and Agent Pool. Visitors come through Cloudflare." src="docs/images/architecture.svg">
</picture>

The VPS is a virtual machine with Ubuntu, in Hyper-V on Windows or KVM on Linux. In it, `vps-control` is the dashboard and one end of the WireGuard tunnel. Your devices come in through that tunnel, each with a key file of its own. Visitors of your websites come through Cloudflare, to which the VPS opens a tunnel itself. On the PC, the command `vps` signs its orders with the SSH key, and the service VPS Agent passes them on and sets the CPU and memory of the VPS. New versions come from GitHub, and are installed only with the right signature.

To change the picture, open [architecture.excalidraw](docs/architecture.excalidraw) at [excalidraw.com](https://excalidraw.com). [docs/code.md](docs/code.md) says more about the code.

## How safe is it?

- **One open port,** UDP 51820, which does not answer without a valid key. The dashboard also asks for a password.
- **The PC is trusted.** Its administrator, or whoever has the spare key and those rights, can set a new password.
- **Projects share one Linux kernel.** That is a weaker wall than a virtual machine, so do not let strangers run code in one.
- **On phones, never sign in while WireGuard is off.** Somebody in the same Wi-Fi could show you a false page.
- **Updates are signed, by one person.** Whoever takes over the owner's GitHub account can release one too.
- **It is young.** Automatic tests check it, but [some things have never been tried for real](docs/guide.md#not-tried-yet).

[SECURITY.md](SECURITY.md) has the details, the known limits, and how to report a problem in private.

## More

- [Guide](docs/guide.md): [connect a device](docs/guide.md#connect-a-device), [updates](docs/guide.md#updates), [temperature of the CPU](docs/guide.md#temperature-of-the-cpu), [logs](docs/guide.md#operate-the-vps)
- [Forgot the password of the dashboard?](docs/guide.md#forgot-the-password-of-the-dashboard)
- [The dashboard](docs/dashboard.md), page by page
- [Open an issue](https://github.com/nhatprx/vps-controller/issues), without keys, passwords or your addresses
- [CONTRIBUTING.md](CONTRIBUTING.md) to change the code, and [docs/release.md](docs/release.md) about releases

## Licence

[MIT](LICENSE). Programs and libraries of others keep their own licences, see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The architecture pictures contain parts of the font [Excalifont](https://plus.excalidraw.com/excalifont), (c) 2024 Excalidraw, under the [OFL 1.1](https://openfontlicense.org). WireGuard is a registered trademark of Jason A. Donenfeld. VPS Control is not made or endorsed by him, nor by Anthropic, OpenAI, Cloudflare or the others named here.
