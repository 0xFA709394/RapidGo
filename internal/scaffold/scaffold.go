// Package scaffold 提供工程脚手架与代码生成：go:embed 嵌入项目模板，
// 支持变量渲染（.tmpl 后缀文件）与原样拷贝（其余文件）。
package scaffold

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/rapidgo/rapidgo/metrics"
)

//go:embed templates/project templates/crud templates/migration
var templatesFS embed.FS

// ProjectData 工程模板渲染数据。
type ProjectData struct {
	Name         string // 项目名（目录名）
	Module       string // go module 路径
	Framework    string // 框架 import 路径
	FrameworkRel string // replace 指令的目标路径（空则不生成 replace）
	GoVersion    string // go 指令版本
}

// CreateProject 在 dir 下渲染生成完整工程。
func CreateProject(dir string, data ProjectData) error {
	root := "templates/project"
	return fs.WalkDir(templatesFS, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		content, err := templatesFS.ReadFile(path)
		if err != nil {
			return err
		}
		outName := rel
		var out []byte
		if strings.HasSuffix(rel, ".tmpl") {
			outName = strings.TrimSuffix(rel, ".tmpl")
			out, err = render(string(content), data)
			if err != nil {
				return fmt.Errorf("render %s: %w", rel, err)
			}
		} else {
			out = content
		}
		// gitignore.tmpl -> .gitignore 之类的重命名（去 .tmpl 前缀点）
		outName = strings.TrimPrefix(outName, "gitignore.")
		if outName == "gitignore" {
			outName = ".gitignore"
		}
		target := filepath.Join(dir, outName)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, out, 0o644)
	})
}

// render 渲染模板文本。
func render(text string, data any) ([]byte, error) {
	t, err := template.New("t").Funcs(template.FuncMap{
		"metricNS": metrics.SanitizeNamespace,
	}).Parse(text)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	if err := t.Execute(&sb, data); err != nil {
		return nil, err
	}
	return []byte(sb.String()), nil
}

// ---- CRUD 代码生成 ----

// FieldSpec 单个字段定义。
type FieldSpec struct {
	Name   string // Go 字段名（首字母大写）
	Column string // 数据库列名（snake_case）
	Type   string // Go 类型
	Tag    string // gorm/validate 附加标签
}

var (
	typeMap = map[string]string{
		"string": "string",
		"text":   "string",
		"int":    "int",
		"int64":  "int64",
		"float":  "float64",
		"bool":   "bool",
		"time":   "time.Time",
	}
	needsTimeImport = map[string]bool{"time": true}
)

// ParseFields 解析 "name:string,age:int" 字段描述。
func ParseFields(spec string) ([]FieldSpec, error) {
	var out []FieldSpec
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("invalid field %q (want name:type)", part)
		}
		name, typ := kv[0], kv[1]
		goType, ok := typeMap[typ]
		if !ok {
			return nil, fmt.Errorf("unsupported type %q in %q (string|text|int|int64|float|bool|time)", typ, part)
		}
		out = append(out, FieldSpec{
			Name:   capitalize(name),
			Column: toSnake(name),
			Type:   goType,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no fields given")
	}
	return out, nil
}

// CrudData CRUD 模板渲染数据。
type CrudData struct {
	Name      string // 实体名（User）
	NameLower string // 小驼峰（user）
	Table     string // 表名（users）
	Module    string
	Framework string
	Fields    []FieldSpec
	HasTime   bool
	HasSearch bool
}

// RenderCrud 生成 model/handler 文件内容映射（相对项目根的路径 -> 内容）。
func RenderCrud(data CrudData) (map[string][]byte, string, error) {
	data.HasTime = false
	data.HasSearch = false
	for _, f := range data.Fields {
		if f.Type == "time.Time" {
			data.HasTime = true
		}
		if f.Type == "string" {
			data.HasSearch = true
		}
	}
	files := map[string][]byte{}

	modelTmpl := mustTemplate("templates/crud/model.go.tmpl")
	handlerTmpl := mustTemplate("templates/crud/handler.go.tmpl")

	snake := toSnake(data.Name)
	modelPath := fmt.Sprintf("internal/model/%s.go", snake)
	handlerPath := fmt.Sprintf("internal/handler/%s.go", snake)

	var sb strings.Builder
	if err := modelTmpl.Execute(&sb, data); err != nil {
		return nil, "", err
	}
	files[modelPath] = []byte(sb.String())
	sb.Reset()
	if err := handlerTmpl.Execute(&sb, data); err != nil {
		return nil, "", err
	}
	files[handlerPath] = []byte(sb.String())

	// 路由注册片段（由 CLI 插入 router.go 的标记处）
	registration := fmt.Sprintf(`	// %s CRUD
	handler.New%sHandler(deps.DB).Register(api)
`, data.NameLower, data.Name)
	return files, registration, nil
}

// InsertRouterRegistration 将注册片段插入 router.go 中标记行之后。
func InsertRouterRegistration(routerFile string, snippet string) (string, bool, error) {
	content, err := os.ReadFile(routerFile)
	if err != nil {
		return "", false, err
	}
	src := string(content)
	if strings.Contains(src, snippet) {
		return src, false, nil // 已存在
	}
	marker := "// ---- gen crud registration marker ----"
	idx := strings.Index(src, marker)
	if idx < 0 {
		return src, false, fmt.Errorf("marker %q not found in %s", marker, routerFile)
	}
	insertAt := idx + len(marker)
	out := src[:insertAt] + "\n" + snippet + src[insertAt:]
	return out, true, nil
}

// RouterMarker 路由文件中的插入标记。
const RouterMarker = "// ---- gen crud registration marker ----"

// InsertAutoMigrate 将模型登记插入 cmd/server/main.go 的 db.AutoMigrate(...) 块内。
// 已存在时返回 changed=false（幂等）。
func InsertAutoMigrate(mainFile, goTypeName string) (string, bool, error) {
	content, err := os.ReadFile(mainFile)
	if err != nil {
		return "", false, err
	}
	src := string(content)
	entry := "&model." + goTypeName + "{},"
	if strings.Contains(src, entry) {
		return src, false, nil // 已登记
	}
	idx := strings.Index(src, "db.AutoMigrate(")
	if idx < 0 {
		return src, false, fmt.Errorf("db.AutoMigrate not found in %s", mainFile)
	}
	nl := strings.Index(src[idx:], "\n")
	if nl < 0 {
		return src, false, fmt.Errorf("malformed AutoMigrate block in %s", mainFile)
	}
	insertAt := idx + nl + 1
	out := src[:insertAt] + "\t\t" + entry + "\n" + src[insertAt:]
	return out, true, nil
}

func mustTemplate(path string) *template.Template {
	content, err := templatesFS.ReadFile(path)
	if err != nil {
		panic(err)
	}
	t, err := template.New(filepath.Base(path)).Parse(string(content))
	if err != nil {
		panic(err)
	}
	return t
}

// ---- 命名工具 ----

var (
	snakeRe = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	camelRe = regexp.MustCompile(`[-_](\w)`)
)

func toSnake(s string) string {
	s = snakeRe.ReplaceAllString(s, "${1}_${2}")
	return strings.ToLower(s)
}

func toCamel(s string) string {
	s = strings.ToLower(s)
	s = camelRe.ReplaceAllString(s, strings.ToUpper("$1"))
	return s
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	s = toCamel(s)
	return strings.ToUpper(s[:1]) + s[1:]
}
