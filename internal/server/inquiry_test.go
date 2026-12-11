package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"dulizhan/internal/store"
)

// inquiryPost 向公开接口发一次提交，返回 recorder。
func inquiryPost(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/public/inquiry", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, req)
	return w
}

// resetLimiter 清空进程内限流状态。
//
// 必须显式重置：httptest 请求的 ClientIP 恒为 192.0.2.1，同一测试里多次提交
// 会共享同一限流桶，导致「验证第 3 条非法输入」被误判成 429。
func resetLimiter(srv *Server) {
	srv.inquiryLimiter = newPublicRateLimiter(5, time.Minute)
}

const validInquiryJSON = `{
  "name":"Alice","company":"Acme Foods","email":"alice@acme.com","country":"Kenya",
  "industry":"Food","product_type":"Electric 72kW","capacity":"100 kg/h","pressure":"0.7 MPa",
  "fuel":"electric","application":"Sterilization","timeline":"Q1 2027",
  "message":"Please quote 2 units.","source_page":"product","source_url":"https://example.com/p","lang":"en"
}`

// TestPublicInquirySuccess 验证公开提交成功并落库。
func TestPublicInquirySuccess(t *testing.T) {
	srv := buildTestServer(t, "../../themes")

	w := inquiryPost(t, srv, validInquiryJSON)
	if w.Code != http.StatusOK {
		t.Fatalf("提交 = %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int   `json:"code"`
		ID   int64 `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Code != 0 || resp.ID < 1 {
		t.Fatalf("响应异常: %+v", resp)
	}

	got, err := srv.store.InquiryRepo().Get(context.Background(), resp.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Company != "Acme Foods" || got.Status != "new" {
		t.Errorf("落库内容异常: %+v", got)
	}
	if got.Lang != "en" {
		t.Errorf("lang 应为 en，实际 %q", got.Lang)
	}
}

// TestPublicInquiryValidation 验证 5 类非法输入返回 422 且不落库。
func TestPublicInquiryValidation(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	cases := []struct {
		name string
		body string
	}{
		{"缺 name", `{"company":"A","email":"a@b.com","country":"KE"}`},
		{"缺 company", `{"name":"A","email":"a@b.com","country":"KE"}`},
		{"缺 country", `{"name":"A","company":"A","email":"a@b.com"}`},
		{"email 带 query", `{"name":"A","company":"A","email":"a@b.com?subject=x","country":"KE"}`},
		{"email 带尖括号", `{"name":"A","company":"A","email":"<a@b.com>","country":"KE"}`},
		{"capacity 含分号", `{"name":"A","company":"A","email":"a@b.com","country":"KE","capacity":"100;drop"}`},
		{"JSON 格式错", `{not json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetLimiter(srv)
			w := inquiryPost(t, srv, tc.body)
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("期望 422，实际 %d %s", w.Code, w.Body.String())
			}
		})
	}
	// 全部失败后库里应为 0 条
	_, total, err := srv.store.InquiryRepo().List(context.Background(), store.InquiryFilter{Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 0 {
		t.Errorf("校验失败不应落库，实际 %d 条", total)
	}
}

// TestPublicInquiryHoneypot 验证蜜罐回 200 但不落库。
func TestPublicInquiryHoneypot(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	body := `{"name":"Bot","company":"Spam Inc","email":"bot@spam.com","country":"XX","website":"http://spam"}`
	w := inquiryPost(t, srv, body)
	if w.Code != http.StatusOK {
		t.Fatalf("蜜罐应回 200，实际 %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.ID != 0 {
		t.Errorf("蜜罐应返回 id=0，实际 %d", resp.ID)
	}
	_, total, _ := srv.store.InquiryRepo().List(context.Background(), store.InquiryFilter{Page: 1, PerPage: 10})
	if total != 0 {
		t.Errorf("蜜罐不应落库，实际 %d 条", total)
	}
}

// TestPublicInquiryMemoryRateLimit 验证进程内限流器本身按每分钟 5 次计数。
//
// 注意：端到端第 4 次就会被业务层 IP 限制（ipMax=3）先拦下，
// 所以这里直接测限流器对象，测的是「内存层阈值是否按配置生效」。
func TestPublicInquiryMemoryRateLimit(t *testing.T) {
	l := newPublicRateLimiter(5, time.Minute)
	now := time.Now()
	for i := 0; i < 5; i++ {
		if !l.allow("1.2.3.4", now) {
			t.Fatalf("第 %d 次应放行", i+1)
		}
	}
	if l.allow("1.2.3.4", now) {
		t.Fatal("第 6 次应被拒绝")
	}
	// 其他 IP 不受影响
	if !l.allow("5.6.7.8", now) {
		t.Error("不同 IP 应独立计数")
	}
	// 窗口过期后恢复
	if !l.allow("1.2.3.4", now.Add(2*time.Minute)) {
		t.Error("窗口过期后应放行")
	}
}

// TestPublicInquiryEndToEndRateLimit 验证端到端第 4 次提交被业务层 IP 限制拒绝。
func TestPublicInquiryEndToEndRateLimit(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	resetLimiter(srv)

	// 业务层 ipMax=3：前 3 次成功，第 4 次 429。
	for i := 0; i < 3; i++ {
		body := strings.Replace(validInquiryJSON, "alice@acme.com", "e"+strconv.Itoa(i)+"@acme.com", 1)
		if w := inquiryPost(t, srv, body); w.Code != http.StatusOK {
			t.Fatalf("第 %d 次应 200，实际 %d %s", i+1, w.Code, w.Body.String())
		}
	}
	body := strings.Replace(validInquiryJSON, "alice@acme.com", "e9@acme.com", 1)
	if w := inquiryPost(t, srv, body); w.Code != http.StatusTooManyRequests {
		t.Fatalf("第 4 次应 429（业务层 IP 限制），实际 %d %s", w.Code, w.Body.String())
	}
}

// TestPublicInquiryBusinessRateLimit 验证业务层 IP 频次：清空内存限流后仍受 DB 计数限制。
func TestPublicInquiryBusinessRateLimit(t *testing.T) {
	srv := buildTestServer(t, "../../themes")

	// 每次提交后重置内存限流器，模拟「跨分钟」的持续请求，只留业务层 IP 限制生效。
	for i := 0; i < 3; i++ {
		resetLimiter(srv)
		body := strings.Replace(validInquiryJSON, "alice@acme.com", "b"+strconv.Itoa(i)+"@acme.com", 1)
		if w := inquiryPost(t, srv, body); w.Code != http.StatusOK {
			t.Fatalf("第 %d 次应 200，实际 %d %s", i+1, w.Code, w.Body.String())
		}
	}
	resetLimiter(srv)
	body := strings.Replace(validInquiryJSON, "alice@acme.com", "b9@acme.com", 1)
	if w := inquiryPost(t, srv, body); w.Code != http.StatusTooManyRequests {
		t.Fatalf("第 4 次应被业务层 IP 限制拒绝（429），实际 %d %s", w.Code, w.Body.String())
	}
}

// TestAdminInquiryEndpointsRequireAuth 验证 6 条后台路由未登录时 401。
func TestAdminInquiryEndpointsRequireAuth(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/inquiries"},
		{http.MethodGet, "/api/inquiries/stats"},
		{http.MethodGet, "/api/inquiries/export"},
		{http.MethodGet, "/api/inquiries/1"},
		{http.MethodPatch, "/api/inquiries/1"},
		{http.MethodDelete, "/api/inquiries/1"},
	}
	for _, r := range routes {
		req := httptest.NewRequest(r.method, r.path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.engine.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s 期望 401，实际 %d", r.method, r.path, w.Code)
		}
	}
}

// TestAdminInquiryFlow 验证后台完整闭环：提交 → 列表 → 统计 → 详情 → 改状态 → 导出 → 删除。
func TestAdminInquiryFlow(t *testing.T) {
	srv := buildTestServer(t, "../../themes")

	// 1) 前台提交 2 条
	for i := 0; i < 2; i++ {
		body := strings.Replace(validInquiryJSON, "alice@acme.com", "flow"+strconv.Itoa(i)+"@acme.com", 1)
		if w := inquiryPost(t, srv, body); w.Code != http.StatusOK {
			t.Fatalf("提交失败 %d %s", w.Code, w.Body.String())
		}
	}

	// 2) 登录拿 token
	lr := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"admin123"}`))
	lr.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	srv.engine.ServeHTTP(lw, lr)
	if lw.Code != http.StatusOK {
		t.Fatalf("login = %d %s", lw.Code, lw.Body.String())
	}
	var loginResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	json.Unmarshal(lw.Body.Bytes(), &loginResp)
	tok := loginResp.Data.Token
	if tok == "" {
		t.Fatal("未取得 token")
	}

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		srv.engine.ServeHTTP(w, req)
		return w
	}

	// 3) 列表
	w := call(http.MethodGet, "/api/inquiries?page=1&per_page=10", "")
	if w.Code != http.StatusOK {
		t.Fatalf("列表 = %d %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Data struct {
			Items []store.Inquiry `json:"items"`
			Total int             `json:"total"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Data.Total != 2 || len(listResp.Data.Items) != 2 {
		t.Fatalf("列表期望 2 条，实际 total=%d len=%d", listResp.Data.Total, len(listResp.Data.Items))
	}
	firstID := listResp.Data.Items[0].ID

	// 4) 状态筛选（new 应 2 条，closed 应 0 条）
	w = call(http.MethodGet, "/api/inquiries?status=closed", "")
	if w.Code != http.StatusOK {
		t.Fatalf("筛选 = %d", w.Code)
	}
	json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Data.Total != 0 {
		t.Errorf("closed 应为 0 条，实际 %d", listResp.Data.Total)
	}

	// 5) 非法状态筛选 → 422
	if w = call(http.MethodGet, "/api/inquiries?status=bogus", ""); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("非法状态期望 422，实际 %d", w.Code)
	}

	// 6) 统计
	w = call(http.MethodGet, "/api/inquiries/stats", "")
	if w.Code != http.StatusOK {
		t.Fatalf("统计 = %d %s", w.Code, w.Body.String())
	}
	var statsResp struct {
		Data store.InquiryStats `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &statsResp)
	if statsResp.Data.Total != 2 || statsResp.Data.New != 2 {
		t.Errorf("统计异常: %+v", statsResp.Data)
	}

	// 7) 详情
	w = call(http.MethodGet, "/api/inquiries/"+strconv.FormatInt(firstID, 10), "")
	if w.Code != http.StatusOK {
		t.Fatalf("详情 = %d %s", w.Code, w.Body.String())
	}
	// 不存在的 ID → 404
	if w = call(http.MethodGet, "/api/inquiries/99999", ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在期望 404，实际 %d", w.Code)
	}
	// 非法 ID → 422
	if w = call(http.MethodGet, "/api/inquiries/abc", ""); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("非法 ID 期望 422，实际 %d", w.Code)
	}

	// 8) 改状态 + 备注
	w = call(http.MethodPatch, "/api/inquiries/"+strconv.FormatInt(firstID, 10), `{"status":"contacted","note":"called 2026-12-04"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s", w.Code, w.Body.String())
	}
	var patchResp struct {
		Data store.Inquiry `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &patchResp)
	if patchResp.Data.Status != "contacted" || patchResp.Data.Note != "called 2026-12-04" {
		t.Errorf("PATCH 未生效: %+v", patchResp.Data)
	}

	// 9) PATCH 空 body → 400
	if w = call(http.MethodPatch, "/api/inquiries/"+strconv.FormatInt(firstID, 10), `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("空 PATCH 期望 400，实际 %d", w.Code)
	}
	// 10) PATCH 非法状态 → 422
	if w = call(http.MethodPatch, "/api/inquiries/"+strconv.FormatInt(firstID, 10), `{"status":"bogus"}`); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("非法状态 PATCH 期望 422，实际 %d", w.Code)
	}

	// 11) 导出 CSV：含 BOM、表头、2 行数据
	w = call(http.MethodGet, "/api/inquiries/export", "")
	if w.Code != http.StatusOK {
		t.Fatalf("导出 = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Content-Type 应为 text/csv，实际 %q", ct)
	}
	raw := w.Body.Bytes()
	if len(raw) < 3 || raw[0] != 0xEF || raw[1] != 0xBB || raw[2] != 0xBF {
		t.Error("导出缺少 UTF-8 BOM")
	}
	csvBody := string(raw[3:])
	if !strings.Contains(csvBody, "ID,Created At,Status") {
		t.Errorf("导出缺少表头: %s", csvBody[:min(80, len(csvBody))])
	}
	if strings.Contains(csvBody, "9.9.9.9") {
		t.Error("导出不应包含 IP")
	}
	// 表头 + 2 行
	if lines := strings.Count(strings.TrimSpace(csvBody), "\n") + 1; lines != 3 {
		t.Errorf("CSV 期望 3 行（表头+2），实际 %d", lines)
	}

	// 12) 删除
	if w = call(http.MethodDelete, "/api/inquiries/"+strconv.FormatInt(firstID, 10), ""); w.Code != http.StatusOK {
		t.Fatalf("删除 = %d %s", w.Code, w.Body.String())
	}
	_, total, _ := srv.store.InquiryRepo().List(context.Background(), store.InquiryFilter{Page: 1, PerPage: 10})
	if total != 1 {
		t.Errorf("删除后期望剩 1 条，实际 %d", total)
	}
	// 重复删除 → 404
	if w = call(http.MethodDelete, "/api/inquiries/"+strconv.FormatInt(firstID, 10), ""); w.Code != http.StatusNotFound {
		t.Errorf("重复删除期望 404，实际 %d", w.Code)
	}
}

// TestPublicInquiryBodyTooLarge 验证超大 body 被拒绝（不返回 200）。
func TestPublicInquiryBodyTooLarge(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	big := `{"name":"A","company":"A","email":"a@b.com","country":"KE","message":"` + strings.Repeat("x", 70*1024) + `"}`
	w := inquiryPost(t, srv, big)
	if w.Code == http.StatusOK {
		t.Fatalf("超大 body 不应成功，实际 %d", w.Code)
	}
	_, total, _ := srv.store.InquiryRepo().List(context.Background(), store.InquiryFilter{Page: 1, PerPage: 10})
	if total != 0 {
		t.Errorf("超大 body 不应落库，实际 %d 条", total)
	}
}

// ---------- TASK-08：状态机 / 操作记录 / 软删除 ----------

// adminLogin 登录并返回带 token 的调用器。
func adminLogin(t *testing.T, srv *Server) func(method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	lr := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"admin123"}`))
	lr.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	srv.engine.ServeHTTP(lw, lr)
	if lw.Code != http.StatusOK {
		t.Fatalf("login = %d %s", lw.Code, lw.Body.String())
	}
	var resp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	json.Unmarshal(lw.Body.Bytes(), &resp)
	if resp.Data.Token == "" {
		t.Fatal("未取得 token")
	}
	return func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+resp.Data.Token)
		w := httptest.NewRecorder()
		srv.engine.ServeHTTP(w, req)
		return w
	}
}

// seedInquiry 提交一条询盘并返回其 ID。
//
// 注意：公开接口的响应是 {"code":0,"message":"ok","id":N}，id 在顶层，
// 与后台接口统一的 {"data":...} 包装不同。
func seedInquiry(t *testing.T, srv *Server, email string) int64 {
	t.Helper()
	body := strings.Replace(validInquiryJSON, "alice@acme.com", email, 1)
	w := inquiryPost(t, srv, body)
	if w.Code != http.StatusOK {
		t.Fatalf("提交询盘失败 %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析提交响应失败: %v", err)
	}
	if resp.ID == 0 {
		t.Fatalf("提交未返回有效 ID，响应：%s", w.Body.String())
	}
	return resp.ID
}

// TestInquiryStatusMachineHTTP 验证状态流转规则通过 HTTP 生效。
func TestInquiryStatusMachineHTTP(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	call := adminLogin(t, srv)
	id := seedInquiry(t, srv, "sm@acme.com")
	path := "/api/inquiries/" + strconv.FormatInt(id, 10)

	// new 直接跳 won 必须被拒绝
	w := call(http.MethodPatch, path, `{"status":"won"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("new→won 应 422，实际 %d %s", w.Code, w.Body.String())
	}

	// 正常路径 new → contacted → quoted → won
	for _, st := range []string{"contacted", "quoted", "won"} {
		w = call(http.MethodPatch, path, `{"status":"`+st+`"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("流转到 %s 失败 %d %s", st, w.Code, w.Body.String())
		}
		var r struct {
			Data store.Inquiry `json:"data"`
		}
		json.Unmarshal(w.Body.Bytes(), &r)
		if r.Data.Status != st {
			t.Errorf("状态应为 %s，实际 %s", st, r.Data.Status)
		}
	}

	// closed 必须填原因
	if w = call(http.MethodPatch, path, `{"status":"closed"}`); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("关闭不填原因应 422，实际 %d", w.Code)
	}
	if w = call(http.MethodPatch, path, `{"status":"closed","note":"订单取消"}`); w.Code != http.StatusOK {
		t.Errorf("关闭带原因应 200，实际 %d %s", w.Code, w.Body.String())
	}
}

// TestInquiryActivityRecordsRealOperator 操作记录必须记录真实登录用户，且不可伪造。
func TestInquiryActivityRecordsRealOperator(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	call := adminLogin(t, srv)
	id := seedInquiry(t, srv, "op@acme.com")
	path := "/api/inquiries/" + strconv.FormatInt(id, 10)

	// 请求体里故意塞伪造的 operator_id，必须被忽略
	w := call(http.MethodPatch, path, `{"status":"contacted","note":"联系过","operator_id":9999,"operator":"hacker"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("改状态失败 %d %s", w.Code, w.Body.String())
	}

	w = call(http.MethodGet, path+"/activities", "")
	if w.Code != http.StatusOK {
		t.Fatalf("查操作记录失败 %d %s", w.Code, w.Body.String())
	}
	var r struct {
		Data struct {
			Items []store.InquiryActivity `json:"items"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &r)
	if len(r.Data.Items) != 1 {
		t.Fatalf("期望 1 条记录，实际 %d", len(r.Data.Items))
	}
	a := r.Data.Items[0]
	if a.EventType != "status_changed" || a.FromStatus != "new" || a.ToStatus != "contacted" {
		t.Errorf("记录内容错误: %+v", a)
	}
	// 关键断言：操作人是 admin，不是请求体里的 9999
	if a.OperatorID == 9999 || a.Operator == "hacker" {
		t.Errorf("操作人可被伪造！实际 %+v", a)
	}
	if a.OperatorID == 0 || a.Operator != "admin" {
		t.Errorf("操作人应为 admin，实际 id=%d name=%q", a.OperatorID, a.Operator)
	}
}

// TestInquiryAddNoteHTTP 追加备注接口。
func TestInquiryAddNoteHTTP(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	call := adminLogin(t, srv)
	id := seedInquiry(t, srv, "note@acme.com")
	path := "/api/inquiries/" + strconv.FormatInt(id, 10)

	w := call(http.MethodPost, path+"/notes", `{"note":"客户要求补充参数表"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("加备注失败 %d %s", w.Code, w.Body.String())
	}
	var r struct {
		Data store.Inquiry `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &r)
	if r.Data.Note != "客户要求补充参数表" {
		t.Errorf("备注未生效：%q", r.Data.Note)
	}
	if r.Data.Status != "new" {
		t.Errorf("加备注不应改状态，实际 %s", r.Data.Status)
	}

	// 空备注拒绝
	if w = call(http.MethodPost, path+"/notes", `{"note":"  "}`); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("空备注应 422，实际 %d", w.Code)
	}

	// 操作记录里有 note_added
	w = call(http.MethodGet, path+"/activities", "")
	var ar struct {
		Data struct {
			Items []store.InquiryActivity `json:"items"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &ar)
	if len(ar.Data.Items) != 1 || ar.Data.Items[0].EventType != "note_added" {
		t.Errorf("应有 note_added 记录，实际 %+v", ar.Data.Items)
	}
}

// TestInquirySoftDeleteHTTP 删除后列表不可见，但操作记录仍可查。
func TestInquirySoftDeleteHTTP(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	call := adminLogin(t, srv)
	id := seedInquiry(t, srv, "del@acme.com")
	path := "/api/inquiries/" + strconv.FormatInt(id, 10)

	if w := call(http.MethodDelete, path, ""); w.Code != http.StatusOK {
		t.Fatalf("删除失败 %d %s", w.Code, w.Body.String())
	}

	// 列表应为空
	w := call(http.MethodGet, "/api/inquiries?page=1&per_page=10", "")
	var lr struct {
		Data struct {
			Total int `json:"total"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &lr)
	if lr.Data.Total != 0 {
		t.Errorf("删除后列表应为空，实际 total=%d", lr.Data.Total)
	}

	// 详情 404
	if w = call(http.MethodGet, path, ""); w.Code != http.StatusNotFound {
		t.Errorf("删除后详情应 404，实际 %d", w.Code)
	}

	// 操作记录仍可查（审计痕迹）
	w = call(http.MethodGet, path+"/activities", "")
	if w.Code != http.StatusOK {
		t.Errorf("删除后仍应能查操作记录，实际 %d", w.Code)
	}
	var ar struct {
		Data struct {
			Items []store.InquiryActivity `json:"items"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &ar)
	if len(ar.Data.Items) != 1 || ar.Data.Items[0].EventType != "deleted" {
		t.Errorf("应留下 deleted 记录，实际 %+v", ar.Data.Items)
	}
	if ar.Data.Items[0].Operator != "admin" {
		t.Errorf("删除人应为 admin，实际 %q", ar.Data.Items[0].Operator)
	}

	// 重复删除 404
	if w = call(http.MethodDelete, path, ""); w.Code != http.StatusNotFound {
		t.Errorf("重复删除应 404，实际 %d", w.Code)
	}
}

// TestInquiryNewRoutesRequireAuth 新增路由必须鉴权。
func TestInquiryNewRoutesRequireAuth(t *testing.T) {
	srv := buildTestServer(t, "../../themes")
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/inquiries/1/activities"},
		{http.MethodPost, "/api/inquiries/1/notes"},
	}
	for _, r := range routes {
		req := httptest.NewRequest(r.method, r.path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.engine.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s 期望 401，实际 %d", r.method, r.path, w.Code)
		}
	}
}
