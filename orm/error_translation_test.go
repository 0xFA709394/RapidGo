package orm_test

import (
	"errors"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/orm"
)

type uniqueUser struct {
	ID    uint   `gorm:"primaryKey"`
	Email string `gorm:"uniqueIndex"`
}

func TestTranslateDuplicateKey(t *testing.T) {
	db, err := orm.Open(config.DB{Enabled: true, Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "db.sqlite"), AutoMigrate: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	db.AutoMigrate(&uniqueUser{})
	if err := db.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&uniqueUser{Email: "a@example.com"}).Error; err != nil {
		t.Fatal(err)
	}
	err = db.Create(&uniqueUser{Email: "a@example.com"}).Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("duplicate error = %v", err)
	}
}
