package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"trans/internal/auth"
	"trans/internal/middleware"
)

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type changePasswordReq struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// Login authenticates a user and issues an HttpOnly session cookie.
func (a *App) Login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !a.Limiter.Allow(ip) {
		middleware.WriteError(w, http.StatusTooManyRequests, "RATE_LIMITED", "登录失败次数过多，请 5 分钟后再试")
		return
	}

	var req loginReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		middleware.WriteError(w, http.StatusBadRequest, "MISSING_FIELDS", "用户名和密码不能为空")
		return
	}

	user, err := auth.VerifyCredentials(a.DB, req.Username, req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			a.Limiter.RecordFailure(ip)
			middleware.WriteError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "用户名或密码错误")
			return
		}
		if errors.Is(err, auth.ErrUserDisabled) {
			middleware.WriteError(w, http.StatusForbidden, "ACCOUNT_DISABLED", "该账号已被禁用，请联系超级管理员")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "登录验证失败")
		return
	}

	a.Limiter.Clear(ip)
	ttl := time.Duration(a.Cfg.SessionExpiryHours) * time.Hour
	token, expires, err := auth.CreateSession(a.DB, user.ID, ttl, ip, r.UserAgent())
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "创建会话失败")
		return
	}

	auth.SetSessionCookie(w, r, token, expires)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"user": user,
	})
}

// Logout terminates the current session and clears the session cookie.
func (a *App) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && cookie.Value != "" {
		_ = auth.DeleteSession(a.DB, cookie.Value)
	}
	auth.ClearSessionCookie(w, r)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"logged_out": true})
}

// Me returns the current authentication state.
func (a *App) Me(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	if u == nil {
		middleware.WriteJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"user":          nil,
		})
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          u,
	})
}

// ChangePassword allows a logged-in user to update their own password.
func (a *App) ChangePassword(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req changePasswordReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if len(req.NewPassword) < 6 {
		middleware.WriteError(w, http.StatusBadRequest, "WEAK_PASSWORD", "新密码长度至少为 6 位")
		return
	}

	if _, err := auth.VerifyCredentials(a.DB, u.Username, req.OldPassword); err != nil {
		middleware.WriteError(w, http.StatusUnauthorized, "INVALID_PASSWORD", "原密码错误")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "密码加密失败")
		return
	}
	if _, err := a.DB.Exec(`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, time.Now().Unix(), u.ID); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "更新密码失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
}
