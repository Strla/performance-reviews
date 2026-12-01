# syntax=docker/dockerfile:1
# check=error=true

# Base images are pinned by digest, so every build uses the same bytes until Dependabot proposes the tag's next
# digest, which is how Go's and Debian's security fixes arrive.

FROM node:26-alpine@sha256:0b8e30cad39525bc7475b098af04fae90f37a981945a51bc129288087ec9129f AS web
WORKDIR /src/web
RUN npm install --global pnpm@12.23.0
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
# pnpm's store stays in BuildKit's cache between builds, so a changed lockfile downloads only what changed.
RUN --mount=type=cache,id=pnpm,target=/pnpm/store \
    pnpm install --frozen-lockfile --store-dir /pnpm/store
COPY web/ ./
RUN pnpm build

FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/*.go web/
COPY --from=web /src/web/dist web/dist
# The version the binary reports; CI passes the commit.
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/performance-reviews ./cmd/performance-reviews

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=dev
LABEL org.opencontainers.image.title="Performance Reviews" \
      org.opencontainers.image.description="Self-hosted performance reviews, 1:1s, goals and feedback" \
      org.opencontainers.image.source="https://github.com/Strla/performance-reviews" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=build /out/performance-reviews /performance-reviews
EXPOSE 8080
# The binary asks the running server for /api/health; the image has no shell or curl.
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 CMD ["/performance-reviews", "healthcheck"]
ENTRYPOINT ["/performance-reviews"]
CMD ["serve"]
