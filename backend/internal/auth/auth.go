package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"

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
