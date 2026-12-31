---
title: Report a gap
description: Tell the team about a bug, or ask for a feature, from inside Tapas.
sidebar:
  order: 12
---

When your administrator has turned it on, report a bug or ask for a feature from the chat. There is no form to fill in: the chat drafts the report for you, and you approve it before it is sent.

1. Type `/report` and what went wrong, or what you need, for example `/report the sales chart stays empty when I pick a region`. To report about one reply, press **Report a gap** under it, then write what went wrong in the chat box and send it. The X over the box cancels the report.
2. The chat writes the report from what you said and the conversation: a **bug** (what happened, what you expected, the steps) or a **feature request** (the problem, the solution you propose, more context), with this conversation attached.
3. It shows the report on a card. Read it, then press **Send report**, or tell the chat what to change. Nothing is sent until you do. The card then links **Your feedback**, where you can follow it.

An agent outside the chat (Claude Code, Cursor, Claude on the web) does the same through the MCP tool `report_gap` with your token: you approve its report under **Activity** before it is sent.

What you attach is copied into the report when you approve it: the team reads that copy, and nothing else of your chats. Later messages, or deleting the conversation, do not change it.

When your administrator has named a GitHub repository, what the report says (its title and text) is filed there as an issue, with a link back to your report. Your chats, name and email are not put in the issue. Once filed, the report links its issue.

The team that works on reports (your administrator's reviewers, and platform admins) can open your report and the chats you attached, with your name and email, so they can ask you about it. Nobody else can. **Settings > Your feedback**, also in the command palette, lists every report you sent, newest first, with its issue and how many updates you have not seen. Click one to read it there. If you are on that team, **Feedback** in the sidebar (for platform admins, **Admin > Feedback**) lists every report, with who sent it; each time you open that list it is recorded in the audit log.

One person may send 20 reports in 24 hours.

## Following your report

Once your report is an issue, Tapas keeps an eye on it. When someone comments on the issue, closes or reopens it, or changes its labels, the report shows it under **Updates**, and **Needs your attention** lists the report. Opening the report marks its updates seen. Only you get these; the team reading your report does not mark them. A comment the team edits on GitHub changes on your report too and shows as new again.

Your platform may delete reports some time after their issue is closed; your administrator can tell you how long. Reports are also deleted when your account is removed.
