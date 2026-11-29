package model

import (
	"time"

	"gorm.io/gorm"
)

// Order 实体。
type Order struct {
	ID        uint           `json:"id" gorm:"primaryKey"`
	Title     string         `json:"title" gorm:"column:title"`
	Amount    float64        `json:"amount" gorm:"column:amount"`
	Status    string         `json:"status" gorm:"column:status"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`
}
