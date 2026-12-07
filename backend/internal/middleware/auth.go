package middleware

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"trans/internal/auth"
)

type ctxKey int

const userCtxKey ctxKey = 1

// UserFromContext extracts the authenticated user (nil if anonymous guest).
func UserFromContext(ctx context.Context) *auth.User {
	u, _ := ctx.Value(userCtxKey).(*auth.User)
	return u
}

// SecurityHeaders attaches strict anti-XSS/anti-sniffing response headers.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; worker-src 'self' blob:; connect-src 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

// Authenticate resolves the session cookie if present and attaches the user to context.
func Authenticate(conn *sql.DB, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(auth.SessionCookieName)
		if err == nil && cookie.Value != "" {
			if user, err := auth.GetSessionUser(conn, cookie.Value); err == nil && user != nil {
				r = r.WithContext(context.WithValue(r.Context(), userCtxKey, user))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAuth rejects unauthenticated requests with 401.
func RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if UserFromContext(r.Context()) == nil {
			WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "请先登录后再执行此操作")
			return
		}
		next(w, r)
	}
}

// RequireAdmin rejects non-super_admin requests with 403/401.
func RequireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := UserFromContext(r.Context())
		if u == nil {
			WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "请先登录超级管理员账号")
			return
		}
		if !u.IsSuperAdmin() {
			WriteError(w, http.StatusForbidden, "FORBIDDEN", "需要超级管理员权限")
			return
		}
		next(w, r)
	}
}

// WriteJSON writes a standard {"data": ...} JSON response.
func WriteJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// WriteError writes a standard {"error": {"code": ..., "message": ...}} JSON response.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}
