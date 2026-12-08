package handler

import (
	"errors"
	"fmt"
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

	if allowed, retryAfter, blockedKind := auth.CheckLoginAllowed(a.DB, ip, req.Username); !allowed {
		mins := (retryAfter + 59) / 60
		if mins < 1 {
			mins = 1
		}
		target := ip
		if blockedKind == "account" {
			target = req.Username
		}
		auth.RecordAudit(a.DB, nil, req.Username, "login_blocked", "auth", blockedKind, target, fmt.Sprintf("retry_after=%ds", retryAfter), ip, "blocked")
		middleware.WriteError(w, http.StatusTooManyRequests, "RATE_LIMITED", fmt.Sprintf("登录失败次数过多，已触发防爆破保护，请 %d 分钟后再试", mins))
		return
	}

	user, err := auth.VerifyCredentials(a.DB, req.Username, req.Password)
	if err != nil {
		bfPolicy := auth.LoadBruteForcePolicy(a.DB)
		if errors.Is(err, auth.ErrInvalidCredentials) {
			auth.RecordLoginFailure(a.DB, ip, req.Username, bfPolicy)
			auth.RecordAudit(a.DB, nil, req.Username, "login_failed", "auth", "", req.Username, "用户名或密码错误", ip, "failed")
			time.Sleep(250 * time.Millisecond)
			middleware.WriteError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "用户名或密码错误")
			return
		}
		if errors.Is(err, auth.ErrUserDisabled) {
			auth.RecordLoginFailure(a.DB, ip, req.Username, bfPolicy)
			auth.RecordAudit(a.DB, nil, req.Username, "login_failed", "auth", "", req.Username, "账号已被禁用", ip, "failed")
			time.Sleep(250 * time.Millisecond)
			middleware.WriteError(w, http.StatusForbidden, "ACCOUNT_DISABLED", "该账号已被禁用，请联系超级管理员")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "登录验证失败")
		return
	}

	auth.ClearLoginFailures(a.DB, ip, req.Username)
	ttl := time.Duration(a.Cfg.SessionExpiryHours) * time.Hour
	token, expires, err := auth.CreateSession(a.DB, user.ID, ttl, ip, r.UserAgent())
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "创建会话失败")
		return
	}

	auth.SetSessionCookie(w, r, token, expires)
	auth.RecordAudit(a.DB, &user.ID, user.Username, "login_success", "auth", strconv64(user.ID), user.Username, "", ip, "success")
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"user": user,
	})
}

// Logout terminates the current session and clears the session cookie.
func (a *App) Logout(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && cookie.Value != "" {
		_ = auth.DeleteSession(a.DB, cookie.Value)
	}
	if u != nil {
		auth.RecordAudit(a.DB, &u.ID, u.Username, "logout", "auth", strconv64(u.ID), u.Username, "", clientIP(r), "success")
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
	policy := auth.LoadPasswordPolicy(a.DB)
	if err := auth.ValidatePassword(req.NewPassword, u.Username, policy); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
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
	// Invalidate other sessions while keeping the current session alive.
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && cookie.Value != "" {
		_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, u.ID, cookie.Value)
	}
	auth.RecordAudit(a.DB, &u.ID, u.Username, "password_changed", "user", strconv64(u.ID), u.Username, "", clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
}

func strconv64(v int64) string {
	return fmt.Sprintf("%d", v)
}
