VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
STATICCHECK := .toolchain/bin/staticcheck

.PHONY: build test race lint fuzz bench release install-test clean gate

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/fusion ./cmd/fusion

test:
	go test ./...

race:
	go test -race ./...

$(STATICCHECK):
	GOBIN=$(CURDIR)/.toolchain/bin go install honnef.co/go/tools/cmd/staticcheck@latest

lint: $(STATICCHECK)
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)
	go vet ./...
	$(STATICCHECK) ./...

fuzz:
	go test ./internal/redact -run '^$$' -fuzz '^FuzzTerminal$$' -fuzztime 10s
	go test ./internal/findings -run '^$$' -fuzz '^FuzzParse$$' -fuzztime 10s
	go test ./internal/packet -run '^$$' -fuzz '^FuzzParseSelector$$' -fuzztime 10s
	go test ./internal/proc -run '^$$' -fuzz '^FuzzLines$$' -fuzztime 10s

gate: lint test race

bench: build
	scripts/bench.sh bin/fusion

# Cross-compile release binaries (CGO off: pure-Go SQLite) with checksums.
release:
	rm -rf dist && mkdir -p dist
	for target in darwin/arm64 linux/arm64 linux/amd64; do \
		os=$${target%/*}; arch=$${target#*/}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/fusion-$(VERSION)-$$os-$$arch ./cmd/fusion || exit 1; \
	done
	cd dist && shasum -a 256 fusion-* > SHA256SUMS && cat SHA256SUMS

install-test:
	scripts/clean-install-test.sh

clean:
	rm -rf bin dist
