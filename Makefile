.PHONY: version-sync check-version build build-daemon build-daemon-debug build-pear \
       sign-daemon sign-daemon-debug \
       run-daemon run-pear run-mcp run-local \
       build-app run-app test-app clean-app \
       test test-daemon test-pear test-live \
       clean install

# Directories
DAEMON_DIR    = daemon
PEAR_DIR      = cmd/pear
DAEMON_RELEASE = $(DAEMON_DIR)/.build/release
DAEMON_DEBUG   = $(DAEMON_DIR)/.build/debug

# Binaries
DAEMON_BIN = pear-daemon
PEAR_BIN   = pear

# Signing — ad-hoc is correct for local CLI use. Apple Development
# certificates trigger provisioning profile validation which fails
# for bare CLI binaries (no bundle to embed a profile in).
CODESIGN_IDENTITY ?= -
ENTITLEMENTS      = $(DAEMON_DIR)/Resources/PearDaemon.entitlements
INFO_PLIST        = Resources/Info.plist

# Install location — ~/.local/bin by default (no sudo needed).
# Override with: make install PREFIX=/usr/local/bin
PREFIX = $(HOME)/.local/bin

# --- Build ---

build: check-version build-daemon build-pear

build-daemon:
	cd $(DAEMON_DIR) && swift build -c release \
		-Xlinker -sectcreate -Xlinker __TEXT \
		-Xlinker __info_plist -Xlinker $(INFO_PLIST)

build-daemon-debug:
	cd $(DAEMON_DIR) && swift build \
		-Xlinker -sectcreate -Xlinker __TEXT \
		-Xlinker __info_plist -Xlinker $(INFO_PLIST)

build-pear:
	cd $(PEAR_DIR) && go build -trimpath -o $(PEAR_BIN) .

# --- Sign ---

sign-daemon: build-daemon
	codesign --force --sign "$(CODESIGN_IDENTITY)" \
		--entitlements $(ENTITLEMENTS) \
		$(DAEMON_RELEASE)/$(DAEMON_BIN)

sign-daemon-debug: build-daemon-debug
	codesign --force --sign "$(CODESIGN_IDENTITY)" \
		--entitlements $(ENTITLEMENTS) \
		$(DAEMON_DEBUG)/$(DAEMON_BIN)

# --- Run ---

run-daemon: sign-daemon-debug
	$(DAEMON_DEBUG)/$(DAEMON_BIN) run

run-pear: build-pear
	$(PEAR_DIR)/$(PEAR_BIN)

run-mcp: build-pear
	$(PEAR_DIR)/$(PEAR_BIN) --mcp

run-local:
	./scripts/run-local

# --- Test ---

test: check-version test-daemon test-pear test-app

# --- Version ---

version-sync:
	./scripts/sync-version.sh

# Keep the Go and Swift binaries on the same local version.
check-version:
	@./scripts/sync-version.sh --check

test-daemon:
	# Xcode 27 emits different test symbols; rely on the actual exit status.
	cd $(DAEMON_DIR) && swift test

test-pear:
	# `-p 1` serializes packages. `internal/app` and `internal/daemon` both
	# drive the single shared pear-daemon over its socket, so running them
	# concurrently means one package's recording state decides whether the
	# other's tests pass (#87).
	#
	# PEAR_LIVE_TESTS is deliberately NOT set here. The mutating
	# live-daemon tests stop and start the real daemon, and on a developer
	# Mac that is the daemon recording the developer (#110). `make test` is
	# the pre-push gate and has to be safe to run at any moment; use
	# `make test-live` to include them.
	cd $(PEAR_DIR) && go test -p 1 ./...

# Opt in to the mutating live-daemon tests. These stop and start the real
# daemon on this machine. They restore the state they found, but the
# session they interrupt is closed for good — a `stop` ends a session and
# nothing can reopen it. Skips itself if the daemon is paused.
test-live:
	cd $(PEAR_DIR) && PEAR_LIVE_TESTS=1 go test -p 1 -count=1 ./...

# --- Clean ---

clean:
	cd $(DAEMON_DIR) && swift package clean
	rm -f $(PEAR_DIR)/$(PEAR_BIN)

# --- Install ---

install: sign-daemon build-pear
	install -d $(PREFIX)
	install -m 755 $(DAEMON_RELEASE)/$(DAEMON_BIN) $(PREFIX)/$(DAEMON_BIN)
	install -m 755 $(PEAR_DIR)/$(PEAR_BIN) $(PREFIX)/$(PEAR_BIN)
	@if [ -d "$(DAEMON_RELEASE)/FluidAudio_FluidAudio.bundle" ]; then \
		ditto "$(DAEMON_RELEASE)/FluidAudio_FluidAudio.bundle" "$(PREFIX)/FluidAudio_FluidAudio.bundle"; \
	fi
	@echo ""
	@echo "Installed to $(PREFIX):"
	@echo "  $(PREFIX)/$(DAEMON_BIN)"
	@echo "  $(PREFIX)/$(PEAR_BIN)  (TUI default, --mcp for MCP server)"

# --- macOS App (SwiftUI) ---
# A native front-end to the daemon. Assembled into a signed .app bundle so it
# runs as a proper GUI/menu-bar app (the bare SwiftPM binary lacks an
# Info.plist and won't activate correctly).
APP_DIR        = app
APP_RELEASE    = $(APP_DIR)/.build/release
APP_BIN        = PearApp
APP_BUNDLE     = $(APP_DIR)/.build/Pear.app
APP_INFO_PLIST = $(APP_DIR)/Resources/Info.plist

build-app:
	cd $(APP_DIR) && swift build -c release --product PearApp
	@rm -rf "$(APP_BUNDLE)"
	@mkdir -p "$(APP_BUNDLE)/Contents/MacOS" "$(APP_BUNDLE)/Contents/Resources"
	@cp "$(APP_RELEASE)/$(APP_BIN)" "$(APP_BUNDLE)/Contents/MacOS/$(APP_BIN)"
	@cp "$(APP_INFO_PLIST)" "$(APP_BUNDLE)/Contents/Info.plist"
	@codesign --force --deep --sign "$(CODESIGN_IDENTITY)" "$(APP_BUNDLE)" >/dev/null 2>&1 || true
	@echo "Built $(APP_BUNDLE)"

run-app: build-app
	open "$(APP_BUNDLE)"

test-app:
	cd $(APP_DIR) && swift test

clean-app:
	cd $(APP_DIR) && swift package clean
	rm -rf "$(APP_BUNDLE)"
