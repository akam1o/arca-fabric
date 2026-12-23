.PHONY: build test vet fmt

build:
	mkdir -p bin
	go build -o bin/fabric-controller ./cmd/fabric-controller
	go build -o bin/fabric-agent ./cmd/fabric-agent
	go build -o bin/fabricctl ./cmd/fabricctl
	go build -o bin/fabric-cni ./cmd/fabric-cni
	go build -o bin/fabric-router-agent ./cmd/fabric-router-agent

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal
