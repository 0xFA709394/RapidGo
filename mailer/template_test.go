package mailer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type captureSender struct {
	mu   sync.Mutex
	msgs []Message
	err  error
}

func (s *captureSender) Send(_ context.Context, message Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.msgs = append(s.msgs, message)
	return nil
}

func TestRendererRenderAndSend(t *testing.T) {
	renderer, err := NewRenderer(
		"欢迎 {{.Name}}",
		"你好 {{.Name}}，验证码 {{.Code}}",
		"<p>你好 {{.Name}}</p><p>{{.Unsafe}}</p>",
		map[string]any{"upper": strings.ToUpper},
	)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]string{"Name": "Alice", "Code": "1234", "Unsafe": "<script>alert(1)</script>"}
	rendered, err := renderer.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Subject != "欢迎 Alice" || !strings.Contains(rendered.Text, "Alice") {
		t.Fatalf("rendered = %+v", rendered)
	}
	if !strings.Contains(rendered.HTML, "&lt;script&gt;") || strings.Contains(rendered.HTML, "<script>") {
		t.Fatalf("html not escaped: %s", rendered.HTML)
	}

	message := Message{
		To: []string{"user@example.com"}, Subject: "旧主题", Text: "旧正文",
		Attachments: []Attachment{{Filename: "a.txt", Data: []byte("x")}},
	}
	prepared, err := renderer.RenderMessage(message, data)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Subject != "欢迎 Alice" || prepared.To[0] != "user@example.com" ||
		len(prepared.Attachments) != 1 || !strings.Contains(prepared.HTML, "Alice") {
		t.Fatalf("prepared = %+v", prepared)
	}

	sender := &captureSender{}
	if err := renderer.Send(context.Background(), sender, message, data); err != nil {
		t.Fatal(err)
	}
	if len(sender.msgs) != 1 || sender.msgs[0].Subject != "欢迎 Alice" {
		t.Fatalf("sent = %+v", sender.msgs)
	}
	if err := renderer.Send(context.Background(), nil, message, data); err == nil {
		t.Fatal("nil sender should fail")
	}
}

func TestRendererCustomFunc(t *testing.T) {
	renderer, err := NewRenderer("{{upper .Name}}", "{{upper .Name}}", "", map[string]any{
		"upper": strings.ToUpper,
	})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := renderer.Render(map[string]string{"Name": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Subject != "ALICE" || rendered.Text != "ALICE" || rendered.HTML != "" {
		t.Fatalf("rendered = %+v", rendered)
	}
}

func TestRendererFromDirAndFS(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "subject.tmpl"), []byte("Hi {{.Name}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "text.tmpl"), []byte("Hello {{.Name}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	renderer, err := NewRendererFromDir(dir, "subject.tmpl", "text.tmpl", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := renderer.Render(map[string]string{"Name": "Bob"})
	if err != nil || rendered.Subject != "Hi Bob" || rendered.Text != "Hello Bob" {
		t.Fatalf("rendered = %+v, %v", rendered, err)
	}

	if _, err := NewRendererFromDir(dir, "missing.tmpl", "", "", nil); err == nil {
		t.Fatal("missing subject should fail")
	}
	if _, err := NewRendererFromDir("", "subject.tmpl", "", "", nil); err == nil {
		t.Fatal("empty dir should fail")
	}
}

func TestRendererValidationAndErrors(t *testing.T) {
	cases := []struct {
		subject, text, html string
	}{
		{"", "text", ""},
		{"subject", "", ""},
		{"{{", "text", ""},
		{"subject", "", "{{"},
	}
	for _, tc := range cases {
		if _, err := NewRenderer(tc.subject, tc.text, tc.html, nil); err == nil {
			t.Fatalf("case %+v should fail", tc)
		}
	}
	renderer, err := NewRenderer("subject", "{{.Missing}}", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renderer.Render(map[string]string{}); err == nil {
		t.Fatal("missing map key should fail")
	}
	var nilRenderer *Renderer
	if _, err := nilRenderer.Render(nil); err == nil {
		t.Fatal("nil renderer should fail")
	}
}

func TestRendererConcurrent(t *testing.T) {
	renderer, err := NewRenderer("Hi {{.Name}}", "Hello {{.Name}}", "<b>{{.Name}}</b>", nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if _, err := renderer.Render(map[string]string{"Name": "x"}); err != nil {
					t.Errorf("render: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
