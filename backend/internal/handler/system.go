package handler

import (
	"net/http"
	"os"
	"time"

	"trans/internal/middleware"
	"trans/internal/storage"
)

type gcReq struct {
	AllStale bool `json:"all_stale"`
}

// Health returns public service status and upload parameters.
func (a *App) Health(w http.ResponseWriter, r *http.Request) {
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"status":              "ok",
		"https_mode":          a.Cfg.TLSMode,
		"max_file_size_bytes": a.Cfg.MaxFileSizeBytes,
		"chunk_size_bytes":    a.Cfg.ChunkSizeBytes,
	})
}

// AdminStorage reports disk capacity and temp chunk usage (super_admin only).
func (a *App) AdminStorage(w http.ResponseWriter, r *http.Request) {
	total, avail, used, err := a.Storage.DiskStats()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "STATFS_ERROR", "读取磁盘空间失败")
		return
	}

	var completedBytes int64
	_ = a.DB.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM files`).Scan(&completedBytes)

	var activeCount, expiredCount int
	now := time.Now().Unix()
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM upload_sessions WHERE status = 'uploading' AND expires_at > ?`, now).Scan(&activeCount)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM upload_sessions WHERE status IN ('uploading', 'expired') AND expires_at <= ?`, now).Scan(&expiredCount)

	var tempBytes int64
	if entries, err := os.ReadDir(a.Cfg.TmpDir()); err == nil {
		for _, ent := range entries {
			if info, err := ent.Info(); err == nil && !ent.IsDir() {
				tempBytes += info.Size()
			}
		}
	}

	middleware.WriteJSON(w, http.StatusOK, storage.DiskUsage{
		TotalBytes:          total,
		UsedBytes:           used,
		AvailableBytes:      avail,
		MinFreeBytes:        a.Cfg.MinFreeSpaceBytes,
		CompletedFilesBytes: completedBytes,
		TempChunksBytes:     tempBytes,
		ActiveUploadsCount:  activeCount,
		ExpiredUploadsCount: expiredCount,
	})
}

// AdminGC runs garbage collection on expired or stale incomplete upload chunks.
func (a *App) AdminGC(w http.ResponseWriter, r *http.Request) {
	var req gcReq
	if r.Body != nil && r.ContentLength > 0 {
		_ = decodeJSON(r, &req)
	}
	cleaned, freed, err := a.Storage.CleanupExpiredUploads(a.DB, req.AllStale)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "GC_ERROR", "清理过期分片失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"cleaned_sessions": cleaned,
		"freed_bytes":      freed,
	})
}
