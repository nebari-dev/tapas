---
title: Audit
description: Read Tapas's own events under Settings > Audit, turn the page on, and filter the list.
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

The list is not complete, and the Action filter below takes any action. Most actions are a kind and a verb, such as `app.create`. A plan that someone approves, rejects or that fails is recorded as `ActionApplied`, `ActionRejected` or `ActionFailed` on the object it was about.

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
