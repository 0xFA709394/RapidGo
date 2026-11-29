// grpcclient gRPC 业务服务调用示例（配合 configs/config.yaml grpc.enabled=true）。
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "demo/internal/pb/order/v1"
)

func main() {
	conn, err := grpc.NewClient("127.0.0.1:9090", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	c := pb.NewOrderServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	o1, err := c.CreateOrder(ctx, &pb.CreateOrderRequest{Title: "gRPC order 1", Amount: 199.9})
	if err != nil {
		log.Fatal("create:", err)
	}
	fmt.Printf("created: id=%d title=%s status=%s\n", o1.Id, o1.Title, o1.Status)

	got, err := c.GetOrder(ctx, &pb.GetOrderRequest{Id: o1.Id})
	if err != nil {
		log.Fatal("get:", err)
	}
	fmt.Printf("fetched: id=%d created_at=%s\n", got.Id, got.CreatedAt.AsTime().Format(time.DateTime))

	list, err := c.ListOrders(ctx, &pb.ListOrdersRequest{Page: 1, Size: 10})
	if err != nil {
		log.Fatal("list:", err)
	}
	fmt.Printf("list: total=%d len=%d\n", list.Total, len(list.Orders))

	if _, err := c.CancelOrder(ctx, &pb.CancelOrderRequest{Id: o1.Id}); err != nil {
		log.Fatal("cancel:", err)
	}
	got2, _ := c.GetOrder(ctx, &pb.GetOrderRequest{Id: o1.Id})
	fmt.Printf("after cancel: status=%s\n", got2.Status)

	if _, err := c.CancelOrder(ctx, &pb.CancelOrderRequest{Id: o1.Id}); err != nil {
		log.Fatal("idempotent cancel should succeed")
	}
	_, err = c.GetOrder(ctx, &pb.GetOrderRequest{Id: 99999})
	fmt.Println("not-found error:", err)

	// 服务端流式调用
	stream, err := c.StreamOrders(ctx, &pb.StreamOrdersRequest{Batch: 10})
	if err != nil {
		log.Fatal("stream:", err)
	}
	count := 0
	for {
		o, err := stream.Recv()
		if err != nil {
			break // io.EOF 正常结束
		}
		count++
		_ = o
	}
	fmt.Printf("streamed orders: %d\n", count)

	fmt.Println("GRPC-E2E-OK")
}
