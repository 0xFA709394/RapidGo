package orm_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/orm"
)

type counterRecord struct {
	ID    uint `gorm:"primaryKey"`
	Stock int64
	Views int64
}

func TestRepoAddToColumnConcurrent(t *testing.T) {
	repo := newRepoFor[counterRecord](t)
	ctx := context.Background()
	record := &counterRecord{}
	if err := repo.Create(ctx, record); err != nil {
		t.Fatal(err)
	}

	const writers = 30
	start := make(chan struct{})
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			delta := int64(2)
			column := "stock"
			if i >= 20 {
				delta = -1
				column = "views"
			}
			if err := repo.AddToColumn(ctx, record.ID, column, delta); err != nil {
				errs <- fmt.Errorf("writer %d: %w", i, err)
				return
			}
			errs <- nil
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.GetByID(ctx, record.ID)
	if err != nil || got.Stock != 40 || got.Views != -10 {
		t.Fatalf("record after concurrent updates = %#v, %v", got, err)
	}
}

func TestRepoAddToColumnValidatesInputAndExistence(t *testing.T) {
	repo := newRepoFor[counterRecord](t)
	ctx := context.Background()
	for _, tt := range []struct {
		column string
		delta  int64
	}{
		{column: "", delta: 1},
		{column: "stock + 1", delta: 1},
		{column: "stock; DROP TABLE counter_records", delta: 1},
		{column: "stock", delta: 0},
	} {
		if err := repo.AddToColumn(ctx, 1, tt.column, tt.delta); errorsx.From(err).Code != errorsx.CodeValidation {
			t.Fatalf("AddToColumn(%q, %d) error = %v", tt.column, tt.delta, err)
		}
	}
	if err := repo.AddToColumn(ctx, 99999, "stock", 1); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("missing record error = %v", err)
	}
}
