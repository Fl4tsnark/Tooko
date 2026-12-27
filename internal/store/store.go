package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

const messageColumns = `id, space_id, type, content, file_name, file_path, file_size, mime_type, width, height, device, pinned, todo, completed, created_at, updated_at, expires_at, sort_order`

// expirablePredicate defines attachments that can be cleaned or re-expired:
// attachment messages that have an expiry, are not pinned, and are not active
// (incomplete) todos.
const expirablePredicate = `file_path != '' AND expires_at IS NOT NULL AND pinned = 0 AND NOT (todo = 1 AND completed = 0)`

var errEmptySpaceID = errors.New("empty space id")
var ErrQuotaExceeded = errors.New("space storage quota exceeded")
var ErrInvalidReorder = errors.New("invalid reorder")

type Message struct {
	ID          int64        `json:"id"`
	SpaceID     string       `json:"-"`
	Type        string       `json:"type"` // "text" | "image" | "file"
	Content     string       `json:"content"`
	FileName    string       `json:"fileName,omitempty"`
	FilePath    string       `json:"-"`
	FileSize    int64        `json:"fileSize,omitempty"`
	MimeType    string       `json:"mimeType,omitempty"`
	Width       int          `json:"width,omitempty"`
	Height      int          `json:"height,omitempty"`
	Device      string       `json:"device,omitempty"`
	Pinned      bool         `json:"pinned"`
	SortOrder   int64        `json:"sortOrder"`
	IsTodo      bool         `json:"isTodo"`
	Completed   bool         `json:"completed"`
	CreatedAt   int64        `json:"createdAt"`
	UpdatedAt   int64        `json:"updatedAt,omitempty"`
	ExpiresAt   *int64       `json:"expiresAt,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type Attachment struct {
	ID        int64  `json:"id"`
	MessageID int64  `json:"-"`
	Type      string `json:"type"` // "image" | "file", derived from MimeType
	FileName  string `json:"fileName"`
	FilePath  string `json:"-"`
	FileSize  int64  `json:"fileSize"`
	MimeType  string `json:"mimeType,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	SortOrder int    `json:"sortOrder"`
}

func IsSafeRasterImageMIME(mimeType string) bool {
	base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mimeType)), ";")
	switch strings.TrimSpace(base) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/avif":
		return true
	default:
		return false
	}
}

func attachmentTypeForMIME(mimeType string) string {
	if IsSafeRasterImageMIME(mimeType) {
		return "image"
	}
	return "file"
}

type ListFilter struct {
	Type     string
	Query    string
	BeforeID int64
	AfterID  int64
	Limit    int
}

type Stats struct {
	TotalMessages int64 `json:"totalMessages"`
	TextCount     int64 `json:"textCount"`
	ImageCount    int64 `json:"imageCount"`
	FileCount     int64 `json:"fileCount"`
	TodoCount     int64 `json:"todoCount"`
	TodoDoneCount int64 `json:"todoDoneCount"`
	TotalBytes    int64 `json:"totalBytes"`
}

type DeletedBatch struct {
	IDs   []int64
	Paths []string
}

type Store struct {
	db       *sql.DB
	dataDir  string
	filesDir string
}

// SpaceStore binds all message and share operations to a single space ID.
type SpaceStore struct {
	store   *Store
	spaceID string
}

func (s *Store) ForSpace(spaceID string) SpaceStore {
	return SpaceStore{store: s, spaceID: spaceID}
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	filesDir := filepath.Join(dataDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return nil, fmt.Errorf("create files dir: %w", err)
	}

	dbPath := filepath.Join(dataDir, "tooko.db")
	dsn, err := sqliteDSN(dbPath)
	if err != nil {
		return nil, fmt.Errorf("build sqlite dsn: %w", err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	schema := `
	CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		space_id TEXT NOT NULL DEFAULT 'default',
		type TEXT NOT NULL CHECK(type IN ('text', 'image', 'file', 'todo')),
		content TEXT NOT NULL DEFAULT '',
		file_name TEXT NOT NULL DEFAULT '',
		file_path TEXT NOT NULL DEFAULT '',
		file_size INTEGER NOT NULL DEFAULT 0,
		mime_type TEXT NOT NULL DEFAULT '',
		width INTEGER NOT NULL DEFAULT 0,
		height INTEGER NOT NULL DEFAULT 0,
		device TEXT NOT NULL DEFAULT '',
		pinned INTEGER NOT NULL DEFAULT 0,
		sort_order INTEGER NOT NULL DEFAULT 0,
		todo INTEGER NOT NULL DEFAULT 0,
		completed INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL DEFAULT 0,
		expires_at INTEGER
	);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	// Safe idempotent migrations for existing databases.
	if err := ensureColumn(db, "messages", "space_id", "TEXT NOT NULL DEFAULT 'default'"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "messages", "pinned", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "messages", "updated_at", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "messages", "todo", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "messages", "completed", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateTypeCheckForTodo(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate todo type check: %w", err)
	}
	// Migrate any legacy type='todo' rows into orthogonal todo=1 flag on type='text'.
	if _, err := db.Exec(`UPDATE messages SET todo = 1, type = 'text' WHERE type = 'todo'`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate legacy todo rows: %w", err)
	}
	if err := ensureColumn(db, "messages", "sort_order", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(`UPDATE messages SET sort_order = id WHERE sort_order = 0`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("backfill message sort order: %w", err)
	}

	indexes := `
	CREATE INDEX IF NOT EXISTS idx_messages_space_order ON messages(space_id, completed ASC, pinned DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_space_type_order ON messages(space_id, type, completed ASC, pinned DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_space_todo_order ON messages(space_id, todo, completed ASC, pinned DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_space_order_v2 ON messages(space_id, completed ASC, pinned DESC, sort_order DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_space_type_order_v2 ON messages(space_id, type, completed ASC, pinned DESC, sort_order DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_space_todo_order_v2 ON messages(space_id, todo, completed ASC, pinned DESC, sort_order DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_space_id ON messages(space_id, id);
	CREATE INDEX IF NOT EXISTS idx_messages_expires ON messages(expires_at) WHERE expires_at IS NOT NULL AND pinned = 0;
	CREATE INDEX IF NOT EXISTS idx_messages_space_size ON messages(space_id, file_size DESC, id DESC) WHERE file_path != '';
	`
	if _, err := db.Exec(indexes); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init indexes: %w", err)
	}

	policySchema := `
	CREATE TABLE IF NOT EXISTS space_policies (
		space_id TEXT PRIMARY KEY,
		file_retention_days INTEGER CHECK(file_retention_days IS NULL OR file_retention_days >= 0),
		max_storage_mb INTEGER CHECK(max_storage_mb IS NULL OR max_storage_mb >= 0),
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS retention_requests (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		space_id TEXT NOT NULL,
		requested_days INTEGER NOT NULL CHECK(requested_days >= 0),
		note TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','rejected','cancelled')),
		created_at INTEGER NOT NULL,
		resolved_at INTEGER NOT NULL DEFAULT 0
	);

	CREATE UNIQUE INDEX IF NOT EXISTS idx_retention_pending
		ON retention_requests(space_id) WHERE status = 'pending';
	`
	if _, err := db.Exec(policySchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init policy schema: %w", err)
	}

	attachmentsTx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("begin attachments migration: %w", err)
	}
	attachmentsSchema := `
	CREATE TABLE IF NOT EXISTS attachments (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		file_name TEXT NOT NULL,
		file_path TEXT NOT NULL,
		file_size INTEGER NOT NULL CHECK(file_size >= 0),
		mime_type TEXT NOT NULL DEFAULT '',
		width INTEGER NOT NULL DEFAULT 0,
		height INTEGER NOT NULL DEFAULT 0,
		sort_order INTEGER NOT NULL CHECK(sort_order >= 0),
		UNIQUE(message_id, sort_order)
	);
	CREATE INDEX IF NOT EXISTS idx_attachments_message ON attachments(message_id, sort_order);
	INSERT INTO attachments (message_id, file_name, file_path, file_size, mime_type, width, height, sort_order)
	SELECT id, file_name, file_path, file_size, mime_type, width, height, 0
	FROM messages m
	WHERE m.file_path != ''
	  AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = m.id);
	`
	if _, err := attachmentsTx.Exec(attachmentsSchema); err != nil {
		_ = attachmentsTx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("init attachments schema: %w", err)
	}
	if err := attachmentsTx.Commit(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("commit attachments migration: %w", err)
	}

	sharesSchema := `
	CREATE TABLE IF NOT EXISTS shares (
		token TEXT PRIMARY KEY,
		message_id INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE CASCADE
	);
	CREATE INDEX IF NOT EXISTS idx_shares_message ON shares(message_id);
	CREATE INDEX IF NOT EXISTS idx_shares_expires ON shares(expires_at);
	`
	if _, err := db.Exec(sharesSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init shares schema: %w", err)
	}

	spacesSchema := `
	CREATE TABLE IF NOT EXISTS spaces (
		space_id        TEXT PRIMARY KEY NOT NULL,
		password_hash   BLOB NOT NULL CHECK(length(password_hash) = 32),
		password_salt   BLOB NOT NULL CHECK(length(password_salt) = 16),
		password_iters  INTEGER NOT NULL CHECK(password_iters > 0),
		password_algo   TEXT NOT NULL DEFAULT 'pbkdf2-sha256-v1',
		session_version INTEGER NOT NULL DEFAULT 1 CHECK(session_version >= 1),
		disabled        INTEGER NOT NULL DEFAULT 0 CHECK(disabled IN (0,1)),
		created_at      INTEGER NOT NULL,
		updated_at      INTEGER NOT NULL,
		CHECK(space_id <> 'default')
	);

	CREATE TABLE IF NOT EXISTS space_invites (
		id                  INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash          BLOB NOT NULL UNIQUE CHECK(length(token_hash) = 32),
		suggested_space_id  TEXT,
		file_retention_days INTEGER NOT NULL CHECK(file_retention_days IN (0,7,30,90)),
		created_at          INTEGER NOT NULL,
		expires_at          INTEGER NOT NULL,
		used_at             INTEGER,
		used_by_space_id    TEXT,
		revoked_at          INTEGER,
		CHECK(expires_at > created_at),
		CHECK(used_at IS NULL OR revoked_at IS NULL),
		CHECK((used_at IS NULL) = (used_by_space_id IS NULL))
	);

	CREATE INDEX IF NOT EXISTS idx_space_invites_active
		ON space_invites(expires_at)
		WHERE used_at IS NULL AND revoked_at IS NULL;
	`
	if _, err := db.Exec(spacesSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init spaces schema: %w", err)
	}

	return &Store{
		db:       db,
		dataDir:  dataDir,
		filesDir: filesDir,
	}, nil
}

// sqliteDSN builds a file: URI with per-connection PRAGMAs so every pooled
// connection gets WAL, a busy timeout, NORMAL synchronous mode, and foreign
// keys enabled. filepath.ToSlash + url.URL keep Windows drive paths and spaces
// valid URI components.
func sqliteDSN(dbPath string) (string, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	slashed := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	query := url.Values{}
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "synchronous(NORMAL)")
	query.Add("_pragma", "foreign_keys(1)")
	u := url.URL{Scheme: "file", Path: slashed, RawQuery: query.Encode()}
	return u.String(), nil
}

// migrateTypeCheckForTodo upgrades legacy tables whose CHECK(type IN (...)) omitted 'todo'.
func migrateTypeCheckForTodo(db *sql.DB) (retErr error) {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'messages'`).Scan(&ddl)
	if err != nil {
		return err
	}
	if strings.Contains(ddl, "'todo'") {
		return nil
	}

	if _, err := db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer func() {
		if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
			if retErr == nil {
				retErr = err
			}
		}
	}()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmts := []string{
		`CREATE TABLE messages_v2 (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			space_id TEXT NOT NULL DEFAULT 'default',
			type TEXT NOT NULL CHECK(type IN ('text', 'image', 'file', 'todo')),
			content TEXT NOT NULL DEFAULT '',
			file_name TEXT NOT NULL DEFAULT '',
			file_path TEXT NOT NULL DEFAULT '',
			file_size INTEGER NOT NULL DEFAULT 0,
			mime_type TEXT NOT NULL DEFAULT '',
			width INTEGER NOT NULL DEFAULT 0,
			height INTEGER NOT NULL DEFAULT 0,
			device TEXT NOT NULL DEFAULT '',
			pinned INTEGER NOT NULL DEFAULT 0,
			todo INTEGER NOT NULL DEFAULT 0,
			completed INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER
		)`,
		`INSERT INTO messages_v2 (id, space_id, type, content, file_name, file_path, file_size, mime_type, width, height, device, pinned, todo, completed, created_at, updated_at, expires_at)
		 SELECT id, space_id, type, content, file_name, file_path, file_size, mime_type, width, height, device, pinned, todo, completed, created_at, updated_at, expires_at FROM messages`,
		`DROP TABLE messages`,
		`ALTER TABLE messages_v2 RENAME TO messages`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ensureColumn(db *sql.DB, table, column, def string) error {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def))
	return err
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) FilesDir() string {
	return s.filesDir
}

func (s *Store) ResolveFilePath(relPath string) (string, error) {
	if relPath == "" {
		return "", errors.New("empty file path")
	}
	clean := filepath.Clean(filepath.FromSlash(relPath))
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", errors.New("invalid file path")
	}
	absBase, err := filepath.Abs(s.filesDir)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(filepath.Join(absBase, clean))
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absTarget, absBase+string(os.PathSeparator)) {
		return "", errors.New("path escapes files directory")
	}
	return absTarget, nil
}

func (s *Store) RemoveFile(relPath string) error {
	if relPath == "" {
		return nil
	}
	abs, err := s.ResolveFilePath(relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(abs)
	absFilesDir, absErr := filepath.Abs(s.filesDir)
	if absErr == nil && parent != absFilesDir {
		_ = os.Remove(parent)
	}
	return nil
}

func (ss SpaceStore) validate() error {
	if ss.spaceID == "" {
		return errEmptySpaceID
	}
	return nil
}

func (ss SpaceStore) CreateMessage(m *Message) error {
	return ss.CreateMessages([]*Message{m})
}

func (ss SpaceStore) CreateMessages(msgs []*Message) error {
	return ss.createMessages(msgs, 0)
}

// CreateMessagesWithQuota inserts messages atomically when the space's total
// attachment bytes after the insert would not exceed maxStorageBytes. A
// non-positive limit disables quota enforcement.
func (ss SpaceStore) CreateMessagesWithQuota(msgs []*Message, maxStorageBytes int64) error {
	if maxStorageBytes <= 0 {
		return ss.CreateMessages(msgs)
	}
	return ss.createMessages(msgs, maxStorageBytes)
}

func (ss SpaceStore) createMessages(msgs []*Message, maxStorageBytes int64) error {
	if err := ss.validate(); err != nil {
		return err
	}
	if len(msgs) == 0 {
		return nil
	}

	resetIDs := func() {
		for _, m := range msgs {
			m.ID = 0
			m.SpaceID = ""
			m.SortOrder = 0
			for i := range m.Attachments {
				m.Attachments[i].ID = 0
				m.Attachments[i].MessageID = 0
			}
		}
	}

	tx, err := ss.store.db.Begin()
	if err != nil {
		resetIDs()
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if maxStorageBytes > 0 {
		incomingBytes := int64(0)
		for _, m := range msgs {
			if len(m.Attachments) > 0 {
				for idx := range m.Attachments {
					incomingBytes += m.Attachments[idx].FileSize
				}
			} else if m.FileSize > 0 {
				incomingBytes += m.FileSize
			}
		}
		var currentBytes int64
		if err := tx.QueryRow(
			`SELECT COALESCE(SUM(file_size), 0) FROM messages WHERE space_id = ?`,
			ss.spaceID,
		).Scan(&currentBytes); err != nil {
			resetIDs()
			return err
		}
		if incomingBytes > maxStorageBytes-currentBytes {
			resetIDs()
			return ErrQuotaExceeded
		}
	}

	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		if !m.IsTodo {
			m.Completed = false
		}
		if len(m.Attachments) > 0 {
			totalSize := int64(0)
			allImages := true
			for idx := range m.Attachments {
				att := &m.Attachments[idx]
				att.Type = attachmentTypeForMIME(att.MimeType)
				att.SortOrder = idx
				totalSize += att.FileSize
				if att.Type != "image" {
					allImages = false
				}
			}
			first := m.Attachments[0]
			m.Type = "file"
			if allImages {
				m.Type = "image"
			}
			m.FileName = first.FileName
			m.FilePath = first.FilePath
			m.FileSize = totalSize
			m.MimeType = first.MimeType
			m.Width = first.Width
			m.Height = first.Height
		}
		var exp sql.NullInt64
		if m.ExpiresAt != nil {
			exp = sql.NullInt64{Int64: *m.ExpiresAt, Valid: true}
		}
		res, err := tx.Exec(
			`INSERT INTO messages (space_id, type, content, file_name, file_path, file_size, mime_type, width, height, device, pinned, todo, completed, created_at, updated_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ss.spaceID, m.Type, m.Content, m.FileName, m.FilePath, m.FileSize, m.MimeType, m.Width, m.Height, m.Device,
			boolToInt(m.Pinned), boolToInt(m.IsTodo), boolToInt(m.Completed), m.CreatedAt, m.UpdatedAt, exp,
		)
		if err != nil {
			resetIDs()
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			resetIDs()
			return err
		}
		ids[i] = id
		if _, err := tx.Exec(`UPDATE messages SET sort_order = ? WHERE id = ?`, id, id); err != nil {
			resetIDs()
			return err
		}
		m.SortOrder = id

		if len(m.Attachments) > 0 {
			for idx := range m.Attachments {
				att := &m.Attachments[idx]
				attRes, err := tx.Exec(
					`INSERT INTO attachments (message_id, file_name, file_path, file_size, mime_type, width, height, sort_order)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
					id, att.FileName, att.FilePath, att.FileSize, att.MimeType, att.Width, att.Height, idx,
				)
				if err != nil {
					resetIDs()
					return err
				}
				attID, err := attRes.LastInsertId()
				if err != nil {
					resetIDs()
					return err
				}
				att.ID = attID
				att.MessageID = id
				att.SortOrder = idx
				att.Type = attachmentTypeForMIME(att.MimeType)
			}
		} else if m.FilePath != "" {
			att := Attachment{
				MessageID: id,
				Type:      attachmentTypeForMIME(m.MimeType),
				FileName:  m.FileName,
				FilePath:  m.FilePath,
				FileSize:  m.FileSize,
				MimeType:  m.MimeType,
				Width:     m.Width,
				Height:    m.Height,
				SortOrder: 0,
			}
			attRes, err := tx.Exec(
				`INSERT INTO attachments (message_id, file_name, file_path, file_size, mime_type, width, height, sort_order)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				id, att.FileName, att.FilePath, att.FileSize, att.MimeType, att.Width, att.Height, 0,
			)
			if err != nil {
				resetIDs()
				return err
			}
			attID, err := attRes.LastInsertId()
			if err != nil {
				resetIDs()
				return err
			}
			att.ID = attID
			m.Attachments = []Attachment{att}
		}
	}

	if err := tx.Commit(); err != nil {
		resetIDs()
		return err
	}
	committed = true
	for i, m := range msgs {
		m.ID = ids[i]
		m.SpaceID = ss.spaceID
	}
	return nil
}

func (ss SpaceStore) GetMessage(id int64) (*Message, error) {
	if err := ss.validate(); err != nil {
		return nil, err
	}
	row := ss.store.db.QueryRow(
		`SELECT `+messageColumns+` FROM messages WHERE id = ? AND space_id = ?`,
		id, ss.spaceID,
	)
	m, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	msgs := []Message{m}
	if err := ss.store.hydrateMessages(msgs); err != nil {
		return nil, err
	}
	return &msgs[0], nil
}

func (ss SpaceStore) GetAttachment(messageID, attID int64) (*Attachment, error) {
	if err := ss.validate(); err != nil {
		return nil, err
	}
	row := ss.store.db.QueryRow(
		`SELECT a.id, a.message_id, a.file_name, a.file_path, a.file_size,
		        a.mime_type, a.width, a.height, a.sort_order
		 FROM attachments a
		 JOIN messages m ON m.id = a.message_id
		 WHERE a.id = ? AND a.message_id = ? AND m.space_id = ?`,
		attID, messageID, ss.spaceID,
	)
	att, err := scanAttachment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &att, nil
}

type UpdateFields struct {
	Type      *string
	Content   *string
	Pinned    *bool
	IsTodo    *bool
	Completed *bool
}

func (ss SpaceStore) UpdateMessage(id int64, f UpdateFields, updatedAt int64) (*Message, error) {
	if err := ss.validate(); err != nil {
		return nil, err
	}
	var sets []string
	var args []any

	if f.Type != nil {
		sets = append(sets, "type = ?")
		args = append(args, *f.Type)
	}
	if f.Content != nil {
		sets = append(sets, "content = ?")
		args = append(args, *f.Content)
	}
	if f.Pinned != nil {
		sets = append(sets, "pinned = ?")
		args = append(args, boolToInt(*f.Pinned))
	}
	if f.IsTodo != nil {
		sets = append(sets, "todo = ?")
		args = append(args, boolToInt(*f.IsTodo))
		if !*f.IsTodo {
			sets = append(sets, "completed = 0")
		} else if f.Completed != nil {
			sets = append(sets, "completed = ?")
			args = append(args, boolToInt(*f.Completed))
		}
	} else if f.Completed != nil {
		if *f.Completed {
			sets = append(sets, "completed = CASE WHEN todo = 1 THEN 1 ELSE 0 END")
		} else {
			sets = append(sets, "completed = ?")
			args = append(args, 0)
		}
	}
	if len(sets) == 0 {
		return ss.GetMessage(id)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, updatedAt)
	args = append(args, id, ss.spaceID)

	res, err := ss.store.db.Exec(
		fmt.Sprintf("UPDATE messages SET %s WHERE id = ? AND space_id = ?", strings.Join(sets, ", ")),
		args...,
	)
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return nil, nil
	}
	return ss.GetMessage(id)
}

func (ss SpaceStore) ListMessages(f ListFilter) ([]Message, bool, error) {
	if err := ss.validate(); err != nil {
		return nil, false, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	where, args := buildMessageFilter(ss.spaceID, f)

	if f.AfterID > 0 {
		where = append(where, "id > ?")
		args = append(args, f.AfterID)
	}

	if f.BeforeID > 0 {
		var cursorCompleted, cursorPinned int
		var cursorSortOrder int64
		err := ss.store.db.QueryRow(
			`SELECT completed, pinned, sort_order FROM messages WHERE id = ? AND space_id = ?`,
			f.BeforeID, ss.spaceID,
		).Scan(&cursorCompleted, &cursorPinned, &cursorSortOrder)
		switch {
		case err == nil:
			where = append(where, "(completed > ? OR (completed = ? AND (pinned < ? OR (pinned = ? AND (sort_order < ? OR (sort_order = ? AND id < ?))))))")
			args = append(args, cursorCompleted, cursorCompleted, cursorPinned, cursorPinned, cursorSortOrder, cursorSortOrder, f.BeforeID)
		case errors.Is(err, sql.ErrNoRows):
			// Foreign or vanished cursor: behave like no cursor at all.
		default:
			return nil, false, err
		}
	}

	query := `SELECT ` + messageColumns + ` FROM messages WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY completed ASC, pinned DESC, sort_order DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := ss.store.db.Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var msgs []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, false, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}

	hasMore := false
	if len(msgs) > limit {
		hasMore = true
		msgs = msgs[:limit]
	}

	if msgs == nil {
		msgs = []Message{}
	}
	if err := ss.store.hydrateMessages(msgs); err != nil {
		return nil, false, err
	}
	return msgs, hasMore, nil
}

func buildMessageFilter(spaceID string, f ListFilter) ([]string, []any) {
	where := []string{"space_id = ?"}
	args := []any{spaceID}

	switch f.Type {
	case "text", "image", "file":
		where = append(where, "type = ?")
		args = append(args, f.Type)
	case "todo":
		where = append(where, "todo = 1")
	}

	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		where = append(where, "(content LIKE ? ESCAPE '\\' OR file_name LIKE ? ESCAPE '\\' OR EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = messages.id AND a.file_name LIKE ? ESCAPE '\\'))")
		args = append(args, like, like, like)
	}
	return where, args
}

func (ss SpaceStore) CountActivePinned(f ListFilter) (int64, error) {
	if err := ss.validate(); err != nil {
		return 0, err
	}
	where, args := buildMessageFilter(ss.spaceID, f)
	where = append(where, "pinned = 1", "completed = 0")
	var count int64
	err := ss.store.db.QueryRow(
		`SELECT COUNT(*) FROM messages WHERE `+strings.Join(where, " AND "),
		args...,
	).Scan(&count)
	return count, err
}

// ReorderMessages permutes the existing sort_order slots of the given messages
// within a single active partition (all pinned or all unpinned, none completed).
func (ss SpaceStore) ReorderMessages(ids []int64) error {
	if err := ss.validate(); err != nil {
		return err
	}
	if len(ids) < 2 || len(ids) > 200 {
		return ErrInvalidReorder
	}
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return ErrInvalidReorder
		}
		if _, dup := seen[id]; dup {
			return ErrInvalidReorder
		}
		seen[id] = struct{}{}
	}

	tx, err := ss.store.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, ss.spaceID)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	rows, err := tx.Query(
		`SELECT id, completed, pinned, sort_order FROM messages WHERE space_id = ? AND id IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return err
	}

	type reorderRow struct {
		id        int64
		completed int
		pinned    int
		sortOrder int64
	}
	matched := make([]reorderRow, 0, len(ids))
	for rows.Next() {
		var row reorderRow
		if err := rows.Scan(&row.id, &row.completed, &row.pinned, &row.sortOrder); err != nil {
			_ = rows.Close()
			return err
		}
		matched = append(matched, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(matched) != len(ids) {
		return ErrInvalidReorder
	}

	pinned := matched[0].pinned
	slots := make([]int64, 0, len(matched))
	for _, row := range matched {
		if row.completed != 0 || row.pinned != pinned {
			return ErrInvalidReorder
		}
		slots = append(slots, row.sortOrder)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] > slots[j] })

	for i, id := range ids {
		if _, err := tx.Exec(
			`UPDATE messages SET sort_order = ? WHERE id = ? AND space_id = ?`,
			slots[i], id, ss.spaceID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (ss SpaceStore) DeleteMessage(id int64) ([]string, bool, error) {
	if err := ss.validate(); err != nil {
		return nil, false, err
	}
	tx, err := ss.store.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var filePath string
	err = tx.QueryRow(`SELECT file_path FROM messages WHERE id = ? AND space_id = ?`, id, ss.spaceID).Scan(&filePath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}

	paths := make([]string, 0, 2)
	seenPaths := make(map[string]struct{})
	appendUniquePath(&paths, seenPaths, filePath)

	rows, err := tx.Query(
		`SELECT file_path FROM attachments WHERE message_id = ? ORDER BY sort_order ASC, id ASC`,
		id,
	)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var childPath string
		if err := rows.Scan(&childPath); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		appendUniquePath(&paths, seenPaths, childPath)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}

	if _, err := tx.Exec(`DELETE FROM messages WHERE id = ? AND space_id = ?`, id, ss.spaceID); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return paths, true, nil
}

func (ss SpaceStore) DeleteCompletedTodos() ([]int64, []string, error) {
	if err := ss.validate(); err != nil {
		return nil, nil, err
	}
	tx, err := ss.store.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(
		`SELECT id, file_path FROM messages
		 WHERE space_id = ? AND todo = 1 AND completed = 1
		 ORDER BY id ASC`,
		ss.spaceID,
	)
	if err != nil {
		return nil, nil, err
	}
	type deletedTodo struct {
		id       int64
		filePath string
	}
	var todos []deletedTodo
	for rows.Next() {
		var id int64
		var fp string
		if err := rows.Scan(&id, &fp); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		todos = append(todos, deletedTodo{id: id, filePath: fp})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	if len(todos) == 0 {
		return []int64{}, nil, nil
	}

	childRows, err := tx.Query(
		`SELECT a.message_id, a.file_path
		 FROM attachments a
		 JOIN messages m ON m.id = a.message_id
		 WHERE m.space_id = ? AND m.todo = 1 AND m.completed = 1
		 ORDER BY m.id ASC, a.sort_order ASC, a.id ASC`,
		ss.spaceID,
	)
	if err != nil {
		return nil, nil, err
	}
	childPaths := make(map[int64][]string)
	for childRows.Next() {
		var messageID int64
		var fp string
		if err := childRows.Scan(&messageID, &fp); err != nil {
			_ = childRows.Close()
			return nil, nil, err
		}
		if fp != "" {
			childPaths[messageID] = append(childPaths[messageID], fp)
		}
	}
	if err := childRows.Err(); err != nil {
		_ = childRows.Close()
		return nil, nil, err
	}
	if err := childRows.Close(); err != nil {
		return nil, nil, err
	}

	ids := make([]int64, 0, len(todos))
	paths := make([]string, 0, len(todos)*2)
	seenPaths := make(map[string]struct{})
	for _, todo := range todos {
		ids = append(ids, todo.id)
		appendUniquePath(&paths, seenPaths, todo.filePath)
		for _, childPath := range childPaths[todo.id] {
			appendUniquePath(&paths, seenPaths, childPath)
		}
	}

	if _, err := tx.Exec(`DELETE FROM messages WHERE space_id = ? AND todo = 1 AND completed = 1`, ss.spaceID); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return ids, paths, nil
}

// DeleteExpired removes expired, unpinned, inactive-todo attachments across all
// spaces and groups the deleted rows by space ID.
func (s *Store) DeleteExpired(nowMs int64) (map[string]DeletedBatch, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	const cond = `file_path != '' AND expires_at IS NOT NULL AND expires_at <= ? AND pinned = 0 AND NOT (todo = 1 AND completed = 0)`
	rows, err := tx.Query(
		`SELECT space_id, id, file_path FROM messages WHERE `+cond+` ORDER BY space_id ASC, id ASC`,
		nowMs,
	)
	if err != nil {
		return nil, err
	}

	type expiredMessage struct {
		spaceID  string
		id       int64
		filePath string
	}
	var messages []expiredMessage
	for rows.Next() {
		var spaceID string
		var id int64
		var fp string
		if err := rows.Scan(&spaceID, &id, &fp); err != nil {
			_ = rows.Close()
			return nil, err
		}
		messages = append(messages, expiredMessage{spaceID: spaceID, id: id, filePath: fp})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	batches := make(map[string]DeletedBatch)
	if len(messages) == 0 {
		return batches, nil
	}

	const aliasedCond = `m.file_path != '' AND m.expires_at IS NOT NULL AND m.expires_at <= ? AND m.pinned = 0 AND NOT (m.todo = 1 AND m.completed = 0)`
	childRows, err := tx.Query(
		`SELECT m.space_id, a.message_id, a.file_path
		 FROM attachments a
		 JOIN messages m ON m.id = a.message_id
		 WHERE `+aliasedCond+`
		 ORDER BY m.space_id ASC, m.id ASC, a.sort_order ASC, a.id ASC`,
		nowMs,
	)
	if err != nil {
		return nil, err
	}
	type attachmentMessageKey struct {
		spaceID   string
		messageID int64
	}
	childPaths := make(map[attachmentMessageKey][]string)
	for childRows.Next() {
		var spaceID string
		var messageID int64
		var fp string
		if err := childRows.Scan(&spaceID, &messageID, &fp); err != nil {
			_ = childRows.Close()
			return nil, err
		}
		if fp != "" {
			key := attachmentMessageKey{spaceID: spaceID, messageID: messageID}
			childPaths[key] = append(childPaths[key], fp)
		}
	}
	if err := childRows.Err(); err != nil {
		_ = childRows.Close()
		return nil, err
	}
	if err := childRows.Close(); err != nil {
		return nil, err
	}

	seenBySpace := make(map[string]map[string]struct{})
	addPath := func(spaceID, fp string) {
		if fp == "" {
			return
		}
		seen := seenBySpace[spaceID]
		if seen == nil {
			seen = make(map[string]struct{})
			seenBySpace[spaceID] = seen
		}
		if _, ok := seen[fp]; ok {
			return
		}
		seen[fp] = struct{}{}
		batch := batches[spaceID]
		batch.Paths = append(batch.Paths, fp)
		batches[spaceID] = batch
	}
	for _, msg := range messages {
		batch := batches[msg.spaceID]
		batch.IDs = append(batch.IDs, msg.id)
		batches[msg.spaceID] = batch
		addPath(msg.spaceID, msg.filePath)
		for _, childPath := range childPaths[attachmentMessageKey{spaceID: msg.spaceID, messageID: msg.id}] {
			addPath(msg.spaceID, childPath)
		}
	}

	if _, err := tx.Exec(`DELETE FROM messages WHERE `+cond, nowMs); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return batches, nil
}

func (ss SpaceStore) Stats() (Stats, error) {
	if err := ss.validate(); err != nil {
		return Stats{}, err
	}
	var st Stats
	err := ss.store.db.QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN type = 'text' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = 'image' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = 'file' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN todo = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN todo = 1 AND completed = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(file_size), 0)
		FROM messages
		WHERE space_id = ?
	`, ss.spaceID).Scan(&st.TotalMessages, &st.TextCount, &st.ImageCount, &st.FileCount, &st.TodoCount, &st.TodoDoneCount, &st.TotalBytes)
	return st, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) hydrateMessages(msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	seenIDs := make(map[int64]struct{}, len(msgs))
	ids := make([]int64, 0, len(msgs))
	for _, m := range msgs {
		if m.ID <= 0 {
			continue
		}
		if _, ok := seenIDs[m.ID]; ok {
			continue
		}
		seenIDs[m.ID] = struct{}{}
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return nil
	}

	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.Query(
		`SELECT id, message_id, file_name, file_path, file_size, mime_type, width, height, sort_order
		 FROM attachments
		 WHERE message_id IN (`+strings.Join(placeholders, ",")+`)
		 ORDER BY message_id ASC, sort_order ASC, id ASC`,
		args...,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	byMessageID := make(map[int64][]Attachment, len(ids))
	for rows.Next() {
		att, err := scanAttachment(rows)
		if err != nil {
			return err
		}
		byMessageID[att.MessageID] = append(byMessageID[att.MessageID], att)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for i := range msgs {
		if atts := byMessageID[msgs[i].ID]; len(atts) > 0 {
			msgs[i].Attachments = atts
		}
	}
	return nil
}

func scanMessage(r rowScanner) (Message, error) {
	var m Message
	var pinnedInt int
	var todoInt int
	var completedInt int
	var exp sql.NullInt64
	err := r.Scan(
		&m.ID, &m.SpaceID, &m.Type, &m.Content, &m.FileName, &m.FilePath,
		&m.FileSize, &m.MimeType, &m.Width, &m.Height, &m.Device,
		&pinnedInt, &todoInt, &completedInt, &m.CreatedAt, &m.UpdatedAt, &exp, &m.SortOrder,
	)
	if err != nil {
		return m, err
	}
	m.Pinned = pinnedInt != 0
	m.IsTodo = todoInt != 0
	m.Completed = completedInt != 0
	if exp.Valid {
		v := exp.Int64
		m.ExpiresAt = &v
	}
	return m, nil
}

func scanAttachment(r rowScanner) (Attachment, error) {
	var a Attachment
	err := r.Scan(
		&a.ID, &a.MessageID, &a.FileName, &a.FilePath, &a.FileSize,
		&a.MimeType, &a.Width, &a.Height, &a.SortOrder,
	)
	if err != nil {
		return a, err
	}
	a.Type = attachmentTypeForMIME(a.MimeType)
	return a, nil
}

func appendUniquePath(paths *[]string, seen map[string]struct{}, filePath string) {
	if filePath == "" {
		return
	}
	if _, ok := seen[filePath]; ok {
		return
	}
	seen[filePath] = struct{}{}
	*paths = append(*paths, filePath)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
