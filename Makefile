.PHONY: build test arm64 dist

GO_BUILD = CGO_ENABLED=0 GOOS=linux go build -trimpath -buildvcs=false -ldflags="-s -w"

build:
	$(GO_BUILD) -o duatlas .

arm64:
	mkdir -p dist
	GOARCH=arm64 $(GO_BUILD) -o dist/duatlas-linux-arm64 .

dist: arm64
	GOARCH=amd64 $(GO_BUILD) -o dist/duatlas-linux-amd64 .
	cd dist && sha256sum duatlas-linux-amd64 duatlas-linux-arm64 > SHA256SUMS

test:
	go vet ./...
	go test -race ./...
	node --test tests/treemap.test.mjs
