# Security

## Report a vulnerability

Please report it in private, so that it can be fixed before others learn of it: open the tab *Security* of this repository and choose [*Report a vulnerability*](https://github.com/nhatprx/vps-controller/security/advisories/new). That is GitHub's private vulnerability reporting. You need a GitHub account. Do not open an issue or a pull request for it.

Tell us:

- which version you use, or which commit you built, and on which system
- what somebody can do with it, and what they need for that, for example the key file of a device or an account of a person
- the steps to see it happen

Do not paste real keys, tokens, passwords, key files of devices or addresses of your own server, also not in a private report. Replace them with made-up ones. Only test on a server and accounts of your own.

## What is in scope

The code in this repository: the programs in `cmd/` and `internal/`, the dashboard in `web/`, Agent Pool in `agent-pool/`, the npm package in `npm/`, and the scripts and systemd units in `deploy/`. For example:

- getting into the dashboard or the VPS without both the key file of a device and a password
- a person who does more than their access allows, or who keeps access that was taken away
- getting from a project, a site build or a public website to the VPS, to other projects or to the home network
- making a VPS install a version that is not signed with the release key, or one older than its own
- making the agent on Windows do more than change its one virtual machine within its limits
- using Agent Pool, or reading its accounts and keys, without a key that the owner made for this device
- doing anything with such a key, or with that of a project, at Anthropic or OpenAI other than requests to a model
- secrets that end up in a log, a backup without encryption or a place that others can read

The section [Security](README.md#security) of the README says what the design protects, and where its limits are. These limits are known, so they are not vulnerabilities by themselves:

- The owner's account is as strong as root.
- A program at another port of `localhost`, or somebody else on the same computer, can get at the sign-in under the conditions that the README describes.
- A phone uses plain HTTP inside the tunnel, so signing in while WireGuard is off is not safe.
- Projects share the Linux kernel with the VPS, so do not let strangers run code in a project.
- `vps-setup.exe` has no code signature.
- Somebody who takes over your Cloudflare account can change what visitors see, and somebody who takes over the place of the releases can hide a version.
- Agent Pool is for the accounts and devices of one person, and the [terms of the providers](https://code.claude.com/docs/en/legal-and-compliance) apply to them. That other people must not use it is by design.

A flaw in a program that VPS Control uses, such as Incus, Garage, restic, `cloudflared`, WireGuard or [teamclaude](https://github.com/KarpelesLab/teamclaude), the proxy in `agent-pool/engine`, belongs to that project. Report it here too when the way VPS Control installs, pins, changes or connects it makes the flaw matter.

## Which versions get fixes

There is no release yet, so for now only the newest state of the branch `main`. From version 1.0.0 on, only the newest release: a fix comes as a new version, and older ones are not patched. [Updates](README.md#updates) in the README says how to update.
