OCB_VERSION := v0.165.0
# Version stamped into release binaries; builder-config.yaml itself stays at 0.1.0-dev.
VERSION ?= 0.1.0-dev
RELEASE_PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

.PHONY: test fmt fmt-check vet lint check collector validate release clean

test:
	go test -race -count=1 ./...

fmt:
	gofmt -w *.go

fmt-check:
	@test -z "$$(gofmt -l *.go)" || (gofmt -l *.go; exit 1)

vet:
	go vet -tags=integration ./...

lint:
	golangci-lint run --build-tags integration ./...

check: fmt-check vet lint test

collector:
	go run go.opentelemetry.io/collector/cmd/builder@$(OCB_VERSION) --config=builder-config.yaml

# Release artifacts for VERSION: _build/release/otelcol-pgcopy-<os>-<arch> and SHA256SUMS.
# OCB has no --version flag, so the version goes into a generated copy of the manifest
# (its "path: ." resolves against the working directory, so run from the repo root).
# Cross-compiles the OCB-generated sources with the same flags OCB itself uses
# (-trimpath, -s -w, CGO_ENABLED=0); needs sha256sum.
release:
	mkdir -p _build/release
	sed 's/^  version: .*/  version: "$(VERSION)"/' builder-config.yaml > _build/builder-config.release.yaml
	go run go.opentelemetry.io/collector/cmd/builder@$(OCB_VERSION) --config=_build/builder-config.release.yaml
	for platform in $(RELEASE_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		echo "building otelcol-pgcopy-$$os-$$arch"; \
		(cd _build && CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "-s -w" -o release/otelcol-pgcopy-$$os-$$arch .) || exit 1; \
	done
	cd _build/release && sha256sum otelcol-pgcopy-* > SHA256SUMS

validate: collector
	GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable' ./_build/otelcol-pgcopy validate --config=examples/collector.yaml

clean:
	rm -rf _build
