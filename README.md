# Kerness (Windows & Linux)
> Turn your own PC into a private VPS, with a dashboard, instances, websites and backups.
> **Your server. Your hardware. One open port.**

![Windows](https://img.shields.io/badge/Windows%20Pro-0078D4?style=for-the-badge)
![Linux](https://img.shields.io/badge/Linux-FCC624?style=for-the-badge&logo=linux&logoColor=black)
![Ubuntu](https://img.shields.io/badge/Ubuntu-E95420?style=for-the-badge&logo=ubuntu&logoColor=white)
![Go](https://img.shields.io/badge/Go-00ADD8?style=for-the-badge&logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-20232A?style=for-the-badge&logo=react&logoColor=61DAFB)
![WireGuard](https://img.shields.io/badge/WireGuard-88171A?style=for-the-badge&logo=wireguard&logoColor=white)
![Cloudflare](https://img.shields.io/badge/Cloudflare-F38020?style=for-the-badge&logo=cloudflare&logoColor=white)

## Features

- **Instances:** Small Linux machines with their own CPU, memory and disk, apps from GitHub, static sites and functions, all in one list. Docker works in the machines.
- **Deploy by Push:** Choose a repository at GitHub, look at what was found in it, and press Deploy. It works with a Dockerfile, with Compose, or without either. Each push goes live, one click goes back, and PostgreSQL, MySQL and Redis are one click too.
- **Websites:** Static sites built from GitHub, and your own domains through Cloudflare, without an open web port at home.
- **Functions:** Small programs in Node.js or Python that only run while somebody calls them, or by a schedule. At rest they take no memory.
- **Storage & Backups:** Files for your apps like Amazon S3, a snapshot every night, and encrypted copies outside your home.
- **Private by Default:** The dashboard opens through WireGuard, with a key file for each device.
- **Your Own Address:** With a domain at Cloudflare, also at `vps.your-domain.com`: only from addresses that you allow and in browsers that you approve, with a password and a code from your phone.
- **Developers:** They get `dev.your-domain.com`, make instances within the limits that you set, and publish them at `name.your-domain.com`.
- **Several VPSs:** `vps add NAME` makes another one on the same PC, with its own disk, key and password.
- **One Command:** `vps` starts, stops and updates everything, protected by an SSH key on your PC.
- **Agent Pool:** Your own Claude and Codex accounts behind one address. Optional, [read this first](docs/dashboard.md#agent-pool).

## Quick Start

Install once, with [Node.js](https://nodejs.org) 20 or newer:
```bash
npx kerness
```

Then open a new terminal, and from now on use:
```bash
vps                  # everything on one screen
vps start            # turn the VPS on
vps stop             # turn it off
vps update           # get the newest version
vps reset-password   # when you forgot it
```

Needs Windows 10/11 Pro or Linux, 8 GB of memory and 60 GB of free disk space. A Mac works as a [preview](docs/guide.md#what-you-need). A PC with Ubuntu can also [be the VPS itself](docs/guide.md#the-whole-pc-as-the-vps), without a virtual machine.

## How It Works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg">
    <img width="820" alt="You reach the dashboard in the VPS through WireGuard, visitors reach your websites through Cloudflare, and new versions from GitHub are installed only with the right signature. The VPS is a virtual machine on your PC, where the command vps signs its orders with an SSH key." src="docs/images/architecture.svg">
  </picture>
</p>

## Learn More

| Document | About |
|---|---|
| [Guide](docs/guide.md) | Setup, commands, devices, updates |
| [Dashboard](docs/dashboard.md) | Every page explained |
| [Security](SECURITY.md) | What protects the VPS, and the known limits |
| [Contributing](CONTRIBUTING.md) | Build and test the code |

[MIT](LICENSE) © nhatprx
