package adminapi

import (
	"dulizhan/internal/auth"
	"dulizhan/internal/config"
	"dulizhan/internal/content"
	"dulizhan/internal/inquiry"
	"dulizhan/internal/media"
	"dulizhan/internal/runtime"
	"dulizhan/internal/store"
)

type Deps struct {
	Store   store.Store
	Auth    *auth.Service
	Content *content.Service
	Media   media.MediaStore
	Cfg     *config.Config
	RC      *runtime.Config
	// Inquiry 为询盘服务（TASK-07）。为 nil 时相关路由返回 503。
	Inquiry *inquiry.Service
}
