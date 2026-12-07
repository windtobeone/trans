package handler

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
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

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if len(parts) > 0 {
			return strings.TrimSpace(parts[0])
		}
	}
	if xr := r.Header.Get("X-Real-IP"); xr != "" {
		return strings.TrimSpace(xr)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
