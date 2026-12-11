// internal/adminapi/inquiry.go
//
// 后台询盘管理 API（TASK-07）：
//
//	GET    /api/inquiries            列表（状态筛选 + 关键词搜索 + 分页）
//	GET    /api/inquiries/stats      统计卡
//	GET    /api/inquiries/export     导出 CSV
//	GET    /api/inquiries/:id        详情
//	PATCH  /api/inquiries/:id        改状态 / 备注
//	DELETE /api/inquiries/:id        删除
package adminapi

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"dulizhan/internal/auth"
	"dulizhan/internal/inquiry"
	"dulizhan/internal/store"
)

// requireInquiry 统一处理 Inquiry 服务缺失（理论上不会发生，防御性判断）。
func (d Deps) requireInquiry(c *gin.Context) bool {
	if d.Inquiry == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": http.StatusServiceUnavailable, "message": "询盘服务未启用"})
		return false
	}
	return true
}

// currentOperator 从鉴权上下文取出真实登录用户作为操作人（TASK-08）。
//
// 关键：绝不接受请求体里传来的 operator_id / operator_name。
// 若拿不到登录用户，说明路由没挂 RequireAuth（配置错误），此时返回 nil，
// 操作记录里的操作人留空，而不是随便填一个——宁可不记，也不记错的。
func currentOperator(c *gin.Context) *inquiry.Operator {
	us, ok := auth.UserFromContext(c)
	if !ok || us == nil {
		return nil
	}
	return &inquiry.Operator{ID: us.User.ID, Name: us.User.Username}
}

// HandleInquiryList 返回分页列表。
func (d Deps) HandleInquiryList(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	perPage, _ := strconv.Atoi(c.DefaultQuery("per_page", "20"))
	items, total, err := d.Inquiry.List(c.Request.Context(), store.InquiryFilter{
		Status:  strings.TrimSpace(c.Query("status")),
		Search:  strings.TrimSpace(c.Query("search")),
		Page:    page,
		PerPage: perPage,
	})
	if err != nil {
		fail(c, err)
		return
	}
	if items == nil {
		items = []store.Inquiry{}
	}
	respondOK(c, gin.H{"items": items, "total": total, "page": page, "per_page": perPage})
}

// HandleInquiryStats 返回统计卡数据。
func (d Deps) HandleInquiryStats(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	st, err := d.Inquiry.Stats(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	respondOK(c, st)
}

// HandleInquiryGet 返回单条详情。
func (d Deps) HandleInquiryGet(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	id, ok := mustID(c)
	if !ok {
		return
	}
	in, err := d.Inquiry.Get(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	respondOK(c, in)
}

// inquiryPatchBody 是 PATCH 请求体。两个字段都可选，至少给一个才有意义。
type inquiryPatchBody struct {
	Status *string `json:"status"`
	Note   *string `json:"note"`
}

// HandleInquiryUpdate 改状态 / 备注。
func (d Deps) HandleInquiryUpdate(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	id, ok := mustID(c)
	if !ok {
		return
	}
	var body inquiryPatchBody
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "请求格式不正确")
		return
	}
	if body.Status == nil && body.Note == nil {
		badRequest(c, "至少需要提供 status 或 note")
		return
	}
	status, note := "", ""
	if body.Status != nil {
		status = strings.TrimSpace(*body.Status)
	}
	if body.Note != nil {
		note = *body.Note
	}
	if err := d.Inquiry.UpdateStatus(c.Request.Context(), id, status, note, currentOperator(c)); err != nil {
		fail(c, err)
		return
	}
	in, err := d.Inquiry.Get(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	respondOK(c, in)
}

// inquiryNoteBody 是追加备注的请求体。
type inquiryNoteBody struct {
	Note string `json:"note"`
}

// HandleInquiryAddNote 追加一条跟进备注（TASK-08）。
//
// 与 PATCH /:id 的 note 区别：这里只写备注、不动状态，语义更清晰，
// 前端「添加跟进记录」按钮走这个接口。
func (d Deps) HandleInquiryAddNote(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	id, ok := mustID(c)
	if !ok {
		return
	}
	var body inquiryNoteBody
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "请求格式不正确")
		return
	}
	if err := d.Inquiry.AddNote(c.Request.Context(), id, body.Note, currentOperator(c)); err != nil {
		fail(c, err)
		return
	}
	in, err := d.Inquiry.Get(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	respondOK(c, in)
}

// HandleInquiryActivities 返回某询盘的操作记录（时间正序）。
func (d Deps) HandleInquiryActivities(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	id, ok := mustID(c)
	if !ok {
		return
	}
	items, err := d.Inquiry.Activities(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	if items == nil {
		items = []store.InquiryActivity{}
	}
	respondOK(c, gin.H{"items": items})
}

// HandleInquiryDelete 删除一条（软删除，TASK-08）。
func (d Deps) HandleInquiryDelete(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	id, ok := mustID(c)
	if !ok {
		return
	}
	if err := d.Inquiry.Delete(c.Request.Context(), id, currentOperator(c)); err != nil {
		fail(c, err)
		return
	}
	respondOK(c, gin.H{"id": id})
}

// inquiryExportMax 是单次导出上限，防止误点导出拖垮服务。
const inquiryExportMax = 5000

// HandleInquiryExport 导出 CSV（按当前筛选条件，最多 5000 条）。
func (d Deps) HandleInquiryExport(c *gin.Context) {
	if !d.requireInquiry(c) {
		return
	}
	items, _, err := d.Inquiry.List(c.Request.Context(), store.InquiryFilter{
		Status:  strings.TrimSpace(c.Query("status")),
		Search:  strings.TrimSpace(c.Query("search")),
		Page:    1,
		PerPage: inquiryExportMax,
	})
	if err != nil {
		fail(c, err)
		return
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="inquiries.csv"`)
	// BOM 让 Excel 正确识别 UTF-8，否则中文乱码。
	if _, err := c.Writer.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return
	}
	w := csv.NewWriter(c.Writer)
	_ = w.Write(inquiry.CSVHeader)
	for _, it := range items {
		_ = w.Write(inquiry.CSVRow(it))
	}
	w.Flush()
}
