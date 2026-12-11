package store

import (
	"context"
	"time"
)

type Store interface {
	WithTx(ctx context.Context, fn func(tx Store) error) error
	ContentTypeRepo() ContentTypeRepo
	ContentRepo() ContentRepo
	SettingRepo() SettingRepo
	UserRepo() UserRepo
	RoleRepo() RoleRepo
	SessionRepo() SessionRepo
	MenuRepo() MenuRepo
	MediaRepo() MediaRepo
	CategoryRepo() CategoryRepo
	InquiryRepo() InquiryRepo
}

type ContentTypeRepo interface {
	List(ctx context.Context) ([]ContentType, error)
	GetByName(ctx context.Context, name string) (ContentType, error)
	Create(ctx context.Context, ct *ContentType) error
	Update(ctx context.Context, ct *ContentType) error
	Delete(ctx context.Context, id int64) error
}

type ContentRepo interface {
	Create(ctx context.Context, c *Content) error
	Update(ctx context.Context, c *Content) error
	GetByID(ctx context.Context, id int64) (Content, error)
	GetBySlugLangStatus(ctx context.Context, typeName, slug, lang, status string) (Content, error)
	ListByContentID(ctx context.Context, contentID string) ([]Content, error)
	ListByTypeLangStatus(ctx context.Context, typeName, lang, status string, offset, limit int) ([]Content, error)
	CountByTypeLangStatus(ctx context.Context, typeName, lang, status string) (int, error)
	ListByTypeLangStatusCategory(ctx context.Context, typeName, lang, status string, categoryID int64, offset, limit int) ([]Content, error)
	CountByTypeLangStatusCategory(ctx context.Context, typeName, lang, status string, categoryID int64) (int, error)
	CountByTypeStatus(ctx context.Context, typeName, status string) (int, error)
	Delete(ctx context.Context, id int64) error
	DeleteByType(ctx context.Context, typeName string) error
	SearchByTypeLang(ctx context.Context, typeName, lang, q string, offset, limit int) ([]Content, error)
	CountSearch(ctx context.Context, typeName, lang, q string) (int, error)
	SearchByTypeLangCategory(ctx context.Context, typeName, lang, q string, categoryID int64, offset, limit int) ([]Content, error)
	CountSearchCategory(ctx context.Context, typeName, lang, q string, categoryID int64) (int, error)
	ListByCategories(ctx context.Context, typeName, lang string, ids []int64, offset, limit int) ([]Content, error)
	CountByCategories(ctx context.Context, typeName, lang string, ids []int64) (int, error)
	// ListByCategoriesAllTypes / CountByCategoriesAllTypes：跨内容类型按分类聚合（分类归档页分页用）。
	// 分类与内容类型无绑定关系，归档页需把该分类（含子孙）下所有类型的内容放在同一分页序列里，
	// 因此不能在服务层按类型循环后再内存分页。
	ListByCategoriesAllTypes(ctx context.Context, lang string, ids []int64, offset, limit int) ([]Content, error)
	CountByCategoriesAllTypes(ctx context.Context, lang string, ids []int64) (int, error)
	// ListPublishedPayloadsByCategories 一次取回指定分类下全部已发布内容的 payload（按发布时间倒序），
	// 供首页品类卡片批量挑选代表图，避免逐分类查询造成 N+1。
	ListPublishedPayloadsByCategories(ctx context.Context, typeName, lang string, categoryIDs []int64) ([]string, error)
}

type SettingRepo interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
	All(ctx context.Context) (map[string]string, error)
	// SetBatch 在单个事务内批量 UPSERT 全部键值（由 runtime.Save 在 WithTx 内调用）。
	SetBatch(ctx context.Context, values map[string]string) error
}

type UserRepo interface {
	Create(ctx context.Context, u *User) error
	GetByUsername(ctx context.Context, username string) (User, error)
	GetByID(ctx context.Context, id int64) (User, error)
	List(ctx context.Context) ([]User, error)
	Update(ctx context.Context, u *User) error
	Delete(ctx context.Context, id int64) error
}

type RoleRepo interface {
	Create(ctx context.Context, name string) (Role, error)
	GetByID(ctx context.Context, id int64) (Role, error)
	GetByName(ctx context.Context, name string) (Role, error)
	List(ctx context.Context) ([]Role, error)
	Update(ctx context.Context, id int64, name, permissions string) error
	Delete(ctx context.Context, id int64) error
}

type SessionRepo interface {
	Create(ctx context.Context, s *Session) error
	Get(ctx context.Context, token string) (Session, error)
	Delete(ctx context.Context, token string) error
	DeleteByUser(ctx context.Context, userID int64) error
}

type MenuRepo interface {
	Create(ctx context.Context, m *Menu) error
	ListByLang(ctx context.Context, lang string) ([]Menu, error)
	GetByID(ctx context.Context, id int64) (Menu, error)
	Update(ctx context.Context, m *Menu) error
	Delete(ctx context.Context, id int64) error
}

type MediaRepo interface {
	Create(ctx context.Context, m *Media) error
	GetByID(ctx context.Context, id int64) (Media, error)
	List(ctx context.Context, offset, limit int) ([]Media, error)
	Count(ctx context.Context) (int, error)
	Delete(ctx context.Context, id int64) error
}

type CategoryRepo interface {
	List(ctx context.Context) ([]Category, error)
	GetByID(ctx context.Context, id int64) (Category, error)
	GetBySlug(ctx context.Context, slug string) (Category, error)
	Create(ctx context.Context, c *Category) error
	Update(ctx context.Context, c *Category) error
	Delete(ctx context.Context, id int64) error
	CountContent(ctx context.Context, id int64) (int, error)
	CountContentByLang(ctx context.Context, id int64, lang string) (int, error)
	ListChildren(ctx context.Context, parentID int64) ([]Category, error)
	Descendants(ctx context.Context, id int64) ([]Category, error)
}

// InquiryFilter 是后台询盘列表的筛选条件。Status 为空表示不限；
// Search 在 company/name/email/country 四个字段上做模糊匹配。
type InquiryFilter struct {
	Status  string
	Search  string
	Page    int
	PerPage int
}

// InquiryRepo 是询盘持久化接口（TASK-07）。
// CountRecentByIP / CountRecentByEmail 供防滥用频率限制使用，按时间窗计数。
//
// TASK-08 变更：
//   - List 默认排除软删除记录；
//   - Delete 改为软删除（保留数据与审计痕迹）；
//   - 新增操作记录读写（状态变更、跟进备注）。
type InquiryRepo interface {
	Create(ctx context.Context, in *Inquiry) error
	List(ctx context.Context, f InquiryFilter) ([]Inquiry, int, error)
	Get(ctx context.Context, id int64) (Inquiry, error)
	UpdateStatus(ctx context.Context, id int64, status, note string) error
	Delete(ctx context.Context, id int64) error
	CountRecentByIP(ctx context.Context, ip string, since time.Time) (int, error)
	CountRecentByEmail(ctx context.Context, email string, since time.Time) (int, error)
	Stats(ctx context.Context, weekSince time.Time) (InquiryStats, error)

	// SoftDelete 标记删除并记录操作人。
	SoftDelete(ctx context.Context, id, operatorID int64) error
	// AddActivity 追加一条操作记录。
	AddActivity(ctx context.Context, a *InquiryActivity) error
	// ListActivities 按时间正序返回某询盘的全部操作记录。
	ListActivities(ctx context.Context, inquiryID int64) ([]InquiryActivity, error)
}
