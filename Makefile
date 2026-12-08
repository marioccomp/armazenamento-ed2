BIN    := bin/engine

.PHONY: all build test race vet fmt check report clean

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
	go test -skip TestThroughput ./...

# Gera o report.pdf a partir de docs/relatorio.md (pandoc + xelatex).
report:
	pandoc docs/relatorio.md -o report.pdf --pdf-engine=xelatex \
		-V geometry:margin=2cm -V fontsize=11pt \
		-V mainfont="DejaVu Serif" -V monofont="DejaVu Sans Mono" -V colorlinks=true

clean:
	rm -rf bin
