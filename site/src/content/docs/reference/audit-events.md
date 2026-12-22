---
title: Audit event format
description: The format of an audit event, version 1, for an application on Nebari that wants its events in the platform's audit log.
sidebar:
  order: 4
---

An audit event says who did what to which object, and whether it was allowed. This page is version 1 of the format that applications on Nebari share, so that one audit log can hold the events of all of them.

:::caution[Not all of this exists yet]
Today there is the format, the [test events](/audit-format-v1.json), and Tapas's [export](/admin/audit/), which checks each of its own events against the format and sends it, and is off by default. The audit collector that receives events is not in a release of Nebari's monitoring pack yet. Where this page says what the collector does, it says what it will do.
:::

## Fields

An event is a flat set of fields. There are no others.

| Field | Type | Needed | What it holds |
|---|---|---|---|
| `audit_version` | integer | yes | `1`. |
| `id` | text | yes | The event's ID, unique in your application. Send the same ID when you send the event again. |
| `time` | time | yes | When it happened, in UTC. |
| `action` | text | yes | What was done, such as `app.create`, from a list of actions your application documents. |
| `result` | text | yes | `allowed` or `refused`. |
| `outcome` | text | no | How it ended, as a fixed word such as `ok`. |
| `operation` | text | no | What was called inside the action. For a connector call, the name of the tool, and never its arguments or results. |
| `count` | integer | no | How many things the action was about. |
| `bytes` | integer | no | How many bytes it was about. |
| `actor.kind` | text | yes | Who acted: `person`, `system` (a part of the application itself) or `app` (an app that acts for itself, such as a trusted agent). |
| `actor.component` | text | no | Which part of the system acted, such as `cli`. Only when `actor.kind` is `system`. |
| `actor.subject` | text | no | The person's Keycloak subject ID, or the app's ID. |
| `via.kind` | text | yes | How they acted: `session` (signed in with a browser), `token` (an API token), `system`, or `trusted` (an agent that may act without asking). |
| `via.token_id` | text | no | The ID of the token, never the token. |
| `object.kind` | text | yes | The kind of thing it was done to, such as `app`. |
| `object.id` | text | no | The ID of that thing. |
| `object.owner_subject` | text | no | The subject ID of the person who owns it. |
| `source_ip` | text | no | The IP address a sign-in came from. Leave it out of other events. |

`app`, the name of your application, is not a field you send. The collector sets it from the port an event arrives on, and ignores one you send.

An optional text field that is empty counts as absent. A required one that is empty breaks its rule. A `count` or `bytes` of `0` is a value, not an absent one.

## Rules

Each rule has a name, which does not change within version 1. An event that breaks one is not stored.

| Rule | The event breaks it when |
|---|---|
| `audit_version.value` | `audit_version` is absent or not `1` |
| `id.pattern` | `id` is absent or does not match `[A-Za-z0-9._:/-]{1,128}` |
| `time.required` | `time` is absent, is not a time, or is not after the start of 1970, which OTLP reads as no time |
| `action.pattern` | `action` is absent or does not match `[a-z0-9_.]{1,64}` |
| `result.value` | `result` is not `allowed` or `refused` |
| `outcome.pattern` | `outcome` does not match `[a-z0-9_.]{1,64}` |
| `operation.pattern` | `operation` does not match `[A-Za-z0-9_.-]{1,128}` |
| `count.range` | `count` is not an integer, or is negative |
| `bytes.range` | `bytes` is not an integer, or is negative |
| `actor.kind.value` | `actor.kind` is not `person`, `system` or `app` |
| `actor.component.system_only` | `actor.component` is there and `actor.kind` is not `system` |
| `actor.component.pattern` | `actor.component` does not match `[a-z0-9_.]{1,64}` |
| `actor.subject.pattern` | `actor.subject` does not match `[A-Za-z0-9._:/-]{1,128}` |
| `via.kind.value` | `via.kind` is not `session`, `token`, `system` or `trusted` |
| `via.token_id.pattern` | `via.token_id` does not match `[A-Za-z0-9._:/-]{1,128}` |
| `object.kind.pattern` | `object.kind` is absent or does not match `[a-z0-9_.]{1,64}` |
| `object.id.pattern` | `object.id` does not match `[A-Za-z0-9._:/-]{1,128}` |
| `object.owner_subject.pattern` | `object.owner_subject` does not match `[A-Za-z0-9._:/-]{1,128}` |
| `source_ip.address` | `source_ip` is not an IPv4 or IPv6 address |

- A value of the wrong type breaks the field's own rule: `audit_version.value` for `audit_version`, `time.required` for `time`, `count.range` and `bytes.range` for the two numbers, `source_ip.address` for `source_ip`, and the field's `.pattern` or `.value` rule for every other field. So the text `"1"` is not an `audit_version`, and a number with a decimal point, a boolean or a list is wrong in every field.
- A pattern covers the whole value. In some languages `$` also matches before a newline at the end, so use a full match there: a value with a newline at the end breaks the rule.
- The letters and digits are the ASCII ones only.
- An IPv4 address has four parts and no leading zeros. An IPv6 address has no brackets and no zone (`fe80::1%eth0` is refused). Neither has a port or a prefix length.
- The format sets no latest `time`, but the nanoseconds of OTLP end in the year 2554.
- When an event breaks more than one rule, the one reported is the first in this table.
- A field the format does not have is not a broken rule: the collector drops that field and keeps the event.

Leave out an optional value that does not fit its pattern. Do not cut it short: a shortened ID is the ID of something else.

## What never goes in a field

No field is free text, and the patterns alone do not keep personal information out: a username can match one. Your application has to. Never send:

- **A person's name, username or email address.** People are recorded by subject ID only. If an account has no Keycloak subject, send an ID your application made for it, not its username.
- **The name of an object that a person chose**, such as an app's or a file's name. Send its ID. A name that an admin set for everyone, such as a connector's, can serve as the ID.
- **A file path.**
- **Anything from a conversation:** messages, titles, attachment names, tool arguments or tool results.
- **A name somebody only asked for.** A caller can ask for a tool by any text, so send `operation` only when the tool exists.
- **Passwords, tokens or other secrets.**
- **An error message.** Use a fixed word in `outcome`.

## Send an event over OTLP

Events go over OTLP/HTTP, as log records. One event is one record:

| In the record | What to send |
|---|---|
| Timestamp (`timeUnixNano`) | `time` |
| Attributes | One per field, except `time`, named `audit.` and the field: `audit.action`, `audit.actor.kind`. `audit_version` is `audit.audit_version`. |
| Body | Nothing. What you put there is ignored. |

`audit.audit_version`, `audit.count` and `audit.bytes` are integer attributes. All others are strings. Give each attribute only once, and leave out one that has no value.

```json
{
  "timeUnixNano": "1797413400000000000",
  "attributes": [
    { "key": "audit.audit_version", "value": { "intValue": "1" } },
    { "key": "audit.id", "value": { "stringValue": "0197a3c1" } },
    { "key": "audit.action", "value": { "stringValue": "app.create" } },
    { "key": "audit.result", "value": { "stringValue": "allowed" } },
    { "key": "audit.actor.kind", "value": { "stringValue": "person" } },
    { "key": "audit.actor.subject", "value": { "stringValue": "6f1c0a52-3b7e-4c1d-9a55-0d2f8e7b4c10" } },
    { "key": "audit.via.kind", "value": { "stringValue": "session" } },
    { "key": "audit.object.kind", "value": { "stringValue": "app" } },
    { "key": "audit.object.id", "value": { "stringValue": "0197a3c2" } }
  ]
}
```

The collector writes the body itself: the event's `id`, a space, and a SHA-256 hash of the fields it kept. So an event sent twice unchanged is the same event, and one sent again with the same `id` and any field changed is kept beside the first, not in its place.

The collector checks every event against the rules above. It drops one that breaks a rule and still answers with success, so the answer does not tell you. It counts what it drops by application and rule, and logs the rule without any value. Check your events before you send them.

### The written form

The same event as JSON is one object on one line, with the field names as keys and `time` as an RFC 3339 time in UTC:

```json
{"audit_version":1,"id":"0197a3c1","time":"2026-12-16T09:30:00Z","action":"app.create","result":"allowed","actor.kind":"person","actor.subject":"6f1c0a52-3b7e-4c1d-9a55-0d2f8e7b4c10","via.kind":"session","object.kind":"app","object.id":"0197a3c2"}
```

End `time` with `Z`, not with an offset such as `+01:00`. Leave an absent field out instead of writing `null`, and give each key only once.

The test events use this form. Do not print events to your application's output: the audit log does not take them from there, and ordinary logs have other readers.

## Check your events

[audit-format-v1.json](/audit-format-v1.json) is a list of test events with the answer for each:

| Key | What it holds |
|---|---|
| `name` | What the event is an example of. No two are the same. |
| `valid` | Whether the event follows the format. |
| `rule` | The rule it breaks, empty for a valid event. Each invalid event breaks exactly one. |
| `event` | The event in its written form. |

Keep a copy in your repository, and write a test that runs your own check over every event and expects the file's `valid` and `rule`. There is at least one event for each rule, with lengths at the limit and one over, and with characters that a pattern must refuse. In Go, Tapas's own check is `Event.Validate` in `internal/audit`, which is tested the same way.

The test events do not cover values of the wrong type. If your check reads OTLP attributes, test those yourself: text, a number with a decimal point, a boolean and a list in `audit.count`, the text `"1"` in `audit.audit_version`, and a number in a text field, each expecting the rule named under [Rules](#rules).

Then test that your application's own events pass your check, and that a person's name, an email address or a path given to your application turns up in none of them.

## Become a source

The collector will come with Nebari's monitoring pack, [lgtm-pack](https://github.com/nebari-dev/lgtm-pack). It will take events only from the applications listed there, so following the format is not enough. Your application needs an entry of its own, with its namespace, its name and a port. Only that namespace can reach that port, and every event that arrives there gets that name as `app`. Two applications never share a port.
