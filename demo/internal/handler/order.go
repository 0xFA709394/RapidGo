package handler

import (
	"strconv"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/orm"
	"gorm.io/gorm"

	"demo/internal/model"
)

// OrderHandler order CRUD。
type orderHandler struct {
	db *gorm.DB
}

// NewOrderHandler 创建处理器。
func NewOrderHandler(db *gorm.DB) *orderHandler {
	return &orderHandler{db: db}
}

// Register 注册路由（挂载在 /api/v1 分组下）。
func (h *orderHandler) Register(g *httpx.Group) {
	g.POST("/orders", h.Create)
	g.GET("/orders", h.List)
	g.GET("/orders/{id}", h.Get)
	g.PUT("/orders/{id}", h.Update)
	g.DELETE("/orders/{id}", h.Delete)
}

type orderReq struct {
	Title  string  `json:"title"`
	Amount float64 `json:"amount"`
	Status string  `json:"status"`
}

func (h *orderHandler) Create(c *httpx.Ctx) error {
	var req orderReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	m := model.Order{
		Title:  req.Title,
		Amount: req.Amount,
		Status: req.Status,
	}
	if err := h.db.Create(&m).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "create order failed")
	}
	return c.OK(m)
}

func (h *orderHandler) List(c *httpx.Ctx) error {
	page := c.QueryInt("page", 1)
	size := c.QueryInt("size", 20)

	var total int64
	q := h.db.Model(&model.Order{})
	if err := q.Count(&total).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "count order failed")
	}
	var list []model.Order
	if err := orm.Page(q, page, size).Order("id DESC").Find(&list).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "list order failed")
	}
	return c.PageOK(list, total)
}

func (h *orderHandler) Get(c *httpx.Ctx) error {
	id, _ := strconv.Atoi(c.Param("id"))
	var m model.Order
	if err := h.db.First(&m, id).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeNotFound, "order not found")
	}
	return c.OK(m)
}

func (h *orderHandler) Update(c *httpx.Ctx) error {
	id, _ := strconv.Atoi(c.Param("id"))
	var req orderReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	res := h.db.Model(&model.Order{}).Where("id = ?", id).Updates(map[string]any{
		"title":  req.Title,
		"amount": req.Amount,
		"status": req.Status,
	})
	if res.Error != nil {
		return errorsx.Wrap(res.Error, errorsx.CodeDB, "update order failed")
	}
	if res.RowsAffected == 0 {
		return errorsx.New(errorsx.CodeNotFound, "order not found")
	}
	return c.OK(nil)
}

func (h *orderHandler) Delete(c *httpx.Ctx) error {
	id, _ := strconv.Atoi(c.Param("id"))
	res := h.db.Delete(&model.Order{}, id)
	if res.Error != nil {
		return errorsx.Wrap(res.Error, errorsx.CodeDB, "delete order failed")
	}
	if res.RowsAffected == 0 {
		return errorsx.New(errorsx.CodeNotFound, "order not found")
	}
	return c.OK(nil)
}
