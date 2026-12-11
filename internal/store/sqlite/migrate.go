package sqlite

import "database/sql"

const schema = `
CREATE TABLE IF NOT EXISTS content_types (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  label TEXT NOT NULL,
  fields TEXT NOT NULL DEFAULT '[]',
  config TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS content (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  content_type_id INTEGER NOT NULL,
  content_id TEXT NOT NULL,
  lang TEXT NOT NULL,
  slug TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'draft',
  created_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  published_at TEXT,
  payload TEXT NOT NULL DEFAULT '{}',
  UNIQUE (lang, content_type_id, slug)
);
CREATE INDEX IF NOT EXISTS idx_content_lookup ON content (lang, content_type_id, slug, status);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL, role_id INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS roles (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, permissions TEXT NOT NULL DEFAULT '[]');
CREATE TABLE IF NOT EXISTS sessions (token TEXT PRIMARY KEY, user_id INTEGER NOT NULL, expires_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS menus (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, lang TEXT NOT NULL, items TEXT NOT NULL DEFAULT '[]');
CREATE TABLE IF NOT EXISTS media (id INTEGER PRIMARY KEY AUTOINCREMENT, filename TEXT NOT NULL, url TEXT NOT NULL, mime TEXT NOT NULL, size INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS categories (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS inquiries (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  name          TEXT NOT NULL,
  company       TEXT NOT NULL,
  email         TEXT NOT NULL,
  country       TEXT NOT NULL,
  industry      TEXT NOT NULL DEFAULT '',
  product_type  TEXT NOT NULL DEFAULT '',
  capacity      TEXT NOT NULL DEFAULT '',
  pressure      TEXT NOT NULL DEFAULT '',
  fuel          TEXT NOT NULL DEFAULT '',
  application   TEXT NOT NULL DEFAULT '',
  timeline      TEXT NOT NULL DEFAULT '',
  message       TEXT NOT NULL DEFAULT '',
  source_page   TEXT NOT NULL DEFAULT '',
  source_url    TEXT NOT NULL DEFAULT '',
  status        TEXT NOT NULL DEFAULT 'new',
  note          TEXT NOT NULL DEFAULT '',
  ip            TEXT NOT NULL DEFAULT '',
  user_agent    TEXT NOT NULL DEFAULT '',
  lang          TEXT NOT NULL DEFAULT '',
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inquiries_status ON inquiries (status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_inquiries_created ON inquiries (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_inquiries_ip ON inquiries (ip, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_inquiries_email ON inquiries (email, created_at DESC);
-- TASK-08：询盘操作记录。状态变更与跟进备注都写在这里，
-- 既解决「谁在什么时候把状态从 A 改成了 B」，也承载内部跟进备注。
-- 不建外键：历史记录必须独立留存，删除询盘不应连带抹掉审计痕迹。
CREATE TABLE IF NOT EXISTS inquiry_activity_logs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  inquiry_id  INTEGER NOT NULL,
  event_type  TEXT NOT NULL,
  from_status TEXT NOT NULL DEFAULT '',
  to_status   TEXT NOT NULL DEFAULT '',
  operator_id INTEGER NOT NULL DEFAULT 0,
  operator    TEXT NOT NULL DEFAULT '',
  note        TEXT NOT NULL DEFAULT '',
  created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inq_logs_inquiry ON inquiry_activity_logs (inquiry_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_inq_logs_created ON inquiry_activity_logs (created_at DESC);
`

// migrateCategoriesParent 迁移守卫：给 categories 表补 parent_id 列与索引。
// CREATE TABLE IF NOT EXISTS 不改存量表，故必须单独迁移；SQLite 不支持 ADD COLUMN
// IF NOT EXISTS，用 PRAGMA 探测列是否存在，存在则跳过，保证重复 Open（重复执行）幂等。
func migrateCategoriesParent(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('categories') WHERE name = 'parent_id'").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec(`
ALTER TABLE categories ADD COLUMN parent_id INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_categories_parent ON categories (parent_id);
`)
	return err
}

// migrateCategoriesNameEn 迁移守卫：给 categories 表补 name_en 列（英文名，可空）。
func migrateCategoriesNameEn(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('categories') WHERE name = 'name_en'").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec("ALTER TABLE categories ADD COLUMN name_en TEXT NOT NULL DEFAULT '';")
	return err
}

// migrateCategoriesDescriptionEn 迁移守卫：给 categories 表补 description_en 列（分类页英文简介，可空）。
func migrateCategoriesDescriptionEn(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('categories') WHERE name = 'description_en'").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec("ALTER TABLE categories ADD COLUMN description_en TEXT NOT NULL DEFAULT '';")
	return err
}

// migrateInquiriesSoftDelete 迁移守卫：给 inquiries 表补软删除字段（TASK-08）。
//
// 询盘是商业线索，物理删除会让「客户来过、被误删了」这件事无从追溯。
// 改为软删除后，列表默认过滤 deleted_at IS NOT NULL 的记录，数据仍在库里。
//
// SQLite 不支持 ADD COLUMN IF NOT EXISTS，用 PRAGMA 探测；两列分开判断，
// 保证即使中途失败（只加了一列）下次启动也能补齐，重复执行幂等。
func migrateInquiriesSoftDelete(db *sql.DB) error {
	cols := []struct {
		name string
		ddl  string
	}{
		{"deleted_at", "ALTER TABLE inquiries ADD COLUMN deleted_at TEXT NOT NULL DEFAULT '';"},
		{"deleted_by", "ALTER TABLE inquiries ADD COLUMN deleted_by INTEGER NOT NULL DEFAULT 0;"},
	}
	for _, c := range cols {
		var n int
		if err := db.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('inquiries') WHERE name = ?", c.name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := db.Exec(c.ddl); err != nil {
			return err
		}
	}
	// 部分索引：只对未删除记录建索引，列表查询（WHERE deleted_at = ''）能直接命中。
	_, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_inquiries_active ON inquiries (deleted_at, created_at DESC);")
	return err
}
