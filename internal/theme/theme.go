// internal/theme/theme.go
package theme

import (
	"embed"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"dulizhan/internal/content"
	"dulizhan/internal/i18n"
	"dulizhan/internal/seo"
)

//go:embed base.html
var baseFS embed.FS

var baseHTML string

func init() {
	b, _ := baseFS.ReadFile("base.html")
	baseHTML = string(b)
}

type SiteInfo struct {
	Name        string
	URL         string
	Description string
}

// ContactInfo 悬浮联系条所需数据（来自 RuntimeConfig 快照，空值即隐藏入口）。
// Href/URL 字段用 template.URL：其协议已在 runtime 层按白名单校验（tel:/mailto:/https），
// 显式标记可避免 html/template 将 tel:/mailto: 误判为不安全并替换为 #ZgotmplZ。
type ContactInfo struct {
	Phone        string
	PhoneHref    template.URL
	PhoneEnabled bool
	Email        string
	EmailHref    template.URL
	EmailEnabled bool
	WhatsAppURL  template.URL
	WhatsAppEn   bool
	WechatQR     string
	WechatQREn   bool
	Address      string
	CompanyName  string
}

// MenuItem 渲染就绪的导航项。
type MenuItem struct {
	Label    string     `json:"label"`
	URL      string     `json:"url"`
	Children []MenuItem `json:"children,omitempty"`
}

// Menu 一个具名菜单（如主导航 main / 页脚 footer）。
type Menu struct {
	Name  string     `json:"name"`
	Items []MenuItem `json:"items"`
}

// CategoryInfo 子分类导航项。
type CategoryInfo struct {
	Position    int    `json:"position,omitempty"`
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
	Cover       string `json:"cover,omitempty"`
}

type Data struct {
	Blocks          map[string]content.Entry
	ProductOverview bool
	CategoryTrail   []CategoryInfo
	Site            SiteInfo
	Contact         ContactInfo
	Lang            string
	Langs           []i18n.Lang
	Entry           *content.Entry
	Items           []content.Entry
	Total           int
	Page            int
	PerPage         int
	TypeName        string
	// BasePath 列表页的分页基路径（不含语言前缀），如 "/article"、"/category/products/chopper"。
	// pagerURL 据此生成 /<BasePath>/page/N；为空时回退 "/" + TypeName（兼容旧行为）。
	BasePath string
	Meta     seo.Meta
	Menus    []Menu `json:"menus"`

	// CategoryDescription 分类页顶部的系列简介（分类归档页用，按语言取 description/description_en）。
	CategoryDescription string          `json:"category_description"`
	EntryCategory       string          `json:"entry_category"`
	SubCategories       []CategoryInfo  `json:"sub_categories"`
	EntryCategoryURL    string          `json:"entry_category_url"`
	Products            []content.Entry `json:"products"` // 首页产品中心（分类聚合）
	// ProductCategories 首页产品中心展示的品类卡片（顶级产品分类的子分类，按分类顺序）。
	ProductCategories []CategoryInfo `json:"product_categories"`
	// IndustryCategories 首页「您的行业」卡片：行业分类的子分类，封面取自该分类下
	// 已发布文章的 cover 字段，后台换图后前台自动跟随，无需改模板。
	IndustryCategories []CategoryInfo  `json:"industry_categories"`
	News               []content.Entry `json:"news"` // 首页新闻动态（分类聚合）
}

type Config struct {
	PageBlocks map[string]string `yaml:"page_blocks"`
	Name       string            `yaml:"name"`
	Version    string            `yaml:"version"`
	Templates  map[string]string `yaml:"templates"`
	Partials   []string          `yaml:"partials"`
	TypeMap    map[string]string `yaml:"type_map"`
	Fields     []string          `yaml:"fields"`
	Locales    map[string]string `yaml:"locales"`
}

type Theme struct {
	PageBlocks map[string]string
	Name       string
	Version    string
	Dir        string
	Templates  map[string]string
	Partials   []string
	TypeMap    map[string]string
	Locales    map[string]map[string]string
	reg        *i18n.Registry
	funcs      template.FuncMap
	cache      map[string]*template.Template
	mu         sync.Mutex
	signature  string
	checkedAt  time.Time
	watch      []string
	// entryCatURL 由 server 注入，把 entry 解析为其分类归档 URL；nil 时模板回退详情页。
	entryCatURL func(lang string, e content.Entry) string
}

type Loader struct {
	ThemesDir   string
	reg         *i18n.Registry
	cache       map[string]*Theme
	mu          sync.Mutex
	debug       bool
	entryCatURL func(lang string, e content.Entry) string
}

func NewLoader(themesDir string, reg *i18n.Registry, debug ...bool) *Loader {
	d := false
	if len(debug) > 0 {
		d = debug[0]
	}
	return &Loader{ThemesDir: themesDir, reg: reg, cache: map[string]*Theme{}, debug: d}
}

// SetEntryCategoryURL 注入分类归档 URL 解析器，之后 Load 的主题共享该解析器。
func (l *Loader) SetEntryCategoryURL(fn func(lang string, e content.Entry) string) {
	l.mu.Lock()
	l.entryCatURL = fn
	l.mu.Unlock()
}

func (l *Loader) Get(name string) (*Theme, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if th := l.cache[name]; th != nil {
		if !l.debug && time.Since(th.checkedAt) < time.Second {
			return th, nil
		}
		th.checkedAt = time.Now()
		if fileSignature(th.watch) == th.signature {
			return th, nil
		}
		next, err := l.load(name)
		if err != nil {
			slog.Warn("主题更新失败，继续使用上一版本", "theme", name, "error", err)
			return th, nil
		}
		return next, nil
	}
	return l.load(name)
}

// 仅检查配置和它实际引用的文件，不遍历图片等静态资源。
func fileSignature(paths []string) string {
	var s strings.Builder
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(&s, "%d:%d;", st.ModTime().UnixNano(), st.Size())
		} else {
			s.WriteString("missing;")
		}
	}
	return s.String()
}

func (l *Loader) Load(name string) (*Theme, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.load(name)
}

func (l *Loader) load(name string) (*Theme, error) {
	dir := filepath.Join(l.ThemesDir, name)
	data, err := os.ReadFile(filepath.Join(dir, "theme.yaml"))
	if err != nil {
		return nil, fmt.Errorf("读取主题 %q 配置: %w", name, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析主题 %q 配置: %w", name, err)
	}
	th := &Theme{
		Name:       name,
		PageBlocks: cfg.PageBlocks,
		Version:    cfg.Version,
		Dir:        dir,
		Templates:  cfg.Templates,
		Partials:   cfg.Partials,
		TypeMap:    cfg.TypeMap,
		Locales:    map[string]map[string]string{},
		cache:      map[string]*template.Template{},
	}
	for lang, locPath := range cfg.Locales {
		loc := map[string]string{}
		raw, err := os.ReadFile(filepath.Join(dir, locPath))
		if err != nil {
			return nil, fmt.Errorf("读取主题语言包 %q: %w", lang, err)
		}
		if err := yaml.Unmarshal(raw, &loc); err != nil {
			return nil, fmt.Errorf("解析主题语言包 %q: %w", lang, err)
		}
		th.Locales[lang] = loc
	}
	th.entryCatURL = l.entryCatURL
	th.reg = l.reg
	th.funcs = th.buildFuncs()
	th.watch = []string{filepath.Join(dir, "theme.yaml")}
	for _, p := range cfg.Locales {
		th.watch = append(th.watch, filepath.Join(dir, p))
	}
	for _, p := range cfg.Partials {
		th.watch = append(th.watch, filepath.Join(dir, p))
	}
	for _, p := range cfg.Templates {
		th.watch = append(th.watch, filepath.Join(dir, p))
	}
	th.signature = fileSignature(th.watch)
	th.checkedAt = time.Now()
	for key := range cfg.Templates {
		if _, err := th.renderSet(key); err != nil {
			return nil, fmt.Errorf("解析主题模板 %q: %w", key, err)
		}
	}
	l.cache[name] = th
	return th, nil
}

// TemplateFor 内容类型 → 模板 key，未映射回退 "single"。
func (t *Theme) TemplateFor(typeName string) string {
	if key, ok := t.TypeMap[typeName]; ok {
		return key
	}
	return "single"
}

func (t *Theme) LookupLocale(lang, key string) string {
	if m, ok := t.Locales[lang]; ok {
		if v, ok := m[key]; ok {
			return v
		}
	}
	for _, m := range t.Locales {
		if v, ok := m[key]; ok {
			return v
		}
	}
	return key
}

func (t *Theme) Render(w io.Writer, key string, d *Data) error {
	tpl, err := t.renderSet(key)
	if err != nil {
		return err
	}
	return tpl.ExecuteTemplate(w, "base", d)
}

func (t *Theme) RenderNotFound(w io.Writer) error {
	_, err := io.WriteString(w, notFoundHTML)
	return err
}

func (t *Theme) renderSet(key string) (*template.Template, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tpl, ok := t.cache[key]; ok {
		return tpl, nil
	}
	file, ok := t.Templates[key]
	if !ok {
		return nil, fmt.Errorf("主题 %q 未定义模板 %q", t.Name, key)
	}
	tpl := template.New(key).Funcs(t.funcs)
	var err error
	if tpl, err = tpl.Parse(baseHTML); err != nil {
		return nil, err
	}
	if tpl, err = tpl.ParseFiles(filepath.Join(t.Dir, file)); err != nil {
		return nil, err
	}
	for _, p := range t.Partials {
		if tpl, err = tpl.ParseFiles(filepath.Join(t.Dir, p)); err != nil {
			return nil, err
		}
	}
	t.cache[key] = tpl
	return tpl, nil
}

const notFoundHTML = `<!DOCTYPE html>
<html lang="zh"><head><meta charset="utf-8"><title>404 页面未找到</title></head>
<body><h1>404</h1><p>页面未找到</p></body></html>`
