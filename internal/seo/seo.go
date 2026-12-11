package seo

import (
	"encoding/json"
	"fmt"
	"html/template"
	"strings"
	"time"

	"dulizhan/internal/content"
	"dulizhan/internal/i18n"
)

type HrefLang struct {
	Lang string
	URL  string
}

type Meta struct {
	Title        string
	Description  string
	Canonical    string
	Image        string
	OGTags       map[string]string
	JSONLDScript template.HTML
	HrefLangs    []HrefLang
}

// Breadcrumb 面包屑条目（Name 展示名，URL 绝对地址）。
type Breadcrumb struct {
	Name string
	URL  string
}

type Options struct {
	SiteURL      string
	Name         string // 默认品牌名（旧格式 site.name），map 缺失时回退
	Description  string // 默认描述（旧格式 site.description），map 缺失时回退
	Names        map[string]string
	Descriptions map[string]string
	HomeTitles   map[string]string
	DefaultLang  string
	OGImage      string
	// NameOverride / DescriptionOverride 可选：运行时动态读取站点名/描述（来自 RuntimeConfig 快照）。
	// 第二个返回值为 true 表示运行时配置已显式设置（含显式空串），此时以该值为准，不回退静态配置。
	// 返回 false 表示未设置，回退到静态配置。
	// 关键（TASK-05-C-FIX HIGH-1）：不能只看返回字符串是否为空，否则“清空站点名/描述”不生效。
	NameOverride        func() (string, bool)
	DescriptionOverride func() (string, bool)
}

type Builder struct {
	siteURL             string
	defaultName         string
	defaultDescription  string
	names               map[string]string
	descriptions        map[string]string
	homeTitles          map[string]string
	defaultLang         string
	ogImage             string
	reg                 *i18n.Registry
	nameOverride        func() (string, bool)
	descriptionOverride func() (string, bool)
}

func NewBuilder(opts Options, reg *i18n.Registry) *Builder {
	return &Builder{
		siteURL:             strings.TrimRight(opts.SiteURL, "/"),
		defaultName:         opts.Name,
		defaultDescription:  opts.Description,
		names:               opts.Names,
		descriptions:        opts.Descriptions,
		homeTitles:          opts.HomeTitles,
		defaultLang:         opts.DefaultLang,
		ogImage:             opts.OGImage,
		reg:                 reg,
		nameOverride:        opts.NameOverride,
		descriptionOverride: opts.DescriptionOverride,
	}
}

func jsonLDScript(ld []byte) template.HTML {
	return template.HTML(`<script type="application/ld+json">` + string(ld) + `</script>`)
}

func (b *Builder) name(lang string) string {
	if b.nameOverride != nil {
		if v, ok := b.nameOverride(); ok {
			return v
		}
	}
	if v, ok := b.names[lang]; ok && v != "" {
		return v
	}
	if v, ok := b.names[b.defaultLang]; ok && v != "" {
		return v
	}
	return b.defaultName
}

func (b *Builder) description(lang string) string {
	if b.descriptionOverride != nil {
		if v, ok := b.descriptionOverride(); ok {
			return v
		}
	}
	if v, ok := b.descriptions[lang]; ok && v != "" {
		return v
	}
	if v, ok := b.descriptions[b.defaultLang]; ok && v != "" {
		return v
	}
	return b.defaultDescription
}

func (b *Builder) homeTitle(lang string) string {
	if v, ok := b.homeTitles[lang]; ok && v != "" {
		return v
	}
	if v, ok := b.homeTitles[b.defaultLang]; ok && v != "" {
		return v
	}
	return b.name(lang)
}

// defaultImage 返回绝对 og 默认图；未配置返回空串。
func (b *Builder) defaultImage() string {
	if b.ogImage == "" {
		return ""
	}
	if strings.HasPrefix(b.ogImage, "http://") || strings.HasPrefix(b.ogImage, "https://") {
		return b.ogImage
	}
	return b.siteURL + b.ogImage
}

func (b *Builder) pageTitle(prefix, lang string) string {
	n := b.name(lang)
	if n == "" {
		return prefix
	}
	return prefix + " - " + n
}

// ogTags 组装 OG 标签；img 为空时不写入 image。
func (b *Builder) ogTags(title, desc, typ, canonical, img, lang string) map[string]string {
	og := map[string]string{
		"title": title, "description": desc, "type": typ,
		"url": canonical, "site_name": b.name(lang),
	}
	if img != "" {
		og["image"] = img
	}
	return og
}

func (b *Builder) BuildEntry(lang string, e content.Entry, crumbs []Breadcrumb, isProduct bool) Meta {
	return b.BuildEntryWithAlts(lang, e, crumbs, isProduct, nil)
}

// BuildEntryWithAlts 与 BuildEntry 相同，但用 altSlugs 修正 hreflang。
// altSlugs 是同一翻译组里各语言的真实 slug（语言码 -> slug）。
// 同一篇文章的中英 slug 往往不同（如 about-1-en / about-1），只替换语言
// 前缀会生成指向 404 的 hreflang，被爬虫跟随会浪费抓取预算。
func (b *Builder) BuildEntryWithAlts(lang string, e content.Entry, crumbs []Breadcrumb, isProduct bool, altSlugs map[string]string) Meta {
	title := e.Content.Title
	if title == "" {
		title = b.pageTitle(b.name(lang), lang)
	} else {
		title = b.pageTitle(title, lang)
	}
	desc, _ := e.Fields["excerpt"].(string)
	if desc == "" {
		desc = b.description(lang)
	}
	img := b.mediaURL(e.Fields["cover"])
	if img == "" {
		img = b.defaultImage()
	}
	path := "/" + e.TypeName + "/" + e.Content.Slug
	canonical := b.siteURL + b.reg.URLPath(lang, path)

	graph := []map[string]any{}
	if isProduct {
		p := map[string]any{
			"@type":            "Product",
			"name":             e.Content.Title,
			"description":      desc,
			"mainEntityOfPage": canonical,
			"brand":            map[string]any{"@type": "Brand", "name": b.name(lang)},
		}
		if img != "" {
			p["image"] = img
		}
		graph = append(graph, p)
	} else {
		graph = append(graph, map[string]any{
			"@type":            "Article",
			"headline":         e.Content.Title,
			"datePublished":    fmtTime(e.Content.PublishedAt),
			"dateModified":     e.Content.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			"mainEntityOfPage": canonical,
		})
	}
	if len(crumbs) > 0 {
		els := make([]map[string]any, 0, len(crumbs))
		for i, cr := range crumbs {
			els = append(els, map[string]any{"@type": "ListItem", "position": i + 1, "name": cr.Name, "item": cr.URL})
		}
		graph = append(graph, map[string]any{"@type": "BreadcrumbList", "itemListElement": els})
	}
	ld, err := json.Marshal(map[string]any{"@context": "https://schema.org", "@graph": graph})
	if err != nil {
		ld = nil
	}
	ogType := "article"
	if isProduct {
		ogType = "product"
	}
	og := b.ogTags(title, desc, ogType, canonical, img, lang)
	m := Meta{
		Title: title, Description: desc, Canonical: canonical,
		HrefLangs: b.hrefLangsEntry(lang, e.TypeName, path, altSlugs), Image: img, OGTags: og,
	}
	if len(ld) > 0 {
		m.JSONLDScript = jsonLDScript(ld)
	}
	return m
}

// BuildList 列表页 meta。page 为当前页；lastPages 为「语言码 -> 该语言列表末页页码」，
// 用于避免分页页的 hreflang 指向不存在的地址；传 nil 时按全部语言生成（旧行为）。
func (b *Builder) BuildList(lang, typeName string, page int, lastPages map[string]int) Meta {
	if page < 1 {
		page = 1
	}
	title := b.pageTitle(typeName, lang)
	desc := b.description(lang)
	img := b.defaultImage()
	path := "/" + typeName
	if page > 1 {
		path = fmt.Sprintf("/%s/page/%d", typeName, page)
	}
	canonical := b.siteURL + b.reg.URLPath(lang, path)
	og := b.ogTags(title, desc, "website", canonical, img, lang)
	return Meta{
		Title: title, Description: desc, Canonical: canonical,
		HrefLangs: b.hrefLangsPaged(path, page, lastPages), Image: img, OGTags: og,
	}
}

// BuildCategory 分类归档页 meta：canonical 用 /category/<slug 链>（第 N 页追加 /page/N）。
func (b *Builder) BuildCategory(lang string, chain []string, catName string, catDesc string, items []content.Entry, page int, lastPages map[string]int) Meta {
	if page < 1 {
		page = 1
	}
	title := b.pageTitle(catName, lang)
	desc := b.categoryDescription(lang, catDesc)
	img := b.defaultImage()
	path := "/category/" + strings.Join(chain, "/")
	if page > 1 {
		path = fmt.Sprintf("%s/page/%d", path, page)
	}
	canonical := b.siteURL + b.reg.URLPath(lang, path)

	els := make([]map[string]any, 0)
	n := len(items)
	if n > 10 {
		n = 10
	}
	for i := 0; i < n; i++ {
		it := items[i]
		u := b.siteURL + b.reg.URLPath(lang, "/"+it.TypeName+"/"+it.Content.Slug)
		els = append(els, map[string]any{"@type": "ListItem", "position": i + 1, "name": it.Content.Title, "url": u})
	}
	ld, err := json.Marshal(map[string]any{
		"@context":   "https://schema.org",
		"@type":      "CollectionPage",
		"name":       catName,
		"mainEntity": map[string]any{"@type": "ItemList", "itemListElement": els},
	})
	if err != nil {
		ld = nil
	}
	og := b.ogTags(title, desc, "website", canonical, img, lang)
	m := Meta{
		Title: title, Description: desc, Canonical: canonical,
		HrefLangs: b.hrefLangsPaged(path, page, lastPages), Image: img, OGTags: og,
	}
	if len(ld) > 0 {
		m.JSONLDScript = jsonLDScript(ld)
	}
	return m
}

func (b *Builder) BuildHome(lang string) Meta {
	title := b.homeTitle(lang)
	desc := b.description(lang)
	img := b.defaultImage()
	path := "/"
	canonical := b.siteURL + b.reg.URLPath(lang, path)

	graph := []map[string]any{
		{"@type": "WebSite", "name": b.name(lang), "url": canonical},
		{"@type": "Organization", "name": b.name(lang), "url": canonical},
	}
	if img != "" {
		graph[1]["logo"] = img
	}
	ld, err := json.Marshal(map[string]any{"@context": "https://schema.org", "@graph": graph})
	if err != nil {
		ld = nil
	}
	og := b.ogTags(title, desc, "website", canonical, img, lang)
	m := Meta{
		Title: title, Description: desc, Canonical: canonical,
		HrefLangs: b.hrefLangs(lang, "/"), Image: img, OGTags: og,
	}
	if len(ld) > 0 {
		m.JSONLDScript = jsonLDScript(ld)
	}
	return m
}

func (b *Builder) hrefLangs(lang, path string) []HrefLang {
	out := make([]HrefLang, 0, len(b.reg.All())+1)
	out = append(out, HrefLang{Lang: "x-default", URL: b.siteURL + b.reg.URLPath(b.reg.Default(), path)})
	for _, l := range b.reg.All() {
		out = append(out, HrefLang{Lang: l.Code, URL: b.siteURL + b.reg.URLPath(l.Code, path)})
	}
	return out
}

// hrefLangsPaged 生成分页页的 hreflang。
// 第一页（page<=1）对全部语言生成；第 N(>1) 页只对「末页页码 >= N」的语言生成，
// 避免把爬虫导向该语言下并不存在的分页地址。lastPages 为 nil 时退回全语言生成。
func (b *Builder) hrefLangsPaged(path string, page int, lastPages map[string]int) []HrefLang {
	if page <= 1 || lastPages == nil {
		return b.hrefLangs("", path)
	}
	ok := func(code string) bool {
		last, exists := lastPages[code]
		return exists && last >= page
	}
	def := b.reg.Default()
	out := make([]HrefLang, 0, len(b.reg.All())+1)
	if ok(def) {
		out = append(out, HrefLang{Lang: "x-default", URL: b.siteURL + b.reg.URLPath(def, path)})
	}
	for _, l := range b.reg.All() {
		if ok(l.Code) {
			out = append(out, HrefLang{Lang: l.Code, URL: b.siteURL + b.reg.URLPath(l.Code, path)})
		}
	}
	return out
}

// mediaURL 复用主题 mediaFunc 规则：非空且以 http(s) 或 / 开头的字符串才可用；
// 相对路径补全为绝对 URL。
func (b *Builder) mediaURL(v any) string {
	switch s := v.(type) {
	case string:
		if s != "" && (strings.HasPrefix(s, "http") || strings.HasPrefix(s, "/")) {
			if strings.HasPrefix(s, "/") {
				return b.siteURL + s
			}
			return s
		}
	}
	return ""
}

func fmtTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// categoryDescription 解析分类页 meta description。
// categories.description 支持两种写法：
//  1. 纯文本：所有语言共用同一段描述；
//  2. JSON 对象 {"en":"...","zh":"..."}：按当前语言取值，缺失时回退默认语言。
// 取不到内容时回退站点默认描述，保证任何情况下都不为空。
func (b *Builder) categoryDescription(lang, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return b.description(lang)
	}
	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			if v := strings.TrimSpace(m[lang]); v != "" {
				return v
			}
			if v := strings.TrimSpace(m[b.defaultLang]); v != "" {
				return v
			}
			return b.description(lang)
		}
	}
	return raw
}

// hrefLangsEntry 生成文章/产品页的 hreflang。
// altSlugs 为空时退回原行为（仅替换语言前缀）；非空时按各语言真实 slug 拼接，
// 避免 slug 不一致导致的 404。
func (b *Builder) hrefLangsEntry(lang, typeName, path string, altSlugs map[string]string) []HrefLang {
	if len(altSlugs) == 0 {
		return b.hrefLangs(lang, path)
	}
	pick := func(l string) string {
		if s, ok := altSlugs[l]; ok && s != "" {
			return "/" + typeName + "/" + s
		}
		return path
	}
	out := make([]HrefLang, 0, len(b.reg.All())+1)
	def := b.reg.Default()
	out = append(out, HrefLang{Lang: "x-default", URL: b.siteURL + b.reg.URLPath(def, pick(def))})
	for _, l := range b.reg.All() {
		out = append(out, HrefLang{Lang: l.Code, URL: b.siteURL + b.reg.URLPath(l.Code, pick(l.Code))})
	}
	return out
}
