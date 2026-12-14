GRAMMAR_TAGS := grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml
WIN_ARCH ?= amd64
LINUX_ARCH ?= amd64
VERSION ?= 0.7.0
BUILD_NUMBER ?= 8
BUILD_MODE ?=
BUNDLE_GIT ?= 1
UPDATE_PUBLIC_KEY ?=
UPDATE_FEED_BASE_URL ?= https://github.com/SunneeYang/grove/releases/latest/download
UPDATE_RELEASE_PAGE_URL ?=
SIGNER_OUT ?=
SIGNER_BIN ?=
PROVENANCE ?=
PROVENANCE_SHA256 ?=
PRIVATE_KEY_FILE ?=

HOST_OS ?= $(shell go env GOOS)
HOST_ARCH ?= $(shell go env GOARCH)
HOST_TARGET := $(HOST_OS)-$(HOST_ARCH)

EFFECTIVE_BUILD_MODE := $(strip $(BUILD_MODE))
ifeq ($(EFFECTIVE_BUILD_MODE),)
ifneq ($(strip $(UPDATE_PUBLIC_KEY)),)
EFFECTIVE_BUILD_MODE := release
else
EFFECTIVE_BUILD_MODE := dev
endif
endif

BUILDINFO_LDFLAGS := -X grove/internal/buildinfo.Version=$(VERSION) -X grove/internal/buildinfo.BuildNumber=$(BUILD_NUMBER) -X grove/internal/buildinfo.BuildMode=$(EFFECTIVE_BUILD_MODE)
ifneq ($(strip $(UPDATE_FEED_BASE_URL)),)
BUILDINFO_LDFLAGS += -X grove/internal/buildinfo.UpdateFeedBaseURL=$(patsubst %/,%,$(UPDATE_FEED_BASE_URL))
endif
ifneq ($(strip $(UPDATE_RELEASE_PAGE_URL)),)
BUILDINFO_LDFLAGS += -X grove/internal/buildinfo.ReleasePageURL=$(patsubst %/,%,$(UPDATE_RELEASE_PAGE_URL))
endif
GUI_BASE_TAGS := $(GRAMMAR_TAGS) mygo_noinspector
GUI_HOST_TAGS := $(GUI_BASE_TAGS)
GUI_WIN_TAGS := $(GUI_BASE_TAGS)
MYGO_BASE_LDFLAGS := -X github.com/egoist/mygo.production=1 -X github.com/egoist/mygo.packageName=Grove -X github.com/egoist/mygo.packageVersion=$(VERSION) -X github.com/egoist/mygo.packageIdentifier=com.grove.gitcontrol
MYGO_HOST_UPDATE_LDFLAGS :=
MYGO_WIN_UPDATE_LDFLAGS :=
ifneq ($(strip $(UPDATE_PUBLIC_KEY)),)
BUILDINFO_LDFLAGS += -X grove/internal/buildinfo.UpdatePublicKey=$(UPDATE_PUBLIC_KEY)
GUI_WIN_TAGS += mygo_updates
MYGO_WIN_UPDATE_LDFLAGS := -X github.com/egoist/mygo.packageUpdateFeed=$(patsubst %/,%,$(UPDATE_FEED_BASE_URL))/update-windows-$(WIN_ARCH).json -X github.com/egoist/mygo.packageUpdateKey=$(UPDATE_PUBLIC_KEY) -X github.com/egoist/mygo.packageUpdateTarget=windows-$(WIN_ARCH)
ifneq ($(filter darwin windows,$(HOST_OS)),)
GUI_HOST_TAGS += mygo_updates
MYGO_HOST_UPDATE_LDFLAGS := -X github.com/egoist/mygo.packageUpdateFeed=$(patsubst %/,%,$(UPDATE_FEED_BASE_URL))/update-$(HOST_TARGET).json -X github.com/egoist/mygo.packageUpdateKey=$(UPDATE_PUBLIC_KEY) -X github.com/egoist/mygo.packageUpdateTarget=$(HOST_TARGET)
endif
endif

.PHONY: build build-linux stage-linux-agent build-windows package-windows app dmg release build-signer sign-release update-keygen icon vet test bench vscode-build vscode-test vscode-vsix vscode-publish

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w $(BUILDINFO_LDFLAGS)" -o bin/grove ./cmd/grove
	CGO_ENABLED=0 go build -trimpath -tags "$(GUI_HOST_TAGS)" -ldflags="-s -w $(BUILDINFO_LDFLAGS) $(MYGO_BASE_LDFLAGS) $(MYGO_HOST_UPDATE_LDFLAGS)" -o bin/grove-gui ./cmd/grove-gui

bin/mygo: go.mod
	GOBIN="$(CURDIR)/bin" go install github.com/egoist/mygo/cmd/mygo@$$(go list -m -f '{{.Version}}' github.com/egoist/mygo)

build-linux:
	mkdir -p bin/linux-$(LINUX_ARCH)
	GOOS=linux GOARCH=$(LINUX_ARCH) CGO_ENABLED=0 go build -trimpath -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w $(BUILDINFO_LDFLAGS)" -o bin/linux-$(LINUX_ARCH)/grove ./cmd/grove

stage-linux-agent: build-linux
	mkdir -p "$$HOME/.cache/grove/agents/v$(VERSION)"
	cp bin/linux-$(LINUX_ARCH)/grove "$$HOME/.cache/grove/agents/v$(VERSION)/grove-linux-$(LINUX_ARCH)"
	chmod 700 "$$HOME/.cache/grove/agents/v$(VERSION)/grove-linux-$(LINUX_ARCH)"

build-windows:
	mkdir -p bin/windows-$(WIN_ARCH)
	GOOS=windows GOARCH=$(WIN_ARCH) CGO_ENABLED=0 go build -trimpath -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w $(BUILDINFO_LDFLAGS)" -o bin/windows-$(WIN_ARCH)/grove.exe ./cmd/grove
	GOOS=windows GOARCH=$(WIN_ARCH) CGO_ENABLED=0 go build -trimpath -tags "$(GUI_WIN_TAGS)" -ldflags="-H=windowsgui -s -w $(BUILDINFO_LDFLAGS) $(MYGO_BASE_LDFLAGS) $(MYGO_WIN_UPDATE_LDFLAGS)" -o bin/windows-$(WIN_ARCH)/grove-gui.exe ./cmd/grove-gui

package-windows: build-windows
	mkdir -p dist .cache/win-stage-$(WIN_ARCH)/Grove-v$(VERSION)-windows-$(WIN_ARCH)
	cp bin/windows-$(WIN_ARCH)/grove-gui.exe bin/windows-$(WIN_ARCH)/grove.exe LICENSE README.md .cache/win-stage-$(WIN_ARCH)/Grove-v$(VERSION)-windows-$(WIN_ARCH)/
	if [ "$(BUNDLE_GIT)" = "1" ]; then \
		./scripts/fetch-bundled-git.sh windows $(WIN_ARCH) .cache/win-stage-$(WIN_ARCH)/Grove-v$(VERSION)-windows-$(WIN_ARCH)/git && \
		cp .cache/win-stage-$(WIN_ARCH)/Grove-v$(VERSION)-windows-$(WIN_ARCH)/git/THIRD_PARTY_GIT_NOTICE.txt .cache/win-stage-$(WIN_ARCH)/Grove-v$(VERSION)-windows-$(WIN_ARCH)/; \
	fi
	rm -f dist/Grove-v$(VERSION)-windows-$(WIN_ARCH).zip dist/grove-cli-v$(VERSION)-windows-$(WIN_ARCH).zip
	(cd .cache/win-stage-$(WIN_ARCH) && zip -r -q ../../dist/Grove-v$(VERSION)-windows-$(WIN_ARCH).zip Grove-v$(VERSION)-windows-$(WIN_ARCH))
	zip -j -q dist/grove-cli-v$(VERSION)-windows-$(WIN_ARCH).zip bin/windows-$(WIN_ARCH)/grove.exe LICENSE README.md
	rm -rf .cache/win-stage-$(WIN_ARCH)

app: build
	VERSION=$(VERSION) BUILD_NUMBER=$(BUILD_NUMBER) BUNDLE_GIT=$(BUNDLE_GIT) ./scripts/package-app.sh

dmg: app
	APP_OUT=dist/Grove.app DMG_OUT=dist/Grove-v$(VERSION)-darwin-$$(go env GOARCH).dmg ./scripts/package-dmg.sh

release:
	VERSION=$(VERSION) BUILD_NUMBER=$(BUILD_NUMBER) BUNDLE_GIT=$(BUNDLE_GIT) UPDATE_PUBLIC_KEY="$(UPDATE_PUBLIC_KEY)" UPDATE_FEED_BASE_URL="$(UPDATE_FEED_BASE_URL)" UPDATE_RELEASE_PAGE_URL="$(UPDATE_RELEASE_PAGE_URL)" GRAMMAR_TAGS="$(GRAMMAR_TAGS)" ./scripts/package-release.sh

# Run from a separate clean trusted checkout (never from the build checkout).
build-signer:
	@if [ -z "$(strip $(SIGNER_OUT))" ]; then echo "error: SIGNER_OUT is required (run from a clean trusted checkout; must point outside the build checkout)" >&2; exit 1; fi
	mkdir -p "$$(dirname "$(SIGNER_OUT)")"
	CGO_ENABLED=0 go build -trimpath -o "$(SIGNER_OUT)" ./cmd/grove-release

# Never compiles a signer from the current checkout. Build the signer first from a
# clean trusted checkout via `make build-signer SIGNER_OUT=/trusted/grove-release`.
sign-release:
	@if [ -z "$(strip $(SIGNER_BIN))" ] || [ -z "$(strip $(PROVENANCE))" ] || [ -z "$(strip $(PROVENANCE_SHA256))" ] || [ -z "$(strip $(PRIVATE_KEY_FILE))" ]; then \
		echo "error: sign-release requires SIGNER_BIN, PROVENANCE, PROVENANCE_SHA256, and PRIVATE_KEY_FILE (run 'make build-signer SIGNER_OUT=/trusted/grove-release' from a clean trusted checkout first)" >&2; \
		exit 1; \
	fi
	VERSION=$(VERSION) UPDATE_PUBLIC_KEY="$(UPDATE_PUBLIC_KEY)" UPDATE_FEED_BASE_URL="$(UPDATE_FEED_BASE_URL)" ./scripts/sign-release.sh \
		--signer-bin "$(SIGNER_BIN)" \
		--provenance "$(PROVENANCE)" \
		--provenance-sha256 "$(PROVENANCE_SHA256)" \
		--private-key-file "$(PRIVATE_KEY_FILE)"

update-keygen:
	go run ./cmd/grove-release keygen

icon:
	./scripts/build-icon.sh

vet:
	go vet -tags "$(GRAMMAR_TAGS)" ./...

TEST_PKGS ?= ./...
test:
	go test -tags "$(GRAMMAR_TAGS)" -race $(TEST_PKGS)

bench:
	go test -tags "$(GRAMMAR_TAGS)" -run='^$$' -bench=BenchmarkScan -benchtime=1x ./internal/core/workspace/...

vscode-build:
	mkdir -p bin
	CGO_ENABLED=0 go build -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w $(BUILDINFO_LDFLAGS)" -o bin/grove ./cmd/grove
	npm --prefix extensions/vscode run build

vscode-test: vscode-build
	npm --prefix extensions/vscode run typecheck
	npm --prefix extensions/vscode/webview run typecheck
	npm --prefix extensions/vscode test
	npm --prefix extensions/vscode/webview test

vscode-vsix:
	VERSION=$(VERSION) BUILD_NUMBER=$(BUILD_NUMBER) GRAMMAR_TAGS="$(GRAMMAR_TAGS)" ./scripts/package-vscode.sh $(VSCODE_TARGET)

vscode-publish:
	VERSION=$(VERSION) ./scripts/publish-vscode.sh $(VSCODE_PUBLISH_ARGS)
