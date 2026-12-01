.PHONY: build install clean offline-bundle

UNAME := $(shell uname)
VERSION ?= 0.1.0
HASH ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION) -X main.buildHash=$(HASH)

build:
	go build -ldflags "$(LDFLAGS)" -o godpack ./cmd/godpack
	@if [ "$(UNAME)" = "Darwin" ]; then \
		codesign -f -s - godpack 2>/dev/null || true; \
	fi

install: build
	mkdir -p ~/bin
	install -m 755 godpack ~/bin/godpack
	@if [ "$(UNAME)" = "Darwin" ]; then \
		codesign -f -s - ~/bin/godpack 2>/dev/null || true; \
	fi
	@echo "Installed to ~/bin/godpack"

clean:
	rm -f godpack

# Оффлайн-бандл для Linux (amd64+arm64) → out/offline/
# Версия по умолчанию — у скрипта (0.1.0-dev.<hash>); релизная — через
# make offline-bundle VERSION=0.1.0 (origin=default — «не переопределяли»)
offline-bundle:
	@./scripts/offline_bundle.sh --hash "$(HASH)" $(if $(filter command line,$(origin VERSION)),--version "$(VERSION)",)
