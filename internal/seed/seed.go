package seed

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dulizhan/internal/auth"
	"dulizhan/internal/content"
	"dulizhan/internal/media"
	"dulizhan/internal/schema"
	"dulizhan/internal/store"
)

// Run 创建内置内容类型、分类与演示内容（幂等：已存在则跳过）。
func Run(ctx context.Context, st store.Store, svc *content.Service, med media.MediaStore) error {
	article := schema.ContentType{
		Name:  "article",
		Label: "文章",
		Fields: []schema.Field{
			{Name: "title", Label: "标题", Type: schema.TypeText, Required: true, Indexed: true, Translatable: true},
			{Name: "slug", Label: "别名", Type: schema.TypeSlug, Translatable: true},
			{Name: "excerpt", Label: "摘要", Type: schema.TypeTextarea, Translatable: true},
			{Name: "content", Label: "正文", Type: schema.TypeRichText, Required: true, Translatable: true},
			{Name: "cover", Label: "封面图", Type: schema.TypeImage},
			{Name: "published_on", Label: "发布日期", Type: schema.TypeDate, Required: true},
			{Name: "category", Label: "分类", Type: schema.TypeRelation, RelationType: "category", Required: true},
		},
	}
	if _, err := svc.GetType(ctx, "article"); err != nil {
		if err := svc.CreateType(ctx, &article); err != nil {
			return fmt.Errorf("创建内容类型 article: %w", err)
		}
	}

	page := schema.ContentType{
		Name:  "page",
		Label: "页面",
		Fields: []schema.Field{
			{Name: "title", Label: "标题", Type: schema.TypeText, Required: true, Indexed: true, Translatable: true},
			{Name: "slug", Label: "别名", Type: schema.TypeSlug, Translatable: true},
			{Name: "content", Label: "正文", Type: schema.TypeRichText, Required: true, Translatable: true},
		},
	}
	if _, err := svc.GetType(ctx, "page"); err != nil {
		if err := svc.CreateType(ctx, &page); err != nil {
			return fmt.Errorf("创建内容类型 page: %w", err)
		}
	}

	contact := schema.ContentType{
		Name:  "contact",
		Label: "联系我们",
		Fields: []schema.Field{
			{Name: "title", Label: "标题", Type: schema.TypeText, Required: true, Translatable: true},
			{Name: "slug", Label: "别名", Type: schema.TypeSlug, Translatable: true},
			{Name: "address", Label: "地址", Type: schema.TypeTextarea, Translatable: true},
			{Name: "phone", Label: "电话", Type: schema.TypeText},
			{Name: "email", Label: "邮箱", Type: schema.TypeText},
			{Name: "hours", Label: "营业时间", Type: schema.TypeText, Translatable: true},
			{Name: "map_embed", Label: "地图嵌入代码", Type: schema.TypeTextarea},
		},
	}
	if _, err := svc.GetType(ctx, "contact"); err != nil {
		if err := svc.CreateType(ctx, &contact); err != nil {
			return fmt.Errorf("创建内容类型 contact: %w", err)
		}
	}

	// quote 是询盘表单页（TASK-08 纳入 seed）。字段与 contact 同样走"标题+别名"，
	// 表单本身由主题模板 quote.html 渲染，内容只负责页面存在与标题。
	quote := schema.ContentType{
		Name:  "quote",
		Label: "获取报价",
		Fields: []schema.Field{
			{Name: "title", Label: "标题", Type: schema.TypeText, Required: true, Indexed: true, Translatable: true},
			{Name: "slug", Label: "别名", Type: schema.TypeSlug, Translatable: true},
		},
	}
	if _, err := svc.GetType(ctx, "quote"); err != nil {
		if err := svc.CreateType(ctx, &quote); err != nil {
			return fmt.Errorf("创建内容类型 quote: %w", err)
		}
	}

	// 建分类、演示文章与菜单（hello-zh/en 演示文章在分类建好后创建，见下）
	if err := seedDemoData(ctx, st, svc, med); err != nil {
		return err
	}

	// 演示首页文章 hello-zh（news 分类，双语同组）
	newsCat, err := st.CategoryRepo().GetBySlug(ctx, "news")
	if err != nil {
		return fmt.Errorf("查询 news 分类: %w", err)
	}
	if _, err := svc.GetPublishedBySlugLang(ctx, "article", "hello-zh", "zh"); err != nil {
		e, err := svc.Create(ctx, "article", "zh", map[string]any{
			"title": "你好，世界", "slug": "hello-zh",
			"excerpt": "这是第一篇中文示例文章", "content": "<p>欢迎使用 Dulizhan CMS。</p>",
			"published_on": "2026-01-15",
			"category":     fmt.Sprintf("%d", newsCat.ID),
		}, 0)
		if err != nil {
			return fmt.Errorf("创建示例文章 hello-zh: %w", err)
		}
		if err := svc.SetStatus(ctx, e.Content.ID, "published"); err != nil {
			return err
		}
		// en 为 zh 的同组翻译（同 content_id 翻译组）
		te, err := svc.CreateTranslation(ctx, "article", "en", e.Content.ContentID, map[string]any{
			"title": "Hello World", "slug": "hello-en",
			"excerpt": "The first sample article", "content": "<p>Welcome to Dulizhan CMS.</p>",
			"published_on": "2026-01-15",
			"category":     fmt.Sprintf("%d", newsCat.ID),
		}, content.Actor{UserID: 0, IsModerator: true})
		if err != nil {
			return fmt.Errorf("创建示例文章 hello-en 翻译: %w", err)
		}
		if err := svc.SetStatus(ctx, te.Content.ID, "published"); err != nil {
			return err
		}
	}
	return nil
}

// seedDemoData 建分类、双语演示文章与 main 菜单（幂等）。
func seedDemoData(ctx context.Context, st store.Store, svc *content.Service, med media.MediaStore) error {
	demoCategories := []struct{ Name, NameEn, Slug string }{
		{"新闻", "News", "news"}, {"关于", "About", "about"}, {"产品", "Products", "products"},
	}
	catIDs := map[string]int64{}
	for _, c := range demoCategories {
		if existing, err := st.CategoryRepo().GetBySlug(ctx, c.Slug); err == nil {
			if existing.NameEn == "" && c.NameEn != "" {
				existing.NameEn = c.NameEn
				if err := st.CategoryRepo().Update(ctx, &existing); err != nil {
					return fmt.Errorf("回填分类 %s 英文名: %w", c.Slug, err)
				}
			}
			catIDs[c.Slug] = existing.ID
			continue
		}
		cat := &store.Category{Name: c.Name, NameEn: c.NameEn, Slug: c.Slug}
		if err := st.CategoryRepo().Create(ctx, cat); err != nil {
			return fmt.Errorf("创建分类 %s: %w", c.Slug, err)
		}
		catIDs[c.Slug] = cat.ID
	}

	// 子分类（幂等：GetBySlug 已存在跳过），ParentID = 父分类 id
	subCategories := map[string][]struct{ Name, NameEn, Slug string }{
		"products": {{"斩拌机", "Chopper", "chopper"}, {"香肠机", "Sausage Machine", "sausage-machine"}, {"拌馅机", "Mixer", "mixer"}},
	}
	for parentSlug, subs := range subCategories {
		for _, sc := range subs {
			if existing, err := st.CategoryRepo().GetBySlug(ctx, sc.Slug); err == nil {
				if existing.NameEn == "" && sc.NameEn != "" {
					existing.NameEn = sc.NameEn
					if err := st.CategoryRepo().Update(ctx, &existing); err != nil {
						return fmt.Errorf("回填子分类 %s 英文名: %w", sc.Slug, err)
					}
				}
				catIDs[sc.Slug] = existing.ID
				continue
			}
			cat := &store.Category{Name: sc.Name, NameEn: sc.NameEn, Slug: sc.Slug, ParentID: catIDs[parentSlug]}
			if err := st.CategoryRepo().Create(ctx, cat); err != nil {
				return fmt.Errorf("创建子分类 %s: %w", sc.Slug, err)
			}
			catIDs[sc.Slug] = cat.ID
		}
	}

	// 演示文章（每分类 2-3 篇，zh 先建 + en 同组翻译）
	type demoArticle struct {
		Slug    string
		ZhTitle string
		ZhBody  string
		EnTitle string
		EnBody  string
	}
	demoContent := map[string][]demoArticle{
		"news": {
			{"news-1", "公司发布新一代产品", "<p>我们很高兴宣布新一代产品正式发布，带来更强大的性能与更友好的体验。</p>", "Company Launches Next-Gen Product", "<p>We are excited to announce the launch of our next-generation product with improved performance and UX.</p>"},
			{"news-2", "与行业伙伴达成战略合作", "<p>本次合作将整合双方优势，为用户提供更完整的解决方案。</p>", "Strategic Partnership Announced", "<p>This partnership combines our strengths to deliver a more complete solution.</p>"},
		},
		"about": {
			{"about-1", "关于我们", "<p>我们是一支专注创新的团队，致力于用技术创造价值。</p>", "About Us", "<p>We are an innovative team dedicated to creating value through technology.</p>"},
		},
		"products": {
			{"products-1", "旗舰产品一览", "<p>我们的旗舰产品系列涵盖多种场景，满足不同需求。</p>", "Flagship Products Overview", "<p>Our flagship product line covers multiple scenarios.</p>"},
			{"products-2", "新品评测", "<p>第三方评测对新产品给出了高度评价。</p>", "New Product Review", "<p>Third-party reviewers gave high marks to our new product.</p>"},
		},
		"chopper": {
			{"chopper-1", "斩拌机系列", "<p>高效斩拌，肉质细腻，适用于多种肉馅加工。</p>", "Chopper Series", "<p>Efficient chopping for fine, tender meat mixtures.</p>"},
		},
		"sausage-machine": {
			{"sausage-machine-1", "香肠机系列", "<p>自动灌肠成型，产能稳定，操作简便。</p>", "Sausage Machine Series", "<p>Automatic filling and forming with stable output.</p>"},
		},
		"mixer": {
			{"mixer-1", "拌馅机系列", "<p>搅拌均匀不伤馅料，适配多种配方。</p>", "Mixer Series", "<p>Even mixing that preserves ingredients for various recipes.</p>"},
		},
	}
	for catSlug, arts := range demoContent {
		for _, a := range arts {
			if _, err := svc.GetPublishedBySlugLang(ctx, "article", a.Slug, "zh"); err == nil {
				continue // 已存在
			}
			cover := downloadCover(ctx, med, "https://picsum.photos/seed/"+a.Slug+"/800/500")
			e, err := svc.Create(ctx, "article", "zh", map[string]any{
				"title": a.ZhTitle, "slug": a.Slug,
				"excerpt": firstSentence(a.ZhBody), "content": a.ZhBody,
				"category":     fmt.Sprintf("%d", catIDs[catSlug]),
				"cover":        cover,
				"published_on": "2026-01-15",
			}, 0)
			if err != nil {
				return fmt.Errorf("创建演示文章 %s: %w", a.Slug, err)
			}
			if err := svc.SetStatus(ctx, e.Content.ID, "published"); err != nil {
				return err
			}
			te, err := svc.CreateTranslation(ctx, "article", "en", e.Content.ContentID, map[string]any{
				"title": a.EnTitle, "slug": a.Slug + "-en",
				"excerpt": firstSentence(a.EnBody), "content": a.EnBody,
				"category":     fmt.Sprintf("%d", catIDs[catSlug]),
				"cover":        cover,
				"published_on": "2026-01-15",
			}, content.Actor{UserID: 0, IsModerator: true})
			if err != nil {
				return fmt.Errorf("创建演示翻译 %s-en: %w", a.Slug, err)
			}
			if err := svc.SetStatus(ctx, te.Content.ID, "published"); err != nil {
				return err
			}
		}
	}

	// hello-zh/en 归入 news 分类（若未设分类）
	if e, err := svc.GetPublishedBySlugLang(ctx, "article", "hello-zh", "zh"); err == nil {
		if e.Fields["category"] == nil {
			// 更新 payload 加分类——用 svc.Update 重存
			fields := e.Fields
			fields["category"] = fmt.Sprintf("%d", catIDs["news"])
			if _, err := svc.Update(ctx, e.Content.ID, fields); err != nil {
				return err
			}
		}
	}
	if e, err := svc.GetPublishedBySlugLang(ctx, "article", "hello-en", "en"); err == nil {
		if e.Fields["category"] == nil {
			fields := e.Fields
			fields["category"] = fmt.Sprintf("%d", catIDs["news"])
			if _, err := svc.Update(ctx, e.Content.ID, fields); err != nil {
				return err
			}
		}
	}

	// 联系我们单页（zh + en，幂等）
	if err := seedContactPage(ctx, svc); err != nil {
		return err
	}

	// 获取报价单页（zh + en，幂等，TASK-08）
	if err := seedQuotePage(ctx, svc); err != nil {
		return err
	}

	// main 菜单（zh/en 幂等）
	if err := seedMainMenu(ctx, st, "zh"); err != nil {
		return err
	}
	if err := seedMainMenu(ctx, st, "en"); err != nil {
		return err
	}
	// social 菜单（zh/en 幂等，预置社交平台占位）
	if err := seedSocialMenu(ctx, st, "zh"); err != nil {
		return err
	}
	if err := seedSocialMenu(ctx, st, "en"); err != nil {
		return err
	}
	return nil
}

// seedMainMenu 建 zh/en 的 main 菜单（幂等）。
func seedMainMenu(ctx context.Context, st store.Store, lang string) error {
	if menus, err := st.MenuRepo().ListByLang(ctx, lang); err == nil {
		for _, m := range menus {
			if m.Name == "main" {
				return nil // 已有
			}
		}
	}
	labels := map[string]struct{ Zh, En string }{
		"news":     {"新闻", "News"},
		"about":    {"关于", "About"},
		"products": {"产品", "Products"},
	}
	subLabels := map[string]struct{ Zh, En string }{
		"chopper":         {"斩拌机", "Chopper"},
		"sausage-machine": {"香肠机", "Sausage Machine"},
		"mixer":           {"拌馅机", "Mixer"},
	}
	home := "首页"
	if lang == "en" {
		home = "Home"
	}
	items := []store.MenuItem{{Label: home, Type: "home", URL: ""}}
	for _, slug := range []string{"news", "about", "products"} {
		label := labels[slug].Zh
		if lang == "en" {
			label = labels[slug].En
		}
		it := store.MenuItem{Label: label, Type: "custom", URL: "/category/" + slug}
		if slug == "about" {
			// 关于我们是单页：直接指向内容详情页，而非分类列表
			it.URL = "/article/about-1"
			if lang == "en" {
				it.URL = "/article/about-1-en"
			}
		}
		if slug == "products" {
			for _, sub := range []string{"chopper", "sausage-machine", "mixer"} {
				subLabel := subLabels[sub].Zh
				if lang == "en" {
					subLabel = subLabels[sub].En
				}
				it.Children = append(it.Children, store.MenuItem{Label: subLabel, Type: "custom", URL: "/category/" + slug + "/" + sub})
			}
		}
		items = append(items, it)
	}
	contactLabel := "联系我们"
	if lang == "en" {
		contactLabel = "Contact Us"
	}
	items = append(items, store.MenuItem{Label: contactLabel, Type: "custom", URL: "/contact"})
	itemsJSON, _ := json.Marshal(items)
	return st.MenuRepo().Create(ctx, &store.Menu{Name: "main", Lang: lang, Items: string(itemsJSON)})
}

// seedSocialMenu 建 zh/en 的 social 菜单（幂等），预置社交平台占位链接，后台可改 URL/删除。
func seedSocialMenu(ctx context.Context, st store.Store, lang string) error {
	if menus, err := st.MenuRepo().ListByLang(ctx, lang); err == nil {
		for _, m := range menus {
			if m.Name == "social" {
				return nil // 已有
			}
		}
	}
	items := []store.MenuItem{
		{Label: "TikTok", Type: "custom", URL: "https://www.tiktok.com/"},
		{Label: "YouTube", Type: "custom", URL: "https://www.youtube.com/"},
		{Label: "Facebook", Type: "custom", URL: "https://www.facebook.com/"},
		{Label: "X", Type: "custom", URL: "https://x.com/"},
		{Label: "Instagram", Type: "custom", URL: "https://www.instagram.com/"},
	}
	itemsJSON, _ := json.Marshal(items)
	return st.MenuRepo().Create(ctx, &store.Menu{Name: "social", Lang: lang, Items: string(itemsJSON)})
}

// seedContactPage 建「联系我们」单页（zh + en，幂等），地址/电话/邮箱/地图用占位。
func seedContactPage(ctx context.Context, svc *content.Service) error {
	if _, err := svc.GetPublishedBySlugLang(ctx, "contact", "contact", "zh"); err == nil {
		return nil // 已存在
	}
	mapEmbed := `<iframe src="https://www.google.com/maps/embed?pb=PLACEHOLDER" width="600" height="380" style="border:0" loading="lazy" referrerpolicy="no-referrer-when-downgrade"></iframe>`
	e, err := svc.Create(ctx, "contact", "zh", map[string]any{
		"title":     "联系我们",
		"slug":      "contact",
		"address":   "中国 · 示例省示例市示例路 1 号",
		"phone":     "+86 000 0000 0000",
		"email":     "info@example.com",
		"hours":     "周一至周五 9:00 - 18:00",
		"map_embed": mapEmbed,
	}, 0)
	if err != nil {
		return fmt.Errorf("创建联系我们页: %w", err)
	}
	if err := svc.SetStatus(ctx, e.Content.ID, "published"); err != nil {
		return err
	}
	te, err := svc.CreateTranslation(ctx, "contact", "en", e.Content.ContentID, map[string]any{
		"title":     "Contact Us",
		"slug":      "contact",
		"address":   "1 Example Road, Example City, China",
		"phone":     "+86 000 0000 0000",
		"email":     "info@example.com",
		"hours":     "Mon - Fri 9:00 - 18:00",
		"map_embed": mapEmbed,
	}, content.Actor{UserID: 0, IsModerator: true})
	if err != nil {
		return fmt.Errorf("创建联系我们页英文: %w", err)
	}
	return svc.SetStatus(ctx, te.Content.ID, "published")
}

// seedQuotePage 建「获取报价」单页（zh + en，幂等）。
//
// 这是官网询盘的入口页。之前它是手工在后台建的，换库部署就会丢失，
// 于是「后台能看到询盘」和「客户能提交询盘」之间会出现断链。
//
// 幂等策略（与 seedContactPage 一致）：
//   - 先按 slug=quote + lang 查已发布内容，存在即跳过；
//   - 绝不覆盖运营人员改过的标题——seed 只负责"页面存在"，不负责"内容正确"。
//
// 不依赖任何自增 ID：content_id 是业务侧生成的 UUID，跨库稳定。
func seedQuotePage(ctx context.Context, svc *content.Service) error {
	// 中文页
	zh, err := svc.GetPublishedBySlugLang(ctx, "quote", "quote", "zh")
	if err != nil {
		e, cerr := svc.Create(ctx, "quote", "zh", map[string]any{
			"title": "获取报价",
			"slug":  "quote",
		}, 0)
		if cerr != nil {
			return fmt.Errorf("创建获取报价页: %w", cerr)
		}
		if cerr := svc.SetStatus(ctx, e.Content.ID, "published"); cerr != nil {
			return cerr
		}
		zh = e
	}

	// 英文页：挂到中文页的翻译组下，保证 hreflang 与语言切换正确。
	// 已存在就跳过，避免重复执行时产生第二条 en 记录。
	if _, err := svc.GetPublishedBySlugLang(ctx, "quote", "quote", "en"); err == nil {
		return nil
	}
	te, err := svc.CreateTranslation(ctx, "quote", "en", zh.Content.ContentID, map[string]any{
		"title": "Request a Quote",
		"slug":  "quote",
	}, content.Actor{UserID: 0, IsModerator: true})
	if err != nil {
		return fmt.Errorf("创建获取报价页英文: %w", err)
	}
	return svc.SetStatus(ctx, te.Content.ID, "published")
}

// firstSentence 取正文第一句作为摘要（剥 HTML 标签的简化版）。
func firstSentence(s string) string {
	if i := strings.Index(s, "。"); i > 0 {
		s = s[:i+1]
	}
	s = strings.TrimPrefix(s, "<p>")
	s = strings.TrimSuffix(s, "</p>")
	return s
}

// EnsureAuth 幂等创建内置三角色与默认管理员（admin/admin123）。
func EnsureAuth(ctx context.Context, st store.Store, authSvc *auth.Service) error {
	roles := map[string][]string{
		"admin": {"*"}, // admin 拥有通配权限，绕过所有检查
		// editor 负责日常内容与询盘处理（TASK-07：询盘是运营高频动作，交给 editor）。
		"editor": {"content.*", "content_types.manage", "media.upload", "media.delete", "menus.manage", "settings.manage", "inquiry.read", "inquiry.manage"},
		"author": {"content.read", "content.write", "media.upload"},
	}
	// 固定创建顺序，保证 admin 始终 id 最小（首个创建）
	roleOrder := []string{"admin", "editor", "author"}
	roleIDs := map[string]int64{}
	for _, name := range roleOrder {
		perms := roles[name]
		if r, err := st.RoleRepo().GetByName(ctx, name); err == nil {
			roleIDs[name] = r.ID
			continue
		}
		r, err := st.RoleRepo().Create(ctx, name)
		if err != nil {
			return err
		}
		if err := st.RoleRepo().Update(ctx, r.ID, name, mustJSON(perms)); err != nil {
			return err
		}
		roleIDs[name] = r.ID
	}
	if _, err := st.UserRepo().GetByUsername(ctx, "admin"); err != nil {
		if _, err := authSvc.CreateUser(ctx, "admin", "admin123", roleIDs["admin"]); err != nil {
			return err
		}
	}
	return nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
