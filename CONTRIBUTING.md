# Contributing

Report a vulnerability in private, as [SECURITY.md](SECURITY.md) describes, not in an issue or pull request. For a larger change, open an issue first, so that no work is done in vain.

[docs/code.md](docs/code.md) says where things are. Read its [rules](docs/code.md#rules) before you change `deploy/`, updates, setup or PowerShell scripts.

## Tools

Use Linux, or Windows with WSL 2 and Ubuntu (`wsl --install -d Ubuntu`). The dashboard only works on Linux, and the scripts in `deploy/` need a Linux shell. In WSL, keep the code in the Linux home folder: `/mnt/c` is slow.

Install Git, Go 1.27.5 or newer and Node.js 24 or newer. Then:

```sh
git clone https://github.com/nhatprx/vps-controller
cd vps-controller
```

## Checks and tests

Run these in the Linux shell before you open a pull request. On Windows itself, some of the Go tests make Windows ask about its firewall again and again.

```sh
npm ci
npm run build     # first, because Go embeds web/dist
npm run check     # TypeScript, also of the tests
npm test          # the dashboard, against a stand-in for the server
gofmt -l cmd e2e internal web     # must print nothing
go vet ./...
GOOS=windows go vet ./cmd/vps ./cmd/vps-setup ./cmd/vps-agent ./cmd/vps-connect
go test ./...
(cd npm && npm test)     # the npm package
```

| When you change | Also run |
|---|---|
| A script for Hyper-V, `*.ps1` | `go test ./internal/agent ./internal/setup` on Windows, with its PowerShell 5.1. It needs no administrator rights, and cannot reach a real VPS. On Linux these tests need [PowerShell](https://learn.microsoft.com/powershell/scripting/install/install-ubuntu), and are skipped without it |
| The dashboard, or how it is reached | `e2e/run.sh`: the real programs with a real browser. It needs Docker and takes about 5 minutes. Screenshots are in `e2e/out/shots` |
| `agent-pool/` | Its tests, as [its README](agent-pool/README.md#test-it) says |

GitHub runs these for every pull request (the tests of `agent-pool/` only when it changes), and more on computers that are thrown away afterwards: `deploy/test-vps.sh` (a VPS and its updates), `deploy/test-host.sh` (a real VPS on Linux, and its removal) and `deploy/test-windows.ps1` (the removal on Windows). The last two run only when `cmd/`, `deploy/`, `internal/`, the Go modules or the test workflow change. **Never run these on your own computer:** they change the whole system.

## See the dashboard without a VPS

Numbers and projects then show errors.

```sh
go build -o bin/vps-control ./cmd/vps-control
bin/vps-control -data bin/data setup                  # address: 127.0.0.1
bin/vps-control -data bin/data serve
go run ./cmd/vps-connect connect bin/data/first-device.conf --window   # in another terminal
```

Then open http://localhost:8787. `vps-connect` always uses this port. If the one of Windows is running, WSL may not get it: stop one of them.

## Try a change on a VPS

`deploy/deploy.sh vps` builds the working tree and installs it over SSH. Data and passwords stay. There is no automatic way back, unlike with the *Update* button. For the name `vps`, put this into `~/.ssh/config`. It leads through `vps-connect`:

```
Host vps
  HostName 127.0.0.1
  Port 8722
  HostKeyAlias vps
  User vps
```

- WSL usually does not see the ports of Windows at `127.0.0.1`. So run `vps-connect` in WSL too, with a key file of its own.
- The version is one such as `1.0.1-dev.202701312359`. It counts as newer than every release until now, and the next release replaces it.
- `deploy/build.sh` makes all files of a release in `bin/release`, for an installation from source. They are not signed.
- **Does the dashboard not start any more?** Then there is no tunnel. On a VPS in Windows, open its console, sign in as root, and run `ufw allow 22/tcp`. Run `deploy/deploy.sh vps@ADDRESS` with its address at home, and afterwards `ufw delete allow 22/tcp` on the VPS. On a Linux host the VPS has no address at home, so this way is closed.

## Style

- Follow the code around your change.
- Comments are short, in simple English, and say why.
- Text that people read, in the dashboard and in the programs, is simple English.
- Add a dependency only with a strong reason. A Go library also needs its licence in `THIRD_PARTY_NOTICES.md`, or `deploy/build.sh` fails.
- A commit message is one sentence that says what the change does, such as `Leave no lock behind when a copy is stopped`.
- Say in the pull request what you tried, and what you did not. Never put keys, tokens, passwords or key files into the code, a test, an issue or a pull request.
