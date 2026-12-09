package orm_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/orm"
)

func TestRepoSubtractColumn(t *testing.T) {
	repo := newRepoFor[counterRecord](t)
	ctx := context.Background()
	record := &counterRecord{Stock: 5}
	if err := repo.Create(ctx, record); err != nil {
		t.Fatal(err)
	}
	if err := repo.SubtractColumn(ctx, record.ID, "stock", 3); err != nil {
		t.Fatal(err)
	}
	if err := repo.SubtractColumn(ctx, record.ID, "stock", 3); !errors.Is(err, orm.ErrInsufficientAmount) {
		t.Fatalf("insufficient subtract error = %v", err)
	}
	got, err := repo.GetByID(ctx, record.ID)
	if err != nil || got.Stock != 2 {
		t.Fatalf("stock after insufficient subtract = %#v, %v", got, err)
	}
	if err := repo.SubtractColumn(ctx, 99999, "stock", 1); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("missing record error = %v", err)
	}
	for _, amount := range []int64{0, -1} {
		if err := repo.SubtractColumn(ctx, record.ID, "stock", amount); errorsx.From(err).Code != errorsx.CodeValidation {
			t.Fatalf("amount %d error = %v", amount, err)
		}
	}
	if err := repo.SubtractColumn(ctx, record.ID, "stock; DROP TABLE counter_records", 1); errorsx.From(err).Code != errorsx.CodeValidation {
		t.Fatalf("invalid column error = %v", err)
	}
}

func TestRepoSubtractColumnConcurrentNeverNegative(t *testing.T) {
	repo := newRepoFor[counterRecord](t)
	ctx := context.Background()
	record := &counterRecord{Stock: 10}
	if err := repo.Create(ctx, record); err != nil {
		t.Fatal(err)
	}
	const writers = 20
	start := make(chan struct{})
	var succeeded atomic.Int32
	var failed atomic.Int32
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := repo.SubtractColumn(ctx, record.ID, "stock", 1)
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, orm.ErrInsufficientAmount):
				failed.Add(1)
			default:
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if succeeded.Load() != 10 || failed.Load() != 10 {
		t.Fatalf("succeeded = %d, insufficient = %d", succeeded.Load(), failed.Load())
	}
	got, err := repo.GetByID(ctx, record.ID)
	if err != nil || got.Stock != 0 {
		t.Fatalf("final stock = %#v, %v", got, err)
	}
}
