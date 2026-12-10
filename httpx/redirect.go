package httpx

import (
	"net/http"
	"strings"

	"github.com/rapidgo/rapidgo/errorsx"
)

// Redirect 返回 300、301、302、303、307 或 308 重定向响应。
// Location 支持相对路径或绝对 URL，不能为空或包含 CR/LF/NUL。
func (c *Ctx) Redirect(status int, location string) error {
	switch status {
	case http.StatusMultipleChoices, http.StatusMovedPermanently, http.StatusFound,
		http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return errorsx.New(errorsx.CodeBadRequest, "invalid redirect status")
	}
	if location == "" || strings.ContainsAny(location, "\r\n\x00") {
		return errorsx.New(errorsx.CodeBadRequest, "invalid redirect location")
	}
	http.Redirect(c.W, c.R, location, status)
	c.wrote = true
	return nil
}
