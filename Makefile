OCB_VERSION := v0.165.0

.PHONY: test fmt fmt-check vet lint check collector validate clean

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

validate: collector
	GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable' ./_build/otelcol-pgcopy validate --config=examples/collector.yaml

clean:
	rm -rf _build
