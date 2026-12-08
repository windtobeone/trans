package handler

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"trans/internal/auth"
	"trans/internal/middleware"
)

// FolderView represents a folder visible to the current user along with effective permissions.
type FolderView struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Visibility  string          `json:"visibility"`
	FileCount   int64           `json:"file_count"`
	TotalBytes  int64           `json:"total_bytes"`
	Permissions auth.FolderPerm `json:"permissions"`
	CreatedAt   int64           `json:"created_at"`
	UpdatedAt   int64           `json:"updated_at"`
}

type folderReq struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
}

type folderPatchReq struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Visibility  *string `json:"visibility"`
}

// ListFolders returns folders visible to the current actor (guest, user, or super_admin).
func (a *App) ListFolders(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())

	rows, err := a.DB.Query(`
		SELECT f.id, f.name, f.description, f.visibility, f.created_at, f.updated_at,
		       COALESCE(COUNT(fi.id), 0) AS file_count,
		       COALESCE(SUM(fi.size_bytes), 0) AS total_bytes
		FROM folders f
		LEFT JOIN files fi ON fi.folder_id = f.id
		GROUP BY f.id
		ORDER BY CASE WHEN f.visibility = 'public' THEN 0 ELSE 1 END, f.id ASC
	`)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目录失败")
		return
	}
	var rawFolders []FolderView
	for rows.Next() {
		var fv FolderView
		if err := rows.Scan(&fv.ID, &fv.Name, &fv.Description, &fv.Visibility, &fv.CreatedAt, &fv.UpdatedAt, &fv.FileCount, &fv.TotalBytes); err != nil {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取目录失败")
			return
		}
		rawFolders = append(rawFolders, fv)
	}
	_ = rows.Close()

	result := []FolderView{}
	for _, fv := range rawFolders {
		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, fv.ID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if visible {
			fv.Permissions = perm
			result = append(result, fv)
		}
	}
	middleware.WriteJSON(w, http.StatusOK, result)
}

// CreateFolder creates a new folder (super_admin only).
func (a *App) CreateFolder(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req folderReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	if req.Name == "" || len(req.Name) > 64 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_NAME", "目录名称不能为空且不超过 64 个字符")
		return
	}
	if req.Visibility != "public" && req.Visibility != "private" {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_VISIBILITY", "目录可见性仅支持 public 或 private")
		return
	}

	now := time.Now().Unix()
	res, err := a.DB.Exec(
		`INSERT INTO folders (name, description, visibility, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		req.Name, req.Description, req.Visibility, u.ID, now, now,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			middleware.WriteError(w, http.StatusConflict, "FOLDER_EXISTS", "目录名称已存在")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "创建目录失败")
		return
	}
	id, _ := res.LastInsertId()
	auth.RecordAudit(a.DB, &u.ID, u.Username, "folder_create", "folder", strconv.FormatInt(id, 10), req.Name, req.Visibility, clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusCreated, FolderView{
		ID:          id,
		Name:        req.Name,
		Description: req.Description,
		Visibility:  req.Visibility,
		Permissions: auth.FolderPerm{CanDownload: true, CanUpload: true, CanDelete: true},
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// UpdateFolder updates folder name, description, or visibility (super_admin only).
func (a *App) UpdateFolder(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的目录 ID")
		return
	}

	var req folderPatchReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}

	var curName, curDesc, curVis string
	var createdAt int64
	err = a.DB.QueryRow(`SELECT name, description, visibility, created_at FROM folders WHERE id = ?`, id).
		Scan(&curName, &curDesc, &curVis, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "目录不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目录失败")
		return
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len(name) > 64 {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_NAME", "目录名称不能为空且不超过 64 个字符")
			return
		}
		curName = name
	}
	if req.Description != nil {
		curDesc = strings.TrimSpace(*req.Description)
	}
	if req.Visibility != nil {
		if *req.Visibility != "public" && *req.Visibility != "private" {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_VISIBILITY", "目录可见性仅支持 public 或 private")
			return
		}
		curVis = *req.Visibility
	}

	now := time.Now().Unix()
	if _, err := a.DB.Exec(
		`UPDATE folders SET name = ?, description = ?, visibility = ?, updated_at = ? WHERE id = ?`,
		curName, curDesc, curVis, now, id,
	); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			middleware.WriteError(w, http.StatusConflict, "FOLDER_EXISTS", "目录名称已存在")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新目录失败")
		return
	}

	auth.RecordAudit(a.DB, &u.ID, u.Username, "folder_update", "folder", strconv.FormatInt(id, 10), curName, curVis, clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusOK, FolderView{
		ID:          id,
		Name:        curName,
		Description: curDesc,
		Visibility:  curVis,
		Permissions: auth.FolderPerm{CanDownload: true, CanUpload: true, CanDelete: true},
		CreatedAt:   createdAt,
		UpdatedAt:   now,
	})
}

// DeleteFolder deletes a folder (requires ?force=true if non-empty) and cleans up its physical files.
func (a *App) DeleteFolder(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的目录 ID")
		return
	}
	force := r.URL.Query().Get("force") == "true"

	var folderName string
	err = a.DB.QueryRow(`SELECT name FROM folders WHERE id = ?`, id).Scan(&folderName)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "目录不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目录失败")
		return
	}

	var fileCount, subCount int
	if err := a.DB.QueryRow(`
		SELECT
			(SELECT COUNT(*) FROM files WHERE folder_id = ?),
			(SELECT COUNT(*) FROM subfolders WHERE root_folder_id = ?)
	`, id, id).Scan(&fileCount, &subCount); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "检查目录内容失败")
		return
	}
	if (fileCount > 0 || subCount > 0) && !force {
		middleware.WriteError(w, http.StatusConflict, "FOLDER_NOT_EMPTY", "目录内仍有文件或子目录，请先清空或确认强制删除")
		return
	}

	loc := a.newLocationResolver()
	loc.folderNames[id] = folderName

	var auditItems []auth.AuditLogItem
	var totalBytes int64
	var deletedSubCount int64
	if sRows, err := a.DB.Query(`SELECT id, name, parent_id FROM subfolders WHERE root_folder_id = ? ORDER BY id ASC`, id); err == nil {
		type subRec struct {
			name   string
			parent *int64
		}
		var subRecs []subRec
		for sRows.Next() {
			var sid int64
			var sName string
			var pNull sql.NullInt64
			if sRows.Scan(&sid, &sName, &pNull) == nil {
				var pPtr *int64
				if pNull.Valid {
					v := pNull.Int64
					pPtr = &v
				}
				subRecs = append(subRecs, subRec{name: sName, parent: pPtr})
			}
		}
		_ = sRows.Close()
		for _, sr := range subRecs {
			auditItems = append(auditItems, auth.AuditLogItem{
				ItemType: "subfolder",
				ItemName: sr.name,
				ItemPath: loc.Resolve(id, sr.parent),
			})
			deletedSubCount++
		}
	}

	var keys []string
	var deletedFileCount int64
	if rows, err := a.DB.Query(`SELECT original_name, subfolder_id, size_bytes, storage_key FROM files WHERE folder_id = ? ORDER BY id ASC`, id); err == nil {
		type fileRec struct {
			name  string
			subID *int64
			size  int64
			key   string
		}
		var fileRecs []fileRec
		for rows.Next() {
			var origName, k string
			var sz int64
			var sNull sql.NullInt64
			if rows.Scan(&origName, &sNull, &sz, &k) == nil {
				var sPtr *int64
				if sNull.Valid {
					v := sNull.Int64
					sPtr = &v
				}
				fileRecs = append(fileRecs, fileRec{name: origName, subID: sPtr, size: sz, key: k})
			}
		}
		_ = rows.Close()
		for _, fr := range fileRecs {
			keys = append(keys, fr.key)
			auditItems = append(auditItems, auth.AuditLogItem{
				ItemType:  "file",
				ItemName:  fr.name,
				ItemPath:  loc.Resolve(id, fr.subID),
				SizeBytes: fr.size,
			})
			deletedFileCount++
			totalBytes += fr.size
		}
	}

	var tmpPaths []string
	tRows, err := a.DB.Query(`SELECT temp_path FROM upload_sessions WHERE folder_id = ?`, id)
	if err == nil {
		for tRows.Next() {
			var p string
			if tRows.Scan(&p) == nil {
				tmpPaths = append(tmpPaths, p)
			}
		}
		_ = tRows.Close()
	}

	res, err := a.DB.Exec(`DELETE FROM folders WHERE id = ?`, id)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "删除目录失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "目录不存在")
		return
	}

	for _, k := range keys {
		a.Storage.RemoveFinalFile(k)
	}
	for _, p := range tmpPaths {
		a.Storage.RemoveTempFile(p)
	}

	detailSummary := "空目录空间"
	if deletedFileCount > 0 || deletedSubCount > 0 {
		detailSummary = fmt.Sprintf("共 %d 个文件 · %d 个子目录 · %s", deletedFileCount, deletedSubCount, auth.FormatHumanBytes(totalBytes))
	}
	auth.RecordAuditWithItems(a.DB, &u.ID, u.Username, "folder_delete", "folder", strconv.FormatInt(id, 10), folderName, detailSummary, clientIP(r), "success", auditItems)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
