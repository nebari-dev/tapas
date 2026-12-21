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

Reports and their screenshots are kept in the database. Each person lists only their own reports. A report, its screenshots and its reporter's name and email are read by the reporter and, signed in in the browser, by platform admins and members of `reviewers.groups`; no API token reads someone else's report.

Sending a report is audited as `gap_report.create` (its kind and number of screenshots); each read by a reviewer or admin as `gap_report.read`. One person may send 20 reports in 24 hours. Screenshots are checked by their bytes, encoded again and kept at most 2560 pixels on their longest side; they count against `config.api.limits.thumbnailDecodes` with app pictures. An uploaded screenshot not sent with a report within a day is dropped.

`javo user remove` deletes the person's reports with everything attached to them (audited once as `gap_report.delete_all`, with the count). They are the person's own words; an issue already filed on GitHub for one stays there.
