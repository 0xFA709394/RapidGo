package httpx

import (
	"net/http"
	"strings"

	"github.com/rapidgo/rapidgo/errorsx"
)

// Created 返回 201 统一成功响应；location 非空时同时写入 Location Header。
func (c *Ctx) Created(location string, data any) error {
	if strings.ContainsAny(location, "\r\n\x00") {
		return errorsx.New(errorsx.CodeBadRequest, "invalid resource location")
	}
	if location != "" {
		c.W.Header().Set("Location", location)
	}
	return WriteEnvelope(c.W, http.StatusCreated, errorsx.CodeOK, "ok", data, &c.wrote)
}

// Accepted 返回 202 统一成功响应，适合已接受但仍在异步处理的任务。
func (c *Ctx) Accepted(data any) error {
	return WriteEnvelope(c.W, http.StatusAccepted, errorsx.CodeOK, "ok", data, &c.wrote)
}

// NoContent 返回无响应体的 204。
func (c *Ctx) NoContent() error {
	c.W.WriteHeader(http.StatusNoContent)
	c.wrote = true
	return nil
}
