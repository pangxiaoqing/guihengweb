package inquiry

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"dulizhan/internal/errs"
	"dulizhan/internal/store"
)

// fakeRepo 是内存版 InquiryRepo，用于隔离测试业务逻辑。
type fakeRepo struct {
	mu         sync.Mutex
	items      []store.Inquiry
	activities []store.InquiryActivity
	nextID     int64
	failOn     string // 非空时对应方法返回错误，用于测错误传播
}

func newFakeRepo() *fakeRepo { return &fakeRepo{nextID: 1} }

func (r *fakeRepo) Create(_ context.Context, in *store.Inquiry) error {
	if r.failOn == "create" {
		return errors.New("boom")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	in.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	in.CreatedAt, in.UpdatedAt = now, now
	r.items = append(r.items, *in)
	return nil
}

func (r *fakeRepo) List(_ context.Context, f store.InquiryFilter) ([]store.Inquiry, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]store.Inquiry, 0, len(r.items))
	for _, it := range r.items {
		if f.Status != "" && it.Status != f.Status {
			continue
		}
		out = append(out, it)
	}
	return out, len(out), nil
}

func (r *fakeRepo) Get(_ context.Context, id int64) (store.Inquiry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, it := range r.items {
		// 与真实仓储一致：已软删除的记录对调用方等同于不存在。
		if it.ID == id && it.DeletedAt.IsZero() {
			return it, nil
		}
	}
	return store.Inquiry{}, errs.ErrNotFound
}

func (r *fakeRepo) UpdateStatus(_ context.Context, id int64, status, note string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.items {
		if r.items[i].ID == id {
			if status != "" {
				r.items[i].Status = status
			}
			if note != "" {
				r.items[i].Note = note
			}
			return nil
		}
	}
	return errs.ErrNotFound
}

func (r *fakeRepo) Delete(_ context.Context, id int64) error {
	return r.SoftDelete(context.Background(), id, 0)
}

// SoftDelete 模拟软删除：保留记录、打上删除时间。
func (r *fakeRepo) SoftDelete(_ context.Context, id, operatorID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.items {
		if r.items[i].ID == id && r.items[i].DeletedAt.IsZero() {
			r.items[i].DeletedAt = time.Now().UTC()
			r.items[i].DeletedBy = operatorID
			return nil
		}
	}
	return errs.ErrNotFound
}

// AddActivity 追加操作记录。
func (r *fakeRepo) AddActivity(_ context.Context, a *store.InquiryActivity) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a.ID = int64(len(r.activities) + 1)
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	r.activities = append(r.activities, *a)
	return nil
}

// ListActivities 返回某询盘的操作记录。
func (r *fakeRepo) ListActivities(_ context.Context, inquiryID int64) ([]store.InquiryActivity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]store.InquiryActivity, 0)
	for _, a := range r.activities {
		if a.InquiryID == inquiryID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (r *fakeRepo) CountRecentByIP(_ context.Context, ip string, since time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, it := range r.items {
		if it.IP == ip && !it.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (r *fakeRepo) CountRecentByEmail(_ context.Context, email string, since time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, it := range r.items {
		if strings.EqualFold(it.Email, email) && !it.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (r *fakeRepo) Stats(_ context.Context, _ time.Time) (store.InquiryStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var st store.InquiryStats
	for _, it := range r.items {
		st.Total++
		switch it.Status {
		case "new":
			st.New++
		case "contacted":
			st.Contact++
		case "quoted":
			st.Quoted++
		case "closed":
			st.Closed++
		case "spam":
			st.Spam++
		}
	}
	return st, nil
}

// captureNotifier 记录收到的通知，用于验证异步发送被触发。
type captureNotifier struct {
	mu   sync.Mutex
	got  []store.Inquiry
	err  error
	wait chan struct{}
}

func (n *captureNotifier) Notify(_ context.Context, in store.Inquiry) error {
	n.mu.Lock()
	n.got = append(n.got, in)
	n.mu.Unlock()
	if n.wait != nil {
		select {
		case n.wait <- struct{}{}:
		default:
		}
	}
	return n.err
}

func validInput() Input {
	return Input{
		Name:        "Alice",
		Company:     "Acme Foods",
		Email:       "alice@acme.com",
		Country:     "Kenya",
		Industry:    "Food",
		ProductType: "Electric 72kW",
		Capacity:    "100 kg/h",
		Pressure:    "0.7",
		Fuel:        "electric",
		Message:     "Please quote.",
		SourcePage:  "product",
		SourceURL:   "https://example.com/p",
		Lang:        "en",
	}
}

func TestSubmitSuccess(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)

	id, err := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if id != 1 {
		t.Errorf("ID 期望 1，实际 %d", id)
	}
	got, err := repo.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != "new" {
		t.Errorf("状态应为 new，实际 %q", got.Status)
	}
	if got.IP != "1.1.1.1" || got.UserAgent != "ua" {
		t.Errorf("IP/UA 未落库: %+v", got)
	}
}

// TestSubmitHoneypot 验证蜜罐：返回 (0, nil)，不落库。
func TestSubmitHoneypot(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)

	in := validInput()
	in.Website = "http://spam.example"
	id, err := svc.Submit(context.Background(), in, "1.1.1.1", "ua")
	if err != nil {
		t.Fatalf("蜜罐应静默成功，实际错误 %v", err)
	}
	if id != 0 {
		t.Errorf("蜜罐应返回 0，实际 %d", id)
	}
	if len(repo.items) != 0 {
		t.Errorf("蜜罐不应落库，实际 %d 条", len(repo.items))
	}
}

// TestSubmitHoneypotWhitespaceOnly 验证只有空格不算命中（防误伤）。
func TestSubmitHoneypotWhitespaceOnly(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	in := validInput()
	in.Website = "   "
	if _, err := svc.Submit(context.Background(), in, "1.1.1.1", "ua"); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if len(repo.items) != 1 {
		t.Errorf("空白蜜罐应正常落库，实际 %d 条", len(repo.items))
	}
}

func TestSubmitValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Input)
	}{
		{"name 空", func(in *Input) { in.Name = "" }},
		{"name 超长", func(in *Input) { in.Name = strings.Repeat("a", 101) }},
		{"company 空", func(in *Input) { in.Company = "" }},
		{"company 超长", func(in *Input) { in.Company = strings.Repeat("a", 201) }},
		{"country 空", func(in *Input) { in.Country = "" }},
		{"email 空", func(in *Input) { in.Email = "" }},
		{"email 无 @", func(in *Input) { in.Email = "alice.acme.com" }},
		{"email 无域名点", func(in *Input) { in.Email = "alice@localhost" }},
		{"email 带 mailto query", func(in *Input) { in.Email = "a@b.com?subject=x" }},
		{"email 带尖括号", func(in *Input) { in.Email = "<a@b.com>" }},
		{"email 带逗号", func(in *Input) { in.Email = "a@b.com,c@d.com" }},
		{"email 带空格", func(in *Input) { in.Email = "a @b.com" }},
		{"email 带换行", func(in *Input) { in.Email = "a@b.com\nBcc: x@y.com" }},
		{"capacity 含分号", func(in *Input) { in.Capacity = "100;drop" }},
		{"capacity 含引号", func(in *Input) { in.Capacity = `100" OR 1=1` }},
		{"capacity 含尖括号", func(in *Input) { in.Capacity = "<script>" }},
		{"pressure 含分号", func(in *Input) { in.Pressure = "0.7;rm" }},
		{"message 超长", func(in *Input) { in.Message = strings.Repeat("x", 2001) }},
		{"industry 超长", func(in *Input) { in.Industry = strings.Repeat("x", 2001) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeRepo()
			svc := New(repo, nil)
			in := validInput()
			tc.mutate(&in)
			_, err := svc.Submit(context.Background(), in, "1.1.1.1", "ua")
			if !errors.Is(err, errs.ErrValidation) {
				t.Fatalf("期望 ErrValidation，实际 %v", err)
			}
			if len(repo.items) != 0 {
				t.Errorf("校验失败不应落库，实际 %d 条", len(repo.items))
			}
		})
	}
}

// TestSubmitRateLimitByIP 验证同一 IP 10 分钟内第 4 次被拒。
func TestSubmitRateLimitByIP(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)

	for i := 0; i < ipMax; i++ {
		in := validInput()
		in.Email = "u" + string(rune('a'+i)) + "@x.com"
		if _, err := svc.Submit(context.Background(), in, "9.9.9.9", "ua"); err != nil {
			t.Fatalf("第 %d 次应成功，实际 %v", i+1, err)
		}
	}
	in := validInput()
	in.Email = "other@x.com"
	_, err := svc.Submit(context.Background(), in, "9.9.9.9", "ua")
	if !errors.Is(err, errs.ErrRateLimited) {
		t.Fatalf("第 %d 次应 ErrRateLimited，实际 %v", ipMax+1, err)
	}
}

// TestSubmitRateLimitByEmail 验证同一邮箱 1 小时内第 6 次被拒（换 IP 也拦得住）。
func TestSubmitRateLimitByEmail(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)

	for i := 0; i < emailMax; i++ {
		in := validInput()
		// 每次换 IP，绕开 IP 限制，验证邮箱维度独立生效。
		ip := "10.0.0." + string(rune('1'+i))
		if _, err := svc.Submit(context.Background(), in, ip, "ua"); err != nil {
			t.Fatalf("第 %d 次应成功，实际 %v", i+1, err)
		}
	}
	in := validInput()
	_, err := svc.Submit(context.Background(), in, "10.0.0.99", "ua")
	if !errors.Is(err, errs.ErrRateLimited) {
		t.Fatalf("第 %d 次应 ErrRateLimited，实际 %v", emailMax+1, err)
	}
}

// TestSubmitNotifyAsync 验证落库后触发通知，且通知内容是刚落库的记录。
func TestSubmitNotifyAsync(t *testing.T) {
	repo := newFakeRepo()
	notifier := &captureNotifier{wait: make(chan struct{}, 1)}
	svc := New(repo, notifier)

	id, err := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	select {
	case <-notifier.wait:
	case <-time.After(2 * time.Second):
		t.Fatal("通知未在 2s 内触发")
	}
	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	if len(notifier.got) != 1 {
		t.Fatalf("期望 1 条通知，实际 %d", len(notifier.got))
	}
	if notifier.got[0].ID != id {
		t.Errorf("通知的 ID 应为 %d，实际 %d", id, notifier.got[0].ID)
	}
}

// TestSubmitNotifyFailureDoesNotFailRequest 验证邮件失败不影响提交成功。
func TestSubmitNotifyFailureDoesNotFailRequest(t *testing.T) {
	repo := newFakeRepo()
	notifier := &captureNotifier{wait: make(chan struct{}, 1), err: errors.New("smtp down")}
	svc := New(repo, notifier)

	if _, err := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua"); err != nil {
		t.Fatalf("邮件失败不应让提交失败，实际 %v", err)
	}
	if len(repo.items) != 1 {
		t.Errorf("应已落库 1 条，实际 %d", len(repo.items))
	}
	select {
	case <-notifier.wait:
	case <-time.After(2 * time.Second):
		t.Fatal("通知未触发")
	}
}

// TestSubmitRepoErrorPropagates 验证仓储错误向上传递（不回假成功）。
func TestSubmitRepoErrorPropagates(t *testing.T) {
	repo := newFakeRepo()
	repo.failOn = "create"
	svc := New(repo, nil)
	_, err := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")
	if err == nil {
		t.Fatal("仓储失败应返回错误")
	}
	if errors.Is(err, errs.ErrValidation) || errors.Is(err, errs.ErrRateLimited) {
		t.Errorf("应是普通错误，实际 %v", err)
	}
}

// TestNormalizeTrimsAndDefaults 验证去空格、语言兜底、超长截断。
func TestNormalizeTrimsAndDefaults(t *testing.T) {
	in := validInput()
	in.Name = "  Alice  "
	in.Company = "  Acme  "
	in.Email = "  alice@acme.com  "
	in.Lang = "fr"
	ua := strings.Repeat("u", 600)
	in.SourceURL = strings.Repeat("h", 600)

	rec, err := normalize(in, "1.1.1.1", ua)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if rec.Name != "Alice" || rec.Company != "Acme" || rec.Email != "alice@acme.com" {
		t.Errorf("未去空格: %+v", rec)
	}
	if rec.Lang != "en" {
		t.Errorf("非法语言应兜底为 en，实际 %q", rec.Lang)
	}
	if len(rec.UserAgent) != maxUserAgent {
		t.Errorf("UA 应截断到 %d，实际 %d", maxUserAgent, len(rec.UserAgent))
	}
	if len(rec.SourceURL) != maxSourceURL {
		t.Errorf("SourceURL 应截断到 %d，实际 %d", maxSourceURL, len(rec.SourceURL))
	}
}

func TestUpdateStatusValidation(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	in := validInput()
	id, _ := svc.Submit(context.Background(), in, "1.1.1.1", "ua")

	// 合法状态
	if err := svc.UpdateStatus(context.Background(), id, "contacted", "called", nil); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	got, _ := repo.Get(context.Background(), id)
	if got.Status != "contacted" || got.Note != "called" {
		t.Errorf("更新未生效: %+v", got)
	}

	// 非法状态
	if err := svc.UpdateStatus(context.Background(), id, "bogus", "", nil); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("非法状态应 ErrValidation，实际 %v", err)
	}
	// 备注超长
	if err := svc.UpdateStatus(context.Background(), id, "", strings.Repeat("n", 2001), nil); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("备注超长应 ErrValidation，实际 %v", err)
	}
	// 不存在
	if err := svc.UpdateStatus(context.Background(), 999, "new", "", nil); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("不存在应 ErrNotFound，实际 %v", err)
	}
}

func TestListValidation(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	if _, _, err := svc.List(context.Background(), store.InquiryFilter{Status: "bogus"}); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("非法状态应 ErrValidation，实际 %v", err)
	}
	// per_page 越界应被夹到默认值而非报错
	if _, _, err := svc.List(context.Background(), store.InquiryFilter{PerPage: 9999}); err != nil {
		t.Errorf("per_page 越界应自动纠正，实际 %v", err)
	}
	if _, _, err := svc.List(context.Background(), store.InquiryFilter{Page: -1}); err != nil {
		t.Errorf("page 非法应自动纠正，实际 %v", err)
	}
}

// TestCSVRowMatchesHeader 验证表头与行长度一致（导出不错列）。
func TestCSVRowMatchesHeader(t *testing.T) {
	in := store.Inquiry{ID: 1, Status: "new", Company: "Acme", Name: "Alice", Email: "a@b.com"}
	row := CSVRow(in)
	if len(row) != len(CSVHeader) {
		t.Fatalf("列数不一致：header=%d row=%d", len(CSVHeader), len(row))
	}
}

// TestCSVRowExcludesPrivacyFields 验证导出不含 IP/UA。
func TestCSVRowExcludesPrivacyFields(t *testing.T) {
	in := store.Inquiry{ID: 1, IP: "9.9.9.9", UserAgent: "secret-agent"}
	row := CSVRow(in)
	for _, v := range row {
		if strings.Contains(v, "9.9.9.9") || strings.Contains(v, "secret-agent") {
			t.Fatalf("导出不应包含隐私字段，发现 %q", v)
		}
	}
}
