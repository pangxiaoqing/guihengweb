package adminapi

import (
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"

	"dulizhan/internal/errs"
)

// HandleSettings 读取全部设置（走 RuntimeConfig 视图，含来源；敏感值只给来源）。
func (d *Deps) HandleSettings(c *gin.Context) {
	if d.RC != nil {
		respondOK(c, gin.H{"settings": d.RC.View().Fields, "sources": d.RC.View().Sources})
		return
	}
	// 兼容：无 RC 时退回直接读 store（旧行为）。
	all, err := d.Store.SettingRepo().All(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	respondOK(c, gin.H{"settings": all})
}

// HandleSettingsPatch 字段级更新（TASK-05-C）。
// 请求体 map[string]json.RawMessage：
//   - 字段缺失：不修改
//   - 字符串（含 ""）：设置/清空
//   - JSON null：422 拒绝
//   - 非字符串：422 拒绝
//   - 未知字段：422 拒绝
func (d *Deps) HandleSettingsPatch(c *gin.Context) {
	if d.RC == nil {
		fail(c, errs.ErrValidation)
		return
	}
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		badRequest(c, "请求体格式错误")
		return
	}
	req := make(map[string]*string, len(raw))
	for k, v := range raw {
		trimmed := strings.TrimSpace(string(v))
		if trimmed == "null" {
			fail(c, errs.ErrValidation)
			return
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			fail(c, errs.ErrValidation)
			return
		}
		req[k] = &s
	}
	view, err := d.RC.Save(c.Request.Context(), req)
	if err != nil {
		fail(c, err)
		return
	}
	respondOK(c, gin.H{"settings": view.Fields, "sources": view.Sources, "theme": view.Theme})
}
