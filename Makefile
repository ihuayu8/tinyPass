.PHONY: all dev-api dev-web build-web build-bin build docker test clean

GO ?= $(shell which go 2>/dev/null || mise which go)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -s -w -X main.version=$(VERSION)

all: build

web/node_modules:
	cd web && pnpm install

build-web: web/node_modules
	cd web && pnpm run build

build-bin:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/tinypass ./cmd/tinypass

build: build-web build-bin

dev-api:
	TINYPASS_DATA_DIR=./data TINYPASS_PANEL_ADDR=:8080 TINYPASS_ENABLE_PROXY=true TINYPASS_HTTP_ADDR=:18080 TINYPASS_HTTPS_ADDR=:18443 $(GO) run ./cmd/tinypass

dev-web: web/node_modules
	cd web && pnpm run dev

test:
	$(GO) test -v -race ./...

docker:
	docker build -f deploy/Dockerfile -t tinypass:latest .

clean:
	rm -rf bin/ web/dist/
