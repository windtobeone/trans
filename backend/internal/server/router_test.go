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

	// 8. Alice CANNOT delete/rename/move without can_delete; test rename & move permissions
	aliceDel := doJSON(t, h, "DELETE", "/api/files/"+fileID, nil, aliceCookies)
	if aliceDel.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when alice deletes without can_delete, got %d", aliceDel.Code)
	}
	aliceRenameForbidden := doJSON(t, h, "PATCH", "/api/files/"+fileID, map[string]any{
		"original_name": "renamed.txt",
	}, aliceCookies)
	if aliceRenameForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when alice renames without can_delete, got %d", aliceRenameForbidden.Code)
	}

	// Super admin rejects invalid filenames (traversal / empty)
	badRename := doJSON(t, h, "PATCH", "/api/files/"+fileID, map[string]any{
		"original_name": "../evil.txt",
	}, adminCookies)
	if badRename.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on path separator in rename, got %d", badRename.Code)
	}

	// Super admin renames file -> updates original_name & mime_type without changing content
	okRename := doJSON(t, h, "PATCH", "/api/files/"+fileID, map[string]any{
		"original_name": "固件说明.txt",
	}, adminCookies)
	if okRename.Code != http.StatusOK {
		t.Fatalf("expected 200 on admin rename, got %d %s", okRename.Code, okRename.Body.String())
	}
	var renamedResp struct {
		Data handler.FileView `json:"data"`
	}
	_ = json.Unmarshal(okRename.Body.Bytes(), &renamedResp)
	if renamedResp.Data.OriginalName != "固件说明.txt" || !strings.HasPrefix(renamedResp.Data.MimeType, "text/plain") {
		t.Fatalf("unexpected renamed FileView: %+v", renamedResp.Data)
	}

	// Grant Alice can_delete on 研发制品, but NOT can_upload on publicFolder -> move must fail 403
	var usersResp struct {
		Data []struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"data"`
	}
	usersListRec := doJSON(t, h, "GET", "/api/admin/users", nil, adminCookies)
	_ = json.Unmarshal(usersListRec.Body.Bytes(), &usersResp)
	var aliceID int64
	for _, usr := range usersResp.Data {
		if usr.Username == "alice" {
			aliceID = usr.ID
			break
		}
	}
	if aliceID == 0 {
		t.Fatalf("alice user id not found")
	}

	patchAlicePerm := doJSON(t, h, "PATCH", fmt.Sprintf("/api/admin/users/%d", aliceID), map[string]any{
		"permissions": []map[string]any{
			{
				"folder_id":    rdFolderID,
				"can_download": true,
				"can_upload":   true,
				"can_delete":   true,
			},
		},
	}, adminCookies)
	if patchAlicePerm.Code != http.StatusOK {
		t.Fatalf("patch alice perms failed: %d %s", patchAlicePerm.Code, patchAlicePerm.Body.String())
	}

	aliceMoveForbidden := doJSON(t, h, "PATCH", "/api/files/"+fileID, map[string]any{
		"folder_id": publicFolderID,
	}, aliceCookies)
	if aliceMoveForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when moving to folder without can_upload, got %d", aliceMoveForbidden.Code)
	}

	// Super admin moves file to public folder via PATCH, then batch-moves back to 研发制品
	adminMove := doJSON(t, h, "PATCH", "/api/files/"+fileID, map[string]any{
		"folder_id": publicFolderID,
	}, adminCookies)
	if adminMove.Code != http.StatusOK {
		t.Fatalf("expected 200 on admin move, got %d %s", adminMove.Code, adminMove.Body.String())
	}
	var movedResp struct {
		Data handler.FileView `json:"data"`
	}
	_ = json.Unmarshal(adminMove.Body.Bytes(), &movedResp)
	if movedResp.Data.FolderID != publicFolderID {
		t.Fatalf("expected folder_id %d, got %d", publicFolderID, movedResp.Data.FolderID)
	}

	// Grant Alice upload+delete on publicFolder too and verify batch-move back to 研发制品
	patchAliceBoth := doJSON(t, h, "PATCH", fmt.Sprintf("/api/admin/users/%d", aliceID), map[string]any{
		"permissions": []map[string]any{
			{
				"folder_id":    rdFolderID,
				"can_download": true,
				"can_upload":   true,
				"can_delete":   true,
			},
			{
				"folder_id":    publicFolderID,
				"can_download": true,
				"can_upload":   true,
				"can_delete":   true,
			},
		},
	}, adminCookies)
	if patchAliceBoth.Code != http.StatusOK {
		t.Fatalf("patch alice both perms failed: %d", patchAliceBoth.Code)
	}

	batchMoveRec := doJSON(t, h, "POST", "/api/files/batch-move", map[string]any{
		"file_ids":         []string{fileID},
		"target_folder_id": rdFolderID,
	}, aliceCookies)
	if batchMoveRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on batch-move, got %d %s", batchMoveRec.Code, batchMoveRec.Body.String())
	}
	if !strings.Contains(batchMoveRec.Body.String(), `"moved_count":1`) {
		t.Fatalf("expected moved_count:1, got %s", batchMoveRec.Body.String())
	}

	// Verify content integrity is completely intact after rename & moves
	dlAfter := doJSON(t, h, "GET", "/api/files/"+fileID+"/download", nil, aliceCookies)
	if dlAfter.Code != http.StatusOK || !bytes.Equal(dlAfter.Body.Bytes(), payload) {
		t.Fatalf("file content corrupted after rename/move: code=%d len=%d", dlAfter.Code, dlAfter.Body.Len())
	}

	// Final delete by admin
	adminDel := doJSON(t, h, "DELETE", "/api/files/"+fileID, nil, adminCookies)
	if adminDel.Code != http.StatusOK {
		t.Fatalf("expected 200 when admin deletes, got %d", adminDel.Code)
	}
}

func TestSubfolderTreeFolderUploadAutoRenameAndZip(t *testing.T) {
	dataDir := t.TempDir()
	h, closeDB := setupTestServer(t, dataDir, 1024)
	defer closeDB()

	adminCookies := loginUser(t, h, "admin", "AdminPass123!")

	foldersRec := doJSON(t, h, "GET", "/api/folders", nil, adminCookies)
	var foldersResp struct {
		Data []handler.FolderView `json:"data"`
	}
	_ = json.Unmarshal(foldersRec.Body.Bytes(), &foldersResp)
	pubID := foldersResp.Data[0].ID

	// 1. Folder upload with nested relative_path + 0-byte file + duplicate auto-rename
	docBytes := []byte("hello nested folder document")
	init1 := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        pubID,
		"relative_path":    "ProjectA/docs",
		"original_name":    "readme.txt",
		"size_bytes":       len(docBytes),
		"file_fingerprint": "fp-doc-1",
	}, adminCookies)
	if init1.Code != http.StatusCreated {
		t.Fatalf("nested init1 failed: %d %s", init1.Code, init1.Body.String())
	}
	var i1 struct {
		Data struct {
			UploadID     string `json:"upload_id"`
			OriginalName string `json:"original_name"`
			SubfolderID  *int64 `json:"subfolder_id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(init1.Body.Bytes(), &i1)
	if i1.Data.SubfolderID == nil || i1.Data.OriginalName != "readme.txt" {
		t.Fatalf("unexpected nested init1 response: %+v", i1.Data)
	}

	req1 := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/chunks/0", i1.Data.UploadID), bytes.NewReader(docBytes))
	req1.Header.Set("X-Chunk-SHA256", shaHex(docBytes))
	for _, c := range adminCookies {
		req1.AddCookie(c)
	}
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("chunk upload failed: %d %s", rec1.Code, rec1.Body.String())
	}
	comp1 := doJSON(t, h, "POST", fmt.Sprintf("/api/uploads/%s/complete", i1.Data.UploadID), nil, adminCookies)
	if comp1.Code != http.StatusCreated {
		t.Fatalf("complete1 failed: %d %s", comp1.Code, comp1.Body.String())
	}

	// Upload a duplicate filename "readme.txt" into the same ProjectA/docs -> must auto-rename to readme(1).txt
	docBytes2 := []byte("second version of readme")
	init2 := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        pubID,
		"relative_path":    "ProjectA/docs",
		"original_name":    "readme.txt",
		"size_bytes":       len(docBytes2),
		"file_fingerprint": "fp-doc-2",
	}, adminCookies)
	if init2.Code != http.StatusCreated {
		t.Fatalf("init2 failed: %d %s", init2.Code, init2.Body.String())
	}
	var i2 struct {
		Data struct {
			UploadID     string `json:"upload_id"`
			OriginalName string `json:"original_name"`
		} `json:"data"`
	}
	_ = json.Unmarshal(init2.Body.Bytes(), &i2)
	if i2.Data.OriginalName != "readme(1).txt" {
		t.Fatalf("expected auto-renamed readme(1).txt, got %q", i2.Data.OriginalName)
	}
	req2 := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/chunks/0", i2.Data.UploadID), bytes.NewReader(docBytes2))
	req2.Header.Set("X-Chunk-SHA256", shaHex(docBytes2))
	for _, c := range adminCookies {
		req2.AddCookie(c)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("chunk2 upload failed: %d", rec2.Code)
	}
	if comp2 := doJSON(t, h, "POST", fmt.Sprintf("/api/uploads/%s/complete", i2.Data.UploadID), nil, adminCookies); comp2.Code != http.StatusCreated {
		t.Fatalf("complete2 failed: %d %s", comp2.Code, comp2.Body.String())
	}

	// Upload a 0-byte empty file (.gitkeep) inside ProjectA
	initZero := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
		"folder_id":        pubID,
		"relative_path":    "ProjectA",
		"original_name":    ".gitkeep",
		"size_bytes":       0,
		"file_fingerprint": "fp-zero",
	}, adminCookies)
	if initZero.Code != http.StatusCreated {
		t.Fatalf("zero-byte init failed: %d %s", initZero.Code, initZero.Body.String())
	}
	var iz struct {
		Data struct {
			UploadID    string `json:"upload_id"`
			TotalChunks int    `json:"total_chunks"`
		} `json:"data"`
	}
	_ = json.Unmarshal(initZero.Body.Bytes(), &iz)
	if iz.Data.TotalChunks != 0 {
		t.Fatalf("expected 0 chunks for 0-byte file, got %d", iz.Data.TotalChunks)
	}
	if compZ := doJSON(t, h, "POST", fmt.Sprintf("/api/uploads/%s/complete", iz.Data.UploadID), nil, adminCookies); compZ.Code != http.StatusCreated {
		t.Fatalf("zero-byte complete failed: %d %s", compZ.Code, compZ.Body.String())
	}

	// 2. List root subfolders -> must see ProjectA with file_count=3 and subfolder_count=1
	subListRec := doJSON(t, h, "GET", fmt.Sprintf("/api/subfolders?folder_id=%d", pubID), nil, nil)
	if subListRec.Code != http.StatusOK {
		t.Fatalf("list subfolders failed: %d %s", subListRec.Code, subListRec.Body.String())
	}
	var subListResp struct {
		Data struct {
			Subfolders []handler.SubfolderView `json:"subfolders"`
		} `json:"data"`
	}
	_ = json.Unmarshal(subListRec.Body.Bytes(), &subListResp)
	if len(subListResp.Data.Subfolders) != 1 || subListResp.Data.Subfolders[0].Name != "ProjectA" || subListResp.Data.Subfolders[0].FileCount != 3 {
		t.Fatalf("unexpected subfolders list: %+v", subListResp.Data.Subfolders)
	}
	projectAID := subListResp.Data.Subfolders[0].ID

	// 3. Batch-download ProjectA -> ZIP must preserve ProjectA/.gitkeep, ProjectA/docs/readme.txt, ProjectA/docs/readme(1).txt
	zipRec := doJSON(t, h, "POST", "/api/files/batch-download", map[string]any{
		"subfolder_ids": []int64{projectAID},
	}, nil)
	if zipRec.Code != http.StatusOK {
		t.Fatalf("subfolder batch zip failed: %d %s", zipRec.Code, zipRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(zipRec.Body.Bytes()), int64(zipRec.Body.Len()))
	if err != nil {
		t.Fatalf("read zip: %v", err)
	}
	zipNames := map[string]bool{}
	for _, f := range zr.File {
		zipNames[f.Name] = true
	}
	for _, want := range []string{"ProjectA/.gitkeep", "ProjectA/docs/readme.txt", "ProjectA/docs/readme(1).txt"} {
		if !zipNames[want] {
			t.Fatalf("missing %q in zip entries %v", want, zipNames)
		}
	}

	// 4. Delete ProjectA recursively -> cleans up all nested files and subfolders and records subtree audit items
	delSub := doJSON(t, h, "DELETE", fmt.Sprintf("/api/subfolders/%d", projectAID), nil, adminCookies)
	if delSub.Code != http.StatusOK {
		t.Fatalf("delete subfolder failed: %d %s", delSub.Code, delSub.Body.String())
	}
	afterSub := doJSON(t, h, "GET", fmt.Sprintf("/api/subfolders?folder_id=%d", pubID), nil, nil)
	if strings.Contains(afterSub.Body.String(), "ProjectA") {
		t.Fatalf("ProjectA should be deleted, got %s", afterSub.Body.String())
	}
	subDelAudit := doJSON(t, h, "GET", "/api/admin/audit-logs?action=subfolder_delete&q=.gitkeep", nil, adminCookies)
	var subDelAuditResp struct {
		Data struct {
			Total int                    `json:"total"`
			Items []handler.AuditLogView `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(subDelAudit.Body.Bytes(), &subDelAuditResp)
	if subDelAuditResp.Data.Total != 1 || len(subDelAuditResp.Data.Items) != 1 || subDelAuditResp.Data.Items[0].TargetName != "ProjectA" || subDelAuditResp.Data.Items[0].ItemCount != 5 {
		t.Fatalf("expected subfolder_delete audit with ProjectA and item_count=5, got %+v", subDelAuditResp.Data)
	}

	// 5. Batch upload audit aggregation & batch delete audit items tracking
	var uploadedFileIDs []string
	for idx, fname := range []string{"a.txt", "b.txt"} {
		bInit := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
			"folder_id":        pubID,
			"relative_path":    "AggBatch",
			"original_name":    fname,
			"size_bytes":       4,
			"file_fingerprint": fmt.Sprintf("fp-agg-%d", idx),
			"batch_id":         "batch-agg-1",
			"batch_label":      "AggBatch",
		}, adminCookies)
		if bInit.Code != http.StatusCreated {
			t.Fatalf("batch init %s failed: %d %s", fname, bInit.Code, bInit.Body.String())
		}
		var bi struct {
			Data struct {
				UploadID string `json:"upload_id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(bInit.Body.Bytes(), &bi)
		data := []byte("1234")
		creq := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/chunks/0", bi.Data.UploadID), bytes.NewReader(data))
		creq.Header.Set("X-Chunk-SHA256", shaHex(data))
		for _, c := range adminCookies {
			creq.AddCookie(c)
		}
		crec := httptest.NewRecorder()
		h.ServeHTTP(crec, creq)
		if crec.Code != http.StatusOK {
			t.Fatalf("batch chunk %s failed: %d", fname, crec.Code)
		}
		comp := doJSON(t, h, "POST", fmt.Sprintf("/api/uploads/%s/complete", bi.Data.UploadID), nil, adminCookies)
		if comp.Code != http.StatusCreated {
			t.Fatalf("batch complete %s failed: %d %s", fname, comp.Code, comp.Body.String())
		}
		var compResp struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(comp.Body.Bytes(), &compResp)
		uploadedFileIDs = append(uploadedFileIDs, compResp.Data.ID)
	}

	aggAudit := doJSON(t, h, "GET", "/api/admin/audit-logs?q=AggBatch&action=upload_batch", nil, adminCookies)
	if aggAudit.Code != http.StatusOK {
		t.Fatalf("query agg audit failed: %d", aggAudit.Code)
	}
	var aggResp struct {
		Data struct {
			Total int                    `json:"total"`
			Items []handler.AuditLogView `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(aggAudit.Body.Bytes(), &aggResp)
	if aggResp.Data.Total != 1 || len(aggResp.Data.Items) != 1 || !strings.Contains(aggResp.Data.Items[0].Detail, "共 2 个文件") || aggResp.Data.Items[0].ItemCount != 2 {
		t.Fatalf("expected 1 aggregated upload_batch log with '共 2 个文件' and item_count=2, got total=%d items=%+v", aggResp.Data.Total, aggResp.Data.Items)
	}

	// Batch-delete the 2 uploaded files and verify full item tracking + keyword search across audit_log_items
	bDel := doJSON(t, h, "POST", "/api/files/batch-delete", map[string]any{
		"file_ids": uploadedFileIDs,
	}, adminCookies)
	if bDel.Code != http.StatusOK {
		t.Fatalf("batch delete failed: %d %s", bDel.Code, bDel.Body.String())
	}
	delAudit := doJSON(t, h, "GET", "/api/admin/audit-logs?action=batch_delete&q=b.txt", nil, adminCookies)
	if delAudit.Code != http.StatusOK {
		t.Fatalf("query batch_delete audit failed: %d", delAudit.Code)
	}
	var delAuditResp struct {
		Data struct {
			Total int                    `json:"total"`
			Items []handler.AuditLogView `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(delAudit.Body.Bytes(), &delAuditResp)
	if delAuditResp.Data.Total != 1 || len(delAuditResp.Data.Items) != 1 || delAuditResp.Data.Items[0].ItemCount != 2 {
		t.Fatalf("expected 1 batch_delete log matching 'b.txt' with item_count=2, got %+v", delAuditResp.Data)
	}
	delAuditID := delAuditResp.Data.Items[0].ID
	delItemsRec := doJSON(t, h, "GET", fmt.Sprintf("/api/admin/audit-logs/%d/items?page=1&page_size=1", delAuditID), nil, adminCookies)
	if delItemsRec.Code != http.StatusOK {
		t.Fatalf("list audit items failed: %d %s", delItemsRec.Code, delItemsRec.Body.String())
	}
	var delItemsResp struct {
		Data struct {
			Total int `json:"total"`
			Items []struct {
				ItemType string `json:"item_type"`
				ItemName string `json:"item_name"`
				ItemPath string `json:"item_path"`
			} `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(delItemsRec.Body.Bytes(), &delItemsResp)
	if delItemsResp.Data.Total != 2 || len(delItemsResp.Data.Items) != 1 || delItemsResp.Data.Items[0].ItemName != "a.txt" || delItemsResp.Data.Items[0].ItemPath != "公共共享 / AggBatch" {
		t.Fatalf("unexpected audit log items response: %+v", delItemsResp.Data)
	}
	filterItemsRec := doJSON(t, h, "GET", fmt.Sprintf("/api/admin/audit-logs/%d/items?q=b.txt", delAuditID), nil, adminCookies)
	var filterItemsResp struct {
		Data struct {
			Total int `json:"total"`
			Items []struct {
				ItemName string `json:"item_name"`
			} `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(filterItemsRec.Body.Bytes(), &filterItemsResp)
	if filterItemsResp.Data.Total != 1 || len(filterItemsResp.Data.Items) != 1 || filterItemsResp.Data.Items[0].ItemName != "b.txt" {
		t.Fatalf("expected filtered item b.txt, got %+v", filterItemsResp.Data)
	}

	// Verify CSV export of audit log items
	itemsCsv := doJSON(t, h, "GET", fmt.Sprintf("/api/admin/audit-logs/%d/items/export?q=b.txt", delAuditID), nil, adminCookies)
	if itemsCsv.Code != http.StatusOK || !strings.Contains(itemsCsv.Header().Get("Content-Type"), "text/csv") || !strings.Contains(itemsCsv.Body.String(), "b.txt") || strings.Contains(itemsCsv.Body.String(), "a.txt") {
		t.Fatalf("unexpected items CSV export: code=%d ct=%s body=%s", itemsCsv.Code, itemsCsv.Header().Get("Content-Type"), itemsCsv.Body.String())
	}

	// 6. Atomic mixed batch delete (1 file + 1 subfolder) & folder_delete cascade audit items
	mkFolder := doJSON(t, h, "POST", "/api/folders", map[string]any{
		"name":        "TempSpace",
		"description": "temp",
		"visibility":  "private",
	}, adminCookies)
	if mkFolder.Code != http.StatusCreated {
		t.Fatalf("create TempSpace failed: %d %s", mkFolder.Code, mkFolder.Body.String())
	}
	var tempFolderResp struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(mkFolder.Body.Bytes(), &tempFolderResp)
	tempFolderID := tempFolderResp.Data.ID

	uploadTiny := func(relPath, name string) string {
		ui := doJSON(t, h, "POST", "/api/uploads/init", map[string]any{
			"folder_id":        tempFolderID,
			"relative_path":    relPath,
			"original_name":    name,
			"size_bytes":       0,
			"file_fingerprint": relPath + ":" + name,
		}, adminCookies)
		var ur struct {
			Data struct {
				UploadID string `json:"upload_id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(ui.Body.Bytes(), &ur)
		uc := doJSON(t, h, "POST", fmt.Sprintf("/api/uploads/%s/complete", ur.Data.UploadID), nil, adminCookies)
		var cr struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(uc.Body.Bytes(), &cr)
		return cr.Data.ID
	}

	rootFileID := uploadTiny("", "root_mix.txt")
	_ = uploadTiny("MixSub", "nested_mix.txt")
	_ = uploadTiny("KeepForFolderDel", "cascade.txt")

	tsList := doJSON(t, h, "GET", fmt.Sprintf("/api/subfolders?folder_id=%d", tempFolderID), nil, adminCookies)
	var tsResp struct {
		Data struct {
			Subfolders []handler.SubfolderView `json:"subfolders"`
		} `json:"data"`
	}
	_ = json.Unmarshal(tsList.Body.Bytes(), &tsResp)
	var mixSubID int64
	for _, sf := range tsResp.Data.Subfolders {
		if sf.Name == "MixSub" {
			mixSubID = sf.ID
		}
	}
	if mixSubID <= 0 {
		t.Fatalf("MixSub not found: %+v", tsResp.Data.Subfolders)
	}

	mixDel := doJSON(t, h, "POST", "/api/files/batch-delete", map[string]any{
		"file_ids":      []string{rootFileID},
		"subfolder_ids": []int64{mixSubID},
	}, adminCookies)
	if mixDel.Code != http.StatusOK || !strings.Contains(mixDel.Body.String(), `"deleted_count":2`) {
		t.Fatalf("expected mixed batch_delete count=2, got %d %s", mixDel.Code, mixDel.Body.String())
	}
	mixAudit := doJSON(t, h, "GET", "/api/admin/audit-logs?action=batch_delete&q=nested_mix.txt", nil, adminCookies)
	if mixAudit.Code != http.StatusOK || !strings.Contains(mixAudit.Body.String(), `"item_count":3`) {
		t.Fatalf("expected mixed batch_delete audit matching nested_mix.txt with item_count=3, got %d %s", mixAudit.Code, mixAudit.Body.String())
	}

	// Non-empty folder delete requires ?force=true and logs folder name + cascade items
	noForce := doJSON(t, h, "DELETE", fmt.Sprintf("/api/folders/%d", tempFolderID), nil, adminCookies)
	if noForce.Code != http.StatusConflict {
		t.Fatalf("expected 409 without force=true, got %d", noForce.Code)
	}
	withForce := doJSON(t, h, "DELETE", fmt.Sprintf("/api/folders/%d?force=true", tempFolderID), nil, adminCookies)
	if withForce.Code != http.StatusOK {
		t.Fatalf("force delete folder failed: %d %s", withForce.Code, withForce.Body.String())
	}
	fDelAudit := doJSON(t, h, "GET", "/api/admin/audit-logs?action=folder_delete&q=cascade.txt", nil, adminCookies)
	var fDelResp struct {
		Data struct {
			Total int                    `json:"total"`
			Items []handler.AuditLogView `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(fDelAudit.Body.Bytes(), &fDelResp)
	if fDelResp.Data.Total != 1 || len(fDelResp.Data.Items) != 1 || fDelResp.Data.Items[0].TargetName != "TempSpace" || fDelResp.Data.Items[0].ItemCount != 2 {
		t.Fatalf("expected folder_delete audit for TempSpace with item_count=2, got %+v", fDelResp.Data)
	}

	// Export filtered audit logs CSV & test future start_time filter returns 0
	csvExport := doJSON(t, h, "GET", "/api/admin/audit-logs/export?action=folder_delete", nil, adminCookies)
	if csvExport.Code != http.StatusOK || !strings.Contains(csvExport.Body.String(), "TempSpace") || !strings.Contains(csvExport.Body.String(), "删除目录空间") {
		t.Fatalf("unexpected audit export csv: %d %s", csvExport.Code, csvExport.Body.String())
	}
	futureFilter := doJSON(t, h, "GET", "/api/admin/audit-logs?start_time=4102444800", nil, adminCookies)
	if futureFilter.Code != http.StatusOK || !strings.Contains(futureFilter.Body.String(), `"total":0`) {
		t.Fatalf("expected future start_time filter to return 0 rows, got %d %s", futureFilter.Code, futureFilter.Body.String())
	}
}

func TestPasswordPolicyBruteForceProtectionAndAudit(t *testing.T) {
	dataDir := t.TempDir()
	h, closeDB := setupTestServer(t, dataDir, 1024)
	defer closeDB()

	adminCookies := loginUser(t, h, "admin", "AdminPass123!")

	// 1. Update password policy and brute-force policy
	updPol := doJSON(t, h, "PUT", "/api/admin/security/policy", map[string]any{
		"password_policy": map[string]any{
			"min_length":        8,
			"require_uppercase": true,
			"require_lowercase": true,
			"require_digit":     true,
			"require_special":   true,
			"disallow_username": true,
		},
		"brute_force_policy": map[string]any{
			"ip_max_failures":      10,
			"account_max_failures": 3,
			"window_minutes":       5,
			"lock_minutes":         5,
		},
	}, adminCookies)
	if updPol.Code != http.StatusOK {
		t.Fatalf("update security policy failed: %d %s", updPol.Code, updPol.Body.String())
	}

	// Verify public password-policy endpoint reflects update
	polRec := doJSON(t, h, "GET", "/api/system/password-policy", nil, nil)
	if polRec.Code != http.StatusOK || !strings.Contains(polRec.Body.String(), `"min_length":8`) {
		t.Fatalf("unexpected password policy response: %d %s", polRec.Code, polRec.Body.String())
	}

	// 2. Weak password rejected on user creation
	weakCreate := doJSON(t, h, "POST", "/api/admin/users", map[string]any{
		"username": "bob",
		"password": "BobWeak1!", // contains username "bob"
	}, adminCookies)
	if weakCreate.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for password containing username, got %d", weakCreate.Code)
	}

	// Strong password succeeds
	okCreate := doJSON(t, h, "POST", "/api/admin/users", map[string]any{
		"username": "bob",
		"password": "Strong#Pass99",
	}, adminCookies)
	if okCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 for strong password, got %d %s", okCreate.Code, okCreate.Body.String())
	}

	// Self-password change also enforces custom policy
	bobCookies := loginUser(t, h, "bob", "Strong#Pass99")
	badSelfChange := doJSON(t, h, "PUT", "/api/auth/password", map[string]string{
		"old_password": "Strong#Pass99",
		"new_password": "simple123",
	}, bobCookies)
	if badSelfChange.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on weak self password change, got %d", badSelfChange.Code)
	}

	// 3. Account-level brute-force protection works even if attacker rotates X-Forwarded-For from untrusted public IP
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"bob","password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = fmt.Sprintf("203.0.113.%d:54321", i+10) // public non-proxy IPs
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i+1))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i, rec.Code)
		}
	}

	// 4th attempt from a completely different IP must still be blocked at account level (429)
	reqBlocked := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"bob","password":"Strong#Pass99"}`))
	reqBlocked.Header.Set("Content-Type", "application/json")
	reqBlocked.RemoteAddr = "203.0.113.99:54321"
	recBlocked := httptest.NewRecorder()
	h.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 account lockout across rotating IPs, got %d %s", recBlocked.Code, recBlocked.Body.String())
	}

	// 4. Super admin sees lock record and unlocks bob
	secRec := doJSON(t, h, "GET", "/api/admin/security", nil, adminCookies)
	if secRec.Code != http.StatusOK || !strings.Contains(secRec.Body.String(), `"target_key":"bob"`) {
		t.Fatalf("expected bob in security attempts, got %d %s", secRec.Code, secRec.Body.String())
	}
	unlockRec := doJSON(t, h, "POST", "/api/admin/security/unlock", map[string]any{
		"kind":       "account",
		"target_key": "bob",
	}, adminCookies)
	if unlockRec.Code != http.StatusOK {
		t.Fatalf("unlock failed: %d %s", unlockRec.Code, unlockRec.Body.String())
	}

	// Bob can log in again immediately after admin unlock
	_ = loginUser(t, h, "bob", "Strong#Pass99")

	// 5. Audit logs recorded blocked and unlocked events
	auditRec := doJSON(t, h, "GET", "/api/admin/audit-logs?q=bob", nil, adminCookies)
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), "login_blocked") || !strings.Contains(auditRec.Body.String(), "security_unlock") {
		t.Fatalf("expected audit logs for bob, got %d %s", auditRec.Code, auditRec.Body.String())
	}

	// 6. Minimum password length can be customized down to 1 character
	minOnePol := doJSON(t, h, "PUT", "/api/admin/security/policy", map[string]any{
		"password_policy": map[string]any{
			"min_length":        1,
			"require_uppercase": false,
			"require_lowercase": false,
			"require_digit":     false,
			"require_special":   false,
			"disallow_username": false,
		},
	}, adminCookies)
	if minOnePol.Code != http.StatusOK || !strings.Contains(minOnePol.Body.String(), `"min_length":1`) {
		t.Fatalf("expected min_length:1, got %d %s", minOnePol.Code, minOnePol.Body.String())
	}
	oneCharUser := doJSON(t, h, "POST", "/api/admin/users", map[string]any{
		"username": "u1",
		"password": "a",
	}, adminCookies)
	if oneCharUser.Code != http.StatusCreated {
		t.Fatalf("expected 201 for 1-char password when min_length=1, got %d %s", oneCharUser.Code, oneCharUser.Body.String())
	}
	_ = loginUser(t, h, "u1", "a")
}
