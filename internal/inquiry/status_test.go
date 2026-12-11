package inquiry

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dulizhan/internal/errs"
)

// TestStatusTransitions 覆盖状态机白名单的全部关键路径。
func TestStatusTransitions(t *testing.T) {
	cases := []struct {
		from, to string
		want     bool
		desc     string
	}{
		// 正常销售路径
		{StatusNew, StatusContacted, true, "新建→已联系"},
		{StatusContacted, StatusQuoted, true, "已联系→已报价"},
		{StatusQuoted, StatusWon, true, "已报价→已成交"},
		// 允许的回退与关闭
		{StatusQuoted, StatusContacted, true, "报价后退回沟通"},
		{StatusNew, StatusClosed, true, "新建直接关闭"},
		{StatusContacted, StatusClosed, true, "已联系关闭"},
		{StatusQuoted, StatusClosed, true, "已报价关闭"},
		{StatusWon, StatusClosed, true, "成交后取消"},
		{StatusClosed, StatusNew, true, "关闭后重开为新建"},
		{StatusClosed, StatusContacted, true, "关闭后重开为已联系"},
		// 明确禁止
		{StatusNew, StatusWon, false, "禁止跳过联系与报价直接成交"},
		{StatusNew, StatusQuoted, false, "禁止跳过联系直接报价"},
		{StatusContacted, StatusWon, false, "禁止跳过报价直接成交"},
		{StatusWon, StatusNew, false, "成交不能回到新建"},
		{StatusWon, StatusContacted, false, "成交不能回到已联系"},
		// 幂等
		{StatusNew, StatusNew, true, "相同状态视为无变更"},
		{StatusWon, StatusWon, true, "相同状态幂等"},
		// spam 特判
		{StatusNew, StatusSpam, true, "任意状态可标记垃圾"},
		{StatusWon, StatusSpam, true, "成交也可标记垃圾"},
		{StatusSpam, StatusNew, true, "垃圾可纠正回新建"},
		{StatusSpam, StatusContacted, true, "垃圾可纠正为已联系"},
		{StatusSpam, StatusWon, false, "垃圾不能直接转成交"},
	}
	for _, c := range cases {
		if got := CanTransit(c.from, c.to); got != c.want {
			t.Errorf("%s: CanTransit(%s,%s)=%v, want %v", c.desc, c.from, c.to, got, c.want)
		}
	}
}

// TestIsValidStatus 校验全量状态集合。
func TestIsValidStatus(t *testing.T) {
	valid := []string{StatusNew, StatusContacted, StatusQuoted, StatusWon, StatusClosed, StatusSpam}
	for _, s := range valid {
		if !IsValidStatus(s) {
			t.Errorf("%s 应为合法状态", s)
		}
	}
	for _, s := range []string{"", "bogus", "NEW", "Contacted", "done"} {
		if IsValidStatus(s) {
			t.Errorf("%q 不应是合法状态", s)
		}
	}
}

// TestNextStatuses 确认前端拿到的可选项与流转规则一致。
func TestNextStatuses(t *testing.T) {
	got := NextStatuses(StatusNew)
	// new 只能转 contacted / closed，外加 spam
	wantSet := map[string]bool{StatusContacted: true, StatusClosed: true, StatusSpam: true}
	if len(got) != len(wantSet) {
		t.Errorf("new 的下一状态数量=%d，期望 %d：%v", len(got), len(wantSet), got)
	}
	for _, s := range got {
		if !wantSet[s] {
			t.Errorf("new 不应能转到 %s", s)
		}
	}
	// 每个给出的下一状态都必须真的能转
	for _, s := range got {
		if !CanTransit(StatusNew, s) {
			t.Errorf("NextStatuses 给出的 %s 与 CanTransit 不一致", s)
		}
	}
	// spam 的下一状态里不能再有 spam
	for _, s := range NextStatuses(StatusSpam) {
		if s == StatusSpam {
			t.Error("spam 的下一状态不应包含 spam")
		}
	}
}

// TestUpdateStatusRecordsActivity 验证状态变更会写操作记录，且记录真实操作人。
func TestUpdateStatusRecordsActivity(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")

	op := &Operator{ID: 42, Name: "alice"}
	if err := svc.UpdateStatus(context.Background(), id, StatusContacted, "电话联系过", op); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}

	logs, err := svc.Activities(context.Background(), id)
	if err != nil {
		t.Fatalf("Activities: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("期望 1 条操作记录，实际 %d", len(logs))
	}
	l := logs[0]
	if l.EventType != "status_changed" {
		t.Errorf("event_type=%q，期望 status_changed", l.EventType)
	}
	if l.FromStatus != StatusNew || l.ToStatus != StatusContacted {
		t.Errorf("状态流转记录错误：%s → %s", l.FromStatus, l.ToStatus)
	}
	// 操作人必须是传进来的真实用户，不能是空或硬编码
	if l.OperatorID != 42 || l.Operator != "alice" {
		t.Errorf("操作人记录错误：id=%d name=%q", l.OperatorID, l.Operator)
	}
	if l.Note != "电话联系过" {
		t.Errorf("备注未记录：%q", l.Note)
	}
}

// TestUpdateStatusRejectsIllegalTransition 非法流转必须被拒绝，且不留下记录。
func TestUpdateStatusRejectsIllegalTransition(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")

	// new 直接跳 won
	err := svc.UpdateStatus(context.Background(), id, StatusWon, "直接成交", nil)
	if !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("非法流转应 ErrValidation，实际 %v", err)
	}
	got, _ := repo.Get(context.Background(), id)
	if got.Status != StatusNew {
		t.Errorf("非法流转后状态被改了：%s", got.Status)
	}
	logs, _ := svc.Activities(context.Background(), id)
	if len(logs) != 0 {
		t.Errorf("非法流转不应留下操作记录，实际 %d 条", len(logs))
	}
}

// TestCloseRequiresReason 关闭询盘必须填原因。
func TestCloseRequiresReason(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")

	if err := svc.UpdateStatus(context.Background(), id, StatusClosed, "", nil); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("关闭不填原因应 ErrValidation，实际 %v", err)
	}
	if err := svc.UpdateStatus(context.Background(), id, StatusClosed, "客户预算不足", nil); err != nil {
		t.Fatalf("填了原因应成功：%v", err)
	}
	got, _ := repo.Get(context.Background(), id)
	if got.Status != StatusClosed {
		t.Errorf("状态未更新为 closed：%s", got.Status)
	}
}

// TestAddNote 验证备注写入与记录。
func TestAddNote(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")

	op := &Operator{ID: 7, Name: "bob"}
	if err := svc.AddNote(context.Background(), id, "客户要求补充参数表", op); err != nil {
		t.Fatalf("AddNote: %v", err)
	}
	got, _ := repo.Get(context.Background(), id)
	if got.Note != "客户要求补充参数表" {
		t.Errorf("最新备注未落到 note 字段：%q", got.Note)
	}
	if got.Status != StatusNew {
		t.Errorf("AddNote 不应改变状态，实际 %s", got.Status)
	}

	logs, _ := svc.Activities(context.Background(), id)
	if len(logs) != 1 || logs[0].EventType != "note_added" {
		t.Fatalf("应有一条 note_added 记录，实际 %+v", logs)
	}
	if logs[0].OperatorID != 7 || logs[0].Operator != "bob" {
		t.Errorf("备注操作人错误：%+v", logs[0])
	}

	// 空备注应被拒绝
	if err := svc.AddNote(context.Background(), id, "   ", op); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("空备注应 ErrValidation，实际 %v", err)
	}
	// 超长备注应被拒绝
	if err := svc.AddNote(context.Background(), id, strings.Repeat("x", 2001), op); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("超长备注应 ErrValidation，实际 %v", err)
	}
}

// TestDeleteIsSoft 验证删除是软删除：数据还在，但列表与详情看不到。
func TestDeleteIsSoft(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")

	op := &Operator{ID: 9, Name: "carol"}
	if err := svc.Delete(context.Background(), id, op); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	// 详情查不到
	if _, err := svc.Get(context.Background(), id); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("删除后 Get 应 ErrNotFound，实际 %v", err)
	}
	// 但底层记录仍在（软删除）
	repo.mu.Lock()
	found := false
	for _, it := range repo.items {
		if it.ID == id {
			found = true
			if it.DeletedAt.IsZero() {
				t.Error("软删除未写入 DeletedAt")
			}
			if it.DeletedBy != 9 {
				t.Errorf("删除人记录错误：%d", it.DeletedBy)
			}
		}
	}
	repo.mu.Unlock()
	if !found {
		t.Fatal("软删除后记录不应从底层消失")
	}

	// 重复删除应报 NotFound，而不是「成功」
	if err := svc.Delete(context.Background(), id, op); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("重复删除应 ErrNotFound，实际 %v", err)
	}

	// 删除留痕
	logs, _ := svc.Activities(context.Background(), id)
	if len(logs) != 1 || logs[0].EventType != "deleted" {
		t.Errorf("删除应留下 deleted 记录，实际 %+v", logs)
	}
}

// TestActivityOrderIsChronological 操作记录按时间正序，便于阅读跟进过程。
func TestActivityOrderIsChronological(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")
	op := &Operator{ID: 1, Name: "ops"}

	steps := []struct{ status, note string }{
		{StatusContacted, "已发邮件"},
		{StatusQuoted, "已发报价单"},
		{StatusWon, "客户确认"},
	}
	for _, s := range steps {
		if err := svc.UpdateStatus(context.Background(), id, s.status, s.note, op); err != nil {
			t.Fatalf("流转到 %s 失败：%v", s.status, err)
		}
	}

	logs, _ := svc.Activities(context.Background(), id)
	if len(logs) != 3 {
		t.Fatalf("期望 3 条记录，实际 %d", len(logs))
	}
	for i, s := range steps {
		if logs[i].ToStatus != s.status {
			t.Errorf("第 %d 条应为 %s，实际 %s", i+1, s.status, logs[i].ToStatus)
		}
	}
}

// TestNilOperatorDoesNotFabricateUser 没有登录用户时，操作人留空而不是编造。
func TestNilOperatorDoesNotFabricateUser(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil)
	id, _ := svc.Submit(context.Background(), validInput(), "1.1.1.1", "ua")

	if err := svc.UpdateStatus(context.Background(), id, StatusContacted, "系统自动", nil); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	logs, _ := svc.Activities(context.Background(), id)
	if len(logs) != 1 {
		t.Fatalf("期望 1 条记录，实际 %d", len(logs))
	}
	if logs[0].OperatorID != 0 || logs[0].Operator != "" {
		t.Errorf("无操作人时应留空，实际 id=%d name=%q", logs[0].OperatorID, logs[0].Operator)
	}
}
