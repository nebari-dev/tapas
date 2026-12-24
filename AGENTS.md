# Notes for coding agents

Read [CONTRIBUTING.md](CONTRIBUTING.md) first: build, test and the project's conventions (tests first, pinned
dependencies, commit messages).

## Contracts

Contracts are documented in `docs/architecture/contracts.md`. Changing a contract updates that file in the same PR.

## Tests

`make test` runs everything, Postgres in Docker included. Packages under `internal/controller` start a local
Kubernetes API (envtest) and fail at `TestMain` without it. To run one of them:

    KUBEBUILDER_ASSETS="$(make -s envtest-path)" go test ./internal/controller/workspace/

## The guide agents in Tapas read

`internal/controller/workspace/agents_guide.md`, and `agents_guide_frames.md` after it where Frames is on, is
the guide that every app with API access reads as its `AGENTS.md`. It is
how they learn to create apps and jobs, so its steps and examples must work as written.

Update the guide in the same PR when a change alters what it says, in particular:

- what an app or job a coding agent made may run in that agent's lock (`agentmade.go`, `landlock.go`);
- the shipped templates (`deploy/helm/javo/files/templates/`), their names, or the fields `GET /api/templates`
  returns;
- where a command runs or which variables an app gets (`build.go`, `plan.go`, `brand.go`, `pod/files/pod-user.sh`);
- the brand kit's files or what they hold (`internal/brandkit`, `pod/files/brand/`);
- the API paths and bodies the guide calls.
