BINARY := bin/performance-reviews
ACTIONLINT := go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12

.PHONY: web generate build run test lint actionlint vuln up down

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

lint: actionlint
	golangci-lint run
	cd web && pnpm lint

actionlint:
	$(ACTIONLINT)

vuln:
	go tool govulncheck ./...

up:
	docker compose up --build

down:
	docker compose down
