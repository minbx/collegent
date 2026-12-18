# All tooling runs in containers; the host only needs Docker.
UID_GID   := $(shell id -u):$(shell id -g)
GO_IMAGE  := golang:1.26.10-alpine
NODE_IMAGE:= node:22-alpine
GO_RUN    := docker run --rm -u $(UID_GID) -e HOME=/tmp -e GOCACHE=/tmp/gocache -e GOMODCACHE=/tmp/gomod \
             -v collegent-gomod:/tmp/gomod -v collegent-gocache:/tmp/gocache -v $(CURDIR):/src -w /src $(GO_IMAGE)
# Tests run as root, like the sandbox service, whose tests hand files to the agent
# user; they get caches of their own so the user-owned ones stay writable.
GO_ROOT_RUN := docker run --rm -e GOCACHE=/tmp/gocache -e GOMODCACHE=/tmp/gomod \
             -v collegent-gomod-root:/tmp/gomod -v collegent-gocache-root:/tmp/gocache -v $(CURDIR):/src -w /src $(GO_IMAGE)
NODE_RUN  := docker run --rm -u $(UID_GID) -e HOME=/tmp -v $(CURDIR)/web:/app -w /app $(NODE_IMAGE)
DEV       := docker compose -f docker-compose.yml -f docker-compose.dev.yml

.PHONY: up down logs ps dev dev-down gen sqlc tygo test vet fmt fmt-check web-build web-check check volumes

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

test:          ## Go unit tests
	$(GO_ROOT_RUN) go test ./...
vet: volumes
	$(GO_RUN) go vet ./...
fmt: volumes
	$(GO_RUN) gofmt -w .
fmt-check: volumes
	@out=$$($(GO_RUN) gofmt -l .); if [ -n "$$out" ]; then echo "not gofmt-ed:"; echo "$$out"; exit 1; fi

web-build:
	$(NODE_RUN) sh -c "npm ci --no-audit --no-fund && npm run build"
web-check:
	$(NODE_RUN) sh -c "npm ci --no-audit --no-fund && npm test && npm run typecheck"

check: fmt-check vet test web-check ## what CI runs, except the generated-code check

volumes:       ## named caches, owned by the invoking user
	@docker volume create collegent-gomod >/dev/null
	@docker volume create collegent-gocache >/dev/null
	@docker run --rm -v collegent-gomod:/a -v collegent-gocache:/b alpine:3.24 chown $(UID_GID) /a /b
