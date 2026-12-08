package handler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"

	"trans/internal/auth"
	"trans/internal/config"
	"trans/internal/storage"
)

// App bundles shared backend dependencies for HTTP handlers.
type App struct {
	Cfg     config.Config
	DB      *sql.DB
	Storage *storage.Engine
	Limiter *auth.RateLimiter
}

type sqlQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func clientIP(r *http.Request) string {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteHost = r.RemoteAddr
	}
	remoteHost = strings.TrimSpace(remoteHost)
	if isTrustedProxy(remoteHost) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if len(parts) > 0 {
				if ip := net.ParseIP(strings.TrimSpace(parts[0])); ip != nil {
					return ip.String()
				}
			}
		}
		if xr := r.Header.Get("X-Real-IP"); xr != "" {
			if ip := net.ParseIP(strings.TrimSpace(xr)); ip != nil {
				return ip.String()
			}
		}
	}
	if ip := net.ParseIP(remoteHost); ip != nil {
		return ip.String()
	}
	return remoteHost
}

func isTrustedProxy(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func validateFolderSegment(raw string) (string, error) {
	cleaned := strings.ReplaceAll(raw, "\x00", "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", errors.New("文件夹名称不能为空或为保留字")
	}
	if strings.ContainsAny(cleaned, `/\`) {
		return "", errors.New("文件夹名称不能包含路径分隔符")
	}
	if len([]rune(cleaned)) > 100 {
		return "", errors.New("文件夹名称长度不能超过 100 个字符")
	}
	return cleaned, nil
}

func parseRelativeDirSegments(raw string) ([]string, error) {
	norm := strings.ReplaceAll(raw, `\`, `/`)
	norm = strings.Trim(norm, "/")
	if norm == "" {
		return nil, nil
	}
	parts := strings.Split(norm, "/")
	if len(parts) > 20 {
		return nil, errors.New("目录层级过深（最多支持 20 层）")
	}
	segs := make([]string, 0, len(parts))
	for _, p := range parts {
		seg, err := validateFolderSegment(p)
		if err != nil {
			return nil, fmt.Errorf("无效的路径段 %q: %w", p, err)
		}
		segs = append(segs, seg)
	}
	return segs, nil
}

func resolveUniqueFilename(q sqlQuerier, folderID int64, subfolderID *int64, desiredName string) (string, error) {
	checkExists := func(name string) (bool, error) {
		var dummy int
		var err error
		if subfolderID == nil {
			err = q.QueryRow(
				`SELECT 1 FROM files WHERE folder_id = ? AND subfolder_id IS NULL AND LOWER(original_name) = LOWER(?) LIMIT 1`,
				folderID, name,
			).Scan(&dummy)
		} else {
			err = q.QueryRow(
				`SELECT 1 FROM files WHERE folder_id = ? AND subfolder_id = ? AND LOWER(original_name) = LOWER(?) LIMIT 1`,
				folderID, *subfolderID, name,
			).Scan(&dummy)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}

	exists, err := checkExists(desiredName)
	if err != nil {
		return "", err
	}
	if !exists {
		return desiredName, nil
	}

	ext := filepath.Ext(desiredName)
	stem := strings.TrimSuffix(desiredName, ext)
	for i := 1; i <= 10000; i++ {
		candidate := fmt.Sprintf("%s(%d)%s", stem, i, ext)
		exists, err := checkExists(candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", errors.New("同名文件数量过多")
}

func joinLocationPath(folderName, subPath string) string {
	if folderName == "" {
		return subPath
	}
	if subPath == "" {
		return folderName
	}
	return folderName + " / " + subPath
}

// locationResolver caches folder names and subfolder paths within a single request
// so batch operations do not repeat identical path queries for hundreds of items.
type locationResolver struct {
	app         *App
	folderNames map[int64]string
	subPaths    map[int64]string
}

func (a *App) newLocationResolver() *locationResolver {
	return &locationResolver{
		app:         a,
		folderNames: make(map[int64]string),
		subPaths:    make(map[int64]string),
	}
}

func (r *locationResolver) FolderName(folderID int64) string {
	if name, ok := r.folderNames[folderID]; ok {
		return name
	}
	var name string
	_ = r.app.DB.QueryRow(`SELECT name FROM folders WHERE id = ?`, folderID).Scan(&name)
	r.folderNames[folderID] = name
	return name
}

func (r *locationResolver) SubfolderPath(subfolderID *int64) string {
	if subfolderID == nil || *subfolderID <= 0 {
		return ""
	}
	if sp, ok := r.subPaths[*subfolderID]; ok {
		return sp
	}
	sp := r.app.buildSubfolderPathString(subfolderID)
	r.subPaths[*subfolderID] = sp
	return sp
}

func (r *locationResolver) Resolve(folderID int64, subfolderID *int64) string {
	return joinLocationPath(r.FolderName(folderID), r.SubfolderPath(subfolderID))
}
