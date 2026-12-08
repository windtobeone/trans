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
	SubfolderID      *int64 `json:"subfolder_id"`
	SubfolderPath    string `json:"subfolder_path,omitempty"`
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
	FileIDs      []string `json:"file_ids"`
	SubfolderIDs []int64  `json:"subfolder_ids"`
}

type updateFileReq struct {
	OriginalName *string `json:"original_name"`
	FolderID     *int64  `json:"folder_id"`
	SubfolderID  *int64  `json:"subfolder_id"`
}

type batchMoveReq struct {
	FileIDs           []string `json:"file_ids"`
	SubfolderIDs      []int64  `json:"subfolder_ids"`
	TargetFolderID    int64    `json:"target_folder_id"`
	TargetSubfolderID *int64   `json:"target_subfolder_id"`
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

	keyword := strings.TrimSpace(q.Get("q"))
	if hasFolderFilter {
		conditions = append(conditions, `fi.folder_id = ?`)
		args = append(args, folderID)

		if keyword == "" {
			rawSub := strings.TrimSpace(q.Get("subfolder_id"))
			if rawSub != "" && rawSub != "0" {
				subID, err := strconv.ParseInt(rawSub, 10, 64)
				if err != nil || subID <= 0 {
					middleware.WriteError(w, http.StatusBadRequest, "INVALID_SUBFOLDER_ID", "无效的子目录 ID")
					return
				}
				var subRoot int64
				err = a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, subID).Scan(&subRoot)
				if errors.Is(err, sql.ErrNoRows) || subRoot != folderID {
					middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "子目录不存在")
					return
				}
				if err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子目录失败")
					return
				}
				conditions = append(conditions, `fi.subfolder_id = ?`)
				args = append(args, subID)
			} else {
				conditions = append(conditions, `fi.subfolder_id IS NULL`)
			}
		}
	}

	if keyword != "" {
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
		SELECT fi.id, fi.folder_id, fi.subfolder_id, fo.name, fo.visibility, fi.original_name,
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
		var subNull sql.NullInt64
		if err := rows.Scan(
			&fv.ID, &fv.FolderID, &subNull, &fv.FolderName, &fv.FolderVisibility, &fv.OriginalName,
			&fv.SizeBytes, &fv.MimeType, &fv.SHA256, &fv.IntegrityStatus,
			&fv.UploadedByName, &fv.CreatedAt,
		); err != nil {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取文件记录失败")
			return
		}
		if subNull.Valid {
			v := subNull.Int64
			fv.SubfolderID = &v
		}
		items = append(items, fv)
	}
	_ = rows.Close()

	permCache := make(map[int64]auth.FolderPerm)
	pathCache := make(map[int64]string)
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
		if items[i].SubfolderID != nil {
			sid := *items[i].SubfolderID
			sp, cached := pathCache[sid]
			if !cached {
				sp = a.buildSubfolderPathString(items[i].SubfolderID)
				pathCache[sid] = sp
			}
			items[i].SubfolderPath = sp
		}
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

	rng := r.Header.Get("Range")
	if rng == "" || strings.HasPrefix(rng, "bytes=0-") {
		var uid *int64
		uname := "guest"
		if u != nil {
			uid = &u.ID
			uname = u.Username
		}
		auth.RecordAudit(a.DB, uid, uname, "file_download", "file", fileID, originalName, "", clientIP(r), "success")
	}

	http.ServeContent(w, r, originalName, time.Unix(createdAt, 0), f)
}

// BatchDownload streams multiple authorized files and/or subfolders as an uncompressed ZIP archive.
func (a *App) BatchDownload(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	fileIDs, subIDs, err := parseBatchSelection(r)
	if err != nil || (len(fileIDs) == 0 && len(subIDs) == 0) {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供至少一个文件或文件夹")
		return
	}
	if len(fileIDs) > 200 || len(subIDs) > 50 {
		middleware.WriteError(w, http.StatusBadRequest, "TOO_MANY_FILES", "单次批量下载最多支持 200 个文件与 50 个文件夹")
		return
	}

	type dlEntry struct {
		name string
		path string
		size int64
	}
	var entries []dlEntry
	usedNames := make(map[string]int)

	addUniqueEntry := func(relZipPath, fullPath string, size int64) {
		relZipPath = strings.TrimLeft(relZipPath, "/")
		if cnt := usedNames[strings.ToLower(relZipPath)]; cnt > 0 {
			dir := filepath.Dir(relZipPath)
			base := filepath.Base(relZipPath)
			ext := filepath.Ext(base)
			stem := strings.TrimSuffix(base, ext)
			renamed := fmt.Sprintf("%s (%d)%s", stem, cnt, ext)
			if dir != "." && dir != "" {
				relZipPath = filepath.ToSlash(filepath.Join(dir, renamed))
			} else {
				relZipPath = renamed
			}
		}
		usedNames[strings.ToLower(relZipPath)]++
		entries = append(entries, dlEntry{name: relZipPath, path: fullPath, size: size})
	}

	for _, id := range fileIDs {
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
		fullPath := a.Storage.FileFullPath(storageKey)
		info, err := os.Stat(fullPath)
		if err != nil {
			middleware.WriteError(w, http.StatusNotFound, "PHYSICAL_FILE_MISSING", "部分物理文件缺失")
			return
		}
		addUniqueEntry(safeName, fullPath, info.Size())
	}

	for _, sid := range subIDs {
		var rootFolderID int64
		var subName string
		err := a.DB.QueryRow(`SELECT root_folder_id, name FROM subfolders WHERE id = ?`, sid).Scan(&rootFolderID, &subName)
		if errors.Is(err, sql.ErrNoRows) {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "部分子文件夹不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子文件夹失败")
			return
		}
		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, rootFolderID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible || !perm.CanDownload {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "包含无权下载的文件夹")
			return
		}

		var collectErr error
		var walkSubfolder func(curID int64, prefix string)
		walkSubfolder = func(curID int64, prefix string) {
			if collectErr != nil {
				return
			}
			fRows, err := a.DB.Query(`SELECT original_name, storage_key FROM files WHERE subfolder_id = ? ORDER BY original_name ASC`, curID)
			if err != nil {
				collectErr = err
				return
			}
			for fRows.Next() {
				var oName, sKey string
				if err := fRows.Scan(&oName, &sKey); err != nil {
					continue
				}
				fp := a.Storage.FileFullPath(sKey)
				if info, err := os.Stat(fp); err == nil {
					addUniqueEntry(prefix+"/"+storage.SanitizeFilename(oName), fp, info.Size())
				}
			}
			_ = fRows.Close()

			cRows, err := a.DB.Query(`SELECT id, name FROM subfolders WHERE parent_id = ? ORDER BY name ASC`, curID)
			if err != nil {
				collectErr = err
				return
			}
			type childPair struct {
				id   int64
				name string
			}
			var children []childPair
			for cRows.Next() {
				var cp childPair
				if cRows.Scan(&cp.id, &cp.name) == nil {
					children = append(children, cp)
				}
			}
			_ = cRows.Close()
			for _, ch := range children {
				walkSubfolder(ch.id, prefix+"/"+storage.SanitizeFilename(ch.name))
			}
		}
		walkSubfolder(sid, storage.SanitizeFilename(subName))
		if collectErr != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "遍历文件夹内容失败")
			return
		}
	}

	if len(entries) == 0 {
		middleware.WriteError(w, http.StatusBadRequest, "EMPTY_ARCHIVE", "所选内容中没有可下载的文件")
		return
	}

	var uid *int64
	uname := "guest"
	if u != nil {
		uid = &u.ID
		uname = u.Username
	}
	auditItems := make([]auth.AuditLogItem, 0, len(entries))
	var totalBytes int64
	for _, ent := range entries {
		dir := filepath.ToSlash(filepath.Dir(ent.name))
		if dir == "." {
			dir = ""
		}
		auditItems = append(auditItems, auth.AuditLogItem{
			ItemType:  "file",
			ItemName:  filepath.Base(ent.name),
			ItemPath:  dir,
			SizeBytes: ent.size,
		})
		totalBytes += ent.size
	}
	targetSummary := auth.FormatBatchTargetSummary(auditItems[0].ItemName, len(entries), "个文件")
	detailSummary := fmt.Sprintf("共 %d 个文件 · %s", len(entries), auth.FormatHumanBytes(totalBytes))
	auth.RecordAuditWithItems(a.DB, uid, uname, "batch_download", "archive", "", targetSummary, detailSummary, clientIP(r), "success", auditItems)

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
	var origName, storageKey string
	err := a.DB.QueryRow(`SELECT folder_id, original_name, storage_key FROM files WHERE id = ?`, fileID).Scan(&folderID, &origName, &storageKey)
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
	auth.RecordAudit(a.DB, &u.ID, u.Username, "file_delete", "file", fileID, origName, "", clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// BatchDelete deletes multiple authorized files and/or subfolders atomically in one transaction.
func (a *App) BatchDelete(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req fileIDsReq
	if err := decodeJSON(r, &req); err != nil || (len(req.FileIDs) == 0 && len(req.SubfolderIDs) == 0) {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供至少一个文件或文件夹 ID")
		return
	}

	loc := a.newLocationResolver()
	var snap deleteSnapshot
	seenFiles := make(map[string]struct{}, len(req.FileIDs))
	seenSubs := make(map[int64]struct{}, len(req.SubfolderIDs))
	var deleteSubIDs []int64
	var deleteFileIDs []string

	for _, sid := range req.SubfolderIDs {
		if sid <= 0 {
			continue
		}
		if _, dup := seenSubs[sid]; dup {
			continue
		}
		var rootFolderID int64
		err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, sid).Scan(&rootFolderID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询文件夹失败")
			return
		}
		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, rootFolderID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible || !perm.CanDelete {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "包含无权删除的文件夹")
			return
		}
		if err := a.appendSubtreeDeleteSnapshot(&snap, rootFolderID, sid, loc, seenFiles, seenSubs); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "遍历文件夹内容失败")
			return
		}
		deleteSubIDs = append(deleteSubIDs, sid)
	}

	for _, rawID := range req.FileIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seenFiles[id]; dup {
			continue
		}
		var folderID, sizeBytes int64
		var subNull sql.NullInt64
		var origName, storageKey string
		err := a.DB.QueryRow(`SELECT folder_id, subfolder_id, original_name, size_bytes, storage_key FROM files WHERE id = ?`, id).
			Scan(&folderID, &subNull, &origName, &sizeBytes, &storageKey)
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
		var subPtr *int64
		if subNull.Valid {
			v := subNull.Int64
			subPtr = &v
		}
		seenFiles[id] = struct{}{}
		deleteFileIDs = append(deleteFileIDs, id)
		snap.storageKeys = append(snap.storageKeys, storageKey)
		snap.items = append(snap.items, auth.AuditLogItem{
			ItemType:  "file",
			ItemName:  origName,
			ItemPath:  loc.Resolve(folderID, subPtr),
			SizeBytes: sizeBytes,
		})
		snap.fileCount++
		snap.totalBytes += sizeBytes
	}

	if len(deleteFileIDs) == 0 && len(deleteSubIDs) == 0 {
		middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted_count": 0})
		return
	}

	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	for _, id := range deleteFileIDs {
		if _, err := tx.Exec(`DELETE FROM files WHERE id = ?`, id); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "批量删除文件失败")
			return
		}
	}
	for _, sid := range deleteSubIDs {
		if _, err := tx.Exec(`DELETE FROM subfolders WHERE id = ?`, sid); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "批量删除文件夹失败")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "提交删除事务失败")
		return
	}

	for _, k := range snap.storageKeys {
		a.Storage.RemoveFinalFile(k)
	}
	for _, tp := range snap.tmpPaths {
		a.Storage.RemoveTempFile(tp)
	}

	var firstItemName string
	if len(snap.items) > 0 {
		firstItemName = snap.items[0].ItemName
	}
	var targetSummary, detailSummary string
	if len(deleteSubIDs) > 0 && len(deleteFileIDs) > 0 {
		targetSummary = auth.FormatBatchTargetSummary(firstItemName, len(deleteFileIDs)+len(deleteSubIDs), "项")
		detailSummary = fmt.Sprintf("共 %d 个文件 · %d 个子目录 · %s", snap.fileCount, snap.subCount, auth.FormatHumanBytes(snap.totalBytes))
	} else if len(deleteSubIDs) > 0 {
		targetSummary = auth.FormatBatchTargetSummary(firstItemName, len(deleteSubIDs), "个文件夹")
		detailSummary = fmt.Sprintf("共 %d 个子目录 · %d 个文件 · %s", snap.subCount, snap.fileCount, auth.FormatHumanBytes(snap.totalBytes))
	} else {
		targetSummary = auth.FormatBatchTargetSummary(firstItemName, int(snap.fileCount), "个文件")
		detailSummary = fmt.Sprintf("共 %d 个文件 · %s", snap.fileCount, auth.FormatHumanBytes(snap.totalBytes))
	}
	auth.RecordAuditWithItems(a.DB, &u.ID, u.Username, "batch_delete", "batch", "", targetSummary, detailSummary, clientIP(r), "success", snap.items)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted_count": len(deleteFileIDs) + len(deleteSubIDs)})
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
	var curSubNull sql.NullInt64
	var curName, curMime string
	err := a.DB.QueryRow(
		`SELECT folder_id, subfolder_id, original_name, mime_type FROM files WHERE id = ?`,
		fileID,
	).Scan(&curFolderID, &curSubNull, &curName, &curMime)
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
	var newSubID *int64
	if curSubNull.Valid {
		v := curSubNull.Int64
		newSubID = &v
	}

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
			newSubID = nil
		}
	}

	if req.SubfolderID != nil {
		if *req.SubfolderID <= 0 {
			newSubID = nil
		} else {
			var subRoot int64
			err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, *req.SubfolderID).Scan(&subRoot)
			if errors.Is(err, sql.ErrNoRows) || subRoot != newFolderID {
				middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "目标子目录不存在")
				return
			}
			if err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目标子目录失败")
				return
			}
			if status, code, msg := a.checkFolderUploadTarget(u, newFolderID); status != 0 {
				middleware.WriteError(w, status, code, msg)
				return
			}
			v := *req.SubfolderID
			newSubID = &v
		}
	}

	movedLocation := newFolderID != curFolderID || ((newSubID == nil) != !curSubNull.Valid) || (newSubID != nil && curSubNull.Valid && *newSubID != curSubNull.Int64)
	if movedLocation {
		resolved, rerr := resolveUniqueFilename(a.DB, newFolderID, newSubID, newName)
		if rerr != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "检查目标文件名冲突失败")
			return
		}
		newName = resolved
	}

	var subArg any
	if newSubID != nil {
		subArg = *newSubID
	}
	if _, err := a.DB.Exec(
		`UPDATE files SET folder_id = ?, subfolder_id = ?, original_name = ?, mime_type = ? WHERE id = ?`,
		newFolderID, subArg, newName, newMime, fileID,
	); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新文件信息失败")
		return
	}

	auth.RecordAudit(a.DB, &u.ID, u.Username, "file_update", "file", fileID, newName, "", clientIP(r), "success")
	fv, err := a.loadFileView(u, fileID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取更新后的文件信息失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, fv)
}

// BatchMove moves multiple authorized files/subfolders to a target uploadable folder/subfolder inside one transaction.
func (a *App) BatchMove(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req batchMoveReq
	if err := decodeJSON(r, &req); err != nil || (len(req.FileIDs) == 0 && len(req.SubfolderIDs) == 0) || req.TargetFolderID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供文件/文件夹 ID 列表和有效的目标目录")
		return
	}
	if len(req.FileIDs) > 200 || len(req.SubfolderIDs) > 50 {
		middleware.WriteError(w, http.StatusBadRequest, "TOO_MANY_FILES", "单次批量移动最多支持 200 个文件与 50 个文件夹")
		return
	}

	if status, code, msg := a.checkFolderUploadTarget(u, req.TargetFolderID); status != 0 {
		middleware.WriteError(w, status, code, msg)
		return
	}

	var targetSubID *int64
	if req.TargetSubfolderID != nil && *req.TargetSubfolderID > 0 {
		var subRoot int64
		err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, *req.TargetSubfolderID).Scan(&subRoot)
		if errors.Is(err, sql.ErrNoRows) || subRoot != req.TargetFolderID {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "目标子目录不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目标子目录失败")
			return
		}
		v := *req.TargetSubfolderID
		targetSubID = &v
	}

	loc := a.newLocationResolver()
	seen := make(map[string]struct{}, len(req.FileIDs))
	type moveFileEntry struct {
		id        string
		name      string
		srcPath   string
		sizeBytes int64
	}
	var moveFiles []moveFileEntry
	for _, rawID := range req.FileIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		var srcFolderID, sizeBytes int64
		var srcSubNull sql.NullInt64
		var origName string
		err := a.DB.QueryRow(`SELECT folder_id, subfolder_id, original_name, size_bytes FROM files WHERE id = ?`, id).
			Scan(&srcFolderID, &srcSubNull, &origName, &sizeBytes)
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
		sameSub := (!srcSubNull.Valid && targetSubID == nil) || (srcSubNull.Valid && targetSubID != nil && srcSubNull.Int64 == *targetSubID)
		if srcFolderID != req.TargetFolderID || !sameSub {
			var srcSubPtr *int64
			if srcSubNull.Valid {
				v := srcSubNull.Int64
				srcSubPtr = &v
			}
			moveFiles = append(moveFiles, moveFileEntry{
				id:        id,
				name:      origName,
				srcPath:   loc.Resolve(srcFolderID, srcSubPtr),
				sizeBytes: sizeBytes,
			})
		}
	}

	type moveSubEntry struct {
		id         int64
		srcRootID  int64
		name       string
		srcPath    string
		descendant []int64
	}
	var moveSubs []moveSubEntry
	seenSub := make(map[int64]struct{}, len(req.SubfolderIDs))
	for _, sid := range req.SubfolderIDs {
		if sid <= 0 {
			continue
		}
		if _, dup := seenSub[sid]; dup {
			continue
		}
		seenSub[sid] = struct{}{}

		var srcRootID int64
		var srcParentNull sql.NullInt64
		var subName string
		err := a.DB.QueryRow(`SELECT root_folder_id, parent_id, name FROM subfolders WHERE id = ?`, sid).Scan(&srcRootID, &srcParentNull, &subName)
		if errors.Is(err, sql.ErrNoRows) {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "部分子文件夹不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子文件夹失败")
			return
		}
		visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, srcRootID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
			return
		}
		if !visible || !perm.CanDelete {
			middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "包含无权移动的子文件夹")
			return
		}
		desc, err := a.collectSubtreeIDs(sid)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "检查文件夹层级失败")
			return
		}
		if targetSubID != nil {
			for _, did := range desc {
				if did == *targetSubID {
					middleware.WriteError(w, http.StatusBadRequest, "CYCLE_DETECTED", "不能将文件夹移动到自身或其子文件夹下")
					return
				}
			}
		}
		sameParent := (!srcParentNull.Valid && targetSubID == nil) || (srcParentNull.Valid && targetSubID != nil && srcParentNull.Int64 == *targetSubID)
		if srcRootID != req.TargetFolderID || !sameParent {
			var srcParentPtr *int64
			if srcParentNull.Valid {
				v := srcParentNull.Int64
				srcParentPtr = &v
			}
			moveSubs = append(moveSubs, moveSubEntry{
				id:         sid,
				srcRootID:  srcRootID,
				name:       subName,
				srcPath:    loc.Resolve(srcRootID, srcParentPtr),
				descendant: desc,
			})
		}
	}

	if len(moveFiles) == 0 && len(moveSubs) == 0 {
		middleware.WriteJSON(w, http.StatusOK, map[string]any{"moved_count": 0})
		return
	}

	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	var targetSubArg any
	if targetSubID != nil {
		targetSubArg = *targetSubID
	}

	movedFileNames := make([]string, len(moveFiles))
	for i, mf := range moveFiles {
		resolvedName, err := resolveUniqueFilename(tx, req.TargetFolderID, targetSubID, mf.name)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "处理目标文件名冲突失败")
			return
		}
		if _, err := tx.Exec(
			`UPDATE files SET folder_id = ?, subfolder_id = ?, original_name = ? WHERE id = ?`,
			req.TargetFolderID, targetSubArg, resolvedName, mf.id,
		); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "批量移动文件失败")
			return
		}
		movedFileNames[i] = resolvedName
	}

	now := time.Now().Unix()
	for _, ms := range moveSubs {
		if _, err := tx.Exec(
			`UPDATE subfolders SET root_folder_id = ?, parent_id = ?, updated_at = ? WHERE id = ?`,
			req.TargetFolderID, targetSubArg, now, ms.id,
		); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				middleware.WriteError(w, http.StatusConflict, "SUBFOLDER_EXISTS", "目标位置已存在同名子文件夹")
				return
			}
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "批量移动子文件夹失败")
			return
		}
		if ms.srcRootID != req.TargetFolderID {
			for _, did := range ms.descendant {
				if _, err := tx.Exec(`UPDATE subfolders SET root_folder_id = ? WHERE id = ?`, req.TargetFolderID, did); err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新子文件夹归属空间失败")
					return
				}
				if _, err := tx.Exec(`UPDATE files SET folder_id = ? WHERE subfolder_id = ?`, req.TargetFolderID, did); err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新子文件夹内文件归属失败")
					return
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "提交移动事务失败")
		return
	}

	totalMoved := len(moveFiles) + len(moveSubs)
	targetLoc := loc.Resolve(req.TargetFolderID, targetSubID)
	auditItems := make([]auth.AuditLogItem, 0, totalMoved)
	for _, ms := range moveSubs {
		auditItems = append(auditItems, auth.AuditLogItem{
			ItemType: "subfolder",
			ItemName: ms.name,
			ItemPath: ms.srcPath + " → " + targetLoc,
		})
	}
	for i, mf := range moveFiles {
		auditItems = append(auditItems, auth.AuditLogItem{
			ItemType:  "file",
			ItemName:  movedFileNames[i],
			ItemPath:  mf.srcPath + " → " + targetLoc,
			SizeBytes: mf.sizeBytes,
		})
	}
	targetSummary := auth.FormatBatchTargetSummary(auditItems[0].ItemName, totalMoved, "项")
	detailSummary := fmt.Sprintf("共 %d 项 · 移至：%s", totalMoved, targetLoc)
	auth.RecordAuditWithItems(a.DB, &u.ID, u.Username, "batch_move", "batch", "", targetSummary, detailSummary, clientIP(r), "success", auditItems)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"moved_count": totalMoved})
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
	var subNull sql.NullInt64
	err := a.DB.QueryRow(`
		SELECT fi.id, fi.folder_id, fi.subfolder_id, fo.name, fo.visibility, fi.original_name,
		       fi.size_bytes, fi.mime_type, fi.sha256, fi.integrity_status,
		       fi.uploaded_by_name, fi.created_at
		FROM files fi
		JOIN folders fo ON fo.id = fi.folder_id
		WHERE fi.id = ?
	`, fileID).Scan(
		&fv.ID, &fv.FolderID, &subNull, &fv.FolderName, &fv.FolderVisibility, &fv.OriginalName,
		&fv.SizeBytes, &fv.MimeType, &fv.SHA256, &fv.IntegrityStatus,
		&fv.UploadedByName, &fv.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if subNull.Valid {
		v := subNull.Int64
		fv.SubfolderID = &v
		fv.SubfolderPath = a.buildSubfolderPathString(fv.SubfolderID)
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

func parseBatchSelection(r *http.Request) ([]string, []int64, error) {
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "application/json") {
		var req fileIDsReq
		if err := decodeJSON(r, &req); err != nil {
			return nil, nil, err
		}
		return req.FileIDs, req.SubfolderIDs, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, nil, err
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
	var subIDs []int64
	for _, raw := range r.Form["subfolder_ids"] {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if v, err := strconv.ParseInt(p, 10, 64); err == nil && v > 0 {
				subIDs = append(subIDs, v)
			}
		}
	}
	return ids, subIDs, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
