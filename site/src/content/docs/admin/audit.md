---
title: Audit
description: Read Tapas's own events under Settings > Audit, turn the page on, filter the list, and send the events to an audit log.
sidebar:
  order: 10.8
---

Tapas writes an event when someone does something that matters, and platform admins can read them under **Settings > Audit**. The page is off until you turn it on.

## Turn it on

```yaml
config:
  audit:
    page:
      enabled: true
```

Then `helm upgrade` the release. With the page on, platform admins get an **Audit** tab in Settings. With it off there is no tab, the page's address says the page is off, and the events route answers 404.

The setting only controls the page. Events are written whether it is on or off.

## Who can read it

Platform admins, from the browser or with an `admin` API token. Everyone else is refused, and so is an app's or a job's token. The page shows only Tapas's own events.

## What an event holds

Newest first, each line shows when, who, the action (such as `app.create`), the object and whether it was allowed or refused. Open a line with its arrow to see more, and only what the event has:

- **Who:** the person's name, the system component, or an app, and the person's subject when Tapas knows it.
- **How:** a browser session, an API token (with the token's ID), a system component, or a trusted agent, which is a coding agent its owner let act without asking.
- **Object:** its kind and name, or its ID when it has no name, and its owner.
- **Result:** allowed or refused.
- **Exact time.**

## What is recorded

Events come from the places in Tapas that change something or use a right. The main kinds, with an example action each:

| Kind | Example actions |
|---|---|
| Sign-in | `session.create` |
| People, groups and local accounts | `person.create`, `group.create`, `account.put` |
| Apps | `app.create`, `app.delete`, `app.admin_open` (an admin opening another person's app) |
| Jobs | `job.create`, `job.update`, `job.run`, `job.cancel`, `job.delete` |
| Templates | `template.put` |
| Connectors | `connector.call`, `connector.disconnect`, `connector.refresh_failed` |
| API tokens and agent access | `token.create`, `token.revoke`, `agent_access.revoke` |
| Secrets | `secret.create`, `secret.set_value`, `secret.delete` |
| AI settings | `ai.settings.update`, `ai.models.update` |
| Files in a home folder | `file.read`, `file.save`, `file.upload` |
| Homes and backups | `home.resize`, `backup.run` |

The list is not complete, and the Action filter below takes any action. Most actions are a kind and a verb, such as `app.create`. A plan that someone approves, rejects or that fails is listed as `plan.applied`, `plan.rejected` or `plan.failed` on the object it was about.

## What is not recorded

- **File names and paths.** A new file event names no file or folder. Older file events still hold a path in the database, but the page never shows it.
- **Refusals, apart from connector calls.** A call to a connector that Tapas refuses is recorded as refused. No other refusal is recorded today, so a refused result means a connector call.

## Filters

Every filter matches exactly. A text filter takes effect when you press Enter or leave the field, not as you type, so `app.create` finds that action and `app` finds none.

- **Action:** for example `app.create`.
- **Person:** search for a person and pick them, or type a name and press Enter. You can type the name of someone the directory no longer lists, such as a person who has left.
- **Object kind:** for example `app` or `job`.
- **Object ID:** the ID of one object.
- **Result:** all, allowed or refused.
- **From** and **To:** calendar days in your own time zone. To includes the whole day you choose. From later than To is refused on the page and nothing is asked of the server.

Changing a filter starts again from the newest events. **Show more** loads older ones while there are any.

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
