package orm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/rapidgo/rapidgo/metrics"
)

// slogLogger 把 GORM 日志桥接到 slog：错误与慢查询可观测，
// 普通 SQL 追踪仅在 debug 级别输出。
type slogLogger struct {
	l      *slog.Logger
	slow   time.Duration
	metric atomic.Pointer[metrics.Metrics]
}

func newSlogLogger(l *slog.Logger, slow time.Duration) *slogLogger {
	if l == nil {
		l = slog.Default()
	}
	if slow <= 0 {
		slow = 200 * time.Millisecond
	}
	return &slogLogger{l: l, slow: slow}
}

func dbErrorKind(err error) string {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return "not_found"
	case errors.Is(err, gorm.ErrDuplicatedKey):
		return "duplicate"
	case errors.Is(err, gorm.ErrForeignKeyViolated):
		return "foreign_key"
	case errors.Is(err, gorm.ErrInvalidData):
		return "invalid_data"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "other"
	}
}

func (s *slogLogger) setMetrics(m *metrics.Metrics) { s.metric.Store(m) }

func (s *slogLogger) LogMode(gormlogger.LogLevel) gormlogger.Interface { return s }

func (s *slogLogger) Info(_ context.Context, format string, args ...any) {
	s.l.Info(fmt.Sprintf(format, args...))
}

func (s *slogLogger) Warn(_ context.Context, format string, args ...any) {
	s.l.Warn(fmt.Sprintf(format, args...))
}

func (s *slogLogger) Error(_ context.Context, format string, args ...any) {
	s.l.Error(fmt.Sprintf(format, args...))
}

func (s *slogLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	sql, rows := fc()
	sql = RedactSQL(sql)
	elapsed := time.Since(begin)
	slow := s.slow > 0 && elapsed > s.slow
	if m := s.metric.Load(); m != nil {
		m.RecordDBQuery(elapsed, slow, err)
		if err != nil {
			m.RecordDBError(dbErrorKind(err))
		}
	}
	switch {
	case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
		s.l.Error("db error", "sql", sql, "cost_ms", elapsed.Milliseconds(), "rows", rows, "err", RedactSQL(err.Error()))
	case s.slow > 0 && elapsed > s.slow:
		s.l.Warn("slow query", "sql", sql, "cost_ms", elapsed.Milliseconds(), "rows", rows)
	default:
		s.l.Debug("sql", "sql", sql, "cost_ms", elapsed.Milliseconds(), "rows", rows)
	}
}
