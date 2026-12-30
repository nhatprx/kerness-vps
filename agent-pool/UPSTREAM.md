# Where this comes from

This folder is a copy of Agent Pool, a desktop app by the same author whose repository is private. `sync.sh` brings later changes over, and reads these lines:

```
commit: 40880f796cfd6cdcca8ad39899db00f1f509eb54
version: 0.4.1
take: src/server src/ui engine/src engine/package.json engine/LICENSE engine/UPSTREAM.md package.json test
leave: test/desktop-update* test/editor-helper* test/editor-program-windows* test/editor-pipe-windows* test/windows-launcher* test/telegram-editors-windows* test/support/stand-in.cs
```

Left out: the desktop app (Electron), the launcher for Windows, the extension for editors and their tests, the images, and the documents and tools of that repository. `engine/` is itself a copy, see [engine/UPSTREAM.md](engine/UPSTREAM.md).

## What is different here

Whole folders are copied, and what a server has no use for is switched off with `AP_HOSTED=1` instead of cut out. That keeps later changes easy to bring over. Without that variable the copy does what the app does. The changes in the code are marked with `VPS Control:`.

| File | Change |
|---|---|
| `src/ui/css/theme.css`, `src/server/{command-policy,proxy-process,server}.mjs`, `src/ui/html/add-account.html`, `src/ui/js/overview/header.mjs` | Words about other programs of the author's computer |
| `package.json` | No Electron, no address of the repository |
| `assets/logo.svg` | Drawn anew |
| `src/server/hosted.mjs` (new), `environment.mjs` | `AP_HOSTED`, the two sockets, which routes are allowed, and keeping the proxy on |
| `src/server/server.mjs`, `http-server.mjs` | The page on its socket, no route that is switched off, `hosted.mjs` looks after the proxy |
| `src/server/{remote,remote-gateway}.mjs`, `api/remote.mjs` | The way in for devices is a socket that is always there and takes only their keys. `POST /api/remote/address` says the name it has |
| `engine/src/model-requests.js` (new), `src/server/{gateway-headers,remote-gateway}.mjs`, `engine/src/{server,mitm,classification-path}.js` | The key of a device is only for requests to a model. **The original needs this too** |
| `src/server/remote-devices.mjs` | The proxy is told of a change with the pool's key. **The original needs this too**, as soon as `proxy.trustLoopback` is false |
| `src/server/{pool-config,config-edit}.mjs` | `proxy.trustLoopback` is false at every start, so programs on the server need a key as well |
| `src/server/own-port.mjs`, `engine/src/own-server.js` (new), `src/server/{proxy-status,overview,remote-devices,remote-gateway,telegram-service,engine}.mjs`, `engine/src/index.js` | Keys and requests go to the port of the proxy only while the user of the service holds it, as any other user of a server can take it |
| `src/server/engine.mjs`, `engine/src/codex-auth.js` | A sign-in at OpenAI can be finished by pasting an address |
| `src/server/{jobs,command-policy}.mjs`, `api/{commands,proxy}.mjs`, `telegram-pool-changes.mjs` | One Codex sign-in at a time, no `import`, and stopping the proxy is waited for |
| `src/server/awake.mjs`, `telegram{,-link,-chats,-files,-hook}.mjs`, `api/telegram.mjs` | Nothing that needs Claude Code, an editor or a file of the computer the agent runs on |
| `src/server/ui-files.mjs`, `src/ui/css/hosted.css` and `src/ui/js/base/hosted.mjs` (new), `src/ui/index.html` | `data-hosted` on the page hides `data-local` and shows `data-server` |
| `src/ui/html/{header,add-account,settings-connect,settings-remote,settings-rotation}.html` | Those two attributes, and why a pasted address was not taken |
| `src/ui/js/accounts/{sign-in-kinds,account-actions,add-account}.mjs` | Claude always with a pasted code, Codex with a pasted address |
| `src/ui/js/settings/{settings-page,remote-view,device-key,early-windows,telegram-page,telegram-view}.mjs`, `js/overview/proxy-power.mjs` | The addresses of the VPS for a device, and texts that hold there |
| `src/ui/js/base/toast.mjs` | Copying also works on `http://`, where a browser has no clipboard to give |
| `test/{shutdown,telegram-tabs,ui-theme,api-run}.test.mjs` | Without the cases that read a file that is left out, and the words above |
| `test/{open-chats,telegram-wrapper,telegram-tabs}.test.mjs` | They wait long enough for what they look at, also on a busy computer |
| `test/model-requests.test.mjs` (new), `test/{proxy-*,remote-*}.test.mjs`, `test/support/{remote-world,tunnel}.mjs` | What such a key gets and does not get. What only the key of the pool may do is tried with that one |
| `test/hosted-*.test.mjs`, `test/support/{hosted-world,five-minutes,other-user}.mjs` (new) | How it behaves with `AP_HOSTED=1` |

## Bring changes over

```sh
agent-pool/sync.sh PATH_OF_THE_OTHER_REPOSITORY NEW_COMMIT
```

It only reads the other repository, and commits nothing. Then:

1. Settle what is in the `*.rej` files and delete them. A release refuses them.
2. A new route is on neither list of `src/server/hosted.mjs`, and a test fails until you decide. The same goes for a new command. Look for other new parts that concern the computer of the user, and switch them off.
3. Look at the difference for private names and addresses. Then run the tests, as [README.md](README.md) says.
