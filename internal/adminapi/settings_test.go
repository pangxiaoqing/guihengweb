package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// TASK-05-C-FIX MEDIUM-1：/api/settings 的真实 HTTP 层测试。
// 覆盖鉴权、字段级 PATCH、显式空串、缺失字段不修改、
// null / 非字符串 / 未知字段 422、GET 响应结构、env 覆盖不破坏 DB 值。
// 这些断言必须经过 gin 路由 + Handler + JSON 解析 + 序列化，
// 而不是直接调用 runtime.Config.Save()（那正是复核指出的缺口）。

type settingsResp struct {
	Data struct {
		Settings map[string]struct {
			Value     string `json:"value"`
			Source    string `json:"source"`
			Stored    string `json:"stored"`
			StoredSet bool   `json:"stored_set"`
			Protected bool   `json:"protected"`
		} `json:"settings"`
		Sources map[string]string `json:"sources"`
		Theme   struct {
			Value  string `json:"value"`
			Source string `json:"source"`
		} `json:"theme"`
	} `json:"data"`
}

func decodeSettings(t *testing.T, body []byte) settingsResp {
	t.Helper()
	var r settingsResp
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("decode settings: %v (%s)", err, string(body))
	}
	return r
}

func TestSettingsRequiresAuth(t *testing.T) {
	e := newEnv(t)
	if w := e.do(t, http.MethodGet, "/api/settings", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET 未登录 = %d, want 401", w.Code)
	}
	if w := e.do(t, http.MethodPatch, "/api/settings", `{"site_name":"x"}`, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("PATCH 未登录 = %d, want 401", w.Code)
	}
}

func TestSettingsGetShape(t *testing.T) {
	e := newEnv(t)
	tok := e.login(t)
	w := e.do(t, http.MethodGet, "/api/settings", "", tok)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/settings = %d %s", w.Code, w.Body.String())
	}
	r := decodeSettings(t, w.Body.Bytes())
	if len(r.Data.Settings) == 0 {
		t.Fatal("settings 为空")
	}
	// 结构必须是对象映射（value/source/stored/stored_set），不是旧版字符串映射。
	sn, ok := r.Data.Settings["site_name"]
	if !ok {
		t.Fatalf("缺少 site_name 字段: %+v", r.Data.Settings)
	}
	if sn.Value != "测试站点" {
		t.Errorf("site_name value = %q, want 测试站点", sn.Value)
	}
	if sn.Source != "yaml" {
		t.Errorf("site_name source = %q, want yaml", sn.Source)
	}
	// 敏感字段只给来源，不给值
	if _, leaked := r.Data.Settings["smtp_password"]; leaked {
		t.Error("settings 响应泄露 smtp_password")
	}
}

func TestSettingsPatchFieldLevel(t *testing.T) {
	e := newEnv(t)
	tok := e.login(t)

	// 1) 设置两个字段
	w := e.do(t, http.MethodPatch, "/api/settings",
		`{"site_name":"贵恒锅炉","contact_phone":"13800000111"}`, tok)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s", w.Code, w.Body.String())
	}
	r := decodeSettings(t, w.Body.Bytes())
	if got := r.Data.Settings["site_name"]; got.Value != "贵恒锅炉" || got.Source != "db" {
		t.Fatalf("site_name = %+v, want 贵恒锅炉/db", got)
	}

	// 2) 只提交 company_name：其他字段不得被清空
	w = e.do(t, http.MethodPatch, "/api/settings", `{"company_name":"贵恒工业"}`, tok)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH company = %d %s", w.Code, w.Body.String())
	}
	r = decodeSettings(t, w.Body.Bytes())
	if got := r.Data.Settings["site_name"].Value; got != "贵恒锅炉" {
		t.Errorf("缺失字段被清空: site_name = %q", got)
	}
	if got := r.Data.Settings["contact_phone"].Value; got != "13800000111" {
		t.Errorf("缺失字段被清空: contact_phone = %q", got)
	}

	// 3) 显式空串清空
	w = e.do(t, http.MethodPatch, "/api/settings", `{"contact_phone":""}`, tok)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH empty = %d %s", w.Code, w.Body.String())
	}
	r = decodeSettings(t, w.Body.Bytes())
	ph := r.Data.Settings["contact_phone"]
	if ph.Value != "" || !ph.StoredSet || ph.Source != "db" {
		t.Errorf("显式空串未生效: %+v", ph)
	}
	// 清空后持久化到 DB
	all, err := e.st.SettingRepo().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := all["contact_phone"]; !ok || v != "" {
		t.Errorf("DB contact_phone = %q/%v, want 空串且存在", v, ok)
	}
}

func TestSettingsPatchRejectsInvalid(t *testing.T) {
	e := newEnv(t)
	tok := e.login(t)

	cases := []struct{ name, body string }{
		{"null", `{"site_name":null}`},
		{"number", `{"site_name":123}`},
		{"bool", `{"site_name":true}`},
		{"array", `{"site_name":["a"]}`},
		{"object", `{"site_name":{"v":"a"}}`},
		{"unknown", `{"smtp_password":"x"}`},
		{"unknown_infra", `{"site_url":"https://evil.example"}`},
		{"bad_email", `{"contact_email":"a@b.com?subject=x"}`},
		{"malformed", `{"site_name":`},
	}
	for _, c := range cases {
		w := e.do(t, http.MethodPatch, "/api/settings", c.body, tok)
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("%s: code = %d, want 4xx (%s)", c.name, w.Code, w.Body.String())
		}
	}

	// 非法请求不得污染配置
	r := decodeSettings(t, e.do(t, http.MethodGet, "/api/settings", "", tok).Body.Bytes())
	if got := r.Data.Settings["site_name"].Value; got != "测试站点" {
		t.Errorf("非法请求污染了 site_name: %q", got)
	}
	if got := r.Data.Settings["contact_email"].Value; got != "" {
		t.Errorf("非法邮箱被写入: %q", got)
	}
}

func TestSettingsEnvOverrideKeepsStored(t *testing.T) {
	e := newEnv(t)
	tok := e.login(t)

	// 先写 DB 值
	if w := e.do(t, http.MethodPatch, "/api/settings", `{"site_name":"db-值"}`, tok); w.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s", w.Code, w.Body.String())
	}
	// env 覆盖
	t.Setenv("DULIZHAN_SITE_NAME", "env-值")
	if err := e.rc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := decodeSettings(t, e.do(t, http.MethodGet, "/api/settings", "", tok).Body.Bytes())
	sn := r.Data.Settings["site_name"]
	if sn.Value != "env-值" || sn.Source != "env" {
		t.Fatalf("env 覆盖未生效: %+v", sn)
	}
	if sn.Stored != "db-值" || !sn.StoredSet {
		t.Errorf("env 覆盖丢失 DB 值: %+v", sn)
	}
	if !sn.Protected {
		t.Errorf("env 覆盖未标记 protected: %+v", sn)
	}
}

// PUT 兼容别名必须与 PATCH 同语义（旧前端仍可能发 PUT）。
func TestSettingsPutAlias(t *testing.T) {
	e := newEnv(t)
	tok := e.login(t)
	w := e.do(t, http.MethodPut, "/api/settings", `{"site_name":"put-值"}`, tok)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", w.Code, w.Body.String())
	}
	r := decodeSettings(t, w.Body.Bytes())
	if got := r.Data.Settings["site_name"].Value; got != "put-值" {
		t.Errorf("PUT 别名未生效: %q", got)
	}
	// 旧前端全量提交含 description/theme 时，应被白名单拒绝（这正是 BLOCKER-1 的场景）
	w = e.do(t, http.MethodPut, "/api/settings", `{"site_name":"x","description":"y","theme":"default"}`, tok)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("旧前端全量提交 = %d, want 422（白名单拒绝未知字段）", w.Code)
	}
}
