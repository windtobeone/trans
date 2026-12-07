package handler

import (
	"archive/zip"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"trans/internal/auth"
	"trans/internal/middleware"
	"trans/internal/storage"
)

// FileView represents a completed downloadable file returned to clients.
type FileView struct {
	ID               string `json:"id"`
	FolderID         int64  `json:"folder_id"`
	FolderName       string `json:"folder_name"`
	FolderVisibility string `json:"folder_visibility"`
	OriginalName     string `json:"original_name"`
	SizeBytes        int64  `json:"size_bytes"`
	MimeType         string `json:"mime_type"`
	SHA256           string `json:"sha256"`
	IntegrityStatus  string `json:"integrity_status"`
	UploadedByName   string `json:"uploaded_by_name"`
	CreatedAt        int64  `json:"created_at"`
	CanDownload      bool   `json:"can_download"`
	CanDelete        bool   `json:"can_delete"`
}

type fileIDsReq struct {
	FileIDs []string `json:"file_ids"`
}

type updateFileReq struct {
	OriginalName *string `json:"original_name"`
	FolderID     *int64  `json:"folder_id"`
}

type batchMoveReq struct {
	FileIDs        []string `json:"file_ids"`
	TargetFolderID int64    `json:"target_folder_id"`
}

// ListFiles queries files across visible folders with fuzzy name search, time range, sorting, and pagination.
func (a *App) ListFiles(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	q := r.URL.Query()

	var folderID int64
	hasFolderFilter := false
	if raw := strings.TrimSpace(q.Get("folder_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER_ID", "无效的目录 ID")
			return
		}
		visible, _, err := auth.EffectiveFolderPerm(a.DB, u, parsed)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权访问该目录")
			return
		}
		folderID = parsed
		hasFolderFilter = true
	}

	page := 1
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 0 {
		page = p
	}
	pageSize := 20
	if ps, err := strconv.Atoi(q.Get("page_size")); err == nil && ps > 0 {
		if ps > 100 {
			ps = 100
		}
		pageSize = ps
	}

	var conditions []string
	var args []any

	// Enforce visibility boundary strictly in SQL.
	if u == nil {
		conditions = append(conditions, `fo.visibility = 'public'`)
	} else if !u.IsSuperAdmin() {
		conditions = append(conditions, `(fo.visibility = 'public' OR EXISTS (
			SELECT 1 FROM folder_permissions fp
			WHERE fp.folder_id = fo.id AND fp.user_id = ?
			  AND (fp.can_download = 1 OR fp.can_upload = 1 OR fp.can_delete = 1)
		))`)
		args = append(args, u.ID)
	}

	if hasFolderFilter {
		conditions = append(conditions, `fi.folder_id = ?`)
		args = append(args, folderID)
	}

	if keyword := strings.TrimSpace(q.Get("q")); keyword != "" {
		escaped := escapeLike(keyword)
		conditions = append(conditions, `LOWER(fi.original_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\'`)
		args = append(args, escaped)
	}

	if rawStart := strings.TrimSpace(q.Get("start_time")); rawStart != "" {
		ts, err := strconv.ParseInt(rawStart, 10, 64)
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_TIME", "start_time 必须为 Unix 秒级时间戳")
			return
		}
		conditions = append(conditions, `fi.created_at >= ?`)
		args = append(args, ts)
	}
	if rawEnd := strings.TrimSpace(q.Get("end_time")); rawEnd != "" {
		ts, err := strconv.ParseInt(rawEnd, 10, 64)
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_TIME", "end_time 必须为 Unix 秒级时间戳")
			return
		}
		conditions = append(conditions, `fi.created_at <= ?`)
		args = append(args, ts)
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}

	sortCol := "fi.created_at"
	switch q.Get("sort_by") {
	case "size_bytes":
		sortCol = "fi.size_bytes"
	case "original_name":
		sortCol = "fi.original_name COLLATE NOCASE"
	}
	sortDir := "DESC"
	if strings.EqualFold(q.Get("order"), "asc") {
		sortDir = "ASC"
	}

	countSQL := `SELECT COUNT(*) FROM files fi JOIN folders fo ON fo.id = fi.folder_id ` + whereClause
	var total int64
	if err := a.DB.QueryRow(countSQL, args...).Scan(&total); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "统计文件数量失败")
		return
	}

	offset := (page - 1) * pageSize
	listSQL := fmt.Sprintf(`
		SELECT fi.id, fi.folder_id, fo.name, fo.visibility, fi.original_name,
		       fi.size_bytes, fi.mime_type, fi.sha256, fi.integrity_status,
		       fi.uploaded_by_name, fi.created_at
		FROM files fi
		JOIN folders fo ON fo.id = fi.folder_id
		%s
		ORDER BY %s %s, fi.id ASC
		LIMIT ? OFFSET ?
	`, whereClause, sortCol, sortDir)

	listArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := a.DB.Query(listSQL, listArgs...)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件列表失败")
		return
	}
	items := []FileView{}
	for rows.Next() {
		var fv FileView
		if err := rows.Scan(
			&fv.ID, &fv.FolderID, &fv.FolderName, &fv.FolderVisibility, &fv.OriginalName,
			&fv.SizeBytes, &fv.MimeType, &fv.SHA256, &fv.IntegrityStatus,
			&fv.UploadedByName, &fv.CreatedAt,
		); err != nil {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取文件记录失败")
			return
		}
		items = append(items, fv)
	}
	_ = rows.Close()

	permCache := make(map[int64]auth.FolderPerm)
	for i := range items {
		perm, ok := permCache[items[i].FolderID]
		if !ok {
			_, p, err := auth.EffectiveFolderPerm(a.DB, u, items[i].FolderID)
			if err == nil {
				perm = p
				permCache[items[i].FolderID] = p
			}
		}
		items[i].CanDownload = perm.CanDownload
		items[i].CanDelete = perm.CanDelete
	}

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// DownloadFile serves a file with full HTTP Range (206) support and strict download headers.
func (a *App) DownloadFile(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	fileID := r.PathValue("id")
	if fileID == "" {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的文件 ID")
		return
	}

	var folderID int64
	var originalName, storageKey string
	var createdAt int64
	err := a.DB.QueryRow(
		`SELECT folder_id, original_name, storage_key, created_at FROM files WHERE id = ?`,
		fileID,
	).Scan(&folderID, &originalName, &storageKey, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件失败")
		return
	}

	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible || !perm.CanDownload {
		if u == nil {
			middleware.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "该文件需要登录后下载")
			return
		}
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权下载该文件")
		return
	}

	fullPath := a.Storage.FileFullPath(storageKey)
	f, err := os.Open(fullPath)
	if err != nil {
		middleware.WriteError(w, http.StatusNotFound, "PHYSICAL_FILE_MISSING", "物理文件缺失")
		return
	}
	defer f.Close()

	w.Header().Set("Content-Disposition", storage.ContentDisposition(originalName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-transform")
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, fileID))
	// Force safe binary MIME or attachment behavior even for .html/.svg.
	ct := mime.TypeByExtension(filepath.Ext(originalName))
	if ct == "" || strings.Contains(ct, "html") || strings.Contains(ct, "svg") || strings.Contains(ct, "javascript") {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)

	http.ServeContent(w, r, originalName, time.Unix(createdAt, 0), f)
}

// BatchDownload streams multiple authorized files as an uncompressed ZIP archive.
func (a *App) BatchDownload(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	ids, err := parseBatchIDs(r)
	if err != nil || len(ids) == 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供至少一个文件 ID")
		return
	}
	if len(ids) > 200 {
		middleware.WriteError(w, http.StatusBadRequest, "TOO_MANY_FILES", "单次批量下载最多支持 200 个文件")
		return
	}

	type dlEntry struct {
		name string
		path string
	}
	var entries []dlEntry
	usedNames := make(map[string]int)

	for _, id := range ids {
		var folderID int64
		var origName, storageKey string
		err := a.DB.QueryRow(`SELECT folder_id, original_name, storage_key FROM files WHERE id = ?`, id).
			Scan(&folderID, &origName, &storageKey)
		if errors.Is(err, sql.ErrNoRows) {
			middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "部分文件不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件失败")
			return
		}
		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible || !perm.CanDownload {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "包含无权下载的文件")
			return
		}

		safeName := storage.SanitizeFilename(origName)
		if cnt := usedNames[safeName]; cnt > 0 {
			ext := filepath.Ext(safeName)
			stem := strings.TrimSuffix(safeName, ext)
			safeName = fmt.Sprintf("%s (%d)%s", stem, cnt, ext)
		}
		usedNames[storage.SanitizeFilename(origName)]++

		fullPath := a.Storage.FileFullPath(storageKey)
		if _, err := os.Stat(fullPath); err != nil {
			middleware.WriteError(w, http.StatusNotFound, "PHYSICAL_FILE_MISSING", "部分物理文件缺失")
			return
		}
		entries = append(entries, dlEntry{name: safeName, path: fullPath})
	}

	zipName := fmt.Sprintf("trans-files-%s.zip", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", storage.ContentDisposition(zipName))
	w.Header().Set("X-Content-Type-Options", "nosniff")

	zw := zip.NewWriter(w)
	defer zw.Close()

	for _, ent := range entries {
		f, err := os.Open(ent.path)
		if err != nil {
			return
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			_ = f.Close()
			return
		}
		hdr.Name = ent.name
		hdr.Method = zip.Store // Zero-CPU streaming for large binaries
		wr, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = f.Close()
			return
		}
		_, copyErr := io.Copy(wr, f)
		_ = f.Close()
		if copyErr != nil {
			return
		}
	}
}

// DeleteFile deletes a single file after verifying folder delete permission.
func (a *App) DeleteFile(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	fileID := r.PathValue("id")
	if fileID == "" {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的文件 ID")
		return
	}

	var folderID int64
	var storageKey string
	err := a.DB.QueryRow(`SELECT folder_id, storage_key FROM files WHERE id = ?`, fileID).Scan(&folderID, &storageKey)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件失败")
		return
	}

	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible || !perm.CanDelete {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权删除该文件")
		return
	}

	if _, err := a.DB.Exec(`DELETE FROM files WHERE id = ?`, fileID); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "删除文件记录失败")
		return
	}
	a.Storage.RemoveFinalFile(storageKey)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// BatchDelete deletes multiple authorized files in one transaction.
func (a *App) BatchDelete(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req fileIDsReq
	if err := decodeJSON(r, &req); err != nil || len(req.FileIDs) == 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供至少一个文件 ID")
		return
	}

	type delTarget struct {
		id         string
		storageKey string
	}
	var targets []delTarget

	for _, id := range req.FileIDs {
		var folderID int64
		var storageKey string
		err := a.DB.QueryRow(`SELECT folder_id, storage_key FROM files WHERE id = ?`, id).Scan(&folderID, &storageKey)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件失败")
			return
		}
		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible || !perm.CanDelete {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "包含无权删除的文件")
			return
		}
		targets = append(targets, delTarget{id: id, storageKey: storageKey})
	}

	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	for _, t := range targets {
		if _, err := tx.Exec(`DELETE FROM files WHERE id = ?`, t.id); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "批量删除失败")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "提交删除事务失败")
		return
	}

	for _, t := range targets {
		a.Storage.RemoveFinalFile(t.storageKey)
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted_count": len(targets)})
}

// UpdateFile renames and/or moves a single file without touching the physical UUID blob.
func (a *App) UpdateFile(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	fileID := r.PathValue("id")
	if fileID == "" {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的文件 ID")
		return
	}

	var req updateFileReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请求参数格式错误")
		return
	}
	if req.OriginalName == nil && req.FolderID == nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请至少指定新的文件名或目标目录")
		return
	}

	var curFolderID int64
	var curName, curMime string
	err := a.DB.QueryRow(
		`SELECT folder_id, original_name, mime_type FROM files WHERE id = ?`,
		fileID,
	).Scan(&curFolderID, &curName, &curMime)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件失败")
		return
	}

	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, curFolderID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible || !perm.CanDelete {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权修改或移动该文件")
		return
	}

	newName := curName
	newMime := curMime
	if req.OriginalName != nil {
		validated, verr := validateRenameFilename(*req.OriginalName)
		if verr != nil {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_FILENAME", verr.Error())
			return
		}
		newName = validated
		newMime = mime.TypeByExtension(filepath.Ext(newName))
		if newMime == "" {
			newMime = "application/octet-stream"
		}
	}

	newFolderID := curFolderID
	if req.FolderID != nil {
		if *req.FolderID <= 0 {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER_ID", "无效的目标目录 ID")
			return
		}
		if *req.FolderID != curFolderID {
			if status, code, msg := a.checkFolderUploadTarget(u, *req.FolderID); status != 0 {
				middleware.WriteError(w, status, code, msg)
				return
			}
			newFolderID = *req.FolderID
		}
	}

	if _, err := a.DB.Exec(
		`UPDATE files SET folder_id = ?, original_name = ?, mime_type = ? WHERE id = ?`,
		newFolderID, newName, newMime, fileID,
	); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新文件信息失败")
		return
	}

	fv, err := a.loadFileView(u, fileID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取更新后的文件信息失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, fv)
}

// BatchMove moves multiple authorized files to a target uploadable folder inside one transaction.
func (a *App) BatchMove(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req batchMoveReq
	if err := decodeJSON(r, &req); err != nil || len(req.FileIDs) == 0 || req.TargetFolderID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供文件 ID 列表和有效的目标目录")
		return
	}
	if len(req.FileIDs) > 200 {
		middleware.WriteError(w, http.StatusBadRequest, "TOO_MANY_FILES", "单次批量移动最多支持 200 个文件")
		return
	}

	if status, code, msg := a.checkFolderUploadTarget(u, req.TargetFolderID); status != 0 {
		middleware.WriteError(w, status, code, msg)
		return
	}

	seen := make(map[string]struct{}, len(req.FileIDs))
	var moveIDs []string
	for _, rawID := range req.FileIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		var srcFolderID int64
		err := a.DB.QueryRow(`SELECT folder_id FROM files WHERE id = ?`, id).Scan(&srcFolderID)
		if errors.Is(err, sql.ErrNoRows) {
			middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "部分文件不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件失败")
			return
		}

		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, srcFolderID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible || !perm.CanDelete {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "包含无权移动的文件")
			return
		}
		if srcFolderID != req.TargetFolderID {
			moveIDs = append(moveIDs, id)
		}
	}

	if len(moveIDs) == 0 {
		middleware.WriteJSON(w, http.StatusOK, map[string]any{"moved_count": 0})
		return
	}

	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	for _, id := range moveIDs {
		if _, err := tx.Exec(`UPDATE files SET folder_id = ? WHERE id = ?`, req.TargetFolderID, id); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "批量移动失败")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "提交移动事务失败")
		return
	}

	middleware.WriteJSON(w, http.StatusOK, map[string]any{"moved_count": len(moveIDs)})
}

func (a *App) checkFolderUploadTarget(u *auth.User, folderID int64) (int, string, string) {
	var exists int
	err := a.DB.QueryRow(`SELECT 1 FROM folders WHERE id = ?`, folderID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return http.StatusNotFound, "FOLDER_NOT_FOUND", "目标目录不存在"
	}
	if err != nil {
		return http.StatusInternalServerError, "DB_ERROR", "查询目标目录失败"
	}
	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
	if err != nil {
		return http.StatusInternalServerError, "DB_ERROR", "权限校验失败"
	}
	if !visible || !perm.CanUpload {
		return http.StatusForbidden, "FORBIDDEN", "无权向目标目录写入文件"
	}
	return 0, "", ""
}

func (a *App) loadFileView(u *auth.User, fileID string) (*FileView, error) {
	var fv FileView
	err := a.DB.QueryRow(`
		SELECT fi.id, fi.folder_id, fo.name, fo.visibility, fi.original_name,
		       fi.size_bytes, fi.mime_type, fi.sha256, fi.integrity_status,
		       fi.uploaded_by_name, fi.created_at
		FROM files fi
		JOIN folders fo ON fo.id = fi.folder_id
		WHERE fi.id = ?
	`, fileID).Scan(
		&fv.ID, &fv.FolderID, &fv.FolderName, &fv.FolderVisibility, &fv.OriginalName,
		&fv.SizeBytes, &fv.MimeType, &fv.SHA256, &fv.IntegrityStatus,
		&fv.UploadedByName, &fv.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	_, perm, err := auth.EffectiveFolderPerm(a.DB, u, fv.FolderID)
	if err == nil {
		fv.CanDownload = perm.CanDownload
		fv.CanDelete = perm.CanDelete
	}
	return &fv, nil
}

func validateRenameFilename(raw string) (string, error) {
	cleaned := strings.ReplaceAll(raw, "\x00", "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", errors.New("文件名不能为空")
	}
	if strings.ContainsAny(cleaned, `/\`) {
		return "", errors.New("文件名不能包含路径分隔符")
	}
	if len([]rune(cleaned)) > 255 {
		return "", errors.New("文件名长度不能超过 255 个字符")
	}
	return storage.SanitizeFilename(cleaned), nil
}

func parseBatchIDs(r *http.Request) ([]string, error) {
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "application/json") {
		var req fileIDsReq
		if err := decodeJSON(r, &req); err != nil {
			return nil, err
		}
		return req.FileIDs, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	var ids []string
	for _, raw := range r.Form["file_ids"] {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" {
				ids = append(ids, p)
			}
		}
	}
	return ids, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
