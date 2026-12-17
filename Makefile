.PHONY: build install test

build:
	go build -o bin/anvay ./cmd/anvay

install:
	mkdir -p $(HOME)/.local/bin
	go build -o $(HOME)/.local/bin/anvay ./cmd/anvay

test:
	go test -race ./...
