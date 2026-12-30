# Agent Pool

Your Claude and Codex accounts behind one address. It spreads the work over them, moves on when one runs out of quota, and shows how much is left. Your devices each get a key of their own.

This folder is a part of [VPS Control](../README.md), which installs it, runs it and shows it in its menu. Here is what you need to work on it.

**For one person.** It is made for the accounts and the devices of one person. The terms of Anthropic and OpenAI apply to every account in it, and sharing a personal subscription with other people breaks them.

## How it runs

```
your browser ── dashboard ── page.sock ──┐
                                         ├─ src/server ── starts ── engine (127.0.0.1:3466) ── Anthropic, OpenAI
your devices ── dashboard ── share.sock ─┘                               │
                or Cloudflare                       programs in the VPS ─┘
```

- `src/server` serves the page and decides what gets in from devices. It uses no package.
- `src/ui` is the page: plain HTML, styles and modules, with no build step.
- `engine` is the proxy itself, [teamclaude](https://github.com/KarpelesLab/teamclaude) with [some changes](engine/UPSTREAM.md).

The service starts it with these variables:

| Variable | |
|---|---|
| `AP_HOSTED=1` | Run on a server. Without it, it behaves like the app it comes from |
| `AP_PAGE_SOCKET` | The page. **Whoever can open this file can do everything**, so only the dashboard may (mode 0660) |
| `AP_SHARE_SOCKET` | For devices. Every program may open it (mode 0666); what counts is the key of a device |
| `AP_DATA_DIR` | Accounts, keys and settings. The tokens in it are as good as the accounts |
| `TC_PORT` | The port of the proxy, 3466 if not given. It also asks everybody for a key |

`src/server/hosted.mjs` lists what is allowed on a server and what is switched off there. A route that is on neither list is closed.

The key of a device or a project is only for requests to a model: `engine/src/model-requests.js` is the list, and both `src/server` and the engine ask it. Everything else at Anthropic and OpenAI, such as files, batches, the profile and Remote Control, answers 404, and an address that is written in an odd way 400. When a new version of Claude Code or Codex needs another address, add it there, and only after a look at what it can show or change with the accounts of the owner.

## Try it

With Node 24, in this folder:

```sh
npm run demo    # the page with made-up accounts, on http://127.0.0.1:4747
```

## Test it

The tests need Linux, Node 24, `git`, `ps`, `python3` and `unzip`. They run on what a release holds, so put that together first. From the root of the repository:

```sh
npm ci
agent-pool/stage.sh /tmp/pool 1.2.3
cp -R agent-pool/test /tmp/pool/
cd /tmp/pool && npm test
```

They reach nobody outside: Anthropic, OpenAI, Cloudflare and Telegram are stand-ins.

## Where it comes from

It is a copy, and [UPSTREAM.md](UPSTREAM.md) says of what, what is different, and how later changes are brought over. Mark a change in the copied code with `VPS Control:`.
