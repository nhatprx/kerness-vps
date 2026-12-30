# VPS Control

Turns your own PC into the home of a Linux server (a VPS), with a dashboard that you open through an encrypted tunnel.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg">
  <img alt="You reach the dashboard in the VPS through WireGuard, visitors reach your websites through Cloudflare, and new versions from GitHub are installed only with the right signature. The VPS is a virtual machine on your PC, where the command vps signs its orders with an SSH key." src="docs/images/architecture.svg">
</picture>

- **The VPS** is a virtual machine with Ubuntu on your PC. It runs your projects, websites and files.
- **You** open its dashboard through WireGuard, the only open port. Each device has a key file of its own.
- **Visitors** of your websites come through Cloudflare, so your home needs no open web port.
- **The command `vps`** on the PC turns the VPS on and off, updates it, and sets a new password.

## Install

On Windows 10 or 11 Pro, or Linux, with [Node.js](https://nodejs.org) 20 or newer:

```sh
npx @nhatprx/vps-controller
```

Afterwards, open a new terminal and type `vps`.

[Guide](docs/guide.md) · [Dashboard](docs/dashboard.md) · [Security](SECURITY.md) · [Develop](CONTRIBUTING.md) · [MIT licence](LICENSE)
