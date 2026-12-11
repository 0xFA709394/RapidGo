package mailer

import (
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"strings"
	texttemplate "text/template"
)

// Rendered 是模板渲染后的邮件内容。
type Rendered struct {
	Subject string
	Text    string
	HTML    string
}

// Renderer 把主题/文本/HTML 模板渲染为邮件内容，可安全并发使用。
// HTML 模板使用 html/template，自动转义不可信数据。
type Renderer struct {
	subject *texttemplate.Template
	text    *texttemplate.Template
	html    *template.Template
}

// NewRenderer 从模板字符串创建渲染器。subject 必填，text/html 至少一个；
// 模板缺少 map 键时返回错误（missingkey=error）。
func NewRenderer(subject, textBody, htmlBody string, funcs map[string]any) (*Renderer, error) {
	if strings.TrimSpace(subject) == "" {
		return nil, fmt.Errorf("mailer: subject template required")
	}
	if strings.TrimSpace(textBody) == "" && strings.TrimSpace(htmlBody) == "" {
		return nil, fmt.Errorf("mailer: text or html template required")
	}
	subjectTemplate, err := parseTextTemplate("subject", subject, funcs)
	if err != nil {
		return nil, err
	}
	renderer := &Renderer{subject: subjectTemplate}
	if textBody != "" {
		renderer.text, err = parseTextTemplate("text", textBody, funcs)
		if err != nil {
			return nil, err
		}
	}
	if htmlBody != "" {
		renderer.html, err = parseHTMLTemplate("html", htmlBody, funcs)
		if err != nil {
			return nil, err
		}
	}
	return renderer, nil
}

// NewRendererFromFS 从文件系统读取模板。空 bodyPath 表示该格式不启用。
func NewRendererFromFS(fsys fs.FS, subjectPath, textPath, htmlPath string, funcs map[string]any) (*Renderer, error) {
	if fsys == nil {
		return nil, fmt.Errorf("mailer: template filesystem required")
	}
	if strings.TrimSpace(subjectPath) == "" {
		return nil, fmt.Errorf("mailer: subject template path required")
	}
	subject, err := fs.ReadFile(fsys, subjectPath)
	if err != nil {
		return nil, fmt.Errorf("mailer: read subject template: %w", err)
	}
	var text, html []byte
	if textPath != "" {
		text, err = fs.ReadFile(fsys, textPath)
		if err != nil {
			return nil, fmt.Errorf("mailer: read text template: %w", err)
		}
	}
	if htmlPath != "" {
		html, err = fs.ReadFile(fsys, htmlPath)
		if err != nil {
			return nil, fmt.Errorf("mailer: read html template: %w", err)
		}
	}
	return NewRenderer(string(subject), string(text), string(html), funcs)
}

// NewRendererFromDir 从本地目录读取模板，空 bodyPath 表示该格式不启用。
func NewRendererFromDir(dir, subjectPath, textPath, htmlPath string, funcs map[string]any) (*Renderer, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("mailer: template directory required")
	}
	return NewRendererFromFS(os.DirFS(dir), subjectPath, textPath, htmlPath, funcs)
}

// Render 使用 data 渲染所有模板。
func (r *Renderer) Render(data any) (*Rendered, error) {
	if r == nil || r.subject == nil {
		return nil, fmt.Errorf("mailer: renderer not initialized")
	}
	subject, err := executeText(r.subject, data)
	if err != nil {
		return nil, fmt.Errorf("mailer: render subject: %w", err)
	}
	result := &Rendered{Subject: subject}
	if r.text != nil {
		result.Text, err = executeText(r.text, data)
		if err != nil {
			return nil, fmt.Errorf("mailer: render text: %w", err)
		}
	}
	if r.html != nil {
		var b strings.Builder
		if err := r.html.Execute(&b, data); err != nil {
			return nil, fmt.Errorf("mailer: render html: %w", err)
		}
		result.HTML = b.String()
	}
	return result, nil
}

// RenderMessage 渲染主题/正文并保留收件人、附件、Header 等字段。
func (r *Renderer) RenderMessage(message Message, data any) (Message, error) {
	rendered, err := r.Render(data)
	if err != nil {
		return Message{}, err
	}
	message.Subject = rendered.Subject
	message.Text = rendered.Text
	message.HTML = rendered.HTML
	return message, nil
}

// Send 渲染并发送邮件。
func (r *Renderer) Send(ctx context.Context, sender Sender, message Message, data any) error {
	if sender == nil {
		return fmt.Errorf("mailer: sender required")
	}
	rendered, err := r.RenderMessage(message, data)
	if err != nil {
		return err
	}
	return sender.Send(ctx, rendered)
}

func parseTextTemplate(name, source string, funcs map[string]any) (*texttemplate.Template, error) {
	tmpl, err := texttemplate.New(name).Option("missingkey=error").Funcs(texttemplate.FuncMap(cloneFuncs(funcs))).Parse(source)
	if err != nil {
		return nil, fmt.Errorf("mailer: parse %s template: %w", name, err)
	}
	return tmpl, nil
}

func parseHTMLTemplate(name, source string, funcs map[string]any) (*template.Template, error) {
	tmpl, err := template.New(name).Option("missingkey=error").Funcs(template.FuncMap(cloneFuncs(funcs))).Parse(source)
	if err != nil {
		return nil, fmt.Errorf("mailer: parse %s template: %w", name, err)
	}
	return tmpl, nil
}

func executeText(tmpl *texttemplate.Template, data any) (string, error) {
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

func cloneFuncs(funcs map[string]any) map[string]any {
	if len(funcs) == 0 {
		return nil
	}
	out := make(map[string]any, len(funcs))
	for name, fn := range funcs {
		out[name] = fn
	}
	return out
}
