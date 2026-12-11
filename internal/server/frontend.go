// internal/server/frontend.go
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"dulizhan/internal/content"
	"dulizhan/internal/errs"
	"dulizhan/internal/seo"
	"dulizhan/internal/store"
	"dulizhan/internal/theme"
)

const defaultPerPage = 10

func (s *Server) handleFrontend(c *gin.Context) {
	p := c.Request.URL.Path
	// 第一步：URL 形态归一（剥离默认语言前缀 + 折叠重复/尾斜杠），一次 301 到位。
	if target, ok := s.canonicalFrontendPath(p); ok {
		s.redirect301(c, target)
		return
	}
	lang, segs := s.i18n.ResolvePath(p)
	// 第二步：/<base>/page/1 与第一页规范地址等价，301 归一，避免同内容双 URL。
	if target, ok := s.firstPagePath(lang, segs); ok {
		s.redirect301(c, target)
		return
	}
	th, err := s.themes.Get(s.cfg.Site.Theme)
	if err != nil {
		c.String(http.StatusInternalServerError, "主题加载失败: %v", err)
		return
	}
	c.Status(http.StatusOK) // gin NoRoute 预置 404，成功渲染前显式置 200
	siteName := s.cfg.Site.SiteName(lang)
	siteDesc := s.cfg.Site.SiteDescription(lang)
	siteURL := s.cfg.Site.URL
	if s.rc != nil {
		snap := s.rc.Snapshot()
		// TASK-05-C-FIX HIGH-1：用 ExplicitSet 判断，尊重 DB 显式保存的空串（用户主动清空），
		// 未设置时才回退 YAML。siteURL 是基础设施字段（env > YAML，无 DB 覆盖），保持原语义。
		if v, ok := snap.Fields["site_name"]; ok && v.ExplicitSet() {
			siteName = v.Value
		}
		if v, ok := snap.Fields["site_description"]; ok && v.ExplicitSet() {
			siteDesc = v.Value
		}
		if v := snap.SiteURL.Value; v != "" {
			siteURL = v
		}
	}
	data := &theme.Data{
		Site: theme.SiteInfo{
			Name:        siteName,
			URL:         siteURL,
			Description: siteDesc,
		},
		Lang:    lang,
		Langs:   s.i18n.All(),
		PerPage: defaultPerPage,
		Menus:   s.loadMenus(c.Request.Context(), lang),
	}
	if s.rc != nil {
		ct := s.rc.Snapshot().Contact
		data.Contact = theme.ContactInfo{
			Phone: ct.Phone, PhoneHref: template.URL(ct.PhoneHref), PhoneEnabled: ct.PhoneEnabled,
			Email: ct.Email, EmailHref: template.URL(ct.EmailHref), EmailEnabled: ct.EmailEnabled,
			WhatsAppURL: template.URL(ct.WhatsAppURL), WhatsAppEn: ct.WhatsAppEn,
			WechatQR: ct.WechatQR, WechatQREn: ct.WechatQREn,
			Address: ct.Address, CompanyName: ct.CompanyName,
		}
	}

	switch {
	case len(segs) == 0:
		s.renderHome(c, th, lang, data)
	case len(segs) == 1:
		s.renderList(c, th, lang, segs[0], 1, data)
	case len(segs) == 3 && segs[1] == "page":
		// /<type>/page/<N>
		page, ok := parsePageStrict(segs[2])
		if !ok {
			s.render404(c, th, lang)
			return
		}
		s.renderList(c, th, lang, segs[0], page, data)
	case len(segs) >= 2 && segs[0] == "category":
		// /category/<slug...> 与 /category/<slug...>/page/<N>
		s.renderCategory(c, th, lang, segs[1:], data)
	case len(segs) == 2:
		s.renderSingle(c, th, lang, segs[0], segs[1], data)
	default:
		s.render404(c, th, lang)
	}
}

// redirect301 保留原查询串发起 301。
func (s *Server) redirect301(c *gin.Context, target string) {
	if q := c.Request.URL.RawQuery; q != "" {
		target += "?" + q
	}
	c.Redirect(http.StatusMovedPermanently, target)
}

// canonicalFrontendPath 计算前台规范路径。
// 顺序很关键：先剥离默认语言前缀（prefix_default_lang=false 时 /en/* 应直接 301 到无前缀地址），
// 再折叠重复斜杠与尾斜杠。这样 /en/article/ 只需一次 301 到 /article，不会先跳 /en/article 再跳一次。
func (s *Server) canonicalFrontendPath(p string) (string, bool) {
	orig := p
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	target := p
	if !s.cfg.Site.PrefixDefault {
		prefix := "/" + s.i18n.Default()
		switch {
		case target == prefix:
			target = "/"
		case strings.HasPrefix(target, prefix+"/"):
			target = strings.TrimPrefix(target, prefix)
		}
	}
	if target != "/" {
		if trimmed := strings.TrimRight(target, "/"); trimmed != "" {
			target = trimmed
		}
	}
	if target == "" {
		target = "/"
	}
	return target, target != orig
}

// firstPagePath 把 /<base>/page/1 归一为第一页规范地址（/<base>）。
// 仅匹配末两段恰为 "page" 与 "1" 的路径，避免误伤内容 slug 或其他合法路由。
func (s *Server) firstPagePath(lang string, segs []string) (string, bool) {
	n := len(segs)
	if n < 2 || segs[n-2] != "page" || segs[n-1] != "1" {
		return "", false
	}
	base := strings.Join(segs[:n-2], "/")
	target := "/"
	if base != "" {
		target = "/" + base
	}
	return s.i18n.URLPath(lang, target), true
}

func (s *Server) renderHome(c *gin.Context, th *theme.Theme, lang string, data *theme.Data) {
	items, total, err := s.content.ListPublished(c.Request.Context(), "article", lang, 1, defaultPerPage)
	if err != nil && !errors.Is(err, errs.ErrNotFound) {
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	data.Items, data.Total = items, total
	// 首页产品/新闻分区：按配置的分类 slug 聚合内容（含子分类），未配置/不存在则留空回退
	if slug := s.cfg.Site.HomeProductsCategory; slug != "" {
		data.ProductCategories = s.homeProductCategories(c.Request.Context(), lang, slug)
		if items := s.homeCategoryItems(c.Request.Context(), "article", lang, slug, 6); items != nil {
			data.Products = items
		}
	}
	// 首页「您的行业」卡片：分类来自 CMS 行业分类，封面取该行业下已发布文章的 cover。
	if slug := s.cfg.Site.HomeIndustriesCategory; slug != "" {
		data.IndustryCategories = s.homeIndustryCategories(c.Request.Context(), lang, slug)
	}
	if slug := s.cfg.Site.HomeNewsCategory; slug != "" {
		if items := s.homeCategoryItems(c.Request.Context(), "article", lang, slug, 3); items != nil {
			data.News = items
		}
	}
	s.loadPageBlocks(c.Request.Context(), th, data, lang, "home_primary", "home_secondary")
	data.Meta = s.seo.BuildHome(lang)
	if err := th.Render(c.Writer, "index", data); err != nil {
		c.String(http.StatusInternalServerError, "渲染失败: %v", err)
	}
}

// loadPageBlocks 仅关联当前语言的已发布页面，缺失的区块不显示。
// 正文为空（含富文本编辑器清空后残留的 <p><br></p> 等占位标签）时整块跳过，
// 让模板的 {{with index .Blocks "..."}} 自然失效，避免输出空的 .page-sub 撑高页头。
func (s *Server) loadPageBlocks(ctx context.Context, th *theme.Theme, data *theme.Data, lang string, slots ...string) {
	for _, slot := range slots {
		if slug := th.PageBlocks[slot]; slug != "" {
			e, err := s.content.GetPublishedBySlugLang(ctx, "page", slug, lang)
			if err != nil {
				continue
			}
			// 富文本正文视觉上为空则不注册该区块（模板以区块存在与否决定是否渲染容器）
			if v, ok := e.Fields["content"]; ok && isEmptyRichText(v) {
				continue
			}
			if data.Blocks == nil {
				data.Blocks = map[string]content.Entry{}
			}
			data.Blocks[slot] = e
		}
	}
}

// 富文本判空用的正则：
//   - richTextMediaRe 命中"有视觉产出但没有文字"的标签，出现任意一个即不算空
//   - richTextTagRe 去掉其余全部标签
//   - richTextBlankRe 去掉不换行空格类实体
var (
	richTextMediaRe = regexp.MustCompile(`(?is)<(img|video|audio|iframe|picture|source|svg|canvas|object|embed)\b`)
	richTextTagRe   = regexp.MustCompile(`(?is)<[^>]*>`)
	richTextBlankRe = regexp.MustCompile(`(?i)&nbsp;|&#160;|&#xa0;`)
)

// isEmptyRichText 判断富文本是否为"视觉上空白"。
// wangEditor 等编辑器清空正文后并不保存空串，而是写入 <p><br></p> 之类的占位标签，
// 这类值在 Go 侧非空，会让模板误判为"有内容"，进而输出空的 .page-sub 撑高页头。
//
// 判空从严：只要含图片/视频/iframe 等媒体标签就保留（这些内容没有文字但有视觉产出），
// 避免把"只放了一张图的正文"误判为空而整块隐藏。
func isEmptyRichText(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	if !ok {
		return false // 非字符串字段不处理，交给模板
	}
	if strings.TrimSpace(s) == "" {
		return true
	}
	// 有媒体标签 → 一定有视觉内容，直接判非空
	if richTextMediaRe.MatchString(s) {
		return false
	}
	// 去掉全部标签与不换行空格后仍无可见字符，才视为空
	s = richTextTagRe.ReplaceAllString(s, "")
	s = richTextBlankRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s) == ""
}

// homeProductCategories 首页产品中心：返回顶级产品分类下的子分类卡片（按分类 id 顺序）。
// 每个品类下可能有多个型号，首页只展示品类入口，具体型号在分类页列出。
func (s *Server) homeProductCategories(ctx context.Context, lang, slug string) []theme.CategoryInfo {
	cat, err := s.store.CategoryRepo().GetBySlug(ctx, slug)
	if err != nil {
		return nil
	}
	children, err := s.store.CategoryRepo().ListChildren(ctx, cat.ID)
	if err != nil {
		return nil
	}
	// 中文按字、英文按字符截断：英文单字符信息量小，需要更长的摘要才读得懂
	limit := 42
	if lang != "zh" {
		limit = 96
	}
	out := make([]theme.CategoryInfo, 0, len(children))
	ids := make([]int64, 0, len(children))
	for _, ch := range children {
		ids = append(ids, ch.ID)
	}
	covers := s.categoryCovers(ctx, lang, ids)
	for _, ch := range children {
		out = append(out, theme.CategoryInfo{
			ID: ch.ID, Name: s.catName(ch, lang), Slug: ch.Slug,
			URL:         s.categoryURL(lang, []string{cat.Slug, ch.Slug}),
			Description: truncateRunes(s.catDescription(ch, lang), limit),
			Cover:       covers[ch.ID],
		})
	}
	return out
}

// homeIndustryCategories 首页「您的行业」卡片：返回行业分类下的子分类（按分类 id 顺序）。
// 与 homeProductCategories 的差别只在封面来源——行业分类下挂的是行业文章，
// categoryCovers 取该分类内已发布文章的第一张封面；都无封面时 Cover 为空，
// 模板回退渐变底。后台给文章换封面后，这里会自动取到新图。
func (s *Server) homeIndustryCategories(ctx context.Context, lang, slug string) []theme.CategoryInfo {
	cat, err := s.store.CategoryRepo().GetBySlug(ctx, slug)
	if err != nil {
		return nil
	}
	children, err := s.store.CategoryRepo().ListChildren(ctx, cat.ID)
	if err != nil {
		return nil
	}
	out := make([]theme.CategoryInfo, 0, len(children))
	ids := make([]int64, 0, len(children))
	for _, ch := range children {
		ids = append(ids, ch.ID)
	}
	covers := s.categoryCovers(ctx, lang, ids)
	for _, ch := range children {
		out = append(out, theme.CategoryInfo{
			ID:    ch.ID,
			Name:  s.catName(ch, lang),
			Slug:  ch.Slug,
			URL:   s.categoryURL(lang, []string{cat.Slug, ch.Slug}),
			Cover: covers[ch.ID],
		})
	}
	return out
}

// categoryCovers 批量取品类卡片代表图：分类下已发布产品中，按列表页同样的排序
// （发布时间倒序）取第一张有封面的图；都没有则不返回该分类，模板回退渐变底。
// 全部品类共用一次查询，分类数增加也不会多查，避免 N+1。
func (s *Server) categoryCovers(ctx context.Context, lang string, ids []int64) map[int64]string {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out
	}
	payloads, err := s.store.ContentRepo().ListPublishedPayloadsByCategories(ctx, "article", lang, ids)
	if err != nil {
		slog.Warn("首页品类封面查询失败，回退渐变底", "lang", lang, "error", err)
		return out
	}
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	for _, raw := range payloads {
		var f struct {
			Category any    `json:"category"`
			Cover    string `json:"cover"`
		}
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			continue
		}
		id, ok := payloadCategoryID(f.Category)
		if !ok || !want[id] || out[id] != "" || f.Cover == "" {
			continue
		}
		out[id] = f.Cover
	}
	return out
}

// payloadCategoryID 解析 payload 里的分类关联值：后台可能存成字符串或数字。
func payloadCategoryID(v any) (int64, bool) {
	switch c := v.(type) {
	case string:
		id, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			return 0, false
		}
		return id, true
	case float64:
		return int64(c), true
	}
	return 0, false
}

// truncateRunes 按字符（非字节）截断，超长补省略号，用于卡片摘要。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// homeCategoryItems 返回某分类（含子孙分类）下已发布内容，分类不存在返回 nil。
func (s *Server) homeCategoryItems(ctx context.Context, typeName, lang, slug string, limit int) []content.Entry {
	cat, err := s.store.CategoryRepo().GetBySlug(ctx, slug)
	if err != nil {
		return nil
	}
	ids := []int64{cat.ID}
	if ds, err := s.store.CategoryRepo().Descendants(ctx, cat.ID); err == nil {
		for _, d := range ds {
			ids = append(ids, d.ID)
		}
	}
	items, _, err := s.content.ListPublishedByCategories(ctx, typeName, lang, ids, 1, limit)
	if err != nil {
		return nil
	}
	return items
}

func (s *Server) renderList(c *gin.Context, th *theme.Theme, lang, typeName string, page int, data *theme.Data) {
	ctx := c.Request.Context()
	if _, err := s.content.GetType(ctx, typeName); err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			s.render404(c, th, lang)
		} else {
			c.String(http.StatusInternalServerError, "查询失败: %v", err)
		}
		return
	}
	// 兼容旧链接 ?page=N：路径未指定页码时以查询参数为准
	if page <= 1 {
		if qp := parsePage(c.Query("page")); qp > 1 {
			page = qp
		}
	}
	items, total, err := s.content.ListPublished(ctx, typeName, lang, page, defaultPerPage)
	if err != nil {
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	if page > 1 && page > lastPage(total, defaultPerPage) {
		s.render404(c, th, lang) // 超出范围的页码：404 而不是渲染空页
		return
	}
	tplKey := th.TemplateFor(typeName)
	// 单页面类型（映射到自定义模板且仅一个条目，如「联系我们」）：/<type> 直接渲染该详情页，
	// canonical 用短地址 /<type>，避免与 /<type>/<slug> 重复。
	if isSinglePageType(th, typeName) && page == 1 && total == 1 && len(items) == 1 {
		e := items[0]
		data.Entry = &e
		data.TypeName = typeName
		data.Meta = s.seo.BuildEntry(lang, e, nil, false)
		data.Meta.HrefLangs = s.publishedAlternates(ctx, e, true)
		data.Meta.Canonical = s.cfg.Site.URL + s.i18n.URLPath(lang, "/"+typeName)
		if err := th.Render(c.Writer, tplKey, data); err != nil {
			c.String(http.StatusInternalServerError, "渲染失败: %v", err)
		}
		return
	}
	data.Items, data.Total, data.Page = items, total, page
	data.TypeName = typeName
	data.BasePath = "/" + typeName
	data.Meta = s.seo.BuildList(lang, typeName, page, s.lastPagesByType(ctx, typeName))
	key := tplKey
	if key == "single" {
		key = "list"
	}
	if err := th.Render(c.Writer, key, data); err != nil {
		c.String(http.StatusInternalServerError, "渲染失败: %v", err)
	}
}

func (s *Server) publishedAlternates(ctx context.Context, e content.Entry, short bool) []seo.HrefLang {
	variants, _ := s.content.ListByContentID(ctx, e.Content.ContentID)
	var out []seo.HrefLang
	for _, v := range variants {
		if v.Content.Status != "published" || v.TypeName != e.TypeName {
			continue
		}
		path := "/" + v.TypeName + "/" + v.Content.Slug
		if short {
			_, n, err := s.content.ListPublished(ctx, v.TypeName, v.Content.Lang, 1, 1)
			if err == nil && n == 1 {
				path = "/" + v.TypeName
			}
		}
		u := s.cfg.Site.URL + s.i18n.URLPath(v.Content.Lang, path)
		out = append(out, seo.HrefLang{Lang: v.Content.Lang, URL: u})
		if v.Content.Lang == s.i18n.Default() {
			out = append(out, seo.HrefLang{Lang: "x-default", URL: u})
		}
	}
	return out
}

// lastPagesByType 返回各语言下该内容类型列表的末页页码，供分页 hreflang 判定。
func (s *Server) lastPagesByType(ctx context.Context, typeName string) map[string]int {
	out := make(map[string]int, len(s.i18n.All()))
	for _, l := range s.i18n.All() {
		_, total, err := s.content.ListPublished(ctx, typeName, l.Code, 1, 1)
		if err != nil {
			continue
		}
		out[l.Code] = lastPage(total, defaultPerPage)
	}
	return out
}

// lastPagesByCategory 返回各语言下某分类集合的末页页码，供分页 hreflang 判定。
func (s *Server) lastPagesByCategory(ctx context.Context, ids []int64) map[string]int {
	out := make(map[string]int, len(s.i18n.All()))
	for _, l := range s.i18n.All() {
		total, err := s.content.CountPublishedByCategoriesAllTypes(ctx, l.Code, ids)
		if err != nil {
			continue
		}
		out[l.Code] = lastPage(total, defaultPerPage)
	}
	return out
}

func (s *Server) renderCategory(c *gin.Context, th *theme.Theme, lang string, pathSegs []string, data *theme.Data) {
	ctx := c.Request.Context()
	// 末尾的 /page/<N> 是分页段，不是分类 slug
	page := 1
	if n := len(pathSegs); n >= 2 && pathSegs[n-2] == "page" {
		v, ok := parsePageStrict(pathSegs[n-1])
		if !ok {
			s.render404(c, th, lang)
			return
		}
		page = v
		pathSegs = pathSegs[:n-2]
	}
	if len(pathSegs) == 0 {
		s.render404(c, th, lang)
		return
	}
	// 逐级解析路径：首段 GetBySlug，后续段在 ListChildren(prevID) 中按 slug 匹配
	cat, err := s.store.CategoryRepo().GetBySlug(ctx, pathSegs[0])
	if err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			s.render404(c, th, lang)
		} else {
			c.String(http.StatusInternalServerError, "查询失败: %v", err)
		}
		return
	}
	for _, seg := range pathSegs[1:] {
		children, err := s.store.CategoryRepo().ListChildren(ctx, cat.ID)
		if err != nil {
			c.String(http.StatusInternalServerError, "查询失败: %v", err)
			return
		}
		var next *store.Category
		for i := range children {
			if children[i].Slug == seg {
				next = &children[i]
				break
			}
		}
		if next == nil {
			s.render404(c, th, lang)
			return
		}
		cat = *next
	}
	// 递归聚合：自身 + 全部子孙分类
	ids := []int64{cat.ID}
	descendants, err := s.store.CategoryRepo().Descendants(ctx, cat.ID)
	if err != nil {
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	for _, d := range descendants {
		ids = append(ids, d.ID)
	}
	// 真实分页：跨内容类型在 SQL 层统一 LIMIT/OFFSET，而不是一次拉全量后内存切片
	items, total, err := s.content.ListPublishedByCategoriesAllTypes(ctx, lang, ids, page, defaultPerPage)
	if err != nil {
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	if page > 1 && page > lastPage(total, defaultPerPage) {
		s.render404(c, th, lang) // 超出范围的页码
		return
	}
	// 子分类导航：父链（顶级→当前分类）拼子分类 slug
	chain := s.categoryChainInfo(ctx, cat.ID)
	var parentChain []string
	for _, ancestor := range chain {
		parentChain = append(parentChain, ancestor.Slug)
		data.CategoryTrail = append(data.CategoryTrail, theme.CategoryInfo{Position: len(parentChain) + 1, ID: ancestor.ID, Name: s.catName(ancestor, lang), URL: s.categoryURL(lang, parentChain)})
	}
	data.ProductOverview = len(chain) == 1 && cat.Slug == s.cfg.Site.HomeProductsCategory
	if data.ProductOverview {
		s.loadPageBlocks(ctx, th, data, lang, "catalog_intro", "catalog_guide")
	}
	children, err := s.store.CategoryRepo().ListChildren(ctx, cat.ID)
	if err != nil {
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	for _, ch := range children {
		data.SubCategories = append(data.SubCategories, theme.CategoryInfo{
			ID: ch.ID, Name: s.catName(ch, lang), Slug: ch.Slug,
			URL: s.categoryURL(lang, append(append([]string{}, parentChain...), ch.Slug)),
		})
	}
	data.Items, data.Total, data.Page = items, total, page
	if data.ProductOverview {
		groups := make(map[string][]content.Entry)
		for _, e := range items {
			id := fmt.Sprint(e.Fields["category"])
			groups[id] = append(groups[id], e)
		}
		ordered := make([]content.Entry, 0, len(items))
		for i, ch := range data.SubCategories {
			key := fmt.Sprint(ch.ID)
			g := groups[key]
			ordered = append(ordered, g...)
			if total <= defaultPerPage && len(g) == 1 {
				e := g[0]
				data.SubCategories[i].URL = s.i18n.URLPath(lang, "/"+e.TypeName+"/"+e.Content.Slug)
			}
			delete(groups, key)
		}
		for _, e := range items {
			if _, ok := groups[fmt.Sprint(e.Fields["category"])]; ok {
				ordered = append(ordered, e)
			}
		}
		data.Items = ordered
	}
	data.TypeName = "category" // 模板据此取 EntryCategory 作标题；分页基路径由 BasePath 提供
	data.BasePath = "/category/" + strings.Join(pathSegs, "/")
	data.EntryCategory = s.catName(cat, lang)
	data.CategoryDescription = s.catDescription(cat, lang)
	data.Meta = s.seo.BuildCategory(lang, pathSegs, s.catName(cat, lang), data.CategoryDescription, items, page, s.lastPagesByCategory(ctx, ids))
	if err := th.Render(c.Writer, "list", data); err != nil {
		c.String(http.StatusInternalServerError, "渲染失败: %v", err)
	}
}

func (s *Server) renderSingle(c *gin.Context, th *theme.Theme, lang, typeName, slug string, data *theme.Data) {
	e, err := s.content.GetPublishedBySlugLang(c.Request.Context(), typeName, slug, lang)
	if err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			s.render404(c, th, lang)
			return
		}
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	data.Entry = &e
	var crumbs []seo.Breadcrumb
	isProduct := false
	if chain := s.entryCategoryChain(c.Request.Context(), e); chain != nil {
		cat := chain[len(chain)-1]
		data.EntryCategory = s.catName(cat, lang)
		slugs := make([]string, len(chain))
		for i, c := range chain {
			slugs[i] = c.Slug
		}
		data.EntryCategoryURL = s.categoryURL(lang, slugs)
		crumbs = s.entryBreadcrumbs(lang, chain, slugs, e.TypeName, e.Content.Slug, e.Content.Title)
		isProduct = len(slugs) > 0 && slugs[0] == s.cfg.Site.HomeProductsCategory // 顶级分类为产品分类即视为产品页
	}
	// 查同一翻译组的其它语言变体，拿到各自真实 slug 供 hreflang 使用
	var altSlugs map[string]string
	if variants, verr := s.content.ListByContentID(c.Request.Context(), e.Content.ContentID); verr == nil && len(variants) > 1 {
		altSlugs = make(map[string]string, len(variants))
		for _, v := range variants {
			if v.TypeName == e.TypeName && v.Content.Status == "published" && v.Content.Slug != "" {
				altSlugs[v.Content.Lang] = v.Content.Slug
			}
		}
	}
	data.Meta = s.seo.BuildEntryWithAlts(lang, e, crumbs, isProduct, altSlugs)
	data.Meta.HrefLangs = s.publishedAlternates(c.Request.Context(), e, isSinglePageType(th, typeName))
	if isSinglePageType(th, typeName) {
		// 单页面类型：规范地址用短地址 /<type>，与 /<type> 渲染保持一致
		data.Meta.Canonical = s.cfg.Site.URL + s.i18n.URLPath(lang, "/"+typeName)
	}
	if err := th.Render(c.Writer, th.TemplateFor(typeName), data); err != nil {
		c.String(http.StatusInternalServerError, "渲染失败: %v", err)
	}
}

// isSinglePageType 判断内容类型是否为「单页面」类型：主题把它映射到自定义模板（非 single/list）。
func isSinglePageType(th *theme.Theme, typeName string) bool {
	tpl := th.TemplateFor(typeName)
	return tpl != "single" && tpl != "list"
}

// entryCategoryChain 解析 entry 的 category 字段为分类链（自顶向下）；无分类/解析失败返回 nil。
func (s *Server) entryCategoryChain(ctx context.Context, e content.Entry) []store.Category {
	catIDStr, ok := e.Fields["category"].(string)
	if !ok || catIDStr == "" {
		return nil
	}
	id, err := strconv.ParseInt(catIDStr, 10, 64)
	if err != nil {
		return nil
	}
	cat, err := s.store.CategoryRepo().GetByID(ctx, id)
	if err != nil {
		return nil
	}
	return s.categoryChainInfo(ctx, cat.ID)
}

// entryCategoryURL 解析 entry 所属分类的归档 URL；无分类/解析失败返回空串。
// 模板函数无请求上下文，此处用 context.Background()（本地 DB 读，无取消需求）。
func (s *Server) entryCategoryURL(lang string, e content.Entry) string {
	chain := s.entryCategoryChain(context.Background(), e)
	if chain == nil {
		return ""
	}
	slugs := make([]string, len(chain))
	for i, c := range chain {
		slugs[i] = c.Slug
	}
	return s.categoryURL(lang, slugs)
}

// categoryChain 返回分类自顶级到自身的 slug 链（自顶向下），任一级查询失败返回 nil。
func (s *Server) categoryChain(ctx context.Context, id int64) []string {
	var slugs []string
	cur := id
	for cur != 0 {
		cat, err := s.store.CategoryRepo().GetByID(ctx, cur)
		if err != nil {
			return nil
		}
		slugs = append(slugs, cat.Slug)
		cur = cat.ParentID
	}
	for i, j := 0, len(slugs)-1; i < j; i, j = i+1, j-1 {
		slugs[i], slugs[j] = slugs[j], slugs[i]
	}
	return slugs
}

// categoryChainInfo 返回分类自顶级到自身的完整分类链（自顶向下），任一级查询失败返回 nil。
func (s *Server) categoryChainInfo(ctx context.Context, id int64) []store.Category {
	var chain []store.Category
	cur := id
	for cur != 0 {
		cat, err := s.store.CategoryRepo().GetByID(ctx, cur)
		if err != nil {
			return nil
		}
		chain = append(chain, cat)
		cur = cat.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// categoryURL 构造带语言前缀的分类归档 URL：/category/<slug1>/<slug2>/...
func (s *Server) categoryURL(lang string, chain []string) string {
	rest := "/category/" + strings.Join(chain, "/")
	return s.i18n.URLPath(lang, rest)
}

// catName 按语言取分类显示名：zh 用 Name；否则 NameEn 非空用 NameEn，空回退 Name。
func (s *Server) catName(cat store.Category, lang string) string {
	if lang == "zh" {
		return cat.Name
	}
	if cat.NameEn != "" {
		return cat.NameEn
	}
	return cat.Name
}

// catDescription 按语言取分类简介：zh 用 description，其它语言优先 description_en，缺失回退中文。
func (s *Server) catDescription(cat store.Category, lang string) string {
	if lang == "zh" {
		return cat.Description
	}
	if cat.DescriptionEn != "" {
		return cat.DescriptionEn
	}
	return cat.Description
}

// entryBreadcrumbs 构造详情页面包屑：首页 > 分类链 > 当前页（URL 为绝对地址）。
func (s *Server) entryBreadcrumbs(lang string, chain []store.Category, slugs []string, typeName, slug, currentTitle string) []seo.Breadcrumb {
	homeName := "Home"
	if lang == "zh" {
		homeName = "首页"
	}
	out := []seo.Breadcrumb{{Name: homeName, URL: s.cfg.Site.URL + s.i18n.URLPath(lang, "/")}}
	for i := range chain {
		u := s.categoryURL(lang, slugs[:i+1])
		out = append(out, seo.Breadcrumb{Name: s.catName(chain[i], lang), URL: s.cfg.Site.URL + u})
	}
	out = append(out, seo.Breadcrumb{Name: currentTitle, URL: s.cfg.Site.URL + s.i18n.URLPath(lang, "/"+typeName+"/"+slug)})
	return out
}

func (s *Server) render404(c *gin.Context, th *theme.Theme, lang string) {
	c.Writer.WriteHeader(http.StatusNotFound)
	_ = th.RenderNotFound(c.Writer)
}

func (s *Server) handleRobots(c *gin.Context) {
	c.Data(http.StatusOK, "text/plain; charset=utf-8", seo.RobotsTXT(s.cfg.Site.URL))
}

func (s *Server) handleSitemap(c *gin.Context) {
	ctx := c.Request.Context()
	types, err := s.content.AllTypes(ctx)
	if err != nil {
		c.String(http.StatusInternalServerError, "查询失败: %v", err)
		return
	}
	var entries []seo.SitemapEntry
	// 首页
	for _, l := range s.i18n.All() {
		entries = append(entries, seo.SitemapEntry{Loc: s.cfg.Site.URL + s.i18n.URLPath(l.Code, "/")})
	}
	// 全部分类页（含父/子，任意层级）
	cats, err := s.store.CategoryRepo().List(ctx)
	if err != nil {
		c.String(http.StatusInternalServerError, "查询分类失败: %v", err)
		return
	}
	byID := make(map[int64]store.Category, len(cats))
	for _, cat := range cats {
		byID[cat.ID] = cat
	}
	chainOf := func(id int64) []string {
		var slugs []string
		cur := id
		for cur != 0 {
			c, ok := byID[cur]
			if !ok {
				return nil
			}
			slugs = append(slugs, c.Slug)
			cur = c.ParentID
		}
		for i, j := 0, len(slugs)-1; i < j; i, j = i+1, j-1 {
			slugs[i], slugs[j] = slugs[j], slugs[i]
		}
		return slugs
	}
	for _, cat := range cats {
		chain := chainOf(cat.ID)
		if chain == nil {
			continue
		}
		for _, l := range s.i18n.All() {
			entries = append(entries, seo.SitemapEntry{Loc: s.cfg.Site.URL + s.categoryURL(l.Code, chain)})
		}
	}
	th, thErr := s.themes.Get(s.cfg.Site.Theme)
	for _, ct := range types {
		single := thErr == nil && isSinglePageType(th, ct.Name)
		for _, l := range s.i18n.All() {
			items, _, err := s.content.ListPublished(ctx, ct.Name, l.Code, 1, 1000)
			if err != nil && !errors.Is(err, errs.ErrNotFound) {
				c.String(http.StatusInternalServerError, "查询失败: %v", err)
				return
			}
			if single {
				// 单页面类型：收录短地址 /<type>（有内容才收录）
				if len(items) > 0 {
					entries = append(entries, seo.SitemapEntry{Loc: s.cfg.Site.URL + s.i18n.URLPath(l.Code, "/"+ct.Name)})
				}
				continue
			}
			for _, it := range items {
				path := "/" + ct.Name + "/" + it.Content.Slug
				entries = append(entries, seo.SitemapEntry{
					Loc:     s.cfg.Site.URL + s.i18n.URLPath(l.Code, path),
					LastMod: formatLastMod(it),
				})
			}
		}
	}
	body, err := seo.SitemapXML(entries)
	if err != nil {
		c.String(http.StatusInternalServerError, "生成 sitemap 失败: %v", err)
		return
	}
	c.Data(http.StatusOK, "application/xml", body)
}

func formatLastMod(it content.Entry) string {
	if it.Content.PublishedAt != nil {
		return it.Content.PublishedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return ""
}

func parsePage(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// parsePageStrict 解析路径中的页码：必须是 >=1 的十进制整数，否则视为非法页码。
func parsePageStrict(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// lastPage 返回总条数对应的末页页码；无内容返回 0（表示只有第 1 页可访问）。
func lastPage(total, perPage int) int {
	if perPage < 1 {
		perPage = 10
	}
	if total <= 0 {
		return 0
	}
	return (total + perPage - 1) / perPage
}

// loadMenus 查当前语言菜单，回退默认语言；解析为渲染就绪。
func (s *Server) loadMenus(ctx context.Context, lang string) []theme.Menu {
	menus := s.fetchMenus(ctx, lang)
	if len(menus) == 0 && lang != s.i18n.Default() {
		menus = s.fetchMenus(ctx, s.i18n.Default())
	}
	if len(menus) == 0 {
		return nil
	}
	out := make([]theme.Menu, 0, len(menus))
	for _, m := range menus {
		out = append(out, theme.Menu{Name: m.Name, Items: s.resolveMenuItems(m.Items, lang)})
	}
	return out
}

func (s *Server) fetchMenus(ctx context.Context, lang string) []store.Menu {
	items, err := s.store.MenuRepo().ListByLang(ctx, lang)
	if err != nil {
		return nil
	}
	return items
}

// resolveMenuItems 把存储 Items JSON 解析为渲染就绪（含语言前缀 URL）。
func (s *Server) resolveMenuItems(raw string, lang string) []theme.MenuItem {
	var items []store.MenuItem
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	return s.mapMenuItems(items, lang)
}

func (s *Server) mapMenuItems(items []store.MenuItem, lang string) []theme.MenuItem {
	out := make([]theme.MenuItem, 0, len(items))
	for _, it := range items {
		mi := theme.MenuItem{Label: it.Label, URL: s.menuURL(it, lang)}
		if len(it.Children) > 0 {
			mi.Children = s.mapMenuItems(it.Children, lang)
		}
		out = append(out, mi)
	}
	return out
}

// menuURL 根据 type 生成带语言前缀的 URL。
func (s *Server) menuURL(it store.MenuItem, lang string) string {
	switch {
	case it.Type == "home":
		return s.i18n.URLPath(lang, "/")
	case strings.HasPrefix(it.Type, "type:"):
		typeName := strings.TrimPrefix(it.Type, "type:")
		return s.i18n.URLPath(lang, "/"+typeName)
	default: // custom 或旧格式 {label,url}
		if it.URL == "" || it.URL == "/" {
			return s.i18n.URLPath(lang, "/")
		}
		if strings.HasPrefix(it.URL, "http://") || strings.HasPrefix(it.URL, "https://") || strings.HasPrefix(it.URL, "//") {
			return it.URL
		}
		return s.i18n.URLPath(lang, it.URL)
	}
}
