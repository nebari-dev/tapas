# Test-only (scripts/dev/up.sh with JAVO_E2E_GIT=1); base images are the ones the
# main Dockerfile pins (provenance in DEPENDENCIES.md).
FROM golang:1.26.12-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS build
WORKDIR /src
COPY main.go .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/fakegithub main.go

FROM gcr.io/distroless/static-debian13:nonroot@sha256:18f4cc26c9ffa7f20a359298be7deadac5c607c8e03a02b8119f1a5fc2f82c99
COPY --from=build /out/fakegithub /fakegithub
ENTRYPOINT ["/fakegithub"]
