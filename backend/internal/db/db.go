package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"

	"trans/internal/config"
)

// Open initializes the SQLite database in WAL + synchronous=FULL mode,
// applies the schema, and seeds default admin & folders on first boot.
func Open(cfg config.Config) (*sql.DB, error) {
	for _, dir := range []string{cfg.DBDir(), cfg.TmpDir(), cfg.FilesDir()} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("create data dir %s: %w", dir, err)
		}
	}

	dbPath := filepath.Join(cfg.DBDir(), "trans.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)", dbPath)
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Single connection eliminates intra-process SQLITE_BUSY contention while
	// WAL + synchronous=FULL provides crash/power-loss durability.
	conn.SetMaxOpenConns(1)

	if err := applyPragmas(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := migrate(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := seedDefaults(conn, cfg); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func applyPragmas(conn *sql.DB) error {
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = FULL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	for _, p := range pragmas {
		if _, err := conn.Exec(p); err != nil {
			return fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}
	return nil
}

func migrate(conn *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('super_admin', 'user')),
	is_active INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	ip_addr TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS folders (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	visibility TEXT NOT NULL CHECK(visibility IN ('public', 'private')) DEFAULT 'private',
	created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS subfolders (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	root_folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	parent_id INTEGER REFERENCES subfolders(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS folder_permissions (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	can_download INTEGER NOT NULL DEFAULT 1,
	can_upload INTEGER NOT NULL DEFAULT 0,
	can_delete INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, folder_id)
);

CREATE TABLE IF NOT EXISTS files (
	id TEXT PRIMARY KEY,
	folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	subfolder_id INTEGER REFERENCES subfolders(id) ON DELETE CASCADE,
	original_name TEXT NOT NULL,
	storage_key TEXT NOT NULL UNIQUE,
	size_bytes INTEGER NOT NULL,
	mime_type TEXT NOT NULL DEFAULT 'application/octet-stream',
	sha256 TEXT NOT NULL DEFAULT '',
	integrity_status TEXT NOT NULL CHECK(integrity_status IN ('verified_chunks', 'verified_full')) DEFAULT 'verified_chunks',
	uploaded_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
	uploaded_by_name TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS upload_sessions (
	id TEXT PRIMARY KEY,
	folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	subfolder_id INTEGER REFERENCES subfolders(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	original_name TEXT NOT NULL,
	size_bytes INTEGER NOT NULL,
	chunk_size INTEGER NOT NULL,
	total_chunks INTEGER NOT NULL,
	file_fingerprint TEXT NOT NULL,
	temp_path TEXT NOT NULL,
	batch_id TEXT NOT NULL DEFAULT '',
	batch_label TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL CHECK(status IN ('uploading', 'completing', 'completed', 'expired')) DEFAULT 'uploading',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS upload_chunks (
	upload_id TEXT NOT NULL REFERENCES upload_sessions(id) ON DELETE CASCADE,
	chunk_index INTEGER NOT NULL,
	size_bytes INTEGER NOT NULL,
	sha256 TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (upload_id, chunk_index)
);

CREATE TABLE IF NOT EXISTS system_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS login_attempts (
	kind TEXT NOT NULL CHECK(kind IN ('ip', 'account')),
	target_key TEXT NOT NULL,
	fail_count INTEGER NOT NULL DEFAULT 0,
	lock_level INTEGER NOT NULL DEFAULT 0,
	first_fail_at INTEGER NOT NULL,
	last_fail_at INTEGER NOT NULL,
	locked_until INTEGER NOT NULL DEFAULT 0,
	last_ip TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (kind, target_key)
);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_id INTEGER,
	actor_name TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL,
	target_type TEXT NOT NULL DEFAULT '',
	target_id TEXT NOT NULL DEFAULT '',
	target_name TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	ip_addr TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL CHECK(status IN ('success', 'failed', 'blocked')) DEFAULT 'success',
	batch_id TEXT NOT NULL DEFAULT '',
	batch_file_count INTEGER NOT NULL DEFAULT 0,
	batch_total_bytes INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_log_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	audit_id INTEGER NOT NULL REFERENCES audit_logs(id) ON DELETE CASCADE,
	item_type TEXT NOT NULL DEFAULT 'file',
	item_name TEXT NOT NULL DEFAULT '',
	item_path TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_subfolders_root_top ON subfolders(root_folder_id, name COLLATE NOCASE) WHERE parent_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_subfolders_parent_name ON subfolders(parent_id, name COLLATE NOCASE) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_subfolders_parent ON subfolders(root_folder_id, parent_id);
CREATE INDEX IF NOT EXISTS idx_files_folder_created ON files(folder_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_files_created ON files(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_files_name ON files(original_name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_upload_resume ON upload_sessions(user_id, folder_id, file_fingerprint, status);
CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_logs(action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_items_audit ON audit_log_items(audit_id, id);
CREATE INDEX IF NOT EXISTS idx_audit_items_name ON audit_log_items(item_name COLLATE NOCASE);
`
	if _, err := conn.Exec(schema); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	if err := ensureColumn(conn, "files", "subfolder_id", "INTEGER REFERENCES subfolders(id) ON DELETE CASCADE"); err != nil {
		return err
	}
	if err := ensureColumn(conn, "upload_sessions", "subfolder_id", "INTEGER REFERENCES subfolders(id) ON DELETE CASCADE"); err != nil {
		return err
	}
	if err := ensureColumn(conn, "upload_sessions", "batch_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(conn, "upload_sessions", "batch_label", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(conn, "audit_logs", "batch_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(conn, "audit_logs", "batch_file_count", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(conn, "audit_logs", "batch_total_bytes", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if _, err := conn.Exec(`CREATE INDEX IF NOT EXISTS idx_files_subfolder ON files(folder_id, subfolder_id, created_at DESC)`); err != nil {
		return fmt.Errorf("create files subfolder index: %w", err)
	}
	if _, err := conn.Exec(`CREATE INDEX IF NOT EXISTS idx_upload_resume_sub ON upload_sessions(user_id, folder_id, subfolder_id, file_fingerprint, status)`); err != nil {
		return fmt.Errorf("create upload resume subfolder index: %w", err)
	}
	if _, err := conn.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_audit_batch ON audit_logs(actor_id, batch_id) WHERE batch_id != ''`); err != nil {
		return fmt.Errorf("create audit batch index: %w", err)
	}
	return nil
}

func ensureColumn(conn *sql.DB, table, column, definition string) error {
	rows, err := conn.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return fmt.Errorf("pragma table_info(%s): %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return fmt.Errorf("scan table_info(%s): %w", table, err)
		}
		if name == column {
			return nil
		}
	}
	if _, err := conn.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, definition)); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

func seedDefaults(conn *sql.DB, cfg config.Config) error {
	now := time.Now().Unix()

	var userCount int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return fmt.Errorf("count users: %w", err)
	}
	var adminID int64 = 1
	if userCount == 0 {
		password := cfg.AdminPassword
		generated := false
		if password == "" {
			password = generateRandomPassword(16)
			generated = true
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash admin password: %w", err)
		}
		res, err := conn.Exec(
			`INSERT INTO users (username, password_hash, role, is_active, created_at, updated_at) VALUES (?, ?, 'super_admin', 1, ?, ?)`,
			cfg.AdminUser, string(hash), now, now,
		)
		if err != nil {
			return fmt.Errorf("seed super_admin: %w", err)
		}
		adminID, _ = res.LastInsertId()
		if generated {
			log.Printf("[INIT] Created default super_admin=%q with generated password=%q (please change it after login)", cfg.AdminUser, password)
		} else {
			log.Printf("[INIT] Created default super_admin=%q from TRANS_ADMIN_PASSWORD", cfg.AdminUser)
		}
	}

	var folderCount int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM folders`).Scan(&folderCount); err != nil {
		return fmt.Errorf("count folders: %w", err)
	}
	if folderCount == 0 {
		_, err := conn.Exec(
			`INSERT INTO folders (name, description, visibility, created_by, created_at, updated_at) VALUES
			 ('公共共享', '局域网公开下载目录，未登录访客可直接浏览与下载', 'public', ?, ?, ?),
			 ('私有空间', '受限私有目录，仅超级管理员及授权账号可见', 'private', ?, ?, ?)`,
			adminID, now, now, adminID, now, now,
		)
		if err != nil {
			return fmt.Errorf("seed default folders: %w", err)
		}
	}

	_, _ = conn.Exec(
		`INSERT OR IGNORE INTO system_settings (key, value, updated_at) VALUES
		 ('password_policy', '{"min_length":6,"require_uppercase":false,"require_lowercase":false,"require_digit":false,"require_special":false,"disallow_username":false}', ?),
		 ('brute_force_policy', '{"ip_max_failures":10,"account_max_failures":5,"window_minutes":5,"lock_minutes":5}', ?)`,
		now, now,
	)

	return nil
}

func generateRandomPassword(byteLen int) string {
	b := make([]byte, byteLen)
	if _, err := rand.Read(b); err != nil {
		return "TransAdmin#2026!"
	}
	return hex.EncodeToString(b)[:byteLen]
}
