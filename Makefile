BINARY := bin/performance-reviews
TOOL := go -C tools tool

NODE_VERSION := $(shell cat .nvmrc)
GO_VERSION := $(shell sed -n 's/^go \([0-9]*\.[0-9]*\).*/\1/p' go.mod)
PNPM_VERSION := $(shell sed -n 's/.*"packageManager": "pnpm@\([^"]*\)".*/\1/p' web/package.json)
POSTGRES_IMAGE := $(shell sed -n 's/^ *image: \(postgres:[^ ]*\)$$/\1/p' compose.yaml)
MAILPIT_IMAGE := $(shell sed -n 's/^ *image: \(axllent\/mailpit:[^ ]*\)$$/\1/p' compose.yaml)

.PHONY: web generate build run test e2e lint actionlint check-versions vuln up down

web:
	cd web && pnpm install --frozen-lockfile && pnpm build

# Packages are named, not ./..., because sqlc deletes and rewrites internal/database/db while go generate runs.
generate:
	go generate ./internal/api ./internal/database
	cd web && pnpm generate:api

build: web
	CGO_ENABLED=0 go build -trimpath -o $(BINARY) ./cmd/performance-reviews

run: build
	$(BINARY) migrate
	$(BINARY) serve

test:
	go test -race ./...
	cd web && pnpm test

# The end-to-end tests set up an organization, so they run against a throwaway stack with its own name, image,
# ports and volume, never the development stack, with Mailpit catching its email and Dex as its identity
# provider. The stack is removed afterwards, also when a test fails, after printing its logs.
E2E_ENV := COMPOSE_PROJECT_NAME=performance-reviews-e2e APP_IMAGE=performance-reviews-e2e:local \
	APP_PORT=18080 APP_URL=http://localhost:18080 DB_PORT=55433 \
	COMPOSE_PROFILES=mail,sso SMTP_HOST=mailpit SMTP_PORT=1025 SMTP_SECURITY=none SMTP_FROM=reviews@localhost \
	APP_SECRET=e2e-secret-e2e-secret-e2e-secret-e2e-secret MAILPIT_PORT=18025 MAILPIT_SMTP_PORT=11025 \
	OIDC_ISSUER=http://dex:15556/dex OIDC_CLIENT_ID=performance-reviews OIDC_CLIENT_SECRET=e2e-client-secret OIDC_NAME=Dex

e2e:
	$(E2E_ENV) docker compose up --build --detach --wait --wait-timeout 120 && \
		(cd web && $(E2E_ENV) E2E_BASE_URL=http://localhost:18080 E2E_MAILPIT_URL=http://localhost:18025 E2E_SINGLE_SIGN_ON=Dex pnpm test:e2e); \
		status=$$?; \
		if [ $$status -ne 0 ]; then $(E2E_ENV) docker compose logs --no-color --tail 100; fi; \
		$(E2E_ENV) docker compose down --volumes; exit $$status

lint: actionlint check-versions
	golangci-lint run
	cd web && pnpm lint

actionlint:
	$(TOOL) actionlint

check-versions:
	@test -n '$(NODE_VERSION)' -a -n '$(GO_VERSION)' -a -n '$(PNPM_VERSION)' -a -n '$(POSTGRES_IMAGE)' -a -n '$(MAILPIT_IMAGE)' || (echo 'check-versions could not read a version from .nvmrc, go.mod, web/package.json or compose.yaml' && exit 1)
	@grep -qx 'FROM node:$(NODE_VERSION)-alpine AS web' Dockerfile || (echo 'The Dockerfile does not use node:$(NODE_VERSION)-alpine, the Node version in .nvmrc' && exit 1)
	@grep -qx 'FROM golang:$(GO_VERSION)-alpine AS build' Dockerfile || (echo 'The Dockerfile does not use golang:$(GO_VERSION)-alpine, the Go version in go.mod' && exit 1)
	@grep -qx 'RUN npm install --global pnpm@$(PNPM_VERSION)' Dockerfile || (echo 'The Dockerfile does not install pnpm@$(PNPM_VERSION), the version in web/package.json' && exit 1)
	@grep -qF '"$(POSTGRES_IMAGE)"' internal/database/databasetest/databasetest.go || (echo 'The database tests do not use $(POSTGRES_IMAGE), the image in compose.yaml' && exit 1)
	@grep -qF '"$(MAILPIT_IMAGE)"' internal/mail/mail_test.go || (echo 'The mail tests do not use $(MAILPIT_IMAGE), the image in compose.yaml' && exit 1)

vuln:
	go tool govulncheck ./...

up:
	docker compose up --build

down:
	docker compose down
