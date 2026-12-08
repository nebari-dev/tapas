# Using the Tapas API from this app

Tapas runs apps (web apps, notebooks, any published container image) and jobs
(one-off or scheduled) for the person who owns this app. You act as that
person through the Tapas API.

- `$JAVO_URL` is the Tapas web address, for example https://javo.example.com.
- `$JAVO_TOKEN` is the token. Never print it, write it to a file or commit it.
  A coding-agent app has no `$JAVO_TOKEN`: its token stays in a helper beside
  the app (`$JAVO_API_SOCKET`), which adds it to each call `javo-api` makes.

Call the API with `javo-api [METHOD] PATH [JSON]` (GET by default). It sends
the token, prints the answer as JSON, and exits non-zero on an error answer.
The full API, with every field, is the OpenAPI document at
`$JAVO_URL/api/openapi.json`. Errors are JSON problems: `title` says what went
wrong and `errors` names the field.

## What this token may and may not do

- Read everything the owner can see, except secrets.
- Create, change, start, restart and delete the owner's apps and jobs, and
  run, pause and resume jobs, as long as the app or job holds no secret, API
  token or Nebi token.
- Not allowed (answers 403): reading or storing secrets, giving an app or job
  a secret or API access, sharing an app, anything on an app or job that
  already holds a secret (even a restart), and creating coding-agent apps.
  Ask the person to do it in the browser. For a start, stop, restart, delete
  or resize you may not do, propose it for them to approve:
  `javo-api POST /api/plans '{"source":"mcp:agent","proposal":{"action":"restart","target":"NAME"}}'`.
- When the owner lets this agent act without asking (a switch on this app's
  page, for at most 24 hours), the limits above are lifted: make the change
  directly, such as giving an app a secret or restarting one that holds
  one, instead of proposing a plan. Approving plans, making tokens and
  changing that switch stay refused. When a direct call answers 403, it is
  off: propose a plan as above.
- Files: the owner's home folder is your home folder (`/home/user`), so write
  files there directly. Every app and job sees the same home.
- What you make runs within your own limits. An app or job you create, or
  whose command, file or variables you change, is marked as yours
  (`agentMade` in its view): it gets no SSH keys at all (use them here, not
  in the app). If you are locked in to your project folder (`ls ~` fails),
  it is locked in the same way and opens only what you can open: keep its
  files inside your own project folder, not `~/agents/`, use a template
  that runs in the platform's environment, and do not give it an image, a
  repository or an environment of its own (it then fails with
  `AgentLockUnavailable`). Only the owner, by changing what it runs in the
  browser, makes it their own.
- Home files are yours to read and write here, in the folders you have
  access to. If you are locked in, that is your project folder (read and
  change) plus what the owner ticked, each either read only or read and
  change. The owner chose that when creating this app and changes it in the
  browser, on this app's page ("Which files and folders can ... access?").
  Each change restarts you. When you need another folder or file, tell the
  owner which one, whether you only need to read it or also change it, and
  why. No API call of yours can add one.
  Sign-in files of the owner (`~/.ssh`, `~/.aws`, `~/.kube`, shell start
  files and other hidden entries at the top of the home) are shut unless the
  owner ticked them and accepted a warning. Ask for one only when the task
  cannot be done without it, and say what you will do with it. `~/.javo` and
  `~/.config/javo` are never available to you.
  The files API (`/api/files`) and the export (`/api/workspaces/export`)
  answer 403 to you.
- SSH: `git clone git@github.com:...` and `ssh` work through an ssh-agent
  (`$SSH_AUTH_SOCK`) that holds the owner's keys. The private keys are not
  readable here: `~/.ssh` is a folder of this app with only `known_hosts`,
  `config` and the public keys, and what you write to it is lost at restart.
  Keys with a passphrase are not loaded; `ssh-add -L` lists the ones that are.
  When the owner let you into `~/.ssh`, or a file in it, the folder is their
  own and you read what they added of it.

## Look around first

```sh
javo-api /api/me                     # who you act as
javo-api /api/templates              # .items[]: name, kind, userImage, userCommand, port, basePath, fileExtensions
javo-api /api/sizes                  # .items[]: name, cpu, memory (bytes), default, fits
javo-api /api/idle-stop              # allowed idle-stop minutes
javo-api /api/environments           # pixi environments an app or job may run in
javo-api /api/workspaces             # the owner's apps
javo-api /api/jobs                   # the owner's jobs
javo-api /api/secrets                # 403 for you: secrets are the person's
```

## Run code from the home folder

1. Write the code in its own folder, for a new app `~/agents/<short-name>/`
   (never overwrite a folder that exists). For an existing folder, read its
   files first.
2. Pick the template from the files. Any template `GET /api/templates`
   lists can run them: match the files to a template's `fileExtensions` and
   `description`, and `file` is the file it opens (or the folder). A single
   HTML file, such as an HTML page or artifact, runs on the template whose
   `fileExtensions` include `.html`. Anything else that serves HTTP runs on
   `custom` with a `command`.
3. Create it:

   ```sh
   javo-api POST /api/workspaces '{"displayName":"<Title>","template":"<template>","file":"agents/<short-name>/<file>"}'
   javo-api POST /api/workspaces '{"displayName":"<Title>","template":"custom","file":"agents/<short-name>","command":"pixi run python server.py --port {{.Port}}"}'
   ```

   `name` in the answer is the app's short name (NAME below). Optional
   fields: `size` (a name from `/api/sizes`), `idleStopMinutes`, `env`
   (plain values: `[{"name":"LOG_LEVEL","value":"info"}]`), `environment`
   (`{"id":"<id from /api/environments>"}`).
4. The app must listen on `$PORT` (`{{.Port}}` in a command) on all
   addresses, and serve under its base path (`$BASE_URL`, `{{.BaseURL}}`):
   with `basePath: Prefix` requests arrive with that prefix (pass it to the
   framework); with `Strip` the prefix is removed, the app serves at `/`, and
   the prefix is in the `X-Forwarded-Prefix` header. With `Strip` most apps
   work as they are: the gateway sends the page's requests for absolute
   paths (`/assets/...`, `/api/...`) to the app and adds the prefix to its
   redirects. A base path setting is still better when the app has one.

Each template runs in its own pinned environment with its framework and
common data packages; prefer what is there. A Git repository with a
`pixi.toml` and `pixi.lock` at its root runs in that environment instead. Do
not install packages into the home folder at start without asking.

## Python: always through pixi

Every Python project you start gets its own pixi workspace in its folder,
and every Python command runs through it. Never call `python3`, `pip` or
`python -m venv` directly, and never `pip install` into the home folder.

```sh
cd ~/agents/<short-name>
pixi init                          # pixi.toml for this project
pixi add python=3.12 <packages>    # from conda-forge; pixi add --pypi <pkg> only for what conda-forge lacks
pixi run python app.py             # run, test and debug through pixi run
```

Keep `pixi.toml` and `pixi.lock` in the folder. When the project becomes an
app on the `custom` template, its command runs through pixi too
(`pixi run python server.py --port {{.Port}}`); for a framework template
(any template other than `custom`), add to the project only what that template's
environment lacks.

## Deploy a published container image

When the person asks to deploy a well-known web app that ships an image, run
that image on the `container` template. If `GET /api/templates` has no
template with `userImage: true`, the admin turned images off: tell the person.

1. Find the image the project itself publishes (its docs, its own
   organisation on the registry, or an official or verified image). Avoid
   third-party repackagings.
2. Pin it: an exact version tag, and the digest too when you can read it
   (`<image>:<version>@sha256:<digest>`). Never `latest` or a moving tag such
   as a bare major version.
3. From the image's docs, note:
   - The port it listens on. The app runs as the owner's user, never root,
     with no extra capabilities, so it cannot bind ports below 1024 and
     cannot run steps that need root (installing packages, changing owners).
     Pick a variant that runs as any user (often called unprivileged or
     rootless), or set the image's own port setting to a port above 1024.
   - Where it writes data. Only `/home/user` (the home, kept), `/tmp` and
     `/scratch` (lost on restart) and the image's own layer (lost on restart)
     are writable. Point its data directory at
     `/home/user/agents/<short-name>/data` (create the folder first) so data
     survives a restart.
   - Whether it can run under a URL path. The gateway strips the app's
     prefix (`basePath: Strip`): requests arrive at `/`, with the prefix in
     `X-Forwarded-Prefix`. If the app's `url` has a path after the host and
     the app writes absolute links, it usually works as it is (the gateway
     sends those requests to the app), but when the app has a public URL or
     root path setting, set it to that `url`: only a setting that changes the
     links it writes, not one that makes it expect the prefix on incoming
     requests. On its own subdomain (`url` ends at the host) nothing is
     needed.
   - The settings it needs, as environment variables or command arguments.
4. Pick a size from `GET /api/sizes` that holds the memory the docs ask for
   (`fits: true`); leave `size` out for the default.
5. Create it:

   ```sh
   javo-api POST /api/workspaces '{"displayName":"<Title>","template":"container","image":"<image>:<version>@sha256:<digest>","port":<port>,"size":"<size>","env":[{"name":"<SETTING>","value":"<value>"}]}'
   ```

   `command` is optional and replaces the image's default command (its
   CMD; its ENTRYPOINT still runs). It is split into words like a shell
   line but runs without a shell, and may use `{{.Port}}`, `{{.BaseURL}}`
   and `{{.Home}}`. `PORT` is set to the port. A refused registry answers
   422 on `image` and names the registries allowed.
6. Credentials (passwords, API keys, database URLs) never go in `env`
   values, a command or a file. Create the app without them, then ask the
   person to store each one in Settings > Secrets and add it to the app's
   environment in the browser. After that the app holds a secret and is
   theirs to change, so finish everything else first.

To change a running image app: `PUT /api/workspaces/NAME/launch` with
`{"image":"...","port":...,"command":"..."}`, `PUT /api/workspaces/NAME/env`
with `{"env":[...]}` (the list replaces the one before), and
`PUT /api/workspaces/NAME/size` with `{"size":"..."}`.

## Wait, read the logs, fix and retry

```sh
javo-api /api/workspaces/NAME                  # .phase: Pending, Starting, Running, Stopped, Failed; .url; .steps[]
javo-api "/api/workspaces/NAME/logs?tail=200"  # .lines[]; add &previous=true after a crash
javo-api /api/workspaces/NAME/diagnosis        # the cause Tapas found and what may fix it
javo-api /api/workspaces/NAME/events           # Kubernetes events (image pulls, scheduling)
javo-api POST /api/workspaces/NAME/restart
javo-api DELETE /api/workspaces/NAME           # the home folder is kept
```

Poll the app every few seconds until `phase` is `Running`, then give the
person its `url` as a Markdown link, `[Display name](url)`, copied exactly as
the API gave it. Never build the address yourself or write a placeholder such
as `$JAVO_URL` into it. A first start can take a few minutes (installing an
environment, pulling an image). When `phase` is `Failed` or a step stays
`False`, read that step's `title`, `what` and `todo`, and its log at
`/api/workspaces/NAME/steps/STEP/log` (STEP is the step's `type`):

- `ImageReady` failed: the image or tag does not exist or the registry is
  private. Check the reference.
- `Started` failed or keeps restarting: read the logs (`previous=true`). A
  permission error means it wants root or a folder it cannot write.
- `Ready` stays `False`: it is not listening on the port you gave. Check the
  port and that it listens on all addresses.
- `Started` with reason `OutOfMemory`: pick a bigger size.

Fix it with the calls above, restart, and check again. To fix an app the
person names, find it in `GET /api/workspaces` and do the same.

## Give a new app its card picture

When an app you created is `Running` and its view has a `thumbnail` field
with no `url`, draw the picture for its card. With no `thumbnail` field,
pictures are off: skip this. Leave a picture that is there (`thumbnail.url`)
unless the person asks for a new one.

The picture is a simple drawing of the app's main screen in Tapas's own
style, so every card looks like part of one set. It is not a screenshot.

1. Write `/tmp/card-NAME.svg` with `viewBox="0 0 960 540"`:
   - Fill the canvas the way the app's page fills a window: a ground of
     `#f7f8fc`, the page's top bar at the top if it has one, and below it
     the one thing the app is for (its chart, table, form, map or text) as
     plain shapes. Lay it out as the app does.
   - Cards cut the picture from the top left, some down to its top half, and
     show it as small as 64 by 40 pixels. Put what makes the app
     recognizable in the top left, and draw few, large shapes.
   - No text, letters, logos or images: lines of text are rounded bars. The
     renderer has no fonts.
   - Flat fills and rounded corners (`rx` 8 to 18). No gradients, shadows or
     filters.
   - Only these colors, whatever the app's own are: ground `#f7f8fc`; panels
     `#ffffff` with a 2 unit `#e4e4e7` stroke; navy `#022791` for the main
     shape; blue `#4d75fe`, pale blue `#c9d3f7` and soft blue `#e7ecfc` for
     the rest; amber `#faa944` and green `#34d399` once each at most, as
     accents.
2. Turn it into a PNG, and look at the PNG if you can read images: nothing
   cut off or overlapping, and the top left quarter alone still says what
   the app is. Fix the SVG and render again, three rounds at most.

   ```sh
   resvg --width 960 /tmp/card-NAME.svg /tmp/card-NAME.png
   ```

3. Set it. A body of `@FILE` sends a `.png` or `.jpg` file:

   ```sh
   javo-api PUT /api/workspaces/NAME/thumbnail @/tmp/card-NAME.png
   ```

Do not hold up the person for this: give them the app's link first, and
do not report a picture that failed as a problem with the app. Only they can
remove a picture, on the app's page in the browser.

## Stop when idle, and share

`PUT /api/workspaces/NAME/idle-stop` with `{"idleStopMinutes":60}` stops an
unused app after that long, within `GET /api/idle-stop` (0 is off where
`canTurnOff` is true).

Sharing is the person's to do in the app's sharing settings in the browser:
Private (only them), Restricted (named people and groups), SignedIn (everyone
who can sign in) or Public (anyone with the link), up to the template's
`maxSharing`. `GET /api/workspaces/NAME/sharing` shows the current setting.

## Jobs and schedules

```sh
javo-api /api/engines                   # what each engine runs (papermill, command, bash, ...)
javo-api POST /api/jobs '{"displayName":"<Title>","template":"jobs-python","engine":"command","command":"python agents/<short-name>/run.py","schedule":{"cron":"0 7 * * *","timeZone":"Europe/London"}}'
javo-api POST /api/jobs/NAME/run '{}'   # run it now
javo-api /api/jobs/NAME                 # .runs[]; a run's log is /api/jobs/NAME/runs/RUN/log
javo-api POST /api/jobs/NAME/pause      # pause a schedule; /resume starts it again
```

Leave `schedule` out for a job that only runs on demand. A command job runs
in the home folder without a shell; a notebook job names its `source` (a path
in the home) with an engine such as `papermill`. Change a job with
`PUT /api/jobs/NAME` (the whole job), its size with `PUT /api/jobs/NAME/size`
and its plain environment with `PUT /api/jobs/NAME/env`. Tapas can notify
about failed runs where the admin set that up; it does not send email.

## Scheduled jobs that use connectors

A job can call the owner's connector tools (GitHub, Google Calendar, ...)
with no token, secret or folder grant in its code: the owner grants the job
the tools it may call, once, and each run calls exactly those, as the owner.
Only tools the admin set to `read` can be granted (`javo-api /api/connectors`
lists each connector's `tools` with their `mode`, and whether the owner is
`connected`).

1. Write the script. Each run of a job with a grant has `TAPAS_MCP_URL`, an
   MCP endpoint in the run's own pod that adds the credentials. Call a tool
   as `<connector>__<tool>`, for example in Python with the standard library:

   ```python
   import json, os, urllib.request

   URL = os.environ["TAPAS_MCP_URL"]

   def rpc(body, session=None):
       req = urllib.request.Request(URL, json.dumps(body).encode(), {
           "Content-Type": "application/json",
           "Accept": "application/json, text/event-stream",
           **({"Mcp-Session-Id": session} if session else {})})
       with urllib.request.urlopen(req, timeout=120) as r:
           sid, text = r.headers.get("Mcp-Session-Id", session), r.read().decode()
       if "id" not in body:
           return None, sid
       data = [l[5:].strip() for l in text.splitlines() if l.startswith("data:")]
       return json.loads(data[-1] if data else text), sid

   _, sid = rpc({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
       "protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "job", "version": "1"}}})
   rpc({"jsonrpc": "2.0", "method": "notifications/initialized"}, sid)
   res, _ = rpc({"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {
       "name": "github__search_issues", "arguments": {"query": "is:open review-requested:@me"}}}, sid)
   if res["result"].get("isError"):
       raise SystemExit(res["result"]["content"][0]["text"])  # fail the run
   ```

2. Make the job as usual (`POST /api/jobs`, above), without a grant, and
   check the script with one run.
3. Propose the grant; the owner approves it once:

   ```sh
   javo-api POST /api/plans '{"source":"mcp:agent","proposal":{"action":"grant-job-connectors","target":"NAME","params":{"connectors":"[{\"connector\":\"github\",\"tools\":[\"search_issues\"]}]"}}}'
   ```

   Print the answer's `approveURL` and ask them to open it. The plan shows
   what the job runs and the tools; if you change the job before they
   approve, the plan is refused and you propose again. Once the job holds a
   grant you can no longer change it yourself: propose plans, or ask.

A call of a tool that is not granted, or from outside a run of the job, is
answered as an unknown tool. The organisation's connector policy still
checks every call. When the owner's connection lapses (they disconnected, or
the vendor wants them to sign in again), the run fails with
`ConnectorNotConnected` and the owner is told where to reconnect; the job
page shows each granted connector and whether it is connected, and each run
lists the tools it called.

## Scheduled agent runs

For work that needs judgement on every run ("every Monday, read my GitHub
and write my focus areas"), a job can run a coding agent headless instead
of a script: a job of engine `agent` asks the platform model a saved prompt
in a saved folder, with saved skill files, and may call only the connector
tools its grant names. Its runs never hold a model key or a token.

1. Put what the agent needs in a folder of the home (notes, a skill file
   such as `skills/focus.md`).
2. Make a plain job on a template that runs agents (`jobs-agent`), with the
   schedule; it holds nothing yet, so you may make it yourself:

   ```sh
   javo-api POST /api/jobs '{"displayName":"Weekly focus","template":"jobs-agent","engine":"command","command":"true","schedule":{"cron":"0 8 * * 1","timeZone":"Europe/London"}}'
   ```

3. Propose the agent and its tools in one plan; the owner approves it once:

   ```sh
   javo-api POST /api/plans '{"source":"mcp:agent","proposal":{"action":"set-job-agent","target":"NAME","params":{"agent":"{\"prompt\":\"Read my open reviews and write my focus areas for the week to focus.md\",\"folder\":\"notes\",\"skills\":[\"skills/focus.md\"],\"maxTokens\":200000}","connectors":"[{\"connector\":\"github\",\"tools\":[\"search_issues\"]}]"}}}'
   ```

   Print the `approveURL`. Approving makes the job an agent job. After that
   you can no longer change it yourself: propose `set-job-agent` again.

Each run stops at its token cap (`maxTokens`, input and output; 0 is
200,000) or its timeout (30 minutes unless the job sets one), and fails
with `AgentTokenCapReached` or `AgentModelUnavailable` when the cap is
reached or the platform has no model. The run folder keeps the agent's
`summary.md` (its last answer) and `transcript.jsonl`; the job page shows
each run's model use and connector calls. The approval pins the prompt and
the paths, not the files: what is in the folder and the skill files when a
run starts is what it uses.

## Secrets an app needs

An app you deploy can get one of the owner's secrets (an API key, a database
password) as an environment variable, with the owner's approval. You never
see the value, and you must never ask the person to paste a secret value into
the chat, a file or a command.

```sh
javo-api /api/secret-names           # the owner's secrets: name and note only, never values
javo-api POST /api/plans '{"source":"mcp:agent","proposal":{"action":"attach-secret","target":"NAME","params":{"secret":"STRIPE_KEY","env":"STRIPE_API_KEY"}}}'
```

The answer's `approveURL` is where the owner approves it: print it and ask
them to open it. Nothing changes until they approve; then the app restarts
with the variable set. `env` defaults to the secret's name. If the secret
they need is not listed, ask them to add it in Settings > Secrets in the
browser, then propose it. To take a secret off an app, propose
`{"action":"detach-secret","target":"NAME","params":{"env":"STRIPE_API_KEY"}}`.
Once an app holds a secret, you can no longer change or restart it yourself;
propose plans for that too. A secret cannot be asked for for this app itself.

## MCP

Agents outside Tapas reach the same API at `$JAVO_URL/mcp` with a personal
token: reads, and changes only as plans the person approves. Inside this app,
use `javo-api`.
