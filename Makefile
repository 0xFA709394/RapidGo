BIN := bin/rapidgo

.PHONY: verify build test race vet lint fmt bench demo demo-build clean vuln sec

build:
	go build -o $(BIN) ./cmd/rapidgo

test:
	go test ./... -count=1

race:
	go test ./... -race -count=1

vet:
	go vet ./...

# 本地/CI 全量门禁：构建、静态检查、测试、race、demo 模块编译。
verify: build vet test race demo-build

demo-build:
	cd demo && go build ./...

lint:
	golangci-lint run

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...

sec:
	go run github.com/securego/gosec/v2/cmd/gosec@v2.22.0 -severity=high -confidence=high -exclude-dir=demo ./...

fmt:
	gofmt -w .

bench:
	go test ./httpx/ -bench . -benchmem -run xxx -count=1

# 覆盖率报告
cover:
	go test ./... -count=1 -coverprofile=coverage.out
	go tool cover -func=coverage.out | tail -1

# 真实基础设施集成测试（需先 docker compose up -d）
integration:
	docker compose up -d
	@until docker compose ps --format json | grep -q healthy; do sleep 2; done || true
	RAPIDGO_IT_MYSQL_DSN="root:rapidgo@tcp(127.0.0.1:13306)/rapidgo_it?parseTime=true" \
	RAPIDGO_IT_REDIS_ADDR="127.0.0.1:16379" \
	RAPIDGO_IT_KAFKA_BROKERS="127.0.0.1:19092" \
	go test -tags integration ./integration/ -count=1 -v

integration-down:
	docker compose down

# 发布构建（注入版本信息）
release:
	go build -ldflags "-s -w -X github.com/rapidgo/rapidgo.GitCommit=$$(git rev-parse --short HEAD 2>/dev/null)" -o bin/rapidgo ./cmd/rapidgo
	@echo "built bin/rapidgo"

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
