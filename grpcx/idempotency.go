package grpcx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/idempotency"
)

// UnaryIdempotencyOptions 配置 unary 写方法的幂等存储和等待策略。
type UnaryIdempotencyOptions struct {
	Namespace    string
	TTL          time.Duration
	LockTTL      time.Duration
	WaitInterval time.Duration
	Required     bool
	NewResponse  func() proto.Message
}

// NewUnaryIdempotency 按 Principal + 方法 + idempotency-key 合并并发请求，
// 成功时缓存并重放 protobuf 响应；handler 返回错误时释放锁以便重试。
func NewUnaryIdempotency(store idempotency.Store, opts UnaryIdempotencyOptions) (grpc.UnaryServerInterceptor, error) {
	if store == nil {
		return nil, errors.New("grpcx: nil idempotency store")
	}
	if opts.NewResponse == nil {
		return nil, errors.New("grpcx: idempotent response factory required")
	}
	if opts.Namespace == "" {
		opts.Namespace = "grpc"
	}
	if opts.TTL <= 0 {
		opts.TTL = 24 * time.Hour
	}
	if opts.LockTTL <= 0 {
		opts.LockTTL = 2 * time.Minute
	}
	if opts.WaitInterval <= 0 {
		opts.WaitInterval = 10 * time.Millisecond
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		values := md.Get("idempotency-key")
		key := ""
		if len(values) > 0 {
			key = values[0]
		}
		if key == "" && !opts.Required {
			return handler(ctx, req)
		}
		if key == "" {
			return nil, status.Error(codes.InvalidArgument, "missing idempotency-key")
		}
		request, ok := req.(proto.Message)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, "request does not implement proto.Message")
		}
		requestBytes, err := (proto.MarshalOptions{Deterministic: true}).Marshal(request)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "marshal idempotent request: %v", err)
		}
		principal, _ := auth.PrincipalFrom(ctx)
		if principal.UserID == "" {
			principal.UserID = "anonymous"
		}
		keyHash := sha256.Sum256([]byte(opts.Namespace + "\x00" + principal.UserID + "\x00" + info.FullMethod + "\x00" + key))
		storageKey := "rapidgo:grpc:idempotency:" + hex.EncodeToString(keyHash[:])
		fingerprintHash := sha256.Sum256(requestBytes)
		fingerprint := hex.EncodeToString(fingerprintHash[:])
		token := uuid.NewString()
		claimed, err := store.Claim(ctx, storageKey, token, fingerprint, opts.LockTTL)
		for err == nil && !claimed {
			cached, ok, loadErr := store.Load(ctx, storageKey)
			if loadErr != nil {
				return nil, status.Error(codes.Unavailable, "idempotency store failed")
			}
			if ok {
				return replayProto(cached, opts.NewResponse)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(opts.WaitInterval):
			}
			claimed, err = store.Claim(ctx, storageKey, token, fingerprint, opts.LockTTL)
		}
		if err != nil {
			if errors.Is(err, idempotency.ErrConflict) {
				return nil, status.Error(codes.AlreadyExists, "idempotency-key used with different request")
			}
			return nil, status.Error(codes.Unavailable, "idempotency store failed")
		}
		completed := false
		defer func() {
			if !completed {
				_ = store.Release(ctx, storageKey, token)
			}
		}()
		resp, err := handler(ctx, req)
		if err != nil {
			return nil, err
		}
		var responseBytes []byte
		if resp != nil {
			message, ok := resp.(proto.Message)
			if !ok {
				return nil, status.Error(codes.Internal, "response does not implement proto.Message")
			}
			responseBytes, err = (proto.MarshalOptions{Deterministic: true}).Marshal(message)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "marshal idempotent response: %v", err)
			}
		}
		stored, err := store.Complete(ctx, storageKey, token, idempotency.Response{Status: 200, Body: responseBytes}, opts.TTL)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "idempotency store failed")
		}
		if !stored {
			return nil, status.Error(codes.Aborted, "idempotency ownership expired")
		}
		completed = true
		return resp, nil
	}, nil
}

func replayProto(cached idempotency.Response, factory func() proto.Message) (any, error) {
	message := factory()
	if len(cached.Body) == 0 {
		return message, nil
	}
	if message == nil {
		return nil, status.Error(codes.InvalidArgument, "nil idempotent response factory result")
	}
	if err := proto.Unmarshal(cached.Body, message); err != nil {
		return nil, status.Errorf(codes.Internal, "unmarshal idempotent response: %v", err)
	}
	return message, nil
}
