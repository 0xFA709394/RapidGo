// Package grpcsvc gRPC 业务服务实现（对接 REST 同一套 GORM 模型）。
package grpcsvc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"

	"demo/internal/model"
	pb "demo/internal/pb/order/v1"
)

// OrderServer 实现 pb.OrderServiceServer。
type OrderServer struct {
	pb.UnimplementedOrderServiceServer
	db *gorm.DB
}

// NewOrderServer 创建服务。
func NewOrderServer(db *gorm.DB) *OrderServer {
	return &OrderServer{db: db}
}

func toPB(m *model.Order) *pb.Order {
	o := &pb.Order{
		Id:        uint64(m.ID),
		Title:     m.Title,
		Amount:    m.Amount,
		Status:    m.Status,
		CreatedAt: timestamppb.New(m.CreatedAt),
	}
	if o.Status == "" {
		o.Status = "created"
	}
	return o
}

// CreateOrder 创建订单。
func (s *OrderServer) CreateOrder(ctx context.Context, req *pb.CreateOrderRequest) (*pb.Order, error) {
	if req.Title == "" {
		return nil, status.Error(codes.InvalidArgument, "title required")
	}
	if req.Amount < 0 {
		return nil, status.Error(codes.InvalidArgument, "amount must be >= 0")
	}
	m := model.Order{Title: req.Title, Amount: req.Amount, Status: "created"}
	if err := s.db.WithContext(ctx).Create(&m).Error; err != nil {
		return nil, status.Error(codes.Internal, "create order failed")
	}
	return toPB(&m), nil
}

// GetOrder 查询订单。
func (s *OrderServer) GetOrder(ctx context.Context, req *pb.GetOrderRequest) (*pb.Order, error) {
	var m model.Order
	if err := s.db.WithContext(ctx).First(&m, req.Id).Error; err != nil {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	return toPB(&m), nil
}

// ListOrders 分页查询。
func (s *OrderServer) ListOrders(ctx context.Context, req *pb.ListOrdersRequest) (*pb.ListOrdersResponse, error) {
	page, size := int(req.Page), int(req.Size)
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}
	var total int64
	q := s.db.WithContext(ctx).Model(&model.Order{})
	if err := q.Count(&total).Error; err != nil {
		return nil, status.Error(codes.Internal, "count failed")
	}
	var list []model.Order
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&list).Error; err != nil {
		return nil, status.Error(codes.Internal, "list failed")
	}
	resp := &pb.ListOrdersResponse{Total: total}
	for i := range list {
		resp.Orders = append(resp.Orders, toPB(&list[i]))
	}
	return resp, nil
}

// StreamOrders 服务端流：分批遍历全部订单持续推送。
func (s *OrderServer) StreamOrders(req *pb.StreamOrdersRequest, stream pb.OrderService_StreamOrdersServer) error {
	batch := int(req.Batch)
	if batch <= 0 {
		batch = 50
	}
	if batch > 200 {
		batch = 200
	}
	lastID := uint64(0)
	for {
		var list []model.Order
		q := s.db.WithContext(stream.Context()).
			Where("id > ?", lastID).
			Order("id ASC").Limit(batch)
		if err := q.Find(&list).Error; err != nil {
			return status.Error(codes.Internal, "stream query failed")
		}
		if len(list) == 0 {
			return nil
		}
		for i := range list {
			if err := stream.Send(toPB(&list[i])); err != nil {
				return err
			}
			lastID = uint64(list[i].ID)
		}
		if len(list) < batch {
			return nil // 末批
		}
	}
}

// CancelOrder 取消订单（幂等：已取消直接返回成功）。
func (s *OrderServer) CancelOrder(ctx context.Context, req *pb.CancelOrderRequest) (*emptypb.Empty, error) {
	res := s.db.WithContext(ctx).Model(&model.Order{}).
		Where("id = ? AND status <> ?", req.Id, "cancelled").
		Update("status", "cancelled")
	if res.Error != nil {
		return nil, status.Error(codes.Internal, "cancel failed")
	}
	if res.RowsAffected == 0 {
		var cnt int64
		s.db.WithContext(ctx).Model(&model.Order{}).Where("id = ?", req.Id).Count(&cnt)
		if cnt == 0 {
			return nil, status.Errorf(codes.NotFound, "order %d not found", req.Id)
		}
		// 已取消：幂等成功
		_ = time.Now()
	}
	return &emptypb.Empty{}, nil
}
