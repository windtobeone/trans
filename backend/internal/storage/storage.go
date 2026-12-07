package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"trans/internal/config"
)

var (
	ErrInsufficientDiskSpace = errors.New("insufficient disk space above safety threshold")
	ErrChecksumMismatch      = errors.New("chunk checksum mismatch")
	ErrChunkSizeMismatch     = errors.New("chunk size mismatch")
)

// DiskUsage holds filesystem capacity and storage breakdown.
type DiskUsage struct {
	TotalBytes          uint64 `json:"total_bytes"`
	UsedBytes           uint64 `json:"used_bytes"`
	AvailableBytes      uint64 `json:"available_bytes"`
	MinFreeBytes        int64  `json:"min_free_bytes"`
	CompletedFilesBytes int64  `json:"completed_files_bytes"`
	TempChunksBytes     int64  `json:"temp_chunks_bytes"`
	ActiveUploadsCount  int    `json:"active_uploads_count"`
	ExpiredUploadsCount int    `json:"expired_uploads_count"`
}

// Engine manages power-loss-resilient chunked storage and atomic finalization.
type Engine struct {
	cfg   config.Config
	locks sync.Map // map[string]*sync.Mutex keyed by uploadID
}

// NewEngine constructs a storage Engine.
func NewEngine(cfg config.Config) *Engine {
	return &Engine{cfg: cfg}
}

// LockUpload acquires a per-upload mutex for completion/cancellation serialization.
func (e *Engine) LockUpload(uploadID string) func() {
	val, _ := e.locks.LoadOrStore(uploadID, &sync.Mutex{})
	mu := val.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// DiskStats reads filesystem usage via statfs.
func (e *Engine) DiskStats() (total uint64, avail uint64, used uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(e.cfg.DataDir, &st); err != nil {
		return 0, 0, 0, err
	}
	bsize := uint64(st.Bsize)
	total = st.Blocks * bsize
	avail = st.Bavail * bsize
	if total >= st.Bfree*bsize {
		used = total - st.Bfree*bsize
	}
	return total, avail, used, nil
}

// CheckAvailableSpace ensures the target filesystem retains at least MinFreeSpaceBytes
// after accommodating neededBytes.
func (e *Engine) CheckAvailableSpace(neededBytes int64) error {
	_, avail, _, err := e.DiskStats()
	if err != nil {
		return err
	}
	minFree := uint64(e.cfg.MinFreeSpaceBytes)
	if avail <= minFree {
		return ErrInsufficientDiskSpace
	}
	usable := avail - minFree
	if neededBytes > 0 && uint64(neededBytes) > usable {
		return ErrInsufficientDiskSpace
	}
	return nil
}

// TmpFullPath resolves a relative temp path inside TmpDir safely.
func (e *Engine) TmpFullPath(rel string) string {
	return filepath.Join(e.cfg.TmpDir(), filepath.Base(rel))
}

// FileFullPath resolves a storage key inside FilesDir safely.
func (e *Engine) FileFullPath(storageKey string) string {
	clean := filepath.Clean(strings.TrimLeft(storageKey, "/\\"))
	return filepath.Join(e.cfg.FilesDir(), clean)
}

// WriteChunk verifies the chunk byte length and SHA-256, writes at offset via pwrite,
// and flushes to disk with fsync before returning.
func (e *Engine) WriteChunk(tmpRelPath string, offset int64, body io.Reader, expectedSize int64, expectedSHA256 string) (string, error) {
	if expectedSize <= 0 {
		return "", ErrChunkSizeMismatch
	}
	data, err := io.ReadAll(io.LimitReader(body, expectedSize+1))
	if err != nil {
		return "", fmt.Errorf("read chunk: %w", err)
	}
	if int64(len(data)) != expectedSize {
		return "", fmt.Errorf("%w: got %d bytes, expected %d", ErrChunkSizeMismatch, len(data), expectedSize)
	}

	sum := sha256.Sum256(data)
	actualHex := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actualHex, strings.TrimSpace(expectedSHA256)) {
		return "", ErrChecksumMismatch
	}

	fullPath := e.TmpFullPath(tmpRelPath)
	f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return "", fmt.Errorf("open temp file: %w", err)
	}
	defer f.Close()

	if _, err := f.WriteAt(data, offset); err != nil {
		return "", fmt.Errorf("write chunk at offset %d: %w", offset, err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("fsync temp file: %w", err)
	}
	return actualHex, nil
}

// FinalizeUpload verifies file size, flushes, computes integrity hash (full SHA-256 for
// files <= 256 MiB, chunk-manifest SHA-256 immediately for larger files), and atomically
// renames the temp file into FilesDir.
func (e *Engine) FinalizeUpload(tmpRelPath, storageKey string, expectedSize int64, chunkHashes []string) (shaHex string, integrityStatus string, err error) {
	tmpFull := e.TmpFullPath(tmpRelPath)
	f, err := os.OpenFile(tmpFull, os.O_RDONLY, 0)
	if err != nil {
		return "", "", fmt.Errorf("open temp file for finalize: %w", err)
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return "", "", fmt.Errorf("stat temp file: %w", statErr)
	}
	if info.Size() != expectedSize {
		_ = f.Close()
		return "", "", fmt.Errorf("final file size %d != expected %d", info.Size(), expectedSize)
	}

	const syncHashLimit int64 = 256 * 1024 * 1024
	if expectedSize <= syncHashLimit {
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			_ = f.Close()
			return "", "", fmt.Errorf("hash full file: %w", err)
		}
		shaHex = hex.EncodeToString(h.Sum(nil))
		integrityStatus = "verified_full"
	} else {
		h := sha256.New()
		for _, ch := range chunkHashes {
			_, _ = io.WriteString(h, ch)
		}
		shaHex = hex.EncodeToString(h.Sum(nil))
		integrityStatus = "verified_chunks"
	}
	_ = f.Sync()
	_ = f.Close()

	finalFull := e.FileFullPath(storageKey)
	if err := os.MkdirAll(filepath.Dir(finalFull), 0o750); err != nil {
		return "", "", fmt.Errorf("mkdir final dir: %w", err)
	}
	if err := os.Rename(tmpFull, finalFull); err != nil {
		return "", "", fmt.Errorf("atomic rename: %w", err)
	}
	return shaHex, integrityStatus, nil
}

// VerifyFullFileAsync computes the full SHA-256 of a large completed file in the background
// and updates its metadata record once finished.
func (e *Engine) VerifyFullFileAsync(conn *sql.DB, fileID, storageKey string) {
	go func() {
		fullPath := e.FileFullPath(storageKey)
		f, err := os.Open(fullPath)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		fullHex := hex.EncodeToString(h.Sum(nil))
		_, _ = conn.Exec(
			`UPDATE files SET sha256 = ?, integrity_status = 'verified_full' WHERE id = ?`,
			fullHex, fileID,
		)
	}()
}

// RemoveTempFile removes a temporary upload file if it exists.
func (e *Engine) RemoveTempFile(tmpRelPath string) {
	if tmpRelPath == "" {
		return
	}
	_ = os.Remove(e.TmpFullPath(tmpRelPath))
}

// RemoveFinalFile removes a completed physical file if it exists.
func (e *Engine) RemoveFinalFile(storageKey string) {
	if storageKey == "" {
		return
	}
	_ = os.Remove(e.FileFullPath(storageKey))
}

// CleanupExpiredUploads deletes expired upload sessions and their temp files.
func (e *Engine) CleanupExpiredUploads(conn *sql.DB, forceAllStale bool) (int, int64, error) {
	now := time.Now().Unix()
	query := `SELECT id, temp_path FROM upload_sessions WHERE status IN ('uploading', 'expired') AND expires_at <= ?`
	args := []any{now}
	if forceAllStale {
		// Also include sessions untouched for more than 24h when admin triggers forced GC.
		query = `SELECT id, temp_path FROM upload_sessions WHERE status IN ('uploading', 'expired') AND (expires_at <= ? OR updated_at <= ?)`
		args = append(args, now-24*3600)
	}

	rows, err := conn.Query(query, args...)
	if err != nil {
		return 0, 0, err
	}
	type staleItem struct {
		id      string
		tmpPath string
	}
	var items []staleItem
	for rows.Next() {
		var it staleItem
		if err := rows.Scan(&it.id, &it.tmpPath); err == nil {
			items = append(items, it)
		}
	}
	_ = rows.Close()

	var freed int64
	cleaned := 0
	for _, it := range items {
		unlock := e.LockUpload(it.id)
		if info, err := os.Stat(e.TmpFullPath(it.tmpPath)); err == nil {
			freed += info.Size()
		}
		e.RemoveTempFile(it.tmpPath)
		if _, err := conn.Exec(`DELETE FROM upload_sessions WHERE id = ?`, it.id); err == nil {
			cleaned++
		}
		unlock()
	}
	return cleaned, freed, nil
}

// BuildStorageKey constructs a sharded relative key like "ab/<uuid>.bin".
func BuildStorageKey(fileID string) string {
	prefix := "00"
	if len(fileID) >= 2 {
		prefix = fileID[:2]
	}
	return filepath.ToSlash(filepath.Join(prefix, fileID+".bin"))
}

// SanitizeFilename strips control characters and directory traversal segments while keeping
// readable Unicode filenames intact.
func SanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\x00", "")
	name = strings.ReplaceAll(name, "\r", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.ReplaceAll(name, "\\", "/")
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." {
		return "unnamed.bin"
	}
	return base
}

// ContentDisposition builds an RFC 5987 attachment Content-Disposition header value.
func ContentDisposition(filename string) string {
	safe := SanitizeFilename(filename)
	var ascii strings.Builder
	for i := 0; i < len(safe); i++ {
		c := safe[i]
		if c >= 32 && c < 127 && c != '"' && c != '\\' {
			ascii.WriteByte(c)
		} else if c >= 128 {
			ascii.WriteByte('_')
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "download.bin"
	}
	encoded := url.PathEscape(safe)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fallback, encoded)
}
