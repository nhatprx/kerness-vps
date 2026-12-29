# Contributing

Report a vulnerability in private, as [SECURITY.md](SECURITY.md) describes, not in an issue or pull request. For a larger change, open an issue first, so that no work is done in vain.

## Tools

Use Linux, or Windows with WSL 2 and Ubuntu: the dashboard only works on Linux, and the scripts in `deploy/` need a Linux shell. Install Git, Go 1.27.5 or newer and Node.js 24 or newer. [Develop](README.md#develop) in the README has the details, and shows how to run the dashboard without a VPS.

## Checks and tests

Run these in the Linux shell before you open a pull request:

```sh
npm ci
npm run build     # first, because Go embeds web/dist
npm run check     # TypeScript, also of the tests
npm test          # the dashboard, against a stand-in for the server
gofmt -l cmd e2e internal web     # must print nothing
go vet ./...
GOOS=windows go vet ./cmd/vps-setup ./cmd/vps-agent ./cmd/vps-connect
go test ./...
(cd npm && npm test)     # the npm package
```

Some tests are skipped when a tool is missing. Those of the Hyper-V scripts need [PowerShell for Linux](https://learn.microsoft.com/powershell/scripting/install/install-ubuntu). When you change one of these scripts, also run `go test ./internal/agent ./internal/setup` on Windows. When you change the dashboard or how it is reached, also run `e2e/run.sh`, which needs Docker. When you change `agent-pool/`, run its tests as [its README](agent-pool/README.md#test-it) says. They need Linux.

Unit tests do not show how a change behaves on a real system. If you can, try it on a VPS of your own with `deploy/deploy.sh`, see [Try a change on the VPS](README.md#try-a-change-on-the-vps). There is no automatic way back from that. Say in the pull request what you tried, and what you did not.

## Style

- Follow the code around your change.
- Comments are short, in simple English, and say why.
- Text that people read, in the dashboard and in the programs, is simple English.
- Add a dependency only with a strong reason.
- A commit message is one sentence that says what the change does, such as `Leave no lock behind when a copy is stopped`.

Read [Rules worth knowing](README.md#rules-worth-knowing) before you change `deploy/`, updates or PowerShell scripts. The [Code map](README.md#code-map) says where things are.

Never put keys, tokens, passwords or key files of devices into the code, a test, an issue or a pull request.
