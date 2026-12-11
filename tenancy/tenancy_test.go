package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx"
)

type tenancyOrder struct {
	ID       uint   `gorm:"primaryKey"`
	TenantID string `gorm:"column:tenant_id"`
	Name     string
}

func (tenancyOrder) TableName() string { return "tenancy_orders" }

type tenancyGlobal struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

func (tenancyGlobal) TableName() string { return "tenancy_globals" }

func setupDB(t *testing.T, tables ...string) *gorm.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tenancy.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tenancyOrder{}, &tenancyGlobal{}); err != nil {
		t.Fatal(err)
	}
	if len(tables) > 0 {
		plugin, err := NewPlugin("tenant_id", tables...)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Use(plugin); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestTenantContext(t *testing.T) {
	ctx := WithTenant(context.Background(), "  t1 ")
	if id, ok := TenantID(ctx); !ok || id != "t1" {
		t.Fatalf("tenant = %q %v", id, ok)
	}
	if _, err := Require(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := TenantID(context.Background()); ok {
		t.Fatal("empty context should have no tenant")
	}
	if _, err := Require(context.Background()); !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("require = %v", err)
	}
	system := WithSystem(ctx)
	if !IsSystem(system) {
		t.Fatal("system flag missing")
	}
	if _, ok := TenantID(system); ok {
		t.Fatal("system context should not expose tenant")
	}
	if id, ok := TenantID(WithTenant(context.Background(), "")); ok || id != "" {
		t.Fatal("empty tenant should be unset")
	}
}

func TestCreateScopeUpdateDelete(t *testing.T) {
	db := setupDB(t, "tenancy_orders")
	ctxA := WithTenant(context.Background(), "a")
	ctxB := WithTenant(context.Background(), "b")

	a1 := tenancyOrder{Name: "a1"}
	if err := db.WithContext(ctxA).Create(&a1).Error; err != nil {
		t.Fatal(err)
	}
	if a1.TenantID != "a" {
		t.Fatalf("tenant = %q", a1.TenantID)
	}
	b1 := tenancyOrder{Name: "b1", TenantID: "evil"}
	if err := db.WithContext(ctxB).Create(&b1).Error; err != nil {
		t.Fatal(err)
	}
	if b1.TenantID != "b" {
		t.Fatalf("explicit tenant not overridden: %q", b1.TenantID)
	}

	var listA []tenancyOrder
	if err := db.WithContext(ctxA).Find(&listA).Error; err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || listA[0].ID != a1.ID {
		t.Fatalf("tenant a list = %+v", listA)
	}
	var count int64
	if err := db.WithContext(ctxB).Model(&tenancyOrder{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("count b = %d, %v", count, err)
	}

	// 跨租户读取/更新/删除必须失败或影响 0 行。
	var leaked tenancyOrder
	if err := db.WithContext(ctxB).First(&leaked, a1.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("cross tenant read = %v", err)
	}
	res := db.WithContext(ctxB).Model(&tenancyOrder{}).Where("id = ?", a1.ID).Update("name", "hacked")
	if res.Error != nil || res.RowsAffected != 0 {
		t.Fatalf("cross tenant update = %v rows=%d", res.Error, res.RowsAffected)
	}
	res = db.WithContext(ctxB).Delete(&tenancyOrder{}, a1.ID)
	if res.Error != nil || res.RowsAffected != 0 {
		t.Fatalf("cross tenant delete = %v rows=%d", res.Error, res.RowsAffected)
	}
	if err := db.WithContext(ctxA).First(&leaked, a1.ID).Error; err != nil || leaked.Name != "a1" {
		t.Fatalf("a1 changed: %+v, %v", leaked, err)
	}

	// 当前租户更新正常。
	res = db.WithContext(ctxA).Model(&tenancyOrder{}).Where("id = ?", a1.ID).Update("name", "a1-updated")
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("own update = %v rows=%d", res.Error, res.RowsAffected)
	}
	// 即使显式更新 tenant_id，也不能把记录搬到其他租户。
	res = db.WithContext(ctxA).Model(&tenancyOrder{}).Where("id = ?", a1.ID).Update("tenant_id", "b")
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("tenant update = %v rows=%d", res.Error, res.RowsAffected)
	}
	var moved tenancyOrder
	if err := db.WithContext(ctxA).First(&moved, a1.ID).Error; err != nil || moved.TenantID != "a" {
		t.Fatalf("tenant changed: %+v, %v", moved, err)
	}
	if err := db.WithContext(ctxB).First(&moved, a1.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("row moved to tenant b: %v", err)
	}
}

func TestMissingTenant(t *testing.T) {
	db := setupDB(t, "tenancy_orders")
	ctx := context.Background()
	if err := db.WithContext(ctx).Create(&tenancyOrder{Name: "x"}).Error; !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("create without tenant = %v", err)
	}
	var list []tenancyOrder
	if err := db.WithContext(ctx).Find(&list).Error; !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("query without tenant = %v", err)
	}
	if err := db.WithContext(ctx).Model(&tenancyOrder{}).Where("id = ?", 1).Update("name", "x").Error; !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("update without tenant = %v", err)
	}
	if err := db.WithContext(ctx).Delete(&tenancyOrder{}, 1).Error; !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("delete without tenant = %v", err)
	}
}

func TestSystemContextBypass(t *testing.T) {
	db := setupDB(t, "tenancy_orders")
	ctxA := WithTenant(context.Background(), "a")
	ctxB := WithTenant(context.Background(), "b")
	_ = db.WithContext(ctxA).Create(&tenancyOrder{Name: "a"}).Error
	_ = db.WithContext(ctxB).Create(&tenancyOrder{Name: "b"}).Error

	var all []tenancyOrder
	system := WithSystem(context.Background())
	if err := db.WithContext(system).Find(&all).Error; err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("system list = %+v", all)
	}
	// 系统上下文不自动写入租户，由调用方显式指定。
	row := tenancyOrder{Name: "sys", TenantID: "system"}
	if err := db.WithContext(system).Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.TenantID != "system" {
		t.Fatalf("system tenant = %q", row.TenantID)
	}
}

func TestUnregisteredTable(t *testing.T) {
	db := setupDB(t, "tenancy_orders")
	if err := db.WithContext(context.Background()).Create(&tenancyGlobal{Name: "g"}).Error; err != nil {
		t.Fatal(err)
	}
	var globals []tenancyGlobal
	if err := db.WithContext(context.Background()).Find(&globals).Error; err != nil || len(globals) != 1 {
		t.Fatalf("globals = %+v, %v", globals, err)
	}
}

func TestMapCreate(t *testing.T) {
	db := setupDB(t, "tenancy_orders")
	ctxA := WithTenant(context.Background(), "a")
	if err := db.WithContext(ctxA).Table("tenancy_orders").Create(map[string]any{"name": "map-row"}).Error; err != nil {
		t.Fatal(err)
	}
	var rows []tenancyOrder
	if err := db.WithContext(ctxA).Where("name = ?", "map-row").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].TenantID != "a" {
		t.Fatalf("map rows = %+v", rows)
	}
	var other []tenancyOrder
	if err := db.WithContext(WithTenant(context.Background(), "b")).Find(&other).Error; err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("leaked rows = %+v", other)
	}
}

func TestMissingTenantColumn(t *testing.T) {
	db := setupDB(t)
	plugin, err := NewPlugin("tenant_id", "tenancy_globals")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Use(plugin); err != nil {
		t.Fatal(err)
	}
	err = db.WithContext(WithTenant(context.Background(), "a")).Create(&tenancyGlobal{Name: "x"}).Error
	if !errors.Is(err, ErrMissingTenantField) {
		t.Fatalf("missing column = %v", err)
	}
}

func TestPluginValidation(t *testing.T) {
	for _, tc := range []struct {
		column string
		tables []string
	}{
		{"", []string{"t"}},
		{"bad column", []string{"t"}},
		{"tenant_id", nil},
		{"tenant_id", []string{" "}},
	} {
		if _, err := NewPlugin(tc.column, tc.tables...); !errors.Is(err, ErrInvalidPlugin) {
			t.Fatalf("case %+v error = %v", tc, err)
		}
	}
	plugin, err := NewPlugin("tenant_id", "t1", "t2", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if plugin.Name() != "rapidgo:tenancy" {
		t.Fatalf("name = %q", plugin.Name())
	}
}

func TestHTTPMiddleware(t *testing.T) {
	db := setupDB(t, "tenancy_orders")
	_ = db.WithContext(WithTenant(context.Background(), "a")).Create(&tenancyOrder{Name: "a"}).Error
	_ = db.WithContext(WithTenant(context.Background(), "b")).Create(&tenancyOrder{Name: "b"}).Error

	router := httpx.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal := auth.Principal{UserID: "u1", TenantID: "a"}
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), principal)))
		})
	})
	router.Use(Middleware())
	router.GET("/orders", func(c *httpx.Ctx) error {
		var rows []tenancyOrder
		if err := db.WithContext(c.R.Context()).Find(&rows).Error; err != nil {
			return err
		}
		return c.OK(rows)
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data []tenancyOrder `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data) != 1 || envelope.Data[0].Name != "a" || envelope.Data[0].TenantID != "a" {
		t.Fatalf("data = %+v", envelope.Data)
	}
}
