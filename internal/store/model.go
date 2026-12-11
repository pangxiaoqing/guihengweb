package store

import "time"

type ContentType struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Label  string `json:"label"`
	Fields string `json:"fields"`
	Config string `json:"config"`
}

type Content struct {
	ID            int64      `json:"id"`
	ContentTypeID int64      `json:"content_type_id"`
	ContentID     string     `json:"content_id"`
	Lang          string     `json:"lang"`
	Slug          string     `json:"slug"`
	Title         string     `json:"title"`
	Status        string     `json:"status"`
	CreatedBy     int64      `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	PublishedAt   *time.Time `json:"published_at,omitempty"`
	Payload       string     `json:"payload"`
}

type Setting struct {
	Key   string
	Value string
}

type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	RoleID       int64  `json:"role_id"`
}

type Role struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Permissions string `json:"permissions"`
}

type Session struct {
	Token     string    `json:"token"`
	UserID    int64     `json:"user_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Menu struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Lang  string `json:"lang"`
	Items string `json:"items"`
}

// MenuItem 存储层导航项（管理端编辑器保存的结构）。
type MenuItem struct {
	Label    string     `json:"label"`
	Type     string     `json:"type"` // "home" | "type:<name>" | "custom"
	URL      string     `json:"url"`  // custom 时填；home/type 时可空
	Children []MenuItem `json:"children,omitempty"`
}

type Media struct {
	ID        int64     `json:"id"`
	Filename  string    `json:"filename"`
	URL       string    `json:"url"`
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

type Category struct {
	ID            int64     `json:"id"`
	ParentID      int64     `json:"parent_id"`
	Name          string    `json:"name"`
	NameEn        string    `json:"name_en"`
	Slug          string    `json:"slug"`
	Description   string    `json:"description"`
	DescriptionEn string    `json:"description_en"`
	CreatedAt     time.Time `json:"created_at"`
}

// Inquiry 是官网询盘记录（TASK-07）。公开提交、后台管理，不参与内容体系。
type Inquiry struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Company     string    `json:"company"`
	Email       string    `json:"email"`
	Country     string    `json:"country"`
	Industry    string    `json:"industry"`
	ProductType string    `json:"product_type"`
	Capacity    string    `json:"capacity"`
	Pressure    string    `json:"pressure"`
	Fuel        string    `json:"fuel"`
	Application string    `json:"application"`
	Timeline    string    `json:"timeline"`
	Message     string    `json:"message"`
	// SourcePage 记录来源页面的标识（产品 slug / 文章 slug），SourceURL 记录原始路径。
	SourcePage string `json:"source_page"`
	SourceURL  string `json:"source_url"`
	// Status 取值见 inquiry.Statuses：new | contacted | quoted | won | closed | spam。
	Status    string    `json:"status"`
	Note      string    `json:"note"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Lang      string    `json:"lang"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// DeletedAt 非零表示已软删除（TASK-08）。列表默认不返回已删除记录。
	DeletedAt time.Time `json:"deleted_at,omitempty"`
	DeletedBy int64     `json:"deleted_by,omitempty"`
}

// InquiryActivity 是询盘的一条操作记录（TASK-08）。
//
// 状态变更与跟进备注共用这张表：
//   - event_type = "status_changed"：记录 from_status → to_status，note 可存变更说明；
//   - event_type = "note_added"：只记 note；
//   - event_type = "deleted"：软删除留痕。
//
// Operator 冗余存用户名：用户改名或删除后，历史仍能看清当时是谁操作的。
type InquiryActivity struct {
	ID         int64     `json:"id"`
	InquiryID  int64     `json:"inquiry_id"`
	EventType  string    `json:"event_type"`
	FromStatus string    `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	OperatorID int64     `json:"operator_id"`
	Operator   string    `json:"operator"`
	Note       string    `json:"note"`
	CreatedAt  time.Time `json:"created_at"`
}

// InquiryStats 是后台列表顶部的统计卡数据。
type InquiryStats struct {
	Total   int `json:"total"`
	New     int `json:"new"`
	Week    int `json:"week"`
	Contact int `json:"contacted"`
	Quoted  int `json:"quoted"`
	Won     int `json:"won"`
	Closed  int `json:"closed"`
	Spam    int `json:"spam"`
}
