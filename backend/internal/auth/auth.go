package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

const SessionCookieName = "trans_session"

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUserDisabled       = errors.New("account is disabled")
)

// User represents an authenticated user account.
type User struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	IsActive  bool   `json:"is_active"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// IsSuperAdmin reports whether the user has global administrative privileges.
func (u *User) IsSuperAdmin() bool {
	return u != nil && u.Role == "super_admin"
}

// FolderPerm represents effective folder capabilities for the current actor.
type FolderPerm struct {
	CanDownload bool `json:"can_download"`
	CanUpload   bool `json:"can_upload"`
	CanDelete   bool `json:"can_delete"`
}

// RateLimiter tracks failed login attempts per client IP in a sliding window.
type RateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]int64
	limit    int
	window   int64
}

// NewRateLimiter creates an IP rate limiter.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		attempts: make(map[string][]int64),
		limit:    limit,
		window:   int64(window.Seconds()),
	}
}

// Allow checks whether an IP may attempt login.
func (rl *RateLimiter) Allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now().Unix()
	cutoff := now - rl.window
	list := rl.attempts[ip]
	kept := list[:0]
	for _, ts := range list {
		if ts > cutoff {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(rl.attempts, ip)
		return true
	}
	rl.attempts[ip] = kept
	return len(kept) < rl.limit
}

// RecordFailure records a failed login attempt for ip.
func (rl *RateLimiter) RecordFailure(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now().Unix()
	rl.attempts[ip] = append(rl.attempts[ip], now)
}

// Clear removes recorded failures for ip on successful login.
func (rl *RateLimiter) Clear(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.attempts, ip)
}

// HashPassword hashes a plaintext password with bcrypt.
func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// VerifyCredentials checks username and password and returns the user if valid.
func VerifyCredentials(conn *sql.DB, username, password string) (*User, error) {
	var u User
	var hash string
	var active int
	err := conn.QueryRow(
		`SELECT id, username, password_hash, role, is_active, created_at, updated_at FROM users WHERE username = ?`,
		username,
	).Scan(&u.ID, &u.Username, &hash, &u.Role, &active, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	u.IsActive = active == 1
	if !u.IsActive {
		return nil, ErrUserDisabled
	}
	return &u, nil
}

// CreateSession inserts a new random session token in SQLite.
func CreateSession(conn *sql.DB, userID int64, ttl time.Duration, ipAddr, userAgent string) (string, time.Time, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(b)
	now := time.Now()
	expires := now.Add(ttl)
	_, err := conn.Exec(
		`INSERT INTO sessions (id, user_id, expires_at, created_at, ip_addr, user_agent) VALUES (?, ?, ?, ?, ?, ?)`,
		token, userID, expires.Unix(), now.Unix(), ipAddr, userAgent,
	)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// GetSessionUser resolves an active session token to its active User.
func GetSessionUser(conn *sql.DB, token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	now := time.Now().Unix()
	var u User
	var active int
	err := conn.QueryRow(
		`SELECT u.id, u.username, u.role, u.is_active, u.created_at, u.updated_at
		 FROM sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.id = ? AND s.expires_at > ?`,
		token, now,
	).Scan(&u.ID, &u.Username, &u.Role, &active, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if active != 1 {
		return nil, nil
	}
	u.IsActive = true
	return &u, nil
}

// DeleteSession deletes a session token.
func DeleteSession(conn *sql.DB, token string) error {
	if token == "" {
		return nil
	}
	_, err := conn.Exec(`DELETE FROM sessions WHERE id = ?`, token)
	return err
}

// SetSessionCookie writes the session cookie with secure flags appropriate for the request transport.
func SetSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	isHTTPS := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS,
	})
}

// ClearSessionCookie clears the session cookie.
func ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	isHTTPS := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS,
	})
}

// EffectiveFolderPerm resolves what an actor (nil = anonymous guest) can do in folderID.
// Returns (visible, FolderPerm, error).
func EffectiveFolderPerm(conn *sql.DB, user *User, folderID int64) (bool, FolderPerm, error) {
	var visibility string
	err := conn.QueryRow(`SELECT visibility FROM folders WHERE id = ?`, folderID).Scan(&visibility)
	if errors.Is(err, sql.ErrNoRows) {
		return false, FolderPerm{}, nil
	}
	if err != nil {
		return false, FolderPerm{}, err
	}

	if user != nil && user.IsSuperAdmin() {
		return true, FolderPerm{CanDownload: true, CanUpload: true, CanDelete: true}, nil
	}

	if user == nil {
		if visibility == "public" {
			return true, FolderPerm{CanDownload: true}, nil
		}
		return false, FolderPerm{}, nil
	}

	var dl, ul, del int
	err = conn.QueryRow(
		`SELECT can_download, can_upload, can_delete FROM folder_permissions WHERE user_id = ? AND folder_id = ?`,
		user.ID, folderID,
	).Scan(&dl, &ul, &del)
	if errors.Is(err, sql.ErrNoRows) {
		if visibility == "public" {
			return true, FolderPerm{CanDownload: true}, nil
		}
		return false, FolderPerm{}, nil
	}
	if err != nil {
		return false, FolderPerm{}, err
	}

	perm := FolderPerm{
		CanDownload: dl == 1 || visibility == "public",
		CanUpload:   ul == 1,
		CanDelete:   del == 1,
	}
	if visibility == "private" && !perm.CanDownload && !perm.CanUpload && !perm.CanDelete {
		return false, FolderPerm{}, nil
	}
	return true, perm, nil
}

// PasswordPolicy defines dynamic password complexity rules configured by super_admin.
type PasswordPolicy struct {
	MinLength        int  `json:"min_length"`
	RequireUppercase bool `json:"require_uppercase"`
	RequireLowercase bool `json:"require_lowercase"`
	RequireDigit     bool `json:"require_digit"`
	RequireSpecial   bool `json:"require_special"`
	DisallowUsername bool `json:"disallow_username"`
}

// DefaultPasswordPolicy returns the baseline password policy.
func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{
		MinLength:        6,
		DisallowUsername: false,
	}
}

// Normalize clamps and validates password policy bounds.
func (p PasswordPolicy) Normalize() PasswordPolicy {
	if p.MinLength < 1 {
		p.MinLength = 1
	}
	if p.MinLength > 64 {
		p.MinLength = 64
	}
	return p
}

// LoadPasswordPolicy reads password_policy from system_settings.
func LoadPasswordPolicy(conn *sql.DB) PasswordPolicy {
	p := DefaultPasswordPolicy()
	if conn == nil {
		return p
	}
	var raw string
	if err := conn.QueryRow(`SELECT value FROM system_settings WHERE key = 'password_policy'`).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	return p.Normalize()
}

// SavePasswordPolicy persists password_policy in system_settings.
func SavePasswordPolicy(conn *sql.DB, p PasswordPolicy) error {
	p = p.Normalize()
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = conn.Exec(
		`INSERT INTO system_settings (key, value, updated_at) VALUES ('password_policy', ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), time.Now().Unix(),
	)
	return err
}

// ValidatePassword validates password against policy and optional username.
func ValidatePassword(password, username string, p PasswordPolicy) error {
	p = p.Normalize()
	runes := []rune(password)
	if len(runes) < p.MinLength {
		return fmt.Errorf("密码长度至少为 %d 位", p.MinLength)
	}
	if len(runes) > 128 {
		return errors.New("密码长度不能超过 128 位")
	}
	var hasUpper, hasLower, hasDigit, hasSpecial bool
	for _, r := range runes {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSpecial = true
		}
	}
	if p.RequireUppercase && !hasUpper {
		return errors.New("密码必须包含至少一个大写字母（A-Z）")
	}
	if p.RequireLowercase && !hasLower {
		return errors.New("密码必须包含至少一个小写字母（a-z）")
	}
	if p.RequireDigit && !hasDigit {
		return errors.New("密码必须包含至少一个数字（0-9）")
	}
	if p.RequireSpecial && !hasSpecial {
		return errors.New("密码必须包含至少一个特殊符号（如 !@#$%^&*）")
	}
	if p.DisallowUsername {
		uname := strings.TrimSpace(username)
		if uname != "" && strings.Contains(strings.ToLower(password), strings.ToLower(uname)) {
			return errors.New("密码不能包含用户名")
		}
	}
	return nil
}

// BruteForcePolicy defines dual-dimension login rate-limiting and progressive lock settings.
type BruteForcePolicy struct {
	IPMaxFailures      int `json:"ip_max_failures"`
	AccountMaxFailures int `json:"account_max_failures"`
	WindowMinutes      int `json:"window_minutes"`
	LockMinutes        int `json:"lock_minutes"`
}

// DefaultBruteForcePolicy returns baseline anti-brute-force thresholds.
func DefaultBruteForcePolicy() BruteForcePolicy {
	return BruteForcePolicy{
		IPMaxFailures:      10,
		AccountMaxFailures: 5,
		WindowMinutes:      5,
		LockMinutes:        5,
	}
}

// Normalize clamps brute-force settings into safe ranges.
func (p BruteForcePolicy) Normalize() BruteForcePolicy {
	if p.IPMaxFailures < 3 {
		p.IPMaxFailures = 3
	}
	if p.IPMaxFailures > 100 {
		p.IPMaxFailures = 100
	}
	if p.AccountMaxFailures < 3 {
		p.AccountMaxFailures = 3
	}
	if p.AccountMaxFailures > 50 {
		p.AccountMaxFailures = 50
	}
	if p.WindowMinutes < 1 {
		p.WindowMinutes = 1
	}
	if p.WindowMinutes > 60 {
		p.WindowMinutes = 60
	}
	if p.LockMinutes < 1 {
		p.LockMinutes = 1
	}
	if p.LockMinutes > 60 {
		p.LockMinutes = 60
	}
	return p
}

// LoadBruteForcePolicy reads brute_force_policy from system_settings.
func LoadBruteForcePolicy(conn *sql.DB) BruteForcePolicy {
	p := DefaultBruteForcePolicy()
	if conn == nil {
		return p
	}
	var raw string
	if err := conn.QueryRow(`SELECT value FROM system_settings WHERE key = 'brute_force_policy'`).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	return p.Normalize()
}

// SaveBruteForcePolicy persists brute_force_policy in system_settings.
func SaveBruteForcePolicy(conn *sql.DB, p BruteForcePolicy) error {
	p = p.Normalize()
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = conn.Exec(
		`INSERT INTO system_settings (key, value, updated_at) VALUES ('brute_force_policy', ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), time.Now().Unix(),
	)
	return err
}

// LoginAttemptRecord describes one tracked IP or account failure/lock state.
type LoginAttemptRecord struct {
	Kind        string `json:"kind"`
	TargetKey   string `json:"target_key"`
	FailCount   int    `json:"fail_count"`
	LockLevel   int    `json:"lock_level"`
	FirstFailAt int64  `json:"first_fail_at"`
	LastFailAt  int64  `json:"last_fail_at"`
	LockedUntil int64  `json:"locked_until"`
	LastIP      string `json:"last_ip"`
	IsLocked    bool   `json:"is_locked"`
}

// CheckLoginAllowed checks both IP and account dimensions in persistent storage.
// Returns (allowed, retryAfterSeconds, blockedKind).
func CheckLoginAllowed(conn *sql.DB, ip, username string) (bool, int64, string) {
	if conn == nil {
		return true, 0, ""
	}
	now := time.Now().Unix()
	checks := []struct {
		kind string
		key  string
	}{
		{"ip", strings.TrimSpace(ip)},
		{"account", strings.ToLower(strings.TrimSpace(username))},
	}
	for _, c := range checks {
		if c.key == "" {
			continue
		}
		var lockedUntil int64
		err := conn.QueryRow(
			`SELECT locked_until FROM login_attempts WHERE kind = ? AND target_key = ?`,
			c.kind, c.key,
		).Scan(&lockedUntil)
		if err == nil && lockedUntil > now {
			return false, lockedUntil - now, c.kind
		}
	}
	return true, 0, ""
}

// RecordLoginFailure increments failure counters for both IP and account, applying progressive cooldowns.
func RecordLoginFailure(conn *sql.DB, ip, username string, policy BruteForcePolicy) {
	if conn == nil {
		return
	}
	policy = policy.Normalize()
	now := time.Now().Unix()
	windowSec := int64(policy.WindowMinutes) * 60
	baseLockSec := int64(policy.LockMinutes) * 60

	updateOne := func(kind, key string, threshold int) {
		if key == "" || threshold <= 0 {
			return
		}
		var failCount, lockLevel int
		var firstFailAt, lastFailAt, lockedUntil int64
		err := conn.QueryRow(
			`SELECT fail_count, lock_level, first_fail_at, last_fail_at, locked_until
			 FROM login_attempts WHERE kind = ? AND target_key = ?`,
			kind, key,
		).Scan(&failCount, &lockLevel, &firstFailAt, &lastFailAt, &lockedUntil)

		if errors.Is(err, sql.ErrNoRows) {
			failCount = 1
			lockLevel = 0
			firstFailAt = now
			lockedUntil = 0
		} else if err != nil {
			return
		} else {
			if lockedUntil > 0 && lockedUntil <= now {
				// Lock expired; reset failure count for this cycle while retaining lock_level for escalation.
				failCount = 1
				firstFailAt = now
				lockedUntil = 0
			} else if now-lastFailAt > windowSec*3 && lockedUntil == 0 {
				failCount = 1
				lockLevel = 0
				firstFailAt = now
			} else if now-firstFailAt > windowSec && lockedUntil == 0 {
				failCount = 1
				firstFailAt = now
			} else {
				failCount++
			}
		}

		if failCount >= threshold {
			lockLevel++
			shift := lockLevel - 1
			if shift > 3 {
				shift = 3
			}
			lockSec := baseLockSec * int64(1<<shift)
			if lockSec > 30*60 {
				lockSec = 30 * 60
			}
			lockedUntil = now + lockSec
			failCount = 0
		}

		_, _ = conn.Exec(`
			INSERT INTO login_attempts (kind, target_key, fail_count, lock_level, first_fail_at, last_fail_at, locked_until, last_ip)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(kind, target_key) DO UPDATE SET
				fail_count = excluded.fail_count,
				lock_level = excluded.lock_level,
				first_fail_at = excluded.first_fail_at,
				last_fail_at = excluded.last_fail_at,
				locked_until = excluded.locked_until,
				last_ip = excluded.last_ip
		`, kind, key, failCount, lockLevel, firstFailAt, now, lockedUntil, ip)
	}

	updateOne("ip", strings.TrimSpace(ip), policy.IPMaxFailures)
	updateOne("account", strings.ToLower(strings.TrimSpace(username)), policy.AccountMaxFailures)
}

// ClearLoginFailures clears failure & lock records after a valid login.
func ClearLoginFailures(conn *sql.DB, ip, username string) {
	if conn == nil {
		return
	}
	if cleanIP := strings.TrimSpace(ip); cleanIP != "" {
		_, _ = conn.Exec(`DELETE FROM login_attempts WHERE kind = 'ip' AND target_key = ?`, cleanIP)
	}
	if cleanUser := strings.ToLower(strings.TrimSpace(username)); cleanUser != "" {
		_, _ = conn.Exec(`DELETE FROM login_attempts WHERE kind = 'account' AND target_key = ?`, cleanUser)
	}
}

// ListLoginAttempts returns currently tracked or locked IP/account records.
func ListLoginAttempts(conn *sql.DB) ([]LoginAttemptRecord, error) {
	now := time.Now().Unix()
	rows, err := conn.Query(`
		SELECT kind, target_key, fail_count, lock_level, first_fail_at, last_fail_at, locked_until, last_ip
		FROM login_attempts
		WHERE locked_until > ? OR fail_count > 0
		ORDER BY CASE WHEN locked_until > ? THEN 0 ELSE 1 END, last_fail_at DESC
		LIMIT 200
	`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []LoginAttemptRecord{}
	for rows.Next() {
		var rec LoginAttemptRecord
		if err := rows.Scan(
			&rec.Kind, &rec.TargetKey, &rec.FailCount, &rec.LockLevel,
			&rec.FirstFailAt, &rec.LastFailAt, &rec.LockedUntil, &rec.LastIP,
		); err != nil {
			return nil, err
		}
		rec.IsLocked = rec.LockedUntil > now
		items = append(items, rec)
	}
	return items, nil
}

// UnlockLoginAttempts unlocks one specific record or all tracked lockouts.
func UnlockLoginAttempts(conn *sql.DB, kind, targetKey string) (int64, error) {
	if kind == "" && targetKey == "" {
		res, err := conn.Exec(`DELETE FROM login_attempts`)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	res, err := conn.Exec(`DELETE FROM login_attempts WHERE kind = ? AND target_key = ?`, kind, targetKey)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RecordAudit writes an entry into audit_logs best-effort.
func RecordAudit(conn *sql.DB, actorID *int64, actorName, action, targetType, targetID, targetName, detail, ipAddr, status string) {
	if conn == nil {
		return
	}
	if status == "" {
		status = "success"
	}
	var aid any
	if actorID != nil {
		aid = *actorID
	}
	_, _ = conn.Exec(
		`INSERT INTO audit_logs (actor_id, actor_name, action, target_type, target_id, target_name, detail, ip_addr, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		aid, actorName, action, targetType, targetID, targetName, detail, ipAddr, status, time.Now().Unix(),
	)
}
