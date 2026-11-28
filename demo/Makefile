BIN := demo

.PHONY: run build test tidy docker-build

run:
	go run ./cmd/server

build:
	go build -o bin/$(BIN) ./cmd/server

test:
	go test ./... -race

tidy:
	go mod tidy

docker-build:
	docker build -t $(BIN):latest .
