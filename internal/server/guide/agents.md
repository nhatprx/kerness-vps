# Deploy to this Kerness VPS

For AI coding agents and scripts. Read it to the end before the first call.

Kerness runs on a private server (a VPS). It runs **instances**. Most of them are small Linux machines with their own CPU, memory, disk and network. An instance gets its app from a repository at GitHub, builds it with its Dockerfile or Compose file, or finds out by itself how to build it, and starts it. There is no upload of code: you push to GitHub, then you deploy. The API calls such an instance `project`, a static site `site`, and a function `function`.

A website that is only files, also when a build makes them (React with Vite, Astro, Hugo), needs no machine: it can be a **static site**, a light kind of instance, see below.

A small program that only has to run while somebody calls it, such as a webhook, or by a schedule, can be a **function**, see below too.
{{if .Key}}
**Your key** is "{{.Key}}". It works until {{.Until}} (UTC).

- Instances: {{.Projects}}
- May make new ones: {{if .MayCreate}}yes{{else}}no{{end}}
- May choose private repositories through GitHub: {{if .MayReadGitHub}}yes{{else}}no{{end}}
{{- if .Limits}}
- Limits of its person, for all together: {{.Limits.Projects}} instances, {{.Limits.CPU}} CPU cores, {{.Limits.MemoryGB}} GB of memory, {{.Limits.DiskGB}} GB of disk
{{- if .Used}}
- Given out: {{.Used.Projects}} instances, {{.Used.CPU}} CPU cores, {{.Used.MemoryGB}} GB of memory, {{.Used.DiskGB}} GB of disk
{{- end}}{{end}}
{{- if .FunctionLimits}}
- Limits of its person for functions, apart from those: {{.FunctionLimits.Count}} functions, of which there are {{.FunctionsUsed}}, and for all together {{.FunctionLimits.CPU}} CPU cores, {{.FunctionLimits.MemoryGB}} GB of memory, {{.FunctionLimits.DiskGB}} GB of disk
{{- end}}
{{end}}
## Rules

1. **The key is a secret.** It is in the environment variable `KERNESS_KEY`. Do not print it, and never write it into a file, a commit, a Dockerfile, a workflow or a message. Do not put it into a command line either: others on the computer can read those. If it is missing, ask the person to set it, not to paste it into the chat.
2. **You cannot put anything on the internet.** Only the person decides that, with *Publish*. When the app runs, say so and name the instance and the port.
3. **You cannot delete anything,** stop an instance, open a terminal, upload files or ask for the values of variables. Do not look for a way around that: ask the person. The code that you deploy can read its variables, because it needs them. Never let it show, return or log them, also not to look for an error.
4. An instance can have data that is worth something. Do not connect another repository to an instance that has an app already, unless the person asked for that.

## Prepare the repository

- It is at GitHub, and what you want to deploy is pushed. Only pushed commits are built.
- A `compose.yaml` or a `Dockerfile` in its root, or in one folder, is used when there is one. Without them, [Railpack](https://railpack.com) builds the usual apps in Node.js, Bun, Python, PHP, Java, .NET, Go, Ruby, Rust and others. So write a `Dockerfile` only if that does not work. No submodules, no Git LFS.
- Each build runs in a new machine without the files and the databases of the instance, and has 30 minutes. What changes a database, such as migrations, belongs into the start of the app.
- The variables of the app are there during the build. A `Dockerfile` gets only those that it names with `ARG`, and they stay readable in the image: no secrets there. What begins with `NEXT_PUBLIC_` or `VITE_` ends up in the pages, where everybody can read it.
- The app listens on `0.0.0.0`, not on `localhost`, and at the port in the variable `PORT`. With a Compose file, publish the port yourself, for example `"3000:3000"`.
- The app answers HTTP at that port within 90 seconds after its start. Any answer counts. Without one, the deployment fails and the old version goes on.
- Files that must stay go to `/data`. Everything else in the container is lost with the next version. A Compose file has its own volumes.
- For a moment, the old and the new version run at the same time. Changes of a database have to allow that.
- Secrets come from variables. List their names, without values, in `.env.example`, and keep `.env` in `.gitignore` and `.dockerignore`.
- Taken ports: 3466, 3900, 61001, 61002.

## The short way

A script does all of the steps below for the repository of the current folder. It needs `sh`, `git` and `curl`, on Windows for example in Git Bash.

```sh
export KERNESS_URL={{.Address}}
printf 'header = "Authorization: Bearer %s"\n' "$KERNESS_KEY" | curl -fsS --config - "$KERNESS_URL/kerness-deploy.sh" -o ~/.kerness-deploy.sh
sh ~/.kerness-deploy.sh my-app --port 3000
```

It makes the instance `my-app` if it does not exist, connects the repository, deploys the newest pushed commit, shows the log, and ends with:

| Exit code | Meaning |
|---|---|
| 0 | The new version runs |
| 1 | The deployment failed, or the server refused something. The reason is in the last lines |
| 2 | Wrong use |
| 3 | The person has to do something first, such as adding a deploy key at GitHub. Then run it again |

`sh ~/.kerness-deploy.sh --help` shows more. `sh ~/.kerness-deploy.sh api GET /api/projects` sends one call.

## Step by step

This function sends the key without showing it to other programs:

```sh
export KERNESS_URL={{.Address}}
kerness() { # METHOD PATH [JSON, or @FILE]
  if [ $# -gt 2 ]; then set -- "$1" "$2" -H 'Content-Type: application/json' --data-binary "$3"; fi
  method=$1; address=$KERNESS_URL$2; shift 2
  printf 'header = "Authorization: Bearer %s"\n' "$KERNESS_KEY" | curl -sS --config - -w '\nHTTP %{http_code}\n' -X "$method" "$@" "$address"
}
```

Answers are JSON. An error has a status from 400 on, and `{"error":"..."}` says what is wrong.

**1. Look at the key and at what is there**

```sh
kerness GET /api/key
kerness GET /api/projects
```

If you do not know how the repository is built, ask. It only reads the code, which has to be public, or to be named with `"via":"github"`, see step 5. Not more than 30 times in 10 minutes, and one after the other.

```sh
kerness POST /api/detect '{"repository":"OWNER/NAME","branch":"main","folder":"."}'
```

`kind` in the answer is `docker`, `compose`, `railpack`, or `static` for a website without a server program, and empty when nobody can tell. `port` and the commands are a guess that you can change, and `variables` are the names in an example file. A key of a person who may not make instances gets 403 here. Then leave it out.

**2. Make an instance,** if there is none for this app. A name has lowercase letters, digits and hyphens, and becomes a part of its address later. Disk is at least 5 GB. The memory is for the running app, because builds have their own. The answer can take some minutes. If the connection ends before, look at the list until the instance is `running`, and do not make it again.

```sh
kerness POST /api/projects '{"name":"my-app","image":"ubuntu/26.04","limits":{"cpu":1,"memoryGB":2,"diskGB":10}}'
```

**3. Set variables,** if the app needs some. Those that you do not name stay as they are. `GET` shows the names only, and nobody can read the values again. Write them to a file outside of the repository, so that they are not in the command line, and delete it afterwards:

```sh
kerness PUT /api/projects/my-app/app/variables '{"env":{"LOG_LEVEL":"info"}}'
kerness PUT /api/projects/my-app/app/variables "@$HOME/.kerness-variables.json"
```

**4. Add a database,** if the app needs one: `postgres`, `mysql` or `redis`. The app gets the address in `DATABASE_URL` or `REDIS_URL`. The first one of an instance takes some minutes: wait until its `state` under `databases` in step 6 is `running`.

```sh
kerness PUT /api/projects/my-app/app/databases/postgres
```

**5. Connect the repository.** This also starts the first deployment. `kind` is `auto`, `railpack`, `docker` or `compose`, `folder` is where the code of the app is, and with `follow` each push is deployed. `buildCommand`, `startCommand` and `version` (of the language, such as `22`) are for Railpack, which finds out what is empty. Send all of these fields each time, with what step 6 shows for those that stay: a field that is missing is emptied.

```sh
kerness PUT /api/projects/my-app/app '{"repository":"OWNER/NAME","branch":"main","private":false,"folder":".","kind":"auto","port":3000,"follow":true,"buildCommand":"","startCommand":"","version":""}'
```

For a private repository there are two ways. If `mayReadGitHub` in step 1 is true, and the person has connected their account on the page *GitHub* of the dashboard, add `"via":"github"`, and nothing else is needed. Otherwise, send `"private":true`. Then `key` in the answer of step 6 is the public half of a deploy key. Show it to the person, who adds it at `https://github.com/OWNER/NAME/settings/keys/new`, without write access. Then deploy.

**6. Wait for the deployment.** The newest one comes first in `deployments`. Ask every 3 seconds, not more often, until its `state` is `ready` or `failed`. Before that it is `waiting`, `building` or `starting`. A build can take 10 minutes and more, and waits for the builds of others.

```sh
kerness GET /api/projects/my-app/app
```

With `"draft":true` in the answer, a person began to set the app up in the dashboard and did not finish, so nothing is deployed yet. Ask them, or finish it with step 5: without `draft` in it, the app is set up and deployed.

If there is no new deployment after a minute, `error` in this answer says why, for example that GitHub refuses the deploy key.

**7. Read what went wrong.** `error` of the deployment has the reason in short, and its log all of it. The number is `number` of the deployment. `output` is what the running app has written.

```sh
kerness GET '/api/projects/my-app/app/log?deployment=1'
kerness GET /api/projects/my-app/app/output
```

What the instance has used, for example whether its memory was full:

```sh
kerness GET '/api/projects/my-app/stats?range=1h'
```

With the header `Accept: text/plain`, the log and the output come as plain text.

| What you see | What to do |
|---|---|
| The build fails | Read the log, fix it, push. If Railpack does not find out how, set `buildCommand` and `startCommand`, or write a `Dockerfile` |
| No answer at the port | The app listens at another port, only at `localhost`, or ends at its start. Read the output |
| The build runs out of memory | A build has at most 4 GB. Make it smaller, for example with fewer steps at the same time |
| The app runs out of memory | Ask the person for more memory for the instance |
| The instance is stopped | Start it, see below |

**8. Deploy again** after a push. With `follow`, the VPS finds each push itself within a minute.

```sh
kerness POST /api/projects/my-app/app/deploy
```

**Start or restart the instance** itself, only when it is off or hangs:

```sh
kerness POST /api/projects/my-app/state '{"verb":"start"}'
kerness POST /api/projects/my-app/state '{"verb":"restart"}'
```

**9. Tell the person** the name of the instance and the port, and that they can open it with *Publish* in its menu.

## A static site

The VPS runs the build command in a container of its own, and shows the files of one folder. There is no server program, no database and no port.

```sh
kerness GET /api/sites
kerness POST /api/sites '{"name":"my-site","repository":"OWNER/NAME","branch":"main","private":false,"command":"npm ci && npm run build","output":"dist","singlePage":true}'
kerness GET '/api/sites/my-site/log?deployment=1'
```

- `command` can be empty: then the files are shown as they are. `output` is the folder to show, `.` for all. With `singlePage`, addresses without a file show `index.html`.
- A new site is built at once, and then after each push. The list has the `deployments` of each site, with `state` and `error` as above.
- Private repositories work as above, with `via` or `private`. The variables of the build go into `env`, for example `"env":{"VITE_API":"https://api.example.com"}`. Visitors can read what the build writes into its files, so no secrets.
- To change something, send all fields again. Variables that you leave out stay. To build once more, deploy.

```sh
kerness PUT /api/sites/my-site '{"repository":"OWNER/NAME","branch":"main","private":false,"command":"","output":".","singlePage":false}'
kerness POST /api/sites/my-site/deploy
```

## A function

A function is a small program that runs only while somebody calls it: for a webhook, a bot, or a task that runs by a schedule. It is called with HTTP, or by the VPS itself. It has no disk of its own, and is ended after some minutes without a call, so whatever must stay belongs into a database elsewhere. It is made for short work: a call may take 300 seconds at most.

In Node.js, the file exports a function that gets a `Request` and returns a `Response`, a text, or anything that becomes JSON. In Python, it has `def handler(request)` with `request.method`, `.path`, `.query`, `.headers`, `.text()` and `.json()`. It returns a text, anything that becomes JSON, or a tuple of that with the status and the headers. An `app` for WSGI, such as one of Flask, works too.

```sh
kerness GET /api/functions
kerness POST /api/functions '{"name":"hello","config":{"runtime":"node","entry":"index.mjs","code":"export default async request => ({ method: request.method })","memoryMB":128,"timeout":30,"concurrency":10,"schedules":[]},"env":{"GREETING":"hello"}}'
kerness POST /api/functions/hello/try '{"method":"POST","path":"/webhook?test=1","body":"{\"a\":1}"}'
```

- `runtime` is `node` or `python`. `entry` is the file with the function. Short code goes into `code`. For more, leave it out and send `"repository":"OWNER/NAME","branch":"main","folder":"."`, with `via` or `private` as above. The packages of a `package.json` or a `requirements.txt` in that folder are installed, and each push is deployed.
- `memoryMB` is from 64 to 1024 and for all calls at a time. `concurrency` is how many there may be. Others get 429.
- A schedule is `{"cron":"0 3 * * *","zone":"Europe/Berlin","path":"/nightly"}`. The VPS then calls that path with `POST`, with the header `kerness-trigger: schedule`, which nobody outside can send.
- A new function is deployed at once. The list has the `deployments` of each, with `state` and `error` as above, and `live` is the number of the one that answers. `lastRuns` are the last calls by a schedule or by `try`. A call with `try` is a real one, with all that the function does.
- To change something, send the whole `config` again. Variables that you do not name stay, and each change of them is deployed.

```sh
kerness PUT /api/functions/hello '{"config":{"runtime":"node","entry":"index.mjs","code":"export default () => \"hello\"","memoryMB":128,"timeout":30,"concurrency":10,"schedules":[{"cron":"0 3 * * *","zone":"Europe/Berlin","path":"/nightly"}]}}'
kerness GET /api/functions/hello/env
kerness PUT /api/functions/hello/env '{"env":{"GREETING":"good morning"}}'
kerness POST /api/functions/hello/deploy
kerness GET '/api/functions/hello/log?number=1'
kerness GET /api/functions/hello/output
kerness GET '/api/functions/hello/stats?range=1h'
```

Only the person can publish a function, go back to an earlier version, or delete it. A function that only runs by a schedule does not have to be public.

## All calls that are open to keys

| Call | What it does |
|---|---|
{{range .Routes}}{{.}}
{{end}}
Everything else answers 403, whether it exists or not. 401 means that the key is wrong, has ended or was taken back: ask the person for a new one. 429 means that you ask too often: wait a minute. 503 means that the dashboard is being updated: try again in a minute.
