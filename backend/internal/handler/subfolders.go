package handler

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"trans/internal/auth"
	"trans/internal/middleware"
)

// SubfolderView represents a child directory inside a root folder space.
type SubfolderView struct {
	ID             int64  `json:"id"`
	RootFolderID   int64  `json:"root_folder_id"`
	ParentID       *int64 `json:"parent_id"`
	Name           string `json:"name"`
	FileCount      int64  `json:"file_count"`
	SubfolderCount int64  `json:"subfolder_count"`
	TotalBytes     int64  `json:"total_bytes"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

// BreadcrumbItem describes one segment of a folder navigation breadcrumb.
type BreadcrumbItem struct {
	ID   *int64 `json:"id"`
	Name string `json:"name"`
}

type createSubfolderReq struct {
	FolderID int64  `json:"folder_id"`
	ParentID *int64 `json:"parent_id"`
	Name     string `json:"name"`
}

type ensureSubfolderReq struct {
	FolderID     int64  `json:"folder_id"`
	ParentID     *int64 `json:"parent_id"`
	RelativePath string `json:"relative_path"`
}

type patchSubfolderReq struct {
	Name            *string `json:"name"`
	TargetFolderID  *int64  `json:"target_folder_id"`
	TargetParentID  *int64  `json:"target_parent_id"`
	MoveToRootSpace bool    `json:"move_to_root"`
}

// ListSubfolders returns child subfolders and breadcrumbs under (folder_id, parent_id).
func (a *App) ListSubfolders(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	q := r.URL.Query()

	folderID, err := strconv.ParseInt(strings.TrimSpace(q.Get("folder_id")), 10, 64)
	if err != nil || folderID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER_ID", "请提供有效的目录 ID")
		return
	}
	visible, _, err := auth.EffectiveFolderPerm(a.DB, u, folderID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权访问该目录")
		return
	}

	var parentID *int64
	if rawParent := strings.TrimSpace(q.Get("parent_id")); rawParent != "" && rawParent != "0" {
		pid, err := strconv.ParseInt(rawParent, 10, 64)
		if err != nil || pid <= 0 {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_PARENT_ID", "无效的父级子目录 ID")
			return
		}
		var subRoot int64
		err = a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, pid).Scan(&subRoot)
		if errors.Is(err, sql.ErrNoRows) || subRoot != folderID {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "子目录不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子目录失败")
			return
		}
		parentID = &pid
	}

	breadcrumbs, err := a.buildBreadcrumbs(folderID, parentID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "生成路径面包屑失败")
		return
	}

	var rows *sql.Rows
	if parentID == nil {
		rows, err = a.DB.Query(`
			SELECT s.id, s.root_folder_id, s.parent_id, s.name, s.created_at, s.updated_at
			FROM subfolders s
			WHERE s.root_folder_id = ? AND s.parent_id IS NULL
			ORDER BY s.name COLLATE NOCASE ASC, s.id ASC
		`, folderID)
	} else {
		rows, err = a.DB.Query(`
			SELECT s.id, s.root_folder_id, s.parent_id, s.name, s.created_at, s.updated_at
			FROM subfolders s
			WHERE s.root_folder_id = ? AND s.parent_id = ?
			ORDER BY s.name COLLATE NOCASE ASC, s.id ASC
		`, folderID, *parentID)
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子目录列表失败")
		return
	}

	items := []SubfolderView{}
	for rows.Next() {
		var sv SubfolderView
		var pid sql.NullInt64
		if err := rows.Scan(&sv.ID, &sv.RootFolderID, &pid, &sv.Name, &sv.CreatedAt, &sv.UpdatedAt); err != nil {
			_ = rows.Close()
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "读取子目录失败")
			return
		}
		if pid.Valid {
			v := pid.Int64
			sv.ParentID = &v
		}
		items = append(items, sv)
	}
	_ = rows.Close()

	for i := range items {
		fc, sc, tb := a.subfolderStats(items[i].ID)
		items[i].FileCount = fc
		items[i].SubfolderCount = sc
		items[i].TotalBytes = tb
	}

	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"subfolders":  items,
		"breadcrumbs": breadcrumbs,
	})
}

// CreateSubfolder creates a single subfolder inside a root space or parent subfolder.
func (a *App) CreateSubfolder(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req createSubfolderReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.FolderID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER_ID", "请选择有效的目录空间")
		return
	}
	if status, code, msg := a.checkFolderUploadTarget(u, req.FolderID); status != 0 {
		middleware.WriteError(w, status, code, msg)
		return
	}
	name, err := validateFolderSegment(req.Name)
	if err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_NAME", err.Error())
		return
	}
	var parentID *int64
	if req.ParentID != nil && *req.ParentID > 0 {
		var pRoot int64
		err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, *req.ParentID).Scan(&pRoot)
		if errors.Is(err, sql.ErrNoRows) || pRoot != req.FolderID {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "父级子目录不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询父级子目录失败")
			return
		}
		pid := *req.ParentID
		parentID = &pid
	}

	now := time.Now().Unix()
	var res sql.Result
	if parentID == nil {
		res, err = a.DB.Exec(
			`INSERT INTO subfolders (root_folder_id, parent_id, name, created_by, created_at, updated_at) VALUES (?, NULL, ?, ?, ?, ?)`,
			req.FolderID, name, u.ID, now, now,
		)
	} else {
		res, err = a.DB.Exec(
			`INSERT INTO subfolders (root_folder_id, parent_id, name, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			req.FolderID, *parentID, name, u.ID, now, now,
		)
	}
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			middleware.WriteError(w, http.StatusConflict, "SUBFOLDER_EXISTS", "当前目录下已存在同名子文件夹")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "创建子文件夹失败")
		return
	}
	id, _ := res.LastInsertId()
	auth.RecordAudit(a.DB, &u.ID, u.Username, "subfolder_create", "subfolder", strconv.FormatInt(id, 10), name, "", clientIP(r), "success")

	middleware.WriteJSON(w, http.StatusCreated, SubfolderView{
		ID:           id,
		RootFolderID: req.FolderID,
		ParentID:     parentID,
		Name:         name,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
}

// EnsureSubfolderPath idempotently creates nested subfolders along relative_path.
func (a *App) EnsureSubfolderPath(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	var req ensureSubfolderReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.FolderID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER_ID", "请选择有效的目录空间")
		return
	}
	if status, code, msg := a.checkFolderUploadTarget(u, req.FolderID); status != 0 {
		middleware.WriteError(w, status, code, msg)
		return
	}
	segs, err := parseRelativeDirSegments(req.RelativePath)
	if err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_PATH", err.Error())
		return
	}
	var baseParent *int64
	if req.ParentID != nil && *req.ParentID > 0 {
		var pRoot int64
		err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, *req.ParentID).Scan(&pRoot)
		if errors.Is(err, sql.ErrNoRows) || pRoot != req.FolderID {
			middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "父级子目录不存在")
			return
		}
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询父级子目录失败")
			return
		}
		pid := *req.ParentID
		baseParent = &pid
	}

	subID, err := a.ensureSubfolderChain(req.FolderID, baseParent, segs, u.ID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "创建子目录路径失败")
		return
	}
	middleware.WriteJSON(w, http.StatusOK, map[string]any{
		"subfolder_id": subID,
	})
}

// UpdateSubfolder renames or moves a subfolder (including updating descendants if moved across root spaces).
func (a *App) UpdateSubfolder(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	subID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || subID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的子目录 ID")
		return
	}

	var req patchSubfolderReq
	if err := decodeJSON(r, &req); err != nil {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}

	var srcRootID int64
	var curParent sql.NullInt64
	var curName string
	var createdAt int64
	err = a.DB.QueryRow(
		`SELECT root_folder_id, parent_id, name, created_at FROM subfolders WHERE id = ?`,
		subID,
	).Scan(&srcRootID, &curParent, &curName, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "子目录不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子目录失败")
		return
	}

	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, srcRootID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible || !perm.CanDelete {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权修改或移动该子文件夹")
		return
	}

	newName := curName
	if req.Name != nil {
		validated, verr := validateFolderSegment(*req.Name)
		if verr != nil {
			middleware.WriteError(w, http.StatusBadRequest, "INVALID_NAME", verr.Error())
			return
		}
		newName = validated
	}

	targetRootID := srcRootID
	var targetParentID *int64
	if curParent.Valid {
		v := curParent.Int64
		targetParentID = &v
	}

	movingLocation := req.TargetFolderID != nil || req.TargetParentID != nil || req.MoveToRootSpace
	if movingLocation {
		if req.TargetFolderID != nil {
			if *req.TargetFolderID <= 0 {
				middleware.WriteError(w, http.StatusBadRequest, "INVALID_FOLDER_ID", "无效的目标目录 ID")
				return
			}
			targetRootID = *req.TargetFolderID
		}
		if status, code, msg := a.checkFolderUploadTarget(u, targetRootID); status != 0 {
			middleware.WriteError(w, status, code, msg)
			return
		}
		if req.MoveToRootSpace {
			targetParentID = nil
		} else if req.TargetParentID != nil {
			if *req.TargetParentID <= 0 {
				targetParentID = nil
			} else {
				var pRoot int64
				err := a.DB.QueryRow(`SELECT root_folder_id FROM subfolders WHERE id = ?`, *req.TargetParentID).Scan(&pRoot)
				if errors.Is(err, sql.ErrNoRows) || pRoot != targetRootID {
					middleware.WriteError(w, http.StatusNotFound, "SUBFOLDER_NOT_FOUND", "目标父级子目录不存在")
					return
				}
				if err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询目标子目录失败")
					return
				}
				// Prevent cycle: target parent cannot be self or descendant of subID.
				descendants, err := a.collectSubtreeIDs(subID)
				if err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "检查目录层级失败")
					return
				}
				for _, did := range descendants {
					if did == *req.TargetParentID {
						middleware.WriteError(w, http.StatusBadRequest, "CYCLE_DETECTED", "不能将文件夹移动到自身或其子文件夹下")
						return
					}
				}
				v := *req.TargetParentID
				targetParentID = &v
			}
		} else if req.TargetFolderID != nil && *req.TargetFolderID != srcRootID {
			targetParentID = nil
		}
	}

	descendants, err := a.collectSubtreeIDs(subID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "遍历子目录失败")
		return
	}

	now := time.Now().Unix()
	tx, err := a.DB.Begin()
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "开启事务失败")
		return
	}
	defer func() { _ = tx.Rollback() }()

	if targetParentID == nil {
		_, err = tx.Exec(
			`UPDATE subfolders SET root_folder_id = ?, parent_id = NULL, name = ?, updated_at = ? WHERE id = ?`,
			targetRootID, newName, now, subID,
		)
	} else {
		_, err = tx.Exec(
			`UPDATE subfolders SET root_folder_id = ?, parent_id = ?, name = ?, updated_at = ? WHERE id = ?`,
			targetRootID, *targetParentID, newName, now, subID,
		)
	}
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			middleware.WriteError(w, http.StatusConflict, "SUBFOLDER_EXISTS", "目标位置已存在同名子文件夹")
			return
		}
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新子文件夹失败")
		return
	}

	if targetRootID != srcRootID {
		for _, did := range descendants {
			if _, err := tx.Exec(`UPDATE subfolders SET root_folder_id = ? WHERE id = ?`, targetRootID, did); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新子目录归属空间失败")
				return
			}
			if _, err := tx.Exec(`UPDATE files SET folder_id = ? WHERE subfolder_id = ?`, targetRootID, did); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新子目录内文件归属失败")
				return
			}
			if _, err := tx.Exec(`UPDATE upload_sessions SET folder_id = ? WHERE subfolder_id = ?`, targetRootID, did); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "更新上传任务归属失败")
				return
			}
		}
	}

	if err := tx.Commit(); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "提交子目录更新失败")
		return
	}

	auth.RecordAudit(a.DB, &u.ID, u.Username, "subfolder_update", "subfolder", strconv.FormatInt(subID, 10), newName, "", clientIP(r), "success")

	fc, sc, tb := a.subfolderStats(subID)
	middleware.WriteJSON(w, http.StatusOK, SubfolderView{
		ID:             subID,
		RootFolderID:   targetRootID,
		ParentID:       targetParentID,
		Name:           newName,
		FileCount:      fc,
		SubfolderCount: sc,
		TotalBytes:     tb,
		CreatedAt:      createdAt,
		UpdatedAt:      now,
	})
}

// DeleteSubfolder recursively deletes a subfolder, its descendant subfolders, and all files inside.
func (a *App) DeleteSubfolder(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFromContext(r.Context())
	subID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || subID <= 0 {
		middleware.WriteError(w, http.StatusBadRequest, "INVALID_ID", "无效的子目录 ID")
		return
	}

	var rootFolderID int64
	var subName string
	var parentNull sql.NullInt64
	err = a.DB.QueryRow(`SELECT root_folder_id, name, parent_id FROM subfolders WHERE id = ?`, subID).Scan(&rootFolderID, &subName, &parentNull)
	if errors.Is(err, sql.ErrNoRows) {
		middleware.WriteError(w, http.StatusNotFound, "NOT_FOUND", "子目录不存在")
		return
	}
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "查询子目录失败")
		return
	}

	visible, perm, err := auth.EffectiveFolderPerm(a.DB, u, rootFolderID)
	if err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "权限校验失败")
		return
	}
	if !visible || !perm.CanDelete {
		middleware.WriteError(w, http.StatusForbidden, "FORBIDDEN", "无权删除该子文件夹")
		return
	}

	loc := a.newLocationResolver()
	var parentPtr *int64
	if parentNull.Valid {
		v := parentNull.Int64
		parentPtr = &v
	}
	parentLoc := loc.Resolve(rootFolderID, parentPtr)

	var snap deleteSnapshot
	if err := a.appendSubtreeDeleteSnapshot(&snap, rootFolderID, subID, loc, map[string]struct{}{}, map[int64]struct{}{}); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "遍历子目录失败")
		return
	}

	if _, err := a.DB.Exec(`DELETE FROM subfolders WHERE id = ?`, subID); err != nil {
		middleware.WriteError(w, http.StatusInternalServerError, "DB_ERROR", "删除子文件夹失败")
		return
	}

	for _, k := range snap.storageKeys {
		a.Storage.RemoveFinalFile(k)
	}
	for _, tp := range snap.tmpPaths {
		a.Storage.RemoveTempFile(tp)
	}

	detailSummary := fmt.Sprintf("空子目录 · 位置：%s", parentLoc)
	if snap.fileCount > 0 || snap.subCount > 1 {
		detailSummary = fmt.Sprintf("共 %d 个文件 · %d 个子目录 · %s · 位置：%s", snap.fileCount, snap.subCount, auth.FormatHumanBytes(snap.totalBytes), parentLoc)
	}
	auth.RecordAuditWithItems(a.DB, &u.ID, u.Username, "subfolder_delete", "subfolder", strconv.FormatInt(subID, 10), subName, detailSummary, clientIP(r), "success", snap.items)
	middleware.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

type deleteSnapshot struct {
	storageKeys []string
	tmpPaths    []string
	items       []auth.AuditLogItem
	fileCount   int64
	subCount    int64
	totalBytes  int64
}

func (a *App) appendSubtreeDeleteSnapshot(
	snap *deleteSnapshot,
	rootFolderID int64,
	rootSubID int64,
	loc *locationResolver,
	seenFiles map[string]struct{},
	seenSubs map[int64]struct{},
) error {
	subIDs, err := a.collectSubtreeIDs(rootSubID)
	if err != nil {
		return err
	}
	for _, sid := range subIDs {
		if _, dup := seenSubs[sid]; dup {
			continue
		}
		seenSubs[sid] = struct{}{}

		var sName string
		var pNull sql.NullInt64
		if err := a.DB.QueryRow(`SELECT name, parent_id FROM subfolders WHERE id = ?`, sid).Scan(&sName, &pNull); err != nil {
			continue
		}
		var pPtr *int64
		if pNull.Valid {
			v := pNull.Int64
			pPtr = &v
		}
		snap.items = append(snap.items, auth.AuditLogItem{
			ItemType: "subfolder",
			ItemName: sName,
			ItemPath: loc.Resolve(rootFolderID, pPtr),
		})
		snap.subCount++

		sidPtr := sid
		subLoc := loc.Resolve(rootFolderID, &sidPtr)
		fRows, err := a.DB.Query(`SELECT id, original_name, size_bytes, storage_key FROM files WHERE subfolder_id = ? ORDER BY id ASC`, sid)
		if err == nil {
			for fRows.Next() {
				var fid, origName, sKey string
				var sz int64
				if fRows.Scan(&fid, &origName, &sz, &sKey) != nil {
					continue
				}
				if _, dup := seenFiles[fid]; dup {
					continue
				}
				seenFiles[fid] = struct{}{}
				snap.storageKeys = append(snap.storageKeys, sKey)
				snap.items = append(snap.items, auth.AuditLogItem{
					ItemType:  "file",
					ItemName:  origName,
					ItemPath:  subLoc,
					SizeBytes: sz,
				})
				snap.fileCount++
				snap.totalBytes += sz
			}
			_ = fRows.Close()
		}

		uRows, err := a.DB.Query(`SELECT temp_path FROM upload_sessions WHERE subfolder_id = ? AND status != 'completed'`, sid)
		if err == nil {
			for uRows.Next() {
				var tp string
				if uRows.Scan(&tp) == nil {
					snap.tmpPaths = append(snap.tmpPaths, tp)
				}
			}
			_ = uRows.Close()
		}
	}
	return nil
}

func (a *App) ensureSubfolderChain(rootFolderID int64, baseParent *int64, segments []string, userID int64) (*int64, error) {
	curParent := baseParent
	for _, seg := range segments {
		var foundID int64
		var err error
		if curParent == nil {
			err = a.DB.QueryRow(
				`SELECT id FROM subfolders WHERE root_folder_id = ? AND parent_id IS NULL AND LOWER(name) = LOWER(?) LIMIT 1`,
				rootFolderID, seg,
			).Scan(&foundID)
		} else {
			err = a.DB.QueryRow(
				`SELECT id FROM subfolders WHERE parent_id = ? AND LOWER(name) = LOWER(?) LIMIT 1`,
				*curParent, seg,
			).Scan(&foundID)
		}
		if err == nil {
			idCopy := foundID
			curParent = &idCopy
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}

		now := time.Now().Unix()
		var res sql.Result
		if curParent == nil {
			res, err = a.DB.Exec(
				`INSERT INTO subfolders (root_folder_id, parent_id, name, created_by, created_at, updated_at) VALUES (?, NULL, ?, ?, ?, ?)`,
				rootFolderID, seg, userID, now, now,
			)
		} else {
			res, err = a.DB.Exec(
				`INSERT INTO subfolders (root_folder_id, parent_id, name, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
				rootFolderID, *curParent, seg, userID, now, now,
			)
		}
		if err != nil {
			// Handle concurrent folder upload initialization safely.
			if strings.Contains(err.Error(), "UNIQUE") {
				if curParent == nil {
					err = a.DB.QueryRow(
						`SELECT id FROM subfolders WHERE root_folder_id = ? AND parent_id IS NULL AND LOWER(name) = LOWER(?) LIMIT 1`,
						rootFolderID, seg,
					).Scan(&foundID)
				} else {
					err = a.DB.QueryRow(
						`SELECT id FROM subfolders WHERE parent_id = ? AND LOWER(name) = LOWER(?) LIMIT 1`,
						*curParent, seg,
					).Scan(&foundID)
				}
				if err == nil {
					idCopy := foundID
					curParent = &idCopy
					continue
				}
			}
			return nil, err
		}
		newID, _ := res.LastInsertId()
		curParent = &newID
	}
	return curParent, nil
}

func (a *App) collectSubtreeIDs(rootSubID int64) ([]int64, error) {
	rows, err := a.DB.Query(`
		WITH RECURSIVE sub_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT s.id FROM subfolders s JOIN sub_tree st ON s.parent_id = st.id
		)
		SELECT id FROM sub_tree
	`, rootSubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (a *App) subfolderStats(subID int64) (fileCount int64, subfolderCount int64, totalBytes int64) {
	_ = a.DB.QueryRow(`
		WITH RECURSIVE sub_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT s.id FROM subfolders s JOIN sub_tree st ON s.parent_id = st.id
		)
		SELECT
			(SELECT COUNT(*) FROM files WHERE subfolder_id IN (SELECT id FROM sub_tree)),
			(SELECT COUNT(*) - 1 FROM sub_tree),
			(SELECT COALESCE(SUM(size_bytes), 0) FROM files WHERE subfolder_id IN (SELECT id FROM sub_tree))
	`, subID).Scan(&fileCount, &subfolderCount, &totalBytes)
	return fileCount, subfolderCount, totalBytes
}

func (a *App) buildBreadcrumbs(rootFolderID int64, subfolderID *int64) ([]BreadcrumbItem, error) {
	var rootName string
	if err := a.DB.QueryRow(`SELECT name FROM folders WHERE id = ?`, rootFolderID).Scan(&rootName); err != nil {
		return nil, err
	}
	crumbs := []BreadcrumbItem{{ID: nil, Name: rootName}}
	if subfolderID == nil {
		return crumbs, nil
	}
	var chain []BreadcrumbItem
	cur := *subfolderID
	for cur > 0 {
		var name string
		var pid sql.NullInt64
		if err := a.DB.QueryRow(`SELECT name, parent_id FROM subfolders WHERE id = ?`, cur).Scan(&name, &pid); err != nil {
			break
		}
		idCopy := cur
		chain = append(chain, BreadcrumbItem{ID: &idCopy, Name: name})
		if !pid.Valid {
			break
		}
		cur = pid.Int64
	}
	for i := len(chain) - 1; i >= 0; i-- {
		crumbs = append(crumbs, chain[i])
	}
	return crumbs, nil
}

func (a *App) buildSubfolderPathString(subfolderID *int64) string {
	if subfolderID == nil || *subfolderID <= 0 {
		return ""
	}
	var parts []string
	cur := *subfolderID
	for cur > 0 {
		var name string
		var pid sql.NullInt64
		if err := a.DB.QueryRow(`SELECT name, parent_id FROM subfolders WHERE id = ?`, cur).Scan(&name, &pid); err != nil {
			break
		}
		parts = append(parts, name)
		if !pid.Valid {
			break
		}
		cur = pid.Int64
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, " / ")
}

