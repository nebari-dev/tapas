# Test-only (scripts/dev/up.sh on kind): the fake connector and its
# OAuth server are internal/connectors/connectorstest, built on *testing.T, so
# they are served from its test binary (TestServe). Build with the repository
# as context: docker build -f test/e2e/fakeconnector/Dockerfile . Base images
# are the ones the main Dockerfile pins (provenance in DEPENDENCIES.md).
FROM golang:1.26.11-bookworm@sha256:dc40a13b61304647ed7e5d581d246b86413dfc29d63c6d018310feb93cd98fc0 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY internal/ internal/
RUN CGO_ENABLED=0 go test -c -trimpath -ldflags='-s -w' -o /out/fakeconnector ./internal/connectors/connectorstest

FROM gcr.io/distroless/static-debian13:nonroot@sha256:18f4cc26c9ffa7f20a359298be7deadac5c607c8e03a02b8119f1a5fc2f82c99
COPY --from=build /out/fakeconnector /fakeconnector
USER 65532:65532
ENTRYPOINT ["/fakeconnector", "-test.run=^TestServe$", "-test.v", "-test.timeout=0"]
