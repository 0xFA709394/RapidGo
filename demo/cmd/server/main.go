package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/rapidgo/rapidgo"
	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/im"
	"github.com/rapidgo/rapidgo/mq"
	"github.com/rapidgo/rapidgo/orm"

	"demo/internal/consumer"
	"demo/internal/job"
	"demo/internal/model"
	"demo/internal/router"
)

// 组件装配清单（按需增删）：
//
//	db        GORM 数据库（默认 sqlite，配置切换 mysql/postgres）
//	im        即时消息（WebSocket + 跨节点广播 + 历史消息）
//	consumer  MQ 消费者（默认 memory 总线，配置切换 kafka）
//	cron      定时任务
//	grpc      gRPC 服务（health + reflection 默认开启）
//	http      REST API + 静态资源
func main() {
	cfgPath := flag.String("config", "configs/config.yaml", "配置文件路径")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	app, err := rapidgo.New(rapidgo.WithConfig(cfg))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	log := app.Logger()

	// 消息总线（memory/kafka）
	bus, err := mq.NewBus(cfg.MQ, log)
	if err != nil {
		fatal(log, err)
	}

	// 数据库：启动时自动建表
	db, err := orm.Open(cfg.DB, log)
	if err != nil {
		fatal(log, err)
	}
	db.AutoMigrate(
		&model.User{},
		&model.Order{},
		&im.StoredMessage{},
	)

	// IM 服务（WebSocket 端点挂载见 router）
	imServer := im.NewServer(cfg.IM, bus, log,
		im.WithStore(im.NewGORMMessageStore(db.DB)),
	)

	// HTTP 服务与路由
	httpServer := httpx.NewServer(cfg.HTTP, log)
	router.Register(httpServer.Router(), router.Deps{
		Cfg: cfg,
		Log: log,
		DB:  db.DB,
		IM:  imServer,
	})

	// gRPC 服务：业务服务在此注册
	// grpcServer.Register(func(gs *grpc.Server) { pb.RegisterXxxServer(gs, &xxx{}) })
	grpcServer := grpcx.NewServer(cfg.GRPC, log)

	// 定时任务
	cronServer := cronx.NewServer(cfg.Cron, log)
	if err := job.Register(cronServer); err != nil {
		fatal(log, err)
	}

	// MQ 消费者
	noticeConsumer := mq.NewConsumer(bus, "notice",
		mq.SubscribeOptions{Topic: "notice"}, consumer.HandleNotice, log)

	// 注册组件：启动顺序即注册顺序，停机按相反顺序
	app.Register(
		db,
		imServer,
		noticeConsumer,
		cronServer,
		grpcServer,
		httpServer,
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx); err != nil {
		log.Error("app exited with error", "err", err)
		os.Exit(1)
	}
}

func fatal(log *slog.Logger, err error) {
	log.Error("startup failed", "err", err)
	os.Exit(1)
}
