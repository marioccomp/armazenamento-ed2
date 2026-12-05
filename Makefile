BIN    := bin/engine

.PHONY: all build test race vet fmt check clean

all: check build

build:
	go build -o $(BIN) ./cmd/engine

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

# Usado antes de cada commit: formatação, vet e testes.
check:
	@test -z "$$(gofmt -l .)" || (echo "arquivos sem gofmt:"; gofmt -l .; exit 1)
	go vet ./...
	go test ./...

clean:
	rm -rf bin
