# syntax=docker/dockerfile:1
# The e2e container: Minimill built from this checkout, the
# fake agent installed as `claude-agent-acp`, Chrome and Playwright, and an
# empty home. Build it from the repo root: docker build -f e2e/Dockerfile .
#
# With --build-arg MINIMILL=prebuilt and --build-context prebuilt=<dir>, the
# `minimill` binary comes from <dir> and isn't built here. The fake agent is
# always built from source.

ARG MINIMILL=built

FROM node:26-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27.5-bookworm AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /out/claude-agent-acp ./internal/agents/testdata/fakeagent

# Minimill from this checkout, with the GUI. The web stage is only used here.
FROM go AS minimill-built
COPY --from=web /src/web/dist ./web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /out/minimill ./cmd/minimill

# Minimill from a file: the build context named `prebuilt` holds `minimill`.
FROM scratch AS minimill-prebuilt
COPY --from=prebuilt /minimill /out/minimill

FROM minimill-${MINIMILL} AS minimill

# The same version as @playwright/test in package.json: the image holds its
# browsers. e2e/lib/dockerfile.test.ts checks it.
FROM mcr.microsoft.com/playwright:v1.66.1-noble
RUN apt-get update && apt-get install -y --no-install-recommends git && rm -rf /var/lib/apt/lists/*
# Installing Minimill is putting its binary on PATH.
COPY --from=minimill /out/minimill /usr/local/bin/minimill
# The fake agent, under the name the claude-code runtime starts.
COPY --from=go /out/claude-agent-acp /usr/local/bin/claude-agent-acp
WORKDIR /e2e
COPY e2e/package.json e2e/package-lock.json e2e/.npmrc ./
RUN npm ci
COPY e2e/ ./
RUN mkdir -p /e2e/out && chown -R pwuser:pwuser /e2e
USER pwuser
ENV HOME=/home/pwuser
# Scripts for the fake agent's steps whose prompt the test doesn't write.
COPY --chown=pwuser:pwuser e2e/fakeagent-rules /home/pwuser/.fakeagent-rules
CMD ["npx", "playwright", "test"]
