package storage

import (
	"context"
	"fmt"
	"os"
)

// HealthCheck 通过在存储根目录创建、写入并删除临时文件验证可写性。
func (l *Local) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp(l.root, ".rapidgo-health-*")
	if err != nil {
		return fmt.Errorf("storage: health check create: %w", err)
	}
	path := file.Name()
	defer func() { _ = os.Remove(path) }()
	if _, err := file.Write([]byte{0}); err != nil {
		_ = file.Close()
		return fmt.Errorf("storage: health check write: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("storage: health check close: %w", err)
	}
	return nil
}
