.PHONY: all
all: vet test build

.PHONY: vet
vet:
	go vet ./...

.PHONY: test
test:
	go test -short ./...

.PHONY: build
build:
	go build ./cmd/golzh

.PHONY: lint
lint:
	golangci-lint run
