# Release a version

Only the owner of the repository can do this. What it means for security is in [SECURITY.md](../SECURITY.md#who-can-release-a-version).

1. `deploy/version.sh patch`, `minor` or `major` raises the version in `package.json`. For 1.0.0 it is there already.
2. Say in `deploy/notes.txt` what is new. People read this before they press *Update*.
3. Bring both to `main`. The workflow *Release* tests, also a real VPS on a Mac with Intel, and builds all files on two computers and compares them. It starts by itself only when `package.json` has changed. Otherwise use *Run workflow*.
4. When all tests have passed, the key signs the list and the files are published. Nobody is asked. To be asked again, add the owner as a reviewer of the environment `release`: then the run waits up to 30 days for you to read its summary and approve it.

After a failure or a refusal, start it again with *Run workflow*. That is also needed when the workflows on `main` have changed while the run waited. A release that is out never goes back: release the next number.

A release has 14 files and their signed list, `release.json`:

| File | For |
|---|---|
| `vps-linux-{amd64,arm64}.tar.gz` | The update of a VPS |
| `vps-setup-windows-amd64.exe`, `vps-setup-{linux,darwin}-{amd64,arm64}` | Setup, with the VPS and the other programs in it. A VPS on a Mac is a preview: no person has tried it on a real one |
| `vps-connect-{windows,darwin,linux}-{amd64,arm64}` | Computers that only connect |
| `THIRD_PARTY_NOTICES.md` | The licences of others |

**The npm package** only gets, checks and starts the newest programs, so it changes rarely. Raise the version in `npm/package.json`. The workflow *npm* publishes it after the owner has approved it.

## Set up once

- **At GitHub,** the environments `release` and `npm`: *Allow administrators to bypass* off, and only the branch `main`. `npm` needs the owner as the only reviewer, and `release` can have the same. While they are missing, the workflows do nothing. With another rule, they fail.
- **The secret `RELEASE_KEY`** in the environment `release`. In Git Bash or WSL, because PowerShell has no `<`:

  ```sh
  go run ./cmd/vps-release -key release.key check     # does this version trust it?
  gh secret set RELEASE_KEY --env release --repo nhatprx/kerness-vps < release.key
  ```

- **For `main`,** a rule that asks for the check `all`. The account of the owner needs a passkey or another second factor.
- **At npm,** the first version comes from a person: `npm login`, then in `npm/` `npm publish --access public`. After that, let the workflow publish:

  ```sh
  npm trust github kerness --repo nhatprx/kerness-vps --file npm.yml --env npm --allow-publish
  ```

  Publish the next version through the workflow within 2 days, or npm forgets this. Then choose *Require two-factor authentication and disallow tokens* under *Settings*, *Publishing access*.

## The release key

Whoever has it can install programs on every VPS. Keep it readable by you alone, and two copies offline. `vps-release` takes it from `-key FILE`, from the variable `VPS_RELEASE_KEY`, or from `~/.vps-control/release.key`, with one key per line.

For a new key, run `go run ./cmd/vps-release -key NEW_FILE key`, and commit both copies of `release.pub`. Sign with the old and the new key from then on, because computers with an older version only know the old one. If the old key is lost, all of them need a new installation.
