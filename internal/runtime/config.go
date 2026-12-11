// Package runtime 提供统一运行时配置入口。
//
// 设计要点（TASK-05-B 第 21 章）：
//   - 不是第二套配置存储：事实来源仍是 config.Config(YAML+env) 与 settings 表；本包只负责合并、校验、来源标注、原子发布。
//   - 优先级：env > DB 白名单业务字段 > YAML > 代码默认值（基础设施字段排除 DB 覆盖）。
//   - 不可变快照 + atomic.Pointer：读无锁、写原子替换，无半更新状态。
//   - 字段级 PATCH：请求用 *string 区分“缺失(nil)”与“显式空串(&"")”；JSON null 由 API 层拒绝。
//   - 事务一致性：候选快照在事务提交前构建并校验；提交后仅 atomic.Store，无业务失败分支。
package runtime

import (
	"context"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"dulizhan/internal/config"
	"dulizhan/internal/errs"
	"dulizhan/internal/store"
)

// Source 标注某项配置的最终来源（敏感值只显示来源，不显示内容）。
type Source string

const (
	SourceEnv     Source = "env"
	SourceDB      Source = "db"
	SourceYAML    Source = "yaml"
	SourceDefault Source = "default"
)

// Field 同时携带最终值与来源，以及可选的“数据库持久化值”。
//
// 关键（ChatGPT TASK-05-C 5.2）：环境变量覆盖时绝不丢失数据库值。
// Stored 保存 DB 持久化值（未设置时为空字符串并有 StoredSet=false）；
// Value 是合并后的最终生效值。二者不可互相反推。
type Field struct {
	Value     string `json:"value"`      // 最终生效值
	Source    Source `json:"source"`     // 最终生效值来源
	Stored    string `json:"stored"`     // 数据库持久化值（业务字段）
	StoredSet bool   `json:"stored_set"` // 数据库是否有该字段（区分空串与未设置）
	Protected bool   `json:"protected"`  // 是否被环境变量覆盖（后台据此提示）
}

// ExplicitSet 表示该字段是否被更高优先级来源显式设置，消费端据此决定是否覆盖 YAML/默认值。
//
// 关键（TASK-05-C-FIX HIGH-1）：不能用 Value != "" 判断。DB 显式保存的空串
// （StoredSet=true、Value=""）是用户主动清空，必须生效；未设置（StoredSet=false）
// 才回退到 YAML 默认值。env 覆盖（SourceEnv）同样视为显式设置，其 Value 为 env 值。
// 这样既保留清空能力，也不改变 env > DB > YAML 的优先级。
func (f Field) ExplicitSet() bool {
	return f.StoredSet || f.Source == SourceEnv
}

// ContactData 前台悬浮联系条所需数据（全部来自快照，空值即隐藏入口）。
type ContactData struct {
	Phone        string
	PhoneHref    string
	PhoneEnabled bool
	Email        string
	EmailHref    string
	EmailEnabled bool
	WhatsAppURL  string
	WhatsAppEn   bool
	WechatQR     string
	WechatQREn   bool
	Address      string
	CompanyName  string
}

// SMTPConfig 只做配置结构，不实现发送。
type SMTPConfig struct {
	Host       Field
	Port       Field
	Security   Field // starttls | implicit_tls
	Username   Field
	FromEmail  Field
	FromName   Field
	Timeout    Field
	Configured bool
}

// ResolvedConfig 是不可变快照：构造完成后不再修改，通过 atomic.Pointer 整体发布。
type ResolvedConfig struct {
	SiteName        Field
	SiteDescription Field
	Contact         ContactData
	// 各业务字段的完整 Field（含 DB 值/来源），供后台回显与来源页面。
	Fields map[string]Field

	// 只读基础设施（值来自 cfg，仅用于来源展示，不接受 DB 覆盖）
	Theme         Field
	DefaultLang   Field
	PrefixDefault Field
	SiteURL       Field

	SMTP SMTPConfig

	// 敏感字段来源（只有来源名，无内容）
	SensitiveSources map[string]Source
}

// View 是返回给后台的字段级视图（DB 值 / 生效值 / 来源 / 是否被 env 覆盖）。
type FieldView struct {
	Value     string `json:"value"`
	Source    Source `json:"source"`
	Stored    string `json:"stored"`
	StoredSet bool   `json:"stored_set"`
	Protected bool   `json:"protected"`
}

// ExplicitSet 语义与 Field.ExplicitSet 完全一致（后台读视图时使用）。
func (f FieldView) ExplicitSet() bool {
	return f.StoredSet || f.Source == SourceEnv
}

// ConfigView 保存成功后返回的最新完整配置。
type ConfigView struct {
	Fields   map[string]FieldView `json:"fields"`
	Sources  map[string]Source    `json:"sources"`
	Theme    FieldView            `json:"theme"`
	SMTP     map[string]Source    `json:"smtp"`
	SiteURL  string               `json:"site_url"`
	BaseLang string               `json:"default_lang"`
}

// Config 是运行时配置容器。
type Config struct {
	base    *config.Config
	store   store.Store
	current atomic.Pointer[ResolvedConfig] // Go 1.22+ 泛型原子指针
	mu      sync.Mutex                     // 仅串行化 Save，读路径无锁
}

// New 构造 RuntimeConfig 并从 DB 加载初始快照。
// DB 读取失败时降级到纯 YAML/env 快照（记 error 由调用方日志处理），不影响站点启动。
func New(base *config.Config, st store.Store) (*Config, error) {
	if base == nil || st == nil {
		return nil, fmt.Errorf("runtime: base config and store are required")
	}
	c := &Config{base: base, store: st}
	resolved, err := c.build(context.Background(), nil)
	if err != nil {
		// 启动时 DB 不可用：用空 DB 值构建快照（YAML+env 仍可用），保证站点可启动。
		resolved, err = c.build(context.Background(), map[string]*string{})
		if err != nil {
			return nil, err
		}
	}
	c.current.Store(resolved)
	return c, nil
}

// Snapshot 返回当前不可变快照（无锁）。只读，禁止修改其字段。
func (c *Config) Snapshot() *ResolvedConfig { return c.current.Load() }

// SourcesSnapshot 返回敏感/字段来源的副本，调用方修改不影响内部。
func (c *Config) SourcesSnapshot() map[string]Source {
	src := c.current.Load().SensitiveSources
	out := make(map[string]Source, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// View 返回最新完整配置视图（供 GET 接口回显），map 均为副本。
func (c *Config) View() ConfigView {
	snap := c.current.Load()
	fields := make(map[string]FieldView, len(snap.Fields))
	for k, f := range snap.Fields {
		fields[k] = FieldView{Value: f.Value, Source: f.Source, Stored: f.Stored, StoredSet: f.StoredSet, Protected: f.Protected}
	}
	sources := make(map[string]Source, len(fields))
	for k, f := range fields {
		sources[k] = f.Source
	}
	smtp := make(map[string]Source, len(snap.SensitiveSources))
	for k, v := range snap.SensitiveSources {
		smtp[k] = v
	}
	return ConfigView{
		Fields: fields, Sources: sources,
		Theme:    FieldView{Value: snap.Theme.Value, Source: snap.Theme.Source},
		SMTP:     smtp,
		SiteURL:  snap.SiteURL.Value,
		BaseLang: snap.DefaultLang.Value,
	}
}

// whitelist 是允许后台编辑的 9 个业务字段（唯一允许列表，基础设施排除 DB 覆盖）。
var whitelist = []string{
	"site_name", "site_description", "company_name",
	"contact_email", "contact_phone", "whatsapp_number",
	"whatsapp_message", "contact_address", "wechat_qr",
}

func isWhitelisted(k string) bool {
	for _, w := range whitelist {
		if k == w {
			return true
		}
	}
	return false
}

// ValidateRequest 校验 PATCH 请求：未知字段拒绝；JSON null（*string==nil 且 key 存在由调用方保证区分）
// 的处理在 decodeRequest 完成（null → 错误）。此处校验值格式。
func ValidateRequest(req map[string]*string) error {
	for k, v := range req {
		if !isWhitelisted(k) {
			return fmt.Errorf("%w: 未知字段 %q", errs.ErrValidation, k)
		}
		if v == nil {
			return fmt.Errorf("%w: 字段 %q 不能为 null（缺失请省略该字段，清空请传空字符串）", errs.ErrValidation, k)
		}
		if err := validateField(k, *v); err != nil {
			return fmt.Errorf("%w: %s", errs.ErrValidation, err)
		}
	}
	return nil
}

var (
	rePhone  = regexp.MustCompile(`^[+\d][\d\s\-()]{3,39}$`)
	reWA     = regexp.MustCompile(`^\+?\d{7,15}$`)
	reQRPath = regexp.MustCompile(`^/[A-Za-z0-9_\-./]+\.(png|jpg|jpeg|gif|webp)$`)
)

func validateField(k, v string) error {
	// 空字符串合法（显式清空）。
	if v == "" {
		return nil
	}
	switch k {
	case "contact_email":
		// TASK-05-C-FIX MEDIUM-2：mail.ParseAddress 会接受 "a@b.com?subject=x"
		// 这类带 query 的值（Address 与输入相等），导致生成 mailto:a@b.com?subject=x。
		// 这里额外拒绝 URL/邮件头分隔符与空白，只允许纯邮箱地址。
		if strings.ContainsAny(v, "?#&,;<>\"'\\ \t\r\n") {
			return fmt.Errorf("contact_email 邮箱格式不正确")
		}
		a, err := mail.ParseAddress(v)
		if err != nil || a.Address != v {
			return fmt.Errorf("contact_email 邮箱格式不正确")
		}
	case "contact_phone":
		if !rePhone.MatchString(v) {
			return fmt.Errorf("contact_phone 电话格式不正确")
		}
	case "whatsapp_number":
		n := strings.TrimSpace(v)
		if !reWA.MatchString(n) {
			return fmt.Errorf("whatsapp_number 号码格式不正确")
		}
	case "whatsapp_message":
		if len([]rune(v)) > 300 {
			return fmt.Errorf("whatsapp_message 过长")
		}
	case "site_name":
		if len([]rune(strings.TrimSpace(v))) < 1 || len([]rune(v)) > 120 {
			return fmt.Errorf("site_name 长度须在 1-120")
		}
	case "site_description":
		if len([]rune(v)) > 500 {
			return fmt.Errorf("site_description 过长")
		}
	case "company_name":
		if len([]rune(v)) > 120 {
			return fmt.Errorf("company_name 过长")
		}
	case "contact_address":
		if len([]rune(v)) > 300 {
			return fmt.Errorf("contact_address 过长")
		}
	case "wechat_qr":
		return validateQRPath(v)
	}
	return nil
}

// validateQRPath 只接受经过验证的站内图片资源路径。
func validateQRPath(v string) error {
	if strings.Contains(v, "://") || strings.HasPrefix(v, "//") {
		return fmt.Errorf("wechat_qr 不接受外部或协议相对 URL")
	}
	if strings.Contains(v, "..") || strings.Contains(v, `\`) || strings.HasPrefix(v, "C:") {
		return fmt.Errorf("wechat_qr 不接受本地文件路径或路径穿越")
	}
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "data:") {
		return fmt.Errorf("wechat_qr 不接受危险协议")
	}
	if !reQRPath.MatchString(v) {
		return fmt.Errorf("wechat_qr 必须是站内图片路径（png/jpg/jpeg/gif/webp）")
	}
	// 验证文件存在于主题静态目录（themes/<theme>/static + 路径）。
	root := filepath.Join(cfgThemesDir(), currentThemeName())
	static := filepath.Join(root, "static", strings.TrimPrefix(v, "/"))
	if st, err := os.Stat(static); err != nil || st.IsDir() {
		return fmt.Errorf("wechat_qr 站内资源不存在")
	}
	return nil
}

// 这两个变量由 New 注入，供 validateQRPath 使用（避免循环依赖）。
var (
	themesDirFn = func() string { return "./themes" }
	themeNameFn = func() string { return "default" }
)

func cfgThemesDir() string     { return themesDirFn() }
func currentThemeName() string { return themeNameFn() }

// SetThemeLocators 注入主题目录与主题名（由启动装配调用）。
func SetThemeLocators(dir, name string) {
	themesDirFn = func() string { return dir }
	themeNameFn = func() string { return name }
}

// Save 字段级保存：校验 → 写锁 → 最新快照 → 合并 → 候选构建校验 → 单事务写提交字段 → 原子发布。
// req 中 nil 表示缺失（不修改），&"" 表示显式清空；调用前应已经 ValidateRequest。
func (c *Config) Save(ctx context.Context, req map[string]*string) (ConfigView, error) {
	if err := ValidateRequest(req); err != nil {
		return ConfigView{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	cur := c.current.Load()
	merged, err := mergeFields(cur, req)
	if err != nil {
		return ConfigView{}, err
	}
	candidate, err := c.build(ctx, merged)
	if err != nil {
		return ConfigView{}, err
	}
	if err := candidate.Validate(); err != nil {
		return ConfigView{}, err
	}
	// 单事务只写本次提交的字段；WithTx 复用 store 已有事务支持。
	if len(req) > 0 {
		vals := make(map[string]string, len(req))
		for k, v := range req {
			vals[k] = *v
		}
		if err := c.store.WithTx(ctx, func(tx store.Store) error {
			return tx.SettingRepo().SetBatch(ctx, vals)
		}); err != nil {
			return ConfigView{}, err
		}
	}
	c.current.Store(candidate)
	return candidate.View(), nil
}

// Refresh 从 DB 重新加载并发布（供启动/对账使用；正常保存路径不走此方法）。
func (c *Config) Refresh(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap, err := c.build(ctx, nil)
	if err != nil {
		return err
	}
	if err := snap.Validate(); err != nil {
		return err
	}
	c.current.Store(snap)
	return nil
}

// mergeFields 以 cur 为准，仅覆盖 req 中出现的字段；未出现字段保留 cur 的 DB 值。
//
// 关键（TASK-05-C-FIX HIGH-1）：未在 DB 中出现过的字段必须保持“未设置”（nil），
// 否则 build 会把它标成 StoredSet=true，导致 ExplicitSet() 把从未保存过的字段
// 误判为“用户显式清空”，消费端不再回退 YAML。
func mergeFields(cur *ResolvedConfig, req map[string]*string) (map[string]*string, error) {
	merged := make(map[string]*string, len(whitelist))
	for _, k := range whitelist {
		f := cur.Fields[k]
		if !f.StoredSet {
			merged[k] = nil // 从未写入 DB：保持未设置语义
			continue
		}
		v := f.Stored
		merged[k] = &v // 保留当前 DB 值（含空串）
	}
	for k, v := range req {
		merged[k] = v
	}
	return merged, nil
}

// build 从 base + DB(或 merged) 构造完整快照。merged 为 nil 时从 DB 读取全部白名单字段。
func (c *Config) build(ctx context.Context, merged map[string]*string) (*ResolvedConfig, error) {
	stored := make(map[string]string, len(whitelist))
	storedSet := make(map[string]bool, len(whitelist))

	if merged != nil {
		for _, k := range whitelist {
			if p := merged[k]; p != nil {
				stored[k], storedSet[k] = *p, true
			}
		}
	} else {
		all, err := c.store.SettingRepo().All(ctx)
		if err != nil {
			return nil, fmt.Errorf("runtime: load settings: %w", err)
		}
		for _, k := range whitelist {
			if v, ok := all[k]; ok {
				stored[k], storedSet[k] = v, true
			}
		}
	}

	snap := &ResolvedConfig{Fields: map[string]Field{}, SensitiveSources: map[string]Source{}}
	base := c.base

	// 基础设施字段（禁止 DB 覆盖）
	snap.SiteURL = envOrYAML("DULIZHAN_SITE_URL", base.Site.URL, base.Site.URL == "")
	snap.DefaultLang = envOrYAML("DULIZHAN_SITE_DEFAULT_LANG", base.Site.DefaultLang, false)
	snap.PrefixDefault = Field{Value: strconv.FormatBool(base.Site.PrefixDefault), Source: SourceYAML}
	snap.Theme = envOrYAML("DULIZHAN_SITE_THEME", base.Site.Theme, base.Site.Theme == "")

	// 业务字段：env > DB > YAML > default
	yamlVals := map[string]string{
		"site_name":        base.Site.Name,
		"site_description": base.Site.Description,
	}
	for k, ev := range businessEnvKeys() {
		y := yamlVals[k]
		f := resolveField(k, y, ev, stored[k], storedSet[k])
		snap.Fields[k] = f
	}

	// 联系方式等无 YAML 默认，默认空。
	for _, k := range whitelist {
		if _, ok := snap.Fields[k]; ok {
			continue
		}
		snap.Fields[k] = resolveField(k, "", businessEnvKeys()[k], stored[k], storedSet[k])
	}

	// 派生站点名/描述（按语言的 SiteName/SiteDescription 保留原方法能力，这里给默认语言值）。
	snap.SiteName = snap.Fields["site_name"]
	snap.SiteDescription = snap.Fields["site_description"]

	// 联系方式派生
	snap.Contact = buildContact(snap.Fields)
	snap.SMTP = buildSMTP(base)

	// 敏感来源（只显示来源，不显示值）
	snap.SensitiveSources["smtp_password"] = envSource("DULIZHAN_SMTP_PASSWORD")
	if base.Media.S3 != nil {
		snap.SensitiveSources["media.s3.access_key"] = envSource("DULIZHAN_MEDIA_S3_ACCESS_KEY")
		snap.SensitiveSources["media.s3.secret_key"] = envSource("DULIZHAN_MEDIA_S3_SECRET_KEY")
	}
	if base.Translate.APIKey != "" {
		snap.SensitiveSources["translate.api_key"] = SourceYAML
	} else {
		snap.SensitiveSources["translate.api_key"] = envSource("DULIZHAN_TRANSLATE_API_KEY")
	}

	return snap, nil
}

// businessEnvKeys 返回 9 个业务字段对应的环境变量名（空串表示无 env 覆盖）。
func businessEnvKeys() map[string]string {
	return map[string]string{
		"site_name":        "DULIZHAN_SITE_NAME",
		"site_description": "",
		"company_name":     "DULIZHAN_COMPANY_NAME",
		"contact_email":    "DULIZHAN_CONTACT_EMAIL",
		"contact_phone":    "DULIZHAN_CONTACT_PHONE",
		"whatsapp_number":  "DULIZHAN_WHATSAPP_NUMBER",
		"whatsapp_message": "DULIZHAN_WHATSAPP_MESSAGE",
		"contact_address":  "DULIZHAN_CONTACT_ADDRESS",
		"wechat_qr":        "",
	}
}

func envExists(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	v, ok := os.LookupEnv(key)
	return v, ok && v != ""
}

func envSource(key string) Source {
	if _, ok := envExists(key); ok {
		return SourceEnv
	}
	return SourceDefault
}

func envOrYAML(key, yamlVal string, isDefault bool) Field {
	if v, ok := envExists(key); ok {
		return Field{Value: v, Source: SourceEnv}
	}
	if isDefault {
		return Field{Value: yamlVal, Source: SourceDefault}
	}
	return Field{Value: yamlVal, Source: SourceYAML}
}

// resolveField：env > DB > YAML > default，并保留 DB 持久化值与 env 覆盖标记。
func resolveField(key, yamlVal, envKey, dbVal string, dbSet bool) Field {
	f := Field{Stored: dbVal, StoredSet: dbSet}
	// 默认来源
	if yamlVal != "" {
		f.Value, f.Source = yamlVal, SourceYAML
	} else {
		f.Value, f.Source = "", SourceDefault
	}
	// DB 覆盖
	if dbSet {
		f.Value, f.Source = dbVal, SourceDB
	}
	// env 覆盖（最高优先级，且不丢失 DB 值）
	if v, ok := envExists(envKey); ok {
		f.Value, f.Source, f.Protected = v, SourceEnv, true
	}
	return f
}

func buildContact(f map[string]Field) ContactData {
	c := ContactData{}
	c.CompanyName = f["company_name"].Value
	c.Address = f["contact_address"].Value
	phone := f["contact_phone"].Value
	if phone != "" {
		c.Phone = phone
		c.PhoneHref = "tel:" + digitsAndPlus(phone)
		c.PhoneEnabled = true
	}
	email := f["contact_email"].Value
	if email != "" {
		c.Email = email
		c.EmailHref = "mailto:" + email
		c.EmailEnabled = true
	}
	wa := f["whatsapp_number"].Value
	if wa != "" {
		msg := f["whatsapp_message"].Value
		c.WhatsAppURL = "https://wa.me/" + digitsOnly(wa)
		if msg != "" {
			c.WhatsAppURL += "?text=" + url.QueryEscape(msg)
		}
		c.WhatsAppEn = true
	}
	qr := f["wechat_qr"].Value
	if qr != "" {
		c.WechatQR = qr
		c.WechatQREn = true
	}
	return c
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func digitsAndPlus(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || r == '+' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildSMTP(base *config.Config) SMTPConfig {
	s := base.SMTP
	sec := s.Security
	if sec == "" {
		sec = "starttls"
	}
	port := s.Port
	if port == "" {
		if sec == "implicit_tls" {
			port = "465"
		} else {
			port = "587"
		}
	}
	out := SMTPConfig{
		Host:       Field{Value: s.Host, Source: SourceYAML},
		Port:       Field{Value: port, Source: SourceYAML},
		Security:   Field{Value: sec, Source: SourceYAML},
		Username:   Field{Value: s.Username, Source: SourceYAML},
		FromEmail:  Field{Value: s.FromEmail, Source: SourceYAML},
		FromName:   Field{Value: s.FromName, Source: SourceYAML},
		Timeout:    Field{Value: s.Timeout, Source: SourceYAML},
		Configured: s.Host != "" && port != "",
	}
	// env 覆盖（密码仅 env，绝不入快照值）
	if v, ok := envExists("DULIZHAN_SMTP_HOST"); ok {
		out.Host = Field{Value: v, Source: SourceEnv}
	}
	if v, ok := envExists("DULIZHAN_SMTP_PORT"); ok {
		out.Port = Field{Value: v, Source: SourceEnv}
	}
	if v, ok := envExists("DULIZHAN_SMTP_SECURITY"); ok {
		out.Security = Field{Value: v, Source: SourceEnv}
	}
	if v, ok := envExists("DULIZHAN_SMTP_USERNAME"); ok {
		out.Username = Field{Value: v, Source: SourceEnv}
	}
	if v, ok := envExists("DULIZHAN_SMTP_FROM_EMAIL"); ok {
		out.FromEmail = Field{Value: v, Source: SourceEnv}
	}
	if v, ok := envExists("DULIZHAN_SMTP_FROM_NAME"); ok {
		out.FromName = Field{Value: v, Source: SourceEnv}
	}
	if v, ok := envExists("DULIZHAN_SMTP_TIMEOUT"); ok {
		out.Timeout = Field{Value: v, Source: SourceEnv}
	}
	out.Configured = out.Host.Value != ""
	return out
}

// Validate 校验快照完整性（协议白名单、敏感脱敏、必填来源）。
func (r *ResolvedConfig) Validate() error {
	for k, f := range r.Fields {
		if f.Source == "" {
			return fmt.Errorf("runtime: 字段 %s 缺少来源", k)
		}
	}
	if c := r.Contact; c.PhoneEnabled && !strings.HasPrefix(c.PhoneHref, "tel:") {
		return fmt.Errorf("runtime: 电话链接协议非法")
	}
	if c := r.Contact; c.EmailEnabled && !strings.HasPrefix(c.EmailHref, "mailto:") {
		return fmt.Errorf("runtime: 邮箱链接协议非法")
	}
	if c := r.Contact; c.WhatsAppEn && !strings.HasPrefix(c.WhatsAppURL, "https://wa.me/") {
		return fmt.Errorf("runtime: WhatsApp 链接协议非法")
	}
	return nil
}

// View 返回该快照的完整配置视图（内部副本）。
func (r *ResolvedConfig) View() ConfigView {
	fields := make(map[string]FieldView, len(r.Fields))
	for k, f := range r.Fields {
		fields[k] = FieldView{Value: f.Value, Source: f.Source, Stored: f.Stored, StoredSet: f.StoredSet, Protected: f.Protected}
	}
	sources := make(map[string]Source, len(fields))
	for k, f := range fields {
		sources[k] = f.Source
	}
	smtp := make(map[string]Source, len(r.SensitiveSources))
	for k, v := range r.SensitiveSources {
		smtp[k] = v
	}
	cfgv := ConfigView{
		Fields: fields, Sources: sources,
		Theme:    FieldView{Value: r.Theme.Value, Source: r.Theme.Source},
		SMTP:     smtp,
		SiteURL:  r.SiteURL.Value,
		BaseLang: r.DefaultLang.Value,
	}
	return cfgv
}
