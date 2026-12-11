package openapi

import (
	"html/template"
	"net/http"
	"strings"
)

// DocsOptions 配置 Swagger UI 页面。
type DocsOptions struct {
	Title         string
	SpecURL       string
	SwaggerJSURL  string
	SwaggerCSSURL string
}

const (
	defaultSwaggerJS  = "https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"
	defaultSwaggerCSS = "https://unpkg.com/swagger-ui-dist@5/swagger-ui.css"
)

// DocsHandler 返回 Swagger UI 页面。默认从 unpkg CDN 加载前端资源，
// 内网离线部署时通过 DocsOptions 指向本地静态资源即可。
func (b *Builder) DocsHandler(opts DocsOptions) http.Handler {
	if strings.TrimSpace(opts.Title) == "" {
		opts.Title = b.cfg.Title
	}
	if strings.TrimSpace(opts.SpecURL) == "" {
		opts.SpecURL = DefaultSpecPath
	}
	if strings.TrimSpace(opts.SwaggerJSURL) == "" {
		opts.SwaggerJSURL = defaultSwaggerJS
	}
	if strings.TrimSpace(opts.SwaggerCSSURL) == "" {
		opts.SwaggerCSSURL = defaultSwaggerCSS
	}
	page := template.Must(template.New("docs").Parse(docsTemplate))
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if req.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if err := page.Execute(w, opts); err != nil {
			http.Error(w, "openapi: render docs failed", http.StatusInternalServerError)
		}
	})
}

const docsTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}} · API Docs</title>
  <link rel="stylesheet" href="{{.SwaggerCSSURL}}">
  <style>
    html { box-sizing: border-box; overflow-y: scroll; }
    *, *::before, *::after { box-sizing: inherit; }
    body { margin: 0; background: #fafafa; }
    .topbar { display: none; }
    #spec-link { position: fixed; right: 16px; bottom: 16px; z-index: 10;
      font: 12px/1.5 -apple-system, "Segoe UI", sans-serif; color: #555;
      background: #fff; border: 1px solid #ddd; border-radius: 4px; padding: 6px 10px; }
  </style>
</head>
<body>
  <div id="swagger-ui"></div>
  <a id="spec-link" href="{{.SpecURL}}">OpenAPI JSON</a>
  <script src="{{.SwaggerJSURL}}"></script>
  <script>
    window.addEventListener('load', function () {
      if (!window.SwaggerUIBundle) {
        document.getElementById('swagger-ui').innerHTML =
          '<p style="padding:24px;font-family:sans-serif">Swagger UI 资源加载失败，' +
          '请检查网络或在 DocsOptions 中配置本地静态资源；也可直接访问 <a href="' +
          '{{.SpecURL}}">OpenAPI JSON</a>。</p>';
        return;
      }
      window.SwaggerUIBundle({
        url: '{{.SpecURL}}',
        dom_id: '#swagger-ui',
        deepLinking: true,
        displayRequestDuration: true,
        tryItOutEnabled: true,
        persistAuthorization: true,
        presets: [window.SwaggerUIBundle.presets.apis],
        layout: 'BaseLayout'
      });
    });
  </script>
</body>
</html>
`
