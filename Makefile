.PHONY: build-web build test cross-build clean

export PATH := /home/zzz/.local/go/bin:/home/zzz/.local/node/bin:$(PATH)

build-web:
	cd web && npm run build

build: build-web
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/reader ./cmd/reader

test:
	go test -v -race ./...

cross-build: build-web
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/reader-linux-amd64 ./cmd/reader
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/reader-linux-arm64 ./cmd/reader
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/reader-darwin-arm64 ./cmd/reader
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/reader-windows-amd64.exe ./cmd/reader

clean:
	rm -rf bin internal/webui/dist
