package store

import (
	"database/sql"
	"errors"
)

var (
	ErrInviteUnavailable  = errors.New("space invite is unavailable")
	ErrSpaceExists        = errors.New("space already exists")
	ErrSpaceHasOrphanData = errors.New("space id has orphaned data")
	ErrSpaceNotFound      = errors.New("space not found")
)

const dynamicPasswordAlgo = "pbkdf2-sha256-v1"

type DynamicSpace struct {
	SpaceID        string `json:"spaceId"`
	PasswordHash   []byte `json:"-"`
	PasswordSalt   []byte `json:"-"`
	PasswordIters  int    `json:"-"`
	PasswordAlgo   string `json:"-"`
	SessionVersion int    `json:"-"`
	Disabled       bool   `json:"disabled"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}

type SpaceInvite struct {
	ID                int64  `json:"id"`
	TokenHash         []byte `json:"-"`
	SuggestedSpaceID  string `json:"suggestedSpaceId,omitempty"`
	FileRetentionDays int    `json:"fileRetentionDays"`
	CreatedAt         int64  `json:"createdAt"`
	ExpiresAt         int64  `json:"expiresAt"`
	UsedAt            *int64 `json:"usedAt,omitempty"`
	UsedBySpaceID     string `json:"usedBySpaceId,omitempty"`
	RevokedAt         *int64 `json:"revokedAt,omitempty"`
}

func (s *Store) ListDynamicSpaces() ([]DynamicSpace, error) {
	rows, err := s.db.Query(`
		SELECT space_id, password_hash, password_salt, password_iters,
		       password_algo, session_version, disabled, created_at, updated_at
		FROM spaces
		ORDER BY space_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	spaces := make([]DynamicSpace, 0)
	for rows.Next() {
		ds, err := scanDynamicSpace(rows)
		if err != nil {
			return nil, err
		}
		spaces = append(spaces, ds)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return spaces, nil
}

func (s *Store) GetDynamicSpace(spaceID string) (*DynamicSpace, error) {
	row := s.db.QueryRow(`
		SELECT space_id, password_hash, password_salt, password_iters,
		       password_algo, session_version, disabled, created_at, updated_at
		FROM spaces
		WHERE space_id = ?
	`, spaceID)
	ds, err := scanDynamicSpace(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ds, nil
}

func (s *Store) SpaceHasData(spaceID string) (bool, error) {
	var exists int
	err := s.db.QueryRow(`
		SELECT
			EXISTS(SELECT 1 FROM spaces WHERE space_id = ?) OR
			EXISTS(SELECT 1 FROM messages WHERE space_id = ?) OR
			EXISTS(SELECT 1 FROM space_policies WHERE space_id = ?) OR
			EXISTS(SELECT 1 FROM retention_requests WHERE space_id = ?)
	`, spaceID, spaceID, spaceID, spaceID).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists != 0, nil
}

func (s *Store) CreateSpaceInvite(tokenHash []byte, suggestedSpaceID string, retentionDays int, createdAt, expiresAt int64) (*SpaceInvite, error) {
	res, err := s.db.Exec(`
		INSERT INTO space_invites
			(token_hash, suggested_space_id, file_retention_days, created_at, expires_at)
		VALUES (?, NULLIF(?, ''), ?, ?, ?)
	`, tokenHash, suggestedSpaceID, retentionDays, createdAt, expiresAt)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &SpaceInvite{
		ID:                id,
		TokenHash:         append([]byte(nil), tokenHash...),
		SuggestedSpaceID:  suggestedSpaceID,
		FileRetentionDays: retentionDays,
		CreatedAt:         createdAt,
		ExpiresAt:         expiresAt,
	}, nil
}

func (s *Store) GetActiveSpaceInviteByHash(tokenHash []byte, nowMs int64) (*SpaceInvite, error) {
	row := s.db.QueryRow(`
		SELECT id, token_hash, COALESCE(suggested_space_id, ''), file_retention_days,
		       created_at, expires_at, used_at, COALESCE(used_by_space_id, ''), revoked_at
		FROM space_invites
		WHERE token_hash = ?
		  AND used_at IS NULL
		  AND revoked_at IS NULL
		  AND expires_at > ?
	`, tokenHash, nowMs)
	inv, err := scanSpaceInvite(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &inv, nil
}

func (s *Store) ListActiveSpaceInvites(nowMs int64) ([]SpaceInvite, error) {
	rows, err := s.db.Query(`
		SELECT id, token_hash, COALESCE(suggested_space_id, ''), file_retention_days,
		       created_at, expires_at, used_at, COALESCE(used_by_space_id, ''), revoked_at
		FROM space_invites
		WHERE used_at IS NULL
		  AND revoked_at IS NULL
		  AND expires_at > ?
		ORDER BY created_at DESC, id DESC
	`, nowMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	invites := make([]SpaceInvite, 0)
	for rows.Next() {
		inv, err := scanSpaceInvite(rows)
		if err != nil {
			return nil, err
		}
		invites = append(invites, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return invites, nil
}

func (s *Store) RevokeSpaceInvite(id int64, nowMs int64) (bool, error) {
	res, err := s.db.Exec(`
		UPDATE space_invites
		SET revoked_at = ?
		WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL
	`, nowMs, id)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *Store) PruneInactiveSpaceInvites(cutoffMs int64) (int64, error) {
	res, err := s.db.Exec(`
		DELETE FROM space_invites
		WHERE (used_at IS NOT NULL AND used_at <= ?)
		   OR (revoked_at IS NOT NULL AND revoked_at <= ?)
		   OR expires_at <= ?
	`, cutoffMs, cutoffMs, cutoffMs)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) RedeemSpaceInvite(tokenHash []byte, ds DynamicSpace, nowMs int64) (*DynamicSpace, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var inviteID int64
	var retentionDays int
	err = tx.QueryRow(`
		SELECT id, file_retention_days
		FROM space_invites
		WHERE token_hash = ?
		  AND used_at IS NULL
		  AND revoked_at IS NULL
		  AND expires_at > ?
	`, tokenHash, nowMs).Scan(&inviteID, &retentionDays)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInviteUnavailable
	}
	if err != nil {
		return nil, err
	}

	var exists int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM spaces WHERE space_id = ?)`, ds.SpaceID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists != 0 {
		return nil, ErrSpaceExists
	}

	if err := tx.QueryRow(`
		SELECT
			EXISTS(SELECT 1 FROM messages WHERE space_id = ?) OR
			EXISTS(SELECT 1 FROM space_policies WHERE space_id = ?) OR
			EXISTS(SELECT 1 FROM retention_requests WHERE space_id = ?)
	`, ds.SpaceID, ds.SpaceID, ds.SpaceID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists != 0 {
		return nil, ErrSpaceHasOrphanData
	}

	res, err := tx.Exec(`
		UPDATE space_invites
		SET used_at = ?, used_by_space_id = ?
		WHERE id = ?
		  AND used_at IS NULL
		  AND revoked_at IS NULL
		  AND expires_at > ?
	`, nowMs, ds.SpaceID, inviteID, nowMs)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, ErrInviteUnavailable
	}

	algo := ds.PasswordAlgo
	if algo == "" {
		algo = dynamicPasswordAlgo
	}
	createdAt := ds.CreatedAt
	if createdAt <= 0 {
		createdAt = nowMs
	}
	updatedAt := ds.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = createdAt
	}
	if _, err := tx.Exec(`
		INSERT INTO spaces
			(space_id, password_hash, password_salt, password_iters, password_algo,
			 session_version, disabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, 0, ?, ?)
	`, ds.SpaceID, ds.PasswordHash, ds.PasswordSalt, ds.PasswordIters, algo, createdAt, updatedAt); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(`
		INSERT INTO space_policies (space_id, file_retention_days, max_storage_mb, updated_at)
		VALUES (?, ?, NULL, ?)
	`, ds.SpaceID, retentionDays, updatedAt); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	ds.PasswordAlgo = algo
	ds.SessionVersion = 1
	ds.Disabled = false
	ds.CreatedAt = createdAt
	ds.UpdatedAt = updatedAt
	return &ds, nil
}

func (s *Store) SetDynamicSpaceDisabled(spaceID string, disabled bool, nowMs int64) (*DynamicSpace, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`
		UPDATE spaces
		SET disabled = ?, updated_at = ?, session_version = session_version + 1
		WHERE space_id = ?
	`, boolToInt(disabled), nowMs, spaceID)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, ErrSpaceNotFound
	}

	row := tx.QueryRow(`
		SELECT space_id, password_hash, password_salt, password_iters,
		       password_algo, session_version, disabled, created_at, updated_at
		FROM spaces
		WHERE space_id = ?
	`, spaceID)
	ds, err := scanDynamicSpace(row)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &ds, nil
}

func scanDynamicSpace(r rowScanner) (DynamicSpace, error) {
	var ds DynamicSpace
	var disabled int
	err := r.Scan(
		&ds.SpaceID, &ds.PasswordHash, &ds.PasswordSalt, &ds.PasswordIters,
		&ds.PasswordAlgo, &ds.SessionVersion, &disabled, &ds.CreatedAt, &ds.UpdatedAt,
	)
	if err != nil {
		return ds, err
	}
	ds.PasswordHash = append([]byte(nil), ds.PasswordHash...)
	ds.PasswordSalt = append([]byte(nil), ds.PasswordSalt...)
	ds.Disabled = disabled != 0
	return ds, nil
}

func scanSpaceInvite(r rowScanner) (SpaceInvite, error) {
	var inv SpaceInvite
	var usedAt sql.NullInt64
	var revokedAt sql.NullInt64
	err := r.Scan(
		&inv.ID, &inv.TokenHash, &inv.SuggestedSpaceID, &inv.FileRetentionDays,
		&inv.CreatedAt, &inv.ExpiresAt, &usedAt, &inv.UsedBySpaceID, &revokedAt,
	)
	if err != nil {
		return inv, err
	}
	inv.TokenHash = append([]byte(nil), inv.TokenHash...)
	if usedAt.Valid {
		v := usedAt.Int64
		inv.UsedAt = &v
	}
	if revokedAt.Valid {
		v := revokedAt.Int64
		inv.RevokedAt = &v
	}
	return inv, nil
}
