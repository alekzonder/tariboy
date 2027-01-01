GO      ?= go
BINDIR  := bin
ifeq ($(origin PREFIX),undefined)
managed_install := $(wildcard $(HOME)/.local/lib/tariboy/next-install.json)
endif
PREFIX  ?= $(HOME)/.local/tariboy-next
INSTALLDIR := $(PREFIX)/bin
BINARIES := tariboyd tariboy tariboy-shim tariboy-mail
PAYLOADDIR := $(if $(filter /%,$(firstword $(PREFIX))),,$(CURDIR)/)$(PREFIX)/libexec/tariboy
override PROVIDERS = $(shell python3 scripts/build-module.py)
GO_SOURCES = find . -name node_modules -prune -o -type f -name '*.go'
MODULES = . core $(dir $(wildcard libs/*/go.mod)) $(foreach name,$(PROVIDERS),$(if $(wildcard modules/$(name)/go.mod),modules/$(name)))
override NORMAL_GOALS := build build-core install uninstall check autonomous-check backend-tests backend-check sdk-check frontend-check visual-check chromium full-check smoke test generate-clients npm-deps clients-check ui-check ui-mockup ui-storybook ui-test ui-visual-check ui-build ui-dev ui-playground ui-e2e
.PHONY: $(NORMAL_GOALS)
# Only turn a discovered, validated name into a target. Never evaluate raw goals.
ifneq ($(filter build-module,$(MAKECMDGOALS)),)
override module_goal := $(filter-out $(NORMAL_GOALS),$(filter $(PROVIDERS),$(word 2,$(MAKECMDGOALS))))
ifneq ($(MAKECMDGOALS),build-module $(module_goal))
$(error usage: make build-module <module-name>)
endif
.PHONY: build-module $(module_goal)
$(module_goal): build-module
build-module:
	GO="$(GO)" python3 scripts/build-module.py $(module_goal) "$(BINDIR)"
else
build: build-core

ifeq ($(GITHUB_ACTIONS):$(GITHUB_REF),true:refs/tags/next-v$(shell cat scripts/release-version.txt))
BUILD_CHANNEL ?= release
endif
BUILD_CHANNEL ?= dev
# Release PRs verify the numeric version of the same binaries tested by smoke.
ifneq ($(filter true:release/next-%,$(GITHUB_ACTIONS):$(value GITHUB_HEAD_REF)),)
backend-check: BUILD_CHANNEL := release
endif
version_pkg := github.com/alekzonder/tariboy/next/internal/version
build-core:
	@case "$(BUILD_CHANNEL)" in source|release|dev) ;; *) exit 1 ;; esac
	@set -e; revision=$$(git rev-parse --verify HEAD 2>/dev/null || true); \
	stamp=""; dirty=false; \
	if [ -n "$$revision" ]; then \
		stamp=$$(git show -s --format=%cI "$$revision"); \
		changes=$$(git status --porcelain --untracked-files=normal -- .); \
		if [ -n "$$changes" ]; then dirty=true; fi; \
	fi; \
	if [ "$(BUILD_CHANNEL)" != dev ] && { [ -z "$$revision" ] || [ "$$dirty" = true ]; }; then echo "Clean Git checkout required" >&2; exit 1; fi; \
	if [ "$(BUILD_CHANNEL)" = release ] && [ -n "$$GITHUB_SHA" ]; then test "$$revision" = "$$GITHUB_SHA"; fi; \
	$(GO) build -trimpath -buildvcs=false -ldflags "-X $(version_pkg).channel=$(BUILD_CHANNEL) -X $(version_pkg).revision=$$revision -X $(version_pkg).commitTime=$$stamp -X $(version_pkg).dirty=$$dirty" \
		-o "$(BINDIR)/" $(addprefix ./cmd/,$(BINARIES))

payload_owned = test ! -L "$(PAYLOADDIR)" && test ! -L "$(PAYLOADDIR)/.make-install" && test -f "$(PAYLOADDIR)/.make-install"
define check_payload_targets
for b in $(BINARIES); do \
	target="$(PAYLOADDIR)/$$b"; \
	if test -L "$$target" || { test -e "$$target" && test ! -f "$$target"; }; then \
		echo "unexpected payload entry: $$target" >&2; exit 1; \
	fi; \
done
endef

# Keep explicit prefix installs independent of the managed server.
ifdef managed_install
install:
	python3 scripts/install-source.py
else
install: build
	mkdir -p "$(INSTALLDIR)" "$(PREFIX)/libexec"
	@set -e; for link in $(BINARIES); do \
		target="$(INSTALLDIR)/$$link"; \
		if test -e "$$target" || test -L "$$target"; then \
			test "$$(readlink "$$target")" = "$(PAYLOADDIR)/$$link" || { echo "refusing to replace $$target" >&2; exit 1; }; \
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
	@set -e; for link in $(BINARIES); do \
		target="$(INSTALLDIR)/$$link"; \
		test -L "$$target" || ln -s "$(PAYLOADDIR)/$$link" "$$target"; \
	done

endif

uninstall:
	@set -e; $(payload_owned) || exit 0; \
	$(check_payload_targets); \
	for link in $(BINARIES); do \
		target="$(INSTALLDIR)/$$link"; \
		if test "$$(readlink "$$target")" = "$(PAYLOADDIR)/$$link"; then rm "$$target"; fi; \
	done; \
	for b in $(BINARIES) .make-install; do rm -f "$(PAYLOADDIR)/$$b"; done; \
	rmdir "$(PAYLOADDIR)" || true

test:
	@set -e; for dir in $(MODULES); do $(GO) test -C "$$dir" -tags=tmux ./...; done

smoke: build
	bash scripts/tariboy-smoke.sh "$(abspath $(BINDIR))"
	bash scripts/secure-api-test.sh "$(abspath $(BINDIR))"

generate-clients:
	GO="$(GO)" bash scripts/generate-clients.sh

npm-deps: package-lock.json package.json ui/package.json sdk/typescript/package.json $(wildcard libs/*/package.json modules/*/ui/package.json modules/*/sdk/typescript/package.json sdk/typescript/*/package.json)
	python3 scripts/npm-ci.py $^

clients-check: npm-deps
	bash scripts/generate-clients-test.sh
	GO="$(GO)" bash scripts/generate-clients.sh --check
	npm run typecheck -w @tariboy/client-tests
	npm test -w @tariboy/client-tests

ui-test: npm-deps
	node --test scripts/ui-boundaries.test.mjs
	npm test

ui-check: ui-test
	node scripts/ui-boundaries.mjs
	npm run prepare -w @tariboy/design-system -w @tariboy/ui-sdk -w @tariboy/ui-build
	npm run typecheck -w ./ui
	npm run format:check
	npm run lint

ui-e2e: build-core
	$(MAKE) build-module library
	$(MAKE) build-module tasks
	bash scripts/ui-host-test.sh "$(abspath $(BINDIR))"
	npx --no-install playwright test -c ui/playground/playwright.config.ts
	TARIBOY_BROWSER_BIN="$(abspath $(BINDIR))" npx --no-install playwright test -c ui/playwright.config.ts
	$(MAKE) build-module echo
	diff -r ui/out "$(abspath $(BINDIR))/modules/ui/assets/web"
	TARIBOY_BROWSER_BIN="$(abspath $(BINDIR))" npx --no-install playwright test -c ui/host.playwright.config.ts

ui-build: npm-deps
	npm run build -w ./ui
	@if grep -rEl "multiple-servers|/playground/" ui/out; then echo "Playground found in production export" >&2; exit 1; else test $$? -eq 1; fi

ui-playground: npm-deps
	npm run playground -w ./ui

UI_PORT ?= 32782
ui-dev: npm-deps
	npm run prepare -w @tariboy/ui-sdk
	npm run dev -w ./ui -- --port $(UI_PORT)

ui-mockup: npm-deps
	npm run mockup -w ./ui

ui-storybook: npm-deps
	npm run storybook -w ./ui

ui-visual-check: npm-deps
	npm run build:storybook -w ./ui
	node ui/.storybook/static-check.mjs

chromium: npm-deps
	node_modules/.bin/playwright install chromium --only-shell

sdk-check: clients-check chromium build-core
	bash scripts/browser-client-test.sh "$(abspath $(BINDIR))"

frontend-check: ui-check ui-build

visual-check: chromium ui-visual-check ui-e2e
	bash scripts/release-test.sh "$(abspath $(BINDIR))"

backend-check: backend-tests smoke
	bash scripts/release-test.sh "$(abspath $(BINDIR))" --core-only
	python3 scripts/update-test.py
	python3 scripts/install-source-test.py

# ui-e2e packages the production export, including the ui-build checks.
full-check: backend-check sdk-check ui-check visual-check

check: autonomous-check ui-check
autonomous-check: clients-check backend-tests
backend-tests: npm-deps
	python3 scripts/test-core-boundaries.py
	python3 scripts/test-build-module.py
	python3 scripts/core-boundaries.py
	@set -e; drift=$$($(GO_SOURCES) -exec "$$($(GO) env GOROOT)/bin/gofmt" -l {} +); \
		if [ -n "$$drift" ]; then echo "gofmt needed: $$drift"; exit 1; fi
	GOWORK=off $(GO_SOURCES) ! -name '*_test.go' -exec $(GO) tool -modfile=tools.mod gocyclo -over 25 {} +
	GOWORK=off $(GO_SOURCES) ! -name '*_test.go' -exec $(GO) tool -modfile=tools.mod gocognit -over 65 {} +
	@set -e; for dir in $(MODULES); do \
		(cd "$$dir"; $(GO) vet -tags=tmux ./...; \
		GOWORK=off $(GO) tool -modfile="$(abspath tools.mod)" staticcheck -tags=tmux ./...); \
	done
	$(MAKE) test
	bash scripts/core-consumer-test.sh
	bash scripts/echo-test.sh
	bash scripts/tasks-test.sh
	bash scripts/library-test.sh
	python3 scripts/daemon-test.py
	python3 scripts/threads-test.py
	bash scripts/autonomous-e2e.sh
	bash scripts/shared-images-test.sh
endif
