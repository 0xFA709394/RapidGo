package handler

import (
	"strconv"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/orm"
	"gorm.io/gorm"

	"demo/internal/model"
)

// UserHandler 用户 CRUD（标准分层示例：复杂业务请下沉到 service 层）。
type UserHandler struct {
	db *gorm.DB
}

// NewUserHandler 创建处理器。
func NewUserHandler(db *gorm.DB) *UserHandler {
	return &UserHandler{db: db}
}

// Register 注册路由（挂载在 /api/v1 分组下）。
func (h *UserHandler) Register(g *httpx.Group) {
	g.POST("/users", h.Create)
	g.GET("/users", h.List)
	g.GET("/users/{id}", h.Get)
	g.PUT("/users/{id}", h.Update)
	g.DELETE("/users/{id}", h.Delete)
}

type userReq struct {
	Name  string `json:"name" validate:"required"`
	Email string `json:"email" validate:"omitempty,email"`
	Age   int    `json:"age" validate:"gte=0,lte=150"`
}

func (h *UserHandler) Create(c *httpx.Ctx) error {
	var req userReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	u := model.User{Name: req.Name, Email: req.Email, Age: req.Age}
	if err := h.db.Create(&u).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "create user failed")
	}
	return c.OK(u)
}

func (h *UserHandler) List(c *httpx.Ctx) error {
	page := c.QueryInt("page", 1)
	size := c.QueryInt("size", 20)

	var total int64
	q := h.db.Model(&model.User{})
	if name := c.Query("name"); name != "" {
		q = q.Where("name LIKE ?", "%"+name+"%")
	}
	if err := q.Count(&total).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "count users failed")
	}
	var users []model.User
	if err := orm.Page(q, page, size).Order("id DESC").Find(&users).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "list users failed")
	}
	return c.PageOK(users, total)
}

func (h *UserHandler) Get(c *httpx.Ctx) error {
	id, _ := strconv.Atoi(c.Param("id"))
	var u model.User
	if err := h.db.First(&u, id).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeNotFound, "user not found")
	}
	return c.OK(u)
}

func (h *UserHandler) Update(c *httpx.Ctx) error {
	id, _ := strconv.Atoi(c.Param("id"))
	var req userReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	res := h.db.Model(&model.User{}).Where("id = ?", id).
		Updates(map[string]any{"name": req.Name, "email": req.Email, "age": req.Age})
	if res.Error != nil {
		return errorsx.Wrap(res.Error, errorsx.CodeDB, "update user failed")
	}
	if res.RowsAffected == 0 {
		return errorsx.New(errorsx.CodeNotFound, "user not found")
	}
	return c.OK(nil)
}

func (h *UserHandler) Delete(c *httpx.Ctx) error {
	id, _ := strconv.Atoi(c.Param("id"))
	res := h.db.Delete(&model.User{}, id)
	if res.Error != nil {
		return errorsx.Wrap(res.Error, errorsx.CodeDB, "delete user failed")
	}
	if res.RowsAffected == 0 {
		return errorsx.New(errorsx.CodeNotFound, "user not found")
	}
	return c.OK(nil)
}
