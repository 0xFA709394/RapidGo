#!/usr/bin/env python3
"""向新生成的 demo 工程注入 gRPC 业务服务装配（配合 examples/grpc 使用）。"""
import sys

main_go = sys.argv[1] if len(sys.argv) > 1 else "demo/cmd/server/main.go"

src = open(main_go).read()

src = src.replace('''	"demo/internal/consumer"
	"demo/internal/job"''', '''	"demo/internal/consumer"
	"demo/internal/grpcsvc"
	"demo/internal/job"''')

src = src.replace(
	'\t"github.com/rapidgo/rapidgo/tracing"',
	'\t"google.golang.org/grpc"\n\n\t"github.com/rapidgo/rapidgo/tracing"')

src = src.replace('''	// gRPC 服务：业务服务在此注册
	// grpcServer.Register(func(gs *grpc.Server) { pb.RegisterXxxServer(gs, &xxx{}) })
	grpcServer := grpcx.NewServer(cfg.GRPC, log,''', '''	// gRPC 业务服务（示例见 internal/grpcsvc 与 cmd/grpcclient）
	grpcServer := grpcx.NewServer(cfg.GRPC, log,''')
src = src.replace('''		grpcx.WithServerOption(tracing.GRPCServerHandler(tracing.TracerProvider())),
	)''', '''		grpcx.WithServerOption(tracing.GRPCServerHandler(tracing.TracerProvider())),
	)
	grpcServer.Register(func(gs *grpc.Server) {
		pb.RegisterOrderServiceServer(gs, grpcsvc.NewOrderServer(db.DB))
	})''')

src = src.replace('''	"demo/internal/model"
	"demo/internal/router"''', '''	"demo/internal/model"
	pb "demo/internal/pb/order/v1"
	"demo/internal/router"''')

open(main_go, "w").write(src)
print("grpc wired:", main_go)
