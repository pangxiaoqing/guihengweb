package adminapi

import "github.com/gin-gonic/gin"

// HandleMeta 返回 SPA 需要的站点配置信息（语言、默认语言、主题、站点名等）。
// 站点名/描述/主题改读 RuntimeConfig 快照（TASK-05-C），并附配置来源（敏感值只给来源）。
func (d *Deps) HandleMeta(c *gin.Context) {
	siteName := d.Cfg.Site.Name
	description := d.Cfg.Site.Description
	themeName := d.Cfg.Site.Theme
	sources := map[string]string{}
	if d.RC != nil {
		view := d.RC.View()
		// TASK-05-C-FIX HIGH-1：ExplicitSet 尊重 DB 显式空串（用户主动清空），未设置才回退 YAML。
		if v, ok := view.Fields["site_name"]; ok && v.ExplicitSet() {
			siteName = v.Value
		}
		if v, ok := view.Fields["site_description"]; ok && v.ExplicitSet() {
			description = v.Value
		}
		themeName = view.Theme.Value
		for k, src := range view.Sources {
			sources[k] = string(src)
		}
		for k, src := range view.SMTP {
			sources["smtp."+k] = string(src)
		}
		sources["theme"] = string(view.Theme.Source)
	}
	respondOK(c, gin.H{
		"site_name":             siteName,
		"site_url":              d.Cfg.Site.URL,
		"description":           description,
		"languages":             d.Cfg.Site.Languages,
		"default_lang":          d.Cfg.Site.DefaultLang,
		"theme":                 themeName,
		"translate_enabled":     d.Cfg.Translate.Enabled,
		"translate_source_lang": d.Cfg.Translate.SourceLang,
		"translate_target_lang": d.Cfg.Translate.TargetLang,
		"sources":               sources,
	})
}
