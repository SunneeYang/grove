.PHONY: build app icon test bench

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/grove ./cmd/grove
	CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/grove-gui ./cmd/grove-gui

app: build
	./scripts/package-app.sh

icon:
	./scripts/build-icon.sh

test:
	go test -race ./...

bench:
	go test -run='^$$' -bench=BenchmarkScan -benchtime=1x ./internal/core/workspace/...
