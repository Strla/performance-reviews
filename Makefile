BINARY := bin/performance-reviews

.PHONY: web generate build run test lint vuln up down

web:
	cd web && pnpm install --frozen-lockfile && pnpm build

generate:
	go generate ./...

build: web
	CGO_ENABLED=0 go build -trimpath -o $(BINARY) ./cmd/performance-reviews

run: build
	$(BINARY) serve

test:
	go test -race ./...

lint:
	golangci-lint run
	cd web && pnpm lint

vuln:
	go tool govulncheck ./...

up:
	docker compose up --build

down:
	docker compose down
