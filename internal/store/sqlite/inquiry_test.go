package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dulizhan/internal/errs"
	"dulizhan/internal/store"
)

func newInquiry(i int) *store.Inquiry {
	return &store.Inquiry{
		Name:        "Alice",
		Company:     "Acme Foods",
		Email:       "alice@acme.com",
		Country:     "Kenya",
		Industry:    "Food",
		ProductType: "Electric 72kW",
		Capacity:    "100 kg/h",
		Pressure:    "0.7",
		Fuel:        "electric",
		Message:     "Need a quotation.",
		SourcePage:  "product",
		SourceURL:   "https://example.com/product/x",
		IP:          "1.2.3." + string(rune('0'+i)),
		UserAgent:   "test-agent",
		Lang:        "en",
	}
}

func TestInquiryRepoCreateAndGet(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if in.ID == 0 {
		t.Fatal("Create 未回填 ID")
	}
	if in.Status != "new" {
		t.Errorf("默认状态应为 new，实际 %q", in.Status)
	}
	if in.CreatedAt.IsZero() || in.UpdatedAt.IsZero() {
		t.Error("Create 未回填时间")
	}

	got, err := repo.Get(ctx, in.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Email != in.Email || got.Company != in.Company || got.Capacity != in.Capacity {
		t.Errorf("字段不一致: %+v", got)
	}
	if !got.CreatedAt.Equal(in.CreatedAt.Truncate(time.Second)) {
		t.Errorf("created_at 往返不一致: want %v got %v", in.CreatedAt.Truncate(time.Second), got.CreatedAt)
	}
}

func TestInquiryRepoGetNotFound(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()
	if _, err := repo.Get(ctx, 99999); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("期望 ErrNotFound，实际 %v", err)
	}
}

func TestInquiryRepoListFilterAndPaging(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()

	// 造 5 条：3 条 new（其中 2 条 company 含 Acme），1 条 contacted，1 条 spam。
	for i := 1; i <= 3; i++ {
		in := newInquiry(i)
		if err := repo.Create(ctx, in); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	c := newInquiry(4)
	c.Company = "Beta Textile"
	c.Email = "bob@beta.com"
	if err := repo.Create(ctx, c); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.UpdateStatus(ctx, c.ID, "contacted", ""); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	s := newInquiry(5)
	s.Company = "Spam Bot"
	s.Email = "spam@bot.com"
	if err := repo.Create(ctx, s); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.UpdateStatus(ctx, s.ID, "spam", ""); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}

	// 全部
	items, total, err := repo.List(ctx, store.InquiryFilter{Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 5 || len(items) != 5 {
		t.Fatalf("全量期望 5，实际 total=%d len=%d", total, len(items))
	}
	// 按 created_at DESC, id DESC 排序：最后插入的排最前。
	if items[0].ID != s.ID {
		t.Errorf("排序错误，首条应为 id=%d，实际 %d", s.ID, items[0].ID)
	}

	// 状态筛选
	items, total, err = repo.List(ctx, store.InquiryFilter{Status: "new", Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("List(status): %v", err)
	}
	if total != 3 || len(items) != 3 {
		t.Fatalf("new 期望 3，实际 total=%d len=%d", total, len(items))
	}

	// 关键词筛选（company）
	_, total, err = repo.List(ctx, store.InquiryFilter{Search: "Acme", Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("List(search): %v", err)
	}
	if total != 3 {
		t.Errorf("搜索 Acme 期望 3，实际 %d", total)
	}

	// 分页：per_page=2 → 第 1 页 2 条，第 3 页 1 条，第 4 页 0 条。
	items, total, err = repo.List(ctx, store.InquiryFilter{Page: 1, PerPage: 2})
	if err != nil {
		t.Fatalf("List(page1): %v", err)
	}
	if total != 5 || len(items) != 2 {
		t.Errorf("第 1 页期望 total=5 len=2，实际 total=%d len=%d", total, len(items))
	}
	items, _, err = repo.List(ctx, store.InquiryFilter{Page: 3, PerPage: 2})
	if err != nil {
		t.Fatalf("List(page3): %v", err)
	}
	if len(items) != 1 {
		t.Errorf("第 3 页期望 1 条，实际 %d", len(items))
	}
	items, _, err = repo.List(ctx, store.InquiryFilter{Page: 4, PerPage: 2})
	if err != nil {
		t.Fatalf("List(page4): %v", err)
	}
	if len(items) != 0 {
		t.Errorf("第 4 页期望 0 条，实际 %d", len(items))
	}
}

// TestInquiryRepoSearchEscapesWildcards 验证 LIKE 通配符被转义：
// 搜 "%" 不应匹配全部记录，否则等于泄露全表。
func TestInquiryRepoSearchEscapesWildcards(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()

	a := newInquiry(1)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatalf("Create: %v", err)
	}
	b := newInquiry(2)
	b.Company = "100% Pure Ltd"
	b.Email = "b@pure.com"
	if err := repo.Create(ctx, b); err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, total, err := repo.List(ctx, store.InquiryFilter{Search: "%", Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 1 {
		t.Errorf("搜索 %% 应只命中含字面 %% 的 1 条，实际 %d", total)
	}

	_, total, err = repo.List(ctx, store.InquiryFilter{Search: "_", Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 0 {
		t.Errorf("搜索 _ 应命中 0 条（无字面下划线），实际 %d", total)
	}
}

func TestInquiryRepoUpdateStatus(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// 只改状态
	if err := repo.UpdateStatus(ctx, in.ID, "quoted", ""); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	got, _ := repo.Get(ctx, in.ID)
	if got.Status != "quoted" {
		t.Errorf("状态应为 quoted，实际 %q", got.Status)
	}
	if got.Note != "" {
		t.Errorf("备注不应被改动，实际 %q", got.Note)
	}
	// updated_at 精度为秒（tsLayout = RFC3339），同秒内写入无法断言“变新”，
	// 这里只校验它被写入且不早于 created_at。
	if got.UpdatedAt.Before(got.CreatedAt) {
		t.Errorf("updated_at 早于 created_at: %v < %v", got.UpdatedAt, got.CreatedAt)
	}

	// 只改备注
	if err := repo.UpdateStatus(ctx, in.ID, "", "called on Monday"); err != nil {
		t.Fatalf("UpdateStatus(note): %v", err)
	}
	got, _ = repo.Get(ctx, in.ID)
	if got.Note != "called on Monday" {
		t.Errorf("备注应为 called on Monday，实际 %q", got.Note)
	}
	if got.Status != "quoted" {
		t.Errorf("状态应保持 quoted，实际 %q", got.Status)
	}

	// 都不给：无操作，不报错
	if err := repo.UpdateStatus(ctx, in.ID, "", ""); err != nil {
		t.Errorf("空更新应无错，实际 %v", err)
	}

	// 不存在的 ID
	if err := repo.UpdateStatus(ctx, 99999, "new", ""); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("期望 ErrNotFound，实际 %v", err)
	}
}

func TestInquiryRepoDelete(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.Delete(ctx, in.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := repo.Get(ctx, in.ID); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("删除后应 ErrNotFound，实际 %v", err)
	}
	if err := repo.Delete(ctx, in.ID); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("重复删除应 ErrNotFound，实际 %v", err)
	}
}

func TestInquiryRepoCountRecent(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()
	now := time.Now().UTC()

	// 同一 IP 3 条、同一邮箱 2 条。
	for i := 1; i <= 3; i++ {
		in := newInquiry(i)
		in.IP = "9.9.9.9"
		in.Email = "same@x.com"
		if err := repo.Create(ctx, in); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}

	n, err := repo.CountRecentByIP(ctx, "9.9.9.9", now.Add(-10*time.Minute))
	if err != nil {
		t.Fatalf("CountRecentByIP: %v", err)
	}
	if n != 3 {
		t.Errorf("IP 计数期望 3，实际 %d", n)
	}

	n, err = repo.CountRecentByEmail(ctx, "same@x.com", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("CountRecentByEmail: %v", err)
	}
	if n != 3 {
		t.Errorf("邮箱计数期望 3，实际 %d", n)
	}

	// 窗口外（未来时间作为 since）应为 0。
	n, err = repo.CountRecentByIP(ctx, "9.9.9.9", now.Add(time.Hour))
	if err != nil {
		t.Fatalf("CountRecentByIP: %v", err)
	}
	if n != 0 {
		t.Errorf("窗口外期望 0，实际 %d", n)
	}

	// 不存在的 IP
	n, err = repo.CountRecentByIP(ctx, "8.8.8.8", now.Add(-10*time.Minute))
	if err != nil {
		t.Fatalf("CountRecentByIP: %v", err)
	}
	if n != 0 {
		t.Errorf("未知 IP 期望 0，实际 %d", n)
	}
}

func TestInquiryRepoStats(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()

	// 2 new + 1 contacted + 1 quoted + 1 closed + 1 spam = 6
	mk := func(status string, i int) {
		in := newInquiry(i)
		in.IP = "7.7.7." + string(rune('0'+i))
		in.Email = "u" + string(rune('0'+i)) + "@x.com"
		if err := repo.Create(ctx, in); err != nil {
			t.Fatalf("Create: %v", err)
		}
		if status != "new" {
			if err := repo.UpdateStatus(ctx, in.ID, status, ""); err != nil {
				t.Fatalf("UpdateStatus: %v", err)
			}
		}
	}
	mk("new", 1)
	mk("new", 2)
	mk("contacted", 3)
	mk("quoted", 4)
	mk("closed", 5)
	mk("spam", 6)

	st, err := repo.Stats(ctx, time.Now().UTC().AddDate(0, 0, -7))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if st.Total != 6 {
		t.Errorf("Total 期望 6，实际 %d", st.Total)
	}
	if st.New != 2 {
		t.Errorf("New 期望 2，实际 %d", st.New)
	}
	if st.Contact != 1 || st.Quoted != 1 || st.Closed != 1 || st.Spam != 1 {
		t.Errorf("分状态计数错误: %+v", st)
	}
	// Week 排除 spam：6 - 1 = 5
	if st.Week != 5 {
		t.Errorf("Week 期望 5（排除 spam），实际 %d", st.Week)
	}
}

func TestInquiryRepoStatsEmpty(t *testing.T) {
	ctx := context.Background()
	repo := newTestStore(t).InquiryRepo()
	st, err := repo.Stats(ctx, time.Now().UTC().AddDate(0, 0, -7))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if st != (store.InquiryStats{}) {
		t.Errorf("空表统计应全 0，实际 %+v", st)
	}
}

// TestInquiryTableExists 验证迁移建表（schema 常量幂等执行）。
func TestInquiryTableExists(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	// 直接走 repo 一次写入即证明表与索引可用。
	in := newInquiry(1)
	if err := st.InquiryRepo().Create(ctx, in); err != nil {
		t.Fatalf("表不可用: %v", err)
	}
	_ = strings.TrimSpace("")
}

// ---------- TASK-08：软删除与操作记录 ----------

// TestInquirySoftDelete 验证删除后列表/详情不可见，但底层数据仍在。
func TestInquirySoftDelete(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := repo.SoftDelete(ctx, in.ID, 42); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}

	// 详情查不到
	if _, err := repo.Get(ctx, in.ID); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("软删除后 Get 应 ErrNotFound，实际 %v", err)
	}
	// 列表查不到
	items, total, err := repo.List(ctx, store.InquiryFilter{Page: 1, PerPage: 20})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 0 || len(items) != 0 {
		t.Errorf("软删除后列表应为空，实际 total=%d len=%d", total, len(items))
	}
	// 统计也不计入
	stt, _ := repo.Stats(ctx, time.Now().UTC().AddDate(0, 0, -7))
	if stt.Total != 0 {
		t.Errorf("软删除后统计 Total 应为 0，实际 %d", stt.Total)
	}
	// 重复删除返回 NotFound
	if err := repo.SoftDelete(ctx, in.ID, 42); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("重复删除应 ErrNotFound，实际 %v", err)
	}
}

// TestInquirySoftDeleteKeepsData 直接查库确认记录还在（不是物理删除）。
func TestInquirySoftDeleteKeepsData(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.SoftDelete(ctx, in.ID, 7); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}

	// 用未过滤的原始查询确认行仍在
	raw, ok := st.(*Store)
	if !ok {
		t.Fatal("类型断言失败")
	}
	var cnt int
	if err := raw.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM inquiries WHERE id = ? AND deleted_at <> '' AND deleted_by = 7",
		in.ID).Scan(&cnt); err != nil {
		t.Fatalf("原始查询: %v", err)
	}
	if cnt != 1 {
		t.Errorf("软删除后底层记录应仍在且标记正确，实际计数 %d", cnt)
	}
}

// TestInquiryActivityCRUD 验证操作记录的写入与读取。
func TestInquiryActivityCRUD(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}

	a1 := &store.InquiryActivity{
		InquiryID: in.ID, EventType: "status_changed",
		FromStatus: "new", ToStatus: "contacted",
		OperatorID: 3, Operator: "alice", Note: "已电话联系",
	}
	if err := repo.AddActivity(ctx, a1); err != nil {
		t.Fatalf("AddActivity: %v", err)
	}
	if a1.ID == 0 {
		t.Error("AddActivity 未回填 ID")
	}
	if a1.CreatedAt.IsZero() {
		t.Error("AddActivity 未回填 CreatedAt")
	}

	got, err := repo.ListActivities(ctx, in.ID)
	if err != nil {
		t.Fatalf("ListActivities: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(got))
	}
	g := got[0]
	if g.EventType != "status_changed" || g.FromStatus != "new" || g.ToStatus != "contacted" {
		t.Errorf("记录内容错误: %+v", g)
	}
	if g.OperatorID != 3 || g.Operator != "alice" {
		t.Errorf("操作人错误: %+v", g)
	}
	if g.Note != "已电话联系" {
		t.Errorf("备注错误: %q", g.Note)
	}
}

// TestInquiryActivitySurvivesDelete 删除询盘后操作记录必须留存（审计要求）。
func TestInquiryActivitySurvivesDelete(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.AddActivity(ctx, &store.InquiryActivity{
		InquiryID: in.ID, EventType: "note_added", OperatorID: 1, Operator: "ops", Note: "跟进中",
	}); err != nil {
		t.Fatalf("AddActivity: %v", err)
	}
	if err := repo.SoftDelete(ctx, in.ID, 1); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}

	got, err := repo.ListActivities(ctx, in.ID)
	if err != nil {
		t.Fatalf("ListActivities: %v", err)
	}
	if len(got) != 1 {
		t.Errorf("删除后操作记录应留存，实际 %d 条", len(got))
	}
}

// TestInquiryActivityOrder 操作记录按时间正序返回。
func TestInquiryActivityOrder(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	base := time.Now().UTC().Add(-time.Hour)
	for i, ev := range []string{"note_added", "status_changed", "deleted"} {
		if err := repo.AddActivity(ctx, &store.InquiryActivity{
			InquiryID: in.ID, EventType: ev, OperatorID: 1,
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("AddActivity %d: %v", i, err)
		}
	}
	got, _ := repo.ListActivities(ctx, in.ID)
	if len(got) != 3 {
		t.Fatalf("期望 3 条，实际 %d", len(got))
	}
	want := []string{"note_added", "status_changed", "deleted"}
	for i := range want {
		if got[i].EventType != want[i] {
			t.Errorf("第 %d 条应为 %s，实际 %s", i+1, want[i], got[i].EventType)
		}
	}
}

// TestInquiryStatsWithWon 确认 won 状态被统计。
func TestInquiryStatsWithWon(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	in.Status = "won"
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	stt, err := repo.Stats(ctx, time.Now().UTC().AddDate(0, 0, -7))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stt.Won != 1 {
		t.Errorf("Won 期望 1，实际 %d", stt.Won)
	}
	if stt.Total != 1 {
		t.Errorf("Total 期望 1，实际 %d", stt.Total)
	}
}

// TestInquiryRateLimitIgnoresDeleted 软删除后频率限制不再被旧记录占用。
func TestInquiryRateLimitIgnoresDeleted(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := st.InquiryRepo()

	in := newInquiry(1)
	if err := repo.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	since := time.Now().UTC().Add(-10 * time.Minute)
	if n, _ := repo.CountRecentByIP(ctx, in.IP, since); n != 1 {
		t.Fatalf("删除前计数应为 1，实际 %d", n)
	}
	if err := repo.SoftDelete(ctx, in.ID, 1); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	if n, _ := repo.CountRecentByIP(ctx, in.IP, since); n != 0 {
		t.Errorf("删除后计数应为 0，实际 %d", n)
	}
}
