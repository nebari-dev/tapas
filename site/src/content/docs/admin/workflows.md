---
title: Shared workflows registry
description: The OCI registry shared workflows are published to and installed from, as Nebi bundles.
sidebar:
  order: 13
---

[Shared workflows](/using/workflows/) are kept in an OCI registry, one immutable version per publish, in [Nebi](https://github.com/nebari-dev/nebi)'s bundle format: `pixi.toml`, `pixi.lock` and every other file of the folder. Tapas's database keeps only the list of workflows and their versions, each pinned by digest (`registry.example.com/tapas/alice--report@sha256:...`). With `config.workflows.enabled` on and no registry, publishing and installing answer 503.

## Settings

```yaml
config:
  workflows:
    enabled: true
    registry:
      url: https://registry.example.com/tapas   # host, and the namespace every workflow goes under
workflowsRegistry:
  existingSecret: workflows-robot               # keys username and password
  format: basic                                 # or dockerconfigjson
```

- `config.workflows.registry.url`: the registry's address, `https://`, with an optional namespace path in lower case. `http://` is for a test registry only and needs `config.workflows.registry.insecure: true` as well: the account and the files then cross the network in the clear.
- `workflowsRegistry.existingSecret`: a Secret in the release namespace with the account Tapas pushes and pulls with. It is mounted on the gateway only, at `/etc/javo-workflows/registry` (`config.workflows.registry.credentialsDir`). Without it the registry is used anonymously.
- `workflowsRegistry.format`: what the Secret holds.
  - `basic` (the default): keys `username` and `password` (rename them with `workflowsRegistry.keys`).
  - `dockerconfigjson`: a Secret of type `kubernetes.io/dockerconfigjson`, the same kind used to pull images (`kubectl create secret docker-registry`). Tapas takes the entry in `auths` for the registry's host (with its port, if the URL has one; an entry written as `https://host/` matches too), by its `auth` or by its `username` and `password`. A Secret with no entry for the host fails each push and pull with a message saying so.

Tapas reads the Secret each time it signs in to the registry, not once at start: a changed Secret is used without a restart, as soon as Kubernetes updates the mounted files (usually within a minute or two), and a gateway can start before the Secret is filled.

### Registries whose passwords expire

Some registries give out passwords that last hours rather than forever, such as Amazon ECR (12 hours), Google Artifact Registry access tokens (1 hour) and Azure Container Registry tokens from `az acr login`. Tapas has no code for any of them. Instead, keep the Secret fresh from outside: a CronJob, External Secrets Operator, or whatever your cluster already uses to refresh image pull Secrets, writing the new password into the same Secret more often than it expires. A `dockerconfigjson` Secret that already refreshes for pulling images can be named here as it is. Pushes and pulls in the minute or two after a password expires, before the mounted file changes, fail and can be tried again.

The account needs to push to and pull from repositories under the namespace, and nothing else: use a robot or service account made for Tapas, not a person's. Each workflow is a repository named after its publisher and its name; make new repositories private if the registry would otherwise make them public.

## With Nebi

With the [Nebi integration](/admin/nebi/) on, point `url` at the registry Nebi publishes to by default, so people can also open shared workflows with Nebi: `nebi import registry.example.com/tapas/alice--report:sha-0123456789ab -o report` restores the folder byte for byte. Nebi keeps its registries' passwords to itself and publishes only a workspace's `pixi.toml` and `pixi.lock` through its API, so Tapas still needs its own account in `workflowsRegistry.existingSecret`.

## Imports

People import workflows from Git repositories and OCI registries (see [Import from a repository or a registry](/using/workflows/#import-from-a-repository-or-a-registry)). Tapas fetches them itself, over https only, and refuses any loopback, private or cloud metadata address, after name resolution and on every redirect, so an import cannot reach a service inside the cluster or the network. To allow a Git server or registry inside your network, list its host names:

```yaml
config:
  workflows:
    imports:
      allowHosts: [git.corp.example.com, registry.corp.example.com]   # names only: no scheme, port or path
```

A listed host may resolve to a private address; it is still reached over https only, and never at a metadata address. Registries are read anonymously; private GitHub repositories are read with the importing person's own connection to the GitHub connector, if you added one (see [Connectors](/admin/connectors/)), sent to github.com only and never stored.

Each imported version is pushed to the workflows registry above as a Nebi bundle, pinned by digest, exactly as a published one: installs pull from your registry, never from the source, so a repository that goes away or changes does not change what was imported. The catalogue records where each version came from (the repository and folder, and the commit; or the registry reference and its digest), and the audit log records `workflow.import` with the same.

## Events

People can start their installed copy of a workflow whose version has the event trigger by sending it an event, a signed request to a web address of that copy (see [Starting on an event](/using/workflows/#starting-on-an-event)). It is off by default:

```yaml
config:
  workflows:
    enabled: true
    events:
      enabled: true
      runsPerHour: 60     # the most runs events start of one copy in any hour (default 60, at most 3600)
```

With it off, the address routes answer 404 and `/hooks/events/` receives nothing. With it on, the gateway serves `POST /hooks/events/<id>` outside `/api`, on the same host as the UI, with no sign-in: the signature is the credential. Make sure your ingress or proxy passes `/hooks/` to the gateway, as for pull request previews. Each address takes at most 64 KiB a request, at most 60 signed requests in a burst then two a second, and starts at most `runsPerHour` runs of its copy. The signature is checked before any limit, so a signed sender is never refused for what others send. Each well-formed request costs one small database lookup for that, at most 8 at a time: a flood slows other events but leaves the database to the rest of the platform. Requests without a right signature are answered 404, and 429 beyond 60 in a burst then two a second from one client address (an IPv6 client by its /64). To keep a flood off the gateway altogether, limit requests to `/hooks/` at your proxy. The 429 needs your proxy listed in `gateway.trustedProxies`: without it all clients look the same and it is off. Events beyond the [limits](/admin/limits/) on runs at once wait for room, at most 100 for a copy, and take no room from the person's own runs. Secrets are stored sealed with the gateway's key. Every run an event starts is audited (`job.event`), with the copy, the sender's id for the event and the run; so are making an address, changing its secret, ending its old secrets, turning it on and removing it (`job.event_address.set`, `.rotate`, `.end_old_secrets`, `.approve`, `.remove`), never the secret.

## What Tapas checks

A version is a colleague's code that will run as the person who installs it, so:

- Versions are pulled by digest only, from the configured registry and namespace only. The account is sent to that host alone.
- The manifest and every file are checked against their digests and sizes; a registry that serves anything else is refused.
- A version whose files have unsafe names (`..`, absolute paths, names Windows refuses, two names that differ only in case), an unknown kind of layer, or more than 2000 files, 64 MiB in one file or 128 MiB in all, is refused before any file is fetched. Publishing a larger folder is refused the same way.
- Publishing never follows a symbolic link and leaves out `.git`, `.pixi` and what the folder's `.gitignore` and `[tool.nebi.bundle] exclude` in `pixi.toml` leave out.
- A version never changes: publishing the same files again gives the same digest, so its tag never moves to other content.

The registry itself holds the files: back it up as you back up the database, or published versions are lost with it. Deleting a repository in the registry breaks installing its versions; copies already installed keep their files.

## When a person is removed

`javo user remove` withdraws every workflow the person published: it leaves the list of shared workflows with all its versions, and each withdraw is in the audit log (`workflow.withdraw`, by `system:cli`). Copies other people installed keep their files and keep running. The bundles stay in the registry; delete their repositories there if they must go too.
