package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tooko/internal/config"
)

func TestFreshStoreCRUD(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	msg := &Message{
		Type:      "text",
		Content:   "hello",
		Device:    "test-device",
		CreatedAt: 1700000000123,
	}
	if err := ss.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	if msg.ID <= 0 {
		t.Fatalf("expected assigned id, got %d", msg.ID)
	}

	got, err := ss.GetMessage(msg.ID)
	if err != nil {
		t.Fatalf("get message: %v", err)
	}
	if got == nil || got.Content != "hello" || got.Device != "test-device" || got.CreatedAt != 1700000000123 {
		t.Fatalf("unexpected stored message: %+v", got)
	}

	edited := "hello edited"
	pinned := true
	updated, err := ss.UpdateMessage(msg.ID, UpdateFields{Content: &edited, Pinned: &pinned}, 1700000009999)
	if err != nil {
		t.Fatalf("update message: %v", err)
	}
	if updated == nil || updated.Content != edited || !updated.Pinned || updated.UpdatedAt != 1700000009999 {
		t.Fatalf("unexpected updated message: %+v", updated)
	}

	attachment := &Message{
		Type:      "file",
		Content:   "caption",
		FileName:  "note.txt",
		FilePath:  "2026-01/note.txt",
		FileSize:  4,
		MimeType:  "text/plain",
		CreatedAt: 1700000001000,
	}
	if err := ss.CreateMessage(attachment); err != nil {
		t.Fatalf("create attachment: %v", err)
	}

	msgs, hasMore, err := ss.ListMessages(ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if hasMore || len(msgs) != 2 || msgs[0].ID != msg.ID || !msgs[0].Pinned || msgs[1].ID != attachment.ID {
		t.Fatalf("unexpected list result: hasMore=%v msgs=%+v", hasMore, msgs)
	}

	filePaths, deleted, err := ss.DeleteMessage(attachment.ID)
	if err != nil {
		t.Fatalf("delete attachment: %v", err)
	}
	if !deleted || len(filePaths) != 1 || filePaths[0] != attachment.FilePath {
		t.Fatalf("unexpected delete result: deleted=%v filePaths=%v", deleted, filePaths)
	}
	got, err = ss.GetMessage(attachment.ID)
	if err != nil {
		t.Fatalf("get deleted message: %v", err)
	}
	if got != nil {
		t.Fatalf("deleted message still exists: %+v", got)
	}
}

func TestLegacyDatabaseMigrationIsIdempotent(t *testing.T) {
	t.Run("v1 schema without lifecycle columns", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "tooko.db")
		raw, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open raw db: %v", err)
		}
		_, err = raw.Exec(`
			CREATE TABLE messages (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				type TEXT NOT NULL CHECK(type IN ('text', 'image', 'file')),
				content TEXT NOT NULL DEFAULT '',
				file_name TEXT NOT NULL DEFAULT '',
				file_path TEXT NOT NULL DEFAULT '',
				file_size INTEGER NOT NULL DEFAULT 0,
				mime_type TEXT NOT NULL DEFAULT '',
				width INTEGER NOT NULL DEFAULT 0,
				height INTEGER NOT NULL DEFAULT 0,
				device TEXT NOT NULL DEFAULT '',
				created_at INTEGER NOT NULL,
				expires_at INTEGER
			);
			INSERT INTO messages (
				id, type, content, file_name, file_path, file_size, mime_type,
				width, height, device, created_at, expires_at
			) VALUES (
				2, 'text', 'legacy note', '', '', 0, '',
				0, 0, 'OldPhone', 1700000000001, NULL
			);
			INSERT INTO messages (
				id, type, content, file_name, file_path, file_size, mime_type,
				width, height, device, created_at, expires_at
			) VALUES (
				7, 'image', 'legacy caption', 'photo.png', '2025-12/photo.png',
				1234, 'image/png', 640, 480, 'iPhone', 1700000000123, 1800000000456
			);
		`)
		if closeErr := raw.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatalf("seed legacy db: %v", err)
		}

		attachmentPath := filepath.Join(dir, "files", "2025-12", "photo.png")
		if err := os.MkdirAll(filepath.Dir(attachmentPath), 0o755); err != nil {
			t.Fatalf("create attachment dir: %v", err)
		}
		if err := os.WriteFile(attachmentPath, []byte("legacy image bytes"), 0o644); err != nil {
			t.Fatalf("write attachment: %v", err)
		}

		st, err := Open(dir)
		if err != nil {
			t.Fatalf("first open migrated store: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("close first open: %v", err)
		}

		st, err = Open(dir)
		if err != nil {
			t.Fatalf("second open migrated store: %v", err)
		}
		defer st.Close()
		ss := st.ForSpace("default")
		assertSpaceIndexes(t, st)

		imageMsg, err := ss.GetMessage(7)
		if err != nil {
			t.Fatalf("get migrated image: %v", err)
		}
		if imageMsg == nil {
			t.Fatal("migrated image row missing")
		}
		if imageMsg.ID != 7 || imageMsg.SpaceID != "default" || imageMsg.Type != "image" || imageMsg.Content != "legacy caption" ||
			imageMsg.FileName != "photo.png" || imageMsg.FilePath != "2025-12/photo.png" ||
			imageMsg.FileSize != 1234 || imageMsg.MimeType != "image/png" ||
			imageMsg.Width != 640 || imageMsg.Height != 480 || imageMsg.Device != "iPhone" ||
			imageMsg.CreatedAt != 1700000000123 || imageMsg.ExpiresAt == nil || *imageMsg.ExpiresAt != 1800000000456 {
			t.Fatalf("migrated image fields changed: %+v", imageMsg)
		}
		if imageMsg.Pinned || imageMsg.IsTodo || imageMsg.Completed || imageMsg.UpdatedAt != 0 {
			t.Fatalf("unexpected migrated lifecycle defaults: %+v", imageMsg)
		}

		textMsg, err := ss.GetMessage(2)
		if err != nil {
			t.Fatalf("get migrated text: %v", err)
		}
		if textMsg == nil || textMsg.ID != 2 || textMsg.SpaceID != "default" || textMsg.Content != "legacy note" ||
			textMsg.Device != "OldPhone" || textMsg.CreatedAt != 1700000000001 {
			t.Fatalf("migrated text fields changed: %+v", textMsg)
		}

		attachmentBytes, err := os.ReadFile(attachmentPath)
		if err != nil || string(attachmentBytes) != "legacy image bytes" {
			t.Fatalf("legacy attachment changed: data=%q err=%v", attachmentBytes, err)
		}

		next := &Message{Type: "text", Content: "after migration", CreatedAt: 1700000002000}
		if err := ss.CreateMessage(next); err != nil {
			t.Fatalf("create after migration: %v", err)
		}
		if next.ID <= 7 || next.SpaceID != "default" {
			t.Fatalf("expected preserved autoincrement sequence and default space, got id=%d space=%q", next.ID, next.SpaceID)
		}
	})

	t.Run("legacy type todo rows", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "tooko.db")
		raw, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open raw db: %v", err)
		}
		_, err = raw.Exec(`
			CREATE TABLE messages (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				type TEXT NOT NULL CHECK(type IN ('text', 'image', 'file', 'todo')),
				content TEXT NOT NULL DEFAULT '',
				file_name TEXT NOT NULL DEFAULT '',
				file_path TEXT NOT NULL DEFAULT '',
				file_size INTEGER NOT NULL DEFAULT 0,
				mime_type TEXT NOT NULL DEFAULT '',
				width INTEGER NOT NULL DEFAULT 0,
				height INTEGER NOT NULL DEFAULT 0,
				device TEXT NOT NULL DEFAULT '',
				created_at INTEGER NOT NULL,
				expires_at INTEGER
			);
			INSERT INTO messages (id, type, content, device, created_at) VALUES
				(11, 'todo', 'legacy todo', 'Android', 1700000001000),
				(12, 'text', 'plain text', 'Android', 1700000002000);
		`)
		if closeErr := raw.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatalf("seed legacy todo db: %v", err)
		}

		st, err := Open(dir)
		if err != nil {
			t.Fatalf("first open legacy todo store: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("close first open: %v", err)
		}

		st, err = Open(dir)
		if err != nil {
			t.Fatalf("second open legacy todo store: %v", err)
		}
		defer st.Close()
		ss := st.ForSpace("default")
		assertSpaceIndexes(t, st)

		todoMsg, err := ss.GetMessage(11)
		if err != nil {
			t.Fatalf("get migrated todo: %v", err)
		}
		if todoMsg == nil || todoMsg.ID != 11 || todoMsg.SpaceID != "default" || todoMsg.Type != "text" || !todoMsg.IsTodo ||
			todoMsg.Completed || todoMsg.Content != "legacy todo" ||
			todoMsg.Device != "Android" || todoMsg.CreatedAt != 1700000001000 {
			t.Fatalf("unexpected migrated todo row: %+v", todoMsg)
		}

		plainMsg, err := ss.GetMessage(12)
		if err != nil {
			t.Fatalf("get legacy text: %v", err)
		}
		if plainMsg == nil || plainMsg.SpaceID != "default" || plainMsg.Type != "text" || plainMsg.IsTodo || plainMsg.Content != "plain text" {
			t.Fatalf("unexpected legacy text row: %+v", plainMsg)
		}

		todos, _, err := ss.ListMessages(ListFilter{Type: "todo", Limit: 10})
		if err != nil {
			t.Fatalf("list migrated todos: %v", err)
		}
		if len(todos) != 1 || todos[0].ID != 11 {
			t.Fatalf("unexpected migrated todo list: %+v", todos)
		}
	})

	t.Run("preserves pins todos and shares while adding space_id", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "tooko.db")
		raw, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open raw db: %v", err)
		}
		_, err = raw.Exec(`
			CREATE TABLE messages (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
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
			);
			CREATE TABLE shares (
				token TEXT PRIMARY KEY,
				message_id INTEGER NOT NULL,
				created_at INTEGER NOT NULL,
				expires_at INTEGER NOT NULL,
				FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE CASCADE
			);
			INSERT INTO messages (id, type, content, pinned, todo, completed, created_at) VALUES
				(21, 'text', 'pinned legacy', 1, 0, 0, 1700000000000),
				(22, 'text', 'done legacy todo', 0, 1, 1, 1700000001000);
			INSERT INTO shares (token, message_id, created_at, expires_at) VALUES
				('legacy-share', 21, 1700000000000, 9999999999999);
		`)
		if closeErr := raw.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatalf("seed legacy db with shares: %v", err)
		}

		for attempt := 1; attempt <= 2; attempt++ {
			st, err := Open(dir)
			if err != nil {
				t.Fatalf("open %d: %v", attempt, err)
			}
			if attempt == 2 {
				defer st.Close()
				ss := st.ForSpace("default")
				assertSpaceIndexes(t, st)

				pinned, err := ss.GetMessage(21)
				if err != nil || pinned == nil {
					t.Fatalf("get pinned legacy message: msg=%+v err=%v", pinned, err)
				}
				if pinned.SpaceID != "default" || !pinned.Pinned || pinned.IsTodo || pinned.Completed {
					t.Fatalf("pinned legacy row changed: %+v", pinned)
				}

				doneTodo, err := ss.GetMessage(22)
				if err != nil || doneTodo == nil {
					t.Fatalf("get done legacy todo: msg=%+v err=%v", doneTodo, err)
				}
				if doneTodo.SpaceID != "default" || !doneTodo.IsTodo || !doneTodo.Completed {
					t.Fatalf("done legacy todo row changed: %+v", doneTodo)
				}

				share, msg, err := st.ResolvePublicShare("legacy-share", 1700000005000)
				if err != nil {
					t.Fatalf("resolve legacy share: %v", err)
				}
				if share == nil || msg == nil || share.MessageID != 21 || msg.SpaceID != "default" {
					t.Fatalf("legacy share did not survive migration: share=%+v msg=%+v", share, msg)
				}
			} else if err := st.Close(); err != nil {
				t.Fatalf("close first open: %v", err)
			}
		}
	})
}

func TestAttachmentsBackfillIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tooko.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	_, err = raw.Exec(`
		CREATE TABLE messages (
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
		);
		CREATE TABLE shares (
			token TEXT PRIMARY KEY,
			message_id INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE CASCADE
		);
		INSERT INTO messages (id, type, content, created_at) VALUES
			(10, 'text', 'legacy text', 1000);
		INSERT INTO messages (
			id, type, content, file_name, file_path, file_size, mime_type,
			width, height, created_at
		) VALUES
			(11, 'image', 'legacy photo', 'photo.png', '2025-12/photo.png', 1234, 'image/png', 640, 480, 2000),
			(12, 'file', 'legacy file', 'doc.txt', '2025-12/doc.txt', 99, 'text/plain', 0, 0, 3000);
		INSERT INTO shares (token, message_id, created_at, expires_at) VALUES
			('legacy-att-share', 11, 2000, 9999999999999);
	`)
	if closeErr := raw.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("seed legacy attachment db: %v", err)
	}

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	ss := st.ForSpace("default")
	imageMsg, err := ss.GetMessage(11)
	if err != nil || imageMsg == nil {
		t.Fatalf("get backfilled image: msg=%+v err=%v", imageMsg, err)
	}
	if len(imageMsg.Attachments) != 1 {
		t.Fatalf("expected one backfilled image attachment, got %+v", imageMsg.Attachments)
	}
	firstAttID := imageMsg.Attachments[0].ID
	if firstAttID <= 0 || imageMsg.Attachments[0].MessageID != 11 ||
		imageMsg.Attachments[0].Type != "image" ||
		imageMsg.Attachments[0].FileName != "photo.png" ||
		imageMsg.Attachments[0].FilePath != "2025-12/photo.png" ||
		imageMsg.Attachments[0].FileSize != 1234 ||
		imageMsg.Attachments[0].SortOrder != 0 {
		t.Fatalf("unexpected backfilled image attachment: %+v", imageMsg.Attachments[0])
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close first open: %v", err)
	}

	st, err = Open(dir)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer st.Close()
	ss = st.ForSpace("default")

	var attCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&attCount); err != nil {
		t.Fatalf("count attachments: %v", err)
	}
	if attCount != 2 {
		t.Fatalf("expected 2 attachments after second open, got %d", attCount)
	}

	imageMsg, err = ss.GetMessage(11)
	if err != nil || imageMsg == nil || len(imageMsg.Attachments) != 1 ||
		imageMsg.Attachments[0].ID != firstAttID {
		t.Fatalf("attachment backfill changed on reopen: msg=%+v err=%v", imageMsg, err)
	}
	fileMsg, err := ss.GetMessage(12)
	if err != nil || fileMsg == nil || len(fileMsg.Attachments) != 1 ||
		fileMsg.Attachments[0].Type != "file" || fileMsg.Attachments[0].FileSize != 99 {
		t.Fatalf("unexpected backfilled file: msg=%+v err=%v", fileMsg, err)
	}
	textMsg, err := ss.GetMessage(10)
	if err != nil || textMsg == nil || len(textMsg.Attachments) != 0 {
		t.Fatalf("text message should not have attachments: msg=%+v err=%v", textMsg, err)
	}

	stats, err := ss.Stats()
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.TotalMessages != 3 || stats.ImageCount != 1 || stats.FileCount != 1 || stats.TotalBytes != 1333 {
		t.Fatalf("legacy totals changed: %+v", stats)
	}
	share, sharedMsg, err := st.ResolvePublicShare("legacy-att-share", 5000)
	if err != nil || share == nil || sharedMsg == nil || sharedMsg.ID != 11 ||
		len(sharedMsg.Attachments) != 1 || sharedMsg.Attachments[0].ID != firstAttID {
		t.Fatalf("legacy share hydration failed: share=%+v msg=%+v err=%v", share, sharedMsg, err)
	}
}

func TestMultiAttachmentCreateHydrateSearchAndDelete(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	msgA := &Message{
		Type:      "file",
		Content:   "album",
		CreatedAt: 100,
		Attachments: []Attachment{
			{FileName: "a1.png", FilePath: "2026-01/a1.png", FileSize: 10, MimeType: "image/png", Width: 100, Height: 50},
			{FileName: "a2.jpg", FilePath: "2026-01/a2.jpg", FileSize: 20, MimeType: "image/jpeg", Width: 80, Height: 60},
		},
	}
	msgB := &Message{
		Type:      "image",
		Content:   "mixed package",
		CreatedAt: 200,
		Attachments: []Attachment{
			{FileName: "preview.webp", FilePath: "2026-01/preview.webp", FileSize: 30, MimeType: "image/webp"},
			{FileName: "notes.txt", FilePath: "2026-01/notes.txt", FileSize: 40, MimeType: "text/plain"},
		},
	}
	msgC := &Message{
		Type:      "text",
		Content:   "docs",
		CreatedAt: 300,
		Attachments: []Attachment{
			{FileName: "report.pdf", FilePath: "2026-01/report.pdf", FileSize: 50, MimeType: "application/pdf"},
			{FileName: "data.csv", FilePath: "2026-01/data.csv", FileSize: 60, MimeType: "text/csv"},
		},
	}
	if err := ss.CreateMessages([]*Message{msgA, msgB, msgC}); err != nil {
		t.Fatalf("create multi-attachment messages: %v", err)
	}
	if msgA.Type != "image" || msgA.FileName != "a1.png" || msgA.FilePath != "2026-01/a1.png" ||
		msgA.FileSize != 30 || msgA.MimeType != "image/png" || msgA.Width != 100 || msgA.Height != 50 {
		t.Fatalf("all-image parent projection wrong: %+v", msgA)
	}
	if msgB.Type != "file" || msgB.FileName != "preview.webp" || msgB.FileSize != 70 ||
		msgB.MimeType != "image/webp" {
		t.Fatalf("mixed parent projection wrong: %+v", msgB)
	}
	if msgC.Type != "file" || msgC.FileName != "report.pdf" || msgC.FileSize != 110 {
		t.Fatalf("file parent projection wrong: %+v", msgC)
	}
	for _, tc := range []struct {
		msg  *Message
		want []string
	}{
		{msgA, []string{"image", "image"}},
		{msgB, []string{"image", "file"}},
		{msgC, []string{"file", "file"}},
	} {
		if len(tc.msg.Attachments) != len(tc.want) {
			t.Fatalf("attachment count mismatch: %+v", tc.msg.Attachments)
		}
		for i, wantType := range tc.want {
			att := tc.msg.Attachments[i]
			if att.ID <= 0 || att.MessageID != tc.msg.ID || att.SortOrder != i || att.Type != wantType {
				t.Fatalf("attachment %d metadata wrong: %+v", i, att)
			}
		}
	}

	listed, _, err := ss.ListMessages(ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list hydrated messages: %v", err)
	}
	if len(listed) != 3 || len(listed[0].Attachments) != 2 || len(listed[1].Attachments) != 2 ||
		len(listed[2].Attachments) != 2 {
		t.Fatalf("bulk hydration failed: %+v", listed)
	}
	if listed[1].ID != msgB.ID || listed[1].Attachments[0].FileName != "preview.webp" ||
		listed[1].Attachments[1].FileName != "notes.txt" {
		t.Fatalf("hydrated order wrong: %+v", listed[1])
	}

	searchData, _, err := ss.ListMessages(ListFilter{Query: "data.csv", Limit: 10})
	if err != nil || len(searchData) != 1 || searchData[0].ID != msgC.ID {
		t.Fatalf("second attachment filename search failed: msgs=%+v err=%v", searchData, err)
	}
	searchNotes, _, err := ss.ListMessages(ListFilter{Query: "notes.txt", Limit: 10})
	if err != nil || len(searchNotes) != 1 || searchNotes[0].ID != msgB.ID {
		t.Fatalf("mixed second attachment search failed: msgs=%+v err=%v", searchNotes, err)
	}

	work := st.ForSpace("work")
	workMsg := &Message{
		Type:      "file",
		CreatedAt: 400,
		Attachments: []Attachment{
			{FileName: "work.txt", FilePath: "2026-01/work.txt", FileSize: 1, MimeType: "text/plain"},
		},
	}
	if err := work.CreateMessage(workMsg); err != nil {
		t.Fatalf("create work attachment: %v", err)
	}
	if got, err := work.GetAttachment(msgB.ID, msgB.Attachments[0].ID); err != nil || got != nil {
		t.Fatalf("work read default attachment: att=%+v err=%v", got, err)
	}
	if got, err := ss.GetAttachment(workMsg.ID, workMsg.Attachments[0].ID); err != nil || got != nil {
		t.Fatalf("default read work attachment: att=%+v err=%v", got, err)
	}
	if got, err := ss.GetAttachment(msgB.ID, msgC.Attachments[0].ID); err != nil || got != nil {
		t.Fatalf("mismatched message/attachment lookup succeeded: att=%+v err=%v", got, err)
	}
	if got, err := ss.GetAttachment(msgB.ID, msgB.Attachments[1].ID); err != nil || got == nil || got.Type != "file" {
		t.Fatalf("own attachment lookup failed: att=%+v err=%v", got, err)
	}

	if _, created, err := ss.CreateShare("multi-att-share", msgC.ID, 1, 9999999999999); err != nil || !created {
		t.Fatalf("create multi share: created=%v err=%v", created, err)
	}
	sharedAtt, err := st.ResolvePublicShareAttachment("multi-att-share", msgC.Attachments[1].ID, 5000)
	if err != nil || sharedAtt == nil || sharedAtt.FileName != "data.csv" {
		t.Fatalf("resolve public share attachment: att=%+v err=%v", sharedAtt, err)
	}
	if missing, err := st.ResolvePublicShareAttachment("multi-att-share", 999999, 5000); err != nil || missing != nil {
		t.Fatalf("expected missing public attachment to be nil: att=%+v err=%v", missing, err)
	}

	paths, deleted, err := ss.DeleteMessage(msgB.ID)
	if err != nil || !deleted {
		t.Fatalf("delete multi-attachment message: deleted=%v err=%v", deleted, err)
	}
	if len(paths) != 2 || !containsString(paths, "2026-01/preview.webp") || !containsString(paths, "2026-01/notes.txt") {
		t.Fatalf("delete did not return all unique attachment paths: %v", paths)
	}
	var remainingChildren int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM attachments WHERE message_id = ?`, msgB.ID).Scan(&remainingChildren); err != nil {
		t.Fatalf("count remaining children: %v", err)
	}
	if remainingChildren != 0 {
		t.Fatalf("expected attachment cascade delete, got %d children", remainingChildren)
	}
}

func TestBulkDeletionCollectsAllAttachmentPaths(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	doneTodo := &Message{
		Type:      "file",
		Content:   "finished batch",
		IsTodo:    true,
		Completed: true,
		CreatedAt: 10,
		Attachments: []Attachment{
			{FileName: "todo-a.txt", FilePath: "2026-01/todo-a.txt", FileSize: 1, MimeType: "text/plain"},
			{FileName: "todo-b.txt", FilePath: "2026-01/todo-b.txt", FileSize: 2, MimeType: "text/plain"},
			{FileName: "todo-c.txt", FilePath: "2026-01/todo-c.txt", FileSize: 3, MimeType: "text/plain"},
		},
	}
	if err := ss.CreateMessage(doneTodo); err != nil {
		t.Fatalf("create completed multi todo: %v", err)
	}
	ids, paths, err := ss.DeleteCompletedTodos()
	if err != nil {
		t.Fatalf("delete completed todos: %v", err)
	}
	if len(ids) != 1 || ids[0] != doneTodo.ID || len(paths) != 3 ||
		!containsString(paths, "2026-01/todo-a.txt") ||
		!containsString(paths, "2026-01/todo-b.txt") ||
		!containsString(paths, "2026-01/todo-c.txt") {
		t.Fatalf("completed todo deletion missed child paths: ids=%v paths=%v", ids, paths)
	}

	past := int64(1000)
	expired := &Message{
		Type:      "file",
		Content:   "expired batch",
		ExpiresAt: &past,
		CreatedAt: 20,
		Attachments: []Attachment{
			{FileName: "old-a.bin", FilePath: "2026-01/old-a.bin", FileSize: 4, MimeType: "application/octet-stream"},
			{FileName: "old-b.bin", FilePath: "2026-01/old-b.bin", FileSize: 5, MimeType: "application/octet-stream"},
		},
	}
	activeTodo := &Message{
		Type:      "file",
		IsTodo:    true,
		ExpiresAt: &past,
		CreatedAt: 21,
		Attachments: []Attachment{
			{FileName: "keep.bin", FilePath: "2026-01/keep.bin", FileSize: 6, MimeType: "application/octet-stream"},
		},
	}
	if err := ss.CreateMessages([]*Message{expired, activeTodo}); err != nil {
		t.Fatalf("create expired batch: %v", err)
	}
	batches, err := st.DeleteExpired(past + 1)
	if err != nil {
		t.Fatalf("delete expired: %v", err)
	}
	batch := batches["default"]
	if len(batch.IDs) != 1 || batch.IDs[0] != expired.ID || len(batch.Paths) != 2 ||
		!containsString(batch.Paths, "2026-01/old-a.bin") ||
		!containsString(batch.Paths, "2026-01/old-b.bin") {
		t.Fatalf("expired deletion missed child paths: batch=%+v", batch)
	}
	if got, err := ss.GetMessage(activeTodo.ID); err != nil || got == nil {
		t.Fatalf("active todo should survive expiration: msg=%+v err=%v", got, err)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestCreateMessagesTransactionAtomicity(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	first := &Message{ID: 99, Type: "text", Content: "first", CreatedAt: 1}
	second := &Message{ID: 88, Type: "invalid", Content: "second", CreatedAt: 2}
	if err := ss.CreateMessages([]*Message{first, second}); err == nil {
		t.Fatal("expected invalid type to fail transaction")
	}
	if first.ID != 0 || second.ID != 0 {
		t.Fatalf("expected ids reset after rollback, got first=%d second=%d", first.ID, second.ID)
	}

	stats, err := ss.Stats()
	if err != nil {
		t.Fatalf("stats after rollback: %v", err)
	}
	if stats.TotalMessages != 0 {
		t.Fatalf("expected zero committed rows after rollback, got %d", stats.TotalMessages)
	}

	goodFirst := &Message{Type: "text", Content: "good first", CreatedAt: 3}
	goodSecond := &Message{Type: "text", Content: "good second", CreatedAt: 4}
	if err := ss.CreateMessages([]*Message{goodFirst, goodSecond}); err != nil {
		t.Fatalf("commit valid batch: %v", err)
	}
	if goodFirst.ID <= 0 || goodSecond.ID <= goodFirst.ID {
		t.Fatalf("unexpected committed ids: first=%d second=%d", goodFirst.ID, goodSecond.ID)
	}
}

func TestTodoInvariant(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	nonTodo := &Message{Type: "text", Content: "not a todo", Completed: true, CreatedAt: 1}
	if err := ss.CreateMessage(nonTodo); err != nil {
		t.Fatalf("create non-todo: %v", err)
	}
	if nonTodo.Completed {
		t.Fatal("non-todo completed flag was not cleared on create")
	}
	stored, err := ss.GetMessage(nonTodo.ID)
	if err != nil {
		t.Fatalf("get non-todo: %v", err)
	}
	if stored == nil || stored.Completed {
		t.Fatalf("non-todo persisted as completed: %+v", stored)
	}

	done := true
	updated, err := ss.UpdateMessage(nonTodo.ID, UpdateFields{Completed: &done}, 2)
	if err != nil {
		t.Fatalf("mark non-todo completed: %v", err)
	}
	if updated == nil || updated.Completed {
		t.Fatalf("non-todo update persisted completed=true: %+v", updated)
	}

	todo := &Message{Type: "text", Content: "todo", IsTodo: true, CreatedAt: 3}
	if err := ss.CreateMessage(todo); err != nil {
		t.Fatalf("create todo: %v", err)
	}
	updated, err = ss.UpdateMessage(todo.ID, UpdateFields{Completed: &done}, 4)
	if err != nil {
		t.Fatalf("complete todo: %v", err)
	}
	if updated == nil || !updated.Completed {
		t.Fatalf("todo did not become completed: %+v", updated)
	}

	notTodo := false
	updated, err = ss.UpdateMessage(todo.ID, UpdateFields{IsTodo: &notTodo}, 5)
	if err != nil {
		t.Fatalf("remove todo flag: %v", err)
	}
	if updated == nil || updated.IsTodo || updated.Completed {
		t.Fatalf("todo removal did not clear completed: %+v", updated)
	}

	todoWithCompleted := &Message{Type: "text", Content: "todo 2", IsTodo: true, CreatedAt: 6}
	if err := ss.CreateMessage(todoWithCompleted); err != nil {
		t.Fatalf("create second todo: %v", err)
	}
	updated, err = ss.UpdateMessage(
		todoWithCompleted.ID,
		UpdateFields{IsTodo: &notTodo, Completed: &done},
		7,
	)
	if err != nil {
		t.Fatalf("remove todo flag with completed=true: %v", err)
	}
	if updated == nil || updated.IsTodo || updated.Completed {
		t.Fatalf("completed was not cleared when removing todo: %+v", updated)
	}
}

func TestRemoveFileHandlesMissingAndTraversal(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	if err := st.RemoveFile(""); err != nil {
		t.Fatalf("remove empty path: %v", err)
	}
	if err := st.RemoveFile("2026-01/missing.txt"); err != nil {
		t.Fatalf("remove missing file: %v", err)
	}
	if err := st.RemoveFile("../escape.txt"); err == nil {
		t.Fatal("expected path traversal rejection")
	}
	if err := st.RemoveFile("2026-01/../../escape.txt"); err == nil {
		t.Fatal("expected nested path traversal rejection")
	}

	relPath := "2026-01/remove-me.txt"
	absPath, err := st.ResolveFilePath(relPath)
	if err != nil {
		t.Fatalf("resolve path: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatalf("create file dir: %v", err)
	}
	if err := os.WriteFile(absPath, []byte("remove"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := st.RemoveFile(relPath); err != nil {
		t.Fatalf("remove existing file: %v", err)
	}
	if _, err := os.Stat(absPath); !os.IsNotExist(err) {
		t.Fatalf("expected file to be removed, stat err=%v", err)
	}
}

func TestShareStoreLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	ss := st.ForSpace("default")

	msg := &Message{Type: "text", Content: "share me", CreatedAt: 1000}
	if err := ss.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	other := &Message{Type: "text", Content: "other", CreatedAt: 1100}
	if err := ss.CreateMessage(other); err != nil {
		t.Fatalf("create other message: %v", err)
	}

	s1, created, err := ss.CreateShare("tok-valid-1", msg.ID, 1000, 5000)
	if err != nil || !created {
		t.Fatalf("create first share: created=%v err=%v", created, err)
	}
	if s1.Token != "tok-valid-1" || s1.MessageID != msg.ID || s1.CreatedAt != 1000 || s1.ExpiresAt != 5000 {
		t.Fatalf("unexpected created share: %+v", s1)
	}
	if _, created, err := ss.CreateShare("tok-valid-2", msg.ID, 2000, 6000); err != nil || !created {
		t.Fatalf("create second share: %v", err)
	}
	if _, created, err := ss.CreateShare("tok-expired", msg.ID, 500, 1500); err != nil || !created {
		t.Fatalf("create expired share: %v", err)
	}
	if _, created, err := ss.CreateShare("tok-prune", msg.ID, 600, 2000); err != nil || !created {
		t.Fatalf("create prune share: %v", err)
	}

	got, gotMsg, err := st.ResolvePublicShare("tok-valid-1", 2500)
	if err != nil {
		t.Fatalf("get valid share: %v", err)
	}
	if got == nil || gotMsg == nil || *got != *s1 || gotMsg.ID != msg.ID || gotMsg.SpaceID != "default" {
		t.Fatalf("unexpected active share: share=%+v msg=%+v", got, gotMsg)
	}
	got, gotMsg, err = st.ResolvePublicShare("missing", 2500)
	if err != nil || got != nil || gotMsg != nil {
		t.Fatalf("expected missing share to return nil, nil, nil; got share=%+v msg=%+v err=%v", got, gotMsg, err)
	}

	got, gotMsg, err = st.ResolvePublicShare("tok-expired", 2500)
	if err != nil || got != nil || gotMsg != nil {
		t.Fatalf("expected expired share to return nil, nil, nil; got share=%+v msg=%+v err=%v", got, gotMsg, err)
	}
	got, gotMsg, err = st.ResolvePublicShare("tok-expired", 0)
	if err != nil || got != nil || gotMsg != nil {
		t.Fatalf("expected expired share row to be deleted; got share=%+v msg=%+v err=%v", got, gotMsg, err)
	}

	active, err := ss.ListSharesForMessage(msg.ID, 2500)
	if err != nil {
		t.Fatalf("list shares: %v", err)
	}
	if len(active) != 2 || active[0].Token != "tok-valid-2" || active[1].Token != "tok-valid-1" {
		t.Fatalf("unexpected active share ordering: %+v", active)
	}
	empty, err := ss.ListSharesForMessage(99999, 2500)
	if err != nil {
		t.Fatalf("list empty shares: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty share list, got %#v", empty)
	}

	pruned, err := st.PruneExpiredShares(2500)
	if err != nil {
		t.Fatalf("prune expired shares: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned share, got %d", pruned)
	}

	deleted, err := ss.DeleteShare("tok-valid-1")
	if err != nil || !deleted {
		t.Fatalf("delete share: deleted=%v err=%v", deleted, err)
	}
	deleted, err = ss.DeleteShare("tok-valid-1")
	if err != nil || deleted {
		t.Fatalf("expected second delete to be false: deleted=%v err=%v", deleted, err)
	}

	revoked, err := ss.DeleteSharesForMessage(msg.ID)
	if err != nil {
		t.Fatalf("delete shares for message: %v", err)
	}
	if revoked != 1 {
		t.Fatalf("expected 1 remaining share revoked, got %d", revoked)
	}
	active, err = ss.ListSharesForMessage(msg.ID, 2500)
	if err != nil || len(active) != 0 {
		t.Fatalf("expected no active shares after revoke, got %+v err=%v", active, err)
	}

	if _, created, err := ss.CreateShare("tok-reopen", other.ID, 3000, 9000); err != nil || !created {
		t.Fatalf("create reopen share: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store before reopen: %v", err)
	}

	st, err = Open(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st.Close()
	ss = st.ForSpace("default")

	got, gotMsg, err = st.ResolvePublicShare("tok-reopen", 4000)
	if err != nil || got == nil || gotMsg == nil || got.MessageID != other.ID || got.ExpiresAt != 9000 {
		t.Fatalf("share did not survive reopen: share=%+v msg=%+v err=%v", got, gotMsg, err)
	}

	if _, _, err := ss.DeleteMessage(other.ID); err != nil {
		t.Fatalf("delete parent message: %v", err)
	}
	got, gotMsg, err = st.ResolvePublicShare("tok-reopen", 4000)
	if err != nil || got != nil || gotMsg != nil {
		t.Fatalf("expected cascade delete of share, got share=%+v msg=%+v err=%v", got, gotMsg, err)
	}
}

func TestSpaceIsolationAndOperations(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	def := st.ForSpace("default")
	work := st.ForSpace("work")

	defCursor := &Message{Type: "text", Content: "default cursor content", CreatedAt: 10}
	if err := def.CreateMessage(defCursor); err != nil {
		t.Fatalf("create default cursor: %v", err)
	}
	defPinned := &Message{Type: "text", Content: "default pinned content", Pinned: true, CreatedAt: 11}
	if err := def.CreateMessage(defPinned); err != nil {
		t.Fatalf("create default pinned: %v", err)
	}

	workMsgs := make([]*Message, 0, 6)
	for i := 0; i < 6; i++ {
		m := &Message{Type: "text", Content: fmt.Sprintf("work item %d", i), CreatedAt: int64(100 + i)}
		if err := work.CreateMessage(m); err != nil {
			t.Fatalf("create work item %d: %v", i, err)
		}
		if m.SpaceID != "work" {
			t.Fatalf("expected in-memory space work, got %q", m.SpaceID)
		}
		workMsgs = append(workMsgs, m)
	}

	// Point lookups are scoped.
	if got, err := work.GetMessage(defCursor.ID); err != nil || got != nil {
		t.Fatalf("work read default message: msg=%+v err=%v", got, err)
	}
	if got, err := def.GetMessage(workMsgs[0].ID); err != nil || got != nil {
		t.Fatalf("default read work message: msg=%+v err=%v", got, err)
	}
	if got, err := work.GetMessage(workMsgs[0].ID); err != nil || got == nil || got.SpaceID != "work" || got.Content != "work item 0" {
		t.Fatalf("work read own message: msg=%+v err=%v", got, err)
	}

	// Updates and deletes cannot cross spaces.
	hijack := "hijacked"
	if got, err := work.UpdateMessage(defCursor.ID, UpdateFields{Content: &hijack}, 500); err != nil || got != nil {
		t.Fatalf("work updated default message: msg=%+v err=%v", got, err)
	}
	if filePaths, deleted, err := work.DeleteMessage(defCursor.ID); err != nil || deleted || len(filePaths) != 0 {
		t.Fatalf("work deleted default message: filePaths=%v deleted=%v err=%v", filePaths, deleted, err)
	}
	storedDef, err := def.GetMessage(defCursor.ID)
	if err != nil || storedDef == nil || storedDef.Content != "default cursor content" {
		t.Fatalf("default message changed by foreign operations: msg=%+v err=%v", storedDef, err)
	}

	// Batch atomicity stays inside the space.
	good := &Message{Type: "text", Content: "batch good", CreatedAt: 200}
	bad := &Message{Type: "invalid", Content: "batch bad", CreatedAt: 201}
	if err := work.CreateMessages([]*Message{good, bad}); err == nil {
		t.Fatal("expected invalid batch to fail")
	}
	if good.ID != 0 || bad.ID != 0 {
		t.Fatalf("expected batch ids reset, got first=%d second=%d", good.ID, bad.ID)
	}
	if stats, err := work.Stats(); err != nil || stats.TotalMessages != 6 {
		t.Fatalf("unexpected work stats after failed batch: stats=%+v err=%v", stats, err)
	}

	// Search never crosses space boundaries.
	searchDef, _, err := def.ListMessages(ListFilter{Query: "default"})
	if err != nil || len(searchDef) != 2 {
		t.Fatalf("unexpected default search result: msgs=%+v err=%v", searchDef, err)
	}
	searchWork, _, err := work.ListMessages(ListFilter{Query: "work item"})
	if err != nil || len(searchWork) != 6 {
		t.Fatalf("unexpected work search result: len=%d err=%v", len(searchWork), err)
	}
	crossSearch, _, err := work.ListMessages(ListFilter{Query: "default"})
	if err != nil || len(crossSearch) != 0 {
		t.Fatalf("work search leaked default items: msgs=%+v err=%v", crossSearch, err)
	}

	// Pagination ordering and cursors are space-scoped.
	page1, hasMore, err := work.ListMessages(ListFilter{Limit: 3})
	if err != nil || !hasMore || len(page1) != 3 ||
		page1[0].ID != workMsgs[5].ID || page1[1].ID != workMsgs[4].ID || page1[2].ID != workMsgs[3].ID {
		t.Fatalf("unexpected first page: hasMore=%v msgs=%+v err=%v", hasMore, page1, err)
	}
	page2, hasMore, err := work.ListMessages(ListFilter{Limit: 3, BeforeID: page1[2].ID})
	if err != nil || hasMore || len(page2) != 3 ||
		page2[0].ID != workMsgs[2].ID || page2[1].ID != workMsgs[1].ID || page2[2].ID != workMsgs[0].ID {
		t.Fatalf("unexpected second page: hasMore=%v msgs=%+v err=%v", hasMore, page2, err)
	}
	foreignCursor, hasMore, err := work.ListMessages(ListFilter{Limit: 10, BeforeID: defCursor.ID})
	if err != nil || hasMore || len(foreignCursor) != 6 {
		t.Fatalf("foreign cursor leaked or broke pagination: hasMore=%v msgs=%+v err=%v", hasMore, foreignCursor, err)
	}
	foreignDefCursor, _, err := def.ListMessages(ListFilter{Limit: 10, BeforeID: workMsgs[5].ID})
	if err != nil || len(foreignDefCursor) != 2 || foreignDefCursor[0].ID != defPinned.ID || foreignDefCursor[1].ID != defCursor.ID {
		t.Fatalf("work cursor leaked into default listing: msgs=%+v err=%v", foreignDefCursor, err)
	}

	// Stats are space-scoped.
	defStats, err := def.Stats()
	if err != nil || defStats.TotalMessages != 2 {
		t.Fatalf("unexpected default stats: stats=%+v err=%v", defStats, err)
	}

	// Completed todo deletion is space-scoped.
	defDone := &Message{Type: "text", Content: "default done", IsTodo: true, Completed: true, CreatedAt: 300}
	workDone := &Message{Type: "text", Content: "work done", IsTodo: true, Completed: true, CreatedAt: 301}
	workOpen := &Message{Type: "text", Content: "work open", IsTodo: true, CreatedAt: 302}
	for _, m := range []*Message{defDone, workDone, workOpen} {
		space := def
		if m != defDone {
			space = work
		}
		if err := space.CreateMessage(m); err != nil {
			t.Fatalf("create todo %q: %v", m.Content, err)
		}
	}
	doneIDs, donePaths, err := work.DeleteCompletedTodos()
	if err != nil || len(doneIDs) != 1 || doneIDs[0] != workDone.ID || len(donePaths) != 0 {
		t.Fatalf("unexpected work completed todo delete: ids=%v paths=%v err=%v", doneIDs, donePaths, err)
	}
	if got, err := work.GetMessage(workOpen.ID); err != nil || got == nil {
		t.Fatalf("open work todo should survive: msg=%+v err=%v", got, err)
	}
	if got, err := def.GetMessage(defDone.ID); err != nil || got == nil {
		t.Fatalf("default completed todo should survive work cleanup: msg=%+v err=%v", got, err)
	}

	// DeleteExpired groups results by space and respects pins/active todos.
	past := int64(12345)
	defExpired := &Message{Type: "file", FileName: "def.txt", FilePath: "2026-01/def.txt", ExpiresAt: &past, CreatedAt: 1}
	defPinnedExpired := &Message{Type: "file", FileName: "def-pinned.txt", FilePath: "2026-01/def-pinned.txt", Pinned: true, ExpiresAt: &past, CreatedAt: 1}
	workExpired := &Message{Type: "file", FileName: "work.txt", FilePath: "2026-01/work.txt", ExpiresAt: &past, CreatedAt: 1}
	workActiveTodo := &Message{Type: "file", FileName: "work-todo.txt", FilePath: "2026-01/work-todo.txt", IsTodo: true, ExpiresAt: &past, CreatedAt: 1}
	for _, m := range []*Message{defExpired, defPinnedExpired} {
		if err := def.CreateMessage(m); err != nil {
			t.Fatalf("create default expired %q: %v", m.FileName, err)
		}
	}
	for _, m := range []*Message{workExpired, workActiveTodo} {
		if err := work.CreateMessage(m); err != nil {
			t.Fatalf("create work expired %q: %v", m.FileName, err)
		}
	}
	if _, created, err := work.CreateShare("tok-expired-file", workExpired.ID, 1, past+100); err != nil || !created {
		t.Fatalf("create share for expired file: created=%v err=%v", created, err)
	}

	batches, err := st.DeleteExpired(past + 10)
	if err != nil {
		t.Fatalf("delete expired: %v", err)
	}
	if len(batches) != 2 {
		t.Fatalf("expected batches for two spaces, got %+v", batches)
	}
	defBatch := batches["default"]
	if len(defBatch.IDs) != 1 || defBatch.IDs[0] != defExpired.ID || len(defBatch.Paths) != 1 || defBatch.Paths[0] != "2026-01/def.txt" {
		t.Fatalf("unexpected default batch: %+v", defBatch)
	}
	workBatch := batches["work"]
	if len(workBatch.IDs) != 1 || workBatch.IDs[0] != workExpired.ID || len(workBatch.Paths) != 1 || workBatch.Paths[0] != "2026-01/work.txt" {
		t.Fatalf("unexpected work batch: %+v", workBatch)
	}
	if got, err := def.GetMessage(defPinnedExpired.ID); err != nil || got == nil {
		t.Fatalf("pinned expired message should survive: msg=%+v err=%v", got, err)
	}
	if got, err := work.GetMessage(workActiveTodo.ID); err != nil || got == nil {
		t.Fatalf("active todo attachment should survive: msg=%+v err=%v", got, err)
	}
	if share, msg, err := st.ResolvePublicShare("tok-expired-file", past+10); err != nil || share != nil || msg != nil {
		t.Fatalf("expired message cleanup should cascade share delete: share=%+v msg=%+v err=%v", share, msg, err)
	}

	// Share creation, listing, and revocation are space-owned.
	if _, created, err := def.CreateShare("tok-def", defCursor.ID, 100, 10000); err != nil || !created {
		t.Fatalf("create default share: created=%v err=%v", created, err)
	}
	if _, created, err := work.CreateShare("tok-work", workMsgs[0].ID, 100, 10000); err != nil || !created {
		t.Fatalf("create work share: created=%v err=%v", created, err)
	}
	if share, created, err := work.CreateShare("tok-cross", defCursor.ID, 100, 10000); err != nil || created || share != nil {
		t.Fatalf("cross-space share create should fail cleanly: share=%+v created=%v err=%v", share, created, err)
	}
	if crossList, err := work.ListSharesForMessage(defCursor.ID, 500); err != nil || len(crossList) != 0 {
		t.Fatalf("work listed default shares: shares=%+v err=%v", crossList, err)
	}
	if ownList, err := def.ListSharesForMessage(defCursor.ID, 500); err != nil || len(ownList) != 1 || ownList[0].Token != "tok-def" {
		t.Fatalf("default own shares: shares=%+v err=%v", ownList, err)
	}
	if deleted, err := work.DeleteShare("tok-def"); err != nil || deleted {
		t.Fatalf("work revoked default share: deleted=%v err=%v", deleted, err)
	}
	if revoked, err := work.DeleteSharesForMessage(defCursor.ID); err != nil || revoked != 0 {
		t.Fatalf("work revoked default message shares: revoked=%d err=%v", revoked, err)
	}
	if share, msg, err := st.ResolvePublicShare("tok-def", 500); err != nil || share == nil || msg == nil {
		t.Fatalf("default share should remain resolvable: share=%+v msg=%+v err=%v", share, msg, err)
	}
	if deleted, err := def.DeleteShare("tok-def"); err != nil || !deleted {
		t.Fatalf("default revoke own share: deleted=%v err=%v", deleted, err)
	}
	if _, deleted, err := work.DeleteMessage(workMsgs[0].ID); err != nil || !deleted {
		t.Fatalf("delete work message: deleted=%v err=%v", deleted, err)
	}
	if share, msg, err := st.ResolvePublicShare("tok-work", 500); err != nil || share != nil || msg != nil {
		t.Fatalf("message delete should cascade its share: share=%+v msg=%+v err=%v", share, msg, err)
	}
}

func TestSpaceStoreRejectsEmptySpaceID(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	empty := st.ForSpace("")
	if err := empty.CreateMessage(&Message{Type: "text", Content: "x", CreatedAt: 1}); err == nil {
		t.Fatal("CreateMessage accepted empty space id")
	}
	if err := empty.CreateMessages(nil); err == nil {
		t.Fatal("CreateMessages accepted empty space id")
	}
	if _, err := empty.GetMessage(1); err == nil {
		t.Fatal("GetMessage accepted empty space id")
	}
	if _, err := empty.UpdateMessage(1, UpdateFields{}, 1); err == nil {
		t.Fatal("UpdateMessage accepted empty space id")
	}
	if _, _, err := empty.ListMessages(ListFilter{}); err == nil {
		t.Fatal("ListMessages accepted empty space id")
	}
	if _, _, err := empty.DeleteMessage(1); err == nil {
		t.Fatal("DeleteMessage accepted empty space id")
	}
	if _, _, err := empty.DeleteCompletedTodos(); err == nil {
		t.Fatal("DeleteCompletedTodos accepted empty space id")
	}
	if _, err := empty.Stats(); err == nil {
		t.Fatal("Stats accepted empty space id")
	}
	if _, _, err := empty.CreateShare("tok", 1, 1, 2); err == nil {
		t.Fatal("CreateShare accepted empty space id")
	}
	if _, err := empty.ListSharesForMessage(1, 1); err == nil {
		t.Fatal("ListSharesForMessage accepted empty space id")
	}
	if _, err := empty.DeleteShare("tok"); err == nil {
		t.Fatal("DeleteShare accepted empty space id")
	}
	if _, err := empty.DeleteSharesForMessage(1); err == nil {
		t.Fatal("DeleteSharesForMessage accepted empty space id")
	}
}

func assertSpaceIndexes(t *testing.T, st *Store) {
	t.Helper()
	for _, name := range []string{
		"idx_messages_space_order",
		"idx_messages_space_type_order",
		"idx_messages_space_todo_order",
		"idx_messages_space_order_v2",
		"idx_messages_space_type_order_v2",
		"idx_messages_space_todo_order_v2",
		"idx_messages_space_id",
	} {
		var found string
		err := st.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&found)
		if err != nil || found != name {
			t.Fatalf("missing index %s: found=%q err=%v", name, found, err)
		}
	}
}

func intPtr(v int) *int {
	return &v
}

func int64Ptr(v int64) *int64 {
	return &v
}

func TestSpacePolicyOverridesAndClearToInherit(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ov, err := st.GetSpacePolicyOverride("work")
	if err != nil || ov != nil {
		t.Fatalf("expected no initial override, got ov=%+v err=%v", ov, err)
	}

	if err := st.SetSpacePolicyOverride("work", intPtr(30), int64Ptr(2048), false, false, 100); err != nil {
		t.Fatalf("set both overrides: %v", err)
	}
	ov, err = st.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays == nil || *ov.FileRetentionDays != 30 ||
		ov.MaxStorageMB == nil || *ov.MaxStorageMB != 2048 || ov.UpdatedAt != 100 {
		t.Fatalf("unexpected override after set: %+v err=%v", ov, err)
	}

	// Omitting retention preserves it while updating quota.
	if err := st.SetSpacePolicyOverride("work", nil, int64Ptr(4096), false, false, 200); err != nil {
		t.Fatalf("update quota only: %v", err)
	}
	ov, err = st.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays == nil || *ov.FileRetentionDays != 30 ||
		ov.MaxStorageMB == nil || *ov.MaxStorageMB != 4096 || ov.UpdatedAt != 200 {
		t.Fatalf("omitted retention was not preserved: %+v err=%v", ov, err)
	}

	// Explicitly clearing retention keeps the quota override.
	if err := st.SetSpacePolicyOverride("work", nil, nil, true, false, 300); err != nil {
		t.Fatalf("clear retention: %v", err)
	}
	ov, err = st.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays != nil ||
		ov.MaxStorageMB == nil || *ov.MaxStorageMB != 4096 || ov.UpdatedAt != 300 {
		t.Fatalf("clear retention did not preserve quota: %+v err=%v", ov, err)
	}

	overrides, err := st.ListSpacePolicyOverrides()
	if err != nil || len(overrides) != 1 || overrides["work"].MaxStorageMB == nil {
		t.Fatalf("list overrides mismatch: %+v err=%v", overrides, err)
	}

	// Clearing the last remaining field deletes the row.
	if err := st.SetSpacePolicyOverride("work", nil, nil, false, true, 400); err != nil {
		t.Fatalf("clear quota: %v", err)
	}
	ov, err = st.GetSpacePolicyOverride("work")
	if err != nil || ov != nil {
		t.Fatalf("expected row deleted after clearing all fields, got ov=%+v err=%v", ov, err)
	}
	overrides, err = st.ListSpacePolicyOverrides()
	if err != nil || len(overrides) != 0 {
		t.Fatalf("expected empty override map, got %+v err=%v", overrides, err)
	}

	if err := st.SetSpacePolicyOverride("work", intPtr(-1), nil, false, false, 500); err == nil {
		t.Fatal("expected negative retention to be rejected")
	}
	if err := st.SetSpacePolicyOverride("work", nil, int64Ptr(-1), false, false, 500); err == nil {
		t.Fatal("expected negative quota to be rejected")
	}
}

func TestStorageSummaryAndExpirablePurge(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	def := st.ForSpace("default")
	work := st.ForSpace("work")

	now := int64(1700000000000)
	future := now + 5*86400000
	past := now - 86400000

	mixed := &Message{
		Type:      "file",
		Content:   "mixed note",
		CreatedAt: 10,
		ExpiresAt: &future,
		Attachments: []Attachment{
			{FileName: "photo.png", FilePath: "p/photo.png", FileSize: 100, MimeType: "image/png"},
			{FileName: "doc.pdf", FilePath: "p/doc.pdf", FileSize: 200, MimeType: "application/pdf"},
		},
	}
	permanent := &Message{
		Type:      "image",
		CreatedAt: 20,
		Attachments: []Attachment{
			{FileName: "a.png", FilePath: "p/a.png", FileSize: 300, MimeType: "image/png"},
			{FileName: "b.jpg", FilePath: "p/b.jpg", FileSize: 400, MimeType: "image/jpeg"},
		},
	}
	pinned := &Message{
		Type:      "file",
		Content:   "pinned",
		Pinned:    true,
		CreatedAt: 30,
		ExpiresAt: &future,
		Attachments: []Attachment{
			{FileName: "pin.bin", FilePath: "p/pin.bin", FileSize: 500, MimeType: "application/octet-stream"},
		},
	}
	activeTodo := &Message{
		Type:      "file",
		IsTodo:    true,
		CreatedAt: 40,
		ExpiresAt: &future,
		Attachments: []Attachment{
			{FileName: "todo.bin", FilePath: "p/todo.bin", FileSize: 600, MimeType: "application/octet-stream"},
		},
	}
	text := &Message{Type: "text", Content: "kept text", CreatedAt: 50, ExpiresAt: &future}
	doneTodo := &Message{
		Type:      "file",
		IsTodo:    true,
		Completed: true,
		CreatedAt: 60,
		ExpiresAt: &past,
		Attachments: []Attachment{
			{FileName: "done.bin", FilePath: "p/done.bin", FileSize: 700, MimeType: "application/octet-stream"},
		},
	}
	noExpiry := &Message{
		Type:      "file",
		CreatedAt: 70,
		Attachments: []Attachment{
			{FileName: "keep.bin", FilePath: "p/keep.bin", FileSize: 50, MimeType: "application/octet-stream"},
		},
	}
	if err := def.CreateMessages([]*Message{mixed, permanent, pinned, activeTodo, text, doneTodo, noExpiry}); err != nil {
		t.Fatalf("create default messages: %v", err)
	}
	workMsg := &Message{
		Type:      "file",
		CreatedAt: 80,
		ExpiresAt: &future,
		Attachments: []Attachment{
			{FileName: "w.bin", FilePath: "w/w.bin", FileSize: 999, MimeType: "application/octet-stream"},
		},
	}
	if err := work.CreateMessage(workMsg); err != nil {
		t.Fatalf("create work message: %v", err)
	}

	summary, err := def.StorageSummary(2)
	if err != nil {
		t.Fatalf("storage summary: %v", err)
	}
	if summary.TotalBytes != 2850 {
		t.Fatalf("total bytes = %d, want 2850", summary.TotalBytes)
	}
	if summary.Images.Count != 3 || summary.Images.Bytes != 800 {
		t.Fatalf("images bucket = %+v, want count=3 bytes=800", summary.Images)
	}
	if summary.Files.Count != 5 || summary.Files.Bytes != 2050 {
		t.Fatalf("files bucket = %+v, want count=5 bytes=2050", summary.Files)
	}
	if summary.Images.Bytes+summary.Files.Bytes != summary.TotalBytes {
		t.Fatalf("attachment bytes %d+%d do not reconcile with total %d",
			summary.Images.Bytes, summary.Files.Bytes, summary.TotalBytes)
	}
	if summary.Kept.Count != 4 || summary.Kept.Bytes != 1850 {
		t.Fatalf("kept bucket = %+v, want count=4 bytes=1850", summary.Kept)
	}
	if summary.Expirable.Count != 2 || summary.Expirable.Bytes != 1000 {
		t.Fatalf("expirable bucket = %+v, want count=2 bytes=1000", summary.Expirable)
	}
	if summary.Kept.Bytes+summary.Expirable.Bytes != summary.TotalBytes {
		t.Fatalf("kept+expirable bytes do not reconcile with total")
	}
	if len(summary.Largest) != 2 {
		t.Fatalf("expected 2 largest items, got %+v", summary.Largest)
	}
	largestByID := map[int64]LargestItem{}
	for _, item := range summary.Largest {
		largestByID[item.ID] = item
	}
	if item, ok := largestByID[doneTodo.ID]; !ok || item.Kept || item.FileSize != 700 {
		t.Fatalf("completed todo largest item wrong: %+v ok=%v", item, ok)
	}
	if item, ok := largestByID[permanent.ID]; !ok || !item.Kept || item.AttachmentCount != 2 {
		t.Fatalf("permanent largest item wrong: %+v ok=%v", item, ok)
	}

	used, err := st.SpaceUsedBytesMap()
	if err != nil || used["default"] != 2850 || used["work"] != 999 {
		t.Fatalf("space used bytes map = %+v err=%v", used, err)
	}

	ids, paths, deletedBytes, err := def.DeleteExpirableAttachments()
	if err != nil {
		t.Fatalf("delete expirable attachments: %v", err)
	}
	if deletedBytes != 1000 || len(ids) != 2 {
		t.Fatalf("purge result ids=%v bytes=%d, want 2 ids and 1000 bytes", ids, deletedBytes)
	}
	for _, wantID := range []int64{mixed.ID, doneTodo.ID} {
		found := false
		for _, id := range ids {
			if id == wantID {
				found = true
			}
		}
		if !found {
			t.Fatalf("purged ids %v missing %d", ids, wantID)
		}
	}
	for _, wantPath := range []string{"p/photo.png", "p/doc.pdf", "p/done.bin"} {
		if !containsString(paths, wantPath) {
			t.Fatalf("purged paths %v missing %q", paths, wantPath)
		}
	}
	if len(paths) != 3 {
		t.Fatalf("expected deduplicated 3 paths, got %v", paths)
	}
	for _, keepID := range []int64{text.ID, permanent.ID, pinned.ID, activeTodo.ID, noExpiry.ID} {
		msg, err := def.GetMessage(keepID)
		if err != nil || msg == nil {
			t.Fatalf("kept message %d missing: msg=%+v err=%v", keepID, msg, err)
		}
	}
	if msg, err := work.GetMessage(workMsg.ID); err != nil || msg == nil {
		t.Fatalf("other-space message was purged: msg=%+v err=%v", msg, err)
	}

	after, err := def.StorageSummary(6)
	if err != nil {
		t.Fatalf("summary after purge: %v", err)
	}
	if after.TotalBytes != 1850 || after.Expirable.Count != 0 || after.Expirable.Bytes != 0 || after.Kept.Count != 4 {
		t.Fatalf("unexpected summary after purge: %+v", after)
	}
}

func TestCreateMessagesWithQuota(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	makeFile := func(size int64, name string) *Message {
		return &Message{
			Type:      "file",
			CreatedAt: 1,
			Attachments: []Attachment{
				{FileName: name + "-a", FilePath: "q/" + name + "-a", FileSize: size / 2},
				{FileName: name + "-b", FilePath: "q/" + name + "-b", FileSize: size - size/2},
			},
		}
	}

	first := makeFile(100, "first")
	if err := ss.CreateMessagesWithQuota([]*Message{first}, 100); err != nil {
		t.Fatalf("exact-limit upload failed: %v", err)
	}
	text := &Message{Type: "text", Content: "zero byte text", CreatedAt: 2}
	if err := ss.CreateMessagesWithQuota([]*Message{text}, 100); err != nil {
		t.Fatalf("text at exact quota should pass: %v", err)
	}

	over := makeFile(1, "over")
	if err := ss.CreateMessagesWithQuota([]*Message{over}, 100); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}
	if over.ID != 0 {
		t.Fatalf("expected reset id after quota failure, got %d", over.ID)
	}

	// Whole batch must roll back when one attachment pushes it over the limit.
	batchText := &Message{Type: "text", Content: "should roll back", CreatedAt: 3}
	batchOver := makeFile(1, "batch-over")
	if err := ss.CreateMessagesWithQuota([]*Message{batchText, batchOver}, 100); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected batch ErrQuotaExceeded, got %v", err)
	}
	if batchText.ID != 0 || batchOver.ID != 0 {
		t.Fatalf("expected all ids reset on quota failure, got text=%d file=%d", batchText.ID, batchOver.ID)
	}
	stats, err := ss.Stats()
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.TotalMessages != 2 || stats.TotalBytes != 100 {
		t.Fatalf("quota failure leaked rows: %+v", stats)
	}

	// Non-positive limit means unlimited.
	unlimited := makeFile(250, "unlimited")
	if err := ss.CreateMessagesWithQuota([]*Message{unlimited}, 0); err != nil {
		t.Fatalf("unlimited quota upload failed: %v", err)
	}
	stats, _ = ss.Stats()
	if stats.TotalBytes != 350 {
		t.Fatalf("expected total bytes 350 after unlimited upload, got %+v", stats)
	}
}

func TestRetentionRequestsLifecycleAndApplyExisting(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := int64(1000)
	req1, err := st.UpsertPendingRetentionRequest("work", 30, "need 30", now)
	if err != nil || req1.ID <= 0 || req1.Status != "pending" || req1.RequestedDays != 30 || req1.CreatedAt != now {
		t.Fatalf("first upsert wrong: req=%+v err=%v", req1, err)
	}
	req2, err := st.UpsertPendingRetentionRequest("work", 90, "need 90", now+50)
	if err != nil || req2.ID <= req1.ID || req2.RequestedDays != 90 || req2.Note != "need 90" {
		t.Fatalf("replacement upsert wrong: req=%+v err=%v", req2, err)
	}

	var oldStatus string
	var oldResolved int64
	if err := st.db.QueryRow(
		`SELECT status, resolved_at FROM retention_requests WHERE id = ?`, req1.ID,
	).Scan(&oldStatus, &oldResolved); err != nil {
		t.Fatalf("read replaced request: %v", err)
	}
	if oldStatus != "cancelled" || oldResolved != now+50 {
		t.Fatalf("replaced request was not cancelled: status=%q resolved=%d", oldStatus, oldResolved)
	}

	pending, err := st.GetPendingRetentionRequest("work")
	if err != nil || pending == nil || pending.ID != req2.ID {
		t.Fatalf("get pending wrong: pending=%+v err=%v", pending, err)
	}
	list, err := st.ListPendingRetentionRequests()
	if err != nil || len(list) != 1 || list[0].ID != req2.ID {
		t.Fatalf("list pending wrong: list=%+v err=%v", list, err)
	}
	count, err := st.CountPendingRetentionRequests()
	if err != nil || count != 1 {
		t.Fatalf("pending count = %d err=%v, want 1", count, err)
	}

	if _, err := st.ResolveRetentionRequest(req1.ID, "approve", now+60); !errors.Is(err, ErrRequestNotPending) {
		t.Fatalf("stale replaced request should be ErrRequestNotPending, got %v", err)
	}

	// Approval must preserve an existing quota override while setting retention.
	if err := st.SetSpacePolicyOverride("work", nil, int64Ptr(512), false, false, now+70); err != nil {
		t.Fatalf("seed quota override: %v", err)
	}
	resolved, err := st.ResolveRetentionRequest(req2.ID, "approve", now+100)
	if err != nil || resolved.Status != "approved" || resolved.ResolvedAt != now+100 {
		t.Fatalf("approve request wrong: resolved=%+v err=%v", resolved, err)
	}
	ov, err := st.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays == nil || *ov.FileRetentionDays != 90 ||
		ov.MaxStorageMB == nil || *ov.MaxStorageMB != 512 {
		t.Fatalf("approval policy merge wrong: ov=%+v err=%v", ov, err)
	}
	if _, err := st.ResolveRetentionRequest(req2.ID, "reject", now+110); !errors.Is(err, ErrRequestNotPending) {
		t.Fatalf("re-resolving approved request should fail, got %v", err)
	}

	req3, err := st.UpsertPendingRetentionRequest("work", 0, "", now+200)
	if err != nil {
		t.Fatalf("third upsert: %v", err)
	}
	cancelled, err := st.CancelPendingRetentionRequest("work", now+210)
	if err != nil || !cancelled {
		t.Fatalf("cancel pending: cancelled=%v err=%v", cancelled, err)
	}
	cancelled, err = st.CancelPendingRetentionRequest("work", now+220)
	if err != nil || cancelled {
		t.Fatalf("second cancel should be false: cancelled=%v err=%v", cancelled, err)
	}
	if _, err := st.ResolveRetentionRequest(req3.ID, "approve", now+230); !errors.Is(err, ErrRequestNotPending) {
		t.Fatalf("cancelled request should not resolve, got %v", err)
	}

	// Apply retention to existing expirable rows only.
	work := st.ForSpace("work")
	def := st.ForSpace("default")
	future := now + 10*86400000
	makeAtt := func(created int64, pinned bool) *Message {
		return &Message{
			Type:      "file",
			Pinned:    pinned,
			CreatedAt: created,
			ExpiresAt: &future,
			Attachments: []Attachment{
				{FileName: "f.bin", FilePath: fmt.Sprintf("s/%d.bin", created), FileSize: 10, MimeType: "application/octet-stream"},
			},
		}
	}
	workExp := makeAtt(1, false)
	workPinned := makeAtt(2, true)
	defExp := makeAtt(3, false)
	if err := work.CreateMessages([]*Message{workExp, workPinned}); err != nil {
		t.Fatalf("create work attachments: %v", err)
	}
	if err := def.CreateMessage(defExp); err != nil {
		t.Fatalf("create default attachment: %v", err)
	}
	applyNow := int64(5000000)
	affected, err := st.ApplyRetentionToExistingExpirable("work", 30, applyNow)
	if err != nil || affected != 1 {
		t.Fatalf("apply 30d affected=%d err=%v, want 1", affected, err)
	}
	gotExp, _ := work.GetMessage(workExp.ID)
	if gotExp == nil || gotExp.ExpiresAt == nil || *gotExp.ExpiresAt != applyNow+30*86400000 {
		t.Fatalf("expirable item expiry not updated: %+v", gotExp)
	}
	gotPinned, _ := work.GetMessage(workPinned.ID)
	if gotPinned == nil || gotPinned.ExpiresAt == nil || *gotPinned.ExpiresAt != future {
		t.Fatalf("pinned item expiry should be untouched: %+v", gotPinned)
	}
	gotDef, _ := def.GetMessage(defExp.ID)
	if gotDef == nil || gotDef.ExpiresAt == nil || *gotDef.ExpiresAt != future {
		t.Fatalf("other-space item expiry should be untouched: %+v", gotDef)
	}
	affected, err = st.ApplyRetentionToExistingExpirable("work", 0, applyNow)
	if err != nil || affected != 1 {
		t.Fatalf("apply permanent affected=%d err=%v, want 1", affected, err)
	}
	gotExp, _ = work.GetMessage(workExp.ID)
	if gotExp == nil || gotExp.ExpiresAt != nil {
		t.Fatalf("permanent apply did not clear expiry: %+v", gotExp)
	}

	// UpdateMessageExpiry only touches attachments in the matching space.
	past := int64(9999999)
	updated, err := work.UpdateMessageExpiry(workPinned.ID, &past, 12345)
	if err != nil || updated == nil || updated.ExpiresAt == nil || *updated.ExpiresAt != past || updated.UpdatedAt != 12345 {
		t.Fatalf("update attachment expiry wrong: updated=%+v err=%v", updated, err)
	}
	textMsg := &Message{Type: "text", Content: "text", CreatedAt: 4}
	if err := work.CreateMessage(textMsg); err != nil {
		t.Fatalf("create text: %v", err)
	}
	if updated, err := work.UpdateMessageExpiry(textMsg.ID, &past, 12346); err != nil || updated != nil {
		t.Fatalf("text expiry update should return nil,nil: updated=%+v err=%v", updated, err)
	}
	if updated, err := def.UpdateMessageExpiry(workPinned.ID, &past, 12347); err != nil || updated != nil {
		t.Fatalf("cross-space expiry update should return nil,nil: updated=%+v err=%v", updated, err)
	}
}

func testSpaceInviteHash(label string) []byte {
	sum := sha256.Sum256([]byte(label))
	return sum[:]
}

func testDynamicSpaceRecord(spaceID string, nowMs int64) DynamicSpace {
	hash := make([]byte, 32)
	salt := make([]byte, 16)
	for i := range hash {
		hash[i] = byte(i + 1)
	}
	for i := range salt {
		salt[i] = byte(i + 33)
	}
	return DynamicSpace{
		SpaceID:        spaceID,
		PasswordHash:   hash,
		PasswordSalt:   salt,
		PasswordIters:  210000,
		PasswordAlgo:   "pbkdf2-sha256-v1",
		SessionVersion: 1,
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
	}
}

func TestSpaceInviteLifecycleAndAtomicRedemption(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	tokenHash := testSpaceInviteHash("invite-1")
	inv, err := st.CreateSpaceInvite(tokenHash, "friends", 30, 1000, 2000)
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	if inv.ID <= 0 || inv.SuggestedSpaceID != "friends" || inv.FileRetentionDays != 30 {
		t.Fatalf("unexpected invite: %+v", inv)
	}

	active, err := st.GetActiveSpaceInviteByHash(tokenHash, 1500)
	if err != nil || active == nil || active.ID != inv.ID || string(active.TokenHash) != string(tokenHash) {
		t.Fatalf("active lookup: invite=%+v err=%v", active, err)
	}
	if active, err := st.GetActiveSpaceInviteByHash(tokenHash, 2000); err != nil || active != nil {
		t.Fatalf("expired invite should be unavailable: invite=%+v err=%v", active, err)
	}
	list, err := st.ListActiveSpaceInvites(1500)
	if err != nil || len(list) != 1 || list[0].ID != inv.ID {
		t.Fatalf("active list: %+v err=%v", list, err)
	}

	seed := testDynamicSpaceRecord("friends", 1400)
	redeemed, err := st.RedeemSpaceInvite(tokenHash, seed, 1500)
	if err != nil {
		t.Fatalf("redeem invite: %v", err)
	}
	if redeemed.SpaceID != "friends" || redeemed.SessionVersion != 1 || redeemed.Disabled ||
		redeemed.PasswordAlgo != "pbkdf2-sha256-v1" {
		t.Fatalf("unexpected redeemed space: %+v", redeemed)
	}
	got, err := st.GetDynamicSpace("friends")
	if err != nil || got == nil || string(got.PasswordHash) != string(seed.PasswordHash) ||
		string(got.PasswordSalt) != string(seed.PasswordSalt) || got.PasswordIters != seed.PasswordIters {
		t.Fatalf("stored dynamic space: %+v err=%v", got, err)
	}
	policy, err := st.GetSpacePolicyOverride("friends")
	if err != nil || policy == nil || policy.FileRetentionDays == nil || *policy.FileRetentionDays != 30 || policy.MaxStorageMB != nil {
		t.Fatalf("initial policy: %+v err=%v", policy, err)
	}
	if hasData, err := st.SpaceHasData("friends"); err != nil || !hasData {
		t.Fatalf("created space should report data: hasData=%v err=%v", hasData, err)
	}
	if _, err := st.RedeemSpaceInvite(tokenHash, testDynamicSpaceRecord("friends-2", 1501), 1501); !errors.Is(err, ErrInviteUnavailable) {
		t.Fatalf("second redemption should fail as unavailable: %v", err)
	}

	duplicateHash := testSpaceInviteHash("invite-duplicate")
	if _, err := st.CreateSpaceInvite(duplicateHash, "", 7, 1000, 3000); err != nil {
		t.Fatalf("create duplicate-id invite: %v", err)
	}
	if _, err := st.RedeemSpaceInvite(duplicateHash, testDynamicSpaceRecord("friends", 1501), 1501); !errors.Is(err, ErrSpaceExists) {
		t.Fatalf("duplicate space id should fail: %v", err)
	}
	stillActive, err := st.GetActiveSpaceInviteByHash(duplicateHash, 1501)
	if err != nil || stillActive == nil {
		t.Fatalf("failed duplicate redemption must not consume invite: invite=%+v err=%v", stillActive, err)
	}
	revoked, err := st.RevokeSpaceInvite(stillActive.ID, 1600)
	if err != nil || !revoked {
		t.Fatalf("revoke invite: revoked=%v err=%v", revoked, err)
	}
	if revokedAgain, err := st.RevokeSpaceInvite(stillActive.ID, 1601); err != nil || revokedAgain {
		t.Fatalf("second revoke should be false: revoked=%v err=%v", revokedAgain, err)
	}
	if active, err := st.GetActiveSpaceInviteByHash(duplicateHash, 1501); err != nil || active != nil {
		t.Fatalf("revoked invite should be unavailable: invite=%+v err=%v", active, err)
	}

	expiredHash := testSpaceInviteHash("invite-expired")
	if _, err := st.CreateSpaceInvite(expiredHash, "", 0, 1000, 2000); err != nil {
		t.Fatalf("create expiring invite: %v", err)
	}
	if deleted, err := st.PruneInactiveSpaceInvites(1499); err != nil || deleted != 0 {
		t.Fatalf("early prune should keep invites: deleted=%d err=%v", deleted, err)
	}
	if deleted, err := st.PruneInactiveSpaceInvites(2000); err != nil || deleted != 3 {
		t.Fatalf("prune inactive invites: deleted=%d err=%v", deleted, err)
	}
}

func TestSpaceInviteRejectsOrphanedSpaceData(t *testing.T) {
	cases := []struct {
		name string
		seed func(t *testing.T, st *Store)
	}{
		{
			name: "messages",
			seed: func(t *testing.T, st *Store) {
				t.Helper()
				msg := &Message{Type: "text", Content: "orphan", CreatedAt: 1}
				if err := st.ForSpace("ghost").CreateMessage(msg); err != nil {
					t.Fatalf("seed orphan message: %v", err)
				}
			},
		},
		{
			name: "space_policies",
			seed: func(t *testing.T, st *Store) {
				t.Helper()
				days := 30
				if err := st.SetSpacePolicyOverride("ghost", &days, nil, false, false, 1); err != nil {
					t.Fatalf("seed orphan policy: %v", err)
				}
			},
		},
		{
			name: "retention_requests",
			seed: func(t *testing.T, st *Store) {
				t.Helper()
				if _, err := st.UpsertPendingRetentionRequest("ghost", 30, "", 1); err != nil {
					t.Fatalf("seed orphan retention request: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := Open(t.TempDir())
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer st.Close()

			tc.seed(t, st)
			hasData, err := st.SpaceHasData("ghost")
			if err != nil || !hasData {
				t.Fatalf("orphan data should be detected: hasData=%v err=%v", hasData, err)
			}
			tokenHash := testSpaceInviteHash("orphan-" + tc.name)
			if _, err := st.CreateSpaceInvite(tokenHash, "ghost", 7, 1000, 5000); err != nil {
				t.Fatalf("create invite: %v", err)
			}
			if _, err := st.RedeemSpaceInvite(tokenHash, testDynamicSpaceRecord("ghost", 1500), 1500); !errors.Is(err, ErrSpaceHasOrphanData) {
				t.Fatalf("expected orphan-data rejection, got %v", err)
			}
			active, err := st.GetActiveSpaceInviteByHash(tokenHash, 1500)
			if err != nil || active == nil {
				t.Fatalf("rejected redemption must keep invite active: invite=%+v err=%v", active, err)
			}
			spaces, err := st.ListDynamicSpaces()
			if err != nil || len(spaces) != 0 {
				t.Fatalf("rejected redemption must not create a space: spaces=%+v err=%v", spaces, err)
			}
		})
	}
}

func TestDynamicSpaceSuspensionVersionsAndPublicShareGuard(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := int64(1_700_000_000_000)
	future := now + 86_400_000
	tokenHash := testSpaceInviteHash("suspension-invite")
	if _, err := st.CreateSpaceInvite(tokenHash, "team", 7, now, future); err != nil {
		t.Fatalf("create invite: %v", err)
	}
	if _, err := st.RedeemSpaceInvite(tokenHash, testDynamicSpaceRecord("team", now), now); err != nil {
		t.Fatalf("redeem invite: %v", err)
	}

	team := st.ForSpace("team")
	rel := "team/shared.txt"
	msg := &Message{
		Type:      "file",
		Content:   "shared",
		FileName:  "shared.txt",
		FilePath:  rel,
		FileSize:  6,
		MimeType:  "text/plain",
		CreatedAt: now,
		ExpiresAt: &future,
		Attachments: []Attachment{
			{FileName: "shared.txt", FilePath: rel, FileSize: 6, MimeType: "text/plain"},
		},
	}
	if err := team.CreateMessage(msg); err != nil {
		t.Fatalf("create shared message: %v", err)
	}
	if _, created, err := team.CreateShare("public-share-token", msg.ID, now, future); err != nil || !created {
		t.Fatalf("create share: created=%v err=%v", created, err)
	}

	share, resolved, err := st.ResolvePublicShare("public-share-token", now+1)
	if err != nil || share == nil || resolved == nil || len(resolved.Attachments) != 1 {
		t.Fatalf("resolve active share: share=%+v msg=%+v err=%v", share, resolved, err)
	}
	attID := resolved.Attachments[0].ID
	if att, err := st.ResolvePublicShareAttachment("public-share-token", attID, now+1); err != nil || att == nil {
		t.Fatalf("resolve active attachment: att=%+v err=%v", att, err)
	}

	disabled, err := st.SetDynamicSpaceDisabled("team", true, now+10)
	if err != nil || !disabled.Disabled || disabled.SessionVersion != 2 {
		t.Fatalf("disable space: space=%+v err=%v", disabled, err)
	}
	if share, msg, err := st.ResolvePublicShare("public-share-token", now+2); err != nil || share != nil || msg != nil {
		t.Fatalf("disabled space share should be hidden: share=%+v msg=%+v err=%v", share, msg, err)
	}
	if att, err := st.ResolvePublicShareAttachment("public-share-token", attID, now+2); err != nil || att != nil {
		t.Fatalf("disabled space attachment should be hidden: att=%+v err=%v", att, err)
	}

	enabled, err := st.SetDynamicSpaceDisabled("team", false, now+20)
	if err != nil || enabled.Disabled || enabled.SessionVersion != 3 {
		t.Fatalf("enable space: space=%+v err=%v", enabled, err)
	}
	if share, msg, err := st.ResolvePublicShare("public-share-token", now+3); err != nil || share == nil || msg == nil {
		t.Fatalf("re-enabled share should resolve: share=%+v msg=%+v err=%v", share, msg, err)
	}
	if _, err := st.SetDynamicSpaceDisabled("missing", true, now+30); !errors.Is(err, ErrSpaceNotFound) {
		t.Fatalf("missing dynamic space should return ErrSpaceNotFound: %v", err)
	}
}

func TestSortOrderLegacyMigrationBackfillIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tooko.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	_, err = raw.Exec(`
		CREATE TABLE messages (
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
		);
		INSERT INTO messages (id, type, content, created_at) VALUES
			(2, 'text', 'two', 100),
			(7, 'text', 'seven', 200),
			(11, 'text', 'eleven', 300);
	`)
	if closeErr := raw.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("seed legacy sort db: %v", err)
	}

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	assertSpaceIndexes(t, st)
	ss := st.ForSpace("default")
	for _, id := range []int64{2, 7, 11} {
		msg, err := ss.GetMessage(id)
		if err != nil || msg == nil {
			t.Fatalf("get backfilled message %d: msg=%+v err=%v", id, msg, err)
		}
		if msg.SortOrder != id {
			t.Fatalf("backfilled sort_order for id %d = %d, want %d", id, msg.SortOrder, id)
		}
	}
	// Persist a real permutation so the second open can prove it is not re-backfilled.
	if err := ss.ReorderMessages([]int64{2, 11}); err != nil {
		t.Fatalf("reorder migrated rows: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close first open: %v", err)
	}

	st, err = Open(dir)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer st.Close()
	assertSpaceIndexes(t, st)
	ss = st.ForSpace("default")
	wantSort := map[int64]int64{2: 11, 7: 7, 11: 2}
	for id, want := range wantSort {
		msg, err := ss.GetMessage(id)
		if err != nil || msg == nil {
			t.Fatalf("get reopened message %d: msg=%+v err=%v", id, msg, err)
		}
		if msg.SortOrder != want {
			t.Fatalf("reopened sort_order for id %d = %d, want %d", id, msg.SortOrder, want)
		}
	}
}

func TestCreateMessagesAssignsMonotonicSortOrderAfterReorder(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	var created []*Message
	for i := 0; i < 3; i++ {
		msg := &Message{Type: "text", Content: fmt.Sprintf("item-%d", i), CreatedAt: int64(i + 1)}
		if err := ss.CreateMessage(msg); err != nil {
			t.Fatalf("create message %d: %v", i, err)
		}
		if msg.SortOrder != msg.ID {
			t.Fatalf("new message sort_order = %d, want id %d", msg.SortOrder, msg.ID)
		}
		created = append(created, msg)
	}

	if err := ss.ReorderMessages([]int64{created[0].ID, created[1].ID, created[2].ID}); err != nil {
		t.Fatalf("reverse reorder: %v", err)
	}
	listed, _, err := ss.ListMessages(ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list after reorder: %v", err)
	}
	if len(listed) != 3 || listed[0].ID != created[0].ID || listed[1].ID != created[1].ID || listed[2].ID != created[2].ID {
		t.Fatalf("unexpected reordered list: %+v", listed)
	}

	next := &Message{Type: "text", Content: "newest", CreatedAt: 99}
	if err := ss.CreateMessage(next); err != nil {
		t.Fatalf("create newest: %v", err)
	}
	if next.SortOrder != next.ID || next.ID <= created[2].ID {
		t.Fatalf("new message rank is not monotonic: %+v", next)
	}
	for _, msg := range created {
		if next.SortOrder <= msg.SortOrder {
			t.Fatalf("new sort_order %d is not greater than prior %d", next.SortOrder, msg.SortOrder)
		}
	}
	listed, _, err = ss.ListMessages(ListFilter{Limit: 10})
	if err != nil || len(listed) != 4 || listed[0].ID != next.ID {
		t.Fatalf("new message should list first: msgs=%+v err=%v", listed, err)
	}

	batch := []*Message{
		{Type: "text", Content: "batch-a", CreatedAt: 100},
		{Type: "text", Content: "batch-b", CreatedAt: 101},
	}
	if err := ss.CreateMessages(batch); err != nil {
		t.Fatalf("create batch: %v", err)
	}
	for _, msg := range batch {
		if msg.SortOrder != msg.ID || msg.SortOrder <= next.SortOrder {
			t.Fatalf("batch message rank wrong: %+v, prior=%d", msg, next.SortOrder)
		}
	}
}

func TestReorderMessagesSlotsValidationAndTimestamps(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	def := st.ForSpace("default")
	work := st.ForSpace("work")

	var unpinned []*Message
	for i := 1; i <= 4; i++ {
		msg := &Message{Type: "text", Content: fmt.Sprintf("u%d", i), CreatedAt: int64(i)}
		if err := def.CreateMessage(msg); err != nil {
			t.Fatalf("create u%d: %v", i, err)
		}
		unpinned = append(unpinned, msg)
	}
	pinned := []*Message{
		{Type: "text", Content: "p1", Pinned: true, CreatedAt: 10},
		{Type: "text", Content: "p2", Pinned: true, CreatedAt: 11},
	}
	for i, msg := range pinned {
		if err := def.CreateMessage(msg); err != nil {
			t.Fatalf("create pinned %d: %v", i, err)
		}
	}
	workMsg := &Message{Type: "text", Content: "work", CreatedAt: 20}
	if err := work.CreateMessage(workMsg); err != nil {
		t.Fatalf("create work message: %v", err)
	}

	u1, u2, u3, u4 := unpinned[0], unpinned[1], unpinned[2], unpinned[3]
	edited := "u1 edited"
	u1UpdatedAt := int64(123456789)
	if _, err := def.UpdateMessage(u1.ID, UpdateFields{Content: &edited}, u1UpdatedAt); err != nil {
		t.Fatalf("set u1 updated_at: %v", err)
	}
	u3UpdatedAt := int64(222222222)
	if _, err := def.UpdateMessage(u3.ID, UpdateFields{Content: &edited}, u3UpdatedAt); err != nil {
		t.Fatalf("set u3 updated_at: %v", err)
	}

	before := make(map[int64]Message)
	for _, msg := range append(append([]*Message{}, unpinned...), pinned...) {
		got, err := def.GetMessage(msg.ID)
		if err != nil || got == nil {
			t.Fatalf("snapshot message %d: msg=%+v err=%v", msg.ID, got, err)
		}
		before[msg.ID] = *got
	}

	// Reorder a filtered subset (u1, u3) while hidden u2/u4 keep their exact slots.
	if err := def.ReorderMessages([]int64{u1.ID, u3.ID}); err != nil {
		t.Fatalf("subset reorder: %v", err)
	}
	wantSlots := map[int64]int64{
		u1.ID: before[u3.ID].SortOrder,
		u2.ID: before[u2.ID].SortOrder,
		u3.ID: before[u1.ID].SortOrder,
		u4.ID: before[u4.ID].SortOrder,
	}
	for id, want := range wantSlots {
		got, err := def.GetMessage(id)
		if err != nil || got == nil {
			t.Fatalf("get reordered %d: msg=%+v err=%v", id, got, err)
		}
		if got.SortOrder != want {
			t.Fatalf("sort_order for %d = %d, want exact slot %d", id, got.SortOrder, want)
		}
		if got.UpdatedAt != before[id].UpdatedAt {
			t.Fatalf("reorder touched updated_at for %d: got %d want %d", id, got.UpdatedAt, before[id].UpdatedAt)
		}
	}
	gotU1, _ := def.GetMessage(u1.ID)
	gotU3, _ := def.GetMessage(u3.ID)
	if gotU1 == nil || gotU1.UpdatedAt != u1UpdatedAt || gotU3 == nil || gotU3.UpdatedAt != u3UpdatedAt {
		t.Fatalf("updated_at not preserved: u1=%+v u3=%+v", gotU1, gotU3)
	}

	// Rejections must leave every slot untouched.
	completedTodo := &Message{Type: "text", Content: "done", IsTodo: true, Completed: true, CreatedAt: 30}
	completedTodo2 := &Message{Type: "text", Content: "done2", IsTodo: true, Completed: true, CreatedAt: 31}
	openTodo := &Message{Type: "text", Content: "open", IsTodo: true, CreatedAt: 32}
	for _, msg := range []*Message{completedTodo, completedTodo2, openTodo} {
		if err := def.CreateMessage(msg); err != nil {
			t.Fatalf("create todo: %v", err)
		}
	}
	tooMany := make([]int64, 201)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	cases := []struct {
		name string
		ids  []int64
	}{
		{name: "empty", ids: nil},
		{name: "single", ids: []int64{u1.ID}},
		{name: "duplicate", ids: []int64{u1.ID, u1.ID}},
		{name: "too many", ids: tooMany},
		{name: "cross space", ids: []int64{u1.ID, workMsg.ID}},
		{name: "mixed pinned", ids: []int64{pinned[0].ID, u1.ID}},
		{name: "completed todos", ids: []int64{completedTodo.ID, completedTodo2.ID}},
		{name: "completed mixed", ids: []int64{completedTodo.ID, openTodo.ID}},
	}
	for _, tc := range cases {
		if err := def.ReorderMessages(tc.ids); !errors.Is(err, ErrInvalidReorder) {
			t.Fatalf("%s: expected ErrInvalidReorder, got %v", tc.name, err)
		}
	}
	for _, msg := range append(append([]*Message{}, unpinned...), pinned...) {
		got, err := def.GetMessage(msg.ID)
		if err != nil || got == nil {
			t.Fatalf("get after rejected reorders %d: msg=%+v err=%v", msg.ID, got, err)
		}
		want := before[msg.ID].SortOrder
		if slot, ok := wantSlots[msg.ID]; ok {
			want = slot
		}
		if got.SortOrder != want {
			t.Fatalf("rejected reorder changed slot for %d: got %d want %d", msg.ID, got.SortOrder, want)
		}
	}

	// Pin/unpin and complete/uncomplete must preserve sort_order.
	u2Before, _ := def.GetMessage(u2.ID)
	pinnedTrue := true
	updated, err := def.UpdateMessage(u2.ID, UpdateFields{Pinned: &pinnedTrue}, 500)
	if err != nil || updated == nil || !updated.Pinned || updated.SortOrder != u2Before.SortOrder {
		t.Fatalf("pin changed sort_order: before=%+v updated=%+v err=%v", u2Before, updated, err)
	}
	pinnedFalse := false
	updated, err = def.UpdateMessage(u2.ID, UpdateFields{Pinned: &pinnedFalse}, 501)
	if err != nil || updated == nil || updated.Pinned || updated.SortOrder != u2Before.SortOrder {
		t.Fatalf("unpin changed sort_order: before=%+v updated=%+v err=%v", u2Before, updated, err)
	}
	openBefore, _ := def.GetMessage(openTodo.ID)
	completedTrue := true
	updated, err = def.UpdateMessage(openTodo.ID, UpdateFields{Completed: &completedTrue}, 502)
	if err != nil || updated == nil || !updated.Completed || updated.SortOrder != openBefore.SortOrder {
		t.Fatalf("complete changed sort_order: before=%+v updated=%+v err=%v", openBefore, updated, err)
	}
	completedFalse := false
	updated, err = def.UpdateMessage(openTodo.ID, UpdateFields{Completed: &completedFalse}, 503)
	if err != nil || updated == nil || updated.Completed || updated.SortOrder != openBefore.SortOrder {
		t.Fatalf("uncomplete changed sort_order: before=%+v updated=%+v err=%v", openBefore, updated, err)
	}
}

func TestBeforeIDPaginationAfterReorderCrossesFiftyBoundary(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	const total = 60
	msgs := make([]*Message, 0, total)
	for i := 0; i < total; i++ {
		msg := &Message{Type: "text", Content: fmt.Sprintf("item-%02d", i), CreatedAt: int64(i)}
		if err := ss.CreateMessage(msg); err != nil {
			t.Fatalf("create message %d: %v", i, err)
		}
		msgs = append(msgs, msg)
	}

	// Move the oldest item to the top and the newest to the bottom across the 50/51 boundary.
	if err := ss.ReorderMessages([]int64{msgs[0].ID, msgs[total-1].ID}); err != nil {
		t.Fatalf("boundary reorder: %v", err)
	}

	expected := make([]int64, 0, total)
	expected = append(expected, msgs[0].ID)
	for i := total - 2; i >= 10; i-- {
		expected = append(expected, msgs[i].ID)
	}
	for i := 9; i >= 1; i-- {
		expected = append(expected, msgs[i].ID)
	}
	expected = append(expected, msgs[total-1].ID)

	page1, hasMore, err := ss.ListMessages(ListFilter{Limit: 50})
	if err != nil || !hasMore || len(page1) != 50 {
		t.Fatalf("page 1: hasMore=%v len=%d err=%v", hasMore, len(page1), err)
	}
	for i, msg := range page1 {
		if msg.ID != expected[i] {
			t.Fatalf("page 1 index %d = %d, want %d", i, msg.ID, expected[i])
		}
	}
	page2, hasMore, err := ss.ListMessages(ListFilter{Limit: 50, BeforeID: page1[len(page1)-1].ID})
	if err != nil || hasMore || len(page2) != 10 {
		t.Fatalf("page 2: hasMore=%v len=%d err=%v", hasMore, len(page2), err)
	}
	for i, msg := range page2 {
		if msg.ID != expected[50+i] {
			t.Fatalf("page 2 index %d = %d, want %d", i, msg.ID, expected[50+i])
		}
	}
	combinedIDs := make([]int64, 0, total)
	seen := make(map[int64]struct{}, total)
	for _, msg := range append(append([]Message{}, page1...), page2...) {
		if _, dup := seen[msg.ID]; dup {
			t.Fatalf("duplicate id %d across pages", msg.ID)
		}
		seen[msg.ID] = struct{}{}
		combinedIDs = append(combinedIDs, msg.ID)
	}
	if len(combinedIDs) != total {
		t.Fatalf("combined pages total = %d, want %d", len(combinedIDs), total)
	}
	for i, id := range expected {
		if combinedIDs[i] != id {
			t.Fatalf("combined order index %d = %d, want %d", i, combinedIDs[i], id)
		}
	}

	// A cursor taken from a 51-item page must also continue at the exact next row.
	page51, hasMore, err := ss.ListMessages(ListFilter{Limit: 51})
	if err != nil || !hasMore || len(page51) != 51 {
		t.Fatalf("page51: hasMore=%v len=%d err=%v", hasMore, len(page51), err)
	}
	nextPage, _, err := ss.ListMessages(ListFilter{Limit: 50, BeforeID: page51[50].ID})
	if err != nil || len(nextPage) != total-51 {
		t.Fatalf("next after 51: len=%d err=%v", len(nextPage), err)
	}
	for i, msg := range nextPage {
		if msg.ID != expected[51+i] {
			t.Fatalf("next after 51 index %d = %d, want %d", i, msg.ID, expected[51+i])
		}
	}
}

func TestSQLitePragmasDSNAndForeignKeys(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tooko data dir")
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("open store with spaces in path: %v", err)
	}
	defer st.Close()

	var journalMode string
	if err := st.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil || !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q err=%v, want wal", journalMode, err)
	}
	var foreignKeys int
	if err := st.db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d err=%v, want 1", foreignKeys, err)
	}
	var busyTimeout int
	if err := st.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil || busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d err=%v, want 5000", busyTimeout, err)
	}
	var synchronous int
	if err := st.db.QueryRow(`PRAGMA synchronous`).Scan(&synchronous); err != nil || synchronous != 1 {
		t.Fatalf("synchronous = %d err=%v, want 1 (NORMAL)", synchronous, err)
	}
	if stats := st.db.Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", stats.MaxOpenConnections)
	}

	ss := st.ForSpace("default")
	msg := &Message{Type: "file", FileName: "a.txt", FilePath: "2026-01/a.txt", FileSize: 4, CreatedAt: 1}
	if err := ss.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	if _, ok, err := ss.CreateShare("cascade-token", msg.ID, 1, time.Now().Add(time.Hour).UnixMilli()); err != nil || !ok {
		t.Fatalf("create share: ok=%v err=%v", ok, err)
	}
	if _, ok, err := ss.DeleteMessage(msg.ID); err != nil || !ok {
		t.Fatalf("delete message: ok=%v err=%v", ok, err)
	}
	var shareCount, attachmentCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM shares WHERE message_id = ?`, msg.ID).Scan(&shareCount); err != nil {
		t.Fatalf("count shares: %v", err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM attachments WHERE message_id = ?`, msg.ID).Scan(&attachmentCount); err != nil {
		t.Fatalf("count attachments: %v", err)
	}
	if shareCount != 0 || attachmentCount != 0 {
		t.Fatalf("ON DELETE CASCADE did not clean children: shares=%d attachments=%d", shareCount, attachmentCount)
	}
}

func TestCleanupOrphanFiles(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")
	old := time.Now().Add(-2 * time.Hour)

	writeFile := func(relPath string, modTime time.Time) {
		t.Helper()
		abs, err := st.ResolveFilePath(relPath)
		if err != nil {
			t.Fatalf("resolve %s: %v", relPath, err)
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", relPath, err)
		}
		if err := os.WriteFile(abs, []byte("data"), 0o644); err != nil {
			t.Fatalf("write %s: %v", relPath, err)
		}
		if err := os.Chtimes(abs, modTime, modTime); err != nil {
			t.Fatalf("chtimes %s: %v", relPath, err)
		}
	}

	writeFile("2026-01/keep.txt", old)
	if err := ss.CreateMessage(&Message{
		Type: "file", FileName: "keep.txt", FilePath: "2026-01/keep.txt", FileSize: 4, CreatedAt: 1,
	}); err != nil {
		t.Fatalf("create keep message: %v", err)
	}

	writeFile("2026-01/att1.txt", old)
	writeFile("2026-01/att2.txt", old)
	if err := ss.CreateMessage(&Message{
		Type: "file", Content: "group", CreatedAt: 1,
		Attachments: []Attachment{
			{FileName: "att1.txt", FilePath: "2026-01/att1.txt", FileSize: 4},
			{FileName: "att2.txt", FilePath: "2026-01/att2.txt", FileSize: 4},
		},
	}); err != nil {
		t.Fatalf("create grouped message: %v", err)
	}

	writeFile("2026-01/orphan-old.txt", old)
	writeFile("2026-02/orphan-fresh.txt", time.Now())
	emptyDir := filepath.Join(st.FilesDir(), "2025-12")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatalf("create empty month dir: %v", err)
	}

	removed, err := st.CleanupOrphanFiles(time.Hour)
	if err != nil || removed != 1 {
		t.Fatalf("CleanupOrphanFiles = %d, %v; want 1, nil", removed, err)
	}

	exists := func(relPath string) bool {
		abs, err := st.ResolveFilePath(relPath)
		if err != nil {
			t.Fatalf("resolve %s: %v", relPath, err)
		}
		_, err = os.Stat(abs)
		return err == nil
	}
	for _, relPath := range []string{"2026-01/keep.txt", "2026-01/att1.txt", "2026-01/att2.txt", "2026-02/orphan-fresh.txt"} {
		if !exists(relPath) {
			t.Fatalf("expected referenced or fresh file to remain: %s", relPath)
		}
	}
	if exists("2026-01/orphan-old.txt") {
		t.Fatal("expected old unreferenced file to be removed")
	}
	if _, err := os.Stat(emptyDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty YYYY-MM directory to be removed, stat err=%v", err)
	}
}

func TestExtendMessageExpiryConcurrentAndSetSpacePolicyAndApplyAtomic(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("work")
	now := int64(1_700_000_000_000)
	origExp := now + 10*86400000
	msg := &Message{
		Type: "file", FileName: "a.txt", FilePath: "2026-01/a.txt",
		FileSize: 10, CreatedAt: now, ExpiresAt: &origExp,
	}
	if err := ss.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := ss.ExtendMessageExpiry(msg.ID, 7, now)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("ExtendMessageExpiry: %v", err)
		}
	}
	got, err := ss.GetMessage(msg.ID)
	if err != nil || got == nil || got.ExpiresAt == nil {
		t.Fatalf("GetMessage after extend: %+v err=%v", got, err)
	}
	wantExp := origExp + 14*86400000
	if *got.ExpiresAt != wantExp {
		t.Fatalf("expiry after two concurrent +7d extensions = %d, want %d", *got.ExpiresAt, wantExp)
	}

	if _, err := st.db.Exec(`CREATE TRIGGER fail_expiry_update BEFORE UPDATE OF expires_at ON messages BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatalf("create abort trigger: %v", err)
	}
	if _, _, err := st.SetSpacePolicyAndApply("work", intPtr(30), int64Ptr(2048), false, false, 7, true, now); err == nil {
		t.Fatal("expected SetSpacePolicyAndApply to fail when expiry update aborts")
	}
	if ov, err := st.GetSpacePolicyOverride("work"); err != nil || ov != nil {
		t.Fatalf("policy override should have rolled back: ov=%+v err=%v", ov, err)
	}
	gotAfterFail, err := ss.GetMessage(msg.ID)
	if err != nil || gotAfterFail == nil || gotAfterFail.ExpiresAt == nil || *gotAfterFail.ExpiresAt != wantExp {
		t.Fatalf("message expiry changed despite rollback: %+v err=%v", gotAfterFail, err)
	}
	if _, err := st.db.Exec(`DROP TRIGGER fail_expiry_update`); err != nil {
		t.Fatalf("drop abort trigger: %v", err)
	}

	effDays, applied, err := st.SetSpacePolicyAndApply("work", intPtr(30), int64Ptr(2048), false, false, 7, true, now)
	if err != nil || effDays != 30 || applied != 1 {
		t.Fatalf("SetSpacePolicyAndApply = days %d applied %d err %v; want 30/1/nil", effDays, applied, err)
	}
	ov, err := st.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays == nil || *ov.FileRetentionDays != 30 ||
		ov.MaxStorageMB == nil || *ov.MaxStorageMB != 2048 {
		t.Fatalf("unexpected policy override: %+v err=%v", ov, err)
	}
	got, err = ss.GetMessage(msg.ID)
	if err != nil || got == nil || got.ExpiresAt == nil || *got.ExpiresAt != now+30*86400000 {
		t.Fatalf("applied expiry = %+v err=%v, want now+30d", got, err)
	}

	effDays, applied, err = st.SetSpacePolicyAndApply("work", nil, nil, true, false, 7, true, now+1000)
	if err != nil || effDays != 7 || applied != 1 {
		t.Fatalf("clear retention = days %d applied %d err %v; want 7/1/nil", effDays, applied, err)
	}
	ov, err = st.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays != nil || ov.MaxStorageMB == nil || *ov.MaxStorageMB != 2048 {
		t.Fatalf("clearing retention should preserve quota override: %+v err=%v", ov, err)
	}
	got, err = ss.GetMessage(msg.ID)
	if err != nil || got == nil || got.ExpiresAt == nil || *got.ExpiresAt != now+1000+7*86400000 {
		t.Fatalf("expiry after clear+apply = %+v err=%v", got, err)
	}

	if _, _, err := st.SetSpacePolicyAndApply("work", nil, int64Ptr(config.MaxStorageMBLimit+1), false, false, 7, false, now); err == nil {
		t.Fatal("expected maxStorageMB over MaxStorageMBLimit to be rejected")
	}
}
