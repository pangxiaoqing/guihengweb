// Package inquiry 实现官网询盘的业务逻辑：输入校验、防滥用频率限制、
// 落库与异步邮件通知（TASK-07）。
//
// 设计要点：
//   - 校验只信任后端，前端校验仅为体验；
//   - 线索先落库再发邮件，邮件失败绝不影响提交成功；
//   - 蜜罐命中返回「假成功」，不向机器人暴露识别结果。
package inquiry

import (
	"context"
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"dulizhan/internal/errs"
	"dulizhan/internal/store"
)

// 频率限制窗口与阈值（可按运营反馈调整）。
const (
	ipWindow       = 10 * time.Minute
	ipMax          = 3
	emailWindow    = time.Hour
	emailMax       = 5
	maxTextField   = 2000
	maxNameLen     = 100
	maxCompanyLen  = 200
	maxEmailLen    = 254
	maxCountryLen  = 100
	maxSourceURL   = 500
	maxUserAgent   = 500
	defaultPerPage = 20
)

// 状态枚举与流转规则见 status.go（TASK-08 抽出独立文件，避免与校验逻辑混杂）。

// 数值类字段允许数字、字母单位与少量分隔符，如 "100 kg/h"、"0.7 MPa"、"72kW"。
// 目的只是拦掉明显的注入/脏数据（引号、尖括号、分号、控制字符），
// 不做单位白名单——客户可能写 t/h、BHP、psig 等任意写法，过严会误杀真实询盘。
var numericLike = regexp.MustCompile(`^[0-9A-Za-z.\-/°℃% ]*$`)

// Notifier 抽象邮件通知，便于测试替换。
type Notifier interface {
	Notify(ctx context.Context, in store.Inquiry) error
}

// Operator 是执行后台操作的登录用户（TASK-08）。
//
// 必须由 HTTP 层从鉴权上下文取出真实用户后传入，业务层不接受前端传来的操作人，
// 否则「谁改的状态」可以被伪造，操作记录就失去意义。
type Operator struct {
	ID   int64
	Name string
}

// Service 是询盘业务入口。
type Service struct {
	repo     store.InquiryRepo
	notifier Notifier
	now      func() time.Time
}

// New 构造询盘服务。notifier 可为 nil（未配置 SMTP 时不发通知）。
func New(repo store.InquiryRepo, notifier Notifier) *Service {
	return &Service{repo: repo, notifier: notifier, now: func() time.Time { return time.Now().UTC() }}
}

// Input 是公开接口的原始输入。
type Input struct {
	Name        string `json:"name"`
	Company     string `json:"company"`
	Email       string `json:"email"`
	Country     string `json:"country"`
	Industry    string `json:"industry"`
	ProductType string `json:"product_type"`
	Capacity    string `json:"capacity"`
	Pressure    string `json:"pressure"`
	Fuel        string `json:"fuel"`
	Application string `json:"application"`
	Timeline    string `json:"timeline"`
	Message     string `json:"message"`
	SourcePage  string `json:"source_page"`
	SourceURL   string `json:"source_url"`
	Lang        string `json:"lang"`
	// Website 是蜜罐字段：正常用户不可见，有值即判定为机器人。
	Website string `json:"website"`
}

// Submit 处理一次公开提交。返回落库后的记录 ID。
// 蜜罐命中时返回 (0, nil)：调用方应回以「成功」，但实际不落库。
func (s *Service) Submit(ctx context.Context, in Input, ip, ua string) (int64, error) {
	// 1) 蜜罐：静默丢弃，返回假成功。
	if strings.TrimSpace(in.Website) != "" {
		slog.Info("询盘蜜罐命中，已丢弃", "ip", ip)
		return 0, nil
	}

	// 2) 规范化与校验。
	rec, err := normalize(in, ip, ua)
	if err != nil {
		return 0, err
	}

	// 3) 频率限制。
	now := s.now()
	if n, err := s.repo.CountRecentByIP(ctx, ip, now.Add(-ipWindow)); err != nil {
		return 0, err
	} else if n >= ipMax {
		return 0, errs.ErrRateLimited
	}
	if n, err := s.repo.CountRecentByEmail(ctx, rec.Email, now.Add(-emailWindow)); err != nil {
		return 0, err
	} else if n >= emailMax {
		return 0, errs.ErrRateLimited
	}

	// 4) 落库（先落库，后通知）。
	if err := s.repo.Create(ctx, &rec); err != nil {
		return 0, err
	}

	// 5) 异步通知，失败只记日志。
	if s.notifier != nil {
		go func(r store.Inquiry) {
			// 用独立 context，避免请求结束后被取消。
			nctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := s.notifier.Notify(nctx, r); err != nil {
				slog.Warn("询盘通知发送失败", "id", r.ID, "error", err)
			}
		}(rec)
	}

	return rec.ID, nil
}

// List 供后台列表使用。
func (s *Service) List(ctx context.Context, f store.InquiryFilter) ([]store.Inquiry, int, error) {
	if f.PerPage < 1 || f.PerPage > 100 {
		f.PerPage = defaultPerPage
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Status != "" && !IsValidStatus(f.Status) {
		return nil, 0, fmt.Errorf("%w: 未知状态 %q", errs.ErrValidation, f.Status)
	}
	return s.repo.List(ctx, f)
}

// Get 取单条。
func (s *Service) Get(ctx context.Context, id int64) (store.Inquiry, error) {
	return s.repo.Get(ctx, id)
}

// UpdateStatus 改状态/备注（TASK-08 起带操作人并写入操作记录）。
//
// 语义：
//   - status 为空：只改备注（等同于追加一条跟进备注，但保留在 note 字段上）；
//   - status 非空：校验流转合法性，写状态并追加 status_changed 记录；
//   - 若同时给了 note，则 note 作为本次变更的说明写进记录。
//
// 注意：op 为 nil 时（例如内部调用）仍允许执行，但操作记录里的操作人记为空，
// 便于事后区分「系统做的」与「某人做的」，绝不伪造一个不存在的用户。
func (s *Service) UpdateStatus(ctx context.Context, id int64, status, note string, op *Operator) error {
	status = strings.TrimSpace(status)
	note = strings.TrimSpace(note)
	if len(note) > maxTextField {
		return fmt.Errorf("%w: 备注过长", errs.ErrValidation)
	}
	if status != "" && !IsValidStatus(status) {
		return fmt.Errorf("%w: 未知状态 %q", errs.ErrValidation, status)
	}

	cur, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}

	// 只改备注：不涉及状态流转，直接写。
	if status == "" {
		if note == "" {
			return fmt.Errorf("%w: 至少需要提供 status 或 note", errs.ErrValidation)
		}
		if err := s.repo.UpdateStatus(ctx, id, "", note); err != nil {
			return err
		}
		return s.addActivity(ctx, id, "note_added", "", "", note, op)
	}

	// 改状态：先校验流转合法性。
	if !CanTransit(cur.Status, status) {
		return TransitError(cur.Status, status)
	}
	// 关闭必须说明原因——「为什么关掉这条线索」是后续复盘的关键信息。
	if status == StatusClosed && note == "" && cur.Status != StatusClosed {
		return fmt.Errorf("%w: 关闭询盘必须填写原因", errs.ErrValidation)
	}

	if err := s.repo.UpdateStatus(ctx, id, status, note); err != nil {
		return err
	}
	// 状态未变（重复提交同一状态）不产生噪音记录。
	if cur.Status == status {
		return nil
	}
	return s.addActivity(ctx, id, "status_changed", cur.Status, status, note, op)
}

// AddNote 追加一条跟进备注（不改变状态）。
//
// 与 UpdateStatus 的 note 参数不同：这里同时写 inquiries.note（最新备注，列表可见）
// 和操作记录（完整历史，详情可见）。运营看到的是「最新一条」，翻历史看全部。
func (s *Service) AddNote(ctx context.Context, id int64, note string, op *Operator) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return fmt.Errorf("%w: 备注内容不能为空", errs.ErrValidation)
	}
	if len(note) > maxTextField {
		return fmt.Errorf("%w: 备注过长", errs.ErrValidation)
	}
	if _, err := s.repo.Get(ctx, id); err != nil {
		return err
	}
	if err := s.repo.UpdateStatus(ctx, id, "", note); err != nil {
		return err
	}
	return s.addActivity(ctx, id, "note_added", "", "", note, op)
}

// Activities 返回某询盘的操作记录（时间正序）。
//
// 这里刻意不做 Get 存在性检查：软删除的询盘仍应能查到「谁在什么时候删了它」。
// 审计痕迹不该因为记录被删除就一起消失。
func (s *Service) Activities(ctx context.Context, id int64) ([]store.InquiryActivity, error) {
	return s.repo.ListActivities(ctx, id)
}

// Delete 软删除一条，并留下删除痕迹。
func (s *Service) Delete(ctx context.Context, id int64, op *Operator) error {
	if _, err := s.repo.Get(ctx, id); err != nil {
		return err
	}
	var uid int64
	if op != nil {
		uid = op.ID
	}
	if err := s.repo.SoftDelete(ctx, id, uid); err != nil {
		return err
	}
	return s.addActivity(ctx, id, "deleted", "", "", "", op)
}

// addActivity 是写操作记录的统一入口，操作人信息在这里落地。
func (s *Service) addActivity(ctx context.Context, inquiryID int64, eventType, from, to, note string, op *Operator) error {
	a := store.InquiryActivity{
		InquiryID:  inquiryID,
		EventType:  eventType,
		FromStatus: from,
		ToStatus:   to,
		Note:       note,
	}
	if op != nil {
		a.OperatorID = op.ID
		a.Operator = op.Name
	}
	return s.repo.AddActivity(ctx, &a)
}

// Stats 返回统计卡数据。
func (s *Service) Stats(ctx context.Context) (store.InquiryStats, error) {
	return s.repo.Stats(ctx, s.now().AddDate(0, 0, -7))
}

// normalize 清洗输入并校验，返回待落库记录。
func normalize(in Input, ip, ua string) (store.Inquiry, error) {
	name := strings.TrimSpace(in.Name)
	company := strings.TrimSpace(in.Company)
	email := strings.TrimSpace(in.Email)
	country := strings.TrimSpace(in.Country)

	if name == "" || len(name) > maxNameLen {
		return store.Inquiry{}, fmt.Errorf("%w: name 必填且不超过 %d 字符", errs.ErrValidation, maxNameLen)
	}
	if company == "" || len(company) > maxCompanyLen {
		return store.Inquiry{}, fmt.Errorf("%w: company 必填且不超过 %d 字符", errs.ErrValidation, maxCompanyLen)
	}
	if country == "" || len(country) > maxCountryLen {
		return store.Inquiry{}, fmt.Errorf("%w: country 必填且不超过 %d 字符", errs.ErrValidation, maxCountryLen)
	}
	if err := validateEmail(email); err != nil {
		return store.Inquiry{}, err
	}

	capacity := strings.TrimSpace(in.Capacity)
	if !numericLike.MatchString(capacity) {
		return store.Inquiry{}, fmt.Errorf("%w: capacity 含有非法字符", errs.ErrValidation)
	}
	pressure := strings.TrimSpace(in.Pressure)
	if !numericLike.MatchString(pressure) {
		return store.Inquiry{}, fmt.Errorf("%w: pressure 含有非法字符", errs.ErrValidation)
	}

	fields := map[string]string{
		"industry": in.Industry, "product_type": in.ProductType, "fuel": in.Fuel,
		"application": in.Application, "timeline": in.Timeline, "message": in.Message,
	}
	for k, v := range fields {
		if len(v) > maxTextField {
			return store.Inquiry{}, fmt.Errorf("%w: 字段 %s 超过 %d 字符", errs.ErrValidation, k, maxTextField)
		}
	}

	if len(ua) > maxUserAgent {
		ua = ua[:maxUserAgent]
	}
	srcURL := strings.TrimSpace(in.SourceURL)
	if len(srcURL) > maxSourceURL {
		srcURL = srcURL[:maxSourceURL]
	}
	lang := strings.TrimSpace(in.Lang)
	if lang != "en" && lang != "zh" {
		lang = "en"
	}

	return store.Inquiry{
		Name: name, Company: company, Email: email, Country: country,
		Industry:    strings.TrimSpace(in.Industry),
		ProductType: strings.TrimSpace(in.ProductType),
		Capacity:    capacity, Pressure: pressure,
		Fuel:        strings.TrimSpace(in.Fuel),
		Application: strings.TrimSpace(in.Application),
		Timeline:    strings.TrimSpace(in.Timeline),
		Message:     strings.TrimSpace(in.Message),
		SourcePage:  strings.TrimSpace(in.SourcePage),
		SourceURL:   srcURL,
		Status:      "new",
		IP:          ip, UserAgent: ua, Lang: lang,
	}, nil
}

// validateEmail 严格校验邮箱，兼顾 RFC 合法性与 mailto/header 注入防护。
//
// 与 TASK-05 配置校验同一套规则：先拒绝危险字符（? # & , ; < > " ' \ 及空白），
// 再走 mail.ParseAddress 且要求解析结果与输入完全一致。
// 这样 a@b.com?subject=x 这类能通过 ParseAddress 但会污染 mailto/邮件头的输入会被拒绝。
func validateEmail(v string) error {
	if v == "" || len(v) > maxEmailLen {
		return fmt.Errorf("%w: email 必填且不超过 %d 字符", errs.ErrValidation, maxEmailLen)
	}
	if strings.ContainsAny(v, "?#&,;<>\"'\\ \t\r\n") {
		return fmt.Errorf("%w: email 格式不正确", errs.ErrValidation)
	}
	a, err := mail.ParseAddress(v)
	if err != nil || a.Address != v {
		return fmt.Errorf("%w: email 格式不正确", errs.ErrValidation)
	}
	// 必须有域名点，排除 a@localhost 这类内部地址。
	at := strings.LastIndex(v, "@")
	if at < 1 || !strings.Contains(v[at+1:], ".") {
		return fmt.Errorf("%w: email 格式不正确", errs.ErrValidation)
	}
	return nil
}

// CSVRow 把询盘转换为 CSV 一行（字段顺序固定），供后台导出。
// 不含 IP 与 User-Agent：涉及隐私，导出文件会外发。
func CSVRow(in store.Inquiry) []string {
	return []string{
		fmt.Sprint(in.ID),
		in.CreatedAt.Format(time.RFC3339),
		in.Status,
		in.Company,
		in.Name,
		in.Email,
		in.Country,
		in.Industry,
		in.ProductType,
		in.Capacity,
		in.Pressure,
		in.Fuel,
		in.Application,
		in.Timeline,
		in.Message,
		in.SourcePage,
		in.Note,
	}
}

// CSVHeader 是导出文件的表头，与 CSVRow 一一对应。
var CSVHeader = []string{
	"ID", "Created At", "Status", "Company", "Name", "Email", "Country",
	"Industry", "Product Type", "Capacity", "Pressure", "Fuel",
	"Application", "Timeline", "Message", "Source Page", "Note",
}
