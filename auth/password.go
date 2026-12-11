package auth

import (
	"errors"
	"fmt"

	"github.com/rapidgo/rapidgo/internal/bcrypt"
)

var (
	// ErrPasswordEmpty 表示不允许对空密码生成哈希。
	ErrPasswordEmpty = errors.New("auth: password is empty")
	// ErrPasswordTooLong 表示密码超过 bcrypt 的 72 字节限制。
	ErrPasswordTooLong = errors.New("auth: password exceeds 72 bytes")
	// ErrPasswordMismatch 表示密码与哈希不匹配。
	ErrPasswordMismatch = errors.New("auth: password mismatch")
)

// HashPassword 使用 bcrypt.DefaultCost 生成密码哈希。
func HashPassword(password string) (string, error) {
	return HashPasswordWithCost(password, bcrypt.DefaultCost)
}

// HashPasswordWithCost 使用指定 bcrypt 成本生成哈希。密码按 UTF-8 字节计算不得超过 72 字节。
func HashPasswordWithCost(password string, cost int) (string, error) {
	if password == "" {
		return "", ErrPasswordEmpty
	}
	if len(password) > 72 {
		return "", ErrPasswordTooLong
	}
	if cost < bcrypt.MinCost || cost > bcrypt.MaxCost {
		return "", fmt.Errorf("auth: invalid bcrypt cost %d", cost)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", fmt.Errorf("auth: hash password: %w", err)
	}
	return string(hash), nil
}

// ComparePassword 比较 bcrypt 哈希与明文密码。密码不匹配返回 ErrPasswordMismatch，
// 哈希格式损坏返回其他错误；两种情况都不应向登录用户暴露具体原因。
func ComparePassword(hash, password string) error {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return ErrPasswordMismatch
	}
	if err != nil {
		return fmt.Errorf("auth: invalid password hash: %w", err)
	}
	return nil
}

// PasswordNeedsRehash 检查哈希成本是否低于目标成本，用于登录成功后透明升级旧哈希。
// 高于目标成本的哈希不需要降级重算。
func PasswordNeedsRehash(hash string, targetCost int) (bool, error) {
	if targetCost < bcrypt.MinCost || targetCost > bcrypt.MaxCost {
		return false, fmt.Errorf("auth: invalid bcrypt cost %d", targetCost)
	}
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		return false, fmt.Errorf("auth: invalid password hash: %w", err)
	}
	return cost < targetCost, nil
}
