# All tooling runs in containers; the host only needs Docker.
UID_GID   := $(shell id -u):$(shell id -g)
GO_IMAGE  := golang:1.26.10-alpine
NODE_IMAGE:= node:22-alpine
GO_RUN    := docker run --rm -u $(UID_GID) -e HOME=/tmp -e GOCACHE=/tmp/gocache -e GOMODCACHE=/tmp/gomod \
             -v multiagent-gomod:/tmp/gomod -v multiagent-gocache:/tmp/gocache -v $(CURDIR):/src -w /src $(GO_IMAGE)
NODE_RUN  := docker run --rm -u $(UID_GID) -e HOME=/tmp -v $(CURDIR)/web:/app -w /app $(NODE_IMAGE)
DEV       := docker compose -f docker-compose.yml -f docker-compose.dev.yml

.PHONY: up down logs ps dev dev-down gen sqlc tygo test vet fmt web-build web-check check volumes

up:            ## build and start the stack (http://127.0.0.1:8180)
	docker compose up -d --build
down:
	docker compose down
logs:
	docker compose logs -f --tail=100
ps:
	docker compose ps

dev:           ## hot-reload stack (UI on http://127.0.0.1:5173)
	$(DEV) up --build
dev-down:
	$(DEV) down

gen: sqlc tygo ## regenerate sqlc code and TypeScript types
sqlc:
	docker run --rm -u $(UID_GID) -v $(CURDIR):/src -w /src sqlc/sqlc:1.31.1 generate
tygo: volumes
	$(GO_RUN) go run github.com/gzuidhof/tygo@v0.2.21 generate

test: volumes  ## Go unit tests
	$(GO_RUN) go test ./...
vet: volumes
	$(GO_RUN) go vet ./...
fmt: volumes
	$(GO_RUN) gofmt -w .

web-build:
	$(NODE_RUN) sh -c "npm ci --no-audit --no-fund && npm run build"
web-check:
	$(NODE_RUN) sh -c "npm test && npm run typecheck"

check: vet test web-check ## everything CI would run

volumes:       ## named caches, owned by the invoking user
	@docker volume create multiagent-gomod >/dev/null
	@docker volume create multiagent-gocache >/dev/null
	@docker run --rm -v multiagent-gomod:/a -v multiagent-gocache:/b alpine:3.24 chown $(UID_GID) /a /b
