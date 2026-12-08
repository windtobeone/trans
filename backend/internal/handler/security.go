package handler

import (
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"trans/internal/auth"
	"trans/internal/middleware"
	"trans/internal/storage"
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
	ItemCount  int64  `json:"item_count"`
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

const auditLogSelectCols = `
	id, actor_id, actor_name, action, target_type, target_id, target_name, detail, ip_addr, status,
	(SELECT COUNT(*) FROM audit_log_items ai WHERE ai.audit_id = audit_logs.id) AS item_count,
	created_at
`

type auditRowScanner interface {
	Scan(dest ...any) error
}

func scanAuditLog(sc auditRowScanner) (AuditLogView, error) {
	var item AuditLogView
	var actorIDRaw *int64
	if err := sc.Scan(
		&item.ID, &actorIDRaw, &item.ActorName, &item.Action, &item.TargetType,
		&item.TargetID, &item.TargetName, &item.Detail, &item.IPAddr, &item.Status, &item.ItemCount, &item.CreatedAt,
	); err != nil {
		return AuditLogView{}, err
	}
	item.ActorID = actorIDRaw
	return item, nil
}

func buildAuditFilterSQL(q url.Values) (string, []any, string) {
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
	if rawStart := strings.TrimSpace(q.Get("start_time")); rawStart != "" {
		st, err := strconv.ParseInt(rawStart, 10, 64)
		if err != nil {
			return "", nil, "无效的开始时间参数"
		}
		conditions = append(conditions, `created_at >= ?`)
		args = append(args, st)
	}
	if rawEnd := strings.TrimSpace(q.Get("end_time")); rawEnd != "" {
		et, err := strconv.ParseInt(rawEnd, 10, 64)
		if err != nil {
			return "", nil, "无效的结束时间参数"
		}
		conditions = append(conditions, `created_at <= ?`)
		args = append(args, et)
	}
	if kw := strings.TrimSpace(q.Get("q")); kw != "" {
		escaped := escapeLike(kw)
		conditions = append(conditions, `(
			LOWER(actor_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(target_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(ip_addr) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(detail) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			EXISTS (
				SELECT 1 FROM audit_log_items ai
				WHERE ai.audit_id = audit_logs.id AND (
					LOWER(ai.item_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
					LOWER(ai.item_path) LIKE '%' || LOWER(?) || '%' ESCAPE '\'
				)
			)
		)`)
		args = append(args, escaped, escaped, escaped, escaped, escaped, escaped)
	}

	if len(conditions) == 0 {
		return "", args, ""
	}
	return "WHERE " + strings.Join(conditions, " AND "), args, ""
}

func buildAuditItemsFilterSQL(auditID int64, q url.Values) (string, []any) {
	conditions := []string{`audit_id = ?`}
	args := []any{auditID}
	if kw := strings.TrimSpace(q.Get("q")); kw != "" {
		escaped := escapeLike(kw)
		conditions = append(conditions, `(
			LOWER(item_name) LIKE '%' || LOWER(?) || '%' ESCAPE '\' OR
			LOWER(item_path) LIKE '%' || LOWER(?) || '%' ESCAPE '\'
		)`)
		args = append(args, escaped, escaped)
	}
	return "WHERE " + strings.Join(conditions, " AND "), args
}

// ListAuditLogs queries paginated audit logs with keyword, action, status, and time range filters.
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

	whereClause, args, badTimeErr := buildAuditFilterSQL(q)
	if badTimeErr != "" {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_TIME", badTimeErr)
		return
	}

	var total int64
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM audit_logs `+whereClause, args...).Scan(&total); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "统计审计日志失败")
		return
	}

	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := a.DB.Query(`
		SELECT `+auditLogSelectCols+`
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
		item, err := scanAuditLog(rows)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取审计日志失败")
			return
		}
		items = append(items, item)
	}

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// ExportAuditLogs streams filtered audit logs as a UTF-8 BOM CSV file (up to 10,000 rows).
func (a *App) ExportAuditLogs(w http.ResponseWriter, r *http.Request) {
	whereClause, args, badTimeErr := buildAuditFilterSQL(r.URL.Query())
	if badTimeErr != "" {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_TIME", badTimeErr)
		return
	}

	rows, err := a.DB.Query(`
		SELECT `+auditLogSelectCols+`
		FROM audit_logs
		`+whereClause+`
		ORDER BY created_at DESC, id DESC
		LIMIT 10000
	`, args...)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "导出审计日志失败")
		return
	}
	defer rows.Close()

	filename := fmt.Sprintf("trans-audit-logs-%s.csv", time.Now().Format("20060102-150405"))
	writeCSVResponse(w, filename, []string{"ID", "时间", "操作人", "操作类型", "操作对象", "结果", "来源IP", "明细数", "备注"}, func(cw *csv.Writer) error {
		for rows.Next() {
			item, err := scanAuditLog(rows)
			if err != nil {
				return err
			}
			_ = cw.Write([]string{
				strconv.FormatInt(item.ID, 10),
				time.Unix(item.CreatedAt, 0).Format("2006-01-02 15:04:05"),
				safeCSVCell(item.ActorName),
				safeCSVCell(auditActionLabel(item.Action)),
				safeCSVCell(item.TargetName),
				auditStatusLabel(item.Status),
				safeCSVCell(item.IPAddr),
				strconv.FormatInt(item.ItemCount, 10),
				safeCSVCell(item.Detail),
			})
		}
		return rows.Err()
	})
}

// ListAuditLogItems returns paginated batch file/subfolder items attached to a specific audit log entry.
func (a *App) ListAuditLogItems(w http.ResponseWriter, r *http.Request) {
	auditID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || auditID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的日志 ID")
		return
	}

	audit, err := scanAuditLog(a.DB.QueryRow(`SELECT `+auditLogSelectCols+` FROM audit_logs WHERE id = ?`, auditID))
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "审计日志不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询审计日志失败")
		return
	}

	q := r.URL.Query()
	page := 1
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 0 {
		page = p
	}
	pageSize := 50
	if ps, err := strconv.Atoi(q.Get("page_size")); err == nil && ps > 0 {
		if ps > 200 {
			ps = 200
		}
		pageSize = ps
	}

	whereClause, args := buildAuditItemsFilterSQL(auditID, q)

	var total int64
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM audit_log_items `+whereClause, args...).Scan(&total); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "统计明细条目失败")
		return
	}

	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := a.DB.Query(`
		SELECT id, item_type, item_name, item_path, size_bytes
		FROM audit_log_items
		`+whereClause+`
		ORDER BY id ASC
		LIMIT ? OFFSET ?
	`, listArgs...)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询审计明细失败")
		return
	}
	defer rows.Close()

	items := []auth.AuditLogItem{}
	for rows.Next() {
		var it auth.AuditLogItem
		if err := rows.Scan(&it.ID, &it.ItemType, &it.ItemName, &it.ItemPath, &it.SizeBytes); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取审计明细失败")
			return
		}
		items = append(items, it)
	}

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"audit":     audit,
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// ExportAuditLogItems streams filtered batch items for a given audit log entry as a UTF-8 BOM CSV file.
func (a *App) ExportAuditLogItems(w http.ResponseWriter, r *http.Request) {
	auditID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || auditID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的日志 ID")
		return
	}

	var exists int
	if err := a.DB.QueryRow(`SELECT 1 FROM audit_logs WHERE id = ?`, auditID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "审计日志不存在")
		return
	} else if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询审计日志失败")
		return
	}

	whereClause, args := buildAuditItemsFilterSQL(auditID, r.URL.Query())
	rows, err := a.DB.Query(`
		SELECT item_type, item_name, item_path, size_bytes
		FROM audit_log_items
		`+whereClause+`
		ORDER BY id ASC
		LIMIT 50000
	`, args...)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "导出审计明细失败")
		return
	}
	defer rows.Close()

	filename := fmt.Sprintf("trans-audit-%d-items-%s.csv", auditID, time.Now().Format("20060102-150405"))
	writeCSVResponse(w, filename, []string{"类型", "名称", "目录/路径", "大小(字节)", "可读大小"}, func(cw *csv.Writer) error {
		for rows.Next() {
			var itype, name, path string
			var sz int64
			if err := rows.Scan(&itype, &name, &path, &sz); err != nil {
				return err
			}
			typeLabel := "文件"
			sizeStr := auth.FormatHumanBytes(sz)
			if itype == "subfolder" {
				typeLabel = "子目录"
				sizeStr = "-"
			}
			_ = cw.Write([]string{
				typeLabel,
				safeCSVCell(name),
				safeCSVCell(path),
				strconv.FormatInt(sz, 10),
				sizeStr,
			})
		}
		return rows.Err()
	})
}

func writeCSVResponse(w http.ResponseWriter, filename string, header []string, writeRows func(*csv.Writer) error) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", storage.ContentDisposition(filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	_ = writeRows(cw)
	cw.Flush()
}

func safeCSVCell(v string) string {
	if v == "" {
		return ""
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

var auditActionLabels = map[string]string{
	"login_success":          "登录成功",
	"login_failed":           "登录失败",
	"login_blocked":          "防爆破拦截",
	"logout":                 "退出登录",
	"password_changed":       "修改密码",
	"upload_complete":        "上传完成",
	"upload_batch":           "批量/文件夹上传",
	"file_download":          "下载文件",
	"batch_download":         "打包下载",
	"file_update":            "编辑/移动文件",
	"file_delete":            "删除文件",
	"batch_delete":           "批量删除",
	"batch_move":             "批量移动",
	"folder_create":          "创建目录空间",
	"folder_update":          "修改目录空间",
	"folder_delete":          "删除目录空间",
	"subfolder_create":       "创建子文件夹",
	"subfolder_update":       "修改/移动子文件夹",
	"subfolder_delete":       "删除子文件夹",
	"user_create":            "新建用户",
	"user_update":            "编辑用户",
	"user_delete":            "删除用户",
	"security_policy_update": "修改安全策略",
	"security_unlock":        "防爆破解锁",
}

func auditActionLabel(action string) string {
	if label, ok := auditActionLabels[action]; ok {
		return label
	}
	return action
}

func auditStatusLabel(status string) string {
	switch status {
	case "success":
		return "成功"
	case "blocked":
		return "已拦截"
	default:
		return "失败"
	}
}

