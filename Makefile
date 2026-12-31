APP     := updater
PKG     := ./cmd/updater
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION) -X github.com/lu-zhengda/updater/internal/useragent.Version=$(VERSION)
PREFIX  := /usr/local

# Keep cgo's deployment target aligned with packaging/Info.plist.
export CGO_CFLAGS   ?= -O2 -g -mmacosx-version-min=26.0
export CGO_CXXFLAGS ?= -O2 -g -mmacosx-version-min=26.0
export CGO_LDFLAGS  ?= -O2 -g -mmacosx-version-min=26.0 -Wl,-headerpad_max_install_names

.PHONY: build app panel install install-app uninstall clean test lint

build:
	go build -ldflags "$(LDFLAGS)" -o $(APP) $(PKG)

panel:
	sh scripts/build-panel.sh

# Assemble Updater.app (menu bar app; same binary also provides CLI/TUI).
app: panel build
	sh scripts/mkapp.sh $(APP) $(VERSION) .

# Install Updater.app to /Applications and launch it.
install-app: app
	rm -rf /Applications/Updater.app
	cp -R Updater.app /Applications/Updater.app
	open /Applications/Updater.app

install: build
	install -d $(PREFIX)/bin
	install -m 755 $(APP) $(PREFIX)/bin/$(APP)

uninstall:
	rm -f $(PREFIX)/bin/$(APP)

clean:
	rm -f $(APP)
	rm -rf Updater.app cmd/updater/panelib ui/.build

test: panel
	swift test --package-path ui
	DYLD_LIBRARY_PATH="$(CURDIR)/cmd/updater/panelib:$$DYLD_LIBRARY_PATH" go test -race ./...
	sh scripts/lint.sh

# The CI Lint step: same golangci-lint version, config, and --new-from-rev gate.
lint:
	sh scripts/lint.sh
