GRAMMAR_TAGS := grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml
WIN_ARCH ?= amd64
VERSION ?= 0.3.0

.PHONY: build build-windows package-windows app icon test bench

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w" -o bin/grove ./cmd/grove
	CGO_ENABLED=0 go build -trimpath -tags "$(GRAMMAR_TAGS) mygo_noinspector" -ldflags="-s -w -X github.com/egoist/mygo.production=1" -o bin/grove-gui ./cmd/grove-gui

build-windows:
	mkdir -p bin/windows-$(WIN_ARCH)
	GOOS=windows GOARCH=$(WIN_ARCH) CGO_ENABLED=0 go build -trimpath -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w" -o bin/windows-$(WIN_ARCH)/grove.exe ./cmd/grove
	GOOS=windows GOARCH=$(WIN_ARCH) CGO_ENABLED=0 go build -trimpath -tags "$(GRAMMAR_TAGS) mygo_noinspector" -ldflags="-H=windowsgui -s -w -X github.com/egoist/mygo.production=1" -o bin/windows-$(WIN_ARCH)/grove-gui.exe ./cmd/grove-gui

package-windows: build-windows
	mkdir -p dist
	rm -f dist/Grove-v$(VERSION)-windows-$(WIN_ARCH).zip dist/grove-cli-v$(VERSION)-windows-$(WIN_ARCH).zip
	zip -j -q dist/Grove-v$(VERSION)-windows-$(WIN_ARCH).zip bin/windows-$(WIN_ARCH)/grove-gui.exe LICENSE README.md
	zip -j -q dist/grove-cli-v$(VERSION)-windows-$(WIN_ARCH).zip bin/windows-$(WIN_ARCH)/grove.exe LICENSE README.md

app: build
	./scripts/package-app.sh

icon:
	./scripts/build-icon.sh

test:
	go test -tags "$(GRAMMAR_TAGS)" -race ./...

bench:
	go test -tags "$(GRAMMAR_TAGS)" -run='^$$' -bench=BenchmarkScan -benchtime=1x ./internal/core/workspace/...
