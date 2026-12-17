GO      ?= go
BINDIR  := bin
PREFIX  ?= $(HOME)/.local
INSTALLDIR := $(PREFIX)/bin
BINARIES := tariboyd tariboy tariboy-tasks tariboy-module-tasks tariboy-mail tariboy-scripts tariboy-module-scripts tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-shim tariboy-store tariboy-module-telegram tbox
MANAGED_LINKS := tariboyd:tariboyd tariboy:tariboy tariboy-mail:tariboy-mail tmail:tariboy-mail tariboy-shim:tariboy-shim tariboy-store:tariboy-store tbox:tbox
PAYLOADDIR := $(if $(filter /%,$(firstword $(PREFIX))),,$(CURDIR)/)$(PREFIX)/libexec/tariboy
SA := $(BINDIR)/tariboy
LONG_SOCKET_TESTS := TestHostInstallDrainTimeoutRestartsRolledBackActiveVersion|TestStartupRefreshReadsCurrentWatchesAtDeliveryBoundary
# Desktop E2E specs receive separate owner-only state from their fixture, so
# two WebDriver workers can run safely on a normal development host. Keep this
# bounded because every worker owns a full WebKit, Tauri, daemon, and Xvfb
# stack. Callers with a constrained host can override this to 1.
DESKTOP_E2E_WORKERS ?= 2
# A standalone package build owns its UI bootstrap. Verification entry points
# override this to 0 because `check` has already installed the locked UI
# dependencies.
DESKTOP_INSTALL_UI_DEPS ?= 1
# Ordinary packages do not need the release owner's updater key. The release
# packager opts in after checking both signing variables.
DESKTOP_UPDATER_ARTIFACTS ?= false
TAURI_UPDATER_CONFIG = {"bundle":{"createUpdaterArtifacts":$(DESKTOP_UPDATER_ARTIFACTS)}}
# Tauri hides the output of its bundling scripts, including the macOS
# bundle_dmg.sh. The release packager sets this to 1 when it reproduces a failed
# bundling run, so that script's own error reaches the build log.
DESKTOP_BUNDLE_VERBOSE ?= 0
TAURI_BUNDLE_VERBOSITY = $(if $(filter 1,$(DESKTOP_BUNDLE_VERBOSE)),--verbose,)

# `go list ./...` descends into a Go package shipped by one UI dependency.
# Test only packages owned by this module; node_modules is prepared tooling, not
# Go source covered by Tariboy's quality gates. Keep enumeration in the four
# recipes that need it, so a failed `go list` is never hidden by the filter.

export CGO_ENABLED=0

# Agents share one host, so their runs default to two Go packages and two
# vitest workers at a time. CHECK_JOBS=N overrides it for anyone. Vitest uses
# at least two workers, so CHECK_JOBS=1 still runs two (ui/vite.workers.ts).
ifdef TARIBOY_AGENT
CHECK_JOBS ?= 2
endif
ifdef CHECK_JOBS
ifeq ($(filter -p=%,$(GOFLAGS)),)
export GOFLAGS := $(strip $(GOFLAGS) -p=$(CHECK_JOBS))
endif
export TARIBOY_VITEST_MAX_WORKERS ?= $(CHECK_JOBS)
endif

override NORMAL_GOALS := build build-core build-next install uninstall setup check module-names-check autonomous-check backend-check frontend-check designer-check check-output-contract-fixture full-check test smoke-contract-test smoke-image-skills-contract fmt fmt-check vet staticcheck gocyclo gocyclo-report gocognit gocognit-report sdk-check sdk-fmt-check sdk-vet sdk-staticcheck sdk-complexity sdk-test imagekit-check imagekit-fmt-check imagekit-vet imagekit-staticcheck imagekit-complexity imagekit-test tbox-check tbox-fmt-check tbox-vet tbox-staticcheck tbox-complexity tbox-test e2e workflow-e2e iteration-timeout-e2e group-request-deadline-e2e compose-e2e tariboy-tasks-e2e core-only-e2e smoke full-smoke ui ui-dev ui-fmt-check ui-complexity-report store-ui docs clean up start down attach a desktop desktop-mac desktop-android desktop-binaries server-archives desktop-version-check desktop-lock-check desktop-rust-check desktop-platform-check desktop-tools-check desktop-preflight desktop-smoke desktop-e2e-tools-check desktop-e2e-build desktop-e2e server-install
.PHONY: $(NORMAL_GOALS)

# Only turn a discovered, validated name into a target. Never evaluate raw goals.
ifneq ($(filter build-module,$(MAKECMDGOALS)),)
override module_goal := $(filter-out $(NORMAL_GOALS),$(filter $(shell python3 scripts/build-module.py),$(word 2,$(MAKECMDGOALS))))
ifneq ($(MAKECMDGOALS),build-module $(module_goal))
$(error usage: make build-module <module-name>)
endif
.PHONY: build-module $(module_goal)
$(module_goal): build-module
build-module:
	GO="$(GO)" python3 scripts/build-module.py $(module_goal) "$(BINDIR)"
else
build:
	$(GO) build -trimpath -o $(BINDIR)/tariboyd ./cmd/tariboyd
	$(GO) build -trimpath -o $(BINDIR)/tariboy ./cmd/tariboy
	$(GO) build -trimpath -o $(BINDIR)/tariboy-shim ./cmd/tariboy-shim
	$(GO) build -trimpath -o $(BINDIR)/tariboy-store ./cmd/tariboy-store
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-telegram ./cmd/tariboy-module-telegram
	$(GO) build -trimpath -o $(BINDIR)/tariboy-tasks ./cmd/tariboy-tasks
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-tasks ./cmd/tariboy-module-tasks
	$(GO) build -trimpath -o $(BINDIR)/tariboy-mail ./cmd/tariboy-mail
	$(GO) build -trimpath -o $(BINDIR)/tariboy-scripts ./cmd/tariboy-scripts
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-scripts ./cmd/tariboy-module-scripts
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-assessments ./cmd/tariboy-module-assessments
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-stores ./cmd/tariboy-module-stores
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-compose ./cmd/tariboy-module-compose
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-scheduler ./cmd/tariboy-module-scheduler
	$(GO) build -trimpath -o $(BINDIR)/tariboy-module-groups ./cmd/tariboy-module-groups
	cd tbox && $(GO) build -trimpath -o $(abspath $(BINDIR))/tbox ./cmd/tbox

build-next: BINDIR := bin/next
build-next:
	$(GO) build -C next -trimpath -ldflags "-X github.com/alekzonder/tariboy/next/internal/version.Version=$$(cat scripts/release-version.txt)" -o "$(abspath $(BINDIR))/" ./cmd/...

# The core-only build: the daemon and the executables it needs without a
# module. The module executables are built by `build`. Nothing is deleted from
# $(BINDIR), so a core-only daemon started from a full bin directory still
# finds the modules beside it.
build-core:
	$(GO) build -trimpath -o $(BINDIR)/tariboyd ./cmd/tariboyd
	$(GO) build -trimpath -o $(BINDIR)/tariboy ./cmd/tariboy
	$(GO) build -trimpath -o $(BINDIR)/tariboy-shim ./cmd/tariboy-shim
	$(GO) build -trimpath -o $(BINDIR)/tariboy-mail ./cmd/tariboy-mail

payload_owned = test ! -L "$(PAYLOADDIR)" && test ! -L "$(PAYLOADDIR)/.make-install" && test -f "$(PAYLOADDIR)/.make-install"
define check_payload_targets
for b in $(BINARIES); do \
	target="$(PAYLOADDIR)/$$b"; \
	if test -L "$$target" || { test -e "$$target" && test ! -f "$$target"; }; then \
		echo "unexpected payload entry: $$target" >&2; exit 1; \
	fi; \
done
endef

install:
	$(MAKE) build
	mkdir -p "$(INSTALLDIR)" "$(PREFIX)/libexec"
	@set -e; for link in $(MANAGED_LINKS); do \
		target="$(INSTALLDIR)/$${link%%:*}"; \
		if test -e "$$target" || test -L "$$target"; then \
			test "$$(readlink "$$target")" = "$(PAYLOADDIR)/$${link#*:}" || { echo "refusing to replace $$target" >&2; exit 1; }; \
		fi; \
	done
	@set -e; if test ! -e "$(PAYLOADDIR)" && test ! -L "$(PAYLOADDIR)"; then \
		mkdir "$(PAYLOADDIR)"; touch "$(PAYLOADDIR)/.make-install"; \
	fi
	@$(payload_owned) || { echo "unmanaged payload directory: $(PAYLOADDIR)" >&2; exit 1; }
	@$(check_payload_targets)
	@set -e; for b in $(BINARIES); do \
		install -m 0755 "$(BINDIR)/$$b" "$(PAYLOADDIR)/$$b"; \
	done
	@set -e; for link in $(MANAGED_LINKS); do \
		target="$(INSTALLDIR)/$${link%%:*}"; \
		test -L "$$target" || ln -s "$(PAYLOADDIR)/$${link#*:}" "$$target"; \
	done

server-install: build
	@set -eu; \
	root="$(HOME)/.local/lib/tariboy"; \
	mkdir -p "$$root"; \
	stage=$$(mktemp -d "$$root/.stage-make-XXXXXXXX"); \
	trap 'rm -rf -- "$$stage"' EXIT HUP INT TERM; \
	for b in $(BINARIES); do install -m 0755 "$(BINDIR)/$$b" "$$stage/$$b"; done; \
	printf '%s\n' "$(VERSION)" >"$$stage/VERSION"; \
	cp desktop/src-tauri/src/remote-install.sh "$$stage/remote-install.sh"; \
	(cd "$$stage" && sha256sum $(BINARIES) >SHA256SUMS); \
	HOME="$(HOME)" sh "$$stage/remote-install.sh" "$(VERSION)" "$${stage##*/}"; \
	for link in $(MANAGED_LINKS); do \
		name=$${link%%:*}; \
		test "$$($(HOME)/.local/bin/$$name --version)" = "$(VERSION)"; \
	done; \
	echo "server binaries installed: $(VERSION)"

setup:
	./scripts/setup.sh

uninstall:
	@set -e; $(payload_owned) || exit 0; \
	$(check_payload_targets); \
	for link in $(MANAGED_LINKS); do \
		target="$(INSTALLDIR)/$${link%%:*}"; \
		if test "$$(readlink "$$target")" = "$(PAYLOADDIR)/$${link#*:}"; then rm "$$target"; fi; \
	done; \
	for b in $(BINARIES) .make-install; do rm -f "$(PAYLOADDIR)/$$b"; done; \
	rmdir "$(PAYLOADDIR)" || true

# make test adds -tags tmux when tmux is installed, so the shim tests that
# drive a real tmux run there and stay out of a plain go test. The module host
# tests keep /tmp: their socket paths do not fit under a make check TMPDIR.
# The daemon dependency guard inspects other commands outside Go's test cache.
test:
	@test_tmp=$$(cd "$${TMPDIR:-/tmp}" && pwd -P) || exit $$?; \
	packages=$$($(GO) list ./...) || exit $$?; \
	packages=$$(printf '%s\n' "$$packages" | sed '/\/node_modules\//d; /\/internal\/cli$$/d; /\/internal\/core\/modulehost$$/d'); \
	packages=$$(printf '%s\n' "$$packages" | sed '/\/cmd\/tariboyd$$/d'); \
	tags=; if command -v tmux >/dev/null 2>&1; then tags=-tags=tmux; fi; \
	TMPDIR="$$test_tmp" $(GO) test $$tags $$packages && \
	TMPDIR="$$test_tmp" $(GO) test $$tags -count=1 ./cmd/tariboyd && \
	TMPDIR="$$test_tmp" $(GO) test ./internal/cli && \
	TMPDIR=/tmp $(GO) test ./internal/core/modulehost -skip '^($(LONG_SOCKET_TESTS))$$' && \
	TMPDIR=. $(GO) test ./internal/core/modulehost -run '^($(LONG_SOCKET_TESTS))$$'

smoke-contract-test:
	./scripts/tariboy-smoke-contract-test.sh
	./scripts/package-alpha-contract-test.sh
	./scripts/tariboy-branding-contract-test.sh
	bash ./scripts/check-output-contract-test.sh
	bash ./scripts/ui-test-memory-gate-test.sh
	bash ./scripts/docs-build-cache-test.sh
	./scripts/make-clean-contract-test.sh
	./scripts/server-install-contract-test.sh
	./scripts/publish-docs-contract-test.sh
	bash ./scripts/designer-check-contract-test.sh

smoke-image-skills-contract: build
	./scripts/image-skills-harness-smoke-contract-test.sh

fmt:
	$(GO) fmt ./...
	cd tbox && $(GO) fmt ./...
	cd libs/imagekit && $(GO) fmt ./...
	cd sdk && $(GO) fmt ./...

# Report gofmt drift without rewriting anything. `fmt` above rewrites, which
# makes it unsafe to run mid-task: it silently reformats files unrelated to the
# change in hand. This target only reads. gofmt is resolved from the toolchain
# because the bare binary is not guaranteed to be on PATH, and gofmt -l exits 0
# even when it names files, so drift is read from its OUTPUT. Its STATUS is read
# as well, and first: a nonzero status means the scan did not complete, and with
# an empty stdout that state is otherwise indistinguishable from a clean tree.
# The package list is captured and guarded first because an empty expansion would
# otherwise leave gofmt with no file arguments, reading stdin and reporting a
# clean tree it never scanned.
fmt-check:
	@dirs=$$($(GO) list -f '{{.Dir}}' ./...) || exit $$?; \
	dirs=$$(printf '%s\n' "$$dirs" | sed '/\/node_modules\//d'); \
	if [ -z "$$dirs" ]; then \
		echo "gofmt check did not run, the package list is empty and nothing was scanned:"; \
		echo "the filtered $(GO) package list produced no directories"; \
		echo "probable cause: an unresolvable Go toolchain, a GOFLAGS/GOWORK misconfiguration, broken module state, or a working directory outside the module"; \
		exit 1; \
	fi; \
	files=$$($$($(GO) env GOROOT)/bin/gofmt -l $$dirs); \
	status=$$?; \
	if [ "$$status" -ne 0 ]; then \
		echo "gofmt check did not run, gofmt exited $$status and the scan is incomplete:"; \
		echo "probable cause: an unresolvable gofmt binary, an unreadable package directory, or a directory path that word-split into arguments that do not exist"; \
		if [ -n "$$files" ]; then \
			echo "gofmt named these files before it failed:"; \
			echo "$$files"; \
		else \
			echo "gofmt named no files; see its stderr above"; \
		fi; \
		exit 1; \
	fi; \
	if [ -n "$$files" ]; then \
		echo "gofmt drift, these files are not formatted:"; \
		echo "$$files"; \
		echo "run: gofmt -w <the files above>"; \
		exit 1; \
	fi; \
	echo "gofmt clean"

vet:
	@packages=$$($(GO) list ./...) || exit $$?; \
	packages=$$(printf '%s\n' "$$packages" | sed '/\/node_modules\//d'); \
	$(GO) vet -tags=tmux $$packages

# Linter versions are pinned in tools.mod, a separate module file, so the
# linters' dependencies never raise the product's own in go.mod.
GOTOOL := $(GO) tool -modfile=tools.mod

staticcheck:
	@packages=$$($(GO) list ./...) || exit $$?; \
	packages=$$(printf '%s\n' "$$packages" | sed '/\/node_modules\//d'); \
	$(GOTOOL) staticcheck -tags=tmux $$packages

# The limit for every non-test function. Split a function that goes over it;
# never raise the limit. Tests are excluded: table tests and fakes with a large
# switch are their normal shape.
GOCYCLO_OVER := 25
GOCYCLO_IGNORE := (^|/)node_modules/|_test\.go$$

gocyclo:
	$(GOTOOL) gocyclo -over $(GOCYCLO_OVER) -ignore '$(GOCYCLO_IGNORE)' .

gocyclo-report:
	@$(GOTOOL) gocyclo -top 30 -avg -ignore '$(GOCYCLO_IGNORE)' . || true

# Cognitive complexity, which also counts nesting. The limit is the current
# maximum: never raise it, and lower it in the change that simplifies the most
# complex function. Unlike gocyclo, gocognit walks hidden directories such as
# .worktrees, so the ignore pattern skips them.
GOCOGNIT_OVER := 65
GOCOGNIT_IGNORE := (^|/)(node_modules|\.[^/]+)/|_test\.go$$

gocognit:
	$(GOTOOL) gocognit -over $(GOCOGNIT_OVER) -ignore '$(GOCOGNIT_IGNORE)' .

gocognit-report:
	@$(GOTOOL) gocognit -top 30 -avg -ignore '$(GOCOGNIT_IGNORE)' . || true

# Root package patterns skip nested Go modules. Run each tool from its module.
NESTED_DIR = $(if $(filter imagekit-%,$@),libs/imagekit,$(firstword $(subst -, ,$@)))

tbox-fmt-check imagekit-fmt-check sdk-fmt-check:
	@files=$$(cd $(NESTED_DIR) && $$($(GO) env GOROOT)/bin/gofmt -l .) || exit $$?; \
	if [ -n "$$files" ]; then \
		echo "gofmt drift in $(NESTED_DIR), these files are not formatted:"; \
		echo "$$files"; \
		exit 1; \
	fi; \
	echo "$(NESTED_DIR) gofmt clean"

tbox-vet imagekit-vet sdk-vet:
	cd $(NESTED_DIR) && $(GO) vet ./...

tbox-staticcheck imagekit-staticcheck sdk-staticcheck:
	cd $(NESTED_DIR) && $(GO) tool -modfile="$(abspath tools.mod)" staticcheck ./...

tbox-complexity imagekit-complexity sdk-complexity:
	cd $(NESTED_DIR) && $(GO) tool -modfile="$(abspath tools.mod)" gocyclo -over $(GOCYCLO_OVER) -ignore '$(GOCYCLO_IGNORE)' .
	cd $(NESTED_DIR) && $(GO) tool -modfile="$(abspath tools.mod)" gocognit -over $(GOCOGNIT_OVER) -ignore '$(GOCOGNIT_IGNORE)' .

tbox-test imagekit-test sdk-test:
	cd $(NESTED_DIR) && $(GO) test ./...

tbox-check imagekit-check sdk-check:
	@$(STEP_RUNNER); \
	run_step "$(@:-check=)-fmt-check"   '$(SUBMAKE) $(@:-check=)-fmt-check'; \
	run_step "$(@:-check=)-vet"         '$(SUBMAKE) $(@:-check=)-vet'; \
	run_step "$(@:-check=)-staticcheck" '$(SUBMAKE) $(@:-check=)-staticcheck'; \
	run_step "$(@:-check=)-complexity"  '$(SUBMAKE) $(@:-check=)-complexity'; \
	run_step "$(@:-check=)-test"        '$(SUBMAKE) $(@:-check=)-test'; \
	summarize $@

e2e: build
	./scripts/e2e.sh

# Isolated e2e for workflow scripts: checks, watch scripts, a queue secret,
# redaction, an operator move and cancel, and a daemon restart during a watch.
# Uses its own base/runtime directories and no HTTP listener.
workflow-e2e: build
	./scripts/workflow-e2e.sh

# Isolated recovery e2e for extending a running iteration timeout: repeated
# extensions, daemon adoption, persisted deadlines, and final enforcement.
# Uses its own base/runtime directories and a non-default loopback web port.
iteration-timeout-e2e: build
	./scripts/iteration-timeout-e2e.sh

# Isolated e2e for the request primitive behind the Messages skill group request (EPIC R
# R3, spec §4.2): a group request with a --deadline that gets no reply must fire
# a type=timeout event into the lead's inbox. Wall-clock (scheduler ticks once a
# second). Never touches the live daemon.
group-request-deadline-e2e: build
	./scripts/group-request-deadline-e2e.sh

# Isolated e2e for tariboy compose: validate, up --dry-run, up by phase, a
# second up, an update, an unavailable Store, the tariboy range, pack and
# unpack on a second daemon, and secret values. Two git Stores are local bare
# repositories, so it needs no network. Uses its own base/runtime directories
# and no HTTP listener.
compose-e2e: build
	./scripts/compose-e2e.sh

core-only-e2e:
	./scripts/core-only-e2e.sh

tariboy-tasks-e2e:
	./scripts/tariboy-tasks-e2e.sh

smoke:
	./scripts/tariboy-smoke.sh

full-smoke:
	TARIBOY_SMOKE_FULL=1 TARIBOY_SMOKE_REAL_HARNESS=codex TARIBOY_SMOKE_REQUIRE_REAL=1 ./scripts/tariboy-smoke.sh

# Build the SPA into desktop/dist for the Tauri bundle. NOT committed — see
# `make desktop`, which always runs this before packaging.
ui:
	@test -d ui/node_modules || { echo "ui/node_modules is missing, run: cd ui && npm ci" >&2; exit 1; }
	cd ui && npm run build:desktop

ui-dev:
	@test -d ui/node_modules || { echo "ui/node_modules is missing, run: cd ui && npm ci" >&2; exit 1; }
	@bash -lc 'set -euo pipefail; cd ui; cleanup() { trap - EXIT INT TERM; kill "$${daemon_pid:-}" "$${ui_pid:-}" 2>/dev/null || true; wait "$${daemon_pid:-}" "$${ui_pid:-}" 2>/dev/null || true; }; trap cleanup EXIT INT TERM; free_port() { node -e "const s = require(\"net\").createServer(); s.listen(0, \"127.0.0.1\", () => { console.log(s.address().port); s.close(); })"; }; export TARIBOY_UI_DEV_PORT=$$(free_port) TARIBOY_UI_DEV_API_PORT=$$(free_port); node tests/tasks-e2e-daemon.mjs & daemon_pid=$$!; npx vite --config vite.tasks-test.config.ts & ui_pid=$$!; echo "UI: http://127.0.0.1:$$TARIBOY_UI_DEV_PORT/tests/tasks-fixture.html#/servers/local/tasks"; echo "Isolated API: http://127.0.0.1:$$TARIBOY_UI_DEV_API_PORT"; while kill -0 "$$daemon_pid" 2>/dev/null && kill -0 "$$ui_pid" 2>/dev/null; do sleep 1; done'

# Read-only oxfmt drift report for ui/; `cd ui && npm run fmt` rewrites files.
ui-fmt-check:
	@test -d ui/node_modules || { echo "ui/node_modules is missing, run: cd ui && npm ci" >&2; exit 1; }
	cd ui && npm run fmt:check

# Every UI function and file over a complexity or size threshold, temporary
# overrides included; never fails on a violation, like gocyclo-report.
ui-complexity-report:
	@test -d ui/node_modules || { echo "ui/node_modules is missing, run: cd ui && npm ci" >&2; exit 1; }
	@cd ui && npm run -s complexity:report

store-ui:
	cd ui && npm ci && npm run build:store

docs:
	./scripts/publish-docs.sh

clean:
	git clean -dfx

.logs:
	mkdir -p .logs

start: build .logs
	$(SA) daemon start

up: build .logs
	$(SA) daemon start
	$(SA) daemon logs -f

down:
	$(SA) daemon stop

attach:
	$(SA) daemon logs -f

a: attach

# ---- Native desktop app (Tauri) ----

DESKTOP     := desktop
TAURI_DIR   := $(DESKTOP)/src-tauri
# The single source of truth for the version, read straight out of the Go const.
VERSION     := $(shell sed -n 's/^const Version = "\(.*\)"$$/\1/p' internal/version/version.go)
RELEASE_VERSION := $(shell cat scripts/release-version.txt 2>/dev/null)
# macOS bundle metadata uses x.y.z. Keep the full canonical string available to
# Rust as TARIBOY_VERSION while SEMVER owns the Cargo/Tauri comparison.
SEMVER      := $(firstword $(subst -, ,$(VERSION)))
DESKTOP_BINARIES := $(filter-out tariboy-store,$(BINARIES))
# tbox is a separate Go module (tbox/go.mod), so the cross-compiling recipes
# build it from inside tbox/ and every other binary from the repository root.
# The build may run in another directory, so its output path is absolute.
GO_BINARY_SOURCE = src=.; test "$$b" != tbox || src=tbox
# Resolved once so every desktop gate below agrees on what host it is running on.
HOST_OS     := $(shell uname -s)
HOST_ARCH   := $(shell uname -m)
NATIVE_PLATFORM := $(if $(filter Darwin-arm64,$(HOST_OS)-$(HOST_ARCH)),darwin,$(if $(filter Linux-x86_64,$(HOST_OS)-$(HOST_ARCH)),linux,unsupported))
PLATFORM    ?= $(NATIVE_PLATFORM)
# The one binary set the native package runs.
DESKTOP_NATIVE_GOOS   := $(if $(filter darwin,$(NATIVE_PLATFORM)),darwin,linux)
DESKTOP_NATIVE_GOARCH := $(if $(filter darwin,$(NATIVE_PLATFORM)),arm64,amd64)
DESKTOP_NATIVE_FORMAT := $(if $(filter darwin,$(NATIVE_PLATFORM)),Mach-O 64-bit.*arm64,ELF 64-bit.*x86-64)
override DESKTOP_NATIVE_BIN := desktop/src-tauri/resources/bin/$(if $(filter darwin,$(NATIVE_PLATFORM)),darwin-arm64,linux-x86_64)
# Server archives: platform:GOOS:GOARCH for every SSH server platform.
SERVER_PLATFORMS := linux-x86_64:linux:amd64 linux-aarch64:linux:arm64 darwin-arm64:darwin:arm64
SERVER_ARCHIVE_DIR := dist/server-archives/$(VERSION)

# Desktop packaging is native: Tauri's platform bundlers are host tools rather
# than cross-compilers. Validate the public selector before checking or
# installing tools, so an invalid request has no external side effects.
desktop-platform-check:
	@case "$(PLATFORM)" in \
		darwin|linux) ;; \
		*) echo "PLATFORM must be darwin or linux, found $(PLATFORM) on $(HOST_OS)-$(HOST_ARCH)" >&2; exit 1 ;; \
	esac
	@if [ "$(NATIVE_PLATFORM)" = "unsupported" ]; then \
		echo "PLATFORM supports darwin on Darwin-arm64 or linux on Linux-x86_64, found $(HOST_OS)-$(HOST_ARCH)" >&2; \
		exit 1; \
	fi
	@if [ "$(PLATFORM)" != "$(NATIVE_PLATFORM)" ]; then \
		echo "PLATFORM=$(PLATFORM) does not match native $(NATIVE_PLATFORM) on $(HOST_OS)-$(HOST_ARCH); accepted values are darwin and linux" >&2; \
		exit 1; \
	fi
	@echo "host ok: $(HOST_OS)-$(HOST_ARCH) (PLATFORM=$(PLATFORM))"

# Tooling the Rust side needs beyond the Go toolchain. cargo and npm must be
# installed by hand — they are language runtimes, not project state. tauri-cli is
# project state (a pinned cargo subcommand that lands in the user's cargo bin),
# so install it rather than making the first desktop build fail on it.
desktop-tools-check: desktop-platform-check
	@command -v cargo >/dev/null || { \
		echo "cargo not found — install the Rust toolchain first:" >&2; \
		echo "  curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh" >&2; \
		exit 1; \
	}
	@command -v npm >/dev/null || { \
		echo "npm not found — install Node.js first (the SPA build needs it)" >&2; \
		exit 1; \
	}
	@if ! cargo tauri --version >/dev/null 2>&1; then \
		echo "tauri-cli missing; installing the pinned version (this takes a few minutes)"; \
		cargo install tauri-cli --version "^2" --locked || exit 1; \
	fi
	@echo "tools ok: $$(cargo --version), $$(cargo tauri --version), npm $$(npm --version)"

desktop-preflight: desktop-tools-check

# The app's "is the running daemon the one I bundle?" banner is only meaningful
# while these three agree, so a drift is a build failure, not a warning.
desktop-version-check:
	@test -n "$(VERSION)" || { echo "cannot read Version from internal/version/version.go" >&2; exit 1; }
	@test -n "$(RELEASE_VERSION)" || { echo "cannot read declared release version from scripts/release-version.txt" >&2; exit 1; }
	@test "$(VERSION)" = "$(RELEASE_VERSION)" || { echo "release version must be $(RELEASE_VERSION), found $(VERSION)" >&2; exit 1; }
	@cargo_v=$$(sed -n 's/^version = "\(.*\)"$$/\1/p' $(TAURI_DIR)/Cargo.toml | head -1); \
	conf_v=$$(sed -n 's/.*"version": "\(.*\)".*/\1/p' $(TAURI_DIR)/tauri.conf.json | head -1); \
	if [ "$$cargo_v" != "$(SEMVER)" ] || [ "$$conf_v" != "$(SEMVER)" ]; then \
		echo "version drift: internal/version=$(VERSION) (semver $(SEMVER)) Cargo.toml=$$cargo_v tauri.conf.json=$$conf_v" >&2; \
		exit 1; \
		fi
	@lock_v=$$(python3 -c 'import tomllib; packages=tomllib.load(open("$(TAURI_DIR)/Cargo.lock", "rb")).get("package", []); print(next((p["version"] for p in packages if p.get("name") == "tariboy-desktop"), ""))'); \
	if [ "$$lock_v" != "$(SEMVER)" ]; then \
		echo "version drift: $(TAURI_DIR)/Cargo.lock package tariboy-desktop expected $(SEMVER), found $$lock_v" >&2; \
		exit 1; \
	fi
	@python3 -c 'import json; c=json.load(open("$(TAURI_DIR)/tauri.conf.json")); assert c["productName"] == "Tariboy"; assert c["app"]["windows"][0]["title"] == "Tariboy"'
	@rg -q 'Open Tariboy' $(TAURI_DIR)/src/menu.rs
	@rg -q 'Quit Tariboy' $(TAURI_DIR)/src/menu.rs
	@rg -q 'Tariboy cannot start' $(TAURI_DIR)/src/main.rs
	@echo "version ok: $(VERSION)"

# Compile the desktop crate, without tests or clippy, so make check fails on
# Rust that does not build. Every worktree shares one target directory, which
# cargo locks itself. A worktree without desktop/dist gets an empty stub for
# tauri::generate_context!, which only embeds the frontend.
desktop-rust-check:
	@command -v cargo >/dev/null || { \
		echo "cargo not found — install the Rust toolchain first:" >&2; \
		echo "  curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh" >&2; \
		exit 1; \
	}
	@stub=$$(mktemp -d "$${TMPDIR:-/tmp}/tbc-dist.XXXXXX") || exit 1; \
	trap 'rm -rf -- "$$stub"' EXIT; \
	if [ ! -d $(DESKTOP)/dist ]; then export TAURI_CONFIG="{\"build\":{\"frontendDist\":\"$$stub\"}}"; fi; \
	cd $(TAURI_DIR) && \
	CARGO_TARGET_DIR="$${TARIBOY_CARGO_CHECK_DIR:-$$HOME/.cache/tariboy/desktop-check-target}" \
	cargo check --locked --all-targets $(if $(CHECK_JOBS),--jobs $(CHECK_JOBS),)

# Validate the committed Cargo.lock before any Rust build. Offline first, so a
# warm checkout never reaches the network. A cold ~/.cargo has none of the
# pinned crates on disk and cargo cannot emit metadata for packages it does not
# have, so the offline probe fails for a reason that has nothing to do with the
# lock — fetch exactly what the lock pins, then re-validate offline. Note that
# Cargo.lock carries every target platform's dependencies (chrono pulls
# iana-time-zone, which lists the android/haiku/wasm/windows backends next to
# the macOS one), so a cold cache trips on a crate this host never compiles.
# `cargo fetch --locked` still refuses to rewrite the lock, so a genuinely stale
# lock fails the build here instead of being silently repaired.
desktop-lock-check:
	@cd $(TAURI_DIR) && \
	if cargo metadata --format-version 1 --locked --offline >/dev/null 2>&1; then \
		echo "cargo lock ok (registry cache warm)"; \
	else \
		echo "cargo registry cache is cold; fetching the crates Cargo.lock pins"; \
		cargo fetch --locked || { \
			echo "cargo fetch failed — needs network on the first build, or Cargo.lock is stale" >&2; \
			exit 1; \
		}; \
		cargo metadata --format-version 1 --locked --offline >/dev/null || exit 1; \
		echo "cargo lock ok (crates fetched)"; \
	fi

# Build the binary set this host's package runs, without packaging: the
# darwin-arm64 set in the DMG, the linux-x86_64 set in deb and AppImage. SSH
# servers download their set from the release (see server-archives), so the
# package carries no other platform's binaries. Stale sets from older builds
# are removed so Tauri cannot package them.
desktop-binaries: desktop-version-check
	@if [ "$(NATIVE_PLATFORM)" = "unsupported" ]; then \
		echo "desktop-binaries builds the native set on Darwin-arm64 or Linux-x86_64, found $(HOST_OS)-$(HOST_ARCH)" >&2; \
		exit 1; \
	fi
	rm -rf desktop/src-tauri/resources/bin/darwin-arm64 desktop/src-tauri/resources/bin/linux-x86_64 desktop/src-tauri/resources/bin/linux-aarch64
	mkdir -p $(DESKTOP_NATIVE_BIN)
	@for b in $(DESKTOP_BINARIES); do \
		echo "build $(DESKTOP_NATIVE_GOOS)/$(DESKTOP_NATIVE_GOARCH) $$b"; \
		$(GO_BINARY_SOURCE); \
		(cd "$$src" && CGO_ENABLED=0 GOOS=$(DESKTOP_NATIVE_GOOS) GOARCH=$(DESKTOP_NATIVE_GOARCH) $(GO) build -trimpath -o $(abspath $(DESKTOP_NATIVE_BIN))/$$b ./cmd/$$b) || exit 1; \
	done
	printf '%s\n' "$(VERSION)" > $(DESKTOP_NATIVE_BIN)/VERSION
	@for b in $(DESKTOP_BINARIES); do \
		path=$(DESKTOP_NATIVE_BIN)/$$b; \
		bundled=$$($$path --version); \
		if [ "$$bundled" != "$(VERSION)" ]; then \
			echo "bundled $$path reports $$bundled, expected $(VERSION)" >&2; exit 1; \
		fi; \
		file "$$path" | grep '$(DESKTOP_NATIVE_FORMAT)' >/dev/null || { \
			echo "$$path has the wrong architecture" >&2; exit 1; \
		}; \
		if strings "$$path" | grep -F "0.9.0-dev" >/dev/null; then \
			echo "$$path still embeds 0.9.0-dev" >&2; exit 1; \
		fi; \
	done

# Build the archives a release publishes for SSH servers, one per server
# platform, by cross-compiling. The Desktop installer and `tariboy update`
# download them on the server. Each archive holds the binaries, VERSION,
# SHA256SUMS and remote-install.sh at its root.
server-archives: desktop-version-check
	rm -rf $(SERVER_ARCHIVE_DIR)
	mkdir -p $(SERVER_ARCHIVE_DIR)
	@work=$$(mktemp -d "$${TMPDIR:-/tmp}/tariboy-server-archives.XXXXXX") || exit 1; \
	trap 'rm -rf -- "$$work"' EXIT; \
	work=$$(cd "$$work" && pwd -P) || exit 1; \
	for entry in $(SERVER_PLATFORMS); do \
		platform=$${entry%%:*}; target=$${entry#*:}; goos=$${target%%:*}; goarch=$${target#*:}; \
		case "$$platform" in \
			darwin-arm64) expected_format='Mach-O 64-bit.*arm64' ;; \
			linux-x86_64) expected_format='ELF 64-bit.*x86-64' ;; \
			linux-aarch64) expected_format='ELF 64-bit.*ARM aarch64' ;; \
		esac; \
		dir=$$work/$$platform; \
		mkdir "$$dir" || exit 1; \
		for b in $(DESKTOP_BINARIES); do \
			echo "build $$goos/$$goarch $$b"; \
			$(GO_BINARY_SOURCE); \
			(cd "$$src" && CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch $(GO) build -trimpath -o "$$dir/$$b" ./cmd/$$b) || exit 1; \
			file "$$dir/$$b" | grep "$$expected_format" >/dev/null || { \
				echo "$$platform/$$b has the wrong architecture" >&2; exit 1; \
			}; \
			strings "$$dir/$$b" | grep -F "$(VERSION)" >/dev/null || { \
				echo "$$platform/$$b does not embed $(VERSION)" >&2; exit 1; \
			}; \
		done; \
		printf '%s\n' "$(VERSION)" > "$$dir/VERSION" || exit 1; \
		cp $(TAURI_DIR)/src/remote-install.sh "$$dir/remote-install.sh" || exit 1; \
		chmod 0755 "$$dir/remote-install.sh" || exit 1; \
		(cd "$$dir" && shasum -a 256 $(DESKTOP_BINARIES) > SHA256SUMS) || exit 1; \
		archive=$(SERVER_ARCHIVE_DIR)/tariboy_$(VERSION)_$$platform.tar.gz; \
		COPYFILE_DISABLE=1 tar -czf "$$archive" -C "$$dir" $(DESKTOP_BINARIES) VERSION SHA256SUMS remote-install.sh || exit 1; \
		chmod 0644 "$$archive" || exit 1; \
		echo "archive $$archive"; \
	done

# Build a native production Desktop package. Both platforms always rebuild the
# SPA and bundled binaries so a package cannot ship stale UI or daemon payloads.
# Darwin uses Tauri's headless-safe DMG path; Linux produces both supported
# package formats without depending on the separate WebDriver E2E toolchain.
desktop: desktop-preflight desktop-binaries desktop-lock-check
	@if [ ! -d ui/node_modules ]; then \
		if [ "$(DESKTOP_INSTALL_UI_DEPS)" = "1" ]; then \
			echo "ui/node_modules is missing; installing locked UI dependencies"; \
			cd ui && npm ci; \
		else \
			echo "ui/node_modules is missing, run: cd ui && npm ci" >&2; \
			exit 1; \
		fi; \
	fi
	$(MAKE) ui
ifeq ($(PLATFORM),darwin)
	cd $(TAURI_DIR) && CI=true TARIBOY_VERSION="$(VERSION)" cargo tauri build --bundles app,dmg --config '$(TAURI_UPDATER_CONFIG)' $(TAURI_BUNDLE_VERBOSITY)
	@echo "app: $(TAURI_DIR)/target/release/bundle/macos/Tariboy.app"
	@echo "dmg: $(TAURI_DIR)/target/release/bundle/dmg/"
else ifeq ($(PLATFORM),linux)
	cd $(TAURI_DIR) && TARIBOY_VERSION="$(VERSION)" cargo tauri build --bundles deb,appimage --config '$(TAURI_UPDATER_CONFIG)' $(TAURI_BUNDLE_VERBOSITY)
	@echo "deb: $(TAURI_DIR)/target/release/bundle/deb/"
	@echo "AppImage: $(TAURI_DIR)/target/release/bundle/appimage/"
else
	@echo "PLATFORM=$(PLATFORM) is invalid; accepted values are darwin and linux on $(HOST_OS)-$(HOST_ARCH)" >&2
	@exit 1
endif

# Build the Android APK (arm64-v8a): the SPA in Android mode inside a Tauri
# WebView, with no daemon, SSH or Go binaries. Needs a JDK 17+, ANDROID_HOME
# with a platform and build-tools, and NDK_HOME. A keystore.properties in
# $(TAURI_DIR)/gen/android signs the release APK; without one it stays unsigned.
desktop-android: desktop-tools-check desktop-version-check desktop-lock-check
	@test -n "$$ANDROID_HOME" || { echo "ANDROID_HOME must point at the Android SDK" >&2; exit 1; }
	@test -n "$$NDK_HOME" || { echo "NDK_HOME must point at the Android NDK" >&2; exit 1; }
	@command -v java >/dev/null || { echo "java not found — install a JDK 17 or newer" >&2; exit 1; }
	@if [ ! -d ui/node_modules ]; then cd ui && npm ci; fi
	rustup target add aarch64-linux-android
	cd $(TAURI_DIR) && TARIBOY_VERSION="$(VERSION)" cargo tauri android build --apk --target aarch64 --ci
	@echo "apk: $$(ls $(TAURI_DIR)/gen/android/app/build/outputs/apk/universal/release/*.apk)"

# Host binaries only the Desktop E2E run needs. ui/tests/desktop/fixture.ts
# resolves them in worker scope — after the Go binaries, the SPA and the Tauri
# debug build are already built — so a missing driver used to cost a full build
# and then repeat the same line once per spec. Checking here, as the first
# prerequisite of desktop-e2e-build, turns that into one line before the first
# expensive step. This deliberately does not live in desktop-tools-check: macOS
# packaging goes make desktop -> desktop-preflight -> desktop-tools-check and
# has no use for a WebDriver, so requiring one there would break it.
# The lookup rule mirrors fixture.ts executable() exactly: when the override
# variable is set it is the only candidate, otherwise the bare name is searched
# in PATH. Xvfb is only required when DISPLAY is empty, matching startDisplay() —
# on a host with a live X server the fixture never looks for it.
desktop-e2e-tools-check:
	@check() { \
		name=$$1; var=$$2; override=$$3; hint=$$4; \
		if [ -n "$$override" ]; then \
			if [ -x "$$override" ]; then echo "  $$name: $$override (from $$var)"; return 0; fi; \
			echo "$$name is required for make desktop-e2e: $$var=$$override is not an executable file" >&2; \
		else \
			found=$$(command -v "$$name" 2>/dev/null); \
			if [ -n "$$found" ] && [ -x "$$found" ]; then echo "  $$name: $$found"; return 0; fi; \
			echo "$$name is required for make desktop-e2e and was not found in PATH" >&2; \
		fi; \
		echo "  install it with: $$hint" >&2; \
		echo "  or point $$var at an existing executable" >&2; \
		return 1; \
	}; \
	check tauri-driver TAURI_DRIVER_BIN "$$TAURI_DRIVER_BIN" "cargo install tauri-driver" || exit 1; \
	check WebKitWebDriver WEBKIT_WEBDRIVER_BIN "$$WEBKIT_WEBDRIVER_BIN" "sudo apt-get install -y webkit2gtk-driver" || exit 1; \
	if [ -n "$$DISPLAY" ]; then \
		echo "  Xvfb: not needed, DISPLAY=$$DISPLAY is already set"; \
	else \
		check Xvfb TARIBOY_XVFB_BIN "$$TARIBOY_XVFB_BIN" "sudo apt-get install -y xvfb" || exit 1; \
	fi; \
	echo "desktop e2e tools ok"

# Build and exercise the real Linux Tauri executable through tauri-driver.
# Packaging is deliberately skipped: WebDriver needs the executable, not a
# .deb or AppImage artifact.
desktop-e2e-build: desktop-e2e-tools-check desktop-tools-check desktop-binaries desktop-lock-check
	$(MAKE) ui
	cd $(TAURI_DIR) && TARIBOY_VERSION="$(VERSION)" cargo tauri build --debug --no-bundle

desktop-e2e: desktop-e2e-build
	cd ui && npm run test:desktop-e2e -- --workers=$(DESKTOP_E2E_WORKERS) $(DESKTOP_E2E_ARGS)

# Produce the checked macOS release directory. Packaging is a
# macOS Apple Silicon operation; portable version/syntax gates remain available
# through desktop-version-check and bash -n on every development host.
desktop-mac:
	./scripts/package-alpha.sh

# Isolated integration check for the packaged app. Never touches the live daemon:
# the script mktemp's both TARIBOY_BASE_DIR and TARIBOY_RUNTIME_DIR, and
# the app picks a free port because 9990 is normally already taken.
desktop-smoke:
	./scripts/desktop-smoke.sh

# ---- one-command entry points: split fast checks and `full-check` (heavy) ----
#
# The checks in this project are many and live in three places: Make targets, npm
# scripts under ui/ and docs/, and standalone scripts under scripts/.
# `backend-check` and `frontend-check` split the fast list; `check` composes both.
# They do not replace the existing targets: every brick above stays callable.
#
# The fast checks prepare locked dependencies before checking. They do not
# rewrite tracked files (`fmt` is deliberately NOT part of them — fmt-check
# is) or write into $(BINDIR).
# `full-check` is the heavy one: it builds, runs the e2e scripts, full-smoke, the
# browser suites and the desktop gates.
#
# Sub-makes are spelled $(SUBMAKE), not $(MAKE), on purpose. GNU make executes a
# recipe line that literally contains "$(MAKE)" even under -n, and both recipes
# below are ONE shell line — so spelling it $(MAKE) would make `make -n
# full-check` really run the e2e scripts instead of printing them. Going through
# a variable keeps -n a dry run. The cost is that a sub-make cannot join a `make
# -j` jobserver; these entry points are sequential by design, so nothing is lost.
SUBMAKE := $(MAKE) --no-print-directory

# A top-level check run holds one of TARIBOY_CHECK_SLOTS (default 1) host-wide
# check slots, so agents on one host do not run their checks at the same time.
# The lock path is absolute, so every worktree shares it; flock frees a slot
# when its holder dies. Nested runs see TARIBOY_CHECK_LOCK_HELD and skip it.
# Step commands get fd 9 closed, so a leaked child never keeps the slot.
define CHECK_SLOT
__lock="$${TARIBOY_CHECK_LOCK:-/tmp/tariboy-check.lock}"; \
if ! command -v flock >/dev/null 2>&1; then \
	echo "check slot: flock not found, running without a host lock"; \
else \
	__i=0; __got=; \
	while [ "$$__i" -lt "$${TARIBOY_CHECK_SLOTS:-1}" ]; do \
		__f="$$__lock"; [ "$$__i" -eq 0 ] || __f="$$__lock.$$__i"; \
		exec 9>>"$$__f" || exit 1; \
		if flock -n 9; then __got=1; break; fi; \
		exec 9>&-; __i=$$((__i + 1)); \
	done; \
	if [ -z "$$__got" ]; then \
		exec 9>>"$$__lock" || exit 1; \
		__wait="$${TARIBOY_CHECK_LOCK_TIMEOUT:-3600}"; \
		echo "waiting for a check slot ($$__lock)"; \
		flock -w "$$__wait" 9 || { echo "no check slot after $${__wait}s ($$__lock); the check did not run" >&2; exit 1; }; \
	fi; \
fi
endef

# The single mechanism behind these targets. run_step NAME CMD runs CMD in a
# subshell, times it, and records ok/FAIL — it never aborts the run, because one
# pass has to surface gofmt drift AND a ui type error at once, not one per pass.
# summarize prints the table and owns the exit status. There is no fail-fast flag
# by design. The subshell is what makes `cd ui && ...` steps safe to chain, and
# eval (rather than sh -c) keeps need_node_modules visible to full-check's
# later browser steps. A top-level run gives its steps a TMPDIR inside its run
# directory, which the EXIT trap removes; the pid file lets the next run remove
# the directory of a killed run.
define STEP_RUNNER
set +e; \
rows=""; failed=0; __step=0; __top=; \
if [ -z "$${TARIBOY_CHECK_LOCK_HELD:-}" ]; then \
	__top=1; \
	$(CHECK_SLOT); \
	export TARIBOY_CHECK_LOCK_HELD=1; \
fi; \
__tmp_base="$${TMPDIR:-/tmp}"; \
__output_dir=$$(mktemp -d "$$__tmp_base/tbc.XXXXXX") || exit 1; \
trap 'chmod -R u+w -- "$$__output_dir" 2>/dev/null; rm -rf -- "$$__output_dir"' EXIT; \
trap 'exit 129' HUP; trap 'exit 130' INT; trap 'exit 143' TERM; \
if [ -n "$$__top" ]; then \
	echo "$$$$" >"$$__output_dir/pid"; \
	for __dead in "$$__tmp_base"/tbc.*; do \
		[ -f "$$__dead/pid" ] || continue; \
		ps -p "$$(cat "$$__dead/pid")" >/dev/null 2>&1 && continue; \
		chmod -R u+w -- "$$__dead" 2>/dev/null; rm -rf -- "$$__dead"; \
	done; \
	mkdir "$$__output_dir/t" || exit 1; \
	export TMPDIR="$$__output_dir/t"; \
fi; \
need_node_modules() { \
	if [ ! -d "$$1/node_modules" ]; then \
		echo "$$1/node_modules is missing, run: cd $$1 && npm ci" >&2; \
		return 1; \
	fi; \
}; \
run_step() { \
	__step=$$((__step + 1)); \
	__output="$$__output_dir/$$__step.log"; \
	printf '==> %-28s ' "$$1"; \
	__start=$$(date +%s); \
	( eval "$$2" ) 9>&- >"$$__output" 2>&1; \
	__code=$$?; \
	__secs=$$(( $$(date +%s) - $$__start )); \
	if [ "$$__code" -eq 0 ]; then \
		__st=ok; printf 'ok   %5ss\n' "$$__secs"; \
	else \
		__st=FAIL; failed=1; \
		printf 'FAIL %5ss\n' "$$__secs"; \
		printf '\n--- %s diagnostics ---\ncommand: %s\n' "$$1" "$$2"; \
		cat "$$__output"; \
	fi; \
	rm -f -- "$$__output"; \
	rows="$$rows$$(printf '%-28s %-4s %5ss' "$$1" "$$__st" "$$__secs")\n"; \
}; \
run_group() { \
	printf '\n==> %s\n' "$$1"; \
	__start=$$(date +%s); \
	( eval "$$2" ) 9>&-; \
	__code=$$?; \
	__secs=$$(( $$(date +%s) - $$__start )); \
	if [ "$$__code" -eq 0 ]; then __st=ok; else __st=FAIL; failed=1; fi; \
	printf '==> %s result: %s (%ss)\n' "$$1" "$$__st" "$$__secs"; \
	rows="$$rows$$(printf '%-28s %-4s %5ss' "$$1" "$$__st" "$$__secs")\n"; \
}; \
summarize() { \
	printf '\n==> %s summary\n' "$$1"; \
	printf '%b' "$$rows"; \
	if [ "$$failed" -ne 0 ]; then \
		printf '%s FAILED\n' "$$1"; \
		exit 1; \
	fi; \
	printf '%s ok\n' "$$1"; \
}
endef

autonomous-check:
	python3 scripts/test-core-boundaries.py
	python3 scripts/core-boundaries.py
	@set -e; export GOWORK=off; \
	for module in core libs/* next examples/modules/echo; do \
		[ -d "$$module" ] || continue; \
		(cd "$$module"; \
			drift=$$("$$($(GO) env GOROOT)/bin/gofmt" -l .); \
			if [ -n "$$drift" ]; then echo "$$module: gofmt needed: $$drift"; exit 1; fi; \
			$(GO) vet ./...; \
			$(GO) test ./...); \
	done
	bash scripts/core-consumer-test.sh
	bash scripts/echo-test.sh
	python3 scripts/daemon-test.py
	bash scripts/autonomous-e2e.sh

module-names-check:
	python3 scripts/module_names_test.py
	python3 scripts/module_names.py --final

backend-check:
	$(GO) mod download
	$(GO) mod download -modfile=tools.mod
	cd tbox && $(GO) mod download
	cd libs/imagekit && $(GO) mod download
	cd sdk && $(GO) mod download
	@$(STEP_RUNNER); \
	run_step "fmt-check"    '$(SUBMAKE) fmt-check'; \
	run_step "vet"          '$(SUBMAKE) vet'; \
	run_step "staticcheck"  '$(SUBMAKE) staticcheck'; \
	run_step "gocyclo"      '$(SUBMAKE) gocyclo'; \
	run_step "gocognit"     '$(SUBMAKE) gocognit'; \
	run_step "test"         '$(SUBMAKE) test'; \
	run_step "module-names-check" '$(SUBMAKE) module-names-check'; \
	run_step "autonomous-check" '$(SUBMAKE) autonomous-check'; \
	run_step "sdk-check"    '$(SUBMAKE) sdk-check'; \
	run_step "sdk-consumer" 'bash scripts/sdk-consumer-test.sh'; \
	run_step "imagekit-check" '$(SUBMAKE) imagekit-check'; \
	run_step "tbox-check"   '$(SUBMAKE) tbox-check'; \
	run_step "desktop-rust-check" '$(SUBMAKE) desktop-rust-check'; \
	run_step "core-only-e2e" '$(SUBMAKE) core-only-e2e'; \
	run_step "tariboy-tasks-e2e" '$(SUBMAKE) tariboy-tasks-e2e'; \
	run_step "smoke-contract" '$(SUBMAKE) smoke-contract-test'; \
	summarize backend-check

frontend-check:
	./scripts/npm-ci-locked.sh ui
	./scripts/npm-ci-locked.sh ui/tools/api-types
	./scripts/npm-ci-locked.sh docs
	@$(STEP_RUNNER); \
	run_step "ui-fmt-check" 'cd ui && npm run fmt:check'; \
	run_step "ui-api-types" 'cd ui && npm run api-types:check'; \
	run_step "ui-typecheck" 'cd ui && npx tsc -b --checkers 1'; \
	run_step "ui-lint"      'cd ui && npm run lint'; \
	run_step "ui-dead-code" 'cd ui && npm run knip'; \
	./scripts/ui-test-memory-gate.sh 9>&-; \
	run_step "ui-test"      'cd ui && npm test'; \
	run_step "ui-storybook" 'cd ui && npm run build-storybook -- --output-dir "$$TMPDIR/storybook-static" --quiet'; \
	run_step "ui-branding"  'cd ui && npm run branding:check'; \
	run_step "ui-bundle-budget" 'cd ui && npm run bundle:budget'; \
	run_step "docs"         './scripts/docs-build-cached.sh && ./scripts/docs-build-contract-test.sh'; \
	summarize frontend-check

# The designer's hand-off check (docs/docs/architecture/web-ui.mdx): the type
# check, oxlint on the UI files changed against origin/main (uncommitted ones
# included), the oxfmt format check, the five policy tests that read designer
# files (view lint, Storybook safety, story network, arbitrary px, text
# input), Knip, and the Storybook build. It does not run ui-api-types,
# ui-lint, the rest of ui-test, ui-branding, ui-bundle-budget or docs: the
# developer's pull request runs those. It takes the host check slot and runs
# every step like frontend-check does. A successful
# step prints nothing, so the oxlint file list is printed before its step.
designer-check:
	./scripts/npm-ci-locked.sh ui
	@$(STEP_RUNNER); \
	run_step "ui-typecheck" 'cd ui && npx tsc -b --checkers 1'; \
	if __base=$$(git merge-base origin/main HEAD); then \
		__changed=$$(git diff --name-only --diff-filter=d "$$__base" -- 'ui/*.ts' 'ui/*.tsx' | sed 's#^ui/##'); \
		echo "oxlint files: $$(printf '%s' "$$__changed" | tr '\n' ' ')"; \
		run_step "ui-oxlint" 'if [ -z "$$__changed" ]; then echo "no changed UI files"; else cd ui && npx oxlint --deny-warnings $$__changed; fi'; \
	else \
		echo "designer-check: no merge base with origin/main, run: git fetch origin" >&2; \
		failed=1; rows="$$rows$$(printf '%-28s %-4s %5ss' ui-oxlint FAIL 0)\n"; \
	fi; \
	run_step "ui-fmt-check" 'cd ui && npm run fmt:check'; \
	run_step "ui-designer-tests" 'cd ui && TARIBOY_VITEST_MAX_WORKERS=2 npx vitest run src/test/viewLintPolicy.test.ts src/test/storybookSafety.test.ts src/test/storyNetwork.test.tsx src/test/arbitraryPxPolicy.test.ts src/test/textInputPolicy.test.ts'; \
	run_step "ui-dead-code" 'cd ui && npm run knip'; \
	run_step "ui-storybook" 'cd ui && npm run build-storybook -- --output-dir "$$TMPDIR/storybook-static" --quiet'; \
	summarize designer-check

check:
	@$(STEP_RUNNER); \
	run_group "backend-check"  '$(SUBMAKE) backend-check'; \
	run_group "frontend-check" '$(SUBMAKE) frontend-check'; \
	summarize check

check-output-contract-fixture:
	@$(STEP_RUNNER); \
	run_step "success-step" 'echo SUCCESS_DETAIL'; \
	run_step "failure-step" 'echo FAILURE_DETAIL; echo "TMPDIR=$$TMPDIR"; exit 7'; \
	run_step "after-step" 'echo AFTER_DETAIL'; \
	summarize check-output-contract-fixture

# The desktop tail of `full-check` is one step per host, not two, and that is
# deliberate. desktop-e2e depends on desktop-e2e-build, which depends on
# desktop-binaries (-> desktop-version-check) and on desktop-lock-check, so
# running the two gates as their own step and then calling desktop-e2e would run
# both gates twice. One make invocation with several goals builds each target at
# most once, which is exactly the guarantee we want here.
ifeq ($(HOST_OS)-$(HOST_ARCH),Linux-x86_64)
DESKTOP_STEP_NAME := desktop-e2e
DESKTOP_STEP_CMD  := $(SUBMAKE) desktop-version-check desktop-lock-check desktop-e2e
else ifeq ($(HOST_OS)-$(HOST_ARCH),Darwin-arm64)
DESKTOP_STEP_NAME := desktop
DESKTOP_STEP_CMD  := $(SUBMAKE) DESKTOP_INSTALL_UI_DEPS=0 desktop-version-check desktop-lock-check desktop desktop-smoke
else
DESKTOP_STEP_NAME := desktop-checks
DESKTOP_STEP_CMD  := $(SUBMAKE) desktop-version-check desktop-lock-check && echo "packaging step skipped, no desktop target for host $(HOST_OS)-$(HOST_ARCH)"
endif

# `build` is run once from here, explicitly, and every e2e script is then called
# DIRECTLY rather than through its make target: the targets are declared
# `e2e: build`, so repeated `$(SUBMAKE) *-e2e` calls would relink the five
# binaries each time. (The full-smoke step still rebuilds on its own — the script runs
# `make build` internally so it also works when launched by hand.)
#
# STEP ORDER IS DELIBERATE: the desktop step must stay LAST. On Linux x86_64 and
# macOS arm64 the step reaches `ui` — desktop (macOS arm64) and
# desktop-e2e-build (Linux x86_64) both call `$(MAKE) ui`. A standalone
# `make desktop` bootstraps missing UI dependencies, but the macOS full-check
# command disables that bootstrap because `check` has already installed locked
# UI dependencies. Do not reorder these lines for speed: the desktop step
# remains last to keep generated desktop artifacts out of the earlier checks.
full-check:
	@$(STEP_RUNNER); \
	run_step "check"                     '$(SUBMAKE) check'; \
	run_step "build"                     '$(SUBMAKE) build'; \
	run_step "e2e"                       './scripts/e2e.sh'; \
	run_step "workflow-e2e"              './scripts/workflow-e2e.sh'; \
	run_step "iteration-timeout-e2e"     './scripts/iteration-timeout-e2e.sh'; \
	run_step "group-request-deadline-e2e" './scripts/group-request-deadline-e2e.sh'; \
	run_step "compose-e2e"               './scripts/compose-e2e.sh'; \
	run_step "full-smoke"                '$(SUBMAKE) full-smoke'; \
	run_step "ui-tasks-browser"          'need_node_modules ui && cd ui && npm run test:tasks-browser'; \
	run_step "ui-images-browser"         'need_node_modules ui && cd ui && npm run test:images-browser'; \
	run_step "$(DESKTOP_STEP_NAME)"      '$(DESKTOP_STEP_CMD)'; \
	summarize full-check
endif
