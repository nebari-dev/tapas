---
title: Talks
description: Turn on talks, conversations between two people with an AI facilitator.
sidebar:
  order: 12
---

Talks are conversations between two people, with an AI facilitator that ends them with next steps both accept ([how people use them](/using/talks/)). Off by default.

```yaml
config:
  talks:
    enabled: true
```

- Only the two people in a talk read it through Tapas. Platform admins cannot, and no API token reaches `/api/talks`. Talks are kept as plain text in the gateway's database and its backups, so whoever can read the database or the backup bucket can read them.
- The facilitator needs AI on (`config.ai`). It is a model call with no tools, made as the person who just wrote, within their AI allowance. With AI off, talks work without a facilitator.
- What the facilitator reads (the topic, both display names and the newest messages) goes to the configured AI provider. Whoever runs the provider, or an admin who points `config.ai` at another one, can read it. Each call writes one `ai.call` log line with the person's name and feature `facilitate`, never the text.
- Each person may start 10 talks at once, then one every 10 minutes.
- In one-host mode (`config.sharing.allowOneHost`) an app's page is served from the UI's own address, so an app a person opens can read their talks, as it can reach the rest of their account. Use a separate apps host where talks matter.
- Starting a talk and writing to it are not audited: an audit row would tell admins who talks with whom.
