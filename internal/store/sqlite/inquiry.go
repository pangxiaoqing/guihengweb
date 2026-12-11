// internal/store/sqlite/inquiry.go
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"dulizhan/internal/errs"
	"dulizhan/internal/store"
)

// inquiryRepo 是询盘仓储实现（TASK-07）。
// 时间统一以 UTC RFC3339 落库（与项目其他表一致，见 tsLayout）。
type inquiryRepo struct {
	db db
}

const inquiryCols = `id, name, company, email, country, industry, product_type,
	capacity, pressure, fuel, application, timeline, message,
	source_page, source_url, status, note, ip, user_agent, lang,
	created_at, updated_at, deleted_at, deleted_by`

func (r *inquiryRepo) Create(ctx context.Context, in *store.Inquiry) error {
	now := time.Now().UTC()
	in.CreatedAt, in.UpdatedAt = now, now
	if in.Status == "" {
		in.Status = "new"
	}
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO inquiries (name, company, email, country, industry, product_type,
			capacity, pressure, fuel, application, timeline, message,
			source_page, source_url, status, note, ip, user_agent, lang,
			created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.Name, in.Company, in.Email, in.Country, in.Industry, in.ProductType,
		in.Capacity, in.Pressure, in.Fuel, in.Application, in.Timeline, in.Message,
		in.SourcePage, in.SourceURL, in.Status, in.Note, in.IP, in.UserAgent, in.Lang,
		in.CreatedAt.Format(tsLayout), in.UpdatedAt.Format(tsLayout))
	if err != nil {
		return err
	}
	in.ID, err = res.LastInsertId()
	return err
}

func (r *inquiryRepo) List(ctx context.Context, f store.InquiryFilter) ([]store.Inquiry, int, error) {
	page := f.Page
	if page < 1 {
		page = 1
	}
	perPage := f.PerPage
	if perPage < 1 || perPage > 100 {
		perPage = 20
	}

	// 条件构造：默认只看未删除 + 状态精确匹配 + 关键词模糊（company/name/email/country）。
	where := []string{"deleted_at = ''"}
	args := make([]any, 0, 8)
	if s := strings.TrimSpace(f.Status); s != "" {
		where = append(where, "status = ?")
		args = append(args, s)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + escapeLike(q) + "%"
		where = append(where, `(company LIKE ? ESCAPE '\' OR name LIKE ? ESCAPE '\' OR email LIKE ? ESCAPE '\' OR country LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM inquiries"+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	listArgs := append(append([]any{}, args...), perPage, (page-1)*perPage)
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+inquiryCols+" FROM inquiries"+cond+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?",
		listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]store.Inquiry, 0)
	for rows.Next() {
		in, err := scanInquiry(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, in)
	}
	return out, total, rows.Err()
}

// Get 取单条。已软删除的记录不返回：对调用方而言等同于不存在。
func (r *inquiryRepo) Get(ctx context.Context, id int64) (store.Inquiry, error) {
	in, err := scanInquiry(r.db.QueryRowContext(ctx,
		"SELECT "+inquiryCols+" FROM inquiries WHERE id = ? AND deleted_at = ''", id))
	if errors.Is(err, sql.ErrNoRows) {
		return store.Inquiry{}, errs.ErrNotFound
	}
	return in, err
}

// UpdateStatus 更新状态与备注。status 为空时只改备注，note 为空时只改状态。
func (r *inquiryRepo) UpdateStatus(ctx context.Context, id int64, status, note string) error {
	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if status != "" {
		sets = append(sets, "status = ?")
		args = append(args, status)
	}
	if note != "" {
		sets = append(sets, "note = ?")
		args = append(args, note)
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, time.Now().UTC().Format(tsLayout), id)

	res, err := r.db.ExecContext(ctx, "UPDATE inquiries SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errs.ErrNotFound
	}
	return nil
}

// Delete 软删除一条（TASK-08）。
//
// 旧实现是物理 DELETE，会连带丢失「客户来过」这件事的证据。改为打标记：
// 数据留在库里，列表与详情都不再返回，操作记录（inquiry_activity_logs）也不动。
// 已删除的记录再次删除返回 ErrNotFound，避免前端重复点击产生误导性成功。
func (r *inquiryRepo) Delete(ctx context.Context, id int64) error {
	return r.SoftDelete(ctx, id, 0)
}

// SoftDelete 标记删除并记录操作人。
func (r *inquiryRepo) SoftDelete(ctx context.Context, id, operatorID int64) error {
	now := time.Now().UTC().Format(tsLayout)
	res, err := r.db.ExecContext(ctx,
		"UPDATE inquiries SET deleted_at = ?, deleted_by = ?, updated_at = ? WHERE id = ? AND deleted_at = ''",
		now, operatorID, now, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errs.ErrNotFound
	}
	return nil
}

const activityCols = `id, inquiry_id, event_type, from_status, to_status, operator_id, operator, note, created_at`

// AddActivity 追加一条操作记录，并回填 ID 与 CreatedAt。
func (r *inquiryRepo) AddActivity(ctx context.Context, a *store.InquiryActivity) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO inquiry_activity_logs
			(inquiry_id, event_type, from_status, to_status, operator_id, operator, note, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		a.InquiryID, a.EventType, a.FromStatus, a.ToStatus,
		a.OperatorID, a.Operator, a.Note, a.CreatedAt.UTC().Format(tsLayout))
	if err != nil {
		return err
	}
	a.ID, err = res.LastInsertId()
	return err
}

// ListActivities 按时间正序返回某询盘的全部操作记录（最早的在前，便于阅读跟进过程）。
func (r *inquiryRepo) ListActivities(ctx context.Context, inquiryID int64) ([]store.InquiryActivity, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+activityCols+" FROM inquiry_activity_logs WHERE inquiry_id = ? ORDER BY created_at ASC, id ASC",
		inquiryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]store.InquiryActivity, 0)
	for rows.Next() {
		var a store.InquiryActivity
		var created string
		if err := rows.Scan(&a.ID, &a.InquiryID, &a.EventType, &a.FromStatus, &a.ToStatus,
			&a.OperatorID, &a.Operator, &a.Note, &created); err != nil {
			return nil, err
		}
		if a.CreatedAt, err = time.Parse(tsLayout, created); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CountRecentByIP 统计同一 IP 在 since 之后的提交次数（防滥用频率限制）。
// 只算未删除记录：把垃圾询盘删掉后，同一 IP 不该继续被旧记录卡住。
func (r *inquiryRepo) CountRecentByIP(ctx context.Context, ip string, since time.Time) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM inquiries WHERE ip = ? AND created_at >= ? AND deleted_at = ''",
		ip, since.UTC().Format(tsLayout)).Scan(&n)
	return n, err
}

// CountRecentByEmail 统计同一邮箱在 since 之后的提交次数。
// 邮箱按小写比较，避免 Foo@x.com 与 foo@x.com 绕过限制。
func (r *inquiryRepo) CountRecentByEmail(ctx context.Context, email string, since time.Time) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM inquiries WHERE LOWER(email) = ? AND created_at >= ? AND deleted_at = ''",
		strings.ToLower(email), since.UTC().Format(tsLayout)).Scan(&n)
	return n, err
}

// Stats 返回状态计数与本周新增数（weekSince 由调用方给出，通常为 7 天前）。
// 统计只看未删除记录，否则「删掉垃圾询盘」会让总数对不上列表。
func (r *inquiryRepo) Stats(ctx context.Context, weekSince time.Time) (store.InquiryStats, error) {
	var st store.InquiryStats
	rows, err := r.db.QueryContext(ctx,
		"SELECT status, COUNT(*) FROM inquiries WHERE deleted_at = '' GROUP BY status")
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return st, err
		}
		st.Total += n
		switch status {
		case "new":
			st.New = n
		case "contacted":
			st.Contact = n
		case "quoted":
			st.Quoted = n
		case "won":
			st.Won = n
		case "closed":
			st.Closed = n
		case "spam":
			st.Spam = n
		}
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := r.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM inquiries WHERE created_at >= ? AND status <> 'spam' AND deleted_at = ''",
		weekSince.UTC().Format(tsLayout)).Scan(&st.Week); err != nil {
		return st, err
	}
	return st, nil
}

// scanInquiry 把一行结果映射为 store.Inquiry。
func scanInquiry(row interface{ Scan(...any) error }) (store.Inquiry, error) {
	var in store.Inquiry
	var created, updated, deleted string
	if err := row.Scan(&in.ID, &in.Name, &in.Company, &in.Email, &in.Country,
		&in.Industry, &in.ProductType, &in.Capacity, &in.Pressure, &in.Fuel,
		&in.Application, &in.Timeline, &in.Message, &in.SourcePage, &in.SourceURL,
		&in.Status, &in.Note, &in.IP, &in.UserAgent, &in.Lang, &created, &updated,
		&deleted, &in.DeletedBy); err != nil {
		return store.Inquiry{}, err
	}
	var err error
	if in.CreatedAt, err = time.Parse(tsLayout, created); err != nil {
		return store.Inquiry{}, err
	}
	if in.UpdatedAt, err = time.Parse(tsLayout, updated); err != nil {
		return store.Inquiry{}, err
	}
	// 软删除时间用空串表示「未删除」，避免零值时间被 JSON 序列化成 0001-01-01。
	if deleted != "" {
		if in.DeletedAt, err = time.Parse(tsLayout, deleted); err != nil {
			return store.Inquiry{}, err
		}
	}
	return in, nil
}

// escapeLike 转义 LIKE 通配符，避免用户输入 % _ 造成全表匹配。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	s = strings.ReplaceAll(s, "_", `\_`)
	return s
}
