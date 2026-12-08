package handler

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"trans/internal/auth"
	"trans/internal/middleware"
)

// FolderPermInput defines a user's explicit permission assignment on one folder.
type FolderPermInput struct {
	FolderID    int64  `json:"folder_id"`
	FolderName  string `json:"folder_name,omitempty"`
	CanDownload bool   `json:"can_download"`
	CanUpload   bool   `json:"can_upload"`
	CanDelete   bool   `json:"can_delete"`
}

// UserWithPerms represents a user and their folder permission matrix for admin management.
type UserWithPerms struct {
	auth.User
	Permissions []FolderPermInput `json:"permissions"`
}

type createUserReq struct {
	Username    string            `json:"username"`
	Password    string            `json:"password"`
	IsActive    *bool             `json:"is_active"`
	Permissions []FolderPermInput `json:"permissions"`
}

type patchUserReq struct {
	Password    *string           `json:"password"`
	IsActive    *bool             `json:"is_active"`
	Permissions []FolderPermInput `json:"permissions"`
}

// ListUsers returns all accounts and their folder permissions (super_admin only).
func (a *App) ListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := a.DB.Query(`SELECT id, username, role, is_active, created_at, updated_at FROM users ORDER BY CASE WHEN role='super_admin' THEN 0 ELSE 1 END, id ASC`)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询用户失败")
		return
	}
	var users []UserWithPerms
	userIndex := make(map[int64]int)
	for rows.Next() {
		var u UserWithPerms
		var active int
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &active, &u.CreatedAt, &u.UpdatedAt); err != nil {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取用户失败")
			return
		}
		u.IsActive = active == 1
		u.Permissions = []FolderPermInput{}
		userIndex[u.ID] = len(users)
		users = append(users, u)
	}
	_ = rows.Close()

	pRows, err := a.DB.Query(`
		SELECT fp.user_id, fp.folder_id, f.name, fp.can_download, fp.can_upload, fp.can_delete
		FROM folder_permissions fp
		JOIN folders f ON f.id = fp.folder_id
		ORDER BY fp.folder_id ASC
	`)
	if err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var uid, fid int64
			var fname string
			var dl, ul, del int
			if pRows.Scan(&uid, &fid, &fname, &dl, &ul, &del) == nil {
				if idx, ok := userIndex[uid]; ok {
					users[idx].Permissions = append(users[idx].Permissions, FolderPermInput{
						FolderID:    fid,
						FolderName:  fname,
						CanDownload: dl == 1,
						CanUpload:   ul == 1,
						CanDelete:   del == 1,
					})
				}
			}
		}
	}

	if users == nil {
		users = []UserWithPerms{}
	}
	middleware.WriteJSON(w, http.StatusOK, users)
}

// CreateUser creates a regular user and assigns initial folder permissions (super_admin only).
func (a *App) CreateUser(w http.ResponseWriter, r *http.Request) {
	actor := middleware.UserFromContext(r.Context())
	var req createUserReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || len(req.Username) > 48 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_USERNAME", "用户名不能为空且不超过 48 个字符")
		return
	}
	policy := auth.LoadPasswordPolicy(a.DB)
	if err := auth.ValidatePassword(req.Password, req.Username, policy); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "密码加密失败")
		return
	}

	activeVal := 1
	isActive := true
	if req.IsActive != nil && !*req.IsActive {
		activeVal = 0
		isActive = false
	}

	now := time.Now().Unix()
	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(
		`INSERT INTO users (username, password_hash, role, is_active, created_at, updated_at) VALUES (?, ?, 'user', ?, ?, ?)`,
		req.Username, hash, activeVal, now, now,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			middleware.WriteError(w, http.StatusConflict, "USER_EXISTS", "用户名已存在")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "创建用户失败")
		return
	}
	uid, _ := res.LastInsertId()

	if err := replaceUserPermissions(tx, uid, req.Permissions); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_PERMISSIONS", "部分目录 ID 不存在或权限配置无效")
		return
	}

	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "保存用户失败")
		return
	}

	auth.RecordAudit(a.DB, &actor.ID, actor.Username, "user_create", "user", strconv.FormatInt(uid, 10), req.Username, "", clientIP(r), "success")

	middleware.WriteJSON(w, http.StatusCreated, UserWithPerms{
		User: auth.User{
			ID:        uid,
			Username:  req.Username,
			Role:      "user",
			IsActive:  isActive,
			CreatedAt: now,
			UpdatedAt: now,
		},
		Permissions: nonNilPerms(req.Permissions),
	})
}

// UpdateUser updates active flag, password, and/or folder permission matrix (super_admin only).
func (a *App) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的用户 ID")
		return
	}
	actor := middleware.UserFromContext(r.Context())

	var req patchUserReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}

	var targetUsername, role string
	var active int
	err = a.DB.QueryRow(`SELECT username, role, is_active FROM users WHERE id = ?`, id).Scan(&targetUsername, &role, &active)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "用户不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询用户失败")
		return
	}

	if req.IsActive != nil && !*req.IsActive && actor.ID == id {
		middleware.WriteError(w, http.StatusBadRequest, "CANNOT_DISABLE_SELF", "不能禁用当前登录的超级管理员")
		return
	}

	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	if req.IsActive != nil {
		v := 0
		if *req.IsActive {
			v = 1
		}
		if _, err := tx.Exec(`UPDATE users SET is_active = ?, updated_at = ? WHERE id = ?`, v, now, id); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新账号状态失败")
			return
		}
		if v == 0 {
			_, _ = tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
		}
	}

	if req.Password != nil && *req.Password != "" {
		policy := auth.LoadPasswordPolicy(a.DB)
		if err := auth.ValidatePassword(*req.Password, targetUsername, policy); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
			return
		}
		hash, err := auth.HashPassword(*req.Password)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "密码加密失败")
			return
		}
		if _, err := tx.Exec(`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, now, id); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "重置密码失败")
			return
		}
		_, _ = tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
	}

	if req.Permissions != nil && role != "super_admin" {
		if err := replaceUserPermissions(tx, id, req.Permissions); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_PERMISSIONS", "目录权限配置无效")
			return
		}
	}

	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "保存更新失败")
		return
	}

	auth.RecordAudit(a.DB, &actor.ID, actor.Username, "user_update", "user", strconv.FormatInt(id, 10), targetUsername, "", clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
}

// DeleteUser removes a regular user account (super_admin only).
func (a *App) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的用户 ID")
		return
	}
	actor := middleware.UserFromContext(r.Context())
	if actor.ID == id {
		middleware.WriteError(w, http.StatusBadRequest, "CANNOT_DELETE_SELF", "不能删除当前登录账号")
		return
	}

	var targetUsername, role string
	err = a.DB.QueryRow(`SELECT username, role FROM users WHERE id = ?`, id).Scan(&targetUsername, &role)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "用户不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询用户失败")
		return
	}
	if role == "super_admin" {
		middleware.WriteError(w, http.StatusForbidden, "CANNOT_DELETE_ADMIN", "不允许删除超级管理员账号")
		return
	}

	var tmpPaths []string
	rows, err := a.DB.Query(`SELECT temp_path FROM upload_sessions WHERE user_id = ?`, id)
	if err == nil {
		for rows.Next() {
			var p string
			if rows.Scan(&p) == nil {
				tmpPaths = append(tmpPaths, p)
			}
		}
		_ = rows.Close()
	}

	if _, err := a.DB.Exec(`DELETE FROM users WHERE id = ?`, id); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "删除用户失败")
		return
	}
	for _, p := range tmpPaths {
		a.Storage.RemoveTempFile(p)
	}
	auth.RecordAudit(a.DB, &actor.ID, actor.Username, "user_delete", "user", strconv.FormatInt(id, 10), targetUsername, "", clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func replaceUserPermissions(tx *sql.Tx, userID int64, perms []FolderPermInput) error {
	if _, err := tx.Exec(`DELETE FROM folder_permissions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, p := range perms {
		if !p.CanDownload && !p.CanUpload && !p.CanDelete {
			continue
		}
		dl := boolToInt(p.CanDownload || p.CanUpload || p.CanDelete)
		ul := boolToInt(p.CanUpload)
		del := boolToInt(p.CanDelete)
		if _, err := tx.Exec(
			`INSERT INTO folder_permissions (user_id, folder_id, can_download, can_upload, can_delete) VALUES (?, ?, ?, ?, ?)`,
			userID, p.FolderID, dl, ul, del,
		); err != nil {
			return err
		}
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNilPerms(p []FolderPermInput) []FolderPermInput {
	if p == nil {
		return []FolderPermInput{}
	}
	return p
}
