package model

import (
	"time"

	"gorm.io/gorm"
)

// User 用户实体（CRUD 示例）。
type User struct {
	ID        uint           `json:"id" gorm:"primaryKey"`
	Name      string         `json:"name" gorm:"size:64;not null"`
	Email     string         `json:"email" gorm:"size:128;index"`
	Age       int            `json:"age" gorm:"default:0"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`
}
