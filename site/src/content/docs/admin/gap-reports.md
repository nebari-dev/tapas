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
