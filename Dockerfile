# syntax=docker/dockerfile:1
# check=error=true

FROM node:26-alpine AS web
WORKDIR /src/web
RUN npm install --global pnpm@12.23.0
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/performance-reviews ./cmd/performance-reviews

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/performance-reviews /performance-reviews
EXPOSE 8080
ENTRYPOINT ["/performance-reviews"]
CMD ["serve"]
