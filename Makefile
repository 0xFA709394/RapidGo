BIN := bin/rapidgo

.PHONY: build test race vet lint fmt bench demo clean

build:
	go build -o $(BIN) ./cmd/rapidgo

test:
	go test ./... -count=1

race:
	go test ./... -race -count=1

vet:
	go vet ./...

lint:
	golangci-lint run

fmt:
	gofmt -w .

bench:
	go test ./httpx/ -bench . -benchmem -run xxx -count=1

# 重新生成 demo 工程（含 gRPC 业务示例，用于端到端验证；需 buf + protoc-gen-go[-grpc]）
demo: build
	rm -rf demo
	$(BIN) new demo --framework .
	cd demo && go mod tidy && go build ./...
	cd demo && ../bin/rapidgo gen crud Order --fields "title:string,amount:float,status:string"
	cd demo && PATH="$$PATH:$$HOME/go/bin" buf generate --template buf.gen.yaml api
	cp -R examples/grpc/internal/grpcsvc demo/internal/
	cp -R examples/grpc/cmd/grpcclient demo/cmd/
	python3 scripts/wire-demo-grpc.py demo/cmd/server/main.go
	cd demo && go mod tidy && go build ./...

clean:
	rm -rf bin demo/data
