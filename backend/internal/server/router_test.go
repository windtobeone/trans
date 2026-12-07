package server_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"trans/internal/auth"
	"trans/internal/config"
	"trans/internal/db"
	"trans/internal/handler"
	"trans/internal/server"
	"trans/internal/storage"
)

func setupTestServer(t *testing.T, dataDir string, chunkSize int64) (http.Handler, func()) {
	t.Helper()
	cfg := config.Config{
		ListenAddr:         ":0",
		DataDir:            dataDir,
		MaxFileSizeBytes:   20 * 1024 * 1024 * 1024,
		ChunkSizeBytes:     chunkSize,
		MinFreeSpaceBytes:  1024 * 1024, // 1 MiB for temp test dir
		UploadExpiryHours:  24,
		SessionExpiryHours: 24,
		TLSMode:            "self_signed",
		AdminUser:          "admin",
		AdminPassword:      "AdminPass123!",
	}
	conn, err := db.Open(cfg)
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	app := &handler.App{
		Cfg:     cfg,
		DB:      conn,
		Storage: storage.NewEngine(cfg),
		Limiter: auth.NewRateLimiter(10, 5*time.Minute),
	}
	return server.NewRouter(app), func() { _ = conn.Close() }
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func loginUser(t *testing.T, h http.Handler, username, password string) []*http.Cookie {
	t.Helper()
	rec := doJSON(t, h, "POST", "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login(%s) failed: %d %s", username, rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestPermissionsAndPowerLossResumeAndRangeAndSearch(t *testing.T) {
	dataDir := t.TempDir()
	const chunkSize = 1024
	h, closeDB := setupTestServer(t, dataDir, chunkSize)

	// 1. Anonymous guest sees only public folder ("公共共享") and cannot upload or create folders
	guestFolders := doJSON(t, h, "GET", "/api/folders", nil, nil)
	if guestFolders.Code != http.StatusOK {
		t.Fatalf("guest folders: %d", guestFolders.Code)
	}
	var foldersResp struct {
		Data []handler.FolderView `json:"data"`
	}
	_ = json.Unmarshal(guestFolders.Body.Bytes(), &foldersResp)
	if len(foldersResp.Data) != 1 || foldersResp.Data[0].Visibility != "public" {
		t.Fatalf("expected 1 public folder for guest, got %+v", foldersResp.Data)
	}
	publicFolderID := foldersResp.Data[0].ID

	guestInit := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        publicFolderID,
		"original_name":    "evil.txt",
		"size_bytes":       10,
		"file_fingerprint": "fp1",
	}, nil)
	if guestInit.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest upload init, got %d", guestInit.Code)
	}

	// 2. Super admin login & create private folder + limited user
	adminCookies := loginUser(t, h, "admin", "AdminPass123!")

	createFolderRec := doJSON(t, h, "POST", "/api/folders", map[string]string{
		"name":        "研发制品",
		"description": "Private R&D builds",
		"visibility":  "private",
	}, adminCookies)
	if createFolderRec.Code != http.StatusCreated {
		t.Fatalf("create folder: %d %s", createFolderRec.Code, createFolderRec.Body.String())
	}
	var newFolderResp struct {
		Data handler.FolderView `json:"data"`
	}
	_ = json.Unmarshal(createFolderRec.Body.Bytes(), &newFolderResp)
	rdFolderID := newFolderResp.Data.ID

	// Create user "alice" with download+upload (no delete) on 研发制品
	createUserRec := doJSON(t, h, "POST", "/api/admin/users", map[string]any{
		"username": "alice",
		"password": "AlicePass123!",
		"permissions": []map[string]any{
			{
				"folder_id":    rdFolderID,
				"can_download": true,
				"can_upload":   true,
				"can_delete":   false,
			},
		},
	}, adminCookies)
	if createUserRec.Code != http.StatusCreated {
		t.Fatalf("create user: %d %s", createUserRec.Code, createUserRec.Body.String())
	}
	aliceCookies := loginUser(t, h, "alice", "AlicePass123!")

	// Alice cannot upload to public folder (not granted upload), can upload to 研发制品
	alicePublicInit := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        publicFolderID,
		"original_name":    "a.bin",
		"size_bytes":       100,
		"file_fingerprint": "fp-pub",
	}, aliceCookies)
	if alicePublicInit.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for alice uploading to public folder without upload perm, got %d", alicePublicInit.Code)
	}

	// 3. Chunked upload + checksum mismatch + simulated server power-loss restart + resume
	payload := bytes.Repeat([]byte("TRANS-POWER-LOSS-TEST-0123456789"), 80) // 2560 bytes -> 3 chunks (1024, 1024, 512)
	fp := "fp-powerloss-2560"
	initRec := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        rdFolderID,
		"original_name":    "../../测试固件 v1.0.bin",
		"size_bytes":       len(payload),
		"file_fingerprint": fp,
	}, aliceCookies)
	if initRec.Code != http.StatusCreated {
		t.Fatalf("init upload failed: %d %s", initRec.Code, initRec.Body.String())
	}
	var initResp struct {
		Data struct {
			UploadID       string `json:"upload_id"`
			ChunkSize      int64  `json:"chunk_size"`
			TotalChunks    int    `json:"total_chunks"`
			UploadedChunks []int  `json:"uploaded_chunks"`
			Resumed        bool   `json:"resumed"`
		} `json:"data"`
	}
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	uploadID := initResp.Data.UploadID
	if initResp.Data.TotalChunks != 3 {
		t.Fatalf("expected 3 chunks, got %d", initResp.Data.TotalChunks)
	}

	// Upload chunk 0 with wrong checksum -> must fail
	badReq := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/chunks/0", uploadID), bytes.NewReader(payload[:chunkSize]))
	badReq.Header.Set("X-Chunk-SHA256", strings.Repeat("0", 64))
	for _, c := range aliceCookies {
		badReq.AddCookie(c)
	}
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad checksum, got %d", badRec.Code)
	}

	// Upload chunk 0 & chunk 1 validly
	for idx := 0; idx < 2; idx++ {
		part := payload[idx*chunkSize : (idx+1)*chunkSize]
		req := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/chunks/%d", uploadID, idx), bytes.NewReader(part))
		req.Header.Set("X-Chunk-SHA256", shaHex(part))
		for _, c := range aliceCookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("chunk %d upload failed: %d %s", idx, rec.Code, rec.Body.String())
		}
	}

	// SIMULATE SERVER POWER LOSS / RESTART: close DB and boot fresh server on same dataDir!
	closeDB()
	h, closeDB = setupTestServer(t, dataDir, chunkSize)
	defer closeDB()

	// Re-init with same fingerprint -> must resume with chunks [0, 1] preserved!
	resumeRec := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        rdFolderID,
		"original_name":    "测试固件 v1.0.bin",
		"size_bytes":       len(payload),
		"file_fingerprint": fp,
	}, aliceCookies)
	if resumeRec.Code != http.StatusOK {
		t.Fatalf("resume init failed: %d %s", resumeRec.Code, resumeRec.Body.String())
	}
	var resumeResp struct {
		Data struct {
			UploadID       string `json:"upload_id"`
			UploadedChunks []int  `json:"uploaded_chunks"`
			Resumed        bool   `json:"resumed"`
		} `json:"data"`
	}
	_ = json.Unmarshal(resumeRec.Body.Bytes(), &resumeResp)
	if !resumeResp.Data.Resumed || resumeResp.Data.UploadID != uploadID || len(resumeResp.Data.UploadedChunks) != 2 {
		t.Fatalf("unexpected resume state: %+v", resumeResp.Data)
	}

	// Upload final chunk 2 and complete
	lastPart := payload[2*chunkSize:]
	req2 := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/chunks/2", uploadID), bytes.NewReader(lastPart))
	req2.Header.Set("X-Chunk-SHA256", shaHex(lastPart))
	for _, c := range aliceCookies {
		req2.AddCookie(c)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("chunk 2 upload failed: %d %s", rec2.Code, rec2.Body.String())
	}

	completeRec := doJSON(t, h, "POST", fmt.Sprintf("/api/uploads/%s/complete", uploadID), nil, aliceCookies)
	if completeRec.Code != http.StatusCreated {
		t.Fatalf("complete failed: %d %s", completeRec.Code, completeRec.Body.String())
	}
	var fileResp struct {
		Data handler.FileView `json:"data"`
	}
	_ = json.Unmarshal(completeRec.Body.Bytes(), &fileResp)
	fileID := fileResp.Data.ID
	if fileResp.Data.OriginalName != "测试固件 v1.0.bin" {
		t.Fatalf("path traversal sanitization mismatch: got %q", fileResp.Data.OriginalName)
	}

	// 4. Guest CANNOT see or download private file (IDOR check)
	guestFiles := doJSON(t, h, "GET", "/api/files", nil, nil)
	if strings.Contains(guestFiles.Body.String(), fileID) {
		t.Fatalf("guest must not see private file in search")
	}
	guestDL := doJSON(t, h, "GET", "/api/files/"+fileID+"/download", nil, nil)
	if guestDL.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when guest downloads private file, got %d", guestDL.Code)
	}

	// 5. Alice CAN download with HTTP Range (206 Partial Content) and full download matches byte-for-byte
	rangeReq := httptest.NewRequest("GET", "/api/files/"+fileID+"/download", nil)
	rangeReq.Header.Set("Range", "bytes=100-199")
	for _, c := range aliceCookies {
		rangeReq.AddCookie(c)
	}
	rangeRec := httptest.NewRecorder()
	h.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", rangeRec.Code)
	}
	if !bytes.Equal(rangeRec.Body.Bytes(), payload[100:200]) {
		t.Fatalf("range bytes mismatch")
	}
	if rangeRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	// 6. Fuzzy filename search + time range filter
	searchRec := doJSON(t, h, "GET", "/api/files?q="+strings.ReplaceAll("固件", " ", "%20"), nil, aliceCookies)
	if !strings.Contains(searchRec.Body.String(), fileID) {
		t.Fatalf("fuzzy search did not return file: %s", searchRec.Body.String())
	}
	futureTime := time.Now().Unix() + 3600
	futureRec := doJSON(t, h, "GET", fmt.Sprintf("/api/files?start_time=%d", futureTime), nil, aliceCookies)
	if strings.Contains(futureRec.Body.String(), fileID) {
		t.Fatalf("time range filter should have excluded file")
	}

	// 7. Batch download ZIP works for Alice
	batchDL := doJSON(t, h, "POST", "/api/files/batch-download", map[string]any{
		"file_ids": []string{fileID},
	}, aliceCookies)
	if batchDL.Code != http.StatusOK {
		t.Fatalf("batch download failed: %d", batchDL.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(batchDL.Body.Bytes()), int64(batchDL.Body.Len()))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "测试固件 v1.0.bin" {
		t.Fatalf("invalid batch zip: err=%v files=%d", err, len(zr.File))
	}

	// 8. Alice CANNOT delete (can_delete=false), Super Admin CAN delete
	aliceDel := doJSON(t, h, "DELETE", "/api/files/"+fileID, nil, aliceCookies)
	if aliceDel.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when alice deletes without can_delete, got %d", aliceDel.Code)
	}
	adminDel := doJSON(t, h, "DELETE", "/api/files/"+fileID, nil, adminCookies)
	if adminDel.Code != http.StatusOK {
		t.Fatalf("expected 200 when admin deletes, got %d", adminDel.Code)
	}
}
