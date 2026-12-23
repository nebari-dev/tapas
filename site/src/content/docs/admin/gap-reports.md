---
title: Report a gap
description: Let people report bugs and ask for features from inside Tapas, filed as GitHub issues and announced in Slack.
sidebar:
  order: 11.2
---

With Report a gap on, people report a bug or ask for a feature from the chat (`/report`, or **Report a gap** under a reply): the chat drafts the report with the MCP tool `report_gap` and the person approves it on a card ([what people see](/using/report-a-gap/)). Agents outside the chat use the same tool. There is no sidebar item and no form. Each report can become an issue in one GitHub repository, be announced in one Slack channel, and show the reporter what happens on its issue. It is on by default; `gapReports.enabled: false` turns it off. Off, the chat does not offer `/report`, agents are not offered `report_gap`, and the API says that a platform admin turns it on with `gapReports.enabled`.

## Set it up

Each part is optional: Report a gap works with neither GitHub nor Slack (reports stay in Tapas for the reviewers), with either, or with both.

### 1. A GitHub token that can create issues in one repository

1. Pick the repository the issues go to, such as `acme/product-feedback`. Issues must be turned on in its settings.
2. On GitHub, open **Settings**, **Developer settings**, **Personal access tokens**, **Fine-grained tokens**, and press **Generate new token**. Use an account the team owns for this, not a person's: the issues are opened in its name.
3. Set **Resource owner** to the organization (or user) that owns the repository, and **Repository access** to **Only select repositories**, with that repository alone.
4. Under **Repository permissions**, set **Issues** to **Read and write**. GitHub adds **Metadata: Read** by itself. Give it nothing else.
5. Choose an expiry and put a reminder in your calendar: when the token expires, filing stops and each report records GitHub's refusal until a new token is in the Secret.
6. Generate it and save it to a file, `./github-token`.

If your organization requires approval of fine-grained tokens, an owner approves it before it works. On GitHub Enterprise Server, do the same on your server and set `github.apiURL` (below).

### 2. A Slack bot token that can post to one channel

1. At [api.slack.com/apps](https://api.slack.com/apps), press **Create New App**, **From scratch**, name it (such as *Product feedback*) and pick your workspace. If your platform already has a Slack app, you can use its bot token instead, once it has the scopes below.
2. Under **OAuth & Permissions**, **Bot Token Scopes**, add `chat:write`, and `channels:history` for a public channel or `groups:history` for a private one. The history scope lets the controller check, before trying a report again, whether Slack posted it already; without it a report whose first try failed is never posted again.
3. Press **Install to Workspace** and copy the **Bot User OAuth Token** (it starts `xoxb-`) to a file, `./slack-token`.
4. In Slack, open the channel, type `/invite @Product feedback` (your app's name), and copy the channel's id from the foot of its details (it starts with `C`, or `G` for an old private channel). Tapas takes the id, not the name.

### 3. The Secret

Both tokens go in one Secret in the release's namespace, one key each. Leave out the key you do not use.

```sh
kubectl -n javo-system create secret generic javo-gap-reports \
  --from-file=github-token=./github-token \
  --from-file=slack-bot-token=./slack-token
```

It is mounted only on the pod that runs the controller (with `database.engine=sqlite` that pod also runs the gateway). The files are read again at each use, so a new token put in the Secret is used without a restart, once Kubernetes has updated the mounted files.

### 4. The chart values

```yaml
controller:
  gapReportsSecret: javo-gap-reports
config:
  gapReports:
    enabled: true
    # Who reads every report, its screenshots and chats, besides platform admins.
    reviewers:
      groups: [product-team]
    github:
      repository: acme/product-feedback
      labels: [from-tapas]      # put on every issue
      # apiURL: https://github.example.com/api/v3/   # GitHub Enterprise Server only
    slack:
      channel: C0123ABCD        # the channel's id
    retention:
      closedDays: 0             # 0 keeps every report; see Retention below
```

Install or upgrade the release with these values. The chart refuses a `github.repository` or a `slack.channel` without `controller.gapReportsSecret`, and the server refuses to start with a repository that is not `owner/name`, a channel that is not a channel id, or a negative `closedDays`, naming the value.

### 5. Check it

1. Sign in and open the chat.
2. Type `/report` and a short bug, then approve the report on the card. Within about 30 seconds the report's page shows **filed as issue #N**, the issue is in the repository with the configured labels, and the channel has one message linking both.
3. Comment on the issue. Within about 30 seconds the report shows the comment under **Updates**, and **Needs your attention** lists it until you open the report.

If nothing is filed, the controller's log says why (`filing a gap report`, `announcing a gap report`, with GitHub's or Slack's answer). A refused report is tried again five minutes later.

To share it, link `/chat?prompt=%2Freport%20` on your platform's address: it opens a new chat with `/report` started, and can be pinned in a Slack channel.

## Read the reports

Platform admins read every report under **Admin > Feedback**, newest first: who sent it, its kind, when, and its GitHub issue with whether that is open or closed. Search by title or person, and filter by kind or issue; **Not filed** finds the reports that are no issue, or not yet. The filters are in the page's address, so a filtered list can be bookmarked. A report opens under the same tab, with its screenshots, chats and updates; the links in GitHub and Slack open it at `/reports/<id>`. The list holds the newest 500 reports. The tab is there only while Report a gap is on.

Members of `reviewers.groups` who are not platform admins have the same page: **Feedback** in their sidebar, without the rest of Admin. Everyone's own reports are under **Settings > Your feedback**.

Opening the list is audited as `gap_report.list_all`, with how many reports it held. Searching and filtering in it are not: they work on the list already open.

## What is kept, and who reads it

Reports, their screenshots and copies of the chats attached to them are kept in the database. A chat is copied from the reporter's own chat app when the report is sent (it must be running), only the messages they chose, without the model's reasoning and, unless they tick the box for it, without what tools were given and returned; at most 1 MB each and three per report. Each person lists only their own reports. A report, its screenshots, its chats and its reporter's name and email are read by the reporter and, signed in in the browser, by platform admins and members of `reviewers.groups`; no API token reads someone else's report, and no app's or job's token (a trusted agent's included) reads any report. A page of an app cannot make a reviewer's browser read one either.

Sending a report is audited as `gap_report.create` (its kind and number of screenshots); each read by a reviewer or admin as `gap_report.read`. One person may send 20 reports in 24 hours. Screenshots are checked by their bytes, encoded again and kept at most 2560 pixels on their longest side; they count against `config.api.limits.thumbnailDecodes` with app pictures. An uploaded screenshot not sent with a report within a day is dropped.

`javo user remove` deletes the person's reports with everything attached to them, and screenshots they uploaded but never sent (audited once as `gap_report.delete_all`, with the count). They are the person's own words; an issue already filed on GitHub for one stays there, without their name.

### Retention

By default reports are kept until their reporter is removed. Set `gapReports.retention.closedDays` to delete a report, with its screenshots, chats and updates, that many days after its GitHub issue was last closed. A reopened issue's report is kept; a report never filed as an issue is never closed, so it is kept. The controller deletes up to 20 a pass, each audited as `gap_report.delete` by `system:controller` with reason `retention`. The issue on GitHub stays.

## Reports as GitHub issues

An issue holds the report's title and what the reporter wrote under the form's headings, with mentions (`@name`) and references to other repositories' issues (`org/repo#12`) defused so nobody is notified, the configured labels, and links back to the report and to each chat, chats by number, under a heading with the platform's name (`branding.name`). It never holds a chat's messages or title, a screenshot, or the reporter's name or email: those open signed in, for the reporter, platform admins and the reviewers. The form tells the reporter which repository their text goes to, and the report shows its issue once filed.

The controller looks for new reports every 30 seconds, on the leader only. A report GitHub refuses (a bad token, a rate limit) is tried again five minutes later; the reason is logged. A report is never filed twice: each issue ends with a hidden line naming its report, and before trying a report again the controller looks for an issue with that line (one GitHub filed while its answer was lost) and takes it instead. Only reports sent while this repository was set (the form named it to the reporter), in the last seven days, are filed: turning GitHub on, or changing the repository, files no older report anywhere.

### Updates back to the reporter

With a repository set, the controller also reads, at each pass, the repository's issues and issue comments changed since its last look, every page of them. Issues are matched to reports by repository and number, so changing the repository never sends a new issue's comments to an old report's reporter. For an issue that is a report, it keeps each new comment (its author's GitHub login and text, up to 4000 characters), the issue being closed (and why) or reopened, and its labels changing (not counting the configured `labels`). The reporter sees them on their report and as a count in the sidebar until they open it. Every comment on such an issue reaches its reporter, so keep discussion the reporter should not read elsewhere. A comment edited on GitHub replaces the reporter's copy and shows as new again; a comment deleted on GitHub stays in the report as last read, because GitHub's list of changes does not show deletions. Reading the same change twice adds nothing, so a restart is safe.

## Announce reports in Slack

The controller posts one message in the channel for each report: its kind, its title (as plain text) and links to its GitHub issue and to the report (named by `branding.name`). With a repository set it waits until the issue is filed, so the message links it; without one it posts at once, linking the report.

A message Slack refuses (`not_in_channel`, a bad token) is tried again five minutes later, and only reports from the last seven days are announced. A report is never announced twice: before trying a report again, the controller reads the channel's messages since the report was sent, and a message linking the report means Slack posted it with its answer lost. Without the history scope nothing is posted again; the controller's log says which scope is missing. The team can then reach the reporter, whose name and email the report shows them, in Slack.
