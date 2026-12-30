# Build environment of Anthropic's OSS Scanner (https://github.com/anthropics/oss-scanner).
# Not the image SolidPing ships: that one is /Dockerfile. This one keeps the sources, the Go and
# bun caches and the test databases, because the scan runs without network access.
# Check a change with `tools/check solidping` of the oss-scanner repository.

FROM docker.io/library/node:26-trixie AS node
FROM docker.io/oven/bun:1.3.4 AS bun

# Same Go version as server/go.mod and /Dockerfile.
FROM docker.io/library/golang:1.27.5-trixie

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates chromium curl git jq make procps sqlite3 \
    && rm -rf /var/lib/apt/lists/*

# Node runs the frontend unit tests, bun installs and builds.
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=bun /usr/local/bin/bun /usr/local/bin/bun
RUN ln -s bun /usr/local/bin/bunx && bun --version && node --version

COPY . /src

# The two web apps, embedded in the Go binary.
WORKDIR /src
RUN (cd web/dash0 && bun install --frozen-lockfile) \
    && (cd web/status0 && bun install --frozen-lockfile) \
    && make build-dash0 copy-dash0 build-status0 copy-status0

# The server (./solidping) and every package, so that later builds are incremental.
WORKDIR /src/server
RUN go mod download \
    && go build -o /usr/local/bin/solidping . \
    && go build ./... \
    && go vet ./internal/egress/

# PostgreSQL refuses to run as root, so the Postgres test layer runs as `tester`. One suite is
# enough to download the embedded PostgreSQL into its home.
RUN useradd --create-home tester \
    && chown -R tester:tester /src \
    && git config --system --add safe.directory '*' \
    && su tester -c 'export PATH=/usr/local/go/bin:$PATH GOMODCACHE=/go/pkg/mod GOFLAGS=-buildvcs=false \
         SP_TEST_REQUIRE_POSTGRES=1; go test -count=1 ./internal/oauth/'

# Baseline: the security-sensitive packages, on SQLite. A failing test must not abort the build.
RUN go test -short -timeout 15m ./internal/egress/... ./internal/middleware/... ./internal/oauth/... \
      ./internal/crypto/... ./internal/sealing/... ./internal/handlers/auth/... \
    || echo 'WARNING: baseline Go tests reported failures'

ENV GOPROXY=off \
    GOSUMDB=off

WORKDIR /src
CMD ["bash"]
