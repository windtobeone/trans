package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"trans/internal/handler"
	"trans/internal/middleware"
)

// NewRouter builds the full HTTP handler with API routes, auth middleware, security headers, and SPA static serving.
func NewRouter(app *handler.App) http.Handler {
	mux := http.NewServeMux()

	// Public & authenticated auth endpoints
	mux.HandleFunc("POST /api/auth/login", app.Login)
	mux.HandleFunc("POST /api/auth/logout", app.Logout)
	mux.HandleFunc("GET /api/auth/me", app.Me)
	mux.HandleFunc("PUT /api/auth/password", middleware.RequireAuth(app.ChangePassword))

	// Folders & Subfolders
	mux.HandleFunc("GET /api/folders", app.ListFolders)
	mux.HandleFunc("POST /api/folders", middleware.RequireAdmin(app.CreateFolder))
	mux.HandleFunc("PATCH /api/folders/{id}", middleware.RequireAdmin(app.UpdateFolder))
	mux.HandleFunc("DELETE /api/folders/{id}", middleware.RequireAdmin(app.DeleteFolder))

	mux.HandleFunc("GET /api/subfolders", app.ListSubfolders)
	mux.HandleFunc("POST /api/subfolders", middleware.RequireAuth(app.CreateSubfolder))
	mux.HandleFunc("POST /api/subfolders/ensure", middleware.RequireAuth(app.EnsureSubfolderPath))
	mux.HandleFunc("PATCH /api/subfolders/{id}", middleware.RequireAuth(app.UpdateSubfolder))
	mux.HandleFunc("DELETE /api/subfolders/{id}", middleware.RequireAuth(app.DeleteSubfolder))

	// Files
	mux.HandleFunc("GET /api/files", app.ListFiles)
	mux.HandleFunc("GET /api/files/{id}/download", app.DownloadFile)
	mux.HandleFunc("POST /api/files/batch-download", app.BatchDownload)
	mux.HandleFunc("PATCH /api/files/{id}", middleware.RequireAuth(app.UpdateFile))
	mux.HandleFunc("POST /api/files/batch-move", middleware.RequireAuth(app.BatchMove))
	mux.HandleFunc("DELETE /api/files/{id}", middleware.RequireAuth(app.DeleteFile))
	mux.HandleFunc("POST /api/files/batch-delete", middleware.RequireAuth(app.BatchDelete))

	// Resumable chunked uploads
	mux.HandleFunc("GET /api/uploads/active", middleware.RequireAuth(app.ListActiveUploads))
	mux.HandleFunc("POST /api/uploads/init", middleware.RequireAuth(app.InitUpload))
	mux.HandleFunc("GET /api/uploads/{id}", middleware.RequireAuth(app.GetUploadStatus))
	mux.HandleFunc("PUT /api/uploads/{id}/chunks/{index}", middleware.RequireAuth(app.UploadChunk))
	mux.HandleFunc("POST /api/uploads/{id}/complete", middleware.RequireAuth(app.CompleteUpload))
	mux.HandleFunc("DELETE /api/uploads/{id}", middleware.RequireAuth(app.CancelUpload))

	// System, Security & Admin
	mux.HandleFunc("GET /api/system/health", app.Health)
	mux.HandleFunc("GET /api/system/password-policy", app.GetPasswordPolicy)
	mux.HandleFunc("GET /api/admin/storage", middleware.RequireAdmin(app.AdminStorage))
	mux.HandleFunc("POST /api/admin/uploads/gc", middleware.RequireAdmin(app.AdminGC))
	mux.HandleFunc("GET /api/admin/users", middleware.RequireAdmin(app.ListUsers))
	mux.HandleFunc("POST /api/admin/users", middleware.RequireAdmin(app.CreateUser))
	mux.HandleFunc("PATCH /api/admin/users/{id}", middleware.RequireAdmin(app.UpdateUser))
	mux.HandleFunc("DELETE /api/admin/users/{id}", middleware.RequireAdmin(app.DeleteUser))
	mux.HandleFunc("GET /api/admin/security", middleware.RequireAdmin(app.GetAdminSecurity))
	mux.HandleFunc("PUT /api/admin/security/policy", middleware.RequireAdmin(app.UpdateSecurityPolicy))
	mux.HandleFunc("POST /api/admin/security/unlock", middleware.RequireAdmin(app.UnlockSecurity))
	mux.HandleFunc("GET /api/admin/audit-logs", middleware.RequireAdmin(app.ListAuditLogs))
	mux.HandleFunc("GET /api/admin/audit-logs/export", middleware.RequireAdmin(app.ExportAuditLogs))
	mux.HandleFunc("GET /api/admin/audit-logs/{id}/items", middleware.RequireAdmin(app.ListAuditLogItems))
	mux.HandleFunc("GET /api/admin/audit-logs/{id}/items/export", middleware.RequireAdmin(app.ExportAuditLogItems))

	// API 404 fallback
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "接口不存在")
	})

	// Static SPA fallback
	mux.Handle("/", spaHandler(app.Cfg.StaticDir))

	return middleware.SecurityHeaders(middleware.Authenticate(app.DB, mux))
}

func spaHandler(staticDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if staticDir == "" {
			http.NotFound(w, r)
			return
		}
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if clean == "." {
			clean = "index.html"
		}
		target := filepath.Join(staticDir, clean)
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			http.ServeFile(w, r, target)
			return
		}
		indexFile := filepath.Join(staticDir, "index.html")
		if _, err := os.Stat(indexFile); err == nil {
			http.ServeFile(w, r, indexFile)
			return
		}
		http.NotFound(w, r)
	})
}
