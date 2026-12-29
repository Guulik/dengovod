ifeq ($(OS),Windows_NT)
    TAILSCALE_SETUP = powershell -NoProfile -ExecutionPolicy Bypass -File scripts/tailscale-setup.ps1
    TAILSCALE_URL = powershell -NoProfile -ExecutionPolicy Bypass -File scripts/tailscale-url.ps1
else
    NODE_BIN := /opt/homebrew/opt/node@24/bin
    export PATH := $(NODE_BIN):$(PATH)
    TAILSCALE_SETUP = ./scripts/tailscale-setup.sh
    TAILSCALE_URL = ./scripts/tailscale-url.sh
endif

.PHONY: demo dev dev-backend dev-frontend dev-remote tailscale-setup tailscale-url test build

dev:
	$(MAKE) -j2 dev-backend dev-frontend

# Reuse the prepared production build and the private demo directory.
demo:
	@exec ./scripts/demo.sh serve

# Read the address only after setup. Never fall back to a bare --host.
dev-remote: remote_ip = $(firstword $(shell tailscale ip -4))
dev-remote: tailscale-setup
	@echo ""
ifeq ($(OS),Windows_NT)
	@echo Remote URL:
	@$(TAILSCALE_URL)
	@echo Keep this PC awake and leave make dev-remote running.
else
	@echo "Remote URL: $$($(TAILSCALE_URL))"
	@echo "Keep this Mac awake and leave make dev-remote running."
endif
	@echo ""
	$(MAKE) dev FRONTEND_ARGS="--host $(or $(remote_ip),$(error Missing Tailscale IPv4 address)) --port $(or $(DENGOVOD_PORT),5173) --strictPort"

ifeq ($(strip $(HTTP_ADDR)),)
export HTTP_ADDR
dev-backend: override HTTP_ADDR := 127.0.0.1:8080
endif
dev-backend:
	cd backend && go run ./cmd/server

dev-frontend:
	cd frontend && npm run dev $(if $(FRONTEND_ARGS),-- $(FRONTEND_ARGS))

tailscale-setup:
ifeq ($(OS),Windows_NT)
	@$(TAILSCALE_SETUP)
else
	@chmod +x scripts/tailscale-setup.sh scripts/tailscale-url.sh
	@$(TAILSCALE_SETUP)
endif

tailscale-url:
ifeq ($(OS),Windows_NT)
	@$(TAILSCALE_URL)
else
	@chmod +x scripts/tailscale-url.sh
	@$(TAILSCALE_URL)
endif

test:
	cd backend && go test ./...
	cd frontend && npm test -- --run

build:
	cd backend && mkdir -p bin && go build -o bin/server ./cmd/server
	cd frontend && npm run build

