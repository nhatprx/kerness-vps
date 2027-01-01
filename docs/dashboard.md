# The dashboard

- [Overview](#overview)
- [Statistics](#statistics)
- [Cloudflare](#cloudflare)
- [GitHub](#github)
- [The dashboard on the internet](#the-dashboard-on-the-internet)
- [Instances](#instances)
- [Apps from GitHub](#apps-from-github)
- [Static sites](#static-sites)
- [Functions](#functions)
- [Storage](#storage)
- [Backups](#backups)
- [Agent Pool](#agent-pool)
- [People](#people)
- [Devices](#devices)
- [VPS resources](#vps-resources)

## Overview

What the VPS uses, and below it the computer that runs it. *VPS resources* leads to where you [change how much the VPS has](#vps-resources). *History* shows CPU, RAM, network, disk and swap for the last hour, 24 hours, 7 or 30 days. The temperature is the one of the CPU of that computer. Without one, the tile says why: on Windows it is [off until you turn it on](guide.md#temperature-of-the-cpu).

The dashboard does not turn the VPS off or restart it. On the computer that runs it, use `vps stop` and `vps restart`.

**RAM** is compared with what the VPS has at this moment. The computer that runs it gives it more when it needs more, up to the number behind *at most*. Files that Linux keeps in memory only because there is room do not count as used. You get an alert when the VPS is nearly full and gets nothing more, when its programs have to wait for memory, and when Linux ended a program because memory ran out.

## Statistics

There are three places, from the whole to the single one:

- *Overview* has the charts of the VPS itself, and says when it may run out of RAM or disk. Only the owner sees it.
- The list *Instances* has the health of each instance, what it uses, and its visitors of the last 24 hours. Press the name of a column to sort by it: *Health* puts the worst first.
- The tab *Statistics* of an instance has its charts. The health in the list leads there. Everybody who may see the instance can open it.

**What is counted:**

- CPU, RAM, disk and network of each instance, once a minute. The limits are the most that an instance can take, and nothing is kept aside for it. So all together can be more than there is, and the alerts of the VPS look at what is really used.
- Requests to published ports, static sites and functions: how many, how many failed (answers 5xx), how long the first byte took, and how much data. *90% are faster than* is an estimate from ranges.
- Visitors are estimated, within a few percent. Everybody counts once a day (UTC), so somebody who comes on two days counts as two. People behind one internet connection count as one.
- Only what reaches the VPS counts. Cloudflare answers some requests from its cache, and those are not in here.
- Docker containers in an instance are asked for when you look. The instance itself says what it runs, so do not take these numbers as proof of anything.

No addresses of visitors are stored, see [Security](../SECURITY.md#what-protects-the-vps). Details are kept for 7 days and hourly values for 30 days, or less when there is very much. They are in no backup, and go together with the instance.

**Health:** *Healthy* means that it runs, answers, has few failed requests, and is not close to its limits. *Trouble* says why: at least 5% of the requests of the last 15 minutes failed, RAM or disk is 90% full, or a program was ended in the last hour because RAM ran out. *No answer* means that nothing answered twice in a row at a port that is published. No request is sent for that. A function is never called to find out, because each call does something. So only its failed requests and its last deployment count.

**Expected to run out** is an estimate. It looks at the last 12 hours, 3 and 7 days, and only says something when the use has grown steadily, and still does. For the VPS it works with real RAM and swap, and names the instance that grows most. You get an alert when less than a day is left. A sudden rise cannot be foreseen, and no date does not mean that all is well for ever.

**When the counter stops,** websites go on. After about a minute, visitors are led around it, and the owner gets an alert. They come through it again once it has worked for a while.

**One instance can serve 1000 connections at the same time,** and 750 of them can be WebSockets or events. With more, its visitors get the answer 503, "Too many visitors at once". It is the same for more than 2000 requests in a second, or 500 headers in one. Open connections are never cut for this, and other instances go on as before. When several instances are that full at once, each gets less.

## Cloudflare

Domain names and *Auto-update IP* use your own Cloudflare account. You connect it once, in one of two ways:

- **API token:** the page opens the right form at Cloudflare. Check that all three rights are there (Zone: Read, DNS: Edit, Cloudflare Tunnel: Edit), create the token, and paste it.
- **One click:** first make an OAuth client in your Cloudflare account. *Use your own OAuth client* shows the values to enter there, and takes its ID. Then press *Connect with Cloudflare*. This is easiest at `http://localhost:8787`. On a phone you copy an address at the end.

*Repair* puts the tunnel and the records at Cloudflare back as the VPS needs them. It never changes a record that Kerness did not make.

*Disconnect* deletes the tunnel and the records, and names what it could not delete. For *Auto-update IP* you choose whether its record stays.

If Cloudflare ends the connection, websites keep working. New domains and *Auto-update IP* wait until you connect again.

## The dashboard on the internet

On the page *Cloudflare*, you can give the VPS a main domain, for example `example.com`. It has to be in the account that you have connected. The VPS then makes two names:

| Name | For | From where |
|---|---|---|
| `vps.example.com` | The owner | Only from addresses that you allow, and only in browsers that you approve |
| `dev.example.com` | Developers: everybody else whom you add under *People* | Everywhere |

When one of these names is in use for something else, choose another first part. Nothing at Cloudflare is overwritten.

**For the owner,** on a device that is connected with WireGuard:

1. Set up an authenticator app. Keep the ten recovery codes somewhere else than on the phone. Each works once.
2. Allow the network of the VPS, or type an address. Look at `https://www.cloudflare.com/cdn-cgi/trace` on the device that you want to use: the line `ip=` is its address. It can be IPv4 or IPv6, and many networks have both. Then allow both.
3. Open the name in the browser that you want to use. It shows a code. Approve it on the page [*Devices*](#devices). Everybody in the same network has the same address, so the address alone is not enough.

At any other address, the page stays an empty *403*. A browser that is not approved sees only its code, not the sign-in page. When your provider changes your address, allow the new one on a connected device.

**Developers** open `dev.example.com`, enter name and password, and set up their own app the first time. They need no WireGuard. When somebody has lost the app and the recovery codes, reset it on the page *People*.

- `http://localhost:8787` and WireGuard work as before, and are your way back in after every lockout.
- After 10 wrong codes, somebody has to wait an hour at that name. Wrong passwords make them wait a minute.
- Agent Pool and previews of static sites open only on connected devices.
- Do not make a rule at Cloudflare that caches everything for these names. The dashboard forbids it, but such a rule is stronger.
- *Disconnect* and removing the main domain take both names off the internet at once, and also the automatic addresses of instances. After you have chosen another main domain, publish those again.
- After `vps reset-password`, and after a restore on a new VPS, set up the app of the owner again, and approve your browsers again. A new VPS also has an empty list of addresses.
- **When you give the address of the owner another name,** or remove the main domain, all browsers lose their approval, and sessions there end. An instance can get the old name later, and must not get anything from your browsers.
- A new password that you choose in the dashboard, and *Sign out everywhere*, end the sessions. Your browsers stay approved.
- **After the update to the version that approves browsers,** none is approved yet, also not one that was signed in. Approve the first one on a connected device, at `http://localhost:8787` or with WireGuard.
- **Cloudflare can read what goes through these names,** also passwords. See [SECURITY.md](../SECURITY.md#known-limits).

If you go back to version 1.0.x, the two names stay at Cloudflare and lead to an error page. When you update again, the VPS removes them, and you set the main domain once more.

## GitHub

With a GitHub App, people choose their repositories from a list, also private ones, instead of typing a name and adding a deploy key. This is optional: names and deploy keys go on working without it, and next to it.

**The owner, once:** on the page *GitHub*, press *Make the GitHub App*. All is filled in, you only confirm at GitHub. The App can read code and nothing else, and it belongs to you or to an organization of yours. If the addresses of the dashboard change later, the page says which one to add at GitHub.

**Everybody, once:** press *Connect GitHub*, on the page *GitHub* or while you make a new instance. Then choose at GitHub which repositories the App may read, all or only some.

- You see only the repositories that your own account can see and that you have chosen at GitHub. Other people on the VPS do not see them, and the owner's do not appear in the lists of developers. When you share an instance, its other people can use the code that is in it.
- The VPS still looks for new commits every minute by itself. GitHub sends it nothing.
- When you take a repository away from the App, lose access to it, disconnect, or are removed from the VPS, what runs goes on running. New commits do not come, and the page of the instance says why. If the VPS reads the repository at that moment, it can take up to an hour until it stops.
- To repair that, connect again, or have somebody else who can see the repository choose it again. The VPS tries again after at most 32 minutes, and *Deploy* tries at once.
- On an address that GitHub does not know, such as that of a phone in WireGuard, you copy the address of the last page at the end.
- *Disconnect* and *Remove* are on the page *GitHub*. The App itself, and what it may read, you delete at GitHub.

## Instances

Everything that runs on the VPS is an instance, and the page *Instances* lists all of them: what each one is, its state and health, its address, how much of its CPU, memory and disk it uses, and how many visitors it had in the last 24 hours. You can search it, filter it and sort it. On a phone, each instance is a card. The health leads to its statistics. There are four kinds:

| Kind | What it is |
|---|---|
| Empty machine | A small Linux machine with a CPU, memory, disk and network of its own. Docker works in it |
| App from GitHub | The same, with an app in it that is built and started after each push, see [Apps from GitHub](#apps-from-github) |
| Static site | Only files, for a website without a server. It needs no machine, so it has no terminal, databases or limits, see [Static sites](#static-sites) |
| Function | A small program that only runs while somebody calls it, or by a schedule, see [Functions](#functions) |

**The page of an instance** has a tab for each part of it. Those that do not fit its kind, or that you may not use, are not there.

| Tab | Content |
|---|---|
| *Overview* | Its state, address, repository, and what it uses now |
| *Deployments* | All versions with their logs. The log of one that is being built grows on the page |
| *Variables* | What the app or the build gets. Values are never shown again |
| *Databases* | PostgreSQL, MySQL and Redis inside a machine |
| *Code*, *Schedules*, *Output* | Only for a function. See [Functions](#functions) |
| *Domains* | The names that lead to it |
| *Statistics* | See [Statistics](#statistics) |
| *Terminal* | With all rights inside the machine, while it runs |
| *Snapshots* | Only for the owner. See [Backups](#backups) |
| *Settings* | Limits, the repository and the build, a text for an AI coding agent, Agent Pool, deleting it, and for the owner which people have rights on it |

Addresses from before, such as `#projects/shop` and `#sites/docs`, go on working.

### A new instance

*Instances*, *New instance*. An empty machine only needs a name, and for a function see [Functions](#functions). For an app or a static site:

1. Choose the repository from the list, see [GitHub](#github), or paste its address. Then choose the branch, and the folder if the repository has more than one thing in it.
2. The VPS looks at the code and says what it has found, for example Next.js. You can change the commands, the version and the port. What you leave as it is follows the code when that changes. If the VPS finds a website without a server, it offers to make a static site of it.
3. Fill in the variables. The names from an example file such as `.env.example` are there already, and you can paste a whole `.env` file. The values go to the VPS only when you deploy, and the browser does not keep them.
4. Choose databases. The limits are under *Advanced*, together with more repositories.
5. *Deploy*. Then you see the log.
6. When it runs, press *Publish*. Until then, nobody can open it from the internet.

- **A private repository without the GitHub App** needs a deploy key before the VPS can look into it, and the key belongs to a machine. So the machine is made first, and then the page shows the key and where to add it.
- **When a step fails,** the page says which one, and what is there already. Then *Try again*, change something, or delete the machine. If you leave, the list shows it with *Setup not finished*, and *Finish the setup* on its page goes on with what you have typed.
- **A machine that is there already** gets an app with *Connect a repository* on its page.

### Machines

- CPU, memory and disk can change while an instance runs. The disk cannot get smaller than what is in use.
- The limits are the most that an instance can use. Nothing is kept aside: CPU, memory and disk that an instance leaves unused are free for the others.
- So all limits together may be more than the VPS has. One instance cannot get more than the VPS has. The page shows what is really in use, and says when more is promised than there is. If all instances need it at the same time, they get slower, run short of memory, or cannot write any more data. Watch *Disk in use*.
- An instance can be given more memory than the VPS has at this moment. The page says how much that is.
- A new instance has Docker already, and is ready in seconds. Docker starts with the first command that needs it, so it takes no memory before. The VPS prepares this in the background, for the first time a few minutes after it starts, and again each month. It needs about 1 GB of disk. While it is not ready, or with less than 20 GB of free disk, an instance starts without Docker and gets it with its first app.
- An instance reaches the internet, but not other instances, the VPS or your home network. The one exception is a store of public images for Docker, see below.
- Deleting an instance deletes its data and its snapshots. Copies outside the VPS stay.

**What an instance does not use goes back:**

- **Memory:** Linux remembers files that a program has read, in case that somebody needs them again. Every ten minutes, the VPS takes a part of that back from instances that do nothing. It leaves the memory of programs alone, takes only what was not used lately, and leaves an instance alone for an hour or longer when it reads the same files again.
- **Disk:** once a week, on Sunday morning, the VPS frees what instances have deleted, and shortens its own old logs. What the computer that runs the VPS gets back depends on its system:

| The VPS runs on | Memory | Disk |
|---|---|---|
| Windows | Goes back while the VPS needs less than its maximum | The VPS uses the space again, but the file `disk.vhdx` does not get smaller by itself. For that, stop the VPS and use *Optimize-VHD* of Hyper-V |
| Linux | Goes back | The file `disk.raw` takes less space |
| macOS | Stays with the VPS | Stays with the VPS, which uses it again |

- **Logs:** Docker keeps at most 30 MB of the output of each container. An instance from before this has it for new containers, after its next deployment and restart. To choose something else, change `/etc/docker/daemon.json` in the instance. Images and volumes that you have made are never deleted.

**Images for Docker** come from the internet only once for all instances. The VPS keeps up to 10 GB of public images from Docker Hub, but never more than a tenth of its disk, and deletes what was not used for the longest time. Private images are never in there: Docker gets them directly, with the account that you have entered in the instance. When the store does not answer, Docker gets everything directly.

**Terminal:** when the connection is lost, the terminal goes on for 10 minutes, and the page comes back to it by itself. Leaving the page, loading it again or signing out ends it. For work that takes long, use a program such as `tmux`.

**Upload files:** choose it in the menu of an instance that runs. A folder that is not there is made. Files that are there stay, unless you choose to replace them. A link is replaced itself, and not the file that it leads to. When the connection is lost for a moment, the upload goes on by itself. To upload a folder, pack it into a ZIP file first.

**Open in browser** shows you an app without a domain. Enter the port of the app. It opens at an address such as `http://3000-shop.localhost:8791`, only on your own computer and only while you are signed in.

- It needs a computer that is connected with `vps connect`, and the dashboard at `http://localhost:8787`. It does not work with the WireGuard app on a phone.
- Only the owner has it. Developers need a domain to see their apps.
- Each port has an address of its own. If a page on port 3000 asks an API on port 8080 from the browser, that does not work here. Let the server on port 3000 pass such requests on.

**Domain names:** open the tab *Domains* of an instance. Enter a name and the port of your app, for example `shop.example.com` and `3000`. Visitors use HTTPS, and your router needs no open port.

- The main domain has to be at Cloudflare. Free HTTPS covers `example.com` and one level below it, such as `shop.example.com`.
- A name that is in use for something else is refused. A name of another VPS with Kerness is only taken over after a question.
- The app finds the address of the visitor in the header `CF-Connecting-IP`.
- Who types `http://` stays without HTTPS, unless the app sends them on. To do that for all names, turn on *Always Use HTTPS* at Cloudflare, under *SSL/TLS*, *Edge Certificates*. Static sites and the names of the dashboard do it by themselves.

**Domains of a developer:** a developer can connect a Cloudflare account of their own, on their page *Cloudflare*. Then they give their instances any names in it, without the owner: in its tab *Domains*.

- They need an API token with the same three rights as the owner. It can be limited to one domain, but the right for tunnels is always for the whole account. The dashboard shows the token to nobody. The owner of the VPS could still read it from the disk, so make one only for this, and delete it at Cloudflare when you leave.
- Only the person who owns the instance can add names, at most 20 for each instance. The names can be the domain itself and one level below it. A record that is there already is never changed, and domains of the owner stay with the owner.
- Each of these instances has a tunnel of its own, and `cloudflared` runs inside the instance. So the instance needs systemd, as the normal images have, and the names work only while it runs.
- The owner sees these names, and can remove them. The token and the errors of Cloudflare are for the developer only.
- When Cloudflare ends the token, the websites go on. The page says so, and new names wait for another token.
- Deleting the instance, disconnecting or removing the person takes the names away. If Cloudflare is silent, the VPS keeps trying. When the token goes, the page names what is left at Cloudflare.
- A copy of an instance does not get the names. The tokens are in no backup: after *Restore everything*, the names wait until the developer connects again.
- Static sites cannot have such names yet.

**Automatic addresses:** when the VPS has a main domain, such as `example.com`, every instance can have an address under it. It is always exactly its name: `shop` has `shop.example.com`.

- A machine or an app is private until you press *Publish* and enter the port of the app. A second port gets `shop-8080.example.com`. It can have 10 public ports.
- A static site is private too, until you press *Publish*. Those that are public already stay so.
- So a name can be used only once. You cannot create an instance when its name is taken by another one, by a name under *Domains*, or by a record at Cloudflare. A record that is there already is never changed. Some names are never given, such as `www`, `mail` or `login`.
- Whoever has a name first keeps it. If there is an instance `shop-8080`, port 8080 of `shop` cannot be published at an automatic address, and the other way around. Give it a name under *Domains* instead.
- A machine and a static site that had the same name before version 1.4.0 stay as they are.
- Without a main domain, or while Cloudflare does not answer, you can still create instances. Then *Publish* tells you if the address is taken.
- An address with a number from an earlier version, such as `shop-2.example.com`, stays as it is.
- *Unpublish*, or deleting the instance, removes the address. If Cloudflare cannot be reached at that moment, the VPS goes on trying.

**Creating the address:** a new address or domain needs a moment, because the DNS servers of Cloudflare, its certificate and the tunnel have to know it. The VPS opens it from outside every few seconds, and the page shows the link when it works.

- Do not open the address before the link appears. Your network could remember for half an hour that it does not exist. If that has happened, wait, or use another network, such as that of your phone.
- After 3 minutes, the page says what is missing, and the VPS goes on trying.
- *The app does not answer* means that the address works, but nothing listens at the port.
- *Not checked* means that your network does not let the VPS ask the DNS servers of Cloudflare. Then open the address to find out.

## Apps from GitHub

An app is a machine that builds and runs what is in a repository, see [A new instance](#a-new-instance). The VPS looks at the branch every minute, builds each new commit in a machine of its own, and starts it in the machine.

1. A `compose.yaml` or a `Dockerfile` in the repository is used when there is one. Without them, [Railpack](https://railpack.com) finds out how to build the app: Node.js, Bun, Python, PHP, Java, .NET, Go, Ruby, Rust and others. With a folder in the form, the VPS looks there.
2. Enter the port of the app. An app without a Compose file also gets it in the variable `PORT`. A Compose file has to publish this port, for example `3000:80`.
3. When it runs, publish it, or give it a name under *Domains*. Without a domain, use *Open in browser*.

**Several repositories:** an app can use up to 6, for example a backend and a frontend. Choose *Add another repository* under *Advanced* or in its settings, and give it a branch and a folder.

- Its files go into this folder of the first repository, so a `compose.yaml` there can say `build: ./web`. The first repository can also have nothing but a `compose.yaml`. Files that it has in that folder are left out, and the log says so.
- Without the GitHub App, each private repository needs a deploy key of its own, because GitHub takes a key for one repository only. Add all of them at GitHub, then press *Check and deploy*.
- A push to any of them deploys all of them together as one version. *Go back to this* goes back with all of them.
- All their code together can have at most 1 GB.

An instance from before version 1.4.0 gets Docker the first time, which takes a few minutes.

**Builds:**

- Each build runs in a new machine that is deleted afterwards. It uses no memory of the instance, and cannot reach its files, its databases or other instances. So an app that changes its database does that when it starts, not while it is built.
- One build runs at a time on the whole VPS, also of [static sites](#static-sites). The others wait, and their log says so. When several wait, the next one is that of the person whose last build is longest ago.
- A build can use up to 4 GB of memory, but not more than half of the VPS, and has 30 minutes. Running instances come first when the processor is busy.
- What a build has downloaded is kept for the next one of the same instance, and never given to another instance. When the disk has less than 40 GB left, builds delete what is kept for other instances.
- The variables of the app are there during the build. Everybody can read those that begin with `NEXT_PUBLIC_` or `VITE_`, because they end up in the pages. A `Dockerfile` only gets those that it asks for with `ARG`, and they stay readable in its image. So never ask for a password that way.
- A Compose file gets the variables where it names them, as `${NAME}`.
- Railpack takes the version of a language from the usual files, such as `.nvmrc` or `engines` in `package.json`.

**When a new version comes:**

| | With a Dockerfile or Railpack | With a Compose file |
|---|---|---|
| Change of version | Old and new one run next to each other. Visitors do not wait | The containers are made again. Visitors wait until the new ones answer |
| The build fails | The old version goes on | The old version goes on |
| No answer at the port within 90 seconds | The old version goes on | The old version is started again. Visitors wait until then |

- The column *Visitors waited* says how long nobody got an answer. Any answer in HTTP counts, also an error. *Under 1 s* means that the gap was too short to measure well.
- The last five versions that worked are kept, and *Go back to this* starts one again. That does not change your database back. With *Deploy each push* on, the next push is deployed as usual.
- Data that has to stay belongs into a volume. Every app without a Compose file has one at `/data`. While versions change, the old and the new one use it at the same time for some seconds.
- Nobody can read the values of variables in the dashboard again, and logs do not show them. A log cannot hide a value that the app has changed first, for example with Base64.
- The ports 3466, 3900, 61001 and 61002 are taken.
- Limits: no submodules, no Git LFS.

**Databases:** *Add PostgreSQL*, *Add MySQL* or *Add Redis* starts one in the instance, with a password of its own. Only this instance can reach it. The app gets its address in a variable, and starts again for that:

| Database | Variables |
|---|---|
| PostgreSQL | `POSTGRES_URL` and `DATABASE_URL` |
| MySQL | `MYSQL_URL`, and `DATABASE_URL` when there is no PostgreSQL |
| Redis | `REDIS_URL` |

- A variable of the same name that you have set yourself wins.
- Other containers in the instance reach the databases in the Docker network `vps-app`, as `vps-postgres`, `vps-mysql` and `vps-redis`.
- *Remove the app*, in its settings, leaves the machine with its volumes and databases. Deleting a database deletes its data. A snapshot of the instance has both.

**Whoever can push to one of the repositories can run programs in this instance,** as somebody with *Manage* can. So connect only repositories that you trust.

## Static sites

A website from GitHub that is only files, see [A new instance](#a-new-instance). The VPS looks at the repository every minute, and builds each new commit. Visitors see it after you press *Publish*, or give it a domain.

- Choose the repository from the list, see [GitHub](#github). Or type its name: for a private one, the dashboard then makes a deploy key that can only read, and shows where to paste it.
- When a build fails, visitors keep seeing the last version. The five newest ones are kept, and you can go back to one of them.
- *Open preview* shows it without a domain, on a computer that is connected with `connect`.
- An app with a server, such as an API, needs a machine, see [Apps from GitHub](#apps-from-github).
- Everybody can read variables that begin with `VITE_`, because they end up in the website.
- [Developers](#people) can have static sites of their own. Only the owner can open a preview or add other domain names. Everybody with *Manage* can change one, deploy it and read its logs. Only the person who made it, or the owner of the VPS, can delete it.
- One build runs at a time on the whole VPS, also of apps. When several wait, the next one is that of the person whose last build is longest ago.
- One static site can serve 500 connections at the same time. With more, or with more than 2000 requests in a second, its visitors get the answer 503. Downloads that have begun go on, and so do other sites.
- Limits: Node.js 24, 15 minutes per build, 500 MB and 20,000 files for each, no submodules, no Git LFS.

## Functions

A function is a small program that only runs while somebody calls it, such as a webhook, a bot, or a task for every night. It starts within a moment when a call comes, and ends after 5 minutes without one. Then it takes no memory.

*Instances*, *New instance*, *Function*. Type the code, or choose a repository at GitHub. Each push to it is deployed.

- **Node.js 24:** the file has `export default`, with a function that takes a [Request](https://developer.mozilla.org/docs/Web/API/Request) and returns a [Response](https://developer.mozilla.org/docs/Web/API/Response), a text, or anything that can become JSON.
- **Python:** the file has `def handler(request)`, which returns a text, anything that can become JSON, or also the status and the headers. An `app` for WSGI, such as one of Flask, works too.
- **Packages** come from a `package.json` or `requirements.txt` in the repository. They are installed in a machine that is thrown away.
- Code for AWS Lambda does not run without changes.

**To try it,** use *Try it* on its page. That works before *Publish*, and is a real call: whatever the code does, it does.

**Schedules** call the function by themselves, also while it is private. They use the five fields of cron and a time zone. When the run before has not ended, the next one is left out. What was missed while the VPS was off is not made up for. Such a call is a `POST` with the header `kerness-trigger: schedule`, which nobody outside can send. The owner gets an alert when a schedule of a function of theirs begins to fail. Developers see it on the page.

**Publish** gives the function the address of its name, as with a [static site](#instances). Right after that, the VPS itself opens the address until it answers. So the function is called with `GET /` once or a few times.

- **Limits of a function:** 64 to 1024 MB of memory for all calls at a time (128 at first), 1 to 300 seconds for a call (30), 1 to 100 calls at the same time (10). More calls get the answer 429. Through Cloudflare, a call without an answer ends after about 100 seconds.
- **Limits of a person:** apart from those for instances, see [People](#people). All functions of a person are in one hidden machine, with nobody else in it. So they share its CPU, memory and disk.
- A function has no disk of its own. What it writes is lost when it ends. Keep what must stay in a database or a store elsewhere. A function reaches the other instances only at their public addresses.
- A new version has to start once before it replaces the old one. When it does not, callers keep getting the old one. The code of the five newest versions stays, and *Make live* brings one of them back.
- A function belongs to one person, and cannot be shared. The owner of the VPS sees and can change all of them. Only the owner can give one another domain name.
- A name can be used only once, for all kinds of instances together.
- The first function of a person takes longer, because their machine has to be made. The very first one on the VPS can take some minutes.

## Storage

A store for the files of your apps that understands S3.

1. *Buckets*, *Create bucket*, with a size limit.
2. *Keys*, *Create key*, with read or write access per bucket. The secret is shown once, with the settings for your app.
3. *Instances*: connect the instance of the app. The app then uses `http://127.0.0.1:3900`, or `http://172.17.0.1:3900` from a Docker container.

- To let browsers upload or download directly, add an address on the tab *Public*, and use signed links. Nothing opens without a key or a signed link.
- When the disk is nearly full, apps can only read, and you get an alert.
- After a power cut, files from the last half minute may be missing.

## Backups

| | Helps after | Does not help after |
|---|---|---|
| **Snapshots on the VPS** | A mistake, a broken app | A dead disk or a lost computer |
| **Copies outside the VPS**, encrypted | All of that, and the loss of the computer | The loss of their password |

Snapshots need no setup: every night at 03:00, kept for 7 days. *Schedule* changes that. Open the page once, so that the VPS learns your time zone.

**Set up the copies outside:**

1. Create a private bucket at Cloudflare R2, Backblaze B2 or another service that understands S3, and a key for this bucket only.
2. On the tab *Outside the VPS*, choose *Set up*, and enter them.
3. Keep the password that you get somewhere else than on this computer. **Nobody can restore the copies without it.** The copies start after you have typed it in again.

Somebody who takes over the VPS could also delete the copies. The page shows the settings at R2 and B2 that prevent this.

**After you have lost the computer:** install a new VPS. Set up the same bucket and folder with the password that you kept, and choose *Restore everything*. Instances, files, settings, people, static sites, functions and Agent Pool come back. You then make new key files for your devices, connect Cloudflare again, make a new GitHub App if you had one, and turn Agent Pool on. Do this only when the old VPS is gone for good.

- A running database is saved as if the power had gone out. PostgreSQL, MySQL and SQLite recover from that.
- The settings and variables of an app from GitHub come back with the settings of the dashboard. Its versions and databases come back with the instance.
- Functions come back with the settings of the dashboard, with their variables and the code that you typed. They are deployed again, so those from GitHub get the newest code. Their earlier versions are not in the backup.
- An instance does not come back under a name that a function has now. Delete the function first, or restore the instance under another name.
- Restoring the settings of the dashboard also takes domain names off the internet that the backup does not have.
- Not in the backups: the connections to Cloudflare, the keys for agents, the GitHub App and the accounts connected with it, built files of static sites, Docker containers that run directly on the VPS, and the history of the charts.

## Agent Pool

Agent Pool puts your Claude and Codex accounts behind one address, spreads the work over them, and moves on when one runs out of quota. The dashboard works fully without it.

**Before you turn it on:**

- It is for the accounts and devices of **one person**. Do not give a key to somebody else. People of the dashboard get no access to it.
- The terms of [Anthropic](https://code.claude.com/docs/en/legal-and-compliance) and [OpenAI](https://openai.com/policies/row-terms-of-use/) apply to every account. Both forbid sharing an account, and OpenAI also forbids getting around its limits.
- Anthropic says that other programs may not offer the sign-in to Claude, keep its tokens, or send requests through a subscription for their users, and that it may act without notice. For programs it names API keys. Agent Pool takes both, API keys and subscriptions. **A provider can end your account because of it, and that is your risk.**

Then press *Turn on*, and add your accounts.

| Where a program runs | Address |
|---|---|
| A computer connected with `connect` | `http://localhost:8789` |
| The terminal of the VPS | `http://127.0.0.1:3466` |
| An instance, after *Use Agent Pool* in its menu | `http://localhost:3466` |
| Any other device, after you set a domain under *Share* | `https://` and the domain |

- *Share*, *Add device* makes a key for one device, with a limit per week if you want. The key is shown once, with the text for Claude Code, VS Code and Codex, and is only for requests to a model. You take it back in Agent Pool, under *Settings*, *Connect*.
- An instance gets a key of its own. Everybody who can open the instance can read it, so this does not work for an instance that others can use too, and you cannot share the instance while it is on. The key ends when you turn it off or delete the instance.
- With a domain, Agent Pool can be reached from the internet, but only with a key. Do not turn on Cloudflare Access for it: the programs cannot pass its sign-in page.
- On a phone, Agent Pool opens in a tab of its own.
- *Turn off* keeps the accounts. *Delete everything* deletes accounts and keys from the VPS, but copies outside the VPS keep them. If the VPS or a device is in wrong hands, also end the sign-ins at Anthropic and OpenAI.
- After a restore, some sign-ins may be too old and ask you to sign in again. Never run two VPSs with the same accounts.

## People

*People*, *Add person*. Everybody whom you add is a developer: they make instances of their own within limits, and use those that you share with them.

**To share your instances with somebody,** choose *Permissions* in their menu. It lists what is shared, at first nothing. *Add instances* opens a list of the others, which you can search and filter by kind. Choose as many as you like, and one right for all of them. You can change it for each one later. After you have added somebody, the dashboard offers this by itself. The other way around, the tab *Settings* of an instance shows all its *People*, and adds or removes them. Each change counts at once. Functions cannot be shared.

| Right | Allows |
|---|---|
| *View* | State, usage and domains |
| *Manage* | Also start, stop, restart, a terminal with all rights inside the instance, uploading files, and its app and databases. For a static site: change and deploy it, and read its logs |

**Limits** say how many instances a person can make, and how much CPU, memory and disk these can use together. A new person starts with 2 instances, 2 CPU, 4 GB of memory and 40 GB of disk. Change that when you add them, or later with *Limits* in their menu. With 0 instances they only use what you share with them.

- What counts is the most that an instance may use, not what it does use, and an instance that is off counts too. Nothing is kept aside for a person, so you can promise more than the VPS has. The form says when you do.
- A static site counts as one instance, and with the disk that its kept versions take, in whole GB and at least 1. When there is no room for a new version, the oldest ones go first. If that is not enough, the deployment fails, and visitors keep seeing the last version.
- Developers can change, start, stop, publish and delete their own instances, and open a terminal in their instances. They do not see those of others, or anything about the VPS.
- They can publish at automatic addresses, and machines and apps also at names in a [Cloudflare account of their own](#instances). The domains of the owner, Storage, Agent Pool, snapshots and backups stay with the owner. They can also publish an instance of yours, if they have *Manage* on it and may make instances themselves.
- With lower limits, the instances that are there stay as they are, and only cannot grow.
- **Functions have limits of their own:** 10 functions, and for all of them together 1 CPU, 1 GB of memory and 5 GB of disk. They do not count as instances. Somebody from before this version has these limits too, if they could make instances. With 0 functions they can make none. What they have goes on.
- When you remove the person, their instances stay and belong to you. They keep running and stay public until you change that.
- Their functions stay and belong to you too, with their addresses, schedules and variables. They stay in a machine of their own, apart from your functions. Together they can take as much CPU, memory and disk as that person could last. The code can know passwords, so look at it or delete it.
- All instances share the Linux kernel of the VPS. So only add somebody whom you trust.
- Somebody from before an update keeps exactly the access and the limits that they had.

Everything else is for the owner only. Give the person the temporary password and the key file in two different ways. The password works for 3 days, and they choose their own at the first sign-in.

Taking access away works at once. What the person left inside an instance stays, such as a program or an SSH key, so look at the instance afterwards.

## Devices

The dashboard opens only on what this page lists:

- **Devices with a key file** connect through WireGuard, each with a key of its own. *Delete* ends the connection of a device at once.
- **Browsers without a key file** open `vps.example.com`, if the VPS has [an address on the internet](#the-dashboard-on-the-internet). You approve each one there, once.

**To approve a browser:** open `vps.example.com` in it, in a network that you have allowed. It shows a code such as `KTM-4XP`. Then open *Devices* where you are signed in already: on a connected device, or in a browser that is approved. Compare the code, press *Approve*, and give the browser a name. The other page goes on by itself.

- Only approve a browser that is in front of you. Somebody else in the same network could ask at the same moment, and then the code is a different one. Refuse what you do not know.
- A request ends after 10 minutes. At most 4 can wait at a time from one network, and 12 in all.
- **A browser keeps its approval in its data.** After you delete the data of the browser, in a private window, and in another browser on the same device, you have to approve it again. The entry from before stays in the list until you remove it.
- **The other device says that too many are waiting:** refuse those that you do not know. If new ones keep coming, press *Reserve a place* and type the word on the other device. The word opens one place for 10 minutes. It is no approval.
- *Remove* signs the browser out at once and closes its terminals. There can be 50 approved browsers.
- A browser that was not opened for 400 days has to be approved again.

## VPS resources

In *Settings*, under *VPS resources*, you change how much CPU and memory the VPS has. The upper limits are set on the computer that runs the VPS, so that it always keeps enough for itself.

- **On Windows** you set a minimum and a maximum. The VPS gives memory back when it needs little. A lower minimum or a higher maximum works at once. Everything else needs a restart of the VPS.
- **On Linux** there is one number for the memory, and the VPS always has all of it. Every change needs a restart.

On Windows, the VPS gets more memory only while it is already short of it. A large build can need it faster than that. If builds end without a reason, raise the minimum. A new VPS on a PC with 16 GB or more starts with a minimum of 4 GB. One that you have already keeps its own.

When the memory runs out anyway, the dashboard and the way in for visitors are the last to end. The VPS also gets a swap file of 4 GB, if it has no swap and at least 24 GB of free disk.

The dashboard asks before it restarts the VPS.

The program `vps-agent` on that computer makes the changes. If its key file is lost, *Create new key file* makes another one, and says what to do with it.

## Keys for agents

An AI coding agent such as Claude Code or Cursor can deploy your repositories itself. Everybody has keys of their own, on the page *Keys for agents*.

1. *Add key*. Choose how long it works (7, 30 or 90 days), for which instances, and whether it can make new ones. The names of functions are in the same list. You need your password for this. The key is shown once.
2. In the terminal where you start the agent, enter `read -rs KERNESS_KEY; export KERNESS_KEY` and paste the key. Never put it into a repository or a chat.
3. Press *Copy for your agent*, and give this text to the agent. It has the address of the VPS and the way to the guide for agents, but not the key.

The guide is at `/agents.md` of the dashboard, and only opens with a key or for somebody who is signed in. There is also a script, `/kerness-deploy.sh`, which does everything for the repository of the current folder and shows the log.

| A key can | A key cannot |
|---|---|
| Find out how a repository would be built, make instances within the limits of its person | Publish, or take off the internet. You press *Publish* |
| Connect or change a repository, deploy | Delete anything, or stop an instance |
| Read the log of a deployment, the output of the app and the statistics of an instance | Open a terminal, or upload files |
| Set variables, add a database | Ask the dashboard for the values of variables. Code that it deploys can still read them, see below |
| Start and restart an instance | See people, devices, Storage, backups, Cloudflare, domains or the VPS itself, also when it is a key of the owner |
| Make a function, change its code, schedules and limits, call it once | Bring back an earlier version of a function |

- **A key can find out the variables of its instances.** Whoever can change the code of an app or a function can let that code show its variables, and everything else that it can reach, such as its database. So choose only the instances that the agent needs.
- **Private repositories:** a key can use a repository that you have connected already, or make a deploy key that you add at GitHub. Only with *It can use every private repository that you have connected on the page GitHub* can it choose others there. A stolen key with that could read all of their code.
- **Where a key works:** where you can sign in yourself. A developer's key works at `dev.`, from everywhere, as long as they have a second step. The owner's key works at `vps.` only from an allowed address. An agent is no browser, so it needs no [approval](#devices). On a computer with `vps-connect`, a key works at `http://localhost:8787` for the person whose device it is.
- **A key ends** when its time is over, when you delete it, and when its person gets a new password, is signed out everywhere, disabled or removed. That is immediate.
- *Events* shows what a key did, with the name of the person and of the key. The page shows when each key was last used.
- You can have 10 keys. A key can send 180 requests a minute.
