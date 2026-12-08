package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"trans/internal/auth"
	"trans/internal/middleware"
)

// AuditLogView represents one recorded security/operation audit log entry.
type AuditLogView struct {
	ID         int64  `json:"id"`
	ActorID    *int64 `json:"actor_id"`
	ActorName  string `json:"actor_name"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	TargetName string `json:"target_name"`
	Detail     string `json:"detail"`
	IPAddr     string `json:"ip_addr"`
	Status     string `json:"status"`
	CreatedAt  int64  `json:"created_at"`
}

type updateSecurityPolicyReq struct {
	PasswordPolicy   *auth.PasswordPolicy   `json:"password_policy"`
	BruteForcePolicy *auth.BruteForcePolicy `json:"brute_force_policy"`
}

type unlockSecurityReq struct {
	Kind      string `json:"kind"`
	TargetKey string `json:"target_key"`
	UnlockAll bool   `json:"unlock_all"`
}

// GetPasswordPolicy exposes current password complexity rules for UI validation hints.
func (a *App) GetPasswordPolicy(w http.ResponseWriter, r *http.Request) {
	middleware.WriteJSON(w, http.StatusOK, auth.LoadPasswordPolicy(a.DB))
}

// GetAdminSecurity returns password policy, anti-brute-force config, and active failure/lock records.
func (a *App) GetAdminSecurity(w http.ResponseWriter, r *http.Request) {
	attempts, err := auth.ListLoginAttempts(a.DB)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询登录防爆破记录失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"password_policy":    auth.LoadPasswordPolicy(a.DB),
		"brute_force_policy": auth.LoadBruteForcePolicy(a.DB),
		"attempts":           attempts,
	})
}

// UpdateSecurityPolicy updates dynamic password complexity and brute-force settings (super_admin only).
func (a *App) UpdateSecurityPolicy(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req updateSecurityPolicyReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.PasswordPolicy == nil && req.BruteForcePolicy == nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请提供需要更新的安全策略")
		return
	}

	if req.PasswordPolicy != nil {
		if err := auth.SavePasswordPolicy(a.DB, *req.PasswordPolicy); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "保存密码复杂度策略失败")
			return
		}
	}
	if req.BruteForcePolicy != nil {
		if err := auth.SaveBruteForcePolicy(a.DB, *req.BruteForcePolicy); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "保存防爆破策略失败")
			return
		}
	}

	pwPol := auth.LoadPasswordPolicy(a.DB)
	bfPol := auth.LoadBruteForcePolicy(a.DB)
	detail := fmt.Sprintf("min_len=%d ip_max=%d acct_max=%d lock_min=%d", pwPol.MinLength, bfPol.IPMaxFailures, bfPol.AccountMaxFailures, bfPol.LockMinutes)
	auth.RecordAudit(a.DB, &u.ID, u.Username, "security_policy_update", "security", "", "安全策略", detail, clientIP(r), "success")

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"password_policy":    pwPol,
		"brute_force_policy": bfPol,
	})
}

// UnlockSecurity clears one specific or all brute-force lockout records (super_admin only).
func (a *App) UnlockSecurity(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req unlockSecurityReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}

	var cleared int64
	var err error
	targetLabel := "全部锁定记录"
	if req.UnlockAll {
		cleared, err = auth.UnlockLoginAttempts(a.DB, "", "")
	} else {
		kind := strings.TrimSpace(req.Kind)
		key := strings.TrimSpace(req.TargetKey)
		if (kind != "ip" && kind != "account") || key == "" {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_REQUEST", "请指定有效的解锁类型与目标")
			return
		}
		targetLabel = kind + ":" + key
		cleared, err = auth.UnlockLoginAttempts(a.DB, kind, key)
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "解锁失败")
		return
	}

	auth.RecordAudit(a.DB, &u.ID, u.Username, "security_unlock", "security", "", targetLabel, fmt.Sprintf("cleared=%d", cleared), clientIP(r), "success")
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"cleared": cleared,
	})
}

// ListAuditLogs queries paginated audit logs with keyword, action, and status filters.
func (a *App) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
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

	if action := strings.TrimSpace(q.Get("action")); action != "" {
		conditions = append(conditions, `action = ?`)
		args = append(args, action)
	}
	if status := strings.TrimSpace(q.Get("status")); status != "" {
		conditions = append(conditions, `status = ?`)
		args = append(args, status)
	}
	if kw := strings.TrimSpace(q.Get("q")); kw != "" {
		escaped := escapeLike(kw)
		conditions = append(conditions, `(
			LOWER(actor_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(target_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(ip_addr) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(detail) LIKE '%' || LOWER(?) || '%' ESCAPE '\'
		)`)
		args = append(args, escaped, escaped, escaped, escaped)
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}

	var total int64
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM audit_logs `+whereClause, args...).Scan(&total); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "统计审计日志失败")
		return
	}

	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := a.DB.Query(`
		SELECT id, actor_id, actor_name, action, target_type, target_id, target_name, detail, ip_addr, status, created_at
		FROM audit_logs
		`+whereClause+`
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?
	`, listArgs...)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询审计日志失败")
		return
	}
	defer rows.Close()

	items := []AuditLogView{}
	for rows.Next() {
		var item AuditLogView
		var actorIDRaw *int64
		if err := rows.Scan(
			&item.ID, &actorIDRaw, &item.ActorName, &item.Action, &item.TargetType,
			&item.TargetID, &item.TargetName, &item.Detail, &item.IPAddr, &item.Status, &item.CreatedAt,
		); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取审计日志失败")
			return
		}
		item.ActorID = actorIDRaw
		items = append(items, item)
	}

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

