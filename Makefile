BINARY := bin/performance-reviews
ACTIONLINT := go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
NODE_VERSION := $(shell cat .nvmrc)

.PHONY: web generate build run test lint actionlint check-node-version vuln up down

web:
	cd web && pnpm install --frozen-lockfile && pnpm build

generate:
	go generate ./...
	cd web && pnpm generate:api

build: web
	CGO_ENABLED=0 go build -trimpath -o $(BINARY) ./cmd/performance-reviews

run: build
	$(BINARY) serve

test:
	go test -race ./...

lint: actionlint check-node-version
	golangci-lint run
	cd web && pnpm lint

actionlint:
	$(ACTIONLINT)

check-node-version:
	@grep -qx 'FROM node:$(NODE_VERSION)-alpine AS web' Dockerfile || (echo 'The Dockerfile does not use node:$(NODE_VERSION)-alpine, the version in .nvmrc' && exit 1)

vuln:
	go tool govulncheck ./...

up:
	docker compose up --build

down:
	docker compose down
