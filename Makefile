.PHONY: build lint test test-race

build:
	go build ./...

lint:
	golangci-lint run

test:
	go test ./...

test-race:
	go test -race ./...
