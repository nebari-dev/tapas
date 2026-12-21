---
title: Report a gap
description: Let people report bugs and ask for features from inside Tapas.
sidebar:
  order: 11.2
---

With Report a gap on, the sidebar has **Report a gap**: a form where people report a bug or ask for a feature, and a list of the reports they sent ([what people see](/using/report-a-gap/)). Off, the default, the form and its API answer that it is off.

```yaml
config:
  gapReports:
    enabled: true
    reviewers:
      groups: [product-team]
```

Reports, their screenshots and copies of the chats attached to them are kept in the database. A chat is copied from the reporter's own chat app when the report is sent (it must be running), only the messages they chose, without the model's reasoning and, unless they tick the box for it, without what tools were given and returned; at most 1 MB each and three per report. Each person lists only their own reports. A report, its screenshots, its chats and its reporter's name and email are read by the reporter and, signed in in the browser, by platform admins and members of `reviewers.groups`; no API token reads someone else's report, and no app's or job's token (a trusted agent's included) reads any report. A page of an app cannot make a reviewer's browser read one either.

Sending a report is audited as `gap_report.create` (its kind and number of screenshots); each read by a reviewer or admin as `gap_report.read`. One person may send 20 reports in 24 hours. Screenshots are checked by their bytes, encoded again and kept at most 2560 pixels on their longest side; they count against `config.api.limits.thumbnailDecodes` with app pictures. An uploaded screenshot not sent with a report within a day is dropped.

`javo user remove` deletes the person's reports with everything attached to them (audited once as `gap_report.delete_all`, with the count). They are the person's own words; an issue already filed on GitHub for one stays there.

## Reports as GitHub issues

Name a repository and the controller files each new report there as an issue, with the platform's own token (not the reporter's):

```yaml
controller:
  gapReportsSecret: javo-gap-reports   # a Secret with key github-token
config:
  gapReports:
    enabled: true
    github:
      repository: acme/product-feedback
      labels: [from-tapas]
```

```sh
kubectl -n javo-system create secret generic javo-gap-reports --from-file=github-token=./token \
  --from-file=slack-bot-token=./slack-token   # only with gapReports.slack, below
```

The token needs to create issues in that repository: a fine-grained personal access token with **Issues: read and write** on it alone is enough. The Secret is mounted only on the pod that runs the controller (with `database.engine=sqlite` that pod also runs the gateway), and the file is read again each time, so a new token is used without a restart. On GitHub Enterprise Server set `apiURL` to its REST address (`https://github.example.com/api/v3/`).

An issue holds the report's title and what the reporter wrote under the form's headings, with mentions (`@name`) and references to other repositories' issues (`org/repo#12`) defused so nobody is notified, the configured labels, and links back to the report and to each chat, chats by number, under a heading with the platform's name (`branding.name`). It never holds a chat's messages or title, a screenshot, or the reporter's name or email: those open in Tapas, signed in, for the reporter, platform admins and the reviewers. The form tells the reporter which repository their text goes to, and the report shows its issue once filed.

The controller looks for new reports every 30 seconds, on the leader only. A report GitHub refuses (a bad token, a rate limit) is tried again five minutes later; the reason is logged. A report is never filed twice: each issue ends with a hidden line naming its report, and before trying a report again the controller looks for an issue with that line (one GitHub filed while its answer was lost) and takes it instead. Only reports sent while this repository was set (the form named it to the reporter), in the last seven days, are filed: turning GitHub on, or changing the repository, files no older report anywhere.

### Updates back to the reporter

With a repository set, the controller also reads, at each pass, the repository's issues and issue comments changed since its last look, every page of them. Issues are matched to reports by repository and number, so changing the repository never sends a new issue's comments to an old report's reporter. For an issue that is a report, it keeps each new comment (its author's GitHub login and text, up to 4000 characters), the issue being closed (and why) or reopened, and its labels changing (not counting the configured `labels`). The reporter sees them on their report and as a count in the sidebar until they open it. Every comment on such an issue reaches its reporter, so keep discussion the reporter should not read elsewhere; a comment edited or deleted on GitHub later stays as it was first read. The token needs to read the repository's issues, which **Issues: read and write** covers. Reading the same change twice adds nothing, so a restart is safe.

## Announce reports in Slack

Name a channel and the controller posts one message there for each report: its kind, its title (as plain text) and links to its GitHub issue and to the report (named by `branding.name`). With a repository set it waits until the issue is filed, so the message links it; without one it posts at once, linking Tapas.

```yaml
config:
  gapReports:
    slack:
      channel: C0123ABCD   # the channel's id, not its name
```

The bot token (`xoxb-`) is key `slack-bot-token` of `controller.gapReportsSecret`. The Slack app needs the `chat:write` scope and `channels:history` (`groups:history` for a private channel), and must be invited to the channel. The channel is named by its id (at the foot of the channel's details in Slack): before trying a report again, the controller reads the channel's messages since the report was sent, and a message linking the report means Slack posted it with its answer lost, so it is not posted twice. Without the history scope nothing is posted again; the report records why. If your platform already has a Slack app, its bot token can be used here too. As with issues, a message Slack refuses (`not_in_channel`, a bad token) is tried again five minutes later, and only reports from the last seven days are announced. The team can then reach the reporter, whose name and email the report shows them, in Slack.
