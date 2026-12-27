package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"tooko/internal/config"
)

var ErrRequestNotPending = errors.New("retention request is not pending")

const aliasedExpirablePredicate = `m.file_path != '' AND m.expires_at IS NOT NULL AND m.pinned = 0 AND NOT (m.todo = 1 AND m.completed = 0)`

type SpacePolicyOverride struct {
	SpaceID           string `json:"spaceId"`
	FileRetentionDays *int   `json:"fileRetentionDays,omitempty"`
	MaxStorageMB      *int64 `json:"maxStorageMB,omitempty"`
	UpdatedAt         int64  `json:"updatedAt"`
}

type RetentionRequest struct {
	ID            int64  `json:"id"`
	SpaceID       string `json:"spaceId"`
	RequestedDays int    `json:"requestedDays"`
	Note          string `json:"note"`
	Status        string `json:"status"`
	CreatedAt     int64  `json:"createdAt"`
	ResolvedAt    int64  `json:"resolvedAt,omitempty"`
}

type StorageBucket struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

type LargestItem struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Remark          string `json:"remark,omitempty"`
	FileSize        int64  `json:"fileSize"`
	AttachmentCount int    `json:"attachmentCount"`
	Kept            bool   `json:"kept"`
	ExpiresAt       *int64 `json:"expiresAt,omitempty"`
}

type StorageSummary struct {
	TotalBytes int64         `json:"totalBytes"`
	Images     StorageBucket `json:"images"`
	Files      StorageBucket `json:"files"`
	Kept       StorageBucket `json:"kept"`
	Expirable  StorageBucket `json:"expirable"`
	Largest    []LargestItem `json:"largest"`
}

func (s *Store) GetSpacePolicyOverride(spaceID string) (*SpacePolicyOverride, error) {
	if spaceID == "" {
		return nil, errEmptySpaceID
	}
	var ov SpacePolicyOverride
	var retention sql.NullInt64
	var maxStorage sql.NullInt64
	err := s.db.QueryRow(
		`SELECT space_id, file_retention_days, max_storage_mb, updated_at
		 FROM space_policies WHERE space_id = ?`,
		spaceID,
	).Scan(&ov.SpaceID, &retention, &maxStorage, &ov.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if retention.Valid {
		v := int(retention.Int64)
		ov.FileRetentionDays = &v
	}
	if maxStorage.Valid {
		v := maxStorage.Int64
		ov.MaxStorageMB = &v
	}
	return &ov, nil
}

func (s *Store) ListSpacePolicyOverrides() (map[string]SpacePolicyOverride, error) {
	rows, err := s.db.Query(
		`SELECT space_id, file_retention_days, max_storage_mb, updated_at FROM space_policies`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]SpacePolicyOverride)
	for rows.Next() {
		var ov SpacePolicyOverride
		var retention sql.NullInt64
		var maxStorage sql.NullInt64
		if err := rows.Scan(&ov.SpaceID, &retention, &maxStorage, &ov.UpdatedAt); err != nil {
			return nil, err
		}
		if retention.Valid {
			v := int(retention.Int64)
			ov.FileRetentionDays = &v
		}
		if maxStorage.Valid {
			v := maxStorage.Int64
			ov.MaxStorageMB = &v
		}
		out[ov.SpaceID] = ov
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SetSpacePolicyOverride updates persisted per-space policy overrides while
// preserving omitted fields. Explicit clear flags set the corresponding column
// to NULL, and the row is deleted once both columns are NULL.
func (s *Store) SetSpacePolicyOverride(spaceID string, retentionDays *int, maxStorageMB *int64, clearRetention, clearMaxStorage bool, updatedAt int64) error {
	if spaceID == "" {
		return errEmptySpaceID
	}
	if retentionDays != nil && (*retentionDays < 0 || *retentionDays > 36500) {
		return fmt.Errorf("fileRetentionDays must be between 0 and 36500")
	}
	if maxStorageMB != nil && *maxStorageMB < 0 {
		return fmt.Errorf("maxStorageMB must be >= 0")
	}
	if maxStorageMB != nil && *maxStorageMB > config.MaxStorageMBLimit {
		return fmt.Errorf("maxStorageMB must be <= %d", config.MaxStorageMBLimit)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var existingRet sql.NullInt64
	var existingMax sql.NullInt64
	err = tx.QueryRow(
		`SELECT file_retention_days, max_storage_mb FROM space_policies WHERE space_id = ?`,
		spaceID,
	).Scan(&existingRet, &existingMax)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	nextRet := existingRet
	nextMax := existingMax
	if clearRetention {
		nextRet = sql.NullInt64{}
	} else if retentionDays != nil {
		nextRet = sql.NullInt64{Int64: int64(*retentionDays), Valid: true}
	}
	if clearMaxStorage {
		nextMax = sql.NullInt64{}
	} else if maxStorageMB != nil {
		nextMax = sql.NullInt64{Int64: *maxStorageMB, Valid: true}
	}

	if !nextRet.Valid && !nextMax.Valid {
		_, err = tx.Exec(`DELETE FROM space_policies WHERE space_id = ?`, spaceID)
	} else {
		var retArg any
		if nextRet.Valid {
			retArg = nextRet.Int64
		}
		var maxArg any
		if nextMax.Valid {
			maxArg = nextMax.Int64
		}
		_, err = tx.Exec(
			`INSERT INTO space_policies (space_id, file_retention_days, max_storage_mb, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT(space_id) DO UPDATE SET
			   file_retention_days = excluded.file_retention_days,
			   max_storage_mb = excluded.max_storage_mb,
			   updated_at = excluded.updated_at`,
			spaceID, retArg, maxArg, updatedAt,
		)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// SetSpacePolicyAndApply persists a per-space policy override and, when
// applyExisting is true, re-expires existing expirable attachments in the same
// SQLite transaction. effectiveRetention falls back to baseRetentionDays when
// no retention override remains.
func (s *Store) SetSpacePolicyAndApply(spaceID string, retentionDays *int, maxStorageMB *int64, clearRetention, clearMaxStorage bool, baseRetentionDays int, applyExisting bool, nowMs int64) (effectiveRetention int, applied int64, err error) {
	effectiveRetention = baseRetentionDays
	if spaceID == "" {
		return effectiveRetention, 0, errEmptySpaceID
	}
	if retentionDays != nil && (*retentionDays < 0 || *retentionDays > 36500) {
		return effectiveRetention, 0, fmt.Errorf("fileRetentionDays must be between 0 and 36500")
	}
	if maxStorageMB != nil && *maxStorageMB < 0 {
		return effectiveRetention, 0, fmt.Errorf("maxStorageMB must be >= 0")
	}
	if maxStorageMB != nil && *maxStorageMB > config.MaxStorageMBLimit {
		return effectiveRetention, 0, fmt.Errorf("maxStorageMB must be <= %d", config.MaxStorageMBLimit)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return effectiveRetention, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingRet sql.NullInt64
	var existingMax sql.NullInt64
	err = tx.QueryRow(
		`SELECT file_retention_days, max_storage_mb FROM space_policies WHERE space_id = ?`,
		spaceID,
	).Scan(&existingRet, &existingMax)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return effectiveRetention, 0, err
	}

	nextRet := existingRet
	nextMax := existingMax
	if clearRetention {
		nextRet = sql.NullInt64{}
	} else if retentionDays != nil {
		nextRet = sql.NullInt64{Int64: int64(*retentionDays), Valid: true}
	}
	if clearMaxStorage {
		nextMax = sql.NullInt64{}
	} else if maxStorageMB != nil {
		nextMax = sql.NullInt64{Int64: *maxStorageMB, Valid: true}
	}

	if !nextRet.Valid && !nextMax.Valid {
		_, err = tx.Exec(`DELETE FROM space_policies WHERE space_id = ?`, spaceID)
	} else {
		var retArg any
		if nextRet.Valid {
			retArg = nextRet.Int64
		}
		var maxArg any
		if nextMax.Valid {
			maxArg = nextMax.Int64
		}
		_, err = tx.Exec(
			`INSERT INTO space_policies (space_id, file_retention_days, max_storage_mb, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT(space_id) DO UPDATE SET
			   file_retention_days = excluded.file_retention_days,
			   max_storage_mb = excluded.max_storage_mb,
			   updated_at = excluded.updated_at`,
			spaceID, retArg, maxArg, nowMs,
		)
	}
	if err != nil {
		return effectiveRetention, 0, err
	}

	if nextRet.Valid {
		effectiveRetention = int(nextRet.Int64)
	}

	if applyExisting {
		if effectiveRetention < 0 || effectiveRetention > 36500 {
			return baseRetentionDays, 0, fmt.Errorf("fileRetentionDays must be between 0 and 36500")
		}
		var expiresAt any
		if effectiveRetention > 0 {
			expiresAt = nowMs + int64(effectiveRetention)*86400000
		}
		res, err := tx.Exec(
			`UPDATE messages SET expires_at = ? WHERE space_id = ? AND `+expirablePredicate,
			expiresAt, spaceID,
		)
		if err != nil {
			return baseRetentionDays, 0, err
		}
		applied, err = res.RowsAffected()
		if err != nil {
			return baseRetentionDays, 0, err
		}
	}

	if err := tx.Commit(); err != nil {
		return baseRetentionDays, 0, err
	}
	return effectiveRetention, applied, nil
}

// ApplyRetentionToExistingExpirable updates expires_at for all canonical
// expirable attachments in spaceID. newDays == 0 makes them permanent.
func (s *Store) ApplyRetentionToExistingExpirable(spaceID string, newDays int, nowMs int64) (int64, error) {
	if spaceID == "" {
		return 0, errEmptySpaceID
	}
	if newDays < 0 || newDays > 36500 {
		return 0, fmt.Errorf("fileRetentionDays must be between 0 and 36500")
	}
	var expiresAt any
	if newDays > 0 {
		expiresAt = nowMs + int64(newDays)*86400000
	}
	res, err := s.db.Exec(
		`UPDATE messages SET expires_at = ? WHERE space_id = ? AND `+expirablePredicate,
		expiresAt, spaceID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) SpaceUsedBytesMap() (map[string]int64, error) {
	rows, err := s.db.Query(
		`SELECT space_id, COALESCE(SUM(file_size), 0) FROM messages GROUP BY space_id`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var spaceID string
		var used int64
		if err := rows.Scan(&spaceID, &used); err != nil {
			return nil, err
		}
		out[spaceID] = used
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// UsedBytes returns the total attachment bytes currently stored in this space.
func (ss SpaceStore) UsedBytes() (int64, error) {
	if err := ss.validate(); err != nil {
		return 0, err
	}
	var used int64
	err := ss.store.db.QueryRow(
		`SELECT COALESCE(SUM(file_size), 0) FROM messages WHERE space_id = ?`,
		ss.spaceID,
	).Scan(&used)
	return used, err
}

// CleanupOrphanFiles removes files older than minAge that are not referenced by
// any message or attachment row, and prunes empty YYYY-MM directories.
func (s *Store) CleanupOrphanFiles(minAge time.Duration) (int, error) {
	cutoff := time.Now().Add(-minAge)
	absFilesDir, err := filepath.Abs(s.filesDir)
	if err != nil {
		return 0, err
	}

	type orphanCandidate struct {
		absPath string
		relPath string
	}
	var candidates []orphanCandidate
	err = filepath.WalkDir(absFilesDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if !info.ModTime().Before(cutoff) {
			return nil
		}
		rel, err := filepath.Rel(absFilesDir, p)
		if err != nil {
			return err
		}
		candidates = append(candidates, orphanCandidate{
			absPath: p,
			relPath: filepath.ToSlash(rel),
		})
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	if len(candidates) > 0 {
		rows, err := s.db.Query(
			`SELECT file_path FROM messages WHERE file_path != ''
			 UNION
			 SELECT file_path FROM attachments WHERE file_path != ''`,
		)
		if err != nil {
			return 0, err
		}
		referenced := make(map[string]struct{})
		for rows.Next() {
			var filePath string
			if err := rows.Scan(&filePath); err != nil {
				_ = rows.Close()
				return 0, err
			}
			referenced[filepath.ToSlash(filePath)] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if err := rows.Close(); err != nil {
			return 0, err
		}

		for _, candidate := range candidates {
			if _, ok := referenced[candidate.relPath]; ok {
				continue
			}
			if err := os.Remove(candidate.absPath); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return removed, err
			}
			removed++
		}
	}

	if entries, err := os.ReadDir(absFilesDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !isYearMonthDirName(entry.Name()) {
				continue
			}
			_ = os.Remove(filepath.Join(absFilesDir, entry.Name()))
		}
	}

	return removed, nil
}

func isYearMonthDirName(name string) bool {
	if len(name) != 7 || name[4] != '-' {
		return false
	}
	for i := 0; i < len(name); i++ {
		if i == 4 {
			continue
		}
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

func scanRetentionRequest(r rowScanner) (RetentionRequest, error) {
	var req RetentionRequest
	err := r.Scan(&req.ID, &req.SpaceID, &req.RequestedDays, &req.Note, &req.Status, &req.CreatedAt, &req.ResolvedAt)
	return req, err
}

func (s *Store) GetPendingRetentionRequest(spaceID string) (*RetentionRequest, error) {
	if spaceID == "" {
		return nil, errEmptySpaceID
	}
	row := s.db.QueryRow(
		`SELECT id, space_id, requested_days, note, status, created_at, resolved_at
		 FROM retention_requests WHERE space_id = ? AND status = 'pending'`,
		spaceID,
	)
	req, err := scanRetentionRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &req, nil
}

func (s *Store) ListPendingRetentionRequests() ([]RetentionRequest, error) {
	rows, err := s.db.Query(
		`SELECT id, space_id, requested_days, note, status, created_at, resolved_at
		 FROM retention_requests WHERE status = 'pending'
		 ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]RetentionRequest, 0)
	for rows.Next() {
		req, err := scanRetentionRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) CountPendingRetentionRequests() (int64, error) {
	var count int64
	err := s.db.QueryRow(`SELECT COUNT(*) FROM retention_requests WHERE status = 'pending'`).Scan(&count)
	return count, err
}

// UpsertPendingRetentionRequest cancels any pending request for spaceID and
// inserts a fresh pending request with a new ID.
func (s *Store) UpsertPendingRetentionRequest(spaceID string, requestedDays int, note string, nowMs int64) (*RetentionRequest, error) {
	if spaceID == "" {
		return nil, errEmptySpaceID
	}
	if requestedDays < 0 || requestedDays > 3650 {
		return nil, fmt.Errorf("requestedDays must be between 0 and 3650")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`UPDATE retention_requests SET status = 'cancelled', resolved_at = ?
		 WHERE space_id = ? AND status = 'pending'`,
		nowMs, spaceID,
	); err != nil {
		return nil, err
	}
	res, err := tx.Exec(
		`INSERT INTO retention_requests (space_id, requested_days, note, status, created_at, resolved_at)
		 VALUES (?, ?, ?, 'pending', ?, 0)`,
		spaceID, requestedDays, note, nowMs,
	)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &RetentionRequest{
		ID:            id,
		SpaceID:       spaceID,
		RequestedDays: requestedDays,
		Note:          note,
		Status:        "pending",
		CreatedAt:     nowMs,
	}, nil
}

func (s *Store) CancelPendingRetentionRequest(spaceID string, nowMs int64) (bool, error) {
	if spaceID == "" {
		return false, errEmptySpaceID
	}
	res, err := s.db.Exec(
		`UPDATE retention_requests SET status = 'cancelled', resolved_at = ?
		 WHERE space_id = ? AND status = 'pending'`,
		nowMs, spaceID,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// ResolveRetentionRequest atomically resolves a pending request. Approving
// also persists the requested retention override in space_policies within the
// same transaction.
func (s *Store) ResolveRetentionRequest(reqID int64, decision string, nowMs int64) (*RetentionRequest, error) {
	var resolvedStatus string
	switch decision {
	case "approve", "approved":
		resolvedStatus = "approved"
	case "reject", "rejected":
		resolvedStatus = "rejected"
	default:
		return nil, fmt.Errorf("invalid decision %q", decision)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	req, err := scanRetentionRequest(tx.QueryRow(
		`SELECT id, space_id, requested_days, note, status, created_at, resolved_at
		 FROM retention_requests WHERE id = ?`,
		reqID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRequestNotPending
	}
	if err != nil {
		return nil, err
	}
	if req.Status != "pending" {
		return nil, ErrRequestNotPending
	}

	res, err := tx.Exec(
		`UPDATE retention_requests SET status = ?, resolved_at = ?
		 WHERE id = ? AND status = 'pending'`,
		resolvedStatus, nowMs, reqID,
	)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, ErrRequestNotPending
	}

	if resolvedStatus == "approved" {
		if _, err := tx.Exec(
			`INSERT INTO space_policies (space_id, file_retention_days, max_storage_mb, updated_at)
			 VALUES (?, ?, NULL, ?)
			 ON CONFLICT(space_id) DO UPDATE SET
			   file_retention_days = excluded.file_retention_days,
			   updated_at = excluded.updated_at`,
			req.SpaceID, req.RequestedDays, nowMs,
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	req.Status = resolvedStatus
	req.ResolvedAt = nowMs
	return &req, nil
}

// StorageSummary aggregates attachment bytes, message keep/expirable buckets,
// and the largest attachment cards in this space.
func (ss SpaceStore) StorageSummary(topN int) (StorageSummary, error) {
	if err := ss.validate(); err != nil {
		return StorageSummary{}, err
	}
	if topN <= 0 {
		topN = 6
	}
	tx, err := ss.store.db.Begin()
	if err != nil {
		return StorageSummary{}, err
	}
	defer func() { _ = tx.Rollback() }()
	summary := StorageSummary{Largest: []LargestItem{}}

	if err := tx.QueryRow(
		`SELECT COALESCE(SUM(file_size), 0) FROM messages WHERE space_id = ?`,
		ss.spaceID,
	).Scan(&summary.TotalBytes); err != nil {
		return StorageSummary{}, err
	}

	attRows, err := tx.Query(
		`SELECT a.mime_type, a.file_size
		 FROM attachments a
		 JOIN messages m ON m.id = a.message_id
		 WHERE m.space_id = ?`,
		ss.spaceID,
	)
	if err != nil {
		return StorageSummary{}, err
	}
	for attRows.Next() {
		var mimeType string
		var size int64
		if err := attRows.Scan(&mimeType, &size); err != nil {
			_ = attRows.Close()
			return StorageSummary{}, err
		}
		if IsSafeRasterImageMIME(mimeType) {
			summary.Images.Count++
			summary.Images.Bytes += size
		} else {
			summary.Files.Count++
			summary.Files.Bytes += size
		}
	}
	if err := attRows.Err(); err != nil {
		_ = attRows.Close()
		return StorageSummary{}, err
	}
	if err := attRows.Close(); err != nil {
		return StorageSummary{}, err
	}

	if err := tx.QueryRow(
		`SELECT
			COALESCE(SUM(CASE WHEN `+expirablePredicate+` THEN 0 ELSE 1 END), 0),
			COALESCE(SUM(CASE WHEN `+expirablePredicate+` THEN 0 ELSE file_size END), 0),
			COALESCE(SUM(CASE WHEN `+expirablePredicate+` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN `+expirablePredicate+` THEN file_size ELSE 0 END), 0)
		 FROM messages
		 WHERE space_id = ? AND file_path != ''`,
		ss.spaceID,
	).Scan(
		&summary.Kept.Count, &summary.Kept.Bytes,
		&summary.Expirable.Count, &summary.Expirable.Bytes,
	); err != nil {
		return StorageSummary{}, err
	}

	largestRows, err := tx.Query(
		`SELECT m.id, m.file_name, m.content, m.file_size, m.pinned, m.todo, m.completed, m.expires_at,
		        (SELECT COUNT(*) FROM attachments a WHERE a.message_id = m.id)
		 FROM messages m
		 WHERE m.space_id = ? AND m.file_path != ''
		 ORDER BY m.file_size DESC, m.id DESC
		 LIMIT ?`,
		ss.spaceID, topN,
	)
	if err != nil {
		return StorageSummary{}, err
	}
	for largestRows.Next() {
		var item LargestItem
		var pinnedInt int
		var todoInt int
		var completedInt int
		var exp sql.NullInt64
		if err := largestRows.Scan(
			&item.ID, &item.Name, &item.Remark, &item.FileSize,
			&pinnedInt, &todoInt, &completedInt, &exp, &item.AttachmentCount,
		); err != nil {
			_ = largestRows.Close()
			return StorageSummary{}, err
		}
		if exp.Valid {
			v := exp.Int64
			item.ExpiresAt = &v
		}
		item.Kept = pinnedInt != 0 || !exp.Valid || (todoInt != 0 && completedInt == 0)
		summary.Largest = append(summary.Largest, item)
	}
	if err := largestRows.Err(); err != nil {
		_ = largestRows.Close()
		return StorageSummary{}, err
	}
	if err := largestRows.Close(); err != nil {
		return StorageSummary{}, err
	}

	if err := tx.Commit(); err != nil {
		return StorageSummary{}, err
	}
	return summary, nil
}

// DeleteExpirableAttachments deletes every canonical expirable message in this
// space inside one transaction and returns its IDs, deduplicated disk paths,
// and freed message bytes.
func (ss SpaceStore) DeleteExpirableAttachments() (ids []int64, paths []string, deletedBytes int64, err error) {
	if err := ss.validate(); err != nil {
		return nil, nil, 0, err
	}
	tx, err := ss.store.db.Begin()
	if err != nil {
		return nil, nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	ids = []int64{}
	paths = []string{}
	seenPaths := make(map[string]struct{})

	rows, err := tx.Query(
		`SELECT id, file_path, file_size FROM messages
		 WHERE space_id = ? AND `+expirablePredicate+`
		 ORDER BY id ASC`,
		ss.spaceID,
	)
	if err != nil {
		return nil, nil, 0, err
	}
	for rows.Next() {
		var id int64
		var fp string
		var size int64
		if err := rows.Scan(&id, &fp, &size); err != nil {
			_ = rows.Close()
			return nil, nil, 0, err
		}
		ids = append(ids, id)
		deletedBytes += size
		appendUniquePath(&paths, seenPaths, fp)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, 0, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, 0, err
	}
	if len(ids) == 0 {
		return ids, paths, 0, nil
	}

	childRows, err := tx.Query(
		`SELECT a.file_path
		 FROM attachments a
		 JOIN messages m ON m.id = a.message_id
		 WHERE m.space_id = ? AND `+aliasedExpirablePredicate+`
		 ORDER BY a.id ASC`,
		ss.spaceID,
	)
	if err != nil {
		return nil, nil, 0, err
	}
	for childRows.Next() {
		var fp string
		if err := childRows.Scan(&fp); err != nil {
			_ = childRows.Close()
			return nil, nil, 0, err
		}
		appendUniquePath(&paths, seenPaths, fp)
	}
	if err := childRows.Err(); err != nil {
		_ = childRows.Close()
		return nil, nil, 0, err
	}
	if err := childRows.Close(); err != nil {
		return nil, nil, 0, err
	}

	if _, err := tx.Exec(
		`DELETE FROM messages WHERE space_id = ? AND `+expirablePredicate,
		ss.spaceID,
	); err != nil {
		return nil, nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, 0, err
	}
	return ids, paths, deletedBytes, nil
}

func (ss SpaceStore) UpdateMessageExpiry(id int64, expiresAt *int64, updatedAt int64) (*Message, error) {
	if err := ss.validate(); err != nil {
		return nil, err
	}
	var exp sql.NullInt64
	if expiresAt != nil {
		exp = sql.NullInt64{Int64: *expiresAt, Valid: true}
	}
	res, err := ss.store.db.Exec(
		`UPDATE messages SET expires_at = ?, updated_at = ?
		 WHERE id = ? AND space_id = ? AND file_path != ''`,
		exp, updatedAt, id, ss.spaceID,
	)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, nil
	}
	return ss.GetMessage(id)
}

// ExtendMessageExpiry atomically reads the current expiry and increments it by
// extendDays within a single SQLite transaction so concurrent extensions never
// lose an increment.
func (ss SpaceStore) ExtendMessageExpiry(id int64, extendDays int, nowMs int64) (*Message, error) {
	if err := ss.validate(); err != nil {
		return nil, err
	}
	if extendDays <= 0 {
		return nil, fmt.Errorf("extendDays must be positive")
	}
	if extendDays > 3650 {
		extendDays = 3650
	}

	tx, err := ss.store.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var currentExp sql.NullInt64
	var filePath string
	err = tx.QueryRow(
		`SELECT expires_at, file_path FROM messages WHERE id = ? AND space_id = ?`,
		id, ss.spaceID,
	).Scan(&currentExp, &filePath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if filePath != "" && currentExp.Valid {
		base := nowMs
		if currentExp.Int64 > base {
			base = currentExp.Int64
		}
		candidate := base + int64(extendDays)*86400000
		if candidate > currentExp.Int64 {
			if _, err := tx.Exec(
				`UPDATE messages SET expires_at = ?, updated_at = ? WHERE id = ? AND space_id = ?`,
				candidate, nowMs, id, ss.spaceID,
			); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ss.GetMessage(id)
}
