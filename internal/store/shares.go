package store

import (
	"database/sql"
	"errors"
)

type Share struct {
	Token     string `json:"token"`
	MessageID int64  `json:"messageId"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

// CreateShare creates a share row only when the message exists in this space.
func (ss SpaceStore) CreateShare(token string, messageID int64, createdAt, expiresAt int64) (*Share, bool, error) {
	if err := ss.validate(); err != nil {
		return nil, false, err
	}
	res, err := ss.store.db.Exec(
		`INSERT INTO shares (token, message_id, created_at, expires_at)
		 SELECT ?, id, ?, ? FROM messages WHERE id = ? AND space_id = ?`,
		token, createdAt, expiresAt, messageID, ss.spaceID,
	)
	if err != nil {
		return nil, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if affected == 0 {
		return nil, false, nil
	}
	return &Share{
		Token:     token,
		MessageID: messageID,
		CreatedAt: createdAt,
		ExpiresAt: expiresAt,
	}, true, nil
}

func (ss SpaceStore) ListSharesForMessage(messageID int64, nowMs int64) ([]Share, error) {
	if err := ss.validate(); err != nil {
		return nil, err
	}
	rows, err := ss.store.db.Query(
		`SELECT s.token, s.message_id, s.created_at, s.expires_at
		 FROM shares s
		 JOIN messages m ON m.id = s.message_id
		 WHERE s.message_id = ? AND m.space_id = ? AND s.expires_at > ?
		 ORDER BY s.created_at DESC`,
		messageID, ss.spaceID, nowMs,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	shares := []Share{}
	for rows.Next() {
		share, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		shares = append(shares, share)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return shares, nil
}

func (ss SpaceStore) DeleteShare(token string) (bool, error) {
	if err := ss.validate(); err != nil {
		return false, err
	}
	res, err := ss.store.db.Exec(
		`DELETE FROM shares
		 WHERE token = ?
		   AND EXISTS (SELECT 1 FROM messages m WHERE m.id = shares.message_id AND m.space_id = ?)`,
		token, ss.spaceID,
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

func (ss SpaceStore) DeleteSharesForMessage(messageID int64) (int64, error) {
	if err := ss.validate(); err != nil {
		return 0, err
	}
	res, err := ss.store.db.Exec(
		`DELETE FROM shares
		 WHERE message_id = ?
		   AND EXISTS (SELECT 1 FROM messages m WHERE m.id = shares.message_id AND m.space_id = ?)`,
		messageID, ss.spaceID,
	)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return affected, nil
}

// ResolvePublicShare resolves a public share link globally across spaces. The
// returned message never serializes its space ID.
func (s *Store) ResolvePublicShare(token string, nowMs int64) (*Share, *Message, error) {
	row := s.db.QueryRow(
		`SELECT s.token, s.message_id, s.created_at, s.expires_at,
		        m.id, m.space_id, m.type, m.content, m.file_name, m.file_path,
		        m.file_size, m.mime_type, m.width, m.height, m.device,
		        m.pinned, m.todo, m.completed, m.created_at, m.updated_at, m.expires_at, m.sort_order
		 FROM shares s
		 JOIN messages m ON m.id = s.message_id
		 WHERE s.token = ?
		   AND NOT EXISTS (SELECT 1 FROM spaces sp WHERE sp.space_id = m.space_id AND sp.disabled = 1)`,
		token,
	)
	var share Share
	var m Message
	var pinnedInt, todoInt, completedInt int
	var exp sql.NullInt64
	err := row.Scan(
		&share.Token, &share.MessageID, &share.CreatedAt, &share.ExpiresAt,
		&m.ID, &m.SpaceID, &m.Type, &m.Content, &m.FileName, &m.FilePath,
		&m.FileSize, &m.MimeType, &m.Width, &m.Height, &m.Device,
		&pinnedInt, &todoInt, &completedInt, &m.CreatedAt, &m.UpdatedAt, &exp, &m.SortOrder,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	m.Pinned = pinnedInt != 0
	m.IsTodo = todoInt != 0
	m.Completed = completedInt != 0
	if exp.Valid {
		v := exp.Int64
		m.ExpiresAt = &v
	}
	if share.ExpiresAt <= nowMs {
		if _, err := s.db.Exec(`DELETE FROM shares WHERE token = ?`, token); err != nil {
			return nil, nil, err
		}
		return nil, nil, nil
	}
	msgs := []Message{m}
	if err := s.hydrateMessages(msgs); err != nil {
		return nil, nil, err
	}
	return &share, &msgs[0], nil
}

func (s *Store) ResolvePublicShareAttachment(token string, attID int64, nowMs int64) (*Attachment, error) {
	att, _, err := s.ResolvePublicShareAttachmentWithSpace(token, attID, nowMs)
	return att, err
}

func (s *Store) ResolvePublicShareAttachmentWithSpace(token string, attID int64, nowMs int64) (*Attachment, string, error) {
	row := s.db.QueryRow(
		`SELECT a.id, a.message_id, a.file_name, a.file_path, a.file_size,
		        a.mime_type, a.width, a.height, a.sort_order, m.space_id
		 FROM shares s
		 JOIN messages m ON m.id = s.message_id
		 JOIN attachments a ON a.message_id = m.id
		 WHERE s.token = ?
		   AND a.id = ?
		   AND s.expires_at > ?
		   AND NOT EXISTS (SELECT 1 FROM spaces sp WHERE sp.space_id = m.space_id AND sp.disabled = 1)`,
		token, attID, nowMs,
	)
	var att Attachment
	var spaceID string
	err := row.Scan(
		&att.ID, &att.MessageID, &att.FileName, &att.FilePath, &att.FileSize,
		&att.MimeType, &att.Width, &att.Height, &att.SortOrder, &spaceID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	att.Type = attachmentTypeForMIME(att.MimeType)
	return &att, spaceID, nil
}

func (s *Store) PruneExpiredShares(nowMs int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM shares WHERE expires_at <= ?`, nowMs)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return affected, nil
}

func scanShare(r rowScanner) (Share, error) {
	var share Share
	err := r.Scan(&share.Token, &share.MessageID, &share.CreatedAt, &share.ExpiresAt)
	if err != nil {
		return share, err
	}
	return share, nil
}
