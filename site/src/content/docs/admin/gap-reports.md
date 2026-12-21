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
```

Reports are kept in the database. Each person sees only their own. Sending one is audited as `gap_report.create`, with the report's kind. One person may send 20 reports in 24 hours.

`javo user remove` deletes the person's reports with everything attached to them (audited once as `gap_report.delete_all`, with the count). They are the person's own words; an issue already filed on GitHub for one stays there.
