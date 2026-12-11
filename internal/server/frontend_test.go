package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dulizhan/internal/auth"
	"dulizhan/internal/config"
	"dulizhan/internal/content"
	"dulizhan/internal/i18n"
	"dulizhan/internal/media"
	"dulizhan/internal/runtime"
	"dulizhan/internal/schema"
	"dulizhan/internal/seed"
	"dulizhan/internal/store"
	"dulizhan/internal/store/sqlite"
	"dulizhan/internal/theme"
)

// testRuntime 为测试构造 RuntimeConfig（使用测试库，不碰正式库）。
func testRuntime(t *testing.T, cfg *config.Config, st store.Store) *runtime.Config {
	t.Helper()
	runtime.SetThemeLocators(cfg.Site.ThemesDir, cfg.Site.Theme)
	rc, err := runtime.New(cfg, st)
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}
	return rc
}

func buildTestServer(t *testing.T, themesDir string) *Server {
	t.Helper()
	// 测试禁用 seed 封面图网络下载（离线/快速），cover 用 picsum 原 URL 兜底。
	t.Setenv("DULIZHAN_SEED_NO_DOWNLOAD", "1")
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := i18n.New([]string{"zh", "en"}, "zh", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.Addr = ":0"
	cfg.Server.DataDir = t.TempDir()
	cfg.Database.Driver = "sqlite"
	cfg.Site.Name = "测试站点"
	cfg.Site.URL = "https://example.com"
	cfg.Site.Description = "测试描述"
	cfg.Site.DefaultLang = "zh"
	cfg.Site.Languages = []string{"zh", "en"}
	cfg.Site.Theme = "fixture"
	cfg.Site.ThemesDir = themesDir
	cfg.Site.HomeProductsCategory = "products"
	cfg.Media.Driver = "local"

	authSvc := auth.New(st, time.Hour)
	if err := seed.EnsureAuth(context.Background(), st, authSvc); err != nil {
		t.Fatal(err)
	}
	svc := content.New(st, schema.NewRegistry(), []string{"zh", "en"})
	med := media.NewLocalStore(filepath.Join(cfg.Server.DataDir, "media"), "/media")
	if err := seed.Run(context.Background(), st, svc, med); err != nil {
		t.Fatal(err)
	}
	// seed 建了 demo 菜单，测试各自建菜单断言渲染；先清空保证 firstMenu 命中的是测试自身菜单
	clearMenus(t, st)
	srv, err := New(cfg, testRuntime(t, cfg, st), st, svc, reg, theme.NewLoader(themesDir, reg), authSvc, med)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// TASK-05-C-FIX HIGH-1：显式空串清空后，前台与 SEO 不得回退到 YAML 默认值。
// 未设置（StoredSet=false）时才回退；env 覆盖优先级不变。
func TestExplicitClearPropagatesToFrontendAndSEO(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	cfg := srv.cfg
	cfg.Site.Theme = "default"
	ctx := context.Background()

	// 清空前：YAML 值生效
	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("首页 = %d", code)
	}
	if !strings.Contains(body, "测试站点") {
		t.Fatalf("清空前首页缺 YAML 站点名")
	}
	if code, sm := get(t, srv, "/sitemap.xml"); code != http.StatusOK {
		t.Fatalf("sitemap = %d", code)
	} else if !strings.Contains(sm, "example.com") {
		t.Fatalf("sitemap 异常: %s", sm)
	}

	// 后台显式清空站点名与描述（真实经过 RuntimeConfig.Save）
	empty := ""
	if _, err := srv.rc.Save(ctx, map[string]*string{"site_name": &empty, "site_description": &empty}); err != nil {
		t.Fatalf("save empty: %v", err)
	}

	// 前台：不再出现 YAML 站点名（空串生效，而非回退）
	code, body = get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("清空后首页 = %d", code)
	}
	if strings.Contains(body, "测试站点") {
		t.Errorf("清空后首页仍出现 YAML 站点名，说明空串未生效（HIGH-1 回归）")
	}
	if strings.Contains(body, "测试描述") {
		t.Errorf("清空后首页仍出现 YAML 站点描述，说明空串未生效（HIGH-1 回归）")
	}

	// SEO：og:site_name / description 也不得回退
	code, body = get(t, srv, "/")
	if strings.Contains(body, `content="测试站点"`) {
		t.Errorf("清空后 SEO meta 仍回退 YAML 站点名（HIGH-1 回归）")
	}

	// 联系方式清空：悬浮入口隐藏
	if _, err := srv.rc.Save(ctx, map[string]*string{"contact_phone": &empty, "contact_email": &empty}); err != nil {
		t.Fatalf("save empty contact: %v", err)
	}
	_, body = get(t, srv, "/")
	if strings.Contains(body, "float-phone") || strings.Contains(body, "float-email") {
		t.Errorf("联系方式清空后悬浮入口仍渲染（空串未生效）")
	}

	// 未设置字段仍保持“未设置”：保存其他字段不得把从未写入 DB 的字段标成已设置
	for _, k := range []string{"company_name", "contact_address", "wechat_qr", "whatsapp_number"} {
		if f := srv.rc.Snapshot().Fields[k]; f.ExplicitSet() {
			t.Errorf("%s 从未写入 DB 却 ExplicitSet=true: %+v", k, f)
		}
	}
}

func get(t *testing.T, srv *Server, path string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, r)
	resp := w.Result()
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// getRedirect 发起请求并返回状态码与 Location，用于校验 301 归一。
func getRedirect(t *testing.T, srv *Server, path string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, r)
	resp := w.Result()
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

// buildBareServer 构造不带 seed 数据的 server，用于只验证 URL 形态/重定向的用例。
func buildBareServer(t *testing.T, defLang string, prefixDefault bool) *Server {
	t.Helper()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	langs := []string{"en", "zh"}
	reg, err := i18n.New(langs, defLang, prefixDefault)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.Addr = ":0"
	cfg.Server.DataDir = t.TempDir()
	cfg.Database.Driver = "sqlite"
	cfg.Site.Name = "测试站点"
	cfg.Site.URL = "https://example.com"
	cfg.Site.Description = "测试描述"
	cfg.Site.DefaultLang = defLang
	cfg.Site.Languages = langs
	cfg.Site.PrefixDefault = prefixDefault
	cfg.Site.Theme = "default"
	cfg.Site.ThemesDir = "../../themes"
	cfg.Media.Driver = "local"

	authSvc := auth.New(st, time.Hour)
	if err := seed.EnsureAuth(context.Background(), st, authSvc); err != nil {
		t.Fatal(err)
	}
	svc := content.New(st, schema.NewRegistry(), langs)
	med := media.NewLocalStore(filepath.Join(cfg.Server.DataDir, "media"), "/media")
	srv, err := New(cfg, testRuntime(t, cfg, st), st, svc, reg, theme.NewLoader(cfg.Site.ThemesDir, reg), authSvc, med)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// TASK-04：/ 为唯一英文入口，/en 与 /en/* 必须一次 301 到无前缀地址（不允许两跳）。
func TestEnglishPrefixRedirect(t *testing.T) {
	srv := buildBareServer(t, "en", false)

	cases := []struct{ path, want string }{
		{"/en", "/"},
		{"/en/", "/"},
		{"/en/article", "/article"},
		{"/en/article/", "/article"},
		{"/en/article/page/2", "/article/page/2"},
		{"/en/category/products/chopper", "/category/products/chopper"},
	}
	for _, c := range cases {
		code, loc := getRedirect(t, srv, c.path)
		if code != http.StatusMovedPermanently {
			t.Errorf("%s = %d, want 301", c.path, code)
			continue
		}
		if loc != c.want {
			t.Errorf("%s Location = %q, want %q（不允许中间跳转）", c.path, loc, c.want)
		}
		// 目标本身必须不再 301（证明只有一跳）
		if code2, loc2 := getRedirect(t, srv, c.want); code2 == http.StatusMovedPermanently {
			t.Errorf("%s 仍会再跳一次到 %q，存在多跳", c.want, loc2)
		}
	}

	// 中文前缀保留：/zh 不得被剥离
	if code, loc := getRedirect(t, srv, "/zh"); code == http.StatusMovedPermanently && loc == "/" {
		t.Errorf("/zh 被错误地剥离语言前缀: %d %q", code, loc)
	}
	// 根路径直接 200
	if code, _ := get(t, srv, "/"); code != http.StatusOK {
		t.Errorf("/ = %d, want 200", code)
	}
	// 尾斜杠归一仍然生效
	if code, loc := getRedirect(t, srv, "/zh/"); code != http.StatusMovedPermanently || loc != "/zh" {
		t.Errorf("/zh/ = %d %q, want 301 /zh", code, loc)
	}
	// 查询串保留
	if code, loc := getRedirect(t, srv, "/en/article?x=1"); code != http.StatusMovedPermanently || loc != "/article?x=1" {
		t.Errorf("/en/article?x=1 = %d %q", code, loc)
	}
}

// TASK-04 回归：URLPath 去掉首页尾斜杠后，首页 CTA 不得产生 /zhcategory/... 这种缺斜杠链接。
func TestHomeCTAURLAfterURLPathChange(t *testing.T) {
	// 默认语言 en、无前缀：CTA 应为 /category/products
	en := buildBareServer(t, "en", false)
	code, body := get(t, en, "/")
	if code != http.StatusOK {
		t.Fatalf("en 首页 = %d", code)
	}
	if !strings.Contains(body, `href="/category/products"`) {
		t.Errorf("英文首页 CTA 链接错误: %s", body)
	}
	if strings.Contains(body, "//category/products") || strings.Contains(body, "/encategory") {
		t.Errorf("英文首页 CTA 出现拼接错误: %s", body)
	}

	// 同一实例下 /zh 带前缀：CTA 应为 /zh/category/products
	code, body = get(t, en, "/zh")
	if code != http.StatusOK {
		t.Fatalf("/zh = %d", code)
	}
	if !strings.Contains(body, `href="/zh/category/products"`) {
		t.Errorf("中文首页 CTA 链接错误: %s", body)
	}
	if strings.Contains(body, "/zhcategory") {
		t.Errorf("中文首页 CTA 出现缺斜杠拼接: %s", body)
	}
}

// TASK-04：默认语言为 en 且关闭前缀时，首页/中文首页 canonical 与 hreflang 形态正确。
func TestHomeURLShapeWithEnglishDefault(t *testing.T) {
	srv := buildBareServer(t, "en", false)
	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("/ = %d", code)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/"`) {
		t.Errorf("英文首页 canonical 应为 https://example.com/: %s", body)
	}
	if !strings.Contains(body, `hreflang="zh" href="https://example.com/zh"`) {
		t.Errorf("中文首页 hreflang 应为 /zh（不带尾斜杠）: %s", body)
	}
	if strings.Contains(body, "https://example.com//") {
		t.Errorf("出现双斜杠 URL: %s", body)
	}
	// 中文首页可达
	if code, _ := get(t, srv, "/zh"); code != http.StatusOK {
		t.Errorf("/zh = %d, want 200", code)
	}
}

func clearMenus(t *testing.T, st store.Store) {
	t.Helper()
	ctx := context.Background()
	for _, lang := range []string{"zh", "en"} {
		ms, err := st.MenuRepo().ListByLang(ctx, lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if err := st.MenuRepo().Delete(ctx, m.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestFrontendRoutes(t *testing.T) {
	// 用仓库内默认主题
	srv := buildTestServer(t, "../../themes")
	cfg := srv.cfg
	cfg.Site.Theme = "default"

	// 首页
	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("首页 = %d", code)
	}
	if !strings.Contains(body, "测试站点") {
		t.Errorf("首页缺站点名: %s", body)
	}

	// 文章详情（种子数据 zh）
	code, body = get(t, srv, "/article/hello-zh")
	if code != http.StatusOK {
		t.Fatalf("文章 = %d", code)
	}
	if !strings.Contains(body, "hreflang") {
		t.Errorf("缺 hreflang: %s", body)
	}
	if !strings.Contains(body, `href="https://example.com/en/article/hello-en"`) {
		t.Errorf("缺 en 前缀链接: %s", body)
	}
	// Product 页（种子 chopper-1 归属 products 顶级分类）渲染 Product JSON-LD
	code, body = get(t, srv, "/article/chopper-1")
	if code != http.StatusOK {
		t.Fatalf("产品文章 = %d", code)
	}
	if !strings.Contains(body, `"@type":"Product"`) {
		t.Errorf("产品页缺 Product schema: %s", body)
	}
	// final-fix：JSON-LD 未转义、x-default hreflang 齐备
	if !strings.Contains(body, `application/ld+json">{"@context"`) {
		t.Errorf("JSON-LD 缺失或被转义: %s", body)
	}
	if !strings.Contains(body, `hreflang="x-default"`) {
		t.Errorf("缺 x-default hreflang: %s", body)
	}

	// 英文前缀
	code, body = get(t, srv, "/en/article/hello-en")
	if code != http.StatusOK {
		t.Fatalf("英文文章 = %d", code)
	}
	if !strings.Contains(body, "Hello World") {
		t.Errorf("英文文章内容缺失: %s", body)
	}

	// 列表
	code, _ = get(t, srv, "/article")
	if code != http.StatusOK {
		t.Fatalf("列表 = %d", code)
	}

	// 404
	code, body = get(t, srv, "/article/not-exist")
	if code != http.StatusNotFound {
		t.Fatalf("404 文章 = %d", code)
	}
	if !strings.Contains(body, "404") {
		t.Errorf("404 页面缺失: %s", body)
	}
}

func TestFrontendMenus(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"

	ctx := context.Background()
	// 建 main 菜单（zh）：home + type:article + custom 二级
	items := `[{"label":"首页","type":"home","url":""},{"label":"文章","type":"type:article","url":"","children":[{"label":"关于","type":"custom","url":"/page/about"}]}]`
	if err := srv.store.MenuRepo().Create(ctx, &store.Menu{Name: "main", Lang: "zh", Items: items}); err != nil {
		t.Fatal(err)
	}

	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("首页 = %d", code)
	}
	// 渲染出菜单：首页链接、文章列表链接（带语言前缀）、二级下拉
	if !strings.Contains(body, `>首页</a>`) {
		t.Errorf("缺首页导航: %s", body)
	}
	if !strings.Contains(body, `/article`) {
		t.Errorf("缺文章导航: %s", body)
	}
	if !strings.Contains(body, `/page/about`) {
		t.Errorf("缺二级导航: %s", body)
	}
}

func TestFrontendMenuExternalURL(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"

	ctx := context.Background()
	// custom 项：外部绝对 URL、协议相对 URL 原样返回；相对路径仍走语言前缀逻辑
	items := `[{"label":"外链","type":"custom","url":"https://github.com/x"},{"label":"CDN","type":"custom","url":"//cdn.example.com/a"},{"label":"本地","type":"custom","url":"/page/about"}]`
	if err := srv.store.MenuRepo().Create(ctx, &store.Menu{Name: "main", Lang: "zh", Items: items}); err != nil {
		t.Fatal(err)
	}

	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("首页 = %d", code)
	}
	if !strings.Contains(body, `href="https://github.com/x"`) {
		t.Errorf("外部绝对 URL 未原样返回: %s", body)
	}
	if !strings.Contains(body, `href="//cdn.example.com/a"`) {
		t.Errorf("协议相对 URL 未原样返回: %s", body)
	}
	if !strings.Contains(body, `href="/page/about"`) {
		t.Errorf("相对路径导航缺失: %s", body)
	}
	if strings.Contains(body, `/zh/https://`) {
		t.Errorf("外部 URL 被拼上语言前缀: %s", body)
	}
}

func TestFrontendMenuArbitraryName(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"

	ctx := context.Background()
	// 复现用户 bug：菜单名不是 main（如 products），应仍被主导航渲染
	items := `[{"label":"产品中心","type":"type:page","url":""}]`
	if err := srv.store.MenuRepo().Create(ctx, &store.Menu{Name: "products", Lang: "zh", Items: items}); err != nil {
		t.Fatal(err)
	}

	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("首页 = %d", code)
	}
	if !strings.Contains(body, `>产品中心</a>`) {
		t.Errorf("任意名菜单未渲染（nav.html 硬编码 main?）: %s", body)
	}
	if !strings.Contains(body, `href="/page"`) {
		t.Errorf("菜单项 /page 链接缺失: %s", body)
	}
}

func TestSEOEndpoints(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"

	code, body := get(t, srv, "/sitemap.xml")
	if code != http.StatusOK || !strings.Contains(body, "/article/hello-zh") {
		t.Errorf("sitemap = %d %s", code, body)
	}
	if !strings.Contains(body, "/en/article/hello-en") {
		t.Errorf("sitemap 缺英文: %s", body)
	}

	code, body = get(t, srv, "/robots.txt")
	if code != http.StatusOK || !strings.Contains(body, "Sitemap:") {
		t.Errorf("robots = %d %s", code, body)
	}
}

func TestThemeStatic(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	code, body := get(t, srv, "/themes/default/css/main.css")
	if code != http.StatusOK || !strings.Contains(body, ":root") {
		t.Errorf("主题静态资源 = %d", code)
	}
	// 路径穿越防护
	code, _ = get(t, srv, "/themes/default/static/../../config.yaml")
	if code != http.StatusNotFound {
		t.Errorf("路径穿越 = %d, want 404", code)
	}
}

// TASK-04：列表分页改为路径式 /<type>/page/N，且第一页归一、非法页码 404。
func TestListPagination(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	// article 类型的 category 字段必填，取 seed 自带的 news 分类
	newsCat, err := srv.store.CategoryRepo().GetBySlug(ctx, "news")
	if err != nil {
		t.Fatalf("取 news 分类: %v", err)
	}
	// 造 12 篇已发布文章，保证第 2 页真实存在（seed 自带内容不足 11 篇）
	for i := 1; i <= 12; i++ {
		e, err := srv.content.Create(ctx, "article", "zh", map[string]any{
			"title": fmt.Sprintf("分页文章 %02d", i), "slug": fmt.Sprintf("page-post-%02d", i),
			"content": "<p>正文</p>", "category": strconv.FormatInt(newsCat.ID, 10),
			"published_on": "2026-01-15",
		}, 0)
		if err != nil {
			t.Fatalf("创建第 %d 篇: %v", i, err)
		}
		if err := srv.content.SetStatus(ctx, e.Content.ID, "published"); err != nil {
			t.Fatal(err)
		}
	}

	// 第 1 页（规范地址）
	code, body := get(t, srv, "/article")
	if code != http.StatusOK {
		t.Fatalf("/article = %d", code)
	}
	if !strings.Contains(body, "class=\"pager\"") {
		t.Errorf("列表页缺分页器: %s", body)
	}
	if !strings.Contains(body, `href="/article/page/2"`) {
		t.Errorf("分页链接应为 /article/page/2: %s", body)
	}
	if strings.Contains(body, `href="/article?page=2"`) {
		t.Errorf("分页链接不应再使用查询参数形式: %s", body)
	}

	// 第 2 页
	code, body = get(t, srv, "/article/page/2")
	if code != http.StatusOK {
		t.Fatalf("/article/page/2 = %d", code)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/article/page/2"`) {
		t.Errorf("第 2 页 canonical 错误: %s", body)
	}
	if !strings.Contains(body, `<span class="current">2</span>`) {
		t.Errorf("第 2 页未标记当前页: %s", body)
	}

	// 第 1 页的路径形式 301 归一到规范地址
	code, loc := getRedirect(t, srv, "/article/page/1")
	if code != http.StatusMovedPermanently || loc != "/article" {
		t.Errorf("/article/page/1 = %d %q, want 301 /article", code, loc)
	}

	// 非法 / 越界页码
	for _, p := range []string{"/article/page/0", "/article/page/-1", "/article/page/abc", "/article/page/999"} {
		if code, _ := get(t, srv, p); code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, code)
		}
	}

	// 旧查询参数形式仍可用（不破坏既有链接），但 canonical 指向路径式规范地址
	code, body = get(t, srv, "/article?page=2")
	if code != http.StatusOK {
		t.Fatalf("/article?page=2 = %d", code)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/article/page/2"`) {
		t.Errorf("?page=2 的 canonical 应指向 /article/page/2: %s", body)
	}
}

// TASK-04：分类归档页必须真实分页（此前一次拉 1000 条并把 Page 写死为 1，分页器全 404）。
func TestFrontendCategoryPagination(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	cat := &store.Category{Name: "新闻", Slug: "demo-news"}
	if err := srv.store.CategoryRepo().Create(ctx, cat); err != nil {
		t.Fatal(err)
	}
	other := &store.Category{Name: "其他", Slug: "demo-other"}
	if err := srv.store.CategoryRepo().Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	// 12 篇归属 demo-news，1 篇归属 demo-other（用于验证分类间数据隔离）
	for i := 1; i <= 12; i++ {
		e, err := srv.content.Create(ctx, "article", "zh", map[string]any{
			"title": fmt.Sprintf("分类文章 %02d", i), "slug": fmt.Sprintf("cat-post-%02d", i),
			"content": "<p>正文</p>", "category": strconv.FormatInt(cat.ID, 10),
			"published_on": "2026-01-15",
		}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.content.SetStatus(ctx, e.Content.ID, "published"); err != nil {
			t.Fatal(err)
		}
	}
	o, err := srv.content.Create(ctx, "article", "zh", map[string]any{
		"title": "其他分类文章", "slug": "other-post",
		"content": "<p>正文</p>", "category": strconv.FormatInt(other.ID, 10),
		"published_on": "2026-01-15",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.content.SetStatus(ctx, o.Content.ID, "published"); err != nil {
		t.Fatal(err)
	}

	// 第一页：200，分页器出现，链接带正确分类 slug
	code, body := get(t, srv, "/category/demo-news")
	if code != http.StatusOK {
		t.Fatalf("/category/demo-news = %d", code)
	}
	if !strings.Contains(body, "class=\"pager\"") {
		t.Errorf("分类页缺分页器: %s", body)
	}
	if !strings.Contains(body, `href="/category/demo-news/page/2"`) {
		t.Errorf("分页链接应含分类 slug: %s", body)
	}
	if strings.Contains(body, `href="/category/page/2"`) {
		t.Errorf("出现缺 slug 的死链 /category/page/2: %s", body)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/category/demo-news"`) {
		t.Errorf("第 1 页 canonical 错误: %s", body)
	}

	// 第二页：200，canonical 保留 slug 与页码
	code, body = get(t, srv, "/category/demo-news/page/2")
	if code != http.StatusOK {
		t.Fatalf("/category/demo-news/page/2 = %d", code)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/category/demo-news/page/2"`) {
		t.Errorf("第 2 页 canonical 应含 slug 与页码: %s", body)
	}
	if !strings.Contains(body, `<span class="current">2</span>`) {
		t.Errorf("第 2 页未标记当前页: %s", body)
	}
	// 第二页只应包含本分类数据
	if strings.Contains(body, "其他分类文章") {
		t.Errorf("第 2 页混入其他分类内容: %s", body)
	}
	// 分页页的 hreflang 不应指向不存在的分页（zh 只有 2 页，en 无数据）
	if strings.Contains(body, `/en/category/demo-news/page/2`) {
		t.Errorf("hreflang 指向了不存在的 en 第 2 页: %s", body)
	}

	// 分类第一页路径形式 301 归一
	code, loc := getRedirect(t, srv, "/category/demo-news/page/1")
	if code != http.StatusMovedPermanently || loc != "/category/demo-news" {
		t.Errorf("/category/demo-news/page/1 = %d %q, want 301 /category/demo-news", code, loc)
	}
	// 越界页码 404
	if code, _ := get(t, srv, "/category/demo-news/page/99"); code != http.StatusNotFound {
		t.Errorf("/category/demo-news/page/99 = %d, want 404", code)
	}
	// 不存在的分类 404
	if code, _ := get(t, srv, "/category/nope"); code != http.StatusNotFound {
		t.Errorf("/category/nope = %d, want 404", code)
	}
	// 子分类层级仍可用
	if code, _ := get(t, srv, "/category/demo-news/page"); code != http.StatusNotFound {
		t.Errorf("/category/demo-news/page = %d, want 404", code)
	}
}

func TestFrontendCategoryPage(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	// 建分类
	cat := &store.Category{Name: "新闻", Slug: "demo-news"}
	if err := srv.store.CategoryRepo().Create(ctx, cat); err != nil {
		t.Fatal(err)
	}
	// 建一篇含分类的已发布文章
	e, err := srv.content.Create(ctx, "article", "zh", map[string]any{
		"title": "分类文章", "slug": "cat-post",
		"content": "<p>正文</p>", "category": strconv.FormatInt(cat.ID, 10), // category 字段存分类 id
		"published_on": "2026-01-15",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.content.SetStatus(ctx, e.Content.ID, "published"); err != nil {
		t.Fatal(err)
	}
	// 访问 /category/demo-news
	code, body := get(t, srv, "/category/demo-news")
	if code != http.StatusOK {
		t.Fatalf("/category/demo-news = %d", code)
	}
	if !strings.Contains(body, "分类文章") {
		t.Errorf("归档页未渲染该分类文章: %s", body)
	}
	// 不存在的分类 → 404
	code, _ = get(t, srv, "/category/nope")
	if code != http.StatusNotFound {
		t.Errorf("/category/nope = %d, want 404", code)
	}
}

// Task3：任意段路径 + 递归聚合 + 子分类导航 + EntryCategoryURL
func TestFrontendSubcategories(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	// 用 seed 已建的 产品(products) 顶级分类 与 斩拌机(chopper) 子分类
	products, err := srv.store.CategoryRepo().GetBySlug(ctx, "products")
	if err != nil {
		t.Fatal(err)
	}
	chopper, err := srv.store.CategoryRepo().GetBySlug(ctx, "chopper")
	if err != nil {
		t.Fatal(err)
	}
	if chopper.ParentID != products.ID {
		t.Fatalf("seed chopper ParentID = %d, want %d", chopper.ParentID, products.ID)
	}
	// 一篇 article 归 chopper
	e, err := srv.content.Create(ctx, "article", "zh", map[string]any{
		"title": "斩拌机文章", "slug": "chopper-post",
		"content": "<p>正文</p>", "category": strconv.FormatInt(chopper.ID, 10),
		"published_on": "2026-01-15",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.content.SetStatus(ctx, e.Content.ID, "published"); err != nil {
		t.Fatal(err)
	}
	// 子分类归档页：GET /category/products/chopper → 200，含 chopper 文章标题
	code, body := get(t, srv, "/category/products/chopper")
	if code != http.StatusOK {
		t.Fatalf("/category/products/chopper = %d", code)
	}
	if !strings.Contains(body, "斩拌机文章") {
		t.Errorf("子分类归档页未渲染文章: %s", body)
	}
	// 父分类聚合（子孙）：GET /category/products → 200，聚合显示 chopper 文章
	code, body = get(t, srv, "/category/products")
	if code != http.StatusOK {
		t.Fatalf("/category/products = %d", code)
	}
	if !strings.Contains(body, "斩拌机文章") {
		t.Errorf("父分类聚合未显示子孙分类文章: %s", body)
	}
	if !strings.Contains(body, `class="sub-cat"`) {
		t.Errorf("父分类未渲染子分类导航: %s", body)
	}
	if !strings.Contains(body, `href="/category/products/chopper"`) {
		t.Errorf("子分类导航 URL 错误: %s", body)
	}
	// 超深路径 → 404
	code, _ = get(t, srv, "/category/products/chopper/x/y")
	if code != http.StatusNotFound {
		t.Errorf("/category/products/chopper/x/y = %d, want 404", code)
	}
	// 未知顶级 → 404
	code, _ = get(t, srv, "/category/nope")
	if code != http.StatusNotFound {
		t.Errorf("/category/nope = %d, want 404", code)
	}
	// 详情页：含 EntryCategory 与 /category/products/chopper 链接
	code, body = get(t, srv, "/article/chopper-post")
	if code != http.StatusOK {
		t.Fatalf("/article/chopper-post = %d", code)
	}
	if !strings.Contains(body, "斩拌机") {
		t.Errorf("详情页缺分类名: %s", body)
	}
	if !strings.Contains(body, `href="/category/products/chopper"`) {
		t.Errorf("详情页缺 EntryCategoryURL: %s", body)
	}
}

// I2（TASK-04 更新）：归档内容超过 defaultPerPage(10) 时必须渲染分页器，
// 且分页链接不得指向不存在的 /category/page/N。
// 旧实现把 data.TypeName 写死为 "category"、Page 写死为 1，分页器生成缺 slug 的死链，
// 当时的规避手段是「分类页干脆不渲染分页器」；TASK-04 改为真实分页后，
// 断言方向反转为「必须有分页器且链接必须带分类 slug」。
func TestFrontendCategoryPageNoDeadPagerLinks(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	cat := &store.Category{Name: "新闻", Slug: "demo-news"}
	if err := srv.store.CategoryRepo().Create(ctx, cat); err != nil {
		t.Fatal(err)
	}
	// 建 11 篇该分类下的已发布文章（> defaultPerPage）
	for i := 1; i <= 11; i++ {
		e, err := srv.content.Create(ctx, "article", "zh", map[string]any{
			"title": fmt.Sprintf("分类文章 %d", i), "slug": fmt.Sprintf("cat-post-%d", i),
			"content": "<p>正文</p>", "category": strconv.FormatInt(cat.ID, 10),
			"published_on": "2026-01-15",
		}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.content.SetStatus(ctx, e.Content.ID, "published"); err != nil {
			t.Fatal(err)
		}
	}
	code, body := get(t, srv, "/category/demo-news")
	if code != http.StatusOK {
		t.Fatalf("/category/demo-news = %d", code)
	}
	if !strings.Contains(body, "class=\"pager\"") {
		t.Errorf("归档页应有分页器: %s", body)
	}
	if strings.Contains(body, "/category/page/") {
		t.Errorf("归档页出现分页死链 /category/page/: %s", body)
	}
	if !strings.Contains(body, `href="/category/demo-news/page/2"`) {
		t.Errorf("分页链接必须带分类 slug: %s", body)
	}
}

func TestAdminAPIE2E(t *testing.T) {
	// 测试禁用 seed 封面图网络下载
	t.Setenv("DULIZHAN_SEED_NO_DOWNLOAD", "1")
	// 独立构造 server：注入 auth/media
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := i18n.New([]string{"zh", "en"}, "zh", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.Addr = ":0"
	cfg.Server.DataDir = t.TempDir()
	cfg.Database.Driver = "sqlite"
	cfg.Site.Name = "测试站点"
	cfg.Site.URL = "https://example.com"
	cfg.Site.Description = "描述"
	cfg.Site.DefaultLang = "zh"
	cfg.Site.Languages = []string{"zh", "en"}
	cfg.Site.Theme = "default"
	cfg.Site.ThemesDir = "../../themes"
	cfg.Media.Driver = "local"

	authSvc := auth.New(st, time.Hour)
	svc := content.New(st, schema.NewRegistry(), []string{"zh", "en"})
	if err := seed.EnsureAuth(context.Background(), st, authSvc); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(context.Background(), st, svc, media.NewLocalStore(t.TempDir(), "/media")); err != nil {
		t.Fatal(err)
	}
	srv := rebuildServer(t, cfg, st, svc, reg, authSvc)

	// 登录
	r := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"admin123"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("login = %d %s", w.Code, w.Body.String())
	}
	var lr struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &lr)
	tok := lr.Data.Token

	// 建类型 + 建内容 + 发布
	authReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		srv.engine.ServeHTTP(w, req)
		return w
	}
	// Fix Report ①：title 字段带 indexed:true，Content.Title 才会被填充
	w = authReq(http.MethodPost, "/api/content-types", `{"name":"note","label":"笔记","fields":[{"name":"title","label":"标题","type":"text","required":true,"indexed":true}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create type = %d %s", w.Code, w.Body.String())
	}
	w = authReq(http.MethodPost, "/api/content", `{"type":"note","lang":"zh","data":{"title":"接口发布的内容"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create content = %d %s", w.Code, w.Body.String())
	}
	var cr struct {
		Data struct {
			Content struct {
				Content struct {
					ID int64 `json:"id"`
				} `json:"content"`
			} `json:"content"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &cr)
	id := cr.Data.Content.Content.ID
	w = authReq(http.MethodPost, fmt.Sprintf("/api/content/%d/publish", id), "")
	if w.Code != http.StatusOK {
		t.Fatalf("publish = %d %s", w.Code, w.Body.String())
	}

	// 前台可访问该类型页面（Fix Report ②：同时校验 200 且渲染出内容标题）
	r2 := httptest.NewRequest(http.MethodGet, "/note", nil)
	w2 := httptest.NewRecorder()
	srv.engine.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Errorf("note list = %d", w2.Code)
	}
	if !strings.Contains(w2.Body.String(), "接口发布的内容") {
		t.Errorf("note 列表未渲染 API 发布的内容: %s", w2.Body.String())
	}
}

func TestHomeCategoryItems(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	ctx := context.Background()

	// products 分类含子分类（chopper/sausage-machine/mixer），聚合应为 5 篇
	items := srv.homeCategoryItems(ctx, "article", "zh", "products", 10)
	got := map[string]bool{}
	for _, it := range items {
		got[it.Content.Slug] = true
	}
	for _, slug := range []string{"chopper-1", "sausage-machine-1", "mixer-1", "products-1", "products-2"} {
		if !got[slug] {
			t.Errorf("products 分类聚合缺 %s", slug)
		}
	}

	// news 分类应为 3 篇
	news := srv.homeCategoryItems(ctx, "article", "zh", "news", 10)
	newsSlugs := map[string]bool{}
	for _, it := range news {
		newsSlugs[it.Content.Slug] = true
	}
	for _, slug := range []string{"news-1", "news-2", "hello-zh"} {
		if !newsSlugs[slug] {
			t.Errorf("news 分类聚合缺 %s", slug)
		}
	}

	// 不存在的分类返回 nil
	if srv.homeCategoryItems(ctx, "article", "zh", "not-exist", 10) != nil {
		t.Errorf("不存在分类应返回 nil")
	}
}

func TestCategoryCanonicalUsesSlugChain(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	chopper, err := srv.store.CategoryRepo().GetBySlug(ctx, "chopper")
	if err != nil {
		t.Fatalf("chopper 分类: %v", err)
	}
	// 给 chopper 挂一篇已发布内容
	catID := strconv.FormatInt(chopper.ID, 10)
	_, err = srv.content.Create(ctx, "article", "zh", map[string]any{
		"title": "斩拌机Z", "slug": "chopper-z", "category": catID, "content": "<p>x</p>",
		"published_on": "2026-01-15",
	}, 1)
	if err != nil {
		t.Fatalf("创建内容: %v", err)
	}
	code, body := get(t, srv, "/category/products/chopper")
	if code != http.StatusOK {
		t.Fatalf("/category/products/chopper = %d", code)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/category/products/chopper"`) {
		t.Errorf("分类页 canonical 应指向 slug 链: %s", body)
	}
	if strings.Contains(body, "%e6%96%a9") {
		t.Errorf("canonical 出现 URL 编码分类名: %s", body)
	}
}

func TestTrailingSlashRedirectsToNoSlash(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	req := httptest.NewRequest(http.MethodGet, "https://example.com/article/hello-zh/", nil)
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, req)
	resp := w.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently {
		t.Fatalf("/article/hello-zh/ = %d, want 301", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/article/hello-zh" {
		t.Errorf("Location = %q, want /article/hello-zh", loc)
	}
	// 根路径不受影响
	req2 := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	w2 := httptest.NewRecorder()
	srv.engine.ServeHTTP(w2, req2)
	if w2.Result().StatusCode != http.StatusOK {
		t.Errorf("根路径应保持 200: %d", w2.Result().StatusCode)
	}
	// query 保留
	req3 := httptest.NewRequest(http.MethodGet, "https://example.com/article/hello-zh/?a=1", nil)
	w3 := httptest.NewRecorder()
	srv.engine.ServeHTTP(w3, req3)
	resp3 := w3.Result()
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusMovedPermanently {
		t.Fatalf("/article/hello-zh/?a=1 = %d, want 301", resp3.StatusCode)
	}
	if loc := resp3.Header.Get("Location"); loc != "/article/hello-zh?a=1" {
		t.Errorf("Location = %q, want /article/hello-zh?a=1", loc)
	}
}

func TestSitemapIncludesHomeAndCategories(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	code, body := get(t, srv, "/sitemap.xml")
	if code != http.StatusOK {
		t.Fatalf("sitemap = %d", code)
	}
	for _, want := range []string{
		"https://example.com/",
		"https://example.com/category/products",
		"https://example.com/category/news",
		"https://example.com/article/hello-zh",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("sitemap 缺 %q", want)
		}
	}
}

// Task5：前台分类名按语言本地化（zh 用 Name，en 用 NameEn，空回退 Name）
func TestCategoryTitleLocalized(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	// 给 demo 分类回填英文名（模拟 seed 已生效）
	for _, c := range []struct{ slug, en string }{
		{"products", "Products"}, {"news", "News"}, {"about", "About"},
		{"chopper", "Chopper"}, {"sausage-machine", "Sausage Machine"}, {"mixer", "Mixer"},
	} {
		cat, err := srv.store.CategoryRepo().GetBySlug(ctx, c.slug)
		if err != nil {
			continue
		}
		cat.NameEn = c.en
		if err := srv.store.CategoryRepo().Update(ctx, &cat); err != nil {
			t.Fatalf("回填 %s: %v", c.slug, err)
		}
	}
	// en 分类页 title 英文（buildTestServer 品牌名为「测试站点」，en 回退同名）
	code, body := get(t, srv, "/en/category/products")
	if code != http.StatusOK {
		t.Fatalf("/en/category/products = %d", code)
	}
	if !strings.Contains(body, "<title>Products - 测试站点</title>") {
		t.Errorf("en 分类页 title 应为英文: %s", body)
	}
	if !strings.Contains(body, ">Chopper<") {
		t.Errorf("en 子分类导航应显示英文名: %s", body)
	}
	// zh 分类页 title 中文
	code, body = get(t, srv, "/category/products")
	if code != http.StatusOK {
		t.Fatalf("/category/products = %d", code)
	}
	if !strings.Contains(body, "<title>产品 - 测试站点</title>") {
		t.Errorf("zh 分类页 title 应为中文: %s", body)
	}
}

func TestCategoryDescriptionLocalized(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	cat, err := srv.store.CategoryRepo().GetBySlug(ctx, "products")
	if err != nil {
		t.Fatal(err)
	}
	cat.Description = "中文分类简介"
	cat.DescriptionEn = "English category introduction"
	if err := srv.store.CategoryRepo().Update(ctx, &cat); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"/category/products": cat.Description, "/en/category/products": cat.DescriptionEn} {
		code, body := get(t, srv, path)
		for _, attr := range []string{`name="description"`, `property="og:description"`} {
			if code != http.StatusOK || !strings.Contains(body, attr+` content="`+want+`"`) {
				t.Errorf("%s: %s 缺少对应语言的摘要", path, attr)
			}
		}
	}
}

func TestEntryCategoryNameLocalized(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	ctx := context.Background()
	cat, err := srv.store.CategoryRepo().GetBySlug(ctx, "chopper")
	if err != nil {
		t.Fatalf("chopper: %v", err)
	}
	cat.NameEn = "Chopper"
	if err := srv.store.CategoryRepo().Update(ctx, &cat); err != nil {
		t.Fatal(err)
	}
	// en 详情页：面包屑/EntryCategory 用英文
	code, body := get(t, srv, "/en/article/chopper-1-en")
	if code != http.StatusOK {
		t.Fatalf("en 详情 = %d", code)
	}
	if !strings.Contains(body, `"Chopper"`) {
		t.Errorf("en 详情页分类名应为英文 Chopper: %s", body)
	}
}

func TestHomeProductCardsLinkToCategory(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	code, body := get(t, srv, "/")
	if code != http.StatusOK {
		t.Fatalf("首页 = %d", code)
	}
	if !strings.Contains(body, `href="/category/products/chopper"`) {
		t.Errorf("首页产品卡片应链接到分类归档 /category/products/chopper: %s", body)
	}
}

func TestContactShortURL(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	code, body := get(t, srv, "/contact")
	if code != http.StatusOK {
		t.Fatalf("/contact = %d", code)
	}
	if !strings.Contains(body, "info@example.com") {
		t.Errorf("/contact 应渲染联系我们内容: %s", body)
	}
	if !strings.Contains(body, `rel="canonical" href="https://example.com/contact"`) {
		t.Errorf("canonical 应为短地址 /contact: %s", body)
	}
	// /contact/contact 的 canonical 也应指向短地址
	code2, body2 := get(t, srv, "/contact/contact")
	if code2 != http.StatusOK {
		t.Fatalf("/contact/contact = %d", code2)
	}
	if !strings.Contains(body2, `rel="canonical" href="https://example.com/contact"`) {
		t.Errorf("/contact/contact canonical 应为 /contact: %s", body2)
	}
	// sitemap 收录短地址，不含 /contact/contact
	_, sm := get(t, srv, "/sitemap.xml")
	if !strings.Contains(sm, "https://example.com/contact</loc>") {
		t.Errorf("sitemap 应含短地址 /contact: %s", sm)
	}
	if strings.Contains(sm, "https://example.com/contact/contact") {
		t.Errorf("sitemap 不应含 /contact/contact: %s", sm)
	}
}

// rebuildServer：把 auth/media 注入 server 并重建引擎
func rebuildServer(t *testing.T, cfg *config.Config, st store.Store, svc *content.Service, reg *i18n.Registry, authSvc *auth.Service) *Server {
	t.Helper()
	med := media.NewLocalStore(filepath.Join(cfg.Server.DataDir, "media"), "/media")
	srv, err := New(cfg, testRuntime(t, cfg, st), st, svc, reg, theme.NewLoader(cfg.Site.ThemesDir, reg), authSvc, med)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// TestSiteNameTakeEffectImmediately 验证 TASK-05-C 核心验收点：后台保存 site_name 后前台即时生效。
func TestSiteNameTakeEffectImmediately(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default" // 使用仓库内真实主题
	if srv.rc == nil {
		t.Fatal("rc nil")
	}
	// 初始首页不含标记
	_, before := get(t, srv, "/")
	if strings.Contains(before, "GUIHENG_MARKER_7788") {
		t.Fatal("marker already present before save")
	}
	// 通过 RuntimeConfig 字段级保存改站点名（模拟后台 PATCH 落库后的行为）
	newName := "GUIHENG_MARKER_7788"
	if _, err := srv.rc.Save(context.Background(), map[string]*string{"site_name": &newName}); err != nil {
		t.Fatal(err)
	}
	_, after := get(t, srv, "/")
	if !strings.Contains(after, "GUIHENG_MARKER_7788") {
		t.Fatalf("site_name 保存后前台未生效；HTML 片段: %s", after[:min(len(after), 500)])
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestNoHardcodedContactInFrontend 验证阶段 E：旧硬编码联系方式不再出现在前台（默认空值隐藏入口）。
func TestNoHardcodedContactInFrontend(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	_, html := get(t, srv, "/")
	for _, old := range []string{"+86 18706678260", "sales@foodsequippro.com", "wa.me/85240947762", "Hi%20test"} {
		if strings.Contains(html, old) {
			t.Errorf("前台仍含旧硬编码联系方式 %q", old)
		}
	}
}

// TestContactInjectedIntoFrontend 验证配置化联系方式注入前台 + data-copy。
func TestContactInjectedIntoFrontend(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	srv.cfg.Site.Theme = "default"
	phone := "13900001111"
	if _, err := srv.rc.Save(context.Background(), map[string]*string{"contact_phone": &phone}); err != nil {
		t.Fatal(err)
	}
	_, html := get(t, srv, "/")
	if !strings.Contains(html, "13900001111") {
		t.Fatal("配置化电话未出现在前台")
	}
	if !strings.Contains(html, "data-copy=\"13900001111\"") {
		t.Fatal("data-copy 未注入")
	}
	if !strings.Contains(html, "tel:13900001111") {
		t.Fatal("tel: 链接未生成或被模板转义")
	}
}

// --- 首页品类卡片代表图（动态取数） ---

// coverCountStore 统计首页品类卡片取数涉及的仓储调用，用于证明没有 N+1。
type coverCountStore struct {
	store.Store
	cat *coverCountCategoryRepo
	con *coverCountContentRepo
}

func (c *coverCountStore) CategoryRepo() store.CategoryRepo { return c.cat }
func (c *coverCountStore) ContentRepo() store.ContentRepo   { return c.con }

type coverCountCategoryRepo struct {
	store.CategoryRepo
	queries int
}

func (r *coverCountCategoryRepo) GetBySlug(ctx context.Context, slug string) (store.Category, error) {
	r.queries++
	return r.CategoryRepo.GetBySlug(ctx, slug)
}

func (r *coverCountCategoryRepo) ListChildren(ctx context.Context, parentID int64) ([]store.Category, error) {
	r.queries++
	return r.CategoryRepo.ListChildren(ctx, parentID)
}

type coverCountContentRepo struct {
	store.ContentRepo
	t     *testing.T
	batch int
}

func (r *coverCountContentRepo) ListPublishedPayloadsByCategories(ctx context.Context, typeName, lang string, ids []int64) ([]string, error) {
	r.batch++
	return r.ContentRepo.ListPublishedPayloadsByCategories(ctx, typeName, lang, ids)
}

// 逐分类查询内容属于 N+1，一旦被调用立即判失败。
func (r *coverCountContentRepo) ListByTypeLangStatusCategory(ctx context.Context, typeName, lang, status string, categoryID int64, offset, limit int) ([]store.Content, error) {
	r.t.Errorf("出现逐分类内容查询（N+1）：categoryID=%d", categoryID)
	return nil, nil
}

// TestHomeProductCategoryCovers 验证品类代表图来自分类下已发布产品的封面，
// 且全部分类共用一次批量查询（无 N+1）；无产品/无封面的分类返回空串供模板回退渐变底。
func TestHomeProductCategoryCovers(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	ctx := context.Background()

	cs := &coverCountStore{
		Store: srv.store,
		cat:   &coverCountCategoryRepo{CategoryRepo: srv.store.CategoryRepo()},
		con:   &coverCountContentRepo{ContentRepo: srv.store.ContentRepo(), t: t},
	}
	srv.store = cs

	cats := srv.homeProductCategories(ctx, "zh", "products")
	if len(cats) == 0 {
		t.Fatal("种子数据应有产品子分类")
	}
	for _, c := range cats {
		if c.Cover == "" {
			t.Errorf("分类 %s 未取到代表图（种子产品均有封面）", c.Slug)
		}
	}

	// 分类自身 2 次查询 + 封面批量 1 次，与分类数量无关
	if cs.cat.queries != 2 {
		t.Errorf("分类查询 %d 次，期望 2 次", cs.cat.queries)
	}
	if cs.con.batch != 1 {
		t.Errorf("封面批量查询 %d 次，期望 1 次", cs.con.batch)
	}

	// 新增一个空分类（无产品）：Cover 必须为空串，由模板回退渐变底，不得报错或取到别分类的图
	products, err := srv.store.CategoryRepo().GetBySlug(ctx, "products")
	if err != nil {
		t.Fatal(err)
	}
	empty := &store.Category{Name: "空品类", Slug: "empty-family", ParentID: products.ID}
	if err := srv.store.CategoryRepo().Create(ctx, empty); err != nil {
		t.Fatal(err)
	}
	cats = srv.homeProductCategories(ctx, "zh", "products")
	for _, c := range cats {
		if c.Slug == "empty-family" && c.Cover != "" {
			t.Errorf("空分类不应有代表图，实际 %q", c.Cover)
		}
	}
}

// TestIsEmptyRichText 富文本"视觉空白"判定：
// 编辑器清空正文后写入的占位标签必须被识别为空，避免模板输出空的 .page-sub 撑高页头。
func TestIsEmptyRichText(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want bool
	}{
		{"nil", nil, true},
		{"空串", "", true},
		{"纯空格", "   \n\t ", true},
		{"wangEditor 占位", "<p><br></p>", true},
		{"嵌套占位", "<p><br/></p><p></p>", true},
		{"空 div 带属性", `<div class="x">  </div>`, true},
		{"nbsp 占位", "<p>&nbsp;</p>", true},
		{"数字实体 nbsp", "<p>&#160;</p>", true},
		{"十六进制实体 nbsp", "<p>&#xa0;</p>", true},
		{"多个占位段落", "<p><br></p>\n<p><br></p>", true},
		{"有文字", "<p>你好</p>", false},
		{"有英文", "<p>Steam</p>", false},
		{"文字带标签", "<h1>标题</h1><p>正文</p>", false},
		{"非字符串", 123, false},
		// 媒体标签必须有视觉产出，不得判空（避免"只放一张图的正文"被整块隐藏）
		{"只有图片", `<p><img src="/media/a.png"></p>`, false},
		{"图片带alt", `<p><img src="/media/a.png" alt="设备"></p>`, false},
		{"图片+图注", `<p><img src="/media/a.png"></p><p>图1 外观</p>`, false},
		{"视频", `<video src="/media/v.mp4"></video>`, false},
		{"iframe嵌入", `<iframe src="https://example.com"></iframe>`, false},
		{"svg图形", `<svg><rect/></svg>`, false},
		{"audio音频", `<audio src="/media/a.mp3"></audio>`, false},
		{"picture响应式图", `<picture><source srcset="/a.webp"><img src="/a.png"></picture>`, false},
	}
	for _, c := range cases {
		if got := isEmptyRichText(c.in); got != c.want {
			t.Errorf("%s: isEmptyRichText(%#v) = %v, 期望 %v", c.name, c.in, got, c.want)
		}
	}
}
