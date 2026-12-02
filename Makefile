.PHONY: run install build test

run:
	go run . $(ARGS)

install:
	go install .

build:
	go build -o swt .

test:
	go test -race ./...
