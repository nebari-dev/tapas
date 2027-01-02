---
title: Audit
description: Read audit events under Admin > Audit, turn the page off, filter the list, send Tapas's events to an audit log, and read every application's events from it.
sidebar:
  order: 10.8
---

Tapas writes an event when someone does something that matters, and platform admins and auditors can read them under **Admin > Audit**. With an audit log set up, the page lists every application's events, not only Tapas's. The page is on by default.

## Turn it off

```yaml
config:
  audit:
    page:
      enabled: false
```

Then `helm upgrade` the release. With the page on, platform admins get an **Audit** tab in Admin, and so do auditors. With it off there is no tab, the page's address says the page is off, Tapas never asks the audit route who is an auditor, and both audit routes answer 404.

The setting only controls the page. Events are written whether it is on or off.

## Who can read it

- **Platform admins**, from the browser or with an `admin` API token. They see every application's events when the audit route admits them too, and Tapas's own otherwise.
- **Auditors**: anyone the [audit route](#read-every-applications-events) admits. On a Nebari deployment that is a member of the Keycloak group `/auditors`. An auditor does not have to be a platform admin. One who is not sees **Audit** in the sidebar, and reads every application's events from the browser. An auditor's API token reads nothing here.

Everyone else is refused, and so is an app's or a job's token. Without an audit route set, there are no auditors, and the page shows platform admins Tapas's own events.

Someone who is not an auditor and opens the page by its address is told why: they are not admitted, they need to sign in again, or the audit route could not be asked, with **Try again**.

## What an event holds

Newest first, each line shows when, who, the action (such as `app.create`), the object and whether it was allowed or refused. With every application's events, it shows the application too. Open a line with its arrow to see more, and only what the event has:

- **App:** the application it happened in, such as `tapas`.
- **Who:** the person's name, the system component, or an app, and the person's subject when Tapas knows it.
- **How:** a browser session, an API token (with the token's ID), a system component, or a trusted agent, which is a coding agent its owner let act without asking.
- **Object:** its kind and name, or its ID when it has no name, and its owner.
- **Operation:** for a connector call, the tool that was called.
- **Result:** allowed or refused.
- **Outcome:** how it ended, as a fixed word such as `ok`.
- **Count** and **Size:** how many things, and how many bytes, it was about.
- **Address:** for a sign-in, the address it came from.
- **Exact time.**
- **Conflict:** see [Two versions of one event](#two-versions-of-one-event).

## What is recorded

Events come from the places in Tapas that change something or use a right. The main kinds, with an example action each:

| Kind | Example actions |
|---|---|
| Sign-in | `session.create` |
| People, groups and local accounts | `person.create`, `person.notices.set` (a person choosing what they are told by email and in Slack), `group.create`, `account.put` |
| Apps | `app.create`, `app.delete`, `app.admin_open` (an admin opening another person's app), `app.agent_use` (the chat sending a request to an app of its person's: one event when it is sent, one when the app answered or did not), `app.start_on_open` (a person opening a shared app that stopped when idle, which starts it) |
| Jobs | `job.create`, `job.update`, `job.run`, `job.cancel`, `job.delete` |
| Templates | `template.put` |
| Connectors | `connector.call`, `connector.disconnect`, `connector.refresh_failed`, `connector.share`, `connector.share_confirm`, `connector.share_places`, `connector.share_renew`, `connector.unshare`, `connector.use` |
| API tokens and agent access | `token.create`, `token.revoke`, `agent_access.revoke` |
| Secrets | `secret.create`, `secret.set_value`, `secret.delete` |
| AI settings | `ai.settings.update`, `ai.models.update` |
| Files in a home folder | `file.read`, `file.save`, `file.delete`, `file.delete_folder`, `file.upload` |
| Homes and backups | `home.resize`, `backup.run` |
| Posts in a Slack channel, by a person's agent, and answers they share | `slack_post.post` (what became of a press of **Post** or of a share button), `slack_post.cancel` |

The list is not complete, and the Action filter below takes any action. Most actions are a kind and a verb, such as `app.create`. A plan that someone approves, rejects or that fails is listed as `plan.applied`, `plan.rejected` or `plan.failed` on the object it was about. A change the person's own coding agent [made without asking](/using/chat/#what-pi-does-without-asking) is listed the same way, with `decided_by` `at_once` in its detail.

## What is not recorded

- **File names and paths.** A file event names no file or folder. Events from Tapas 0.5.46 and earlier did hold a path in the database; an upgrade removes it (see [Upgrades](/admin/upgrades/#changes-that-cannot-be-undone)). There are two exceptions, which the page and the export leave out. The rows of `app.agent_use` hold in the database the method, the path in the app (without what follows a `?`) and the status, which may name a file. Those of `slack_post.post` and `slack_post.cancel` hold the Slack channel and the name (not the path) and SHA-256 of each file posted there, or that would have been; never the text.
- **Refusals, apart from connector calls.** A call to a connector that Tapas refuses is recorded as refused. No other refusal is recorded today, so a refused result means a connector call.

## Filters

The filters sit in one bar above the events: **Person**, **Action**, **Result** and **When**. The others are under **Add filter**, and each one you add shows in the bar with × to remove it. **Clear all** removes every filter.

Every filter matches exactly. A text filter takes effect when you press Enter or leave the field, not as you type, so `app.create` finds that action and `app` finds none.

- **Person:** search for a person and pick them, or type a name and press Enter. You can type the name of someone the directory no longer lists, such as a person who has left.
- **Action:** for example `app.create`.
- **Result:** all, allowed or refused.
- **When:** any time, the last 24 hours, 7 days or 30 days, counted back from when you choose it, or a **Custom range**:
  - **From** and **To:** calendar days in your own time zone. To includes the whole day you choose. From later than To is refused on the page and nothing is asked of the server.
- Under **Add filter**:
  - **App:** the application, for example `tapas`. It suggests the applications already listed. It is offered only when the page lists every application's events.
  - **Object kind:** for example `app` or `job`.
  - **Object ID:** the ID of one object.

Changing a filter starts again from the newest events. **Show more** loads older ones while there are any. The filters are part of the page's address, so you can bookmark a filtered list or send it to another auditor.

Every application's events are searched a stretch of time at a time, so a page can come back short or empty while older events may still match. Then the page keeps looking on its own, up to three more stretches, and says how far back it got, such as "Searched back to Nov 10, 2026". **Stop looking** ends it early. If it still has found nothing, it offers **Keep looking**. When it has reached the end, it says no events match.

### What the page tells you about the list

Above the events, the page says where they come from, and what is missing:

- **Every application's events, read from the audit log.** The audit route admitted you.
- **Some of Tapas's events are not listed.** One notice covers two cases:
  - Some are not in the audit log yet. Tapas sends its events every few seconds, so its newest can be missing for a short time. The notice says how many wait and when the oldest happened. They show once the audit log has them.
  - The audit log did not take some. They wait for the person who runs the platform, and are not listed until that person retries them and the audit log takes them. See [When `tapas.audit.export.set_aside` is above 0](#when-tapasauditexportset_aside-is-above-0).
- **Only Tapas's own events.** A platform admin who cannot read every application's events gets Tapas's own, and the reason: the audit log does not admit them as an auditor, they need to sign in again, the audit log did not answer in time, or it cannot be read. For the last two there is **Try again**.

If the audit log fails while you load more, the page keeps the events it has and shows the error. It does not switch to Tapas's own events in the middle of a list. A search that took too long says so, and is told apart from an audit log that cannot be reached.

### Two versions of one event

An event is identified by its application and its ID. When the audit log holds two entries with the same application and ID but different contents, both are listed, and each is marked **Conflict**. Open one to see which of its details differ from the other version: they are named, and highlighted. An exact repeat is listed once.

A conflict can mean that someone sent a changed copy of an event. It can also happen with nobody at fault: Tapas sent an event, the audit log stored it, but the answer was lost on the way back. Tapas sends the event again, and if the person's record changed in between, for example their subject, the second copy names them differently. Compare the two versions before you conclude anything.

The page marks two versions that are on one page, or on two pages it has loaded. Two versions further apart are both listed, but not marked until both are loaded.

## Send events to an audit log

Tapas can send its events to an audit collector over OTLP/HTTP, so they are kept outside Tapas's own database with the other applications' events. Export is off until you turn it on:

```yaml
config:
  audit:
    export:
      enabled: true
      url: http://<collector service>:<port>/v1/logs
```

| Key | Default | What it does |
|---|---|---|
| `audit.export.enabled` | `false` | On, one gateway replica at a time sends the waiting events every 5 seconds, oldest first, at most 200 to a request. |
| `audit.export.url` | empty | The full address of Tapas's receiver on the audit collector, path included. With export on it must be `http` or `https` with a host and no user name, password, query or fragment, or Tapas does not start: every component's config load fails, the controller and `javo` commands included, and the error names the key. With export off it is not checked or used. |

The address is Tapas's own setting: no `OTEL_*` environment variable changes where audit events go, and `OTEL_SDK_DISABLED` does not stop them. Tapas's other telemetry still follows those variables.

Each gateway replica uses its host name, which on Kubernetes is its pod's name, to take its turn at sending. A replica whose host name is empty does not start with export on. Replicas that share a host name would send at the same time, so every gateway replica needs its own host name: do not set `spec.hostname` or `hostNetwork` on the gateway pods.

### While export is off

Nothing is sent, but nothing is lost either. Every event written after the upgrade that added export waits in the database, whichever part of Tapas wrote it, and is sent, oldest first, once export is on. Events from before that upgrade are never sent.

### Turning it on or off

The change takes effect when the gateways restart with the new value. The first gateway to start writes one event about it, `audit.export.enabled` or `audit.export.disabled`, as the system component `gateway` on the setting `audit.export`. A restart with the same value writes nothing, so an install that never turns export on writes neither event. Those two events are sent like any other, so the audit log shows when export was off, and that the events of that time arrived late. During a rolling update a gateway still on the old value that restarts writes the old value's event again, so the newest of these events can be wrong until a gateway on the new value restarts.

### Turning it on after a long time

When export has been off for a long time, the waiting events can be older than the audit log will take. An audit log can refuse an event that is older than its limit on an entry's age, or that is too far behind the newest event it already holds from Tapas. Tapas sets aside each event the audit log refuses, and after 3 in a row it stops and tries again at the next tick. Before you turn export on after a long time, discard the waiting events older than your audit log accepts:

```sh
javo audit set-aside discard --waiting-before 2026-01-01T00:00:00Z
```

It says how many waiting events are older than that time, then asks you to confirm. Discarded events stay in Tapas's database and on the Audit page; they are only never sent. The time must name a zone and must not be in the future. If no waiting event is older than the time, it says so and changes nothing; add `--yes` to skip the question in a script. With export running, on PostgreSQL the command can rarely fail with a deadlock error while the gateway marks a batch sent; nothing was changed, so run it again.

### Watching it

With export on, every gateway replica reports these metrics, on the same OpenTelemetry collector as its other metrics:

| Metric | What it is |
|---|---|
| `tapas.audit.export.pending` | Events waiting to be sent. |
| `tapas.audit.export.oldest_age` | Age in seconds of the oldest waiting event. |
| `tapas.audit.export.set_aside` | Events the audit log refused for good, or that broke a rule of the audit event format, and that wait for an operator. |
| `tapas.audit.export.failures` | Sends that failed and will be tried again. |

Alert when `tapas.audit.export.set_aside` is above 0. The gateway also logs `audit.export_failed`, `audit.export_set_aside` (with the event's ID) and `audit.export_halted`. None of them holds an event's values or the collector's answer.

A backlog the audit log refuses for good can keep export stopped. While export is stopped, Tapas sends the oldest waiting event alone at each tick, and if that is refused, the newest. When no new event has arrived since the backlog, the newest waiting event is part of it and is refused too, so export stays stopped and `tapas.audit.export.oldest_age` keeps growing. `javo audit set-aside discard --waiting-before <time>` clears that backlog, and export goes on with the events after it.

### When `tapas.audit.export.set_aside` is above 0

The alert means the audit log refused some events for good, or Tapas found they broke a rule of the audit event format and never sent them. Export goes on without them, and they wait for you. Nothing is lost: they are still in Tapas's database and on the Audit page.

Run these in the pod that holds the database, as for the other `javo` commands (see the [CLI reference](/reference/cli/#javo-audit-set-aside)). They work with export off and need no running gateway.

1. Find the cause. List what was set aside, first set aside first:

   ```sh
   javo audit set-aside list
   ```

   The FAILURE column holds the status the audit log answered (`400`) or the name of the format rule the event broke. The gateway's `audit.export_set_aside` log line names the same event ID. `--output json` prints the list for scripts. No event value is shown.

2. Fix the cause, then decide for each event:

   ```sh
   javo audit set-aside retry <id>...     # or --all
   javo audit set-aside discard <id>...   # or --all; asks first, --yes skips the question
   ```

   A retried event waits again and is sent at the next tick, in the order of its own time. An event the audit log refused for being too old is refused again if you retry it. The audit log refuses an event that is behind the newest event it holds from Tapas by more than its out-of-order window, so a retry more than that window behind the newest event will be refused again and set aside again; discard such an event instead. An event that broke a format rule is also set aside again until the rule is met, which a retry cannot change.

   An ID that is not set aside (it is waiting, already sent, or unknown) is reported, left as it is, and the command exits non-zero; the other IDs are still done.

3. Either command brings `tapas.audit.export.set_aside` back down to 0, which clears the alert. Each retry and discard is itself an audit event, by the system component `cli`, and is sent like any other.

An event that arrives more than 48 hours late can take about 30 minutes to become readable in the audit log, because the audit log has to flush its chunk first. It is not lost.

## Read every application's events

With an audit log that several applications send to, Tapas can read all of their events for the people who may see them. It asks the audit log's read address, the audit route, with the signed-in person's own token, so the route decides who is an auditor, and Tapas's own roles do not:

```yaml
config:
  audit:
    read:
      url: https://<audit route>
      service: audit
  agentTokens:
    enabled: true
    services:
      - name: audit
        audience: <the audit route's client id>
        scope: openid email <the client scope that adds the audience>
```

| Key | Default | What it does |
|---|---|---|
| `audit.read.url` | empty | The audit route's address, without `/loki/api/v1/query_range`, which Tapas adds. Empty, Tapas reads only its own events. |
| `audit.read.service` | `audit` | The `agentTokens.services` entry whose token the route takes. |

With a URL set, Tapas does not start, and names the key, when the URL is not `http` or `https` with a host, or has a user name, password, query or fragment; when `agentTokens.enabled` is false; or when no service has the name. Set up the service as in [Agent tokens](/admin/agent-tokens/#set-up-keycloak), and leave its `minTokenScope` at the default.

### Who gets what

`GET /api/audit/events` answers a browser session like this:

| The person | The audit route | What they get |
|---|---|---|
| Anyone | admits them | Every application's events. |
| A platform admin | does not admit them, or cannot be read | Tapas's own events, and a `notice` that says why. |
| Anyone else | does not admit them, or cannot be read | An error that says why. |

An API token never reaches the audit route. An `admin` token reads Tapas's own events, as before. The Audit page shows the `notice` as [Only Tapas's own events](#what-the-page-tells-you-about-the-list), with the reason.

| `notice` | What it means | What to do |
|---|---|---|
| `not_auditor` | The audit route does not admit the person. | Nothing, or add them to the group the route admits. |
| `sign_in_again` | Tapas has no stored sign-in to get a token with. | The person signs out and in again. |
| `route_timeout` | The audit log did not answer in time. | Try again, or choose a shorter time range. |
| `route_unavailable` | The audit log, or the token for it, cannot be had. | Look for `audit.read_failed` in the gateway's log. |

### Who the Audit tab is for

`GET /api/audit/access` says whether Admin should show someone the **Audit** tab, with the reason. The web UI asks it once when it loads, for someone who is not a platform admin, while the page is on. With `show: true` they get **Audit** in the sidebar. For any other reason they do not, and the page opened by its address says why. When the audit route could not be asked, the web UI asks again every minute, so **Audit** shows once the route is back.

| `reason` | Show the tab | What it means |
|---|---|---|
| `admin` | yes | The person is a platform admin. The audit route is not asked. |
| `admitted` | yes | The audit route admits the person. |
| `not_admitted` | no | The audit route does not admit the person, no `audit.read.url` is set, or the request came with an API token that is not an `admin` one. |
| `sign_in_again` | no | Tapas has no stored sign-in to ask with. The person signs out and in again. |
| `route_unavailable` | no | The audit route did not answer. Look for `audit.read_failed` in the gateway's log. |

Each gateway replica keeps the audit route's answer about a person for 5 minutes. After you add someone to the auditors group, or remove them, this answer can take up to 5 minutes to follow. It decides only what is shown: the audit route checks the person's token again on every read of events, whatever was kept. A token holds the groups the person had when it was issued, so a change of group counts, for both, from their next token. A check that failed is not kept, so the next visit asks again.

### What to expect

- **Pages can be short.** One request searches for at most 10 seconds, newest first, and says how far it got in `searchedTo`. A page with few events, or none, can still have older ones after it.
- **Without a start date, a search goes back 366 days** (8784 hours). If your audit log keeps events for longer, give a From date to reach the older ones.
- **Tapas's newest events can be missing for a short time.** They wait to be sent. With export on, the answer says how many wait (`pending`), since when (`oldestPending`), and how many the audit log did not take (`setAside`).
- **Names are the ones Tapas knows now.** A person of any application is shown by name when their subject is known to Tapas. Another application's objects, and people Tapas does not know, are shown by their ID.
- **A person of another identity provider is found by subject, not by name.** The `person` filter looks only at the provider Tapas is configured with and at local accounts, so for anyone else use `subject`.
- **Very many events at one instant make a long address.** The place in the list, `cursor`, grows by 16 characters for each event already shown with the same time: about 3 KB for 200 of them. A proxy in front of Tapas that takes only short addresses can refuse the next page; a narrower filter avoids it. Tapas itself reads one of up to 64 KB.

### Watching it

`tapas.audit.read.refusals` counts the reads that were stopped, by `tapas.outcome`: `forbidden`, `sign_in_again`, `timeout` or `unavailable`. For the last two the gateway also logs `audit.read_failed` with the outcome and the cause. A check of [who the tab is for](#who-the-audit-tab-is-for) that fails is logged the same way, and not counted. Neither holds a person, a filter or a token.
