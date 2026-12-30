# VPS Control

Turns your own PC into the home of a Linux server (a VPS), with a dashboard that you open through an encrypted tunnel.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/overview-dark.png">
  <img alt="The dashboard, with made-up data" src="docs/images/overview-light.png">
</picture>

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg">
  <img alt="Devices reach vps-control in the VPS through WireGuard. The VPS is a virtual machine on your PC, with projects, sites, Storage and Agent Pool. Visitors come through Cloudflare." src="docs/images/architecture.svg">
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
