---
title: Administer Tapas
description: Configure, secure, back up and upgrade a Tapas install.
sidebar:
  order: 0
  label: Overview
---

Tapas is configured through the values of its Helm chart (the Docker Compose install uses the same chart). Change a value, then `helm upgrade` the release.

- [Configuration](/admin/configuration/): how values are organised, and the ones most installs set.
- [Sign-in and roles](/admin/sign-in/): local accounts, OpenID Connect (Keycloak and others), groups to roles.
- [App addresses](/admin/app-addresses/): path or subdomain, and why sharing wants a separate host.
- [Sizes](/admin/sizes/): CPU, memory and GPU sizes, and custom amounts.
- [Idle stop](/admin/idle-stop/): stop apps nobody uses.
- [Storage](/admin/storage/): home folders, group folders and scratch space.
- [Backups and restore](/admin/backups/): database copies, home folders, an S3 bucket.
- [Secrets and keys](/admin/secrets-and-keys/): the key that protects people's secrets.
- [Agent tokens](/admin/agent-tokens/): let coding agents act for a person in other services, and set up Keycloak for it.
- [AI](/admin/ai/): connect a model.
- [Nebi environments](/admin/nebi/) (optional).
- [Frames](/admin/frames/) (optional): let coding agents read your organization's Frames.
- [Package mirror](/admin/environments-mirror/) (optional): install environments through a mirror in the cluster.
- [Memory](/admin/memory/) (optional): keep memory for agents with the mem0 pack.
- [Audit](/admin/audit/): read what happened in Tapas, and turn the page on.
- [App thumbnails](/admin/thumbnails/) (optional).
- [Report a gap](/admin/gap-reports/) (optional): people report bugs and ask for features from inside Tapas.
- [Branding](/admin/branding/): your own name, logo, favicon and accent colour.
- [Web analytics](/admin/web-analytics/) (optional): count page views with the Nebari analytics pack.
- [Upgrades](/admin/upgrades/).

Platform admins also get **Admin** in the sidebar, with a tab for each of **Models**, **Connectors**, **Policies**, **Agents**, **Limits** (in person mode), **Usage**, **All apps**, **Audit** (while its page is on), **Feedback** (while Report a gap is on), **Storage** and **Backups**. Among them: **All apps** (every person's apps, with a Stop button that tells the owner an admin stopped it), **Usage** (app-hours by person or group over 7 or 30 days), **Feedback** (the [bugs and feature requests](/admin/gap-reports/#read-the-reports) people sent), **Backups** and **Storage**.
