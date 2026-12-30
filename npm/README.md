# VPS Control

Your own Linux server with a dashboard, on your own computer. More about it: [nhatprx/vps-controller](https://github.com/nhatprx/vps-controller).

```sh
npx @nhatprx/vps-controller
```

This installs a VPS on this computer. From then on you type `vps` there, for example `vps start`, and do not need this package any more. `vps help` lists the commands, and [the guide](https://github.com/nhatprx/vps-controller/blob/main/docs/guide.md#ssh-key-and-password) says which of them need the SSH key of that computer and your password. On another computer it opens the dashboard of that VPS.

It needs [Node.js](https://nodejs.org) 20 or newer. Always type the whole name: `vps-controller` without `@nhatprx/` is a package of somebody else.

If PowerShell on Windows answers *running scripts is disabled on this system*, type `npx.cmd` instead of `npx`, or use the Command Prompt.

## Commands

| Command | Does |
|---|---|
| `npx @nhatprx/vps-controller` | Installs a VPS. If there is one, it asks what to do |
| `npx @nhatprx/vps-controller connect KEY_FILE.conf` | Opens the dashboard of a VPS on another computer |
| `npx @nhatprx/vps-controller disconnect` | Ends that, and deletes its files on this computer |
| `npx @nhatprx/vps-controller help` | Shows all commands |

All commands of `vps` also work here, for example when `vps` is not found.

Do not use `sudo`. The program asks for administrator rights when it needs them.

## What this package does

It is only a small launcher, without code of others. At each start it:

1. gets the list of the newest [release](https://github.com/nhatprx/vps-controller/releases) at GitHub, and checks its signature with the key in this package (`release.pub`),
2. downloads the program for your computer, unless it is already here, and compares it with the signed list,
3. starts it in the same window.

So there is always the newest version, and nothing to update here. A changed file, or a version older than the last one on your computer, is refused. Without a connection it starts the version of the last time.

The programs look by themselves, too: an older version does not replace a newer one that is installed, and names both. If you want the older one, add `--older`, for example to `update`.

The signature protects you from files that somebody exchanged. It does not protect you from somebody who takes over the GitHub account of the owner, because new versions are signed there.

The programs are kept in this folder:

| System | Folder |
|---|---|
| Windows | `%LOCALAPPDATA%\VPS Control` |
| macOS | `~/Library/Caches/vps-controller` |
| Linux | `~/.cache/vps-controller`, or `vps-controller` in `$XDG_CACHE_HOME` |

`uninstall` and `disconnect` delete it, too. What stays then is the copy of this launcher that npm keeps. `npm cache npx ls` shows it with its key, and `npm cache npx rm KEY` deletes it.

Behind a proxy, set `HTTPS_PROXY` and `NODE_USE_ENV_PROXY=1`. This needs Node.js 24 or newer.

## Without Node.js

Download the file that begins with `vps-setup` for your computer from the [releases](https://github.com/nhatprx/vps-controller/releases/latest) and start it. Nothing checks its signature then.

## Licence

[MIT](LICENSE)
