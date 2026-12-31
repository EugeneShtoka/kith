.PHONY: build build-tui build-daemon build-mcp build-notify build-relay build-proxy build-mailbox run run-daemon install deploy undeploy \
	daemon-status daemon-logs daemon-restart daemon-stop \
	test lint fmt fmt-check fix vuln secrets pin-check unit-check arch-check mod-check release-check \
	proto-check docs-check nix-check hooks check coverage coverage-check tools pins-outdated \
	compile cross ci-parity ensure-tools vet script-check quick test-quick test-model arch-quick \
	proto emoji dict-manifest freq-manifest model-manifest keys-doc build-signal signal-check build-gio gio-check apk windows-installer android-check desktop-check

# goolm = mautrix's pure-Go E2EE (no libolm/cgo). Also set in .golangci.yml,
# .goreleaser.yaml and the CI env. With cgo on (the race detector), mautrix's
# cryptohelper links mattn/go-sqlite3, which registers "sqlite3" as ncruces' driver
# does: ncruces' registers under no name (internal/sealeddb opens without one).
export GOFLAGS := -tags=goolm -ldflags=-X=github.com/ncruces/go-sqlite3/driver.driverName=

# ── The same environment as CI ───────────────────────────────────────────────
# Every gate runs what CI runs, with what CI runs it with:
#  - Go: exactly go.mod's `toolchain` line (downloaded once), not whatever go is on
#    PATH, which may be newer. GOTOOLCHAIN=local opts out, for offline work.
#  - No user `go env` file: CI has none, and one can carry GOEXPERIMENT or GOFLAGS
#    that change the build.
#  - golangci-lint, gohawk, govulncheck and the protoc plugins: the go.mod `tool` directive.
#  - goreleaser, gitleaks, buf, markdownlint-cli2 and protoc-gen-es: tools/versions.env
#    and the locks under tools/, installed into .tools by scripts/ensure-tools.sh,
#    which CI runs too.
# scripts/ci-parity-check.sh fails when a `check` gate is not a CI step or back.
GO_TOOLCHAIN := $(shell awk '$$1 == "toolchain" {print $$2}' go.mod)
export GOTOOLCHAIN := $(GO_TOOLCHAIN)
export GOENV := off
export PATH := $(CURDIR)/.tools/bin:$(PATH)
ENSURE   := bash scripts/ensure-tools.sh
GOLANGCI := go tool golangci-lint
GOVULN   := go tool govulncheck
GOHAWK   := go tool gohawk

# CHECK_STRICT=1 (the pre-push hook) fails a gate that would otherwise be skipped
# here, which is only the history secret scan outside the project's own repository.
CHECK_STRICT ?=

# ── Build ────────────────────────────────────────────────────────────────────
# Built as released: CGO_ENABLED=0. With cgo on, mautrix's cryptohelper links
# mattn/go-sqlite3 (via dbutil/litestream) although only modernc is opened.
# `test` keeps cgo: -race needs it.
# Outside its own repository (the tree sits in the $$HOME dotfiles repo) go would
# stamp that repository's commit into the binaries, so vcs stamping is off there.
OWN_REPO := $(shell [ "$$(git rev-parse --show-toplevel 2>/dev/null)" = "$(CURDIR)" ] && echo yes)
BUILDVCS := $(if $(OWN_REPO),,-buildvcs=false)
GOBUILD := CGO_ENABLED=0 go build $(BUILDVCS)
GORUN   := CGO_ENABLED=0 go run $(BUILDVCS)
# Every package, as released (CI's Build step).
compile:
	$(GOBUILD) ./...

# The release targets plus windows (built, not released). CI runs the same target.
CROSS_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 freebsd/amd64 freebsd/arm64 \
	windows/amd64 windows/arm64
cross:
	@set -e; for t in $(CROSS_TARGETS); do \
		echo "cross: $$t"; GOOS=$${t%/*} GOARCH=$${t#*/} $(GOBUILD) ./...; \
	done

# The client needs the daemon (no in-process fallback), so build both by default.
build: build-tui build-daemon build-mcp build-notify build-relay build-proxy

build-tui:
	$(GOBUILD) -o kith ./cmd/kith/

# kith's own Telegram app, from the environment (CI: secrets), never the repository:
# the shell expands them, so make does not echo the hash. Unset, the build has none.
TELEGRAM_X := -X github.com/EugeneShtoka/kith/internal/telegram.builtinID=$${TELEGRAM_API_ID:-} \
	-X github.com/EugeneShtoka/kith/internal/telegram.builtinHash=$${TELEGRAM_API_HASH:-}

build-daemon:
	$(GOBUILD) -ldflags "$(TELEGRAM_X)" -o kithd ./cmd/kithd/

build-mcp:
	$(GOBUILD) -o kith-mcp ./cmd/kith-mcp/

build-notify:
	$(GOBUILD) -o kith-notify ./cmd/kith-notify/

# The desktop window's link to kithd; desktop/ runs ./kith-relay when not packaged.
build-relay:
	$(GOBUILD) -o kith-relay ./cmd/kith-relay/

# This machine's link to the bridge it joined, which every client here dials.
build-proxy:
	$(GOBUILD) -o kith-proxy ./cmd/kith-proxy/

# A mailbox for a mesh, run on a machine of its own (docs/remote.md).
build-mailbox:
	$(GOBUILD) -o kith-mailbox ./cmd/kith-mailbox/

# ── Signal helper ────────────────────────────────────────────────────────────
# kith-signal is the one binary built with cgo: it links libsignal_ffi (Rust), at the
# version mautrix-signal wraps (scripts/build-libsignal.sh builds it; LIBSIGNAL_DIR
# points at a build of your own). Neither target is in `check`: .github/workflows/
# signal.yml runs them, outside ci-ok, so a broken Signal build never blocks a merge
# (it blocks a release).
# The script's directory is taken first, on a line of its own: inside the command it
# feeds, its failure would be lost and the link would fail without saying why.
SIGNAL_TAGS := -tags=goolm,signal
SIGNAL_LIB   = lib=$$(bash scripts/build-libsignal.sh)
SIGNAL_CGO   = CGO_ENABLED=1 CGO_LDFLAGS="-L$$lib"

build-signal:
	@set -e; $(SIGNAL_LIB); \
	$(SIGNAL_CGO) go build $(BUILDVCS) $(SIGNAL_TAGS) -o kith-signal ./cmd/kith-signal/

# The helper's own tests and lint with the signal tag: no other gate compiles it.
signal-check:
	@set -e; $(SIGNAL_LIB); \
	$(SIGNAL_CGO) $(TEST_ENV) go test -race -count=1 $(SIGNAL_TAGS) ./cmd/kith-signal/... ./internal/signalhelper/...; \
	$(SIGNAL_CGO) $(GOLANGCI) run --allow-serial-runners --build-tags=goolm,signal ./cmd/kith-signal/... ./internal/signalhelper/...

# ── The Gio window ───────────────────────────────────────────────────────────
# kith-gio links Gio, which needs cgo and the Wayland, X11 and GL headers (CONTRIBUTING.md,
# Prerequisites). Without the gio tag it builds a stand-in that says so, which is what
# compile, cross and test see; gio-check is the gate that compiles the window.
GIO_TAGS := -tags=goolm,gio

build-gio:
	CGO_ENABLED=1 go build $(BUILDVCS) $(GIO_TAGS) -o kith-gio ./cmd/kith-gio/

gio-check:
	CGO_ENABLED=1 $(TEST_ENV) go test -race -count=1 -timeout 30m $(GIO_TAGS) ./cmd/kith-gio/...
	CGO_ENABLED=1 $(GOLANGCI) run --allow-serial-runners --build-tags=goolm,gio ./cmd/kith-gio/...

# The Android app (docs/android.md): a JDK 17 in JAVA_HOME and the Android SDK with an NDK
# in ANDROID_HOME. gogio builds the Gio window and kith's Go client into an AAR, which the
# Gradle shell in android/ packages with its manifest and the launcher icon. gogio reads
# which permissions to ask for from the window's imports with GOFLAGS' tags, not its own
# -tags. Its AAR leaves out the jars of the Go packages it builds (gioui.org/x/explorer's),
# which an APK gogio builds itself carries, so they are copied beside it. It signs with
# APK_SIGNKEY, made on first use, so a new build updates an installed one. It is for
# phones (arm64) unless APK_ARCH says otherwise: amd64 for an x86_64 emulator, or
# arm64,amd64 for both, which doubles the APK.
GOGIO      := go run gioui.org/cmd/gogio@v0.10.3
APK_SIGNKEY ?= $(HOME)/.local/share/kith-android/debug.keystore
APK_ARCH   ?= arm64
GRADLE     := cd android && ./gradlew --no-daemon -q -Pkith.signkey=$(APK_SIGNKEY)

apk:
	@test -f $(APK_SIGNKEY) || { mkdir -p $(dir $(APK_SIGNKEY)) && \
	  "$(JAVA_HOME)/bin/keytool" -genkeypair -keystore $(APK_SIGNKEY) -storepass android -keypass android \
	    -alias kith -keyalg EC -groupname secp256r1 -validity 10000 -dname 'CN=kith debug'; }
	mkdir -p android/app/libs android/app/build/icon/mipmap-nodpi
	GOFLAGS=$(GIO_TAGS) $(GOGIO) -target android -buildmode archive -arch $(APK_ARCH) -minsdk 29 \
	  -appid org.kith.android -tags goolm,gio -ldflags '-X=github.com/ncruces/go-sqlite3/driver.driverName=' \
	  -o android/app/libs/kith.aar ./cmd/kith-gio/
	for d in $$(GOOS=android CGO_ENABLED=1 GOFLAGS=$(GIO_TAGS) go list -deps -f '{{.Dir}}' ./cmd/kith-gio/); do \
	  find "$$d" -maxdepth 1 -name '*.jar' -exec cp {} android/app/libs/ \; ; done
	cp cmd/kith-gio/appicon.png android/app/build/icon/mipmap-nodpi/ic_launcher_adaptive.png
	$(GRADLE) assembleRelease
	cp android/app/build/outputs/apk/release/app-release.apk kith.apk

# The app builds and Android's lint finds no error in the shell. Without a JDK and the
# Android SDK it is skipped with a warning, as nix-check is without nix; CI sets
# REQUIRE_ANDROID.
android-check:
	@if [ -n "$${JAVA_HOME:-}" ] && [ -n "$${ANDROID_HOME:-}" ]; then \
	  $(MAKE) apk && $(GRADLE) lintRelease; \
	elif [ -n "$${REQUIRE_ANDROID:-}" ]; then \
	  echo "android-check: JAVA_HOME and ANDROID_HOME are required here (REQUIRE_ANDROID is set)" >&2; exit 1; \
	else \
	  echo "android-check: SKIPPED — no JAVA_HOME or ANDROID_HOME; CI builds the app"; \
	fi

# The Windows installer (docs/windows.md), kith-setup.exe, for x64: the programs of a
# release archive and the Gio window, which needs no cgo there. It needs NSIS's makensis.
# gogio gives the window its icon and manifest, from a .syso it leaves beside main.go.
# Not a gate: .github/workflows/windows.yml runs it, outside ci-ok.
WINDOWS_OUT := build/windows
windows-installer:
	@command -v makensis >/dev/null || { echo "windows-installer: makensis (NSIS) is required" >&2; exit 1; }
	rm -rf $(WINDOWS_OUT) && mkdir -p $(WINDOWS_OUT)
	GOOS=windows GOARCH=amd64 $(GOBUILD) -trimpath -ldflags "-s -w $(TELEGRAM_X)" -o $(WINDOWS_OUT)/ \
	  ./cmd/kith ./cmd/kithd ./cmd/kith-mcp ./cmd/kith-notify ./cmd/kith-proxy
	trap 'rm -f cmd/kith-gio/*_windows_amd64.syso' EXIT; \
	  CGO_ENABLED=0 $(GOGIO) -target windows -arch amd64 -minsdk 10 -tags goolm,gio \
	  -ldflags '-s -w -X=github.com/ncruces/go-sqlite3/driver.driverName=' -o $(WINDOWS_OUT)/kith-gio.exe ./cmd/kith-gio/
	makensis -V2 -WX -DVERSION="$$(git describe --tags --always)" -DBIN=$(CURDIR)/$(WINDOWS_OUT) \
	  -DOUT=$(CURDIR)/kith-setup.exe packaging/windows/kith.nsi

# ── Run from source ──────────────────────────────────────────────────────────
# Spawns a detached daemon if none runs — the *installed* one, if present.
run:
	$(GORUN) ./cmd/kith/

# Foreground daemon. Exits 0 at once if the unit already holds the lock.
run-daemon:
	$(GORUN) ./cmd/kithd/

# One coverage profile per make invocation, so concurrent runs (agents, hooks, a
# developer) never write the same file. Pass COVERPROFILE=path to choose one.
# Named by make's PID: unique per invocation, and nothing is created until go test
# writes it.
ifndef COVERPROFILE
COVERPROFILE := $(or $(TMPDIR),/tmp)/kith-cover-$(shell echo $$PPID).out
endif

# Tests never read your data, config or state (a phonebook, a config file): the XDG
# dirs point at an empty home of their own. Fixed rather than fresh per run, so Go's
# test cache, which keys on the environment, stays valid. XDG_CACHE_HOME is left alone:
# it holds Go's build cache.
TEST_HOME := $(or $(TMPDIR),/tmp)/kith-test-home
# The tests' stores (SQLite, sealed) live under t.TempDir and write fsync by fsync,
# which on a disk is most of their time: the cache package takes 8 minutes there and
# 20 seconds on a tmpfs, where fsync costs nothing. So the tests' TMPDIR is /dev/shm
# where there is one (Linux, CI's runners); it is short enough for their sockets.
TEST_TMP  := $(shell [ -d /dev/shm ] && [ -w /dev/shm ] && echo /dev/shm)
TEST_ENV  := XDG_DATA_HOME=$(TEST_HOME)/data XDG_CONFIG_HOME=$(TEST_HOME)/config XDG_STATE_HOME=$(TEST_HOME)/state \
	$(if $(TEST_TMP),TMPDIR=$(TEST_TMP))

# CI splits the tests over parallel jobs by TEST_GROUP: the three slowest packages each on
# a runner of its own, the network adapters in two groups, and the rest (each job writes
# its own profile; the coverage-gate job merges them). Unset, as locally, every package.
TEST_ADAPTERS := ./internal/matrix/... ./internal/telegram/... ./internal/slack/... ./internal/whatsapp/...
TEST_NETWORKS := ./internal/gmessages/... ./internal/meta/... ./internal/instagram/... ./internal/linkedin/... ./internal/signal/...
ifeq ($(TEST_GROUP),db)
TEST_PKGS := ./internal/db/...
else ifeq ($(TEST_GROUP),tui)
TEST_PKGS := ./internal/tui/...
else ifeq ($(TEST_GROUP),daemon)
TEST_PKGS := ./internal/daemon/...
else ifeq ($(TEST_GROUP),adapters)
TEST_PKGS := $(TEST_ADAPTERS)
else ifeq ($(TEST_GROUP),networks)
TEST_PKGS := $(TEST_NETWORKS)
else ifeq ($(TEST_GROUP),rest)
TEST_PKGS = $(shell go list ./... | grep -v -e '/internal/db$$' -e '/internal/tui$$' -e '/internal/daemon$$' \
	-e '/internal/matrix$$' -e '/internal/telegram$$' -e '/internal/slack$$' -e '/internal/whatsapp$$' \
	-e '/internal/gmessages$$' -e '/internal/meta$$' -e '/internal/instagram$$' -e '/internal/linkedin$$' -e '/internal/signal$$')
else ifeq ($(TEST_GROUP),)
TEST_PKGS := ./...
else
$(error TEST_GROUP is db, tui, daemon, adapters, networks, rest, or unset for every package)
endif

# -count=1: never serve cached results. The profile feeds coverage-gate.
test:
	$(TEST_ENV) go test -race -count=1 -coverprofile=$(COVERPROFILE) $(TEST_PKGS)

# The mesh's model tests (its failure reviews) without the race detector, all their
# seeds: under -race `test` runs fewer, to fit go test's ten minutes.
test-model:
	$(TEST_ENV) go test -count=1 ./internal/mesh/...

# The pre-push gate's tests: no race detector, and from Go's test cache, so a package
# whose code and tests did not change is not run again. CI runs `test`.
# Every package in one go test, which CI splits over four runners: a package at a time
# per two cores (at least two), so each package's own parallel tests are not starved
# into their waits, and twenty minutes for one package (go test's default is ten; the
# cache package alone comes close under load).
QUICK_P := $(shell n=$$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4); echo $$(( n / 2 > 2 ? n / 2 : 2 )))

test-quick:
	$(TEST_ENV) go test -p $(QUICK_P) -timeout 20m ./...

# --allow-serial-runners: a second concurrent run waits for the first instead of
# failing with "parallel golangci-lint is running". gohawk's core analyzers add what
# golangci-lint has no check for: goroutines not joined, contradictory lock order, a
# lock or resource kept on some return path, goroutines in a loop sharing a local.
lint:
	$(GOLANGCI) run --allow-serial-runners ./...
	$(GOHAWK) ./...

fmt:
	$(GOLANGCI) fmt ./...

# Reports diffs without rewriting (for check/CI).
fmt-check:
	$(GOLANGCI) fmt --diff ./...

# go vet alone (the pre-commit hook; lint runs it too, with more).
vet:
	go vet ./...

# Auto-fix everything that can be fixed without human judgment.
fix:
	go mod tidy
	go fmt ./...
	$(GOLANGCI) run --fix ./...

# Go modules, the npm tree the gates run (markdownlint-cli2's lock), and what the
# desktop ships (its runtime tree; the dev tree is audited weekly, without blocking).
vuln:
	$(GOVULN) ./...
	scripts/npm-audit.sh tools/markdownlint
	scripts/npm-audit.sh desktop

# Regenerate api/proto codegen: Go, and the desktop's TypeScript. Output is committed.
proto:
	@$(ENSURE) protoc-gen-es
	buf lint
	buf generate
	buf generate --template buf.gen.ts.yaml

# Generated tables/manifests below are committed so builds need no network.
emoji:
	python3 scripts/gen-emoji.py
	gofmt -w internal/emoji/generated.go internal/emoji/slack.go

# The [keys] part of internal/config/default.toml, rendered from keySections
# (internal/config/keytable.go). A config test fails while the file is stale.
keys-doc:
	go generate ./internal/config/

# Pins + SHA-256 of LibreOffice dictionaries (downloads ~45 MB).
dict-manifest:
	python3 scripts/gen-dict-manifest.py
	gofmt -w internal/spell/dictionaries_generated.go

# Pins, hashes and pruned sizes of word-frequency lists (downloads ~180 MB).
freq-manifest:
	python3 scripts/gen-freq-manifest.py
	gofmt -w internal/spell/frequencies_generated.go

# Completion-model pins; hashes come from the HuggingFace API (no download).
model-manifest:
	python3 scripts/gen-model-manifest.py
	gofmt -w internal/llamacpp/models/models_generated.go

# Scan history (only when this dir is its own repo root) and the working tree.
secrets:
	@$(ENSURE) gitleaks
	@if [ -n "$(OWN_REPO)" ]; then \
		gitleaks git --redact --no-banner; \
	elif [ -n "$(CHECK_STRICT)" ]; then \
		echo "secrets: FAILED — no history to scan: $(CURDIR) is not the root of its own git repository." >&2; \
		exit 1; \
	else \
		echo "secrets: history scan SKIPPED — $(CURDIR) is not the root of its own git repository."; \
	fi
	gitleaks dir --redact --no-banner

# Supply-chain guard: every GitHub Actions `uses:` ref must stay SHA-pinned.
pin-check:
	bash scripts/actions-pin-check.sh

# The tools go.mod cannot pin, at tools/versions.env's versions (cheap when current).
ensure-tools:
	@$(ENSURE)

proto-check:
	@$(ENSURE) buf protoc-gen-es
	PROTO_CHECK_REQUIRED=1 bash scripts/proto-check.sh

# The Nix flake builds: flake.lock resolves and packaging/nix/package.nix's vendorHash
# matches the modules go.mod names. Both go stale silently (every dependency bump
# changes the hash; nix prints the new one). Without nix it is skipped with a warning,
# as the secret scan skips history outside a repository; CI sets REQUIRE_NIX.
nix-check:
	@if command -v nix >/dev/null 2>&1; then \
	  nix --extra-experimental-features 'nix-command flakes' build .#default --no-link --print-build-logs; \
	elif [ -n "$${REQUIRE_NIX:-}" ]; then \
	  echo "nix-check: nix is required here (REQUIRE_NIX is set)" >&2; exit 1; \
	else \
	  echo "nix-check: SKIPPED — nix is not installed; CI builds the flake"; \
	fi

# .goreleaser.yaml is valid, checked by the goreleaser the release runs.
release-check:
	@$(ENSURE) goreleaser
	goreleaser check

# The Markdown, and the tests that read docs/ (a change of docs alone runs this gate and
# no other: scripts/docs-only.sh). A new test that reads docs/ goes in one of these
# packages with Doc in its name, or this line names its package.
docs-check:
	@$(ENSURE) markdownlint
	markdownlint-cli2 "*.md" "docs/**/*.md" ".github/**/*.md" "planning/*.md"
	$(TEST_ENV) go test -count=1 -run 'Doc' ./internal/config/ ./internal/db/

# The desktop: install from the lock (no install scripts, no Electron binary), then
# typecheck, lint, format, unit tests, an `electron-forge package` and the audit of
# what it ships. scripts/desktop-check.sh says how. The package holds ./kith-relay.
desktop-check: build-relay
	bash scripts/desktop-check.sh

# go.mod/go.sum are tidy and every module matches its checksum. Also in GoReleaser's
# before-hook, where a failure would come only after every other gate passed.
mod-check:
	go mod tidy -diff
	go mod verify

# Every `check` gate is a CI step, and every CI make target is a `check` gate.
ci-parity:
	bash scripts/ci-parity-check.sh

# The gate scripts' own tests (ensure-tools, ci-parity), offline.
script-check:
	bash scripts/test/tools-test.sh

# Every package must be named by a depguard rule, and no function may be reachable only
# from tests: tests build their own fixtures, and code no binary runs is not code.
arch-check: arch-quick
	@out=$$(CGO_ENABLED=0 go tool deadcode -tags=goolm ./cmd/...) || exit 1; \
	if [ -n "$$out" ]; then echo "$$out"; echo "arch-check: functions only tests reach (move them into a _test.go file, or delete them)"; exit 1; fi

# arch-check without deadcode's whole-program analysis (most of its time).
arch-quick:
	bash scripts/depguard-coverage-check.sh
	bash scripts/deps-check.sh
	go run scripts/testonly.go
	go run scripts/durationcheck.go

# The plain and templated units must configure the same sandbox.
unit-check:
	bash scripts/unit-check.sh

# Enable the tracked pre-commit/pre-push secret-scan hooks for this clone.
hooks:
	git config core.hooksPath .githooks
	@echo "hooks enabled: secrets + fmt + vet before a commit, secrets + make check before a push."
	@echo "Install gitleaks for full secret-scan coverage:"
	@echo "  https://github.com/gitleaks/gitleaks"

# The tools the workflows pin by hand (Dependabot does not bump them) against their
# latest releases; the weekly workflow runs it too. Needs network.
pins-outdated:
	bash scripts/pinned-tools.sh

# Print the pinned versions of the tool-directive tools (sanity check).
tools: ensure-tools
	@go version
	@go tool golangci-lint version
	@go tool govulncheck -version | head -2
	@goreleaser --version | grep -m1 GitVersion
	@echo "gitleaks $$(gitleaks version)"
	@echo "buf $$(buf --version)"
	@markdownlint-cli2 --help | head -1

# Test-coverage report: total summary to stdout + browsable HTML in coverage.html.
coverage:
	$(TEST_ENV) go test -count=1 -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1
	go tool cover -html=coverage.out -o coverage.html

# Floors in scripts/coverage-gate.sh, over the profile from `test`, or (CI) the
# profiles of its TEST_GROUP jobs, merged.
COVERPROFILES ?= $(COVERPROFILE)
coverage-gate:
	bash scripts/coverage-gate.sh $(COVERPROFILES); status=$$?; rm -f $(COVERPROFILES); exit $$status

coverage-check: test coverage-gate

# The pre-push gate: what this machine can say in about a minute. The race detector and
# the coverage floors, cross builds, the vulnerability scan, deadcode, the Nix flake and
# the release config are CI's (`check`); pushing a tag runs them here too.
quick: mod-check compile test-quick lint fmt-check secrets pin-check unit-check arch-quick \
	ci-parity script-check proto-check docs-check desktop-check

# Every CI gate, with CI's tools (ci-parity-check.sh holds the two lists equal).
# Non-mutating. CHECK_STRICT=1 also fails what would be skipped here.
check: mod-check compile test test-model coverage-gate cross lint fmt-check vuln secrets pin-check unit-check \
	arch-check ci-parity script-check release-check proto-check docs-check desktop-check nix-check gio-check android-check

# ── Deploy ───────────────────────────────────────────────────────────────────
# Default install is per-user ($HOME/.local/bin); `make deploy PREFIX=/usr/local`
# for machine-wide (sudo only if BINDIR is not writable). Units get ExecStart
# rewritten to BINDIR by scripts/render-units.sh.
PREFIX  ?= $(HOME)/.local
BINDIR  ?= $(PREFIX)/bin
UNITDIR ?= $(HOME)/.config/systemd/user
UNIT    := kithd.service
NOTIFY_UNIT := kith-notify.service
PROXY_UNIT  := kith-proxy.service
APPDIR  ?= $(HOME)/.local/share/applications
DESKTOP := kith.desktop

# systemd where available, launchd on macOS, otherwise binaries only.
UNAME_S := $(shell uname -s)
HAVE_SYSTEMCTL := $(shell command -v systemctl >/dev/null 2>&1 && echo yes)
LAUNCHAGENTDIR ?= $(HOME)/Library/LaunchAgents
PLIST_SRC   := packaging/macos/io.github.eugeneshtoka.kithd.plist
PLIST_LABEL := io.github.eugeneshtoka.kithd
PLIST       := $(LAUNCHAGENTDIR)/$(PLIST_LABEL).plist
PLIST_LOG   := kithd.log
NOTIFY_PLIST_SRC   := packaging/macos/io.github.eugeneshtoka.kith-notify.plist
NOTIFY_PLIST_LABEL := io.github.eugeneshtoka.kith-notify
NOTIFY_PLIST       := $(LAUNCHAGENTDIR)/$(NOTIFY_PLIST_LABEL).plist
PROXY_PLIST_SRC    := packaging/macos/io.github.eugeneshtoka.kith-proxy.plist
PROXY_PLIST_LABEL  := io.github.eugeneshtoka.kith-proxy
PROXY_PLIST        := $(LAUNCHAGENTDIR)/$(PROXY_PLIST_LABEL).plist

install: build
	@set -eu; \
	if { [ -d "$(BINDIR)" ] && [ -w "$(BINDIR)" ]; } || mkdir -p "$(BINDIR)" 2>/dev/null; then SUDO=""; \
	else SUDO="sudo"; echo "==> $(BINDIR) is not writable — installing the binaries with sudo"; sudo mkdir -p "$(BINDIR)"; fi; \
	for b in kith kithd kith-mcp kith-notify kith-proxy; do $$SUDO install -m755 "$$b" "$(BINDIR)/$$b"; done; \
	echo "==> binaries -> $(BINDIR)/kith, $(BINDIR)/kithd, $(BINDIR)/kith-mcp, $(BINDIR)/kith-notify, $(BINDIR)/kith-proxy"
ifeq ($(HAVE_SYSTEMCTL),yes)
	@bash scripts/render-units.sh "$(BINDIR)" "$(UNITDIR)"
	@systemctl --user daemon-reload
	@echo "==> units    -> $(UNITDIR)/$(UNIT), $(UNITDIR)/$(NOTIFY_UNIT), $(UNITDIR)/$(PROXY_UNIT)  (ExecStart=$(BINDIR)/…)"
else ifeq ($(UNAME_S),Darwin)
	@echo "==> no systemd on macOS — \`make deploy\` installs a LaunchAgent instead"
else
	@echo "==> no systemctl — systemd units skipped; start the daemon yourself: $(BINDIR)/kithd (kith starts kith-notify)"
endif
ifneq ($(UNAME_S),Darwin)
	@install -d "$(APPDIR)"
	@sed 's|^Exec=.*|Exec=$(BINDIR)/kith --open %u|' packaging/desktop/$(DESKTOP) > "$(APPDIR)/$(DESKTOP)"
	@chmod 0644 "$(APPDIR)/$(DESKTOP)"
	@command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$(APPDIR)" || true
	@command -v xdg-mime >/dev/null 2>&1 && xdg-mime default "$(DESKTOP)" x-scheme-handler/matrix x-scheme-handler/tg x-scheme-handler/whatsapp x-scheme-handler/sgnl x-scheme-handler/kith || true
	@echo "==> handler  -> $(APPDIR)/$(DESKTOP)  (matrix:, tg:, whatsapp:, sgnl: and kith: links open in kith)"
endif

# install + (re)start the daemon and wait for its socket.
#  - import only *set* session vars: importing an unset one clears it in the manager.
#  - restart, not start, so the new binary runs.
#  - the socket is named by the config's instance, so wait for any socket newer than a marker.
#    Not the Signal helper's (signal-*.sock), which kithd also makes there, nor
#    kith-proxy's (*-proxy.sock): they say nothing of whether kithd came up.
#    `activating` (auto-restart) is not failure: don't send users to re-login,
#    which costs the device its E2EE identity.
ifeq ($(HAVE_SYSTEMCTL),yes)
deploy: install
	@set -eu; \
	rt="$${XDG_RUNTIME_DIR:-/run/user/$$(id -u)}"; \
	for v in WAYLAND_DISPLAY DISPLAY DBUS_SESSION_BUS_ADDRESS; do \
	  printenv "$$v" >/dev/null 2>&1 && systemctl --user import-environment "$$v" || true; \
	done; \
	sockdir="$$rt/kith"; \
	marker=$$(mktemp "$${TMPDIR:-/tmp}/kith-deploy.XXXXXX"); \
	trap 'rm -f "$$marker"' EXIT; \
	systemctl --user enable "$(UNIT)" "$(NOTIFY_UNIT)" "$(PROXY_UNIT)" >/dev/null; \
	systemctl --user restart "$(UNIT)"; \
	systemctl --user restart "$(PROXY_UNIT)" || echo "!!  $(PROXY_UNIT) did not start: clients here dial the bridge themselves. See: journalctl --user -u $(PROXY_UNIT)"; \
	systemctl --user restart "$(NOTIFY_UNIT)" || echo "!!  $(NOTIFY_UNIT) did not start: no desktop notifications. See: journalctl --user -u $(NOTIFY_UNIT)"; \
	sock=""; \
	i=0; while [ $$i -lt 240 ]; do \
	  sock=$$(find "$$sockdir" -maxdepth 1 -type s -newer "$$marker" ! -name 'signal-*' ! -name '*-proxy.sock' 2>/dev/null | head -n 1); \
	  [ -n "$$sock" ] && break; \
	  case "$$(systemctl --user is-active "$(UNIT)" 2>/dev/null)" in \
	    failed|inactive) break ;; \
	  esac; \
	  sleep 0.25; i=$$((i+1)); \
	done; \
	restarts=$$(systemctl --user show "$(UNIT)" -p NRestarts --value 2>/dev/null || echo 0); \
	if systemctl --user is-active --quiet "$(UNIT)" && [ -n "$$sock" ]; then \
	  echo "==> $(UNIT) is up; socket $$sock"; \
	  echo "    run the client: $(BINDIR)/kith"; \
	elif [ "$${restarts:-0}" -gt 0 ]; then \
	  echo "!!  $(UNIT) is still coming up — $$restarts restart(s) so far. Last 20 lines:"; \
	  systemctl --user --no-pager --lines=20 status "$(UNIT)" || true; \
	  echo "    The unit retries every 5s and never gives up, so this may right itself."; \
	  echo "    Watch it with:  journalctl --user -u $(UNIT) -f"; \
	  exit 1; \
	else \
	  echo "!!  $(UNIT) did not come up. Last 20 lines:"; \
	  systemctl --user --no-pager --lines=20 status "$(UNIT)" || true; \
	  echo "    A daemon cannot log in — if it says there is no saved session, run:"; \
	  echo "      $(BINDIR)/kith login"; \
	  exit 1; \
	fi
else ifeq ($(UNAME_S),Darwin)
# macOS: render the plist and bootout+bootstrap.
deploy: install
	@set -eu; \
	install -d "$(LAUNCHAGENTDIR)" "$(HOME)/Library/Logs"; \
	sed -e 's|<string>io.github.eugeneshtoka.kithd</string>|<string>$(PLIST_LABEL)</string>|' \
	    -e 's|PATH="|PATH="$(BINDIR):|' \
	    -e 's|kithd.log|$(PLIST_LOG)|' \
	    "$(PLIST_SRC)" > "$(PLIST)"; \
	sed -e 's|PATH="|PATH="$(BINDIR):|' "$(NOTIFY_PLIST_SRC)" > "$(NOTIFY_PLIST)"; \
	sed -e 's|PATH="|PATH="$(BINDIR):|' "$(PROXY_PLIST_SRC)" > "$(PROXY_PLIST)"; \
	chmod 0644 "$(PLIST)" "$(NOTIFY_PLIST)" "$(PROXY_PLIST)"; \
	uid=$$(id -u); \
	launchctl bootout "gui/$$uid/$(PLIST_LABEL)" 2>/dev/null || true; \
	launchctl bootstrap "gui/$$uid" "$(PLIST)"; \
	launchctl bootout "gui/$$uid/$(NOTIFY_PLIST_LABEL)" 2>/dev/null || true; \
	launchctl bootstrap "gui/$$uid" "$(NOTIFY_PLIST)"; \
	launchctl bootout "gui/$$uid/$(PROXY_PLIST_LABEL)" 2>/dev/null || true; \
	launchctl bootstrap "gui/$$uid" "$(PROXY_PLIST)"; \
	echo "==> LaunchAgents -> $(PLIST), $(NOTIFY_PLIST), $(PROXY_PLIST)"; \
	echo "    log: ~/Library/Logs/$(PLIST_LOG)"; \
	echo "    run the client: $(BINDIR)/kith"; \
	echo "    no saved session yet? $(BINDIR)/kith login"
else
deploy: install
	@echo "!!  no systemd and not macOS: nothing to enable. The binaries are in $(BINDIR);"
	@echo "    run the daemon under your own supervisor, e.g.  $(BINDIR)/kithd"
endif

# Stop/disable kithd, kith-notify and kith-proxy and remove what `install` wrote.
# The matrix: and tg: associations are removed only where they still name kith.desktop.
# Config, cache, crypto store and keyring session are kept.
undeploy:
	@set -eu; \
	if [ "$(HAVE_SYSTEMCTL)" = yes ]; then \
	  systemctl --user disable --now "$(UNIT)" "$(NOTIFY_UNIT)" "$(PROXY_UNIT)" 2>/dev/null || true; \
	  rm -f "$(UNITDIR)/$(UNIT)" "$(UNITDIR)/$(NOTIFY_UNIT)" "$(UNITDIR)/$(PROXY_UNIT)"; \
	  for f in "$(UNITDIR)"/kithd-?*.service "$(UNITDIR)"/kith-notify-?*.service; do \
	    head -n1 "$$f" 2>/dev/null | grep -q '^# Written by kith for its config' || continue; \
	    u=$$(basename "$$f"); \
	    systemctl --user disable --now "$$u" 2>/dev/null || true; \
	    rm -f "$$f"; \
	    echo "==> stopped and removed $$u, which kith wrote for its own config"; \
	  done; \
	  systemctl --user daemon-reload; \
	  echo "==> removed $(UNITDIR)/$(UNIT), $(UNITDIR)/$(NOTIFY_UNIT), $(UNITDIR)/$(PROXY_UNIT)"; \
	fi; \
	if [ "$(UNAME_S)" = Darwin ]; then \
	  uid=$$(id -u); \
	  for p in "$(LAUNCHAGENTDIR)"/io.github.eugeneshtoka.kithd*.plist "$(LAUNCHAGENTDIR)"/io.github.eugeneshtoka.kith-notify*.plist "$(LAUNCHAGENTDIR)"/io.github.eugeneshtoka.kith-proxy.plist; do \
	    [ -e "$$p" ] || continue; \
	    label=$$(basename "$$p" .plist); \
	    launchctl bootout "gui/$$uid/$$label" 2>/dev/null || true; \
	    rm -f "$$p"; \
	    echo "==> removed LaunchAgent $$label"; \
	  done; \
	fi; \
	if [ -e "$(BINDIR)/kith" ] || [ -e "$(BINDIR)/kithd" ] || [ -e "$(BINDIR)/kith-mcp" ] || [ -e "$(BINDIR)/kith-notify" ] || [ -e "$(BINDIR)/kith-proxy" ]; then \
	  if [ -w "$(BINDIR)" ]; then SUDO=""; else SUDO="sudo"; fi; \
	  $$SUDO rm -f "$(BINDIR)/kith" "$(BINDIR)/kithd" "$(BINDIR)/kith-mcp" "$(BINDIR)/kith-notify" "$(BINDIR)/kith-proxy"; \
	  echo "==> removed $(BINDIR)/kith, $(BINDIR)/kithd, $(BINDIR)/kith-mcp, $(BINDIR)/kith-notify, $(BINDIR)/kith-proxy"; \
	fi; \
	if [ "$(UNAME_S)" != Darwin ]; then \
	  rm -f "$(APPDIR)/$(DESKTOP)"; \
	  command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$(APPDIR)" || true; \
	  echo "==> removed $(APPDIR)/$(DESKTOP)"; \
	  for list in "$${XDG_CONFIG_HOME:-$$HOME/.config}/mimeapps.list" "$(APPDIR)/mimeapps.list"; do \
	    [ -f "$$list" ] || continue; \
	    for scheme in matrix tg whatsapp sgnl kith; do \
	      grep -Eq "^x-scheme-handler/$$scheme=(.*;)?kith\.desktop(;|$$)" "$$list" || continue; \
	      sed -i -e "/^x-scheme-handler\/$$scheme=/{s/\([=;]\)kith\.desktop\(;\|$$\)/\1/;/^x-scheme-handler\/$$scheme=;*$$/d;}" "$$list"; \
	      echo "==> removed the $$scheme: handler association from $$list"; \
	    done; \
	  done; \
	fi; \
	echo "    config, cache, crypto store and the keyring session were left in place"

# ── Deployed-daemon operations ───────────────────────────────────────────────
daemon-status:
	@systemctl --user --no-pager status "$(UNIT)" || true

daemon-logs:
	@journalctl --user -u "$(UNIT)" -n 100 --no-pager

daemon-restart:
	systemctl --user restart "$(UNIT)"

daemon-stop:
	systemctl --user stop "$(UNIT)"
