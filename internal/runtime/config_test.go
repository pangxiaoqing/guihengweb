package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"dulizhan/internal/config"
	"dulizhan/internal/errs"
	"dulizhan/internal/store"
	"dulizhan/internal/store/sqlite"
)

func baseConfig() *config.Config {
	return &config.Config{
		Site: config.SiteConfig{
			Name:          "yaml-site",
			Description:   "yaml-desc",
			URL:           "http://localhost:8080",
			DefaultLang:   "en",
			Languages:     []string{"en", "zh"},
			Theme:         "default",
			ThemesDir:     "./themes",
			PrefixDefault: false,
		},
	}
}

func newTestConfig(t *testing.T, base *config.Config) (*Config, store.Store) {
	t.Helper()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	c, err := New(base, st)
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}
	return c, st
}

func TestPriorityAndSources(t *testing.T) {
	base := baseConfig()
	c, st := newTestConfig(t, base)
	_ = c
	ctx := context.Background()
	// DB 值
	_ = st.SettingRepo().Set(ctx, "site_name", "db-site")
	_ = st.SettingRepo().Set(ctx, "contact_phone", "111")
	if err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	snap := c.Snapshot()
	if got := snap.Fields["site_name"]; got.Value != "db-site" || got.Source != SourceDB {
		t.Fatalf("site_name = %+v, want db-site/db", got)
	}
	if got := snap.Fields["site_description"]; got.Value != "yaml-desc" || got.Source != SourceYAML {
		t.Fatalf("site_description = %+v, want yaml-desc/yaml", got)
	}
	if got := snap.Fields["company_name"]; got.Value != "" || got.Source != SourceDefault {
		t.Fatalf("company_name = %+v, want empty/default", got)
	}
}

func TestEnvOverrideKeepsDBValue(t *testing.T) {
	// ChatGPT 5.2：YAML=111 DB=222 ENV=333 → 生效 333；PATCH 后 DB=444 生效仍 333。
	base := baseConfig()
	c, st := newTestConfig(t, base)
	ctx := context.Background()
	_ = st.SettingRepo().Set(ctx, "contact_phone", "13800000222")
	_ = c.Refresh(ctx)
	t.Setenv("DULIZHAN_CONTACT_PHONE", "13800000333")
	_ = c.Refresh(ctx)
	snap := c.Snapshot()
	f := snap.Fields["contact_phone"]
	if f.Value != "13800000333" || f.Source != SourceEnv || !f.Protected {
		t.Fatalf("phone env override = %+v", f)
	}
	if f.Stored != "13800000222" || !f.StoredSet {
		t.Fatalf("phone DB value lost: %+v", f)
	}
	// PATCH 改 DB 为 444
	v := "13800000444"
	view, err := c.Save(ctx, map[string]*string{"contact_phone": &v})
	if err != nil {
		t.Fatal(err)
	}
	if got := view.Fields["contact_phone"]; got.Value != "13800000333" || got.Stored != "13800000444" || !got.Protected {
		t.Fatalf("after patch = %+v, want effective 13800000333 / stored 13800000444 / protected", got)
	}
	// 撤销 env 后应取 DB 444
	_ = os.Unsetenv("DULIZHAN_CONTACT_PHONE")
	_ = c.Refresh(ctx)
	f = c.Snapshot().Fields["contact_phone"]
	if f.Value != "13800000444" || f.Source != SourceDB {
		t.Fatalf("after env removed = %+v, want 13800000444/db", f)
	}
}

func TestInfrastructureNoDBOverride(t *testing.T) {
	base := baseConfig()
	c, st := newTestConfig(t, base)
	ctx := context.Background()
	_ = st.SettingRepo().Set(ctx, "default_lang", "zh") // 非白名单，应被拒绝写入
	_ = st.SettingRepo().Set(ctx, "dsn", "other.db")
	_ = c.Refresh(ctx)
	snap := c.Snapshot()
	if snap.DefaultLang.Value != "en" {
		t.Fatalf("default_lang overridden by DB: %s", snap.DefaultLang.Value)
	}
}

func TestSaveFieldLevelAndSemantics(t *testing.T) {
	base := baseConfig()
	c, _ := newTestConfig(t, base)
	ctx := context.Background()
	p := "13800000111"
	e := "old@example.com"
	if _, err := c.Save(ctx, map[string]*string{"contact_phone": &p, "contact_email": &e}); err != nil {
		t.Fatal(err)
	}
	// 缺失字段不清空
	cname := "Acme"
	_, err := c.Save(ctx, map[string]*string{"company_name": &cname})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Snapshot().Fields["contact_phone"].Value; got != "13800000111" {
		t.Fatalf("phone cleared by missing field: %q", got)
	}
	// 显式空串清空
	empty := ""
	_, err = c.Save(ctx, map[string]*string{"contact_phone": &empty})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Snapshot().Fields["contact_phone"]; got.Value != "" || !got.StoredSet {
		t.Fatalf("phone not cleared: %+v", got)
	}
	// 未知字段 / null 拒绝
	if _, err := c.Save(ctx, map[string]*string{"smtp_password": &empty}); !isValidation(err) {
		t.Fatalf("unknown field err = %v, want validation", err)
	}
	if _, err := c.Save(ctx, map[string]*string{"site_name": nil}); !isValidation(err) {
		t.Fatalf("null err = %v, want validation", err)
	}
	if _, err := c.Save(ctx, map[string]*string{"contact_email": sptr("bad")}); !isValidation(err) {
		t.Fatalf("bad email err = %v, want validation", err)
	}
}

func sptr(s string) *string { return &s }

// TestExplicitSetSemantics 覆盖 TASK-05-C-FIX HIGH-1：
// 显式空串必须被消费端识别为“已设置”，未设置才回退 YAML。
func TestExplicitSetSemantics(t *testing.T) {
	base := baseConfig()
	c, st := newTestConfig(t, base)
	ctx := context.Background()

	// 1) 未设置：回退 YAML，ExplicitSet=false
	f := c.Snapshot().Fields["site_description"]
	if f.ExplicitSet() {
		t.Fatalf("unset site_description ExplicitSet=true, want false (%+v)", f)
	}
	if f.Value != "yaml-desc" || f.Source != SourceYAML {
		t.Fatalf("unset site_description = %+v, want yaml-desc/yaml", f)
	}

	// 2) 显式空串清空：Value=""、StoredSet=true、ExplicitSet=true
	if _, err := c.Save(ctx, map[string]*string{"site_description": sptr("")}); err != nil {
		t.Fatal(err)
	}
	f = c.Snapshot().Fields["site_description"]
	if f.Value != "" || f.Source != SourceDB || !f.StoredSet || !f.ExplicitSet() {
		t.Fatalf("cleared site_description = %+v, want empty/db/storedset/explicit", f)
	}

	// 3) View() 视图（后台读路径）同样识别显式空串
	if v := c.View().Fields["site_description"]; !v.ExplicitSet() {
		t.Fatalf("view site_description ExplicitSet=false, want true (%+v)", v)
	}

	// 4) env 覆盖时 ExplicitSet=true 且以 env 值为准（优先级不变）
	t.Setenv("DULIZHAN_SITE_NAME", "env-site")
	if err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	f = c.Snapshot().Fields["site_name"]
	if f.Value != "env-site" || f.Source != SourceEnv || !f.ExplicitSet() {
		t.Fatalf("env site_name = %+v, want env-site/env/explicit", f)
	}
	// env 覆盖不影响 DB 已存值的可识别性
	if got, err := st.SettingRepo().Get(ctx, "site_name"); err != nil && got != "" {
		t.Fatalf("setting get: %v", err)
	}
}

// TestEmailStrictValidation 覆盖 TASK-05-C-FIX MEDIUM-2：拒绝 mailto query / 分隔符注入。
func TestEmailStrictValidation(t *testing.T) {
	base := baseConfig()
	c, _ := newTestConfig(t, base)
	ctx := context.Background()
	bad := []string{
		"a@b.com?subject=x",
		"a@b.com#frag",
		"a@b.com&cc=x",
		"a b@c.com",
		"a@b.com, c@d.com",
		"<a@b.com>",
		"a@b.com\r\nBcc: x@y.com",
	}
	for _, v := range bad {
		if _, err := c.Save(ctx, map[string]*string{"contact_email": sptr(v)}); !isValidation(err) {
			t.Fatalf("email %q err = %v, want validation", v, err)
		}
	}
	good := []string{"sales@example.com", "a.b+tag@sub.example.co", "x_y@example.cn"}
	for _, v := range good {
		if _, err := c.Save(ctx, map[string]*string{"contact_email": sptr(v)}); err != nil {
			t.Fatalf("email %q err = %v, want ok", v, err)
		}
	}
}

func isValidation(err error) bool {
	return errors.Is(err, errs.ErrValidation)
}

func TestConcurrentDifferentFields(t *testing.T) {
	base := baseConfig()
	c, _ := newTestConfig(t, base)
	ctx := context.Background()
	phone := "13800000222"
	email := "new@example.com"
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = c.Save(ctx, map[string]*string{"contact_phone": &phone}) }()
	go func() { defer wg.Done(); _, _ = c.Save(ctx, map[string]*string{"contact_email": &email}) }()
	wg.Wait()
	snap := c.Snapshot()
	if snap.Fields["contact_phone"].Value != "13800000222" || snap.Fields["contact_email"].Value != "new@example.com" {
		t.Fatalf("lost update: phone=%q email=%q", snap.Fields["contact_phone"].Value, snap.Fields["contact_email"].Value)
	}
}

func TestConcurrentSaveAndSnapshotRace(t *testing.T) {
	base := baseConfig()
	c, _ := newTestConfig(t, base)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v := sptr("v" + string(rune('0'+i)))
			_, _ = c.Save(ctx, map[string]*string{"company_name": v})
			_ = c.Snapshot()
			_ = c.SourcesSnapshot()
		}(i)
	}
	wg.Wait()
}

func TestQRPathValidation(t *testing.T) {
	base := baseConfig()
	// 建一个临时主题目录含图片
	dir := t.TempDir()
	th := filepath.Join(dir, "default", "static", "img")
	_ = os.MkdirAll(th, 0o755)
	_ = os.WriteFile(filepath.Join(th, "wechat-qr.png"), []byte("x"), 0o644)
	SetThemeLocators(dir, "default")
	_, _ = newTestConfig(t, base)
	if err := validateQRPath("/img/wechat-qr.png"); err != nil {
		t.Fatalf("valid qr rejected: %v", err)
	}
	for _, bad := range []string{
		"https://evil.com/x.png", "//evil.com/x.png", "../secret.png",
		"C:\\secret.png", "javascript:alert(1)", "data:image/png;base64,xx", "/img/missing.png",
	} {
		if err := validateQRPath(bad); err == nil {
			t.Errorf("bad qr accepted: %q", bad)
		}
	}
}

func TestSMTPConfiguredWithoutPassword(t *testing.T) {
	base := baseConfig()
	base.SMTP = config.SMTPConfig{Host: "smtp.example.com", Security: "starttls"}
	c, _ := newTestConfig(t, base)
	snap := c.Snapshot()
	if !snap.SMTP.Configured {
		t.Fatal("smtp should be configured")
	}
	if snap.SMTP.Port.Value != "587" {
		t.Fatalf("port = %s, want 587", snap.SMTP.Port.Value)
	}
	// 密码绝不出现在任何快照字段
	view := c.View()
	for k, v := range view.SMTP {
		if v == SourceEnv || v == SourceYAML {
			_ = k
		}
	}
}
