GRAMMAR_TAGS := grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml

.PHONY: build app icon test bench

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -tags "$(GRAMMAR_TAGS)" -ldflags="-s -w" -o bin/grove ./cmd/grove
	CGO_ENABLED=0 go build -trimpath -tags "$(GRAMMAR_TAGS) mygo_noinspector" -ldflags="-s -w -X github.com/egoist/mygo.production=1" -o bin/grove-gui ./cmd/grove-gui

app: build
	./scripts/package-app.sh

icon:
	./scripts/build-icon.sh

test:
	go test -tags "$(GRAMMAR_TAGS)" -race ./...

bench:
	go test -tags "$(GRAMMAR_TAGS)" -run='^$$' -bench=BenchmarkScan -benchtime=1x ./internal/core/workspace/...
