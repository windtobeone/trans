package handler

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"trans/internal/auth"
	"trans/internal/middleware"
	"trans/internal/storage"
)

type initUploadReq struct {
	FolderID        int64  `json:"folder_id"`
	SubfolderID     *int64 `json:"subfolder_id"`
	RelativePath    string `json:"relative_path"`
	OriginalName    string `json:"original_name"`
	SizeBytes       int64  `json:"size_bytes"`
	FileFingerprint string `json:"file_fingerprint"`
	BatchID         string `json:"batch_id"`
	BatchLabel      string `json:"batch_label"`
}

// ActiveUploadView describes an in-progress resumable upload session.
type ActiveUploadView struct {
	UploadID       string `json:"upload_id"`
	FolderID       int64  `json:"folder_id"`
	FolderName     string `json:"folder_name"`
	Username       string `json:"username"`
	OriginalName   string `json:"original_name"`
	SizeBytes      int64  `json:"size_bytes"`
	ChunkSize      int64  `json:"chunk_size"`
	TotalChunks    int    `json:"total_chunks"`
	UploadedChunks int    `json:"uploaded_chunks"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	ExpiresAt      int64  `json:"expires_at"`
}

// ListActiveUploads lists resumable incomplete uploads for the current user (or all for super_admin).
func (a *App) ListActiveUploads(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	showAll := u.IsSuperAdmin() && r.URL.Query().Get("all") == "true"

	query := `
		SELECT us.id, us.folder_id, fo.name, usr.username, us.original_name,
		       us.size_bytes, us.chunk_size, us.total_chunks,
		       (SELECT COUNT(*) FROM upload_chunks uc WHERE uc.upload_id = us.id) AS uploaded_count,
		       us.created_at, us.updated_at, us.expires_at
		FROM upload_sessions us
		JOIN folders fo ON fo.id = us.folder_id
		JOIN users usr ON usr.id = us.user_id
		WHERE us.status = 'uploading' AND us.expires_at > ?
	`
	args := []any{time.Now().Unix()}
	if !showAll {
		query += ` AND us.user_id = ?`
		args = append(args, u.ID)
	}
	query += ` ORDER BY us.updated_at DESC`

	rows, err := a.DB.Query(query, args...)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询未完成任务失败")
		return
	}
	defer rows.Close()

	items := []ActiveUploadView{}
	for rows.Next() {
		var it ActiveUploadView
		if err := rows.Scan(
			&it.UploadID, &it.FolderID, &it.FolderName, &it.Username, &it.OriginalName,
			&it.SizeBytes, &it.ChunkSize, &it.TotalChunks, &it.UploadedChunks,
			&it.CreatedAt, &it.UpdatedAt, &it.ExpiresAt,
		); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取上传任务失败")
			return
		}
		items = append(items, it)
	}
	middleware.WriteJSON(w, http.StatusOK, items)
}

// InitUpload creates a new upload session or resumes a matching power-loss/network-interrupted session.
func (a *App) InitUpload(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req initUploadReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.FolderID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER", "请选择有效目录")
		return
	}
	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, req.FolderID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible || !perm.CanUpload {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "当前目录没有上传权限")
		return
	}

	safeName := storage.SanitizeFilename(req.OriginalName)
	if req.SizeBytes < 0 || req.SizeBytes > a.Cfg.MaxFileSizeBytes {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_FILE_SIZE", "文件大小必须大于等于 0 且不超过 20 GiB 上限")
		return
	}
	fp := strings.TrimSpace(req.FileFingerprint)
	if fp == "" || len(fp) > 128 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_FINGERPRINT", "文件指纹无效")
		return
	}
	batchID := strings.TrimSpace(req.BatchID)
	if len(batchID) > 64 {
		batchID = batchID[:64]
	}
	batchLabel := strings.TrimSpace(req.BatchLabel)
	if len([]rune(batchLabel)) > 120 {
		batchLabel = string([]rune(batchLabel)[:120])
	}

	var baseSubID *int64
	if req.SubfolderID != nil && *req.SubfolderID > 0 {
		var sRoot int64
		err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, *req.SubfolderID).Scan(&sRoot)
		if errors.Is(err, sql.ErrNoRows) || sRoot != req.FolderID {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "目标子目录不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目标子目录失败")
			return
		}
		v := *req.SubfolderID
		baseSubID = &v
	}

	targetSubID := baseSubID
	if strings.TrimSpace(req.RelativePath) != "" {
		segs, err := parseRelativeDirSegments(req.RelativePath)
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_PATH", err.Error())
			return
		}
		if len(segs) > 0 {
			resolvedSub, err := a.ensureSubfolderChain(req.FolderID, baseSubID, segs, u.ID)
			if err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "创建目标子目录失败")
				return
			}
			targetSubID = resolvedSub
		}
	}

	now := time.Now().Unix()
	newExpiry := now + int64(a.Cfg.UploadExpiryHours)*3600

	// Check for existing matching session (same user, folder, subfolder, size, fingerprint) to resume seamlessly.
	var existID, existOrigName, existTmp string
	var existChunkSize int64
	var existTotal int
	if targetSubID == nil {
		err = a.DB.QueryRow(`
			SELECT id, original_name, chunk_size, total_chunks, temp_path
			FROM upload_sessions
			WHERE user_id = ? AND folder_id = ? AND subfolder_id IS NULL AND size_bytes = ? AND file_fingerprint = ?
			  AND status = 'uploading' AND expires_at > ?
			ORDER BY updated_at DESC LIMIT 1
		`, u.ID, req.FolderID, req.SizeBytes, fp, now).Scan(&existID, &existOrigName, &existChunkSize, &existTotal, &existTmp)
	} else {
		err = a.DB.QueryRow(`
			SELECT id, original_name, chunk_size, total_chunks, temp_path
			FROM upload_sessions
			WHERE user_id = ? AND folder_id = ? AND subfolder_id = ? AND size_bytes = ? AND file_fingerprint = ?
			  AND status = 'uploading' AND expires_at > ?
			ORDER BY updated_at DESC LIMIT 1
		`, u.ID, req.FolderID, *targetSubID, req.SizeBytes, fp, now).Scan(&existID, &existOrigName, &existChunkSize, &existTotal, &existTmp)
	}

	if err == nil {
		uploadedChunks, err := a.fetchUploadedChunks(existID)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取已上传分片失败")
			return
		}
		remaining := req.SizeBytes - int64(len(uploadedChunks))*existChunkSize
		if remaining < 0 {
			remaining = 0
		}
		if err := a.Storage.CheckAvailableSpace(remaining); err != nil {
			middleware.WriteError(w, http.StatusInsufficientStorage, "INSUFFICIENT_DISK_SPACE", "服务器磁盘可用空间不足，已触发安全水位保护")
			return
		}
		if f, err := os.OpenFile(a.Storage.TmpFullPath(existTmp), os.O_CREATE|os.O_WRONLY, 0o640); err == nil {
			_ = f.Close()
		}
		_, _ = a.DB.Exec(`UPDATE upload_sessions SET updated_at = ?, expires_at = ? WHERE id = ?`, now, newExpiry, existID)

		middleware.WriteJSON(w, http.StatusOK, map[string]any{
			"upload_id":       existID,
			"original_name":   existOrigName,
			"folder_id":       req.FolderID,
			"subfolder_id":    targetSubID,
			"chunk_size":      existChunkSize,
			"total_chunks":    existTotal,
			"uploaded_chunks": uploadedChunks,
			"resumed":         true,
		})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询断点会话失败")
		return
	}

	if err := a.Storage.CheckAvailableSpace(req.SizeBytes); err != nil {
		middleware.WriteError(w, http.StatusInsufficientStorage, "INSUFFICIENT_DISK_SPACE", "服务器磁盘可用空间不足（需保留安全空间阈值），拒绝新上传")
		return
	}

	resolvedName, err := resolveUniqueFilename(a.DB, req.FolderID, targetSubID, safeName)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "解析唯一文件名失败")
		return
	}

	uploadID := uuid.NewString()
	chunkSize := a.Cfg.ChunkSizeBytes
	totalChunks := 0
	if req.SizeBytes > 0 {
		totalChunks = int((req.SizeBytes + chunkSize - 1) / chunkSize)
	}
	tmpRel := uploadID + ".part"

	f, err := os.OpenFile(a.Storage.TmpFullPath(tmpRel), os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "STORAGE_ERROR", "创建临时分片文件失败")
		return
	}
	_ = f.Close()

	var subArg any
	if targetSubID != nil {
		subArg = *targetSubID
	}
	_, err = a.DB.Exec(`
		INSERT INTO upload_sessions (id, folder_id, subfolder_id, user_id, original_name, size_bytes, chunk_size, total_chunks, file_fingerprint, temp_path, batch_id, batch_label, status, created_at, updated_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'uploading', ?, ?, ?)
	`, uploadID, req.FolderID, subArg, u.ID, resolvedName, req.SizeBytes, chunkSize, totalChunks, fp, tmpRel, batchID, batchLabel, now, now, newExpiry)
	if err != nil {
		a.Storage.RemoveTempFile(tmpRel)
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "创建上传会话失败")
		return
	}

	middleware.WriteJSON(w, http.StatusCreated, map[string]any{
		"upload_id":       uploadID,
		"original_name":   resolvedName,
		"folder_id":       req.FolderID,
		"subfolder_id":    targetSubID,
		"chunk_size":      chunkSize,
		"total_chunks":    totalChunks,
		"uploaded_chunks": []int{},
		"resumed":         false,
	})
}

// GetUploadStatus returns current uploaded chunk indices for a session.
func (a *App) GetUploadStatus(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	uploadID := r.PathValue("id")

	var ownerID, chunkSize, sizeBytes int64
	var totalChunks int
	var status string
	err := a.DB.QueryRow(`SELECT user_id, chunk_size, size_bytes, total_chunks, status FROM upload_sessions WHERE id = ?`, uploadID).
		Scan(&ownerID, &chunkSize, &sizeBytes, &totalChunks, &status)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "上传会话不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询会话失败")
		return
	}
	if ownerID != u.ID && !u.IsSuperAdmin() {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权查看该上传会话")
		return
	}

	chunks, err := a.fetchUploadedChunks(uploadID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取分片状态失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"upload_id":       uploadID,
		"status":          status,
		"chunk_size":      chunkSize,
		"size_bytes":      sizeBytes,
		"total_chunks":    totalChunks,
		"uploaded_chunks": chunks,
	})
}

// UploadChunk verifies SHA-256, writes the chunk at offset with fsync, and commits to SQLite.
func (a *App) UploadChunk(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	uploadID := r.PathValue("id")
	chunkIndex, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || chunkIndex < 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_CHUNK_INDEX", "无效的分片索引")
		return
	}

	var ownerID, folderID, sizeBytes, chunkSize, expiresAt int64
	var totalChunks int
	var tmpRel, status string
	err = a.DB.QueryRow(`
		SELECT user_id, folder_id, size_bytes, chunk_size, total_chunks, temp_path, status, expires_at
		FROM upload_sessions WHERE id = ?
	`, uploadID).Scan(&ownerID, &folderID, &sizeBytes, &chunkSize, &totalChunks, &tmpRel, &status, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "上传会话不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询上传会话失败")
		return
	}
	if ownerID != u.ID && !u.IsSuperAdmin() {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权写入该上传会话")
		return
	}
	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
	if err != nil || !visible || !perm.CanUpload {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "目录上传权限已被撤销")
		return
	}
	if status != "uploading" {
		middleware.WriteError(w, http.StatusConflict, "INVALID_STATE", "上传会话当前状态不允许写入分片")
		return
	}
	if time.Now().Unix() > expiresAt {
		middleware.WriteError(w, http.StatusGone, "SESSION_EXPIRED", "上传会话已过期")
		return
	}
	if chunkIndex >= totalChunks {
		middleware.WriteError(w, http.StatusBadRequest, "INDEX_OUT_OF_RANGE", "分片索引越界")
		return
	}

	expectedSHA := strings.TrimSpace(r.Header.Get("X-Chunk-SHA256"))
	if len(expectedSHA) != 64 {
		middleware.WriteError(w, http.StatusBadRequest, "MISSING_CHECKSUM", "缺少合法的 X-Chunk-SHA256 校验头")
		return
	}

	expectedSize := chunkSize
	if chunkIndex == totalChunks-1 {
		expectedSize = sizeBytes - int64(totalChunks-1)*chunkSize
	}
	offset := int64(chunkIndex) * chunkSize

	actualHex, err := a.Storage.WriteChunk(tmpRel, offset, r.Body, expectedSize, expectedSHA)
	if err != nil {
		if errors.Is(err, storage.ErrChecksumMismatch) {
			middleware.WriteError(w, http.StatusBadRequest, "CHUNK_CHECKSUM_MISMATCH", "分片 SHA-256 校验失败，请重试该分片")
			return
		}
		if errors.Is(err, storage.ErrChunkSizeMismatch) {
			middleware.WriteError(w, http.StatusBadRequest, "CHUNK_SIZE_MISMATCH", err.Error())
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "STORAGE_ERROR", "分片落盘失败")
		return
	}

	now := time.Now().Unix()
	if _, err := a.DB.Exec(`
		INSERT OR REPLACE INTO upload_chunks (upload_id, chunk_index, size_bytes, sha256, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, uploadID, chunkIndex, expectedSize, actualHex, now); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "记录分片状态失败")
		return
	}
	_, _ = a.DB.Exec(`UPDATE upload_sessions SET updated_at = ? WHERE id = ?`, now, uploadID)

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"chunk_index": chunkIndex,
		"size_bytes":  expectedSize,
		"sha256":      actualHex,
	})
}

// CompleteUpload verifies all chunks are committed, atomically promotes the file, and saves metadata.
func (a *App) CompleteUpload(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	uploadID := r.PathValue("id")

	unlock := a.Storage.LockUpload(uploadID)
	defer unlock()

	var ownerID, folderID, sizeBytes int64
	var subNull sql.NullInt64
	var totalChunks int
	var origName, tmpRel, batchID, batchLabel, status string
	err := a.DB.QueryRow(`
		SELECT user_id, folder_id, subfolder_id, original_name, size_bytes, total_chunks, temp_path, batch_id, batch_label, status
		FROM upload_sessions WHERE id = ?
	`, uploadID).Scan(&ownerID, &folderID, &subNull, &origName, &sizeBytes, &totalChunks, &tmpRel, &batchID, &batchLabel, &status)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "上传会话不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询上传会话失败")
		return
	}
	if ownerID != u.ID && !u.IsSuperAdmin() {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权完成该上传会话")
		return
	}
	if status != "uploading" {
		middleware.WriteError(w, http.StatusConflict, "INVALID_STATE", "该上传会话已完结或已失效")
		return
	}

	rows, err := a.DB.Query(`SELECT chunk_index, sha256 FROM upload_chunks WHERE upload_id = ? ORDER BY chunk_index ASC`, uploadID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取分片校验记录失败")
		return
	}
	var chunkHashes []string
	expectedIdx := 0
	for rows.Next() {
		var idx int
		var ch string
		if err := rows.Scan(&idx, &ch); err != nil {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "解析分片记录失败")
			return
		}
		if idx != expectedIdx {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusBadRequest, "MISSING_CHUNKS", "仍有分片缺失，请继续上传")
			return
		}
		chunkHashes = append(chunkHashes, ch)
		expectedIdx++
	}
	_ = rows.Close()

	if len(chunkHashes) != totalChunks {
		middleware.WriteError(w, http.StatusBadRequest, "MISSING_CHUNKS", "分片尚未全部上传完成")
		return
	}

	_, _ = a.DB.Exec(`UPDATE upload_sessions SET status = 'completing', updated_at = ? WHERE id = ?`, time.Now().Unix(), uploadID)

	fileID := uuid.NewString()
	storageKey := storage.BuildStorageKey(fileID)
	shaHex, integrityStatus, err := a.Storage.FinalizeUpload(tmpRel, storageKey, sizeBytes, chunkHashes)
	if err != nil {
		_, _ = a.DB.Exec(`UPDATE upload_sessions SET status = 'uploading' WHERE id = ?`, uploadID)
		middleware.WriteError(w, http.StatusInternalServerError, "FINALIZE_FAILED", "文件完结落盘失败: "+err.Error())
		return
	}

	mimeType := mime.TypeByExtension(filepath.Ext(origName))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	var subIDPtr *int64
	var subArg any
	if subNull.Valid {
		v := subNull.Int64
		subIDPtr = &v
		subArg = v
	}

	now := time.Now().Unix()
	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	finalName, err := resolveUniqueFilename(tx, folderID, subIDPtr, origName)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "生成唯一文件名失败")
		return
	}

	if _, err := tx.Exec(`
		INSERT INTO files (id, folder_id, subfolder_id, original_name, storage_key, size_bytes, mime_type, sha256, integrity_status, uploaded_by, uploaded_by_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, fileID, folderID, subArg, finalName, storageKey, sizeBytes, mimeType, shaHex, integrityStatus, u.ID, u.Username, now); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "保存文件元数据失败")
		return
	}
	if _, err := tx.Exec(`UPDATE upload_sessions SET status = 'completed', original_name = ?, updated_at = ? WHERE id = ?`, finalName, now, uploadID); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新会话状态失败")
		return
	}
	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "提交事务失败")
		return
	}

	if integrityStatus == "verified_chunks" {
		a.Storage.VerifyFullFileAsync(a.DB, fileID, storageKey)
	}

	var folderName, folderVis string
	_ = a.DB.QueryRow(`SELECT name, visibility FROM folders WHERE id = ?`, folderID).Scan(&folderName, &folderVis)
	subPath := a.buildSubfolderPathString(subIDPtr)
	itemPath := joinLocationPath(folderName, subPath)
	if batchID != "" {
		auth.RecordBatchUploadAudit(a.DB, u.ID, u.Username, batchID, batchLabel, folderName, finalName, itemPath, sizeBytes, clientIP(r))
	} else {
		auth.RecordAudit(a.DB, &u.ID, u.Username, "upload_complete", "file", fileID, finalName, folderName, clientIP(r), "success")
	}

	middleware.WriteJSON(w, http.StatusCreated, FileView{
		ID:               fileID,
		FolderID:         folderID,
		SubfolderID:      subIDPtr,
		SubfolderPath:    subPath,
		FolderName:       folderName,
		FolderVisibility: folderVis,
		OriginalName:     finalName,
		SizeBytes:        sizeBytes,
		MimeType:         mimeType,
		SHA256:           shaHex,
		IntegrityStatus:  integrityStatus,
		UploadedByName:   u.Username,
		CreatedAt:        now,
		CanDownload:      true,
		CanDelete:        true,
	})
}

// CancelUpload aborts an incomplete upload session and removes its temp file.
func (a *App) CancelUpload(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	uploadID := r.PathValue("id")

	unlock := a.Storage.LockUpload(uploadID)
	defer unlock()

	var ownerID int64
	var tmpRel, status string
	err := a.DB.QueryRow(`SELECT user_id, temp_path, status FROM upload_sessions WHERE id = ?`, uploadID).
		Scan(&ownerID, &tmpRel, &status)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "上传会话不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询会话失败")
		return
	}
	if ownerID != u.ID && !u.IsSuperAdmin() {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权取消该上传会话")
		return
	}
	if status == "completed" {
		middleware.WriteError(w, http.StatusConflict, "ALREADY_COMPLETED", "已完成的任务不可通过取消接口删除")
		return
	}

	a.Storage.RemoveTempFile(tmpRel)
	if _, err := a.DB.Exec(`DELETE FROM upload_sessions WHERE id = ?`, uploadID); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "删除上传会话失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}

func (a *App) fetchUploadedChunks(uploadID string) ([]int, error) {
	rows, err := a.DB.Query(`SELECT chunk_index FROM upload_chunks WHERE upload_id = ? ORDER BY chunk_index ASC`, uploadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chunks := []int{}
	for rows.Next() {
		var idx int
		if err := rows.Scan(&idx); err != nil {
			return nil, err
		}
		chunks = append(chunks, idx)
	}
	return chunks, nil
}
