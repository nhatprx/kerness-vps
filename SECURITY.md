# Security

## Report a vulnerability

Please report it in private, so that it can be fixed before others learn of it: open the tab *Security* of this repository and choose [*Report a vulnerability*](https://github.com/nhatprx/kerness-vps/security/advisories/new). You need a GitHub account. Do not open an issue or a pull request for it.

Tell us:

- which version you use, or which commit you built, and on which system
- what somebody can do with it, and what they need for that, for example the key file of a device
- the steps to see it happen

Do not paste real keys, tokens, passwords, key files or addresses of your own server, also not in a private report. Only test on a server and accounts of your own.

**Which versions get fixes:** only the newest release. A fix comes as a new version, and older ones are not patched.

**In scope** is all code in this repository: the programs, the dashboard, Agent Pool, the npm package and the scripts. A flaw in a program that VPS Control uses, such as Incus, Garage, restic, `cloudflared`, WireGuard, PawnIO or [teamclaude](https://github.com/KarpelesLab/teamclaude), belongs to that project. Report it here too when the way VPS Control installs, changes or connects it makes the flaw matter.

## What protects the VPS

- **Signing in** in the tunnel needs the key file of a device and the password of the person it belongs to. Five wrong passwords in a minute lock the device for a minute. A person has at most 20 sessions and 10 terminals at a time, and a session ends after 7 days.
- **Through the internet, only when you want it.** Without a main domain, the only way to the dashboard is WireGuard. With one, there are two more, both through your Cloudflare Tunnel. They need HTTPS, a password and a code of an authenticator app:
  - `vps.` and your domain is for the owner, and only from addresses that the owner has allowed. Everybody else gets an empty *403* for every request, before any page and before a password is looked at. The list is empty at first.
  - `dev.` and your domain is for developers, which is everybody but the owner, from everywhere. The owner cannot sign in there, and gets the same answer as somebody with a wrong password.
  - Each code works once. The secrets of the apps are in the database of the dashboard, which only the dashboard can read, and in the encrypted copies outside. Recovery codes are kept as hashes.
  - A session works only where it began. It ends at once when its address, its name or the second step is taken away, also an open terminal.
  - Wrong tries are counted for each address and each name, and each of the two names has a count of its own. So nobody can lock the owner out on a connected device. `http://localhost:8787` always works.
- **Who the visitor is** comes from Cloudflare, in a header. The dashboard believes it only on two sockets, which only `cloudflared` can open: instances, Agent Pool and other users of the VPS cannot.
- **The dashboard listens on no port of the VPS,** only inside the WireGuard tunnel and on these two sockets. Apps and containers there cannot reach it. SSH comes through the tunnel too, and takes keys only.
- **Other programs at `localhost`** get the cookie of the dashboard, because browsers send it to every port. It is worth nothing alone: every request also needs a key that only the page of the dashboard has.
- **The computer that runs the VPS** opens no port for its agent. The key of the agent does not open the dashboard. The agent changes one virtual machine, within limits that are set on that computer, even if the VPS is taken over. The VPS can ask for an update of the programs there, but not say which version, or from where.
- **Orders from the computer to the VPS** (a new password, an update) are signed with an SSH key of that computer. Each VPS has one of its own, also when several are on one computer. The private key is readable by administrators (on Linux by root) only, and on Windows is also sealed with DPAPI for this PC. The VPS has the public key, and every order works once. No SSH port is opened for this, and the agent only passes orders on.
- **The password while the VPS is off.** The agent keeps the hash of the password of the dashboard in its folder, as new as the last time both ran, so that `vps start` and `vps stop` can check it. Five wrong passwords make somebody wait a minute, and up to 15 minutes.
- **The temperature of the CPU on Windows** needs a kernel driver, [PawnIO](https://pawnio.eu), which is off until somebody turns it on. It takes commands from administrators and Windows only, and runs only modules that its makers have signed. The agent gets no rights for it: a service of its own, `vps-temperature`, runs as LocalSystem without its special privileges, reads that one number and takes nothing from anybody. It leaves the number where only administrators can write. The installer of the driver is fixed by version and SHA-256, and Windows checks its signature.
- **On a host with Linux or macOS** a VPS in a virtual machine reaches the internet and the home network, but not the computer that it runs on.
- **Instances** cannot reach each other, the VPS or the home network. Static sites are built one at a time, each in a container of its own that is deleted afterwards, whoever added the repository. Only normal files inside the output folder are taken from it: links, hidden files and everything over the size limit are left out or refused. Nothing of a static site runs on the VPS itself.
- **Developers** can make instances within limits that the owner sets, and reach only their own ones and those that the owner has shared with them. For the static sites of others they get no variables, keys, logs or commits without *Manage*, and never the values of the variables. Every request is checked on the VPS again. They can publish only at addresses under the main domain that begin with the name of the instance. Names that look like a part of the VPS, such as `login`, are never given.
- **Keys for agents** let a program deploy for a person. A key opens only the routes on a short list, and only for the instances and sites that it was made for. Everything else refuses it, also for a key of the owner. It is kept as a hash, works for at most 90 days and only where its person could sign in, and ends at once when it is deleted or when the person gets a new password, is disabled or removed. Making one needs the password. Wrong keys are slowed down, and lock nobody out.
- **Apps from GitHub** are built and run inside their instance, never on the VPS itself, and within its limits. On the VPS, only Git reads the repository, and nothing of it is started or read as a Compose file there. A Compose file can ask for every right, but gets it only inside the instance. Every change needs *Manage* for that instance, which is checked again for each request.
- **Variables and passwords of databases** go into the instance through a pipe, never as an argument of a program. The dashboard shows the names only, and replaces the values in its logs. Databases have no open port.
- **Public names** go through a Cloudflare Tunnel. `cloudflared` runs as a user without rights, and cannot reach the VPS or the home network.
- **Visitors of instances** come through a small program that counts them. It runs as a user of its own without network, and can neither open the data of the dashboard nor Incus or Docker. It passes requests on unchanged, and keeps no paths, headers or contents.
- **Addresses of visitors are not stored.** To estimate how many different ones came, the counters make a hash of each address with a secret that changes every day, and keep only a few bits of it, mixed with those of all others. The secret of a day is deleted when the first visitor of a later day comes. Until then, only the counters and root can read it.
- **The connection to Cloudflare** is in a file that only the dashboard can read, and in no backup.
- **A developer's own Cloudflare account** decides where its tunnel leads. So that tunnel runs inside their instance, as a user without rights, and reaches only what the instance reaches anyway. Its key works for this one tunnel. No other person gets to see the token of the account, also not the owner in the dashboard. A developer can only use domains of their own account, and only for their own instances.
- **The GitHub App** can read code and nothing else, and only where somebody has installed it. Each person connects their own GitHub account, in the session in which they began. For every repository, GitHub is asked with that account whether the person can see it. So nobody gets at the repositories of others by naming them, although all share the App. Git gets a token for one repository that ends after an hour, in its environment and never as an argument.
- **Agent Pool** runs as a user of its own, which cannot read the data of the dashboard and of instances. Every program needs a key for it, also those on the VPS. Such a key works for requests to a model and nothing else at Anthropic or OpenAI.

## Who can release a version

Every version has one list of its files, signed with the release key. The npm package, the VPS, the programs on its computer and `vps-connect` refuse a list without this signature and a file that does not fit it. A version older than the installed one is refused too. Only `add`, `update` and `connect` take one, when somebody types `--older`.

- **Only the owner of this repository, [nhatprx](https://github.com/nhatprx), can release.** GitHub builds the files, and the key signs only after the owner has approved that one version. Nobody else reviews it.
- **Whoever takes over the owner's GitHub account or the release key can install programs on every VPS,** on the computers they run on, and on the devices that connect. An access token of that account that may write to repositories is enough: GitHub takes an approval from it as well, without asking for a second factor.
- **`npx` starts what npm gives it.** The package has no code of others, but whoever takes over its place at npm can change it.
- A `vps-setup` file that you download by hand is not checked by anything, and has no code signature of Windows or macOS.
- The page of the dashboard is built with packages of others. A bad one could do on the VPS what the owner can. So their versions are fixed with checksums, and they never run where the key is.

## Known limits

These are known, so they are not vulnerabilities by themselves.

- **Whoever takes over the VPS can read every repository that anybody has chosen for its GitHub App,** also those that no instance uses. The key of the App and the tokens of people are in a file that only the dashboard can read, so the owner of the VPS can get at them too. They cannot change anything at GitHub, and they are in no backup. So choose only the repositories that the VPS needs. To end it, delete the App at GitHub, or uninstall it from your account.
- **When the whole PC is the VPS, the dashboard has all rights on that PC.** The account that runs it has `sudo` without a password, as in a virtual machine, but here there is no wall around it. So:
  - Whoever takes over the dashboard or its owner's account can read and change everything on the PC, also files and containers that have nothing to do with VPS Control.
  - The SSH key is readable by root only, so other users of the PC and the instances cannot use it. It does not protect against somebody who has taken over the dashboard: they are root, and can read the key. In a virtual machine they cannot, because the key is outside of it.
  - The password for `start` and `stop` stops others at the terminal, not somebody with `sudo`.
  - Instances stay as separated as in a virtual machine, by Incus. Somebody who breaks out of one is on the PC itself.
  - The copy of the key on the USB stick is a private key without a password. Setup asks for the stick once, and does not lock the file. Unplug it, and put it away.
- **The owner's account is as strong as root.** The user `vps` has `sudo` without a password.
- **An administrator of the computer that runs the VPS controls it.** They can turn it off with Hyper-V Manager or the tools of Linux without a password, read the SSH key, set a new dashboard password with it, and reach the disk of the VPS. The password that `start` and `stop` ask for stops others at that computer, not them.
- **The spare key, `vps-spare-key.txt`, is a private key without a password.** Whoever has it, and is administrator of that computer, can put it back and set a new password. Keep it away from the computer.
- **Phones use plain HTTP inside the tunnel.** While WireGuard is off, `http://10.213.77.1` goes to the Wi-Fi that the phone is in, and whoever controls that can show a false sign-in page. The browser may keep that page and show it again later. If you signed in while WireGuard was off, delete the data of the browser for this address, sign in again, and change the password. Computers with `vps-connect` do not have this problem.
- **Shared computers.** While `vps-connect` does not run, another person on the same computer could take its port and show a false sign-in page. Do not use it on a computer that you share with people you do not trust.
- **On a Mac, the program that runs the VPS is root.** Whoever breaks out of the virtual machine through a hole in it has the whole Mac, with all VPSs on it. On Linux that program has a user without rights.
- **Instances share the Linux kernel with the VPS.** That is a weaker wall than a virtual machine. Do not let strangers run code in an instance. A developer has all rights inside their instances, so they must be somebody whom the owner trusts. The limits are for sharing the VPS fairly, and do not stop somebody who wants to break out or to slow the others down. The limits of all together may be more than the VPS has, so when the disk is really full, nobody can write any more.
- **A static site under your domain can show anything,** such as a false sign-in page. A developer can publish one at once, so give limits only to people whom you trust with your domain.
- **Whoever can push to the repository of an app has all rights in its instance.** They can read its variables and databases, and so can everybody with *Manage*. The variables are not encrypted in the database of the dashboard, which only the dashboard can read, and in the instance they are readable by its root. An app can also write a secret into its log in another form, which nothing can recognize.
- **Whoever has a key for agents can run programs in the instances of that key,** because they can deploy any code there. So they can also read the variables, databases and files of these instances, although the dashboard shows no values to a key. At `dev.` a key works from everywhere and without a code. Make keys for single instances and for a short time, and delete one that may have leaked. It cannot publish, but an instance that is public already shows what was deployed.
- **Images and packages of an app** come from Docker Hub and other places that the repository names. The images of the databases follow a main version, and are not fixed by a checksum.
- **All instances share one store of public images,** and it is the only thing on the VPS that they reach over their network. No instance can change an image in it, because each has its checksum as its name. But an instance can fill it with images of its choice, so that others download theirs again, and can find out by the time that an answer takes whether somebody has used a public image before.
- **Incus comes from Ubuntu 26.04,** with version 6.0.5, which is behind the newest one. Instances have no access to its guest API, which closes one known way to use up the memory of the VPS (GHSA-23fc-ggg4-5r2r). Others, such as an instance with very many network addresses, stay open.
- **Your Cloudflare account** decides what visitors of your public names see. So does somebody who takes it over.
- **The owner of the VPS can read the Cloudflare token of a developer** from the disk, because the dashboard has to use it. The right for tunnels in it covers the whole account, also when the token is limited to one domain. Everybody with *Manage* for an instance can read the key of its tunnel, and answer visitors of its names with it.
- **Cloudflare can read what goes through `vps.` and `dev.`** and your domain, because HTTPS ends there: passwords, codes, terminals. Somebody who takes over your Cloudflare account could show a false sign-in page, say that a visitor comes from an allowed address, and take over a session. If you do not want that, do not set a main domain, or turn the address for the owner off. WireGuard does not go through Cloudflare. Protect that account with a second factor.
- **An allowed address is a whole network.** It lets in everybody who shares it, such as all in a home, an office or a hotel, and with some mobile networks many strangers. They still need the password and a code. Your provider may give your address to somebody else later.
- **At `dev.` anybody can try.** Somebody who knows the name of a developer can keep that developer from signing in there with wrong passwords, for as long as they go on. Developers with WireGuard are not affected.
- **A developer who has no second step yet** sets it up with the password alone. So give the temporary password to the right person, and in a safe way. The same is true after you have reset it.
- **An administrator of the computer that runs the VPS** can end the owner's second step with `vps reset-password`. The address for the owner then stays closed until a new one is set up on a connected device.
- **Agent Pool** can reach the internet and your home network. It keeps the sign-ins of your accounts, and so do the encrypted copies outside the VPS. It is for one person: that others must not use it is by design.
- **Somebody who takes over the VPS** also has the key of the bucket with the copies. The page *Backups* shows how to protect them from deletion.
- **With `temperature on`, a driver of others runs in the kernel of Windows.** A hole in it would be one in the whole PC, and an administrator can use it to change settings of the CPU. VPS Control does not look for new versions of it by itself: a new version of VPS Control brings one, for whoever types `temperature off` and `temperature on`.
- **Files are deleted, not overwritten,** when you delete a VPS.
