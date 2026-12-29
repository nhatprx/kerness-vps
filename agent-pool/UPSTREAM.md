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
| `test/{shutdown,telegram-tabs,ui-theme,api-run}.test.mjs` | Without the cases that read a file that is left out, and the words above |

## Bring changes over

```sh
agent-pool/sync.sh PATH_OF_THE_OTHER_REPOSITORY NEW_COMMIT
```

It only reads the other repository, and commits nothing. Then:

1. Settle what is in the `*.rej` files and delete them. A release refuses them.
2. A new route is on neither list of `src/server/hosted.mjs`, and a test fails until you decide. The same goes for a new command. Look for other new parts that concern the computer of the user, and switch them off.
3. Look at the difference for private names and addresses. Then run the tests, as [README.md](README.md) says.
