package server_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"tooko/internal/auth"
	"tooko/internal/config"
	"tooko/internal/hub"
	"tooko/internal/server"
	"tooko/internal/store"
	"tooko/web"
)

func newTestEnv(t *testing.T, password, apiToken string, retentionDays int) (*httptest.Server, *server.Server, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{
		Port:              "0",
		DataDir:           dir,
		Password:          password,
		APIToken:          apiToken,
		FileRetentionDays: retentionDays,
		MaxUploadMB:       10,
		SessionDays:       0,
		TrustProxy:        true,
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	am, err := auth.New(dir, cfg.Password, cfg.APIToken, cfg.SessionDays, cfg.TrustProxy)
	if err != nil {
		t.Fatalf("init auth: %v", err)
	}

	wsHub := hub.New()
	t.Cleanup(wsHub.Close)

	staticFS, err := web.StaticFS()
	if err != nil {
		t.Fatalf("static fs: %v", err)
	}

	srv := server.New(cfg, st, am, wsHub, staticFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, srv, st, dir
}

func TestConfigTrustProxyDefaultsFalse(t *testing.T) {
	t.Setenv("TOOKO_SPACES", "")
	t.Setenv("TOOKO_TRUST_PROXY", "")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load default config: %v", err)
	}
	if cfg.TrustProxy {
		t.Fatal("expected TOOKO_TRUST_PROXY to default to false")
	}

	t.Setenv("TOOKO_TRUST_PROXY", "true")
	cfg, err = config.Load()
	if err != nil {
		t.Fatalf("load config with trust proxy: %v", err)
	}
	if !cfg.TrustProxy {
		t.Fatal("expected explicit TOOKO_TRUST_PROXY=true to remain supported")
	}
}

func TestConfigMaxBatchDefaultsAndValidation(t *testing.T) {
	t.Setenv("TOOKO_SPACES", "")
	t.Setenv("TOOKO_MAX_UPLOAD_MB", "100")
	t.Setenv("TOOKO_MAX_BATCH_MB", "")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load default batch config: %v", err)
	}
	if cfg.MaxBatchMB != 400 {
		t.Fatalf("expected default max batch 400 MB, got %d", cfg.MaxBatchMB)
	}

	t.Setenv("TOOKO_MAX_BATCH_MB", "50")
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "TOOKO_MAX_BATCH_MB must be >= TOOKO_MAX_UPLOAD_MB") {
		t.Fatalf("expected max batch validation error, got %v", err)
	}

	t.Setenv("TOOKO_MAX_BATCH_MB", "200")
	cfg, err = config.Load()
	if err != nil || cfg.MaxBatchMB != 200 {
		t.Fatalf("unexpected explicit max batch config: cfg=%+v err=%v", cfg, err)
	}

	t.Setenv("TOOKO_MAX_UPLOAD_MB", "0")
	t.Setenv("TOOKO_MAX_BATCH_MB", "")
	cfg, err = config.Load()
	if err != nil || cfg.MaxBatchMB != 0 {
		t.Fatalf("expected zero default batch when upload is zero: cfg=%+v err=%v", cfg, err)
	}

	t.Setenv("TOOKO_MAX_UPLOAD_MB", "100")
	t.Setenv("TOOKO_MAX_BATCH_MB", "0")
	cfg, err = config.Load()
	if err != nil || cfg.MaxBatchMB != 0 {
		t.Fatalf("expected explicit zero batch to be allowed: cfg=%+v err=%v", cfg, err)
	}
}

func makePNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 47, G: 106, B: 142, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestAuthMessagingEditPinAndWSHeartbeat(t *testing.T) {
	ts, _, _, dir := newTestEnv(t, "secret123", "tok_live_abc", 7)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Unauthenticated request is rejected.
	resp, err := client.Get(ts.URL + "/api/messages")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// 2. Bearer API token works without login cookie.
	tokReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/messages/text", strings.NewReader(`{"content":"via api token"}`))
	tokReq.Header.Set("Authorization", "Bearer tok_live_abc")
	tokReq.Header.Set("Content-Type", "application/json")
	resp, err = (&http.Client{}).Do(tokReq)
	if err != nil {
		t.Fatal(err)
	}
	var apiMsg store.Message
	_ = json.NewDecoder(resp.Body).Decode(&apiMsg)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || apiMsg.Content != "via api token" {
		t.Fatalf("bearer token create failed: status=%d msg=%+v", resp.StatusCode, apiMsg)
	}

	// Invalid Bearer token is rejected.
	badTokReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/messages", nil)
	badTokReq.Header.Set("Authorization", "Bearer wrong_token")
	resp, err = (&http.Client{}).Do(badTokReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad bearer token, got %d", resp.StatusCode)
	}

	// 3. Login with password gets permanent rolling cookie.
	resp, err = client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"password":"secret123"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Set-Cookie"), "Max-Age=34560000") {
		t.Fatalf("login failed or missing 400-day cookie: status=%d cookie=%q", resp.StatusCode, resp.Header.Get("Set-Cookie"))
	}

	// Status refreshes permanent cookie.
	resp, err = client.Get(ts.URL + "/api/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Set-Cookie"), "tooko_session=v2.default.0.") {
		t.Fatalf("expected refreshed permanent cookie, got %q", resp.Header.Get("Set-Cookie"))
	}

	// 4. WebSocket connection + application-level ping/pong heartbeat.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws"
	wsHeader := http.Header{}
	for _, c := range jar.Cookies(resp.Request.URL) {
		wsHeader.Add("Cookie", c.String())
	}
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeader)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer wsConn.Close()

	if err := wsConn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatalf("ws write ping: %v", err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, pongPayload, err := wsConn.ReadMessage()
	if err != nil || string(pongPayload) != "pong" {
		t.Fatalf("expected pong, got %q err=%v", pongPayload, err)
	}

	// 5. Create second text message, then edit + pin the first one and verify WS message:updated + ordering.
	resp, err = client.Post(ts.URL+"/api/messages/text", "application/json", strings.NewReader(`{"content":"second message"}`))
	if err != nil {
		t.Fatal(err)
	}
	var secondMsg store.Message
	_ = json.NewDecoder(resp.Body).Decode(&secondMsg)
	_ = resp.Body.Close()

	// Drain message:created event.
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, _ = wsConn.ReadMessage()

	// Test ?after=<apiMsg.ID> returns only secondMsg.
	resp, err = client.Get(ts.URL + "/api/messages?after=" + stringInt(apiMsg.ID))
	if err != nil {
		t.Fatal(err)
	}
	var afterRes struct {
		Messages []store.Message `json:"messages"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&afterRes)
	_ = resp.Body.Close()
	if len(afterRes.Messages) != 1 || afterRes.Messages[0].ID != secondMsg.ID {
		t.Fatalf("expected only secondMsg after %d, got %+v", apiMsg.ID, afterRes.Messages)
	}

	// Inline edit + pin first message via PATCH.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/messages/"+stringInt(apiMsg.ID), strings.NewReader(`{"content":"edited text","pinned":true}`))
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var updatedMsg store.Message
	_ = json.NewDecoder(resp.Body).Decode(&updatedMsg)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || updatedMsg.Content != "edited text" || !updatedMsg.Pinned {
		t.Fatalf("unexpected patched msg: status=%d msg=%+v", resp.StatusCode, updatedMsg)
	}

	// Verify WS broadcast message:updated.
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, updPayload, err := wsConn.ReadMessage()
	if err != nil || !strings.Contains(string(updPayload), `"message:updated"`) {
		t.Fatalf("expected message:updated ws event, got %q err=%v", updPayload, err)
	}

	// Verify pinned item sorts first ahead of newer secondMsg.
	resp, err = client.Get(ts.URL + "/api/messages")
	if err != nil {
		t.Fatal(err)
	}
	var listRes struct {
		Messages []store.Message `json:"messages"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	_ = resp.Body.Close()
	if len(listRes.Messages) != 2 || listRes.Messages[0].ID != apiMsg.ID || !listRes.Messages[0].Pinned {
		t.Fatalf("expected pinned apiMsg first, got %+v", listRes.Messages)
	}

	// 6. Upload PNG + SVG (SVG must be classified as file with sandbox CSP).
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "截图.png")
	_, _ = fw.Write(makePNGBytes(t, 24, 16))
	fw2, _ := mw.CreateFormFile("file", "vector.svg")
	_, _ = fw2.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/messages/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var uploadRes struct {
		Messages []store.Message `json:"messages"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&uploadRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || len(uploadRes.Messages) != 2 {
		t.Fatalf("upload failed: status=%d len=%d", resp.StatusCode, len(uploadRes.Messages))
	}
	imgMsg := uploadRes.Messages[0]
	svgMsg := uploadRes.Messages[1]
	if imgMsg.Type != "image" || imgMsg.Width != 24 || imgMsg.Height != 16 || svgMsg.Type != "file" {
		t.Fatalf("unexpected upload classification: img=%+v svg=%+v", imgMsg, svgMsg)
	}

	// 7. Temporary read-only share link works without auth and invalidates on delete.
	resp, err = client.Post(ts.URL+"/api/messages/"+stringInt(imgMsg.ID)+"/share", "application/json", strings.NewReader(`{"ttlMinutes":10}`))
	if err != nil {
		t.Fatal(err)
	}
	var shareRes struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&shareRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || shareRes.Token == "" {
		t.Fatalf("share create failed: status=%d res=%+v", resp.StatusCode, shareRes)
	}

	anon := &http.Client{}
	resp, err = anon.Get(ts.URL + shareRes.URL + "?lang=zh")
	if err != nil {
		t.Fatal(err)
	}
	pageBytes, _ := io.ReadAll(resp.Body)
	if resp.Header.Get("X-Frame-Options") != "DENY" ||
		resp.Header.Get("Referrer-Policy") != "no-referrer" ||
		resp.Header.Get("X-Robots-Tag") != "noindex, nofollow" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("unexpected share page security headers: %v", resp.Header)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(pageBytes), "临时只读") {
		t.Fatalf("expected public share page, status=%d", resp.StatusCode)
	}

	resp, err = anon.Get(ts.URL + shareRes.URL + "/file")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/png") {
		t.Fatalf("expected shared png file, status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if cacheControl := resp.Header.Get("Cache-Control"); cacheControl != "no-store" {
		t.Fatalf("expected public share Cache-Control no-store, got %q", cacheControl)
	}
	_ = resp.Body.Close()

	resp, err = client.Get(ts.URL + "/api/files/" + stringInt(imgMsg.ID))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected authenticated file 200, got %d", resp.StatusCode)
	}
	if cacheControl := resp.Header.Get("Cache-Control"); cacheControl != "private, no-store" {
		t.Fatalf("unexpected authenticated file Cache-Control: %q", cacheControl)
	}
	_ = resp.Body.Close()

	// Delete image message invalidates both file on disk and share link.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/messages/"+stringInt(imgMsg.ID), nil)
	resp, err = client.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	resp, err = anon.Get(ts.URL + shareRes.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone after item delete, got %d", resp.StatusCode)
	}

	resp, err = anon.Get(ts.URL + shareRes.URL + "/file")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected non-cacheable 404 for deleted share file, got status=%d cache=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}

	fileCount := 0
	_ = filepath.WalkDir(filepath.Join(dir, "files"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			fileCount++
		}
		return nil
	})
	if fileCount != 1 {
		t.Fatalf("expected 1 remaining file on disk, got %d", fileCount)
	}
}

func TestPinnedSkipsExpirationAndWebShareTarget(t *testing.T) {
	ts, srv, st, _ := newTestEnv(t, "", "", 7)
	ss := st.ForSpace("default")

	// Expired pinned file MUST survive RunCleanup.
	pinnedPath := "2026-01/pinned.txt"
	absPinned, _ := st.ResolveFilePath(pinnedPath)
	_ = os.MkdirAll(filepath.Dir(absPinned), 0o755)
	_ = os.WriteFile(absPinned, []byte("keep me"), 0o644)

	unpinnedPath := "2026-01/old.txt"
	absUnpinned, _ := st.ResolveFilePath(unpinnedPath)
	_ = os.WriteFile(absUnpinned, []byte("delete me"), 0o644)

	past := time.Now().Add(-time.Hour).UnixMilli()
	pinnedFile := &store.Message{
		Type:      "file",
		FileName:  "pinned.txt",
		FilePath:  pinnedPath,
		FileSize:  7,
		Pinned:    true,
		CreatedAt: past,
		ExpiresAt: &past,
	}
	unpinnedFile := &store.Message{
		Type:      "file",
		FileName:  "old.txt",
		FilePath:  unpinnedPath,
		FileSize:  9,
		Pinned:    false,
		CreatedAt: past,
		ExpiresAt: &past,
	}
	if err := ss.CreateMessage(pinnedFile); err != nil {
		t.Fatal(err)
	}
	if err := ss.CreateMessage(unpinnedFile); err != nil {
		t.Fatal(err)
	}

	if cleaned := srv.RunCleanup(); cleaned != 1 {
		t.Fatalf("expected 1 cleaned item (only unpinned), got %d", cleaned)
	}
	if _, err := os.Stat(absPinned); err != nil {
		t.Fatalf("pinned file should still exist on disk: %v", err)
	}
	if _, err := os.Stat(absUnpinned); !os.IsNotExist(err) {
		t.Fatalf("unpinned expired file should be removed")
	}

	// Unpinning allows next cleanup to remove it.
	unpin := false
	if _, err := ss.UpdateMessage(pinnedFile.ID, store.UpdateFields{Pinned: &unpin}, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if cleaned := srv.RunCleanup(); cleaned != 1 {
		t.Fatalf("expected unpinned expired file to be cleaned, got %d", cleaned)
	}

	// Old orphan files on disk are swept by RunCleanup.
	orphanPath := "2026-01/orphan.txt"
	absOrphan, _ := st.ResolveFilePath(orphanPath)
	if err := os.MkdirAll(filepath.Dir(absOrphan), 0o755); err != nil {
		t.Fatalf("mkdir orphan dir: %v", err)
	}
	if err := os.WriteFile(absOrphan, []byte("orphan"), 0o644); err != nil {
		t.Fatalf("write orphan file: %v", err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(absOrphan, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes orphan file: %v", err)
	}
	if cleaned := srv.RunCleanup(); cleaned != 0 {
		t.Fatalf("expected no expired messages during orphan sweep, got %d", cleaned)
	}
	if _, err := os.Stat(absOrphan); !os.IsNotExist(err) {
		t.Fatalf("expected RunCleanup to sweep old orphan file, stat err=%v", err)
	}

	// Test PWA Web Share Target POST /share.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("title", "测试标题")
	_ = mw.WriteField("url", "https://tooko.example.com")
	_ = mw.Close()

	noRedirect := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/share", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("expected 303 redirect to /, got %d loc=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	msgs, _, err := ss.ListMessages(store.ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0].Content, "测试标题") || !strings.Contains(msgs[0].Content, "https://tooko.example.com") {
		t.Fatalf("unexpected shared message: %+v", msgs)
	}
}

func TestTodoLifecycleAndLegacyDBMigration(t *testing.T) {
	// 1. Simulate a legacy tooko.db with old CHECK(type IN ('text', 'image', 'file')) and no completed column.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tooko.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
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
			pinned INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER
		);
		INSERT INTO messages (type, content, created_at) VALUES ('text', 'legacy note', 1700000000000);
	`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatalf("seed legacy db: %v", err)
	}

	// Open with current Store — must migrate atomically and preserve legacy row.
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	defer st.Close()
	ss := st.ForSpace("default")

	cfg := config.Config{Port: "0", DataDir: dir, FileRetentionDays: 7, MaxUploadMB: 10, TrustProxy: true}
	am, err := auth.New(dir, "", "", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	wsHub := hub.New()
	defer wsHub.Close()
	staticFS, _ := web.StaticFS()
	ts := httptest.NewServer(server.New(cfg, st, am, wsHub, staticFS))
	defer ts.Close()

	client := &http.Client{}

	// 2. Create a new text todo directly.
	resp, err := client.Post(ts.URL+"/api/messages/text", "application/json", strings.NewReader(`{"content":"买牛奶","isTodo":true}`))
	if err != nil {
		t.Fatal(err)
	}
	var todo1 store.Message
	_ = json.NewDecoder(resp.Body).Decode(&todo1)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || todo1.Type != "text" || !todo1.IsTodo || todo1.Completed {
		t.Fatalf("unexpected created todo: status=%d msg=%+v", resp.StatusCode, todo1)
	}

	// 3. Convert the migrated legacy text note (id=1) into a todo.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/messages/1", strings.NewReader(`{"isTodo":true}`))
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var converted store.Message
	_ = json.NewDecoder(resp.Body).Decode(&converted)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || converted.Type != "text" || !converted.IsTodo || converted.Content != "legacy note" {
		t.Fatalf("convert text to todo failed: status=%d msg=%+v", resp.StatusCode, converted)
	}

	// 4. Upload a file as todo directly, verify active file todo skips expiration cleanup, then toggle it.
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	_ = mw.WriteField("isTodo", "1")
	_ = mw.WriteField("content", "打印报销单")
	fw, _ := mw.CreateFormFile("file", "receipt.txt")
	_, _ = fw.Write([]byte("invoice 123"))
	_ = mw.Close()

	upResp, err := client.Post(ts.URL+"/api/messages/upload", mw.FormDataContentType(), &upBuf)
	if err != nil {
		t.Fatal(err)
	}
	var upRes struct {
		Messages []store.Message `json:"messages"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upRes)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated || len(upRes.Messages) != 1 || upRes.Messages[0].Type != "file" || !upRes.Messages[0].IsTodo {
		t.Fatalf("upload file todo failed: status=%d res=%+v", upResp.StatusCode, upRes)
	}
	fileTodo := upRes.Messages[0]

	// Active uncompleted file todo must skip expiration cleanup.
	expiredBatches, err := st.DeleteExpired(time.Now().Add(30 * 24 * time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if len(expiredBatches) != 0 {
		t.Fatalf("expected active file todo to skip expiration, got deleted=%v", expiredBatches)
	}

	// 5. Mark newer todo1 and fileTodo as completed -> they must sink below uncompleted legacy todo (id=1).
	for _, targetID := range []int64{todo1.ID, fileTodo.ID} {
		doneReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/messages/"+stringInt(targetID), strings.NewReader(`{"completed":true}`))
		doneReq.Header.Set("Content-Type", "application/json")
		resp, err = client.Do(doneReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("mark completed failed for id=%d: status=%d", targetID, resp.StatusCode)
		}
	}

	resp, err = client.Get(ts.URL + "/api/messages?type=todo")
	if err != nil {
		t.Fatal(err)
	}
	var listRes struct {
		Messages []store.Message `json:"messages"`
		Stats    store.Stats     `json:"stats"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	_ = resp.Body.Close()
	if len(listRes.Messages) != 3 || listRes.Messages[0].ID != 1 || !listRes.Messages[1].Completed || !listRes.Messages[2].Completed {
		t.Fatalf("expected uncompleted id=1 first and completed todos after, got %+v", listRes.Messages)
	}
	if listRes.Stats.TodoCount != 3 || listRes.Stats.TodoDoneCount != 2 || listRes.Stats.FileCount != 1 {
		t.Fatalf("unexpected todo stats: %+v", listRes.Stats)
	}

	// 6. Clear completed todos removes todo1 and fileTodo (including its disk file), leaving id=1.
	clrReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/messages/todos/completed", nil)
	resp, err = client.Do(clrReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear completed failed: status=%d", resp.StatusCode)
	}

	remaining, _, err := ss.ListMessages(store.ListFilter{Type: "todo", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != 1 {
		t.Fatalf("expected only uncompleted id=1 remaining, got %+v", remaining)
	}

	// 7. Removing id=1 from todo keeps it as a normal text note.
	unReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/messages/1", strings.NewReader(`{"isTodo":false}`))
	unReq.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(unReq)
	if err != nil {
		t.Fatal(err)
	}
	var untodo store.Message
	_ = json.NewDecoder(resp.Body).Decode(&untodo)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || untodo.Type != "text" || untodo.IsTodo {
		t.Fatalf("remove from todo failed: status=%d msg=%+v", resp.StatusCode, untodo)
	}
}

func TestSlowWebSocketClientEviction(t *testing.T) {
	wsHub := hub.New()
	t.Cleanup(wsHub.Close)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		wsHub.ServeWS("default", w, r)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatalf("write heartbeat ping: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, pong, err := conn.ReadMessage()
	if err != nil || string(pong) != "pong" {
		t.Fatalf("expected pong before filling queue, got %q err=%v", pong, err)
	}

	payload := strings.Repeat("x", 64*1024)
	for i := 0; i < 512; i++ {
		wsHub.Broadcast("default", "slow-client-test", payload)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			t.Fatal("slow client remained connected instead of being evicted")
		}
		return
	}
}

func TestSharePersistenceEndpointsAndLocalizedPages(t *testing.T) {
	dir := t.TempDir()
	client := &http.Client{}

	staticFS, err := web.StaticFS()
	if err != nil {
		t.Fatalf("static fs: %v", err)
	}
	startServer := func(st *store.Store) (*httptest.Server, *hub.Hub) {
		t.Helper()
		cfg := config.Config{
			Port:              "0",
			DataDir:           dir,
			FileRetentionDays: 7,
			MaxUploadMB:       10,
			SessionDays:       0,
			TrustProxy:        true,
		}
		am, err := auth.New(dir, "", "", cfg.SessionDays, cfg.TrustProxy)
		if err != nil {
			t.Fatalf("init auth: %v", err)
		}
		wsHub := hub.New()
		return httptest.NewServer(server.New(cfg, st, am, wsHub, staticFS)), wsHub
	}
	createShare := func(baseURL string, messageID int64, ttlMinutes string) (string, int64) {
		t.Helper()
		resp, err := client.Post(
			baseURL+"/api/messages/"+stringInt(messageID)+"/share",
			"application/json",
			strings.NewReader(`{"ttlMinutes":`+ttlMinutes+`}`),
		)
		if err != nil {
			t.Fatalf("create share: %v", err)
		}
		defer resp.Body.Close()
		var res struct {
			Token     string `json:"token"`
			URL       string `json:"url"`
			ExpiresAt int64  `json:"expiresAt"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			t.Fatalf("decode share response: %v", err)
		}
		if resp.StatusCode != http.StatusCreated || res.Token == "" || res.URL != "/s/"+res.Token || res.ExpiresAt <= time.Now().UnixMilli() {
			t.Fatalf("unexpected create share response: status=%d res=%+v", resp.StatusCode, res)
		}
		return res.Token, res.ExpiresAt
	}
	getPage := func(baseURL, path string, acceptLanguage string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
		if err != nil {
			t.Fatalf("build page request: %v", err)
		}
		if acceptLanguage != "" {
			req.Header.Set("Accept-Language", acceptLanguage)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("get share page: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read share page: %v", err)
		}
		return resp, string(body)
	}

	st1, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open first store: %v", err)
	}
	st1SS := st1.ForSpace("default")
	now := time.Now().UnixMilli()
	textMsg := &store.Message{Type: "text", Content: "persistent share text", CreatedAt: now}
	imageMsg := &store.Message{Type: "image", FileName: "photo.png", FileSize: 1234, MimeType: "image/png", CreatedAt: now}
	fileMsg := &store.Message{Type: "file", FileName: "notes.txt", FileSize: 42, MimeType: "text/plain", CreatedAt: now}
	for _, msg := range []*store.Message{textMsg, imageMsg, fileMsg} {
		if err := st1SS.CreateMessage(msg); err != nil {
			t.Fatalf("create message: %v", err)
		}
	}

	ts1, hub1 := startServer(st1)
	textToken1, _ := createShare(ts1.URL, textMsg.ID, "60")
	textToken2, _ := createShare(ts1.URL, textMsg.ID, "10")
	imageToken, _ := createShare(ts1.URL, imageMsg.ID, "10")
	fileToken, _ := createShare(ts1.URL, fileMsg.ID, "10")

	resp, err := client.Get(ts1.URL + "/api/messages/" + stringInt(textMsg.ID) + "/shares")
	if err != nil {
		t.Fatal(err)
	}
	var listRes struct {
		Shares []struct {
			Token     string `json:"token"`
			URL       string `json:"url"`
			CreatedAt int64  `json:"createdAt"`
			ExpiresAt int64  `json:"expiresAt"`
		} `json:"shares"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listRes); err != nil {
		t.Fatalf("decode list shares: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(listRes.Shares) != 2 {
		t.Fatalf("expected 2 shares, status=%d res=%+v", resp.StatusCode, listRes.Shares)
	}
	for _, share := range listRes.Shares {
		if share.Token == "" || share.URL != "/s/"+share.Token || share.CreatedAt <= 0 || share.ExpiresAt <= time.Now().UnixMilli() {
			t.Fatalf("unexpected listed share: %+v", share)
		}
	}

	revokeReq, _ := http.NewRequest(http.MethodDelete, ts1.URL+"/api/shares/"+textToken2, nil)
	resp, err = client.Do(revokeReq)
	if err != nil {
		t.Fatal(err)
	}
	var revokeRes struct {
		Revoked bool `json:"revoked"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&revokeRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !revokeRes.Revoked {
		t.Fatalf("expected single share revoke, status=%d res=%+v", resp.StatusCode, revokeRes)
	}

	revokeAgainReq, _ := http.NewRequest(http.MethodDelete, ts1.URL+"/api/shares/"+textToken2, nil)
	resp, err = client.Do(revokeAgainReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when revoking missing share, got %d", resp.StatusCode)
	}

	resp, body := getPage(ts1.URL, "/s/"+textToken2+"?lang=zh", "")
	if resp.StatusCode != http.StatusGone || !strings.Contains(body, "分享链接已失效或内容已删除") {
		t.Fatalf("expected revoked share 410 page, status=%d body=%q", resp.StatusCode, body)
	}

	// Query language wins over Accept-Language, while Accept-Language is used when no query is present.
	resp, body = getPage(ts1.URL, "/s/"+textToken1+"?lang=en", "zh-CN,zh;q=0.9")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `lang="en"`) || !strings.Contains(body, "Temporary read-only · ~") || !strings.Contains(body, "Copy text") {
		t.Fatalf("expected English share page from ?lang=en, status=%d body=%q", resp.StatusCode, body)
	}
	if cache := resp.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("expected no-store share page, got %q", cache)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "style-src 'unsafe-inline'") || !strings.Contains(csp, "script-src 'unsafe-inline'") || !strings.Contains(csp, "img-src 'self' data:") {
		t.Fatalf("unexpected share page CSP: %q", csp)
	}

	resp, body = getPage(ts1.URL, "/s/"+textToken1, "zh-CN,zh;q=0.9")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `lang="zh-CN"`) || !strings.Contains(body, "临时只读 · 剩余约") || !strings.Contains(body, "复制文本") {
		t.Fatalf("expected Chinese share page from Accept-Language, status=%d body=%q", resp.StatusCode, body)
	}

	resp, body = getPage(ts1.URL, "/s/"+textToken1, "en-US,en;q=0.9")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Temporary read-only") || !strings.Contains(body, "Copy text") {
		t.Fatalf("expected English share page from Accept-Language, status=%d body=%q", resp.StatusCode, body)
	}

	resp, body = getPage(ts1.URL, "/s/"+imageToken+"?lang=en", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Download image") {
		t.Fatalf("expected English image share page, status=%d body=%q", resp.StatusCode, body)
	}
	resp, body = getPage(ts1.URL, "/s/"+fileToken, "zh-CN,zh;q=0.9")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "下载文件") {
		t.Fatalf("expected Chinese file share page, status=%d body=%q", resp.StatusCode, body)
	}

	ts1.Close()
	hub1.Close()
	if err := st1.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}

	// Reopen the same data directory: active links must survive the restart.
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()
	ts2, hub2 := startServer(st2)
	defer ts2.Close()
	defer hub2.Close()

	resp, body = getPage(ts2.URL, "/s/"+textToken1, "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "persistent share text") {
		t.Fatalf("expected persisted share page after restart, status=%d body=%q", resp.StatusCode, body)
	}
	resp, body = getPage(ts2.URL, "/s/"+textToken1, "en-US,en;q=0.9")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Temporary read-only") {
		t.Fatalf("expected localized persisted share page, status=%d body=%q", resp.StatusCode, body)
	}

	resp, err = client.Get(ts2.URL + "/api/messages/" + stringInt(textMsg.ID) + "/shares")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(listRes.Shares) != 1 || listRes.Shares[0].Token != textToken1 {
		t.Fatalf("expected persisted active share after restart, status=%d shares=%+v", resp.StatusCode, listRes.Shares)
	}

	revokeAllReq, _ := http.NewRequest(http.MethodDelete, ts2.URL+"/api/messages/"+stringInt(textMsg.ID)+"/shares", nil)
	resp, err = client.Do(revokeAllReq)
	if err != nil {
		t.Fatal(err)
	}
	var revokeAllRes struct {
		Revoked int64 `json:"revoked"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&revokeAllRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || revokeAllRes.Revoked != 1 {
		t.Fatalf("expected message shares revoke, status=%d res=%+v", resp.StatusCode, revokeAllRes)
	}

	resp, body = getPage(ts2.URL, "/s/"+textToken1+"?lang=en", "")
	if resp.StatusCode != http.StatusGone || !strings.Contains(body, "This share link has expired or the item was deleted") {
		t.Fatalf("expected localized 410 after revoke, status=%d body=%q", resp.StatusCode, body)
	}

	textToken3, _ := createShare(ts2.URL, textMsg.ID, "10")
	delReq, _ := http.NewRequest(http.MethodDelete, ts2.URL+"/api/messages/"+stringInt(textMsg.ID), nil)
	resp, err = client.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete parent message failed: status=%d", resp.StatusCode)
	}

	resp, body = getPage(ts2.URL, "/s/"+textToken3, "")
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("expected deleted parent share to return 410, status=%d body=%q", resp.StatusCode, body)
	}
	resp, err = client.Get(ts2.URL + "/api/messages/" + stringInt(textMsg.ID) + "/shares")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 listing shares for deleted message, got %d", resp.StatusCode)
	}
}

func stringInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func postTextMessage(t *testing.T, client *http.Client, baseURL, content, idempotencyKey string) (int, store.Message) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/messages/text", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		req.Header.Set("X-Idempotency-Key", idempotencyKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var msg store.Message
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil {
		t.Fatalf("decode text response: %v", err)
	}
	return resp.StatusCode, msg
}

func postUploadMessage(t *testing.T, client *http.Client, baseURL, fileName, content, idempotencyKey string) (int, []store.Message) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/messages/upload", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if idempotencyKey != "" {
		req.Header.Set("X-Idempotency-Key", idempotencyKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var res struct {
		Messages []store.Message `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	return resp.StatusCode, res.Messages
}

type uploadFilePart struct {
	Name string
	Data []byte
}

type uploadTestResponse struct {
	Messages []store.Message `json:"messages"`
	Code     string          `json:"code"`
	Error    string          `json:"error"`
}

func postUploadParts(t *testing.T, client *http.Client, baseURL string, files []uploadFilePart, caption string, isTodo, grouped bool, idempotencyKey string) (int, uploadTestResponse) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if grouped {
		if err := mw.WriteField("group", "1"); err != nil {
			t.Fatal(err)
		}
	}
	if caption != "" {
		if err := mw.WriteField("content", caption); err != nil {
			t.Fatal(err)
		}
	}
	if isTodo {
		if err := mw.WriteField("isTodo", "1"); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		fw, err := mw.CreateFormFile("file", file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(file.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/messages/upload", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if idempotencyKey != "" {
		req.Header.Set("X-Idempotency-Key", idempotencyKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var res uploadTestResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	return resp.StatusCode, res
}

func TestIdempotentTextCreate(t *testing.T) {
	ts, _, st, _ := newTestEnv(t, "", "", 7)
	client := &http.Client{}

	// A failed first attempt must not be cached so the retry succeeds cleanly.
	badStatus, _ := postTextMessage(t, client, ts.URL, "", "text-idem-1")
	if badStatus != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty content, got %d", badStatus)
	}

	status1, first := postTextMessage(t, client, ts.URL, "deduped text", "text-idem-1")
	status2, second := postTextMessage(t, client, ts.URL, "deduped text", "text-idem-1")
	if status1 != http.StatusCreated || status2 != http.StatusCreated {
		t.Fatalf("expected 201 for both requests, got %d and %d", status1, status2)
	}
	if first.ID == 0 || first.ID != second.ID {
		t.Fatalf("expected identical message ID, got first=%+v second=%+v", first, second)
	}
	if second.Content != first.Content || second.CreatedAt != first.CreatedAt {
		t.Fatalf("expected cached response payload to match, got first=%+v second=%+v", first, second)
	}

	msgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected exactly 1 database message, got %d: %+v", len(msgs), msgs)
	}
}

func TestIdempotentUploadCreate(t *testing.T) {
	ts, _, st, _ := newTestEnv(t, "", "", 7)
	client := &http.Client{}

	status1, first := postUploadMessage(t, client, ts.URL, "hello.txt", "idempotent file body", "upload-idem-1")
	status2, second := postUploadMessage(t, client, ts.URL, "hello.txt", "idempotent file body", "upload-idem-1")
	if status1 != http.StatusCreated || status2 != http.StatusCreated {
		t.Fatalf("expected 201 for both uploads, got %d and %d", status1, status2)
	}
	if len(first) != 1 || len(second) != 1 || first[0].ID == 0 || first[0].ID != second[0].ID {
		t.Fatalf("expected identical uploaded message ID, got first=%+v second=%+v", first, second)
	}

	msgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected exactly 1 database message, got %d", len(msgs))
	}

	storedFiles := 0
	if err := filepath.Walk(st.FilesDir(), func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			storedFiles++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk files dir: %v", err)
	}
	if storedFiles != 1 {
		t.Fatalf("expected exactly 1 stored file, got %d", storedFiles)
	}
}

func TestGroupedMultiAttachmentUploadRoutesShareAndDelete(t *testing.T) {
	ts, _, st, _ := newTestEnv(t, "", "", 7)
	client := &http.Client{}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws"
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer wsConn.Close()

	pngBytes := makePNGBytes(t, 24, 16)
	textBytes := []byte("second attachment body")
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	files := []uploadFilePart{
		{Name: "first.png", Data: pngBytes},
		{Name: "second.txt", Data: textBytes},
		{Name: "third.svg", Data: svgBytes},
	}
	status, res := postUploadParts(t, client, ts.URL, files, "grouped remark", true, true, "grouped-upload-1")
	if status != http.StatusCreated || len(res.Messages) != 1 {
		t.Fatalf("grouped upload failed: status=%d res=%+v", status, res)
	}
	msg := res.Messages[0]
	totalSize := int64(len(pngBytes) + len(textBytes) + len(svgBytes))
	if msg.ID <= 0 || msg.Content != "grouped remark" || !msg.IsTodo || msg.Completed ||
		msg.Type != "file" || msg.FileName != "first.png" || msg.FileSize != totalSize ||
		msg.MimeType != "image/png" || msg.Width != 24 || msg.Height != 16 {
		t.Fatalf("unexpected grouped message projection: %+v", msg)
	}
	wantNames := []string{"first.png", "second.txt", "third.svg"}
	wantTypes := []string{"image", "file", "file"}
	if len(msg.Attachments) != 3 {
		t.Fatalf("expected 3 attachments, got %+v", msg.Attachments)
	}
	for i, att := range msg.Attachments {
		if att.ID <= 0 || att.Type != wantTypes[i] || att.FileName != wantNames[i] ||
			att.FileSize != int64(len(files[i].Data)) || att.SortOrder != i {
			t.Fatalf("unexpected attachment %d: %+v", i, att)
		}
	}

	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, wsPayload, err := wsConn.ReadMessage()
	if err != nil || !strings.Contains(string(wsPayload), `"message:created"`) ||
		!strings.Contains(string(wsPayload), `"id":`+stringInt(msg.ID)) {
		t.Fatalf("expected one grouped message:created event, got %q err=%v", wsPayload, err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, extra, err := wsConn.ReadMessage(); err == nil {
		t.Fatalf("grouped upload emitted more than one WS event: %s", extra)
	}

	listed, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(listed) != 1 || len(listed[0].Attachments) != 3 || !listed[0].IsTodo {
		t.Fatalf("grouped message not persisted atomically: msgs=%+v err=%v", listed, err)
	}
	for i, att := range listed[0].Attachments {
		if att.MessageID != msg.ID || att.FilePath == "" {
			t.Fatalf("persisted attachment %d missing internal fields: %+v", i, att)
		}
	}

	checkFileRoute := func(path string, wantBody []byte, wantType, wantDisposition string) *http.Response {
		t.Helper()
		resp, err := client.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, wantBody) {
			t.Fatalf("unexpected %s response: status=%d body=%q", path, resp.StatusCode, body)
		}
		if wantType != "" && !strings.HasPrefix(resp.Header.Get("Content-Type"), wantType) {
			t.Fatalf("unexpected Content-Type for %s: %q", path, resp.Header.Get("Content-Type"))
		}
		if wantDisposition != "" && !strings.HasPrefix(resp.Header.Get("Content-Disposition"), wantDisposition) {
			t.Fatalf("unexpected Content-Disposition for %s: %q", path, resp.Header.Get("Content-Disposition"))
		}
		return resp
	}

	checkFileRoute("/api/files/"+stringInt(msg.ID), pngBytes, "image/png", "inline")
	for i, att := range msg.Attachments {
		path := "/api/files/" + stringInt(msg.ID) + "/" + stringInt(att.ID)
		switch i {
		case 0:
			checkFileRoute(path, files[i].Data, "image/png", "inline")
			resp, err := client.Get(ts.URL + path + "?download=1")
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
				t.Fatalf("download=1 should force attachment: status=%d disposition=%q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
			}
		case 2:
			resp, err := client.Get(ts.URL + path)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || !bytes.Equal(body, svgBytes) ||
				resp.Header.Get("Content-Type") != "application/octet-stream" ||
				!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
				!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
				t.Fatalf("SVG inside mixed card was not sandboxed: status=%d headers=%v", resp.StatusCode, resp.Header)
			}
		default:
			checkFileRoute(path, files[i].Data, "application/octet-stream", "attachment")
		}
	}

	resp, err := client.Post(
		ts.URL+"/api/messages/"+stringInt(msg.ID)+"/share",
		"application/json",
		strings.NewReader(`{"ttlMinutes":10}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	var shareRes struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&shareRes); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || shareRes.Token == "" {
		t.Fatalf("create grouped share failed: status=%d res=%+v", resp.StatusCode, shareRes)
	}

	anon := &http.Client{}
	for i, att := range msg.Attachments {
		path := "/s/" + shareRes.Token + "/file/" + stringInt(att.ID)
		resp, err := anon.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, files[i].Data) ||
			resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected public attachment %d: status=%d body=%q cache=%q", i, resp.StatusCode, body, resp.Header.Get("Cache-Control"))
		}
		if i == 0 && (!strings.HasPrefix(resp.Header.Get("Content-Type"), "image/png") ||
			!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline")) {
			t.Fatalf("shared PNG headers wrong: %v", resp.Header)
		}
		if i == 2 && (!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
			!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox")) {
			t.Fatalf("shared SVG headers not sandboxed: %v", resp.Header)
		}
	}
	resp, err = anon.Get(ts.URL + "/s/" + shareRes.Token + "/file")
	if err != nil {
		t.Fatal(err)
	}
	firstSharedBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(firstSharedBody, pngBytes) {
		t.Fatalf("shared first attachment mismatch: status=%d body=%q", resp.StatusCode, firstSharedBody)
	}

	resp, err = anon.Get(ts.URL + "/s/" + shareRes.Token + "?lang=en")
	if err != nil {
		t.Fatal(err)
	}
	pageBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	page := string(pageBytes)
	if resp.StatusCode != http.StatusOK || strings.Count(page, "grouped remark") != 1 {
		t.Fatalf("expected multi share page with remark once: status=%d count=%d", resp.StatusCode, strings.Count(page, "grouped remark"))
	}
	lastPos := -1
	for _, att := range msg.Attachments {
		namePos := strings.Index(page, att.FileName)
		if namePos < 0 || namePos <= lastPos {
			t.Fatalf("attachment %q missing or out of order in share page", att.FileName)
		}
		lastPos = namePos
		downloadHref := `/s/` + shareRes.Token + `/file/` + stringInt(att.ID) + `?download=1`
		if !strings.Contains(page, `href="`+downloadHref+`"`) {
			t.Fatalf("share page missing download link for %q", att.FileName)
		}
	}
	if !strings.Contains(page, fmt.Sprintf("%d B", len(textBytes))) {
		t.Fatalf("share page missing human file size %d B", len(textBytes))
	}
	previewSrc := `/s/` + shareRes.Token + `/file/` + stringInt(msg.Attachments[0].ID)
	if !strings.Contains(page, `src="`+previewSrc+`"`) {
		t.Fatalf("share page missing image preview with attachment id")
	}

	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/messages/"+stringInt(msg.ID), nil)
	resp, err = client.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete grouped message failed: status=%d", resp.StatusCode)
	}
	for _, att := range listed[0].Attachments {
		absPath, err := st.ResolveFilePath(att.FilePath)
		if err != nil {
			t.Fatalf("resolve attachment path: %v", err)
		}
		if _, err := os.Stat(absPath); !os.IsNotExist(err) {
			t.Fatalf("attachment file still exists after delete: %s err=%v", absPath, err)
		}
	}
}

func TestGroupedUploadFailureLeavesNoRowsOrFiles(t *testing.T) {
	cfg := config.Config{
		Port:              "0",
		DataDir:           t.TempDir(),
		FileRetentionDays: 7,
		MaxUploadMB:       1,
		MaxBatchMB:        1,
		SessionDays:       0,
		TrustProxy:        true,
	}
	ts, _, st, dir := newTestEnvFromConfig(t, cfg)
	client := &http.Client{}

	countDiskFiles := func() int {
		t.Helper()
		count := 0
		if err := filepath.WalkDir(filepath.Join(dir, "files"), func(_ string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				count++
			}
			return nil
		}); err != nil {
			t.Fatalf("walk files dir: %v", err)
		}
		return count
	}
	assertClean := func(label string) {
		t.Helper()
		msgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 10})
		if err != nil {
			t.Fatalf("%s list: %v", label, err)
		}
		if len(msgs) != 0 {
			t.Fatalf("%s left message rows: %+v", label, msgs)
		}
		if files := countDiskFiles(); files != 0 {
			t.Fatalf("%s left %d file(s) on disk", label, files)
		}
	}

	status, res := postUploadParts(t, client, ts.URL, []uploadFilePart{
		{Name: "ok.txt", Data: []byte("small first file")},
		{Name: "too-big.bin", Data: bytes.Repeat([]byte("x"), 1024*1024+100)},
	}, "will fail", false, true, "grouped-too-large")
	if status != http.StatusRequestEntityTooLarge || res.Code != "file_too_large" {
		t.Fatalf("expected file_too_large 413, got status=%d res=%+v", status, res)
	}
	assertClean("oversized second file")

	status, res = postUploadParts(t, client, ts.URL, []uploadFilePart{
		{Name: "a.bin", Data: bytes.Repeat([]byte("a"), 700*1024)},
		{Name: "b.bin", Data: bytes.Repeat([]byte("b"), 700*1024)},
	}, "batch fails", false, true, "grouped-batch-too-large")
	if status != http.StatusRequestEntityTooLarge || res.Code != "batch_too_large" {
		t.Fatalf("expected batch_too_large 413, got status=%d res=%+v", status, res)
	}
	assertClean("oversized batch")
}

func TestAttachmentRoutesRejectCrossSpaceAndMismatchedIDs(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, _, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defaultClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	status, res := postUploadParts(t, defaultClient, ts.URL, []uploadFilePart{
		{Name: "one.txt", Data: []byte("one")},
		{Name: "two.txt", Data: []byte("two")},
	}, "", false, true, "isolation-group-1")
	if status != http.StatusCreated || len(res.Messages) != 1 || len(res.Messages[0].Attachments) != 2 {
		t.Fatalf("upload first grouped item: status=%d res=%+v", status, res)
	}
	firstMsg := res.Messages[0]
	status, res = postUploadParts(t, defaultClient, ts.URL, []uploadFilePart{
		{Name: "other.txt", Data: []byte("other")},
	}, "", false, true, "isolation-group-2")
	if status != http.StatusCreated || len(res.Messages) != 1 || len(res.Messages[0].Attachments) != 1 {
		t.Fatalf("upload second grouped item: status=%d res=%+v", status, res)
	}
	otherMsg := res.Messages[0]

	statusChecks := []struct {
		name   string
		client *http.Client
		path   string
	}{
		{"cross-space", workClient, "/api/files/" + stringInt(firstMsg.ID) + "/" + stringInt(firstMsg.Attachments[0].ID)},
		{"mismatched message", defaultClient, "/api/files/" + stringInt(firstMsg.ID) + "/" + stringInt(otherMsg.Attachments[0].ID)},
		{"mismatched attachment", defaultClient, "/api/files/" + stringInt(otherMsg.ID) + "/" + stringInt(firstMsg.Attachments[0].ID)},
		{"missing attachment", defaultClient, "/api/files/" + stringInt(firstMsg.ID) + "/999999"},
	}
	for _, tc := range statusChecks {
		resp, err := tc.client.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("%s request: %v", tc.name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s expected 404, got %d", tc.name, resp.StatusCode)
		}
	}

	resp, err := defaultClient.Post(
		ts.URL+"/api/messages/"+stringInt(firstMsg.ID)+"/share",
		"application/json",
		strings.NewReader(`{"ttlMinutes":10}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	var shareRes struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&shareRes); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || shareRes.Token == "" {
		t.Fatalf("create isolation share failed: status=%d res=%+v", resp.StatusCode, shareRes)
	}

	anon := &http.Client{}
	resp, err = anon.Get(ts.URL + "/s/" + shareRes.Token + "/file/" + stringInt(firstMsg.Attachments[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "one" {
		t.Fatalf("valid public attachment failed: status=%d body=%q", resp.StatusCode, body)
	}
	for _, attID := range []int64{otherMsg.Attachments[0].ID, 999999} {
		resp, err := anon.Get(ts.URL + "/s/" + shareRes.Token + "/file/" + stringInt(attID))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("invalid public attachment should be no-store 404: status=%d cache=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}
}

func TestCreateWithoutIdempotencyKeyCreatesDistinctMessages(t *testing.T) {
	ts, _, st, _ := newTestEnv(t, "", "", 7)
	client := &http.Client{}

	status1, first := postTextMessage(t, client, ts.URL, "no key", "")
	status2, second := postTextMessage(t, client, ts.URL, "no key", "")
	if status1 != http.StatusCreated || status2 != http.StatusCreated {
		t.Fatalf("expected 201 for both requests, got %d and %d", status1, status2)
	}
	if first.ID == second.ID {
		t.Fatalf("expected distinct message IDs without an idempotency key, got %+v and %+v", first, second)
	}

	msgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 database messages, got %d", len(msgs))
	}
}

func newTestEnvFromConfig(t *testing.T, cfg config.Config) (*httptest.Server, *server.Server, *store.Store, string) {
	t.Helper()
	ts, srv, st, _, dir := newTestEnvWithAuth(t, cfg)
	return ts, srv, st, dir
}

func newTestEnvWithAuth(t *testing.T, cfg config.Config) (*httptest.Server, *server.Server, *store.Store, *auth.Manager, string) {
	t.Helper()
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	am, err := auth.NewWithSpaces(cfg.DataDir, cfg.Spaces, cfg.SessionDays, cfg.TrustProxy)
	if err != nil {
		t.Fatalf("init auth: %v", err)
	}
	dynamicSpaces, err := st.ListDynamicSpaces()
	if err != nil {
		t.Fatalf("list dynamic spaces: %v", err)
	}
	if err := am.LoadDynamicSpaces(dynamicSpaces); err != nil {
		t.Fatalf("load dynamic spaces: %v", err)
	}

	wsHub := hub.New()
	t.Cleanup(wsHub.Close)

	staticFS, err := web.StaticFS()
	if err != nil {
		t.Fatalf("static fs: %v", err)
	}

	srv := server.New(cfg, st, am, wsHub, staticFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, srv, st, am, cfg.DataDir
}

func newMultiSpaceTestEnv(t *testing.T, spaces []config.SpaceConfig, retentionDays int) (*httptest.Server, *server.Server, *store.Store, string) {
	t.Helper()
	cfg := config.Config{
		Port:              "0",
		DataDir:           t.TempDir(),
		Spaces:            spaces,
		MultiSpace:        true,
		FileRetentionDays: retentionDays,
		MaxUploadMB:       10,
		SessionDays:       0,
		TrustProxy:        true,
	}
	for _, sp := range spaces {
		if sp.ID == config.DefaultSpaceID {
			cfg.Password = sp.Password
			cfg.APIToken = sp.APIToken
		}
	}
	return newTestEnvFromConfig(t, cfg)
}

func newJarClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func loginWithPassword(t *testing.T, client *http.Client, baseURL, password string) *http.Response {
	t.Helper()
	body, err := json.Marshal(map[string]string{"password": password})
	if err != nil {
		t.Fatalf("marshal login password: %v", err)
	}
	resp, err := client.Post(baseURL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("login request: %v", err)
	}
	return resp
}

func loginClient(t *testing.T, baseURL, password string) *http.Client {
	t.Helper()
	client := newJarClient()
	resp := loginWithPassword(t, client, baseURL, password)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("login failed: status=%d body=%s", resp.StatusCode, body)
	}
	return client
}

func dialWSTest(t *testing.T, client *http.Client, baseURL string) *websocket.Conn {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse base url: %v", err)
	}
	header := http.Header{}
	for _, c := range client.Jar.Cookies(u) {
		header.Add("Cookie", c.String())
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+u.Host+"/api/ws", header)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatalf("ws ping: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, pong, err := conn.ReadMessage()
	if err != nil || string(pong) != "pong" {
		t.Fatalf("expected pong, got %q err=%v", pong, err)
	}
	return conn
}

type wsEnvelope struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func readWSEvent(t *testing.T, conn *websocket.Conn, timeout time.Duration) wsEnvelope {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read ws event: %v", err)
	}
	var env wsEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		t.Fatalf("decode ws envelope %q: %v", payload, err)
	}
	return env
}

func TestConfigSpaceParsing(t *testing.T) {
	t.Run("unset or empty array is single space", func(t *testing.T) {
		for _, raw := range []string{"", "   ", "\t\n", "[]", " [ ] "} {
			t.Setenv("TOOKO_SPACES", raw)
			t.Setenv("TOOKO_PASSWORD", "")
			t.Setenv("TOOKO_API_TOKEN", "")
			cfg, err := config.Load()
			if err != nil {
				t.Fatalf("TOOKO_SPACES=%q: unexpected error: %v", raw, err)
			}
			if cfg.MultiSpace || len(cfg.Spaces) != 1 {
				t.Fatalf("TOOKO_SPACES=%q: expected single space, got multi=%v spaces=%+v", raw, cfg.MultiSpace, cfg.Spaces)
			}
			if cfg.Spaces[0].ID != config.DefaultSpaceID || cfg.Spaces[0].Password != "" {
				t.Fatalf("TOOKO_SPACES=%q: unexpected default space: %+v", raw, cfg.Spaces[0])
			}
		}
	})

	t.Run("single space keeps password and trims token", func(t *testing.T) {
		t.Setenv("TOOKO_SPACES", "")
		t.Setenv("TOOKO_PASSWORD", "  pass, with: spaces  ")
		t.Setenv("TOOKO_API_TOKEN", "  tok-single  ")
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("load config: %v", err)
		}
		if cfg.MultiSpace || len(cfg.Spaces) != 1 || cfg.Spaces[0].Password != "  pass, with: spaces  " || cfg.Spaces[0].APIToken != "tok-single" {
			t.Fatalf("unexpected single-space config: %+v", cfg)
		}
	})

	t.Run("valid multi space preserves passwords and trims tokens", func(t *testing.T) {
		t.Setenv("TOOKO_PASSWORD", "pa:ss, word ")
		t.Setenv("TOOKO_API_TOKEN", "  default-token  ")
		t.Setenv("TOOKO_SPACES", `[{"id":"work","password":"work:pass, 1 ","apiToken":"  work-token  "},{"id":"team-b","password":"  spaced  pass  "}]`)
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("load multi-space config: %v", err)
		}
		if !cfg.MultiSpace || len(cfg.Spaces) != 3 {
			t.Fatalf("unexpected multi-space config: multi=%v spaces=%+v", cfg.MultiSpace, cfg.Spaces)
		}
		want := []config.SpaceConfig{
			{ID: "default", Password: "pa:ss, word ", APIToken: "default-token"},
			{ID: "work", Password: "work:pass, 1 ", APIToken: "work-token"},
			{ID: "team-b", Password: "  spaced  pass  "},
		}
		for i := range want {
			if cfg.Spaces[i] != want[i] {
				t.Fatalf("space %d mismatch: got=%+v want=%+v", i, cfg.Spaces[i], want[i])
			}
		}
	})

	invalidCases := []struct {
		name     string
		spaces   string
		password string
		apiToken string
	}{
		{name: "missing default password", spaces: `[{"id":"work","password":"w"}]`},
		{name: "malformed json", spaces: `[{"id":"work","password":"w"}`, password: "default-pass"},
		{name: "trailing data", spaces: `[{"id":"work","password":"w"}] extra`, password: "default-pass"},
		{name: "trailing json", spaces: `[{"id":"work","password":"w"}] []`, password: "default-pass"},
		{name: "non array", spaces: `{"id":"work","password":"w"}`, password: "default-pass"},
		{name: "null", spaces: `null`, password: "default-pass"},
		{name: "unknown field", spaces: `[{"id":"work","password":"w","role":"admin"}]`, password: "default-pass"},
		{name: "duplicate object key", spaces: `[{"id":"work","id":"work2","password":"w"}]`, password: "default-pass"},
		{name: "reserved default", spaces: `[{"id":"default","password":"w"}]`, password: "default-pass"},
		{name: "uppercase id", spaces: `[{"id":"Work","password":"w"}]`, password: "default-pass"},
		{name: "leading dash id", spaces: `[{"id":"-work","password":"w"}]`, password: "default-pass"},
		{name: "too long id", spaces: `[{"id":"` + strings.Repeat("a", 33) + `","password":"w"}]`, password: "default-pass"},
		{name: "dotted id", spaces: `[{"id":"work.space","password":"w"}]`, password: "default-pass"},
		{name: "empty entry password", spaces: `[{"id":"work","password":""}]`, password: "default-pass"},
		{name: "whitespace entry password", spaces: `[{"id":"work","password":"   "}]`, password: "default-pass"},
		{name: "empty object entry", spaces: `[{}]`, password: "default-pass"},
		{name: "duplicate id", spaces: `[{"id":"work","password":"w-one-xx"},{"id":"work","password":"w-two-xx"}]`, password: "default-pass"},
		{name: "duplicate password", spaces: `[{"id":"work","password":"same-password"},{"id":"team","password":"same-password"}]`, password: "default-pass"},
		{name: "password collides with default", spaces: `[{"id":"work","password":"shared-default-password"}]`, password: "shared-default-password"},
		{name: "duplicate api token", spaces: `[{"id":"work","password":"w-one-xx","apiToken":"same-token"},{"id":"team","password":"w-two-xx","apiToken":"same-token"}]`, password: "default-pass"},
		{name: "api token collides with default", spaces: `[{"id":"work","password":"w-one-xx","apiToken":"default-token"}]`, password: "default-pass", apiToken: "default-token"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TOOKO_PASSWORD", tc.password)
			t.Setenv("TOOKO_API_TOKEN", tc.apiToken)
			t.Setenv("TOOKO_SPACES", tc.spaces)
			_, err := config.Load()
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if len(tc.password) >= 6 && strings.Contains(err.Error(), tc.password) {
				t.Fatalf("error leaked password: %v", err)
			}
			if len(tc.apiToken) >= 6 && strings.Contains(err.Error(), tc.apiToken) {
				t.Fatalf("error leaked api token: %v", err)
			}
		})
	}
}

func TestSpacePasswordsWithSpecialCharactersLogin(t *testing.T) {
	t.Setenv("TOOKO_PASSWORD", "pa:ss, word ")
	t.Setenv("TOOKO_API_TOKEN", "")
	t.Setenv("TOOKO_SPACES", `[{"id":"work","password":"work:pass, 1 "},{"id":"team-b","password":"  spaced  pass  "}]`)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.DataDir = t.TempDir()
	cfg.MaxUploadMB = 10
	cfg.TrustProxy = true
	ts, _, _, _ := newTestEnvFromConfig(t, cfg)

	for _, tc := range []struct{ password, space string }{
		{"pa:ss, word ", "default"},
		{"work:pass, 1 ", "work"},
		{"  spaced  pass  ", "team-b"},
	} {
		client := loginClient(t, ts.URL, tc.password)
		resp, err := client.Get(ts.URL + "/api/auth/status")
		if err != nil {
			t.Fatal(err)
		}
		var status struct {
			Authenticated bool   `json:"authenticated"`
			MultiSpace    bool   `json:"multiSpace"`
			SpaceID       string `json:"spaceId"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if !status.Authenticated || !status.MultiSpace || status.SpaceID != tc.space {
			t.Fatalf("password %q routed to %+v, want space %q", tc.password, status, tc.space)
		}
	}

	// Trimming a configured password must not authenticate.
	client := newJarClient()
	resp := loginWithPassword(t, client, ts.URL, "work:pass, 1")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("trimmed password unexpectedly authenticated: status=%d", resp.StatusCode)
	}
}

func TestMultiSpacePasswordLoginAndStatus(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, _, _ := newMultiSpaceTestEnv(t, spaces, 7)

	anon := &http.Client{}
	resp, err := anon.Get(ts.URL + "/api/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		Authenticated bool   `json:"authenticated"`
		MultiSpace    bool   `json:"multiSpace"`
		SpaceID       string `json:"spaceId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || status.Authenticated || status.SpaceID != "" || status.MultiSpace {
		t.Fatalf("unexpected unauthenticated status: status=%d res=%+v", resp.StatusCode, status)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected no-store auth status, got %q", cc)
	}

	defaultClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	u, _ := url.Parse(ts.URL)
	for _, tc := range []struct {
		client *http.Client
		want   string
	}{
		{defaultClient, "v2.default.0."},
		{workClient, "v2.work.0."},
	} {
		cookies := tc.client.Jar.Cookies(u)
		if len(cookies) != 1 || !strings.HasPrefix(cookies[0].Value, tc.want) {
			t.Fatalf("expected cookie starting with %q, got %+v", tc.want, cookies)
		}
	}

	checkStatus := func(client *http.Client, wantSpace string) {
		t.Helper()
		resp, err := client.Get(ts.URL + "/api/auth/status")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var st struct {
			Authenticated bool   `json:"authenticated"`
			MultiSpace    bool   `json:"multiSpace"`
			SpaceID       string `json:"spaceId"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		if !st.Authenticated || !st.MultiSpace || st.SpaceID != wantSpace {
			t.Fatalf("unexpected status: want space %q, got %+v", wantSpace, st)
		}
	}
	checkStatus(defaultClient, "default")
	checkStatus(workClient, "work")

	if status, msg := postTextMessage(t, workClient, ts.URL, "only in work", ""); status != http.StatusCreated || msg.Content != "only in work" {
		t.Fatalf("work create failed: status=%d msg=%+v", status, msg)
	}
	if status, msg := postTextMessage(t, defaultClient, ts.URL, "only in default", ""); status != http.StatusCreated || msg.Content != "only in default" {
		t.Fatalf("default create failed: status=%d msg=%+v", status, msg)
	}
	assertListContents := func(client *http.Client, want string) {
		t.Helper()
		resp, err := client.Get(ts.URL + "/api/messages")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var res struct {
			Messages []store.Message `json:"messages"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			t.Fatal(err)
		}
		if len(res.Messages) != 1 || res.Messages[0].Content != want {
			t.Fatalf("expected only %q, got %+v", want, res.Messages)
		}
	}
	assertListContents(defaultClient, "only in default")
	assertListContents(workClient, "only in work")
}

func TestMultiSpaceLegacyCookieUpgrade(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, _, dir := newMultiSpaceTestEnv(t, spaces, 7)

	secret, err := os.ReadFile(filepath.Join(dir, ".secret"))
	if err != nil {
		t.Fatalf("read secret: %v", err)
	}
	legacyToken := func(password string) string {
		keyMAC := hmac.New(sha256.New, secret)
		keyMAC.Write([]byte("tooko-session-v1:"))
		keyMAC.Write([]byte(password))
		signingKey := keyMAC.Sum(nil)
		exp := "0"
		sigMAC := hmac.New(sha256.New, signingKey)
		sigMAC.Write([]byte(exp))
		return exp + "." + hex.EncodeToString(sigMAC.Sum(nil))
	}

	defaultLegacy := legacyToken("default-pass")
	workLegacy := legacyToken("work-pass")
	anon := &http.Client{}

	// Legacy v1 tokens only ever map to the default space.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/messages", nil)
	req.AddCookie(&http.Cookie{Name: "tooko_session", Value: workLegacy})
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for v1 token derived from work password, got %d", resp.StatusCode)
	}

	// Legacy default cookie authenticates directly.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/messages", nil)
	req.AddCookie(&http.Cookie{Name: "tooko_session", Value: defaultLegacy})
	resp, err = anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for legacy default cookie, got %d", resp.StatusCode)
	}

	// Status renewal upgrades the legacy cookie to v2.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/auth/status", nil)
	req.AddCookie(&http.Cookie{Name: "tooko_session", Value: defaultLegacy})
	resp, err = anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		Authenticated bool   `json:"authenticated"`
		MultiSpace    bool   `json:"multiSpace"`
		SpaceID       string `json:"spaceId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	var refreshed *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "tooko_session" {
			refreshed = c
		}
	}
	_ = resp.Body.Close()
	if !status.Authenticated || !status.MultiSpace || status.SpaceID != "default" {
		t.Fatalf("legacy cookie status: %+v", status)
	}
	if refreshed == nil || !strings.HasPrefix(refreshed.Value, "v2.default.0.") {
		t.Fatalf("expected v1 cookie upgraded to v2, got %+v", refreshed)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/messages", nil)
	req.AddCookie(refreshed)
	resp, err = anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refreshed v2 cookie rejected: status=%d", resp.StatusCode)
	}
}

func TestMultiSpacePasswordRotationInvalidatesOnlyThatSpace(t *testing.T) {
	dir := t.TempDir()
	staticFS, err := web.StaticFS()
	if err != nil {
		t.Fatal(err)
	}
	start := func(spaces []config.SpaceConfig) (*httptest.Server, func()) {
		t.Helper()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		am, err := auth.NewWithSpaces(dir, spaces, 0, true)
		if err != nil {
			_ = st.Close()
			t.Fatalf("init auth: %v", err)
		}
		wsHub := hub.New()
		cfg := config.Config{
			Port:              "0",
			DataDir:           dir,
			Spaces:            spaces,
			MultiSpace:        true,
			FileRetentionDays: 7,
			MaxUploadMB:       10,
			SessionDays:       0,
			TrustProxy:        true,
		}
		ts := httptest.NewServer(server.New(cfg, st, am, wsHub, staticFS))
		return ts, func() {
			ts.Close()
			wsHub.Close()
			_ = st.Close()
		}
	}

	ts1, stop1 := start([]config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass-1"},
	})
	defaultClient := loginClient(t, ts1.URL, "default-pass")
	workClient := loginClient(t, ts1.URL, "work-pass-1")
	u1, _ := url.Parse(ts1.URL)
	defaultCookies := defaultClient.Jar.Cookies(u1)
	workCookies := workClient.Jar.Cookies(u1)
	if len(defaultCookies) == 0 || len(workCookies) == 0 {
		t.Fatal("expected session cookies after login")
	}
	stop1()

	ts2, stop2 := start([]config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass-2"},
	})
	defer stop2()

	getWithCookie := func(cookie *http.Cookie) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts2.URL+"/api/messages", nil)
		req.AddCookie(cookie)
		resp, err := (&http.Client{}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := getWithCookie(defaultCookies[0]); got != http.StatusOK {
		t.Fatalf("default cookie should survive work password rotation, got %d", got)
	}
	if got := getWithCookie(workCookies[0]); got != http.StatusUnauthorized {
		t.Fatalf("old work cookie should be invalidated by rotation, got %d", got)
	}

	rotatedClient := loginClient(t, ts2.URL, "work-pass-2")
	if status, _ := postTextMessage(t, rotatedClient, ts2.URL, "after rotation", ""); status != http.StatusCreated {
		t.Fatalf("new work login failed after rotation: status=%d", status)
	}
}

func TestMultiSpaceInvalidBearerDoesNotFallBackToCookie(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass", APIToken: "tok-default"},
		{ID: "work", Password: "work-pass", APIToken: "tok-work"},
	}
	ts, _, _, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defaultClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	postTextMessage(t, defaultClient, ts.URL, "default item", "")
	postTextMessage(t, workClient, ts.URL, "work item", "")

	getWith := func(authHeader string) (int, []store.Message) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/messages", nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		resp, err := defaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var res struct {
			Messages []store.Message `json:"messages"`
		}
		if resp.StatusCode == http.StatusOK {
			if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, res.Messages
	}

	if status, msgs := getWith(""); status != http.StatusOK || len(msgs) != 1 || msgs[0].Content != "default item" {
		t.Fatalf("cookie auth broke: status=%d msgs=%+v", status, msgs)
	}
	if status, _ := getWith("Bearer totally-wrong"); status != http.StatusUnauthorized {
		t.Fatalf("invalid bearer should not fall back to cookie, got %d", status)
	}
	if status, _ := getWith("Bearer "); status != http.StatusUnauthorized {
		t.Fatalf("malformed bearer should not fall back to cookie, got %d", status)
	}
	if status, msgs := getWith("Bearer tok-work"); status != http.StatusOK || len(msgs) != 1 || msgs[0].Content != "work item" {
		t.Fatalf("work bearer routing failed: status=%d msgs=%+v", status, msgs)
	}
	if status, msgs := getWith("Bearer tok-default"); status != http.StatusOK || len(msgs) != 1 || msgs[0].Content != "default item" {
		t.Fatalf("default bearer routing failed: status=%d msgs=%+v", status, msgs)
	}
}

func TestMultiSpaceExpectedSpaceHeaderGuard(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	workClient := loginClient(t, ts.URL, "work-pass")

	do := func(method, path, body, headerSpace string) (int, string) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if headerSpace != "" {
			req.Header.Set("X-Tooko-Space", headerSpace)
		}
		resp, err := workClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(payload)
	}

	if status, _ := do(http.MethodGet, "/api/messages", "", ""); status != http.StatusOK {
		t.Fatalf("no space header should pass, got %d", status)
	}
	if status, _ := do(http.MethodGet, "/api/messages", "", "work"); status != http.StatusOK {
		t.Fatalf("matching space header should pass, got %d", status)
	}
	if status, body := do(http.MethodGet, "/api/messages", "", "default"); status != http.StatusConflict || strings.TrimSpace(body) != `{"error":"space changed"}` {
		t.Fatalf("mismatched header: status=%d body=%q", status, body)
	}
	if status, body := do(http.MethodPost, "/api/messages/text", `{"content":"blocked"}`, "default"); status != http.StatusConflict || strings.TrimSpace(body) != `{"error":"space changed"}` {
		t.Fatalf("mismatched mutation: status=%d body=%q", status, body)
	}

	msgs, _, err := st.ForSpace("work").ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(msgs) != 0 {
		t.Fatalf("blocked mutation reached storage: msgs=%+v err=%v", msgs, err)
	}

	// auth-status is intentionally not guarded by X-Tooko-Space.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/auth/status", nil)
	req.Header.Set("X-Tooko-Space", "default")
	resp, err := workClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth status should ignore space header, got %d", resp.StatusCode)
	}
}

func TestMultiSpaceLoginFailuresSharedAcrossSpaces(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, _, _ := newMultiSpaceTestEnv(t, spaces, 7)
	client := &http.Client{}

	for i := 0; i < 10; i++ {
		password := "wrong-default"
		if i%2 == 1 {
			password = "wrong-work"
		}
		resp := loginWithPassword(t, client, ts.URL, password)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d: expected 401, got %d", i+1, resp.StatusCode)
		}
	}

	resp := loginWithPassword(t, client, ts.URL, "work-pass")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected shared failure limit to lock out IP, got %d", resp.StatusCode)
	}
}

func TestMultiSpaceHTTPAndWebSocketIsolation(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass", APIToken: "tok-default"},
		{ID: "team-b", Password: "team-pass", APIToken: "tok-team"},
	}
	ts, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	teamClient := loginClient(t, ts.URL, "team-pass")
	anon := &http.Client{}

	fetch := func(client *http.Client, method, path, body string) (int, string) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(payload)
	}

	getMessages := func(client *http.Client, path string) (int, []store.Message, store.Stats) {
		t.Helper()
		status, body := fetch(client, http.MethodGet, path, "")
		var res struct {
			Messages []store.Message `json:"messages"`
			Stats    store.Stats     `json:"stats"`
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatalf("decode %s: %v (body=%q)", path, err, body)
		}
		return status, res.Messages, res.Stats
	}

	// Seed Space B (team-b): text, completed todo, and an image attachment.
	status, textMsg := postTextMessage(t, teamClient, ts.URL, "team secret text", "")
	if status != http.StatusCreated {
		t.Fatalf("create team text: status=%d", status)
	}
	_, todoMsg := postTextMessage(t, teamClient, ts.URL, "team todo", "")
	if status, body := fetch(teamClient, http.MethodPatch, "/api/messages/"+stringInt(todoMsg.ID), `{"isTodo":true,"completed":true}`); status != http.StatusOK {
		t.Fatalf("mark team todo completed: status=%d body=%q", status, body)
	}
	imgStatus, imgMsgs := postUploadMessage(t, teamClient, ts.URL, "team.png", string(makePNGBytes(t, 12, 9)), "")
	if imgStatus != http.StatusCreated || len(imgMsgs) != 1 || imgMsgs[0].Type != "image" {
		t.Fatalf("upload team image: status=%d msgs=%+v", imgStatus, imgMsgs)
	}
	imgMsg := imgMsgs[0]

	// Space A cannot list or search Space B's items.
	if status, msgs, stats := getMessages(defClient, "/api/messages"); status != http.StatusOK || len(msgs) != 0 || stats.TotalMessages != 0 {
		t.Fatalf("default space saw team items: status=%d msgs=%+v stats=%+v", status, msgs, stats)
	}
	if status, msgs, _ := getMessages(defClient, "/api/messages?q=team"); status != http.StatusOK || len(msgs) != 0 {
		t.Fatalf("default search saw team items: status=%d msgs=%+v", status, msgs)
	}
	if status, msgs, _ := getMessages(teamClient, "/api/messages?q=team"); status != http.StatusOK || len(msgs) < 2 {
		t.Fatalf("team search failed: status=%d msgs=%+v", status, msgs)
	}

	// Foreign IDs behave identically to nonexistent IDs.
	missingID := int64(999999)
	foreignPaths := []struct{ method, path, body string }{
		{http.MethodPatch, "/api/messages/" + stringInt(textMsg.ID), `{"content":"hacked"}`},
		{http.MethodDelete, "/api/messages/" + stringInt(textMsg.ID), ""},
		{http.MethodPost, "/api/messages/" + stringInt(textMsg.ID) + "/share", `{}`},
		{http.MethodGet, "/api/messages/" + stringInt(textMsg.ID) + "/shares", ""},
		{http.MethodDelete, "/api/messages/" + stringInt(textMsg.ID) + "/shares", ""},
	}
	for _, tc := range foreignPaths {
		foreignStatus, foreignBody := fetch(defClient, tc.method, tc.path, tc.body)
		missingPath := strings.Replace(tc.path, stringInt(textMsg.ID), stringInt(missingID), 1)
		missingStatus, missingBody := fetch(defClient, tc.method, missingPath, tc.body)
		if foreignStatus != http.StatusNotFound || missingStatus != http.StatusNotFound || foreignBody != missingBody {
			t.Fatalf("%s %s: foreign=%d/%q missing=%d/%q", tc.method, tc.path, foreignStatus, foreignBody, missingStatus, missingBody)
		}
	}
	if status, body := fetch(defClient, http.MethodGet, "/api/files/"+stringInt(imgMsg.ID), ""); status != http.StatusNotFound {
		t.Fatalf("default downloaded team file: status=%d body=%q", status, body)
	}
	if status, _ := fetch(defClient, http.MethodGet, "/api/files/"+stringInt(missingID), ""); status != http.StatusNotFound {
		t.Fatalf("missing file expected 404, got %d", status)
	}

	// Clear-todos in Space A must not touch Space B's completed todo.
	if status, body := fetch(defClient, http.MethodDelete, "/api/messages/todos/completed", ""); status != http.StatusOK || !strings.Contains(body, `"deleted":0`) {
		t.Fatalf("default clear-todos: status=%d body=%q", status, body)
	}
	if _, todos, _ := getMessages(teamClient, "/api/messages?type=todo"); len(todos) != 1 || todos[0].ID != todoMsg.ID {
		t.Fatalf("team completed todo was cleared by default: %+v", todos)
	}
	// Team text must remain intact after foreign patch/delete attempts.
	if _, msgs, _ := getMessages(teamClient, "/api/messages?type=text"); len(msgs) != 2 {
		t.Fatalf("team text messages changed: %+v", msgs)
	} else {
		for _, m := range msgs {
			if m.ID == textMsg.ID && m.Content != "team secret text" {
				t.Fatalf("team text mutated: %+v", m)
			}
		}
	}

	// Share ownership: default can neither create, list, nor revoke team shares.
	if status, _ := fetch(defClient, http.MethodPost, "/api/messages/"+stringInt(imgMsg.ID)+"/share", `{"ttlMinutes":10}`); status != http.StatusNotFound {
		t.Fatalf("default created team share: status=%d", status)
	}
	shareStatus, shareBody := fetch(teamClient, http.MethodPost, "/api/messages/"+stringInt(imgMsg.ID)+"/share", `{"ttlMinutes":10}`)
	if shareStatus != http.StatusCreated {
		t.Fatalf("team create share: status=%d body=%q", shareStatus, shareBody)
	}
	var shareRes struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal([]byte(shareBody), &shareRes); err != nil {
		t.Fatalf("decode share response: %v", err)
	}
	if len(shareRes.Token) != 32 || shareRes.URL != "/s/"+shareRes.Token {
		t.Fatalf("expected 32-char share token, got %+v", shareRes)
	}
	if status, _ := fetch(defClient, http.MethodGet, "/api/messages/"+stringInt(imgMsg.ID)+"/shares", ""); status != http.StatusNotFound {
		t.Fatalf("default listed team shares: status=%d", status)
	}
	if status, _ := fetch(defClient, http.MethodDelete, "/api/shares/"+shareRes.Token, ""); status != http.StatusNotFound {
		t.Fatalf("default revoked team share: status=%d", status)
	}

	// Public share still works and never exposes space details.
	resp, err := anon.Get(ts.URL + shareRes.URL)
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.Contains(string(pageBody), "team-b") || strings.Contains(string(pageBody), "spaceId") {
		t.Fatalf("public share leaked space info: status=%d body=%q", resp.StatusCode, pageBody)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected no-store public share page, got %q", cc)
	}
	resp, err = anon.Get(ts.URL + shareRes.URL + "/file")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("public share file: status=%d cache=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}

	// Foreign revoke-message-shares is rejected and leaves the share intact.
	if status, body := fetch(defClient, http.MethodDelete, "/api/messages/"+stringInt(imgMsg.ID)+"/shares", ""); status != http.StatusNotFound {
		t.Fatalf("default revoke-message-shares: status=%d body=%q", status, body)
	}
	if status, body := fetch(teamClient, http.MethodGet, "/api/messages/"+stringInt(imgMsg.ID)+"/shares", ""); status != http.StatusOK || !strings.Contains(body, shareRes.Token) {
		t.Fatalf("team share missing after foreign revoke attempt: status=%d body=%q", status, body)
	}

	// Multi-space private file responses must not be cached.
	resp, err = teamClient.Get(ts.URL + "/api/files/" + stringInt(imgMsg.ID))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("multi-space file cache-control: status=%d cc=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}

	// Message JSON never serializes the space ID.
	if status, body := fetch(teamClient, http.MethodPost, "/api/messages/text", `{"content":"json check"}`); status != http.StatusCreated || strings.Contains(body, "spaceId") || strings.Contains(body, "team-b") {
		t.Fatalf("message JSON leaked space: status=%d body=%q", status, body)
	}

	// Legacy 12-char share tokens continue to resolve.
	now := time.Now().UnixMilli()
	if _, created, err := st.ForSpace("team-b").CreateShare("legacy123456", imgMsg.ID, now, now+60000); err != nil || !created {
		t.Fatalf("create legacy 12-char share: created=%v err=%v", created, err)
	}
	resp, err = anon.Get(ts.URL + "/s/legacy123456?lang=en")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy 12-char share token failed: status=%d", resp.StatusCode)
	}

	// WebSocket events are partitioned by space.
	defWS := dialWSTest(t, defClient, ts.URL)
	teamWS := dialWSTest(t, teamClient, ts.URL)

	if status, _ := postTextMessage(t, defClient, ts.URL, "default ws event", ""); status != http.StatusCreated {
		t.Fatalf("create default ws event message: status=%d", status)
	}
	env := readWSEvent(t, defWS, 2*time.Second)
	if env.Event != "message:created" || !strings.Contains(string(env.Data), "default ws event") {
		t.Fatalf("default ws event missing: %+v", env)
	}

	_, teamEventMsg := postTextMessage(t, teamClient, ts.URL, "team ws event", "")
	if status, body := fetch(teamClient, http.MethodPatch, "/api/messages/"+stringInt(teamEventMsg.ID), `{"pinned":true}`); status != http.StatusOK {
		t.Fatalf("pin team ws message: status=%d body=%q", status, body)
	}
	if status, body := fetch(teamClient, http.MethodDelete, "/api/messages/"+stringInt(teamEventMsg.ID), ""); status != http.StatusOK {
		t.Fatalf("delete team ws message: status=%d body=%q", status, body)
	}
	for _, wantEvent := range []string{"message:created", "message:updated", "message:deleted"} {
		env := readWSEvent(t, teamWS, 2*time.Second)
		if env.Event != wantEvent {
			t.Fatalf("team ws expected %s, got %+v", wantEvent, env)
		}
	}

	// No team event may leak to the default connection.
	_ = defWS.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	if _, leaked, err := defWS.ReadMessage(); err == nil {
		t.Fatalf("default ws received team event: %q", leaked)
	} else if netErr, ok := err.(net.Error); !ok || !netErr.Timeout() {
		t.Fatalf("expected read timeout on default ws, got %v", err)
	}
}

func TestMultiSpaceIdempotencyIsolation(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "team-b", Password: "team-pass"},
	}
	ts, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	teamClient := loginClient(t, ts.URL, "team-pass")

	statusA, msgA := postTextMessage(t, defClient, ts.URL, "from default", "shared-text-key")
	statusB, msgB := postTextMessage(t, teamClient, ts.URL, "from team", "shared-text-key")
	if statusA != http.StatusCreated || statusB != http.StatusCreated {
		t.Fatalf("expected 201 from both spaces, got %d and %d", statusA, statusB)
	}
	if msgA.ID == 0 || msgB.ID == 0 || msgA.ID == msgB.ID {
		t.Fatalf("expected distinct message IDs per space, got A=%+v B=%+v", msgA, msgB)
	}
	if msgA.Content != "from default" || msgB.Content != "from team" {
		t.Fatalf("idempotency response crossed spaces: A=%+v B=%+v", msgA, msgB)
	}

	statusA2, msgA2 := postTextMessage(t, defClient, ts.URL, "from default", "shared-text-key")
	statusB2, msgB2 := postTextMessage(t, teamClient, ts.URL, "from team", "shared-text-key")
	if statusA2 != http.StatusCreated || statusB2 != http.StatusCreated || msgA2.ID != msgA.ID || msgB2.ID != msgB.ID {
		t.Fatalf("replayed idempotency keys returned wrong responses: A=%+v B=%+v", msgA2, msgB2)
	}

	upStatusA, upA := postUploadMessage(t, defClient, ts.URL, "a.txt", "aaa", "shared-upload-key")
	upStatusB, upB := postUploadMessage(t, teamClient, ts.URL, "b.txt", "bbb", "shared-upload-key")
	if upStatusA != http.StatusCreated || upStatusB != http.StatusCreated || len(upA) != 1 || len(upB) != 1 {
		t.Fatalf("upload idempotency across spaces failed: A=%d/%+v B=%d/%+v", upStatusA, upA, upStatusB, upB)
	}
	if upA[0].ID == upB[0].ID || upA[0].FileName != "a.txt" || upB[0].FileName != "b.txt" {
		t.Fatalf("upload idempotency crossed spaces: A=%+v B=%+v", upA, upB)
	}
	upStatusB2, upB2 := postUploadMessage(t, teamClient, ts.URL, "b.txt", "bbb", "shared-upload-key")
	if upStatusB2 != http.StatusCreated || len(upB2) != 1 || upB2[0].ID != upB[0].ID {
		t.Fatalf("upload replay mismatch: status=%d msgs=%+v", upStatusB2, upB2)
	}

	defMsgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(defMsgs) != 2 {
		t.Fatalf("expected 2 default messages, got %+v err=%v", defMsgs, err)
	}
	teamMsgs, _, err := st.ForSpace("team-b").ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(teamMsgs) != 2 {
		t.Fatalf("expected 2 team messages, got %+v err=%v", teamMsgs, err)
	}
}

func TestMultiSpaceCleanupBroadcastsPerSpace(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "team-b", Password: "team-pass"},
	}
	ts, srv, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	teamClient := loginClient(t, ts.URL, "team-pass")

	past := time.Now().Add(-time.Hour).UnixMilli()
	defMsg := &store.Message{Type: "file", FileName: "d.txt", FilePath: "2026-01/d.txt", ExpiresAt: &past, CreatedAt: past}
	teamMsg := &store.Message{Type: "file", FileName: "t.txt", FilePath: "2026-01/t.txt", ExpiresAt: &past, CreatedAt: past}
	if err := st.ForSpace("default").CreateMessage(defMsg); err != nil {
		t.Fatal(err)
	}
	if err := st.ForSpace("team-b").CreateMessage(teamMsg); err != nil {
		t.Fatal(err)
	}

	defWS := dialWSTest(t, defClient, ts.URL)
	teamWS := dialWSTest(t, teamClient, ts.URL)

	if cleaned := srv.RunCleanup(); cleaned != 2 {
		t.Fatalf("expected 2 cleaned items, got %d", cleaned)
	}

	readCleaned := func(conn *websocket.Conn, wantID int64) {
		t.Helper()
		env := readWSEvent(t, conn, 2*time.Second)
		if env.Event != "messages:cleaned" {
			t.Fatalf("unexpected cleanup event: %+v", env)
		}
		var data struct {
			IDs []int64 `json:"ids"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			t.Fatalf("decode cleanup ids: %v", err)
		}
		if len(data.IDs) != 1 || data.IDs[0] != wantID {
			t.Fatalf("expected cleaned ids [%d], got %v", wantID, data.IDs)
		}
	}
	readCleaned(defWS, defMsg.ID)
	readCleaned(teamWS, teamMsg.ID)
}

func doJSONRequest(t *testing.T, client *http.Client, method, target string, payload any) (int, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request payload: %v", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func buildUploadRequest(baseURL, fileName string, data []byte) (*http.Request, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/messages/upload", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

func countFilesInDir(t *testing.T, root string) int {
	t.Helper()
	count := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return count
}

func expectNoWSEvent(t *testing.T, conn *websocket.Conn, wait time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	_, payload, err := conn.ReadMessage()
	if err == nil {
		t.Fatalf("unexpected ws event: %s", payload)
	}
	if netErr, ok := err.(net.Error); !ok || !netErr.Timeout() {
		t.Fatalf("expected ws read timeout, got %v", err)
	}
}

func TestQuotaEnforcementAndConcurrentUploads(t *testing.T) {
	newQuotaEnv := func(t *testing.T) (*httptest.Server, *store.Store, *http.Client) {
		t.Helper()
		cfg := config.Config{
			Port:              "0",
			DataDir:           t.TempDir(),
			Password:          "secret123",
			FileRetentionDays: 7,
			MaxUploadMB:       10,
			MaxStorageMB:      1,
			SessionDays:       0,
			TrustProxy:        true,
			Spaces: []config.SpaceConfig{
				{ID: config.DefaultSpaceID, Password: "secret123"},
			},
		}
		ts, _, st, _ := newTestEnvFromConfig(t, cfg)
		client := loginClient(t, ts.URL, "secret123")
		return ts, st, client
	}

	t.Run("over quota returns 413 and cleans disk", func(t *testing.T) {
		ts, st, client := newQuotaEnv(t)
		chunk := bytes.Repeat([]byte("a"), 600*1024)
		status, res := postUploadParts(t, client, ts.URL, []uploadFilePart{{Name: "first.bin", Data: chunk}}, "", false, false, "")
		if status != http.StatusCreated || len(res.Messages) != 1 {
			t.Fatalf("first upload: status=%d res=%+v", status, res)
		}
		if got := countFilesInDir(t, st.FilesDir()); got != 1 {
			t.Fatalf("expected 1 file on disk after first upload, got %d", got)
		}

		status, res = postUploadParts(t, client, ts.URL, []uploadFilePart{{Name: "second.bin", Data: chunk}}, "", false, false, "")
		if status != http.StatusRequestEntityTooLarge || res.Code != "quota_exceeded" {
			t.Fatalf("over-quota upload: status=%d res=%+v", status, res)
		}
		if res.Error == "" {
			t.Fatal("expected quota error message")
		}
		if got := countFilesInDir(t, st.FilesDir()); got != 1 {
			t.Fatalf("failed quota upload leaked files on disk: %d", got)
		}
		stats, err := st.ForSpace("default").Stats()
		if err != nil || stats.TotalMessages != 1 || stats.TotalBytes != int64(len(chunk)) {
			t.Fatalf("unexpected stats after quota rejection: %+v err=%v", stats, err)
		}
	})

	t.Run("concurrent uploads cannot exceed quota", func(t *testing.T) {
		ts, st, client := newQuotaEnv(t)
		chunk := bytes.Repeat([]byte("b"), 600*1024)
		type uploadResult struct {
			status int
			body   []byte
			err    error
		}
		results := make(chan uploadResult, 2)
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req, err := buildUploadRequest(ts.URL, fmt.Sprintf("concurrent-%d.bin", idx), chunk)
				if err != nil {
					results <- uploadResult{err: err}
					return
				}
				resp, err := client.Do(req)
				if err != nil {
					results <- uploadResult{err: err}
					return
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				results <- uploadResult{status: resp.StatusCode, body: raw}
			}(i)
		}
		wg.Wait()
		close(results)

		successes := 0
		quotaFailures := 0
		for r := range results {
			if r.err != nil {
				t.Fatalf("concurrent upload error: %v", r.err)
			}
			switch {
			case r.status == http.StatusCreated:
				successes++
			case r.status == http.StatusRequestEntityTooLarge && strings.Contains(string(r.body), `"quota_exceeded"`):
				quotaFailures++
			default:
				t.Fatalf("unexpected concurrent upload status=%d body=%s", r.status, r.body)
			}
		}
		if successes != 1 || quotaFailures != 1 {
			t.Fatalf("expected exactly 1 success and 1 quota failure, got success=%d quota=%d", successes, quotaFailures)
		}
		stats, err := st.ForSpace("default").Stats()
		if err != nil || stats.TotalMessages != 1 || stats.TotalBytes != int64(len(chunk)) {
			t.Fatalf("concurrent quota accounting wrong: %+v err=%v", stats, err)
		}
	})
}

func TestStorageEndpointsScopedPerSpace(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	now := time.Now().UnixMilli()
	future := now + 5*86400000
	seed := func(spaceID, name string, size int64, exp *int64) *store.Message {
		t.Helper()
		rel := "seed/" + spaceID + "/" + name
		msg := &store.Message{
			Type:      "file",
			FileName:  name,
			FilePath:  rel,
			FileSize:  size,
			CreatedAt: now,
			ExpiresAt: exp,
			Attachments: []store.Attachment{
				{FileName: name, FilePath: rel, FileSize: size, MimeType: "application/octet-stream"},
			},
		}
		if err := st.ForSpace(spaceID).CreateMessage(msg); err != nil {
			t.Fatalf("seed %s/%s: %v", spaceID, name, err)
		}
		return msg
	}
	defExp := seed("default", "def-exp.bin", 100, &future)
	defKept := seed("default", "def-kept.bin", 200, nil)
	workExp := seed("work", "work-exp.bin", 300, &future)

	type storageResponse struct {
		TotalBytes int64               `json:"totalBytes"`
		Images     store.StorageBucket `json:"images"`
		Files      store.StorageBucket `json:"files"`
		Kept       store.StorageBucket `json:"kept"`
		Expirable  store.StorageBucket `json:"expirable"`
		Largest    []store.LargestItem `json:"largest"`
		Policy     struct {
			FileRetentionDays int   `json:"fileRetentionDays"`
			MaxStorageMB      int64 `json:"maxStorageMB"`
		} `json:"policy"`
		IsAdmin bool `json:"isAdmin"`
	}

	status, raw := doJSONRequest(t, workClient, http.MethodGet, ts.URL+"/api/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("work GET /api/storage status=%d body=%s", status, raw)
	}
	var workSummary storageResponse
	if err := json.Unmarshal(raw, &workSummary); err != nil {
		t.Fatalf("decode work storage: %v", err)
	}
	if workSummary.TotalBytes != 300 || workSummary.Expirable.Count != 1 || workSummary.Expirable.Bytes != 300 ||
		workSummary.Kept.Count != 0 || workSummary.Images.Count != 0 {
		t.Fatalf("unexpected work storage summary: %+v", workSummary)
	}
	if len(workSummary.Largest) != 1 || workSummary.Largest[0].ID != workExp.ID {
		t.Fatalf("unexpected work largest list: %+v", workSummary.Largest)
	}
	if workSummary.Policy.FileRetentionDays != 7 || workSummary.Policy.MaxStorageMB != 0 || workSummary.IsAdmin {
		t.Fatalf("unexpected work policy/admin: %+v", workSummary)
	}

	status, raw = doJSONRequest(t, defClient, http.MethodGet, ts.URL+"/api/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("default GET /api/storage status=%d body=%s", status, raw)
	}
	var defSummary storageResponse
	if err := json.Unmarshal(raw, &defSummary); err != nil {
		t.Fatalf("decode default storage: %v", err)
	}
	if defSummary.TotalBytes != 300 || defSummary.Kept.Count != 1 || defSummary.Kept.Bytes != 200 ||
		defSummary.Expirable.Count != 1 || defSummary.Expirable.Bytes != 100 || !defSummary.IsAdmin {
		t.Fatalf("unexpected default storage summary: %+v", defSummary)
	}

	status, raw = doJSONRequest(t, workClient, http.MethodDelete, ts.URL+"/api/storage/expirable", nil)
	if status != http.StatusOK {
		t.Fatalf("work purge status=%d body=%s", status, raw)
	}
	var purge struct {
		Deleted      int     `json:"deleted"`
		DeletedBytes int64   `json:"deletedBytes"`
		IDs          []int64 `json:"ids"`
	}
	if err := json.Unmarshal(raw, &purge); err != nil {
		t.Fatalf("decode purge: %v", err)
	}
	if purge.Deleted != 1 || purge.DeletedBytes != 300 || len(purge.IDs) != 1 || purge.IDs[0] != workExp.ID {
		t.Fatalf("unexpected purge result: %+v", purge)
	}
	if msg, err := st.ForSpace("work").GetMessage(workExp.ID); err != nil || msg != nil {
		t.Fatalf("work expirable not deleted: msg=%+v err=%v", msg, err)
	}
	for _, keep := range []*store.Message{defExp, defKept} {
		if msg, err := st.ForSpace("default").GetMessage(keep.ID); err != nil || msg == nil {
			t.Fatalf("work purge touched default item %d: msg=%+v err=%v", keep.ID, msg, err)
		}
	}
	status, raw = doJSONRequest(t, defClient, http.MethodGet, ts.URL+"/api/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("default GET storage after work purge status=%d body=%s", status, raw)
	}
	defSummary = storageResponse{}
	if err := json.Unmarshal(raw, &defSummary); err != nil {
		t.Fatalf("decode default storage after purge: %v", err)
	}
	if defSummary.TotalBytes != 300 {
		t.Fatalf("default storage changed after work purge: %+v", defSummary)
	}
}

func TestExpiryControlsForAllSpaces(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, _, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	status, defMsgs := postUploadParts(t, defClient, ts.URL, []uploadFilePart{{Name: "admin.bin", Data: []byte("admin")}}, "", false, false, "")
	if status != http.StatusCreated || len(defMsgs.Messages) != 1 || defMsgs.Messages[0].ExpiresAt == nil {
		t.Fatalf("upload default attachment: status=%d res=%+v", status, defMsgs)
	}
	defMsg := defMsgs.Messages[0]
	origExp := *defMsg.ExpiresAt

	expiryURL := func(id int64) string {
		return fmt.Sprintf("%s/api/messages/%d/expiry", ts.URL, id)
	}

	status, raw := doJSONRequest(t, defClient, http.MethodPatch, expiryURL(defMsg.ID), map[string]any{"extendDays": 30})
	if status != http.StatusOK {
		t.Fatalf("admin extend 30d status=%d body=%s", status, raw)
	}
	var updated store.Message
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode admin extend: %v", err)
	}
	if updated.ExpiresAt == nil || *updated.ExpiresAt <= origExp {
		t.Fatalf("admin extend did not increase expiry: orig=%d updated=%+v", origExp, updated)
	}

	status, raw = doJSONRequest(t, defClient, http.MethodPatch, expiryURL(defMsg.ID), map[string]any{"permanent": true})
	if status != http.StatusOK {
		t.Fatalf("admin permanent status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode admin permanent: %v", err)
	}
	if updated.ExpiresAt != nil {
		t.Fatalf("admin permanent should clear expiry: %+v", updated)
	}

	// Extending a permanent attachment must never overwrite its permanent state.
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, expiryURL(defMsg.ID), map[string]any{"extendDays": 7})
	if status != http.StatusOK {
		t.Fatalf("extend permanent status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode extend permanent: %v", err)
	}
	if updated.ExpiresAt != nil {
		t.Fatalf("extend overwrote permanent expiry: %+v", updated)
	}

	// Very large extendDays values are capped at 3650 days.
	status, defMsgs = postUploadParts(t, defClient, ts.URL, []uploadFilePart{{Name: "cap.bin", Data: []byte("cap")}}, "", false, false, "")
	if status != http.StatusCreated || len(defMsgs.Messages) != 1 {
		t.Fatalf("upload default cap attachment: status=%d res=%+v", status, defMsgs)
	}
	capOrigExp := *defMsgs.Messages[0].ExpiresAt
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, expiryURL(defMsgs.Messages[0].ID), map[string]any{"extendDays": 99999})
	if status != http.StatusOK {
		t.Fatalf("capped extend status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode capped extend: %v", err)
	}
	wantCapExp := capOrigExp + 3650*86400000
	if updated.ExpiresAt == nil ||
		*updated.ExpiresAt < wantCapExp-2000 ||
		*updated.ExpiresAt > wantCapExp+2000 {
		t.Fatalf("extendDays was not capped at 3650d: %+v", updated)
	}

	// Non-default spaces have full self-service control over their own attachments.
	status, workMsgs := postUploadParts(t, workClient, ts.URL, []uploadFilePart{{Name: "work.bin", Data: []byte("work")}}, "", false, false, "")
	if status != http.StatusCreated || len(workMsgs.Messages) != 1 || workMsgs.Messages[0].ExpiresAt == nil {
		t.Fatalf("upload work attachment: status=%d res=%+v", status, workMsgs)
	}
	workMsg := workMsgs.Messages[0]
	workOrigExp := *workMsg.ExpiresAt

	// Extending beyond the space default is allowed with no ceiling.
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"extendDays": 30})
	if status != http.StatusOK {
		t.Fatalf("work extend 30d status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work extend: %v", err)
	}
	wantWorkExp := workOrigExp + 30*86400000
	if updated.ExpiresAt == nil ||
		*updated.ExpiresAt < wantWorkExp-2000 ||
		*updated.ExpiresAt > wantWorkExp+2000 {
		t.Fatalf("work extend 30d unexpected expiry: %+v (want near %d)", updated, wantWorkExp)
	}

	// Permanent and finite day overrides are open to every space.
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"permanent": true})
	if status != http.StatusOK {
		t.Fatalf("work permanent status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work permanent: %v", err)
	}
	if updated.ExpiresAt != nil {
		t.Fatalf("work permanent should clear expiry: %+v", updated)
	}

	beforeSet := time.Now().UnixMilli()
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"setDays": 10})
	afterSet := time.Now().UnixMilli()
	if status != http.StatusOK {
		t.Fatalf("work setDays 10 status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work setDays: %v", err)
	}
	if updated.ExpiresAt == nil ||
		*updated.ExpiresAt < beforeSet+10*86400000-2000 ||
		*updated.ExpiresAt > afterSet+10*86400000+2000 {
		t.Fatalf("work setDays 10 unexpected expiry: %+v", updated)
	}
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"setDays": 3651})
	if status != http.StatusBadRequest {
		t.Fatalf("work setDays 3651 should be 400: status=%d body=%s", status, raw)
	}
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"setDays": 0})
	if status != http.StatusOK {
		t.Fatalf("work setDays 0 status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work setDays 0: %v", err)
	}
	if updated.ExpiresAt != nil {
		t.Fatalf("work setDays=0 should clear expiry: %+v", updated)
	}

	// Reset uses the space default (7d), then follows the space's own updated default (30d).
	beforeReset := time.Now().UnixMilli()
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"reset": true})
	afterReset := time.Now().UnixMilli()
	if status != http.StatusOK {
		t.Fatalf("work reset status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work reset: %v", err)
	}
	if updated.ExpiresAt == nil ||
		*updated.ExpiresAt < beforeReset+7*86400000-2000 ||
		*updated.ExpiresAt > afterReset+7*86400000+2000 {
		t.Fatalf("work reset unexpected expiry: %+v", updated)
	}

	status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": 30,
	})
	if status != http.StatusOK {
		t.Fatalf("work own policy update status=%d body=%s", status, raw)
	}
	beforeReset = time.Now().UnixMilli()
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"reset": true})
	afterReset = time.Now().UnixMilli()
	if status != http.StatusOK {
		t.Fatalf("work reset after policy change status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work reset 30: %v", err)
	}
	if updated.ExpiresAt == nil ||
		*updated.ExpiresAt < beforeReset+30*86400000-2000 ||
		*updated.ExpiresAt > afterReset+30*86400000+2000 {
		t.Fatalf("work reset after policy change unexpected expiry: %+v", updated)
	}

	// When the space default is permanent, reset falls back to the global
	// retention default (7d here), for every space.
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": 0,
	})
	if status != http.StatusOK {
		t.Fatalf("work own policy permanent status=%d body=%s", status, raw)
	}
	beforeReset = time.Now().UnixMilli()
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"reset": true})
	afterReset = time.Now().UnixMilli()
	if status != http.StatusOK {
		t.Fatalf("work reset in permanent space status=%d body=%s", status, raw)
	}
	updated = store.Message{}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode work reset permanent space: %v", err)
	}
	if updated.ExpiresAt == nil ||
		*updated.ExpiresAt < beforeReset+7*86400000-2000 ||
		*updated.ExpiresAt > afterReset+7*86400000+2000 {
		t.Fatalf("work reset in permanent space unexpected expiry: %+v", updated)
	}

	// Text rows are rejected and cross-space expiry updates still behave as 404.
	_, textMsg := postTextMessage(t, workClient, ts.URL, "not an attachment", "")
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(textMsg.ID), map[string]any{"extendDays": 7})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "仅附件支持调整保留时间") {
		t.Fatalf("text expiry should be 400: status=%d body=%s", status, raw)
	}
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, expiryURL(workMsg.ID), map[string]any{"extendDays": 7})
	if status != http.StatusNotFound {
		t.Fatalf("cross-space expiry update should be 404: status=%d body=%s", status, raw)
	}
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, expiryURL(defMsg.ID), map[string]any{"permanent": true})
	if status != http.StatusNotFound {
		t.Fatalf("cross-space permanent update should be 404: status=%d body=%s", status, raw)
	}
}

func TestOwnPolicyUpdatePersistsBroadcastsAndPreservesQuota(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass", APIToken: "tok-default-secret"},
		{ID: "work", Password: "work-pass", APIToken: "tok-work-secret"},
	}
	ts, _, st, dir := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	// Host sets an optional quota for work first. Own-space retention updates
	// must leave max_storage_mb untouched.
	status, raw := doJSONRequest(t, defClient, http.MethodPatch, ts.URL+"/api/admin/spaces/work/policy", map[string]any{
		"maxStorageMB": 5,
	})
	if status != http.StatusOK {
		t.Fatalf("host set work quota status=%d body=%s", status, raw)
	}

	now := time.Now().UnixMilli()
	future := now + 2*86400000
	seedMsg := func(spaceID, name string, size int64, exp *int64) *store.Message {
		t.Helper()
		rel := spaceID + "/" + name
		msg := &store.Message{
			Type:      "file",
			FileName:  name,
			FilePath:  rel,
			FileSize:  size,
			CreatedAt: now,
			ExpiresAt: exp,
			Attachments: []store.Attachment{
				{FileName: name, FilePath: rel, FileSize: size, MimeType: "application/octet-stream"},
			},
		}
		if err := st.ForSpace(spaceID).CreateMessage(msg); err != nil {
			t.Fatalf("seed %s/%s: %v", spaceID, name, err)
		}
		return msg
	}
	workItem := seedMsg("work", "work-apply.bin", 100, &future)
	defItem := seedMsg("default", "default-apply.bin", 100, &future)

	// Pending-request fields are gone from auth status and storage.
	status, raw = doJSONRequest(t, defClient, http.MethodGet, ts.URL+"/api/auth/status", nil)
	if status != http.StatusOK {
		t.Fatalf("default auth status=%d body=%s", status, raw)
	}
	if strings.Contains(string(raw), "pendingRequestsCount") {
		t.Fatalf("auth status leaked pendingRequestsCount: %s", raw)
	}
	var authStatus struct {
		IsAdmin bool `json:"isAdmin"`
		Config  struct {
			FileRetentionDays int   `json:"fileRetentionDays"`
			MaxStorageMB      int64 `json:"maxStorageMB"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &authStatus); err != nil {
		t.Fatalf("decode default auth status: %v", err)
	}
	if !authStatus.IsAdmin || authStatus.Config.FileRetentionDays != 7 || authStatus.Config.MaxStorageMB != 0 {
		t.Fatalf("unexpected default auth status: %+v", authStatus)
	}

	status, raw = doJSONRequest(t, workClient, http.MethodGet, ts.URL+"/api/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("work storage status=%d body=%s", status, raw)
	}
	if strings.Contains(string(raw), "pendingRequest") {
		t.Fatalf("storage leaked pendingRequest: %s", raw)
	}

	// Non-default space updates its own retention with applyExisting and receives
	// policy:changed plus storage:changed only inside its own space.
	defWS := dialWSTest(t, defClient, ts.URL)
	workWS := dialWSTest(t, workClient, ts.URL)
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": 30,
		"applyExisting":     true,
	})
	if status != http.StatusOK {
		t.Fatalf("work own policy update status=%d body=%s", status, raw)
	}
	type ownPolicyResponse struct {
		Policy struct {
			FileRetentionDays int   `json:"fileRetentionDays"`
			MaxStorageMB      int64 `json:"maxStorageMB"`
		} `json:"policy"`
		UpdatedExisting int64 `json:"updatedExisting"`
	}
	var ownRes ownPolicyResponse
	if err := json.Unmarshal(raw, &ownRes); err != nil {
		t.Fatalf("decode own policy response: %v", err)
	}
	if ownRes.Policy.FileRetentionDays != 30 || ownRes.Policy.MaxStorageMB != 5 || ownRes.UpdatedExisting != 1 {
		t.Fatalf("unexpected own policy response: %+v", ownRes)
	}

	policyEnv := readWSEvent(t, workWS, 2*time.Second)
	if policyEnv.Event != "policy:changed" ||
		!strings.Contains(string(policyEnv.Data), `"fileRetentionDays":30`) ||
		!strings.Contains(string(policyEnv.Data), `"maxStorageMB":5`) {
		t.Fatalf("work ws expected policy:changed 30, got %+v", policyEnv)
	}
	storageEnv := readWSEvent(t, workWS, 2*time.Second)
	if storageEnv.Event != "storage:changed" {
		t.Fatalf("work ws expected storage:changed, got %+v", storageEnv)
	}
	expectNoWSEvent(t, defWS, 300*time.Millisecond)

	gotWork, err := st.ForSpace("work").GetMessage(workItem.ID)
	if err != nil || gotWork == nil || gotWork.ExpiresAt == nil ||
		*gotWork.ExpiresAt < time.Now().UnixMilli()+30*86400000-5000 {
		t.Fatalf("applyExisting did not update work attachment: %+v err=%v", gotWork, err)
	}
	gotDef, err := st.ForSpace("default").GetMessage(defItem.ID)
	if err != nil || gotDef == nil || gotDef.ExpiresAt == nil || *gotDef.ExpiresAt != future {
		t.Fatalf("work policy update touched default attachment: %+v err=%v", gotDef, err)
	}

	status, raw = doJSONRequest(t, workClient, http.MethodGet, ts.URL+"/api/auth/status", nil)
	if status != http.StatusOK {
		t.Fatalf("work auth status after update=%d body=%s", status, raw)
	}
	var workAuth struct {
		IsAdmin bool `json:"isAdmin"`
		Config  struct {
			FileRetentionDays int   `json:"fileRetentionDays"`
			MaxStorageMB      int64 `json:"maxStorageMB"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &workAuth); err != nil {
		t.Fatalf("decode work auth status: %v", err)
	}
	if workAuth.IsAdmin || workAuth.Config.FileRetentionDays != 30 || workAuth.Config.MaxStorageMB != 5 {
		t.Fatalf("unexpected work auth status after update: %+v", workAuth)
	}

	// Switching to permanent (0) with applyExisting makes the temporary
	// attachment permanent, still without touching the quota.
	defWS2 := dialWSTest(t, defClient, ts.URL)
	workWS2 := dialWSTest(t, workClient, ts.URL)
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": 0,
		"applyExisting":     true,
	})
	if status != http.StatusOK {
		t.Fatalf("work own policy permanent status=%d body=%s", status, raw)
	}
	ownRes = ownPolicyResponse{}
	if err := json.Unmarshal(raw, &ownRes); err != nil {
		t.Fatalf("decode own policy permanent: %v", err)
	}
	if ownRes.Policy.FileRetentionDays != 0 || ownRes.Policy.MaxStorageMB != 5 || ownRes.UpdatedExisting != 1 {
		t.Fatalf("unexpected own policy permanent response: %+v", ownRes)
	}
	gotWork, err = st.ForSpace("work").GetMessage(workItem.ID)
	if err != nil || gotWork == nil || gotWork.ExpiresAt != nil {
		t.Fatalf("applyExisting permanent did not clear work expiry: %+v err=%v", gotWork, err)
	}
	policyEnv = readWSEvent(t, workWS2, 2*time.Second)
	if policyEnv.Event != "policy:changed" || !strings.Contains(string(policyEnv.Data), `"fileRetentionDays":0`) {
		t.Fatalf("work ws expected policy:changed 0, got %+v", policyEnv)
	}
	storageEnv = readWSEvent(t, workWS2, 2*time.Second)
	if storageEnv.Event != "storage:changed" {
		t.Fatalf("work ws expected second storage:changed, got %+v", storageEnv)
	}
	expectNoWSEvent(t, defWS2, 300*time.Millisecond)

	// Strict validation: attempts to set maxStorageMB, unknown fields, invalid
	// day ranges, or non-integer values are rejected without changing policy.
	for _, payload := range []map[string]any{
		{"fileRetentionDays": 7, "maxStorageMB": 10},
		{"fileRetentionDays": 7, "maxStorageMB": nil},
		{"fileRetentionDays": 7, "unknown": true},
		{"fileRetentionDays": -1},
		{"fileRetentionDays": 36501},
		{"fileRetentionDays": "7"},
	} {
		status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", payload)
		if status != http.StatusBadRequest {
			t.Fatalf("invalid own policy payload %v status=%d body=%s", payload, status, raw)
		}
	}
	gotWork, err = st.ForSpace("work").GetMessage(workItem.ID)
	if err != nil || gotWork == nil || gotWork.ExpiresAt != nil {
		t.Fatalf("invalid policy requests changed work attachment: %+v err=%v", gotWork, err)
	}

	// null clears the retention override back to the base policy while keeping
	// the host-managed quota.
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": nil,
	})
	if status != http.StatusOK {
		t.Fatalf("work clear retention override status=%d body=%s", status, raw)
	}
	ownRes = ownPolicyResponse{}
	if err := json.Unmarshal(raw, &ownRes); err != nil {
		t.Fatalf("decode cleared retention: %v", err)
	}
	if ownRes.Policy.FileRetentionDays != 7 || ownRes.Policy.MaxStorageMB != 5 {
		t.Fatalf("clear retention should inherit 7 and keep quota 5: %+v", ownRes)
	}

	// Admin storage lists spaces without credentials or request data.
	status, raw = doJSONRequest(t, defClient, http.MethodGet, ts.URL+"/api/admin/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("admin storage status=%d body=%s", status, raw)
	}
	for _, secret := range []string{"default-pass", "work-pass", "tok-default-secret", "tok-work-secret"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("admin storage leaked credential %q: %s", secret, raw)
		}
	}
	if strings.Contains(string(raw), `"requests"`) {
		t.Fatalf("admin storage should not expose requests: %s", raw)
	}
	if !strings.Contains(string(raw), `"spaceId":"work"`) || !strings.Contains(string(raw), `"spaceId":"default"`) {
		t.Fatalf("admin storage missing configured spaces: %s", raw)
	}

	// Host policy changes can still clear overrides, and unknown spaces 404.
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, ts.URL+"/api/admin/spaces/work/policy", map[string]any{
		"fileRetentionDays": nil,
		"maxStorageMB":      nil,
	})
	if status != http.StatusOK {
		t.Fatalf("host clear work overrides status=%d body=%s", status, raw)
	}
	ov, err := st.GetSpacePolicyOverride("work")
	if err != nil || ov != nil {
		t.Fatalf("expected cleared work override row to be removed: ov=%+v err=%v", ov, err)
	}
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, ts.URL+"/api/admin/spaces/missing-space/policy", map[string]any{
		"fileRetentionDays": 7,
	})
	if status != http.StatusNotFound {
		t.Fatalf("unknown space policy status=%d body=%s", status, raw)
	}

	// Set a custom retention plus quota and verify persistence across SQLite reopen.
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, ts.URL+"/api/admin/spaces/work/policy", map[string]any{
		"maxStorageMB": 5,
	})
	if status != http.StatusOK {
		t.Fatalf("re-set work quota status=%d body=%s", status, raw)
	}
	status, raw = doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": 90,
	})
	if status != http.StatusOK {
		t.Fatalf("work set 90d status=%d body=%s", status, raw)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	ov, err = reopened.GetSpacePolicyOverride("work")
	if err != nil || ov == nil || ov.FileRetentionDays == nil || *ov.FileRetentionDays != 90 ||
		ov.MaxStorageMB == nil || *ov.MaxStorageMB != 5 {
		t.Fatalf("work policy did not persist across reopen: ov=%+v err=%v", ov, err)
	}

	// Single-space owner also uses the own-space endpoint directly.
	singleTS, _, _, _ := newTestEnv(t, "secret123", "", 7)
	singleClient := loginClient(t, singleTS.URL, "secret123")
	status, raw = doJSONRequest(t, singleClient, http.MethodGet, singleTS.URL+"/api/auth/status", nil)
	if status != http.StatusOK {
		t.Fatalf("single auth status=%d body=%s", status, raw)
	}
	var singleAuth struct {
		IsAdmin bool `json:"isAdmin"`
	}
	if err := json.Unmarshal(raw, &singleAuth); err != nil || !singleAuth.IsAdmin {
		t.Fatalf("single-space owner should be admin: %+v err=%v", singleAuth, err)
	}
	status, raw = doJSONRequest(t, singleClient, http.MethodPatch, singleTS.URL+"/api/storage/policy", map[string]any{
		"fileRetentionDays": 14,
	})
	if status != http.StatusOK || !strings.Contains(string(raw), `"fileRetentionDays":14`) {
		t.Fatalf("single-space own policy update: status=%d body=%s", status, raw)
	}
	status, raw = doJSONRequest(t, singleClient, http.MethodGet, singleTS.URL+"/api/admin/storage", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"spaceId":"default"`) {
		t.Fatalf("single-space admin storage: status=%d body=%s", status, raw)
	}
}

func TestNonDefaultSpaceAdminEndpointsForbidden(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, _, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	// Host creates an invite so revoke can be attempted with a real ID.
	status, raw := doJSONRequest(t, defClient, http.MethodPost, ts.URL+"/api/admin/invites", map[string]any{
		"fileRetentionDays": 7,
		"ttlHours":          24,
	})
	if status != http.StatusCreated {
		t.Fatalf("host create invite status=%d body=%s", status, raw)
	}
	var invite struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &invite); err != nil || invite.ID <= 0 {
		t.Fatalf("decode created invite: %+v err=%v", invite, err)
	}

	for _, tc := range []struct {
		method, target string
		payload        any
	}{
		{http.MethodGet, ts.URL + "/api/admin/storage", nil},
		{http.MethodPatch, ts.URL + "/api/admin/spaces/work/policy", map[string]any{"fileRetentionDays": 30}},
		{http.MethodPatch, ts.URL + "/api/admin/spaces/work/policy", map[string]any{"maxStorageMB": 1024}},
		{http.MethodPost, ts.URL + "/api/admin/invites", map[string]any{"ttlHours": 24}},
		{http.MethodGet, ts.URL + "/api/admin/invites", nil},
		{http.MethodDelete, fmt.Sprintf("%s/api/admin/invites/%d", ts.URL, invite.ID), nil},
		{http.MethodPatch, ts.URL + "/api/admin/spaces/work/status", map[string]any{"disabled": true}},
	} {
		status, raw = doJSONRequest(t, workClient, tc.method, tc.target, tc.payload)
		if status != http.StatusForbidden {
			t.Fatalf("non-default %s %s status=%d body=%s", tc.method, tc.target, status, raw)
		}
	}

	// Forbidden calls did not revoke the invite or suspend the space.
	status, raw = doJSONRequest(t, defClient, http.MethodGet, ts.URL+"/api/admin/invites", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), fmt.Sprintf(`"id":%d`, invite.ID)) {
		t.Fatalf("invite should still exist after forbidden revoke: status=%d body=%s", status, raw)
	}
	status, raw = doJSONRequest(t, defClient, http.MethodGet, ts.URL+"/api/admin/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("host admin storage status=%d body=%s", status, raw)
	}
	if !strings.Contains(string(raw), `"spaceId":"work"`) || strings.Contains(string(raw), `"requests"`) {
		t.Fatalf("unexpected host admin storage: %s", raw)
	}
	if strings.Contains(string(raw), `"disabled":true`) {
		t.Fatalf("work should not be suspended after forbidden status change: %s", raw)
	}
}

func TestStorageWSBroadcastsScoped(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	defClient := loginClient(t, ts.URL, "default-pass")
	workClient := loginClient(t, ts.URL, "work-pass")

	// Own-space policy updates broadcast only to the caller's space.
	defWS1 := dialWSTest(t, defClient, ts.URL)
	workWS1 := dialWSTest(t, workClient, ts.URL)
	status, raw := doJSONRequest(t, workClient, http.MethodPatch, ts.URL+"/api/storage/policy", map[string]any{"fileRetentionDays": 90})
	if status != http.StatusOK {
		t.Fatalf("work own policy update status=%d body=%s", status, raw)
	}
	env := readWSEvent(t, workWS1, 2*time.Second)
	if env.Event != "policy:changed" || !strings.Contains(string(env.Data), `"fileRetentionDays":90`) {
		t.Fatalf("work ws expected policy:changed 90, got %+v", env)
	}
	expectNoWSEvent(t, defWS1, 300*time.Millisecond)
	expectNoWSEvent(t, workWS1, 300*time.Millisecond)

	// Admin policy patch for another space broadcasts only to that space.
	defWS3 := dialWSTest(t, defClient, ts.URL)
	workWS3 := dialWSTest(t, workClient, ts.URL)
	status, raw = doJSONRequest(t, defClient, http.MethodPatch, ts.URL+"/api/admin/spaces/work/policy", map[string]any{
		"fileRetentionDays": 14,
	})
	if status != http.StatusOK {
		t.Fatalf("patch work policy status=%d body=%s", status, raw)
	}
	workEnv := readWSEvent(t, workWS3, 2*time.Second)
	if workEnv.Event != "policy:changed" || !strings.Contains(string(workEnv.Data), `"fileRetentionDays":14`) {
		t.Fatalf("work ws expected policy:changed 14, got %+v", workEnv)
	}
	expectNoWSEvent(t, defWS3, 300*time.Millisecond)

	// Purge in work emits cleanup and storage events only to work.
	past := time.Now().UnixMilli()
	seed := &store.Message{
		Type:      "file",
		FileName:  "purge.bin",
		FilePath:  "work/purge.bin",
		FileSize:  42,
		CreatedAt: past,
		ExpiresAt: &past,
		Attachments: []store.Attachment{
			{FileName: "purge.bin", FilePath: "work/purge.bin", FileSize: 42, MimeType: "application/octet-stream"},
		},
	}
	if err := st.ForSpace("work").CreateMessage(seed); err != nil {
		t.Fatalf("seed work purge item: %v", err)
	}
	defWS4 := dialWSTest(t, defClient, ts.URL)
	workWS4 := dialWSTest(t, workClient, ts.URL)
	status, raw = doJSONRequest(t, workClient, http.MethodDelete, ts.URL+"/api/storage/expirable", nil)
	if status != http.StatusOK {
		t.Fatalf("work purge status=%d body=%s", status, raw)
	}
	cleaned := readWSEvent(t, workWS4, 2*time.Second)
	if cleaned.Event != "messages:cleaned" {
		t.Fatalf("work ws expected messages:cleaned, got %+v", cleaned)
	}
	storageEnv := readWSEvent(t, workWS4, 2*time.Second)
	if storageEnv.Event != "storage:changed" {
		t.Fatalf("work ws expected storage:changed, got %+v", storageEnv)
	}
	expectNoWSEvent(t, defWS4, 300*time.Millisecond)
}

func TestConfigStorageQuotaAndPerSpaceOverrides(t *testing.T) {
	t.Setenv("TOOKO_PASSWORD", "default-pass")
	t.Setenv("TOOKO_API_TOKEN", "")
	t.Setenv("TOOKO_FILE_RETENTION_DAYS", "7")
	t.Setenv("TOOKO_MAX_STORAGE_MB", "2048")
	t.Setenv("TOOKO_SPACES", `[{"id":"work","password":"work-pass","fileRetentionDays":30,"maxStorageMB":512}]`)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load config with policy overrides: %v", err)
	}
	if cfg.MaxStorageMB != 2048 || !cfg.MultiSpace || len(cfg.Spaces) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if days, maxMB, ok := cfg.BaseSpacePolicy("work"); !ok || days != 30 || maxMB != 512 {
		t.Fatalf("work BaseSpacePolicy = %d/%d/%v, want 30/512/true", days, maxMB, ok)
	}
	if days, maxMB, ok := cfg.BaseSpacePolicy(config.DefaultSpaceID); !ok || days != 7 || maxMB != 2048 {
		t.Fatalf("default BaseSpacePolicy = %d/%d/%v, want 7/2048/true", days, maxMB, ok)
	}
	if days, maxMB, ok := cfg.BaseSpacePolicy("missing"); ok || days != 7 || maxMB != 2048 {
		t.Fatalf("unknown BaseSpacePolicy = %d/%d/%v, want 7/2048/false", days, maxMB, ok)
	}

	for _, raw := range []string{
		`[{"id":"work","password":"work-pass","fileRetentionDays":-1}]`,
		`[{"id":"work","password":"work-pass","fileRetentionDays":36501}]`,
		`[{"id":"work","password":"work-pass","maxStorageMB":-1}]`,
	} {
		t.Setenv("TOOKO_SPACES", raw)
		if _, err := config.Load(); err == nil {
			t.Fatalf("expected invalid override to be rejected: %s", raw)
		}
	}
}

type testAuthStatusResponse struct {
	Authenticated bool   `json:"authenticated"`
	SpaceID       string `json:"spaceId"`
	MultiSpace    bool   `json:"multiSpace"`
	IsAdmin       bool   `json:"isAdmin"`
	CanInvite     bool   `json:"canInvite"`
}

type testInviteCreateResponse struct {
	ID                int64  `json:"id"`
	Path              string `json:"path"`
	SuggestedSpaceID  string `json:"suggestedSpaceId"`
	FileRetentionDays int    `json:"fileRetentionDays"`
	ExpiresAt         int64  `json:"expiresAt"`
}

type testJoinSubmitResult struct {
	Status int
	Header http.Header
	Body   string
	Err    error
}

func newNoRedirectJarClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func submitJoinFormRaw(client *http.Client, baseURL, path, spaceID, password, confirmPassword, origin string) (int, http.Header, string, error) {
	form := url.Values{
		"spaceId":         {spaceID},
		"password":        {password},
		"confirmPassword": {confirmPassword},
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(resp.Body)
	if client.Jar != nil {
		client.Jar.SetCookies(req.URL, resp.Cookies())
	}
	return resp.StatusCode, resp.Header.Clone(), string(raw), readErr
}

func submitJoinForm(t *testing.T, client *http.Client, baseURL, path, spaceID, password, confirmPassword string) (int, http.Header, string) {
	t.Helper()
	status, headers, body, err := submitJoinFormRaw(client, baseURL, path, spaceID, password, confirmPassword, baseURL)
	if err != nil {
		t.Fatalf("submit join form: %v", err)
	}
	return status, headers, body
}

func fetchTestAuthStatus(t *testing.T, client *http.Client, baseURL string) testAuthStatusResponse {
	t.Helper()
	resp, err := client.Get(baseURL + "/api/auth/status")
	if err != nil {
		t.Fatalf("auth status request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("auth status status=%d body=%s", resp.StatusCode, raw)
	}
	var out testAuthStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode auth status: %v", err)
	}
	return out
}

func createTestInvite(t *testing.T, admin *http.Client, baseURL, suggested string, retentionDays, ttlHours int) testInviteCreateResponse {
	t.Helper()
	status, raw := doJSONRequest(t, admin, http.MethodPost, baseURL+"/api/admin/invites", map[string]any{
		"suggestedSpaceId":  suggested,
		"fileRetentionDays": retentionDays,
		"ttlHours":          ttlHours,
	})
	if status != http.StatusCreated {
		t.Fatalf("create invite status=%d body=%s", status, raw)
	}
	var out testInviteCreateResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode invite response: %v", err)
	}
	if out.ID <= 0 || !strings.HasPrefix(out.Path, "/join/") {
		t.Fatalf("unexpected invite response: %+v", out)
	}
	return out
}

func fetchTestInvites(t *testing.T, admin *http.Client, baseURL string) []store.SpaceInvite {
	t.Helper()
	status, raw := doJSONRequest(t, admin, http.MethodGet, baseURL+"/api/admin/invites", nil)
	if status != http.StatusOK {
		t.Fatalf("list invites status=%d body=%s", status, raw)
	}
	var out struct {
		Invites []store.SpaceInvite `json:"invites"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode invite list: %v", err)
	}
	return out.Invites
}

func fetchTestMessages(t *testing.T, client *http.Client, baseURL string) []store.Message {
	t.Helper()
	status, raw := doJSONRequest(t, client, http.MethodGet, baseURL+"/api/messages?limit=50", nil)
	if status != http.StatusOK {
		t.Fatalf("list messages status=%d body=%s", status, raw)
	}
	var out struct {
		Messages []store.Message `json:"messages"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode message list: %v", err)
	}
	return out.Messages
}

func newInviteTestConfig(t *testing.T, password string, retentionDays int) config.Config {
	t.Helper()
	return config.Config{
		Port:              "0",
		DataDir:           t.TempDir(),
		Password:          password,
		Spaces:            []config.SpaceConfig{{ID: config.DefaultSpaceID, Password: password}},
		FileRetentionDays: retentionDays,
		MaxUploadMB:       10,
		SessionDays:       0,
		TrustProxy:        true,
	}
}

func TestDynamicInviteEndToEndIsolationAndRestart(t *testing.T) {
	const (
		adminPassword  = "admin-pass-123"
		friendPassword = "friend-pass-123"
	)
	cfg := newInviteTestConfig(t, adminPassword, 7)
	ts, _, st, am, _ := newTestEnvWithAuth(t, cfg)
	admin := loginClient(t, ts.URL, adminPassword)

	initialStatus := fetchTestAuthStatus(t, admin, ts.URL)
	if !initialStatus.Authenticated || !initialStatus.IsAdmin || !initialStatus.CanInvite || initialStatus.MultiSpace {
		t.Fatalf("unexpected initial admin status: %+v", initialStatus)
	}
	if am.MultiSpace() {
		t.Fatal("single env space should not start in multi-space mode")
	}

	inv := createTestInvite(t, admin, ts.URL, "friends", 30, 24)
	if inv.SuggestedSpaceID != "friends" || inv.FileRetentionDays != 30 || inv.ExpiresAt <= time.Now().UnixMilli() {
		t.Fatalf("unexpected invite: %+v", inv)
	}

	joinReq, err := http.NewRequest(http.MethodGet, ts.URL+inv.Path, nil)
	if err != nil {
		t.Fatalf("build join page request: %v", err)
	}
	joinReq.Header.Set("Accept-Language", "zh-CN")
	joinResp, err := (&http.Client{}).Do(joinReq)
	if err != nil {
		t.Fatalf("get join page: %v", err)
	}
	joinBody, _ := io.ReadAll(joinResp.Body)
	joinResp.Body.Close()
	if joinResp.StatusCode != http.StatusOK {
		t.Fatalf("join page status=%d body=%s", joinResp.StatusCode, joinBody)
	}
	if joinResp.Header.Get("Cache-Control") != "no-store" ||
		joinResp.Header.Get("Referrer-Policy") != "no-referrer" ||
		joinResp.Header.Get("X-Robots-Tag") != "noindex, nofollow" ||
		joinResp.Header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; form-action 'self'; frame-ancestors 'none'" {
		t.Fatalf("unexpected join security headers: %+v", joinResp.Header)
	}
	for _, want := range []string{`name="spaceId"`, `value="friends"`, `name="password"`, `name="confirmPassword"`, "30"} {
		if !strings.Contains(string(joinBody), want) {
			t.Fatalf("join form missing %q: %s", want, joinBody)
		}
	}

	friend := newNoRedirectJarClient()
	status, headers, body := submitJoinForm(t, friend, ts.URL, inv.Path, "friends", friendPassword, friendPassword)
	if status != http.StatusSeeOther || headers.Get("Location") != "/" {
		t.Fatalf("join submit status=%d location=%q body=%s", status, headers.Get("Location"), body)
	}
	if !am.MultiSpace() {
		t.Fatal("dynamic space should activate multi-space mode immediately")
	}

	friendStatus := fetchTestAuthStatus(t, friend, ts.URL)
	if !friendStatus.Authenticated || !friendStatus.MultiSpace || friendStatus.SpaceID != "friends" ||
		friendStatus.IsAdmin || friendStatus.CanInvite {
		t.Fatalf("unexpected friend status: %+v", friendStatus)
	}
	adminStatus := fetchTestAuthStatus(t, admin, ts.URL)
	if !adminStatus.Authenticated || !adminStatus.MultiSpace || !adminStatus.CanInvite || !adminStatus.IsAdmin {
		t.Fatalf("unexpected admin status after join: %+v", adminStatus)
	}

	if status, _ := postTextMessage(t, admin, ts.URL, "admin-only", "dyn-admin-1"); status != http.StatusCreated {
		t.Fatalf("create admin message status=%d", status)
	}
	if status, _ := postTextMessage(t, friend, ts.URL, "friend-only", "dyn-friend-1"); status != http.StatusCreated {
		t.Fatalf("create friend message status=%d", status)
	}
	adminMessages := fetchTestMessages(t, admin, ts.URL)
	friendMessages := fetchTestMessages(t, friend, ts.URL)
	if len(adminMessages) != 1 || adminMessages[0].Content != "admin-only" {
		t.Fatalf("default space isolation failed: %+v", adminMessages)
	}
	if len(friendMessages) != 1 || friendMessages[0].Content != "friend-only" {
		t.Fatalf("dynamic space isolation failed: %+v", friendMessages)
	}

	usedResp, err := (&http.Client{}).Get(ts.URL + inv.Path)
	if err != nil {
		t.Fatalf("get used invite page: %v", err)
	}
	usedBody, _ := io.ReadAll(usedResp.Body)
	usedResp.Body.Close()
	if usedResp.StatusCode != http.StatusGone ||
		!strings.Contains(string(usedBody), "邀请链接已失效或已被使用") ||
		!strings.Contains(string(usedBody), "This invite link has expired or was already used") {
		t.Fatalf("used invite page status=%d body=%s", usedResp.StatusCode, usedBody)
	}

	if status, raw := doJSONRequest(t, friend, http.MethodPost, ts.URL+"/api/auth/logout", nil); status != http.StatusOK {
		t.Fatalf("friend logout status=%d body=%s", status, raw)
	}
	loginResp := loginWithPassword(t, friend, ts.URL, friendPassword)
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("friend relogin status=%d", loginResp.StatusCode)
	}
	if reloginStatus := fetchTestAuthStatus(t, friend, ts.URL); reloginStatus.SpaceID != "friends" {
		t.Fatalf("friend relogin landed in wrong space: %+v", reloginStatus)
	}

	ts.Close()
	if err := st.Close(); err != nil {
		t.Fatalf("close store before restart: %v", err)
	}
	ts2, _, _, am2, _ := newTestEnvWithAuth(t, cfg)
	if !am2.MultiSpace() {
		t.Fatal("dynamic spaces should remain active after restart")
	}
	restartedFriend := loginClient(t, ts2.URL, friendPassword)
	restartStatus := fetchTestAuthStatus(t, restartedFriend, ts2.URL)
	if restartStatus.SpaceID != "friends" || !restartStatus.MultiSpace {
		t.Fatalf("restart login status: %+v", restartStatus)
	}
	restartedMessages := fetchTestMessages(t, restartedFriend, ts2.URL)
	if len(restartedMessages) != 1 || restartedMessages[0].Content != "friend-only" {
		t.Fatalf("restart lost dynamic space data: %+v", restartedMessages)
	}
}

func TestJoinInviteConcurrentSingleUseAndDuplicatePassword(t *testing.T) {
	const (
		adminPassword = "admin-pass-123"
		racePassword  = "race-pass-123"
		dupPassword   = "dup-space-pass-1"
	)
	cfg := newInviteTestConfig(t, adminPassword, 7)
	ts, _, st, am, _ := newTestEnvWithAuth(t, cfg)
	admin := loginClient(t, ts.URL, adminPassword)

	raceInvite := createTestInvite(t, admin, ts.URL, "race-space", 7, 24)
	results := make(chan testJoinSubmitResult, 2)
	for i := 0; i < 2; i++ {
		client := newNoRedirectJarClient()
		go func() {
			status, headers, body, err := submitJoinFormRaw(
				client, ts.URL, raceInvite.Path, "race-space", racePassword, racePassword, ts.URL,
			)
			results <- testJoinSubmitResult{Status: status, Header: headers, Body: body, Err: err}
		}()
	}

	successes := 0
	unavailable := 0
	for i := 0; i < 2; i++ {
		result := <-results
		if result.Err != nil {
			t.Fatalf("concurrent join request failed: %v", result.Err)
		}
		switch result.Status {
		case http.StatusSeeOther:
			successes++
			if result.Header.Get("Location") != "/" {
				t.Fatalf("successful join redirected to %q", result.Header.Get("Location"))
			}
		case http.StatusGone:
			unavailable++
		default:
			t.Fatalf("concurrent join returned status=%d body=%s", result.Status, result.Body)
		}
	}
	if successes != 1 || unavailable != 1 {
		t.Fatalf("concurrent join should have one 303 and one 410: successes=%d unavailable=%d", successes, unavailable)
	}
	if spaces, err := st.ListDynamicSpaces(); err != nil || len(spaces) != 1 || spaces[0].SpaceID != "race-space" {
		t.Fatalf("concurrent join created unexpected spaces: spaces=%+v err=%v", spaces, err)
	}
	if invites := fetchTestInvites(t, admin, ts.URL); len(invites) != 0 {
		t.Fatalf("consumed invite should not remain active: %+v", invites)
	}
	if !am.MultiSpace() {
		t.Fatal("dynamic space should turn on multi-space mode")
	}

	defaultDuplicateInvite := createTestInvite(t, admin, ts.URL, "dup-space", 7, 24)
	dupClient := newNoRedirectJarClient()
	status, _, body := submitJoinForm(t, dupClient, ts.URL, defaultDuplicateInvite.Path, "dup-space", adminPassword, adminPassword)
	if status != http.StatusBadRequest || !strings.Contains(body, "该密码不可用，请更换一个更强的密码") {
		t.Fatalf("default password duplicate status=%d body=%s", status, body)
	}
	if strings.Contains(body, adminPassword) {
		t.Fatalf("duplicate-password error leaked the password: %s", body)
	}
	invites := fetchTestInvites(t, admin, ts.URL)
	if len(invites) != 1 || invites[0].ID != defaultDuplicateInvite.ID {
		t.Fatalf("duplicate-password attempt consumed invite: %+v", invites)
	}
	status, _, body = submitJoinForm(t, dupClient, ts.URL, defaultDuplicateInvite.Path, "dup-space", dupPassword, dupPassword)
	if status != http.StatusSeeOther {
		t.Fatalf("reuse invite after duplicate-password rejection status=%d body=%s", status, body)
	}

	dynamicDuplicateInvite := createTestInvite(t, admin, ts.URL, "other-space", 7, 24)
	otherClient := newNoRedirectJarClient()
	status, _, body = submitJoinForm(t, otherClient, ts.URL, dynamicDuplicateInvite.Path, "other-space", dupPassword, dupPassword)
	if status != http.StatusBadRequest || !strings.Contains(body, "该密码不可用，请更换一个更强的密码") {
		t.Fatalf("dynamic password duplicate status=%d body=%s", status, body)
	}
	invites = fetchTestInvites(t, admin, ts.URL)
	if len(invites) != 1 || invites[0].ID != dynamicDuplicateInvite.ID {
		t.Fatalf("dynamic duplicate-password attempt consumed invite: %+v", invites)
	}
	if spaces, err := st.ListDynamicSpaces(); err != nil || len(spaces) != 2 {
		t.Fatalf("duplicate-password attempts created a space: spaces=%+v err=%v", spaces, err)
	}
}

func TestDynamicSpaceSuspensionInvalidatesSessionsWSAndShares(t *testing.T) {
	const (
		adminPassword = "admin-pass-123"
		teamPassword  = "team-pass-123"
	)
	cfg := newInviteTestConfig(t, adminPassword, 7)
	ts, _, _, am, _ := newTestEnvWithAuth(t, cfg)
	admin := loginClient(t, ts.URL, adminPassword)

	inv := createTestInvite(t, admin, ts.URL, "team", 7, 24)
	friend := newNoRedirectJarClient()
	status, _, body := submitJoinForm(t, friend, ts.URL, inv.Path, "team", teamPassword, teamPassword)
	if status != http.StatusSeeOther {
		t.Fatalf("create dynamic team status=%d body=%s", status, body)
	}

	status, uploaded := postUploadMessage(t, friend, ts.URL, "secret.txt", "secret-data", "suspend-upload-1")
	if status != http.StatusCreated || len(uploaded) != 1 {
		t.Fatalf("upload team attachment status=%d messages=%+v", status, uploaded)
	}
	status, raw := doJSONRequest(t, friend, http.MethodPost,
		fmt.Sprintf("%s/api/messages/%d/share", ts.URL, uploaded[0].ID),
		map[string]any{"ttlMinutes": 10},
	)
	if status != http.StatusCreated {
		t.Fatalf("create team share status=%d body=%s", status, raw)
	}
	var shareResp struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &shareResp); err != nil || shareResp.URL == "" {
		t.Fatalf("decode share response: url=%q err=%v raw=%s", shareResp.URL, err, raw)
	}

	getPublicShare := func() int {
		t.Helper()
		resp, err := (&http.Client{}).Get(ts.URL + shareResp.URL)
		if err != nil {
			t.Fatalf("get public share: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := getPublicShare(); got != http.StatusOK {
		t.Fatalf("active dynamic share status=%d", got)
	}

	friendWS := dialWSTest(t, friend, ts.URL)
	status, raw = doJSONRequest(t, admin, http.MethodPatch, ts.URL+"/api/admin/spaces/team/status", map[string]any{"disabled": true})
	if status != http.StatusOK {
		t.Fatalf("suspend team status=%d body=%s", status, raw)
	}
	var suspendResp struct {
		SpaceID  string `json:"spaceId"`
		Disabled bool   `json:"disabled"`
	}
	if err := json.Unmarshal(raw, &suspendResp); err != nil || suspendResp.SpaceID != "team" || !suspendResp.Disabled {
		t.Fatalf("decode suspend response: resp=%+v err=%v raw=%s", suspendResp, err, raw)
	}
	if !am.IsSpaceDisabled("team") {
		t.Fatal("auth manager did not apply dynamic space suspension")
	}

	if status, raw := doJSONRequest(t, friend, http.MethodGet, ts.URL+"/api/messages", nil); status != http.StatusUnauthorized {
		t.Fatalf("suspended space cookie should return 401: status=%d body=%s", status, raw)
	}
	_ = friendWS.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := friendWS.ReadMessage(); err == nil {
		t.Fatal("suspending a space should disconnect its websocket")
	}
	if got := getPublicShare(); got != http.StatusGone {
		t.Fatalf("suspended dynamic share status=%d, want 410", got)
	}

	status, raw = doJSONRequest(t, admin, http.MethodGet, ts.URL+"/api/admin/storage", nil)
	if status != http.StatusOK {
		t.Fatalf("admin storage status=%d body=%s", status, raw)
	}
	var storageResp struct {
		Spaces []struct {
			SpaceID  string `json:"spaceId"`
			Source   string `json:"source"`
			Disabled bool   `json:"disabled"`
		} `json:"spaces"`
	}
	if err := json.Unmarshal(raw, &storageResp); err != nil {
		t.Fatalf("decode admin storage: %v", err)
	}
	foundTeam := false
	for _, space := range storageResp.Spaces {
		if space.SpaceID == "team" {
			foundTeam = true
			if space.Source != "dynamic" || !space.Disabled {
				t.Fatalf("admin storage team entry: %+v", space)
			}
		}
	}
	if !foundTeam {
		t.Fatalf("admin storage omitted dynamic space: %+v", storageResp.Spaces)
	}

	blockedLogin := newJarClient()
	blockedResp := loginWithPassword(t, blockedLogin, ts.URL, teamPassword)
	blockedResp.Body.Close()
	if blockedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled space login status=%d, want 401", blockedResp.StatusCode)
	}

	status, raw = doJSONRequest(t, admin, http.MethodPatch, ts.URL+"/api/admin/spaces/team/status", map[string]any{"disabled": false})
	if status != http.StatusOK {
		t.Fatalf("re-enable team status=%d body=%s", status, raw)
	}
	if am.IsSpaceDisabled("team") {
		t.Fatal("auth manager still marks team disabled after re-enable")
	}
	if status, raw := doJSONRequest(t, friend, http.MethodGet, ts.URL+"/api/messages", nil); status != http.StatusUnauthorized {
		t.Fatalf("pre-suspension cookie must stay invalid after re-enable: status=%d body=%s", status, raw)
	}

	fresh := loginClient(t, ts.URL, teamPassword)
	if freshStatus := fetchTestAuthStatus(t, fresh, ts.URL); freshStatus.SpaceID != "team" {
		t.Fatalf("fresh login after re-enable status: %+v", freshStatus)
	}
	if got := getPublicShare(); got != http.StatusOK {
		t.Fatalf("re-enabled dynamic share status=%d, want 200", got)
	}
}

func patchMessageExpiryForTest(t *testing.T, client *http.Client, baseURL string, id int64, payload map[string]any) (int, store.Message, string) {
	t.Helper()
	status, raw := doJSONRequest(t, client, http.MethodPatch, fmt.Sprintf("%s/api/messages/%d/expiry", baseURL, id), payload)
	var msg store.Message
	if status == http.StatusOK {
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("decode expiry response: %v body=%s", err, raw)
		}
	}
	return status, msg, string(raw)
}

func TestReversibleExpiryResetAndSetDays(t *testing.T) {
	const adminPassword = "admin-pass-123"
	ts, _, _, _ := newTestEnv(t, adminPassword, "", 7)
	admin := loginClient(t, ts.URL, adminPassword)

	status, uploaded := postUploadMessage(t, admin, ts.URL, "expiry.bin", "payload", "expiry-upload-1")
	if status != http.StatusCreated || len(uploaded) != 1 || uploaded[0].ExpiresAt == nil {
		t.Fatalf("upload expiring attachment status=%d messages=%+v", status, uploaded)
	}
	msgID := uploaded[0].ID

	status, updated, raw := patchMessageExpiryForTest(t, admin, ts.URL, msgID, map[string]any{"permanent": true})
	if status != http.StatusOK || updated.ExpiresAt != nil {
		t.Fatalf("set permanent status=%d msg=%+v raw=%s", status, updated, raw)
	}

	beforeReset := time.Now().UnixMilli()
	status, updated, raw = patchMessageExpiryForTest(t, admin, ts.URL, msgID, map[string]any{"reset": true})
	afterReset := time.Now().UnixMilli()
	if status != http.StatusOK || updated.ExpiresAt == nil {
		t.Fatalf("reset permanent item status=%d msg=%+v raw=%s", status, updated, raw)
	}
	if *updated.ExpiresAt < beforeReset+7*86400000-2000 || *updated.ExpiresAt > afterReset+7*86400000+2000 {
		t.Fatalf("admin reset expiry %d is not near now+7d (%d..%d)", *updated.ExpiresAt, beforeReset+7*86400000, afterReset+7*86400000)
	}

	beforeSet := time.Now().UnixMilli()
	status, updated, raw = patchMessageExpiryForTest(t, admin, ts.URL, msgID, map[string]any{"setDays": 30})
	afterSet := time.Now().UnixMilli()
	if status != http.StatusOK || updated.ExpiresAt == nil {
		t.Fatalf("setDays=30 status=%d msg=%+v raw=%s", status, updated, raw)
	}
	if *updated.ExpiresAt < beforeSet+30*86400000-2000 || *updated.ExpiresAt > afterSet+30*86400000+2000 {
		t.Fatalf("setDays expiry %d is not near now+30d", *updated.ExpiresAt)
	}

	status, updated, raw = patchMessageExpiryForTest(t, admin, ts.URL, msgID, map[string]any{"setDays": 0})
	if status != http.StatusOK || updated.ExpiresAt != nil {
		t.Fatalf("setDays=0 status=%d msg=%+v raw=%s", status, updated, raw)
	}
	for _, days := range []int{-1, 3651} {
		status, _, raw = patchMessageExpiryForTest(t, admin, ts.URL, msgID, map[string]any{"setDays": days})
		if status != http.StatusBadRequest {
			t.Fatalf("setDays=%d status=%d body=%s", days, status, raw)
		}
	}

	t.Run("admin fallback when default space is permanent", func(t *testing.T) {
		tsPerm, _, _, _ := newTestEnv(t, "admin-perm-pass", "", 0)
		adminPerm := loginClient(t, tsPerm.URL, "admin-perm-pass")
		status, messages := postUploadMessage(t, adminPerm, tsPerm.URL, "perm.bin", "payload", "expiry-perm-upload")
		if status != http.StatusCreated || len(messages) != 1 || messages[0].ExpiresAt != nil {
			t.Fatalf("upload in permanent space status=%d messages=%+v", status, messages)
		}
		before := time.Now().UnixMilli()
		status, updated, raw := patchMessageExpiryForTest(t, adminPerm, tsPerm.URL, messages[0].ID, map[string]any{"reset": true})
		after := time.Now().UnixMilli()
		if status != http.StatusOK || updated.ExpiresAt == nil {
			t.Fatalf("admin reset in permanent space status=%d msg=%+v raw=%s", status, updated, raw)
		}
		if *updated.ExpiresAt < before+7*86400000-2000 || *updated.ExpiresAt > after+7*86400000+2000 {
			t.Fatalf("permanent-space admin reset expiry %d is not near now+7d", *updated.ExpiresAt)
		}
	})

	t.Run("non-admin reset in finite and permanent spaces", func(t *testing.T) {
		spaces := []config.SpaceConfig{
			{ID: config.DefaultSpaceID, Password: "default-pass"},
			{ID: "work", Password: "work-pass"},
		}
		ts2, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
		work := loginClient(t, ts2.URL, "work-pass")

		status, messages := postUploadMessage(t, work, ts2.URL, "work.bin", "payload", "expiry-work-upload")
		if status != http.StatusCreated || len(messages) != 1 || messages[0].ExpiresAt == nil {
			t.Fatalf("upload work attachment status=%d messages=%+v", status, messages)
		}
		workMsgID := messages[0].ID
		soon := time.Now().UnixMilli() + 2*86400000
		if updated, err := st.ForSpace("work").UpdateMessageExpiry(workMsgID, &soon, time.Now().UnixMilli()); err != nil || updated == nil {
			t.Fatalf("seed earlier work expiry: updated=%+v err=%v", updated, err)
		}

		status, updated, raw := patchMessageExpiryForTest(t, work, ts2.URL, workMsgID, map[string]any{"extendDays": 2})
		if status != http.StatusOK || updated.ExpiresAt == nil || *updated.ExpiresAt <= soon {
			t.Fatalf("non-admin extend before reset status=%d msg=%+v raw=%s", status, updated, raw)
		}
		before := time.Now().UnixMilli()
		status, updated, raw = patchMessageExpiryForTest(t, work, ts2.URL, workMsgID, map[string]any{"reset": true})
		after := time.Now().UnixMilli()
		if status != http.StatusOK || updated.ExpiresAt == nil {
			t.Fatalf("non-admin reset status=%d msg=%+v raw=%s", status, updated, raw)
		}
		if *updated.ExpiresAt < before+7*86400000-2000 || *updated.ExpiresAt > after+7*86400000+2000 {
			t.Fatalf("non-admin reset expiry %d is not near now+7d", *updated.ExpiresAt)
		}

		beforeSet := time.Now().UnixMilli()
		status, updated, raw = patchMessageExpiryForTest(t, work, ts2.URL, workMsgID, map[string]any{"setDays": 10})
		afterSet := time.Now().UnixMilli()
		if status != http.StatusOK || updated.ExpiresAt == nil ||
			*updated.ExpiresAt < beforeSet+10*86400000-2000 ||
			*updated.ExpiresAt > afterSet+10*86400000+2000 {
			t.Fatalf("non-admin setDays status=%d msg=%+v raw=%s", status, updated, raw)
		}

		status, rawBytes := doJSONRequest(t, work, http.MethodPatch, ts2.URL+"/api/storage/policy", map[string]any{
			"fileRetentionDays": 0,
		})
		raw = string(rawBytes)
		if status != http.StatusOK {
			t.Fatalf("set work policy permanent status=%d body=%s", status, raw)
		}
		status, updated, raw = patchMessageExpiryForTest(t, work, ts2.URL, workMsgID, map[string]any{"permanent": true})
		if status != http.StatusOK || updated.ExpiresAt != nil {
			t.Fatalf("non-admin permanent in permanent space status=%d msg=%+v raw=%s", status, updated, raw)
		}
		before = time.Now().UnixMilli()
		status, updated, raw = patchMessageExpiryForTest(t, work, ts2.URL, workMsgID, map[string]any{"reset": true})
		after = time.Now().UnixMilli()
		if status != http.StatusOK || updated.ExpiresAt == nil {
			t.Fatalf("non-admin reset in permanent space status=%d msg=%+v raw=%s", status, updated, raw)
		}
		if *updated.ExpiresAt < before+7*86400000-2000 || *updated.ExpiresAt > after+7*86400000+2000 {
			t.Fatalf("non-admin reset in permanent space expiry %d is not near now+7d", *updated.ExpiresAt)
		}
	})
}

func TestLoadDynamicSpacesRequiresDefaultPassword(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := time.Now().UnixMilli()
	tokenHash := sha256.Sum256([]byte("fail-closed-invite"))
	if _, err := st.CreateSpaceInvite(tokenHash[:], "seeded", 7, now, now+86400000); err != nil {
		t.Fatalf("create invite: %v", err)
	}
	hash := make([]byte, 32)
	salt := make([]byte, 16)
	for i := range hash {
		hash[i] = byte(i + 1)
	}
	for i := range salt {
		salt[i] = byte(i + 33)
	}
	if _, err := st.RedeemSpaceInvite(tokenHash[:], store.DynamicSpace{
		SpaceID:        "seeded",
		PasswordHash:   hash,
		PasswordSalt:   salt,
		PasswordIters:  auth.DynamicPBKDF2Iterations,
		PasswordAlgo:   "pbkdf2-sha256-v1",
		SessionVersion: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, now); err != nil {
		t.Fatalf("seed dynamic space: %v", err)
	}
	list, err := st.ListDynamicSpaces()
	if err != nil || len(list) != 1 {
		t.Fatalf("list dynamic spaces: spaces=%+v err=%v", list, err)
	}

	disabledAuth, err := auth.NewWithSpaces(dir, []config.SpaceConfig{{ID: config.DefaultSpaceID}}, 0, false)
	if err != nil {
		t.Fatalf("init auth without default password: %v", err)
	}
	if err := disabledAuth.LoadDynamicSpaces(list); err == nil || !strings.Contains(err.Error(), "TOOKO_PASSWORD is required") {
		t.Fatalf("dynamic spaces without TOOKO_PASSWORD should fail closed: %v", err)
	}

	enabledAuth, err := auth.NewWithSpaces(dir, []config.SpaceConfig{{
		ID:       config.DefaultSpaceID,
		Password: "admin-pass-123",
	}}, 0, false)
	if err != nil {
		t.Fatalf("init auth with default password: %v", err)
	}
	if err := enabledAuth.LoadDynamicSpaces(list); err != nil {
		t.Fatalf("load dynamic spaces with default password: %v", err)
	}
	if !enabledAuth.MultiSpace() || !enabledAuth.HasSpace("seeded") || !enabledAuth.IsDynamicSpace("seeded") {
		t.Fatalf("dynamic space was not activated: multi=%v has=%v dynamic=%v",
			enabledAuth.MultiSpace(), enabledAuth.HasSpace("seeded"), enabledAuth.IsDynamicSpace("seeded"))
	}
}

func TestReorderEndpointPersistsBroadcastsAndValidates(t *testing.T) {
	spaces := []config.SpaceConfig{
		{ID: config.DefaultSpaceID, Password: "default-pass"},
		{ID: "work", Password: "work-pass"},
	}
	ts, _, st, _ := newMultiSpaceTestEnv(t, spaces, 7)
	def := loginClient(t, ts.URL, "default-pass")
	work := loginClient(t, ts.URL, "work-pass")

	createText := func(client *http.Client, content string, isTodo bool) store.Message {
		t.Helper()
		status, raw := doJSONRequest(t, client, http.MethodPost, ts.URL+"/api/messages/text", map[string]any{
			"content": content,
			"isTodo":  isTodo,
		})
		if status != http.StatusCreated {
			t.Fatalf("create %q: status=%d body=%s", content, status, raw)
		}
		var msg store.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("decode created %q: %v body=%s", content, err, raw)
		}
		return msg
	}
	patchMessage := func(client *http.Client, id int64, payload map[string]any) store.Message {
		t.Helper()
		status, raw := doJSONRequest(t, client, http.MethodPatch, fmt.Sprintf("%s/api/messages/%d", ts.URL, id), payload)
		if status != http.StatusOK {
			t.Fatalf("patch %d: status=%d body=%s", id, status, raw)
		}
		var msg store.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("decode patched %d: %v body=%s", id, err, raw)
		}
		return msg
	}
	fetchList := func(client *http.Client, query string) ([]store.Message, int, bool) {
		t.Helper()
		status, raw := doJSONRequest(t, client, http.MethodGet, ts.URL+"/api/messages"+query, nil)
		if status != http.StatusOK {
			t.Fatalf("list %q: status=%d body=%s", query, status, raw)
		}
		var res struct {
			Messages    []store.Message `json:"messages"`
			PinnedCount int             `json:"pinnedCount"`
			HasMore     bool            `json:"hasMore"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("decode list %q: %v body=%s", query, err, raw)
		}
		return res.Messages, res.PinnedCount, res.HasMore
	}

	a := createText(def, "a", false)
	b := createText(def, "b", false)
	c := createText(def, "c", false)
	d := createText(def, "d", false)
	p1 := createText(def, "pinned-alpha", false)
	p2 := createText(def, "pinned-beta", false)
	tDone1 := createText(def, "pinned-done-1", true)
	tDone2 := createText(def, "pinned-done-2", true)
	workMsg := createText(work, "work-only", false)
	patchMessage(def, p1.ID, map[string]any{"pinned": true})
	patchMessage(def, p2.ID, map[string]any{"pinned": true})
	patchMessage(def, tDone1.ID, map[string]any{"pinned": true, "completed": true})
	patchMessage(def, tDone2.ID, map[string]any{"pinned": true, "completed": true})

	// Filter-specific pinned counts: only active pinned items matching type/q count.
	if msgs, pinnedCount, _ := fetchList(def, "?type=text&limit=50"); pinnedCount != 2 {
		t.Fatalf("text pinnedCount = %d, want 2; messages=%+v", pinnedCount, msgs)
	}
	if _, pinnedCount, _ := fetchList(def, "?q=pinned-alpha"); pinnedCount != 1 {
		t.Fatalf("q=pinned-alpha pinnedCount = %d, want 1", pinnedCount)
	}
	if _, pinnedCount, _ := fetchList(def, "?type=image"); pinnedCount != 0 {
		t.Fatalf("image pinnedCount = %d, want 0", pinnedCount)
	}
	if _, pinnedCount, _ := fetchList(def, "?type=todo"); pinnedCount != 0 {
		t.Fatalf("completed pinned todos must not count: pinnedCount = %d", pinnedCount)
	}

	// Reorder unpinned partition to oldest-first, then pinned partition.
	unpinnedOrder := []int64{a.ID, b.ID, c.ID, d.ID}
	if status, raw := doJSONRequest(t, def, http.MethodPatch, ts.URL+"/api/messages/reorder", map[string]any{"ids": unpinnedOrder}); status != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("reorder unpinned: status=%d body=%s", status, raw)
	}
	if status, raw := doJSONRequest(t, def, http.MethodPatch, ts.URL+"/api/messages/reorder", map[string]any{"ids": []int64{p1.ID, p2.ID}}); status != http.StatusOK {
		t.Fatalf("reorder pinned: status=%d body=%s", status, raw)
	}

	checkSequence := func() {
		t.Helper()
		msgs, pinnedCount, _ := fetchList(def, "?type=text&limit=50")
		if pinnedCount != 2 {
			t.Fatalf("pinnedCount = %d, want 2", pinnedCount)
		}
		var gotPinned, gotUnpinned []int64
		for _, msg := range msgs {
			if msg.Completed {
				continue
			}
			if msg.Pinned {
				gotPinned = append(gotPinned, msg.ID)
			} else {
				gotUnpinned = append(gotUnpinned, msg.ID)
			}
		}
		if len(gotPinned) != 2 || gotPinned[0] != p1.ID || gotPinned[1] != p2.ID {
			t.Fatalf("pinned sequence = %v, want [%d %d]", gotPinned, p1.ID, p2.ID)
		}
		if len(gotUnpinned) != 4 || gotUnpinned[0] != a.ID || gotUnpinned[1] != b.ID || gotUnpinned[2] != c.ID || gotUnpinned[3] != d.ID {
			t.Fatalf("unpinned sequence = %v, want [%d %d %d %d]", gotUnpinned, a.ID, b.ID, c.ID, d.ID)
		}
	}
	checkSequence()

	// Prove the reorder is stored in SQLite, not just returned transiently.
	storedA, err := st.ForSpace("default").GetMessage(a.ID)
	if err != nil || storedA == nil || storedA.SortOrder != d.SortOrder {
		t.Fatalf("stored sort_order for a: msg=%+v err=%v want %d", storedA, err, d.SortOrder)
	}
	storedD, err := st.ForSpace("default").GetMessage(d.ID)
	if err != nil || storedD == nil || storedD.SortOrder != a.SortOrder {
		t.Fatalf("stored sort_order for d: msg=%+v err=%v want %d", storedD, err, a.SortOrder)
	}

	// Realtime broadcast goes only to the same-space clients.
	defWS := dialWSTest(t, def, ts.URL)
	workWS := dialWSTest(t, work, ts.URL)
	reverseUnpinned := []int64{d.ID, c.ID, b.ID, a.ID}
	if status, raw := doJSONRequest(t, def, http.MethodPatch, ts.URL+"/api/messages/reorder", map[string]any{"ids": reverseUnpinned}); status != http.StatusOK {
		t.Fatalf("second reorder: status=%d body=%s", status, raw)
	}
	env := readWSEvent(t, defWS, 2*time.Second)
	if env.Event != "messages:reordered" {
		t.Fatalf("default ws event = %q, want messages:reordered", env.Event)
	}
	var payload struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		t.Fatalf("decode reorder ws payload: %v data=%s", err, env.Data)
	}
	if len(payload.IDs) != len(reverseUnpinned) {
		t.Fatalf("ws reorder ids = %v, want %v", payload.IDs, reverseUnpinned)
	}
	for i, id := range reverseUnpinned {
		if payload.IDs[i] != id {
			t.Fatalf("ws reorder ids[%d] = %d, want %d", i, payload.IDs[i], id)
		}
	}

	// Invalid payloads (including cross-space and mixed partitions) return 400.
	invalidCases := []struct {
		name    string
		payload map[string]any
	}{
		{name: "cross-space", payload: map[string]any{"ids": []int64{a.ID, workMsg.ID}}},
		{name: "single", payload: map[string]any{"ids": []int64{a.ID}}},
		{name: "duplicate", payload: map[string]any{"ids": []int64{a.ID, a.ID}}},
		{name: "mixed pinned", payload: map[string]any{"ids": []int64{p1.ID, a.ID}}},
		{name: "completed todos", payload: map[string]any{"ids": []int64{tDone1.ID, tDone2.ID}}},
	}
	for _, tc := range invalidCases {
		status, raw := doJSONRequest(t, def, http.MethodPatch, ts.URL+"/api/messages/reorder", tc.payload)
		if status != http.StatusBadRequest || !strings.Contains(string(raw), "无法调整排序") {
			t.Fatalf("%s: status=%d body=%s", tc.name, status, raw)
		}
	}
	malformedReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/messages/reorder", strings.NewReader(`{"ids":[1,`))
	malformedReq.Header.Set("Content-Type", "application/json")
	malformedResp, err := def.Do(malformedReq)
	if err != nil {
		t.Fatalf("malformed reorder request: %v", err)
	}
	malformedBody, _ := io.ReadAll(malformedResp.Body)
	malformedResp.Body.Close()
	if malformedResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(malformedBody), "无法调整排序") {
		t.Fatalf("malformed reorder: status=%d body=%s", malformedResp.StatusCode, malformedBody)
	}

	// Final persisted order after the valid reorder is newest-first again.
	msgs, pinnedCount, _ := fetchList(def, "?type=text&limit=50")
	if pinnedCount != 2 {
		t.Fatalf("final pinnedCount = %d, want 2", pinnedCount)
	}
	var finalUnpinned []int64
	for _, msg := range msgs {
		if !msg.Pinned && !msg.Completed {
			finalUnpinned = append(finalUnpinned, msg.ID)
		}
	}
	if len(finalUnpinned) != 4 || finalUnpinned[0] != d.ID || finalUnpinned[1] != c.ID || finalUnpinned[2] != b.ID || finalUnpinned[3] != a.ID {
		t.Fatalf("final unpinned order = %v, want [%d %d %d %d]", finalUnpinned, d.ID, c.ID, b.ID, a.ID)
	}

	// The other space must not have received any reorder broadcast.
	expectNoWSEvent(t, workWS, 300*time.Millisecond)
}

func TestLoginRateLimitUsesRightmostXFFAndRealIP(t *testing.T) {
	ts, _, _, _ := newTestEnv(t, "secret123", "", 7)
	client := &http.Client{}

	postLogin := func(headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/login", strings.NewReader(`{"password":"wrong-password"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("login request: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// Distinct forged leftmost XFF entries must not create separate buckets:
	// the rightmost proxy-appended peer IP is the identity.
	for i := 0; i < 10; i++ {
		status := postLogin(map[string]string{
			"X-Forwarded-For": fmt.Sprintf("198.51.100.%d, 203.0.113.9", i+1),
		})
		if status != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status=%d, want 401", i, status)
		}
	}
	if status := postLogin(map[string]string{
		"X-Forwarded-For": "192.0.2.200, 203.0.113.9",
	}); status != http.StatusTooManyRequests {
		t.Fatalf("forged leftmost XFF bypassed rate limit: status=%d, want 429", status)
	}

	// Spoofed X-Real-Ip must NOT bypass the rightmost X-Forwarded-For bucket.
	if status := postLogin(map[string]string{
		"X-Real-Ip":       "198.51.100.7",
		"X-Forwarded-For": "203.0.113.9",
	}); status != http.StatusTooManyRequests {
		t.Fatalf("spoofed X-Real-Ip bypassed XFF rate limit: status=%d, want 429", status)
	}

	// X-Real-Ip still works as fallback when X-Forwarded-For is absent.
	for i := 0; i < 10; i++ {
		status := postLogin(map[string]string{
			"X-Real-Ip": "198.51.100.7",
		})
		if status != http.StatusUnauthorized {
			t.Fatalf("X-Real-Ip fallback attempt %d: status=%d, want 401", i, status)
		}
	}
	if status := postLogin(map[string]string{
		"X-Real-Ip": "198.51.100.7",
	}); status != http.StatusTooManyRequests {
		t.Fatalf("X-Real-Ip fallback bucket not enforced: status=%d, want 429", status)
	}
	if status := postLogin(map[string]string{
		"X-Real-Ip": "198.51.100.8",
	}); status != http.StatusUnauthorized {
		t.Fatalf("new X-Real-Ip should not share exhausted bucket: status=%d, want 401", status)
	}
}

func TestSameOriginCSRFContentTypeAndSecurityHeaders(t *testing.T) {
	ts, _, st, _ := newTestEnv(t, "secret123", "", 7)
	parsed, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := parsed.Host
	anon := &http.Client{}

	doLogin := func(password, contentType string, headers map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/login", strings.NewReader(fmt.Sprintf(`{"password":%q}`, password)))
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := anon.Do(req)
		if err != nil {
			t.Fatalf("login request: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp
	}
	hasSessionCookie := func(resp *http.Response) bool {
		for _, c := range resp.Cookies() {
			if c.Name == "tooko_session" && c.Value != "" {
				return true
			}
		}
		return false
	}

	crossSiteCases := []struct {
		name    string
		origin  string
		headers map[string]string
	}{
		{name: "cross-site origin", origin: "https://evil.example"},
		{name: "cross-site fetch metadata", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{name: "same-site fetch metadata", headers: map[string]string{"Sec-Fetch-Site": "same-site"}},
		{name: "non-http scheme origin", origin: "null"},
	}
	for _, tc := range crossSiteCases {
		headers := map[string]string{}
		for k, v := range tc.headers {
			headers[k] = v
		}
		if tc.origin != "" {
			headers["Origin"] = tc.origin
		}
		resp := doLogin("secret123", "application/json", headers)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status=%d, want 403", tc.name, resp.StatusCode)
		}
		if hasSessionCookie(resp) {
			t.Fatalf("%s: session cookie was issued", tc.name)
		}
	}

	for _, contentType := range []string{"text/plain", "application/x-www-form-urlencoded"} {
		resp := doLogin("secret123", contentType, nil)
		if resp.StatusCode != http.StatusUnsupportedMediaType && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("login Content-Type %q: status=%d, want 400/415", contentType, resp.StatusCode)
		}
		if hasSessionCookie(resp) {
			t.Fatalf("login Content-Type %q: session cookie was issued", contentType)
		}
	}

	// CLI/no-Origin login passes; scheme-aware origin checks behind TLS proxy.
	if resp := doLogin("secret123", "application/json", nil); resp.StatusCode != http.StatusOK || !hasSessionCookie(resp) {
		t.Fatalf("CLI login: status=%d", resp.StatusCode)
	}
	if resp := doLogin("secret123", "application/json", map[string]string{
		"Origin":            "https://" + host,
		"X-Forwarded-Proto": "https",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("secure proxy login: status=%d, want 200", resp.StatusCode)
	}
	if resp := doLogin("secret123", "application/json", map[string]string{
		"Origin":            "http://" + host,
		"X-Forwarded-Proto": "https",
	}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("scheme-aware origin mismatch: status=%d, want 403", resp.StatusCode)
	}

	client := loginClient(t, ts.URL, "secret123")
	postText := func(content string, headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/messages/text", strings.NewReader(fmt.Sprintf(`{"content":%q}`, content)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("post text: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := postText("blocked", map[string]string{"Origin": "https://evil.example"}); status != http.StatusForbidden {
		t.Fatalf("cross-origin /api/messages/text status=%d, want 403", status)
	}
	if status := postText("blocked", map[string]string{"Sec-Fetch-Site": "cross-site"}); status != http.StatusForbidden {
		t.Fatalf("cross-site fetch metadata /api/messages/text status=%d, want 403", status)
	}
	if status := postText("same-origin", map[string]string{"Origin": ts.URL, "Sec-Fetch-Site": "same-origin"}); status != http.StatusCreated {
		t.Fatalf("same-origin /api/messages/text status=%d, want 201", status)
	}
	if status := postText("cli", nil); status != http.StatusCreated {
		t.Fatalf("CLI /api/messages/text status=%d, want 201", status)
	}

	badTypeReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/messages/text", strings.NewReader(`{"content":"bad-type"}`))
	badTypeReq.Header.Set("Content-Type", "text/plain")
	badTypeResp, err := client.Do(badTypeReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, badTypeResp.Body)
	_ = badTypeResp.Body.Close()
	if badTypeResp.StatusCode != http.StatusUnsupportedMediaType && badTypeResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("text/plain /api/messages/text status=%d, want 400/415", badTypeResp.StatusCode)
	}

	msgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected only 2 accepted messages, got %d: %+v", len(msgs), msgs)
	}

	crossLogoutReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/logout", nil)
	crossLogoutReq.Header.Set("Origin", "https://evil.example")
	crossLogoutResp, err := client.Do(crossLogoutReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, crossLogoutResp.Body)
	_ = crossLogoutResp.Body.Close()
	if crossLogoutResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin logout status=%d, want 403", crossLogoutResp.StatusCode)
	}

	secureLogoutReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/logout", nil)
	secureLogoutReq.Header.Set("X-Forwarded-Proto", "https")
	secureLogoutResp, err := client.Do(secureLogoutReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, secureLogoutResp.Body)
	_ = secureLogoutResp.Body.Close()
	if secureLogoutResp.StatusCode != http.StatusOK || secureLogoutResp.Header.Get("Clear-Site-Data") != `"cache"` {
		t.Fatalf("secure logout: status=%d clear-site-data=%q", secureLogoutResp.StatusCode, secureLogoutResp.Header.Get("Clear-Site-Data"))
	}

	healthResp, err := anon.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = healthResp.Body.Close()
	if healthResp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", healthResp.Header.Get("X-Frame-Options"))
	}
}

func TestUploadRemarkSizeLimitRejectsOversizedRemark(t *testing.T) {
	ts, _, st, dir := newTestEnv(t, "", "", 7)
	client := &http.Client{}

	status, res := postUploadParts(t, client, ts.URL, []uploadFilePart{
		{Name: "note.txt", Data: []byte("hello")},
	}, strings.Repeat("a", 64*1024+1), false, false, "remark-too-large")
	if status != http.StatusBadRequest || res.Code != "remark_too_large" || !strings.Contains(res.Error, "备注超过大小限制") {
		t.Fatalf("oversized remark: status=%d res=%+v", status, res)
	}
	msgs, _, err := st.ForSpace("default").ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(msgs) != 0 {
		t.Fatalf("oversized remark left messages: %+v err=%v", msgs, err)
	}
	if files := countFilesInDir(t, filepath.Join(dir, "files")); files != 0 {
		t.Fatalf("oversized remark left %d file(s) on disk", files)
	}

	exact := strings.Repeat("b", 64*1024)
	status, res = postUploadParts(t, client, ts.URL, []uploadFilePart{
		{Name: "note.txt", Data: []byte("hello")},
	}, exact, false, false, "remark-at-limit")
	if status != http.StatusCreated || len(res.Messages) != 1 || res.Messages[0].Content != exact {
		t.Fatalf("remark at limit: status=%d res=%+v", status, res)
	}
}

func postShareTarget(t *testing.T, client *http.Client, baseURL string, fields map[string]string, files []uploadFilePart) (int, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		fw, err := mw.CreateFormFile("files", file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(file.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/share", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

func TestWebShareTargetErrorRedirectsAndUTF8Truncation(t *testing.T) {
	noRedirect := newNoRedirectJarClient()

	tsAuth, _, stAuth, _ := newTestEnv(t, "secret123", "", 7)
	status, location := postShareTarget(t, noRedirect, tsAuth.URL, map[string]string{"text": "hello"}, nil)
	if status != http.StatusSeeOther || location != "/?share_error=unauthorized" {
		t.Fatalf("unauthorized share: status=%d location=%q", status, location)
	}

	loginResp := loginWithPassword(t, noRedirect, tsAuth.URL, "secret123")
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login for share test: status=%d", loginResp.StatusCode)
	}

	authFields := strings.Repeat("a", 128*1024-1) + "中"
	status, location = postShareTarget(t, noRedirect, tsAuth.URL, map[string]string{"text": authFields}, nil)
	if status != http.StatusSeeOther || location != "/" {
		t.Fatalf("truncated utf8 share: status=%d location=%q", status, location)
	}
	msgs, _, err := stAuth.ForSpace("default").ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("share target messages: %+v err=%v", msgs, err)
	}
	wantText := strings.Repeat("a", 128*1024-1)
	if msgs[0].Content != wantText || !utf8.ValidString(msgs[0].Content) {
		t.Fatalf("truncated share text len=%d valid=%v, want len=%d", len(msgs[0].Content), utf8.ValidString(msgs[0].Content), len(wantText))
	}

	badReq, _ := http.NewRequest(http.MethodPost, tsAuth.URL+"/share", strings.NewReader("garbage"))
	badReq.Header.Set("Content-Type", "multipart/form-data")
	badResp, err := noRedirect.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusSeeOther || badResp.Header.Get("Location") != "/?share_error=failed" {
		t.Fatalf("malformed share: status=%d location=%q", badResp.StatusCode, badResp.Header.Get("Location"))
	}

	// Quota pre-check and streaming budget rejection both redirect as quota_exceeded.
	quotaCfg := config.Config{
		Port: "0", DataDir: t.TempDir(), FileRetentionDays: 7,
		MaxUploadMB: 10, MaxStorageMB: 1, SessionDays: 0, TrustProxy: true,
	}
	tsQuota, _, stQuota, dirQuota := newTestEnvFromConfig(t, quotaCfg)
	shareNoRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	status, location = postShareTarget(t, shareNoRedirect, tsQuota.URL, nil, []uploadFilePart{
		{Name: "big.bin", Data: bytes.Repeat([]byte("x"), 2*1024*1024)},
	})
	if status != http.StatusSeeOther || location != "/?share_error=quota_exceeded" {
		t.Fatalf("quota share upload: status=%d location=%q", status, location)
	}
	if files := countFilesInDir(t, filepath.Join(dirQuota, "files")); files != 0 {
		t.Fatalf("quota share upload left %d file(s) on disk", files)
	}
	if msgs, _, err := stQuota.ForSpace("default").ListMessages(store.ListFilter{Limit: 10}); err != nil || len(msgs) != 0 {
		t.Fatalf("quota share upload left messages: %+v err=%v", msgs, err)
	}
	if err := stQuota.ForSpace("default").CreateMessage(&store.Message{
		Type: "file", FileName: "full.bin", FilePath: "2026-01/full.bin",
		FileSize: 1024 * 1024, CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	fullReq, _ := http.NewRequest(http.MethodPost, tsQuota.URL+"/share", strings.NewReader("not-multipart"))
	fullReq.Header.Set("Content-Type", "multipart/form-data")
	fullResp, err := shareNoRedirect.Do(fullReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, fullResp.Body)
	_ = fullResp.Body.Close()
	if fullResp.StatusCode != http.StatusSeeOther || fullResp.Header.Get("Location") != "/?share_error=quota_exceeded" {
		t.Fatalf("full quota share pre-check: status=%d location=%q", fullResp.StatusCode, fullResp.Header.Get("Location"))
	}

	// Oversized attachment maps to too_large.
	largeCfg := config.Config{
		Port: "0", DataDir: t.TempDir(), FileRetentionDays: 7,
		MaxUploadMB: 1, MaxBatchMB: 1, SessionDays: 0, TrustProxy: true,
	}
	tsLarge, _, _, _ := newTestEnvFromConfig(t, largeCfg)
	status, location = postShareTarget(t, shareNoRedirect, tsLarge.URL, nil, []uploadFilePart{
		{Name: "too-big.bin", Data: bytes.Repeat([]byte("y"), 2*1024*1024)},
	})
	if status != http.StatusSeeOther || location != "/?share_error=too_large" {
		t.Fatalf("oversized share attachment: status=%d location=%q", status, location)
	}
}

func buildTestV2SessionToken(t *testing.T, secret []byte, spaceID, password string, exp int64) string {
	t.Helper()
	keyMAC := hmac.New(sha256.New, secret)
	keyMAC.Write([]byte(fmt.Sprintf("tooko-session-v2:%d:%s:%d:%s", len(spaceID), spaceID, len(password), password)))
	signingKey := keyMAC.Sum(nil)
	expStr := fmt.Sprintf("%d", exp)
	sigMAC := hmac.New(sha256.New, signingKey)
	sigMAC.Write([]byte("v2:" + spaceID + ":" + expStr))
	return "v2." + spaceID + "." + expStr + "." + hex.EncodeToString(sigMAC.Sum(nil))
}

func TestWSSpaceGuardAndFiniteSessionExpiry(t *testing.T) {
	ts, _, _, dir := newTestEnv(t, "secret123", "", 7)
	parsed, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := loginClient(t, ts.URL, "secret123")
	jarCookie := ""
	for _, c := range client.Jar.Cookies(parsed) {
		if c.Name == "tooko_session" {
			jarCookie = c.Value
		}
	}
	if jarCookie == "" {
		t.Fatal("login did not issue tooko_session cookie")
	}

	dial := func(path, cookieValue string) (*websocket.Conn, *http.Response, error) {
		header := http.Header{}
		if cookieValue != "" {
			header.Add("Cookie", "tooko_session="+cookieValue)
		}
		return websocket.DefaultDialer.Dial("ws://"+parsed.Host+path, header)
	}

	_, resp, err := dial("/api/ws?space=other", jarCookie)
	if err == nil {
		t.Fatal("expected WS dial with mismatched space to fail")
	}
	if resp == nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("mismatched WS space: resp=%v, want 409", resp)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "space changed") {
		t.Fatalf("mismatched WS space body = %q", body)
	}

	conn, _, err := dial("/api/ws?space=default", jarCookie)
	if err != nil {
		t.Fatalf("matching WS space dial: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, pong, err := conn.ReadMessage(); err != nil || string(pong) != "pong" {
		t.Fatalf("expected pong, got %q err=%v", pong, err)
	}
	_ = conn.Close()

	secret, err := os.ReadFile(filepath.Join(dir, ".secret"))
	if err != nil {
		t.Fatalf("read secret: %v", err)
	}
	exp := time.Now().Unix() + 2
	token := buildTestV2SessionToken(t, secret, "default", "secret123", exp)
	start := time.Now()
	expConn, _, err := dial("/api/ws", token)
	if err != nil {
		t.Fatalf("finite-session WS dial: %v", err)
	}
	defer expConn.Close()
	_ = expConn.SetReadDeadline(time.Now().Add(6 * time.Second))
	for {
		_, _, err := expConn.ReadMessage()
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				t.Fatal("websocket stayed connected after session expiry")
			}
			break
		}
	}
	if elapsed := time.Since(start); elapsed < 500*time.Millisecond {
		t.Fatalf("websocket disconnected too early (%v) for a session expiring at %d", elapsed, exp)
	}
}

func TestWSSuspensionAllowCallbackHoldsHubLock(t *testing.T) {
	wsHub := hub.New()
	t.Cleanup(wsHub.Close)

	allowEntered := make(chan struct{})
	releaseAllow := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		wsHub.ServeWSWithOptions("default", w, r, hub.WSOptions{
			Allow: func() bool {
				close(allowEntered)
				<-releaseAllow
				return true
			},
		})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	type dialResult struct {
		conn *websocket.Conn
		resp *http.Response
		err  error
	}
	dialDone := make(chan dialResult, 1)
	go func() {
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
		dialDone <- dialResult{conn: conn, resp: resp, err: err}
	}()

	select {
	case <-allowEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("Allow callback was not invoked")
	}

	disconnectDone := make(chan struct{})
	go func() {
		wsHub.DisconnectSpace("default")
		close(disconnectDone)
	}()
	select {
	case <-disconnectDone:
		t.Fatal("DisconnectSpace completed while Allow held the hub lock")
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseAllow)
	result := <-dialDone
	if result.err != nil {
		t.Fatalf("websocket dial: %v resp=%v", result.err, result.resp)
	}
	defer result.conn.Close()
	select {
	case <-disconnectDone:
	case <-time.After(3 * time.Second):
		t.Fatal("DisconnectSpace did not complete after Allow returned")
	}
	_ = result.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := result.conn.ReadMessage(); err == nil {
		t.Fatal("suspended websocket was not closed")
	}

	// Allow returning false must immediately close the upgraded connection.
	rejectHub := hub.New()
	t.Cleanup(rejectHub.Close)
	rejectMux := http.NewServeMux()
	rejectMux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		rejectHub.ServeWSWithOptions("default", w, r, hub.WSOptions{
			Allow: func() bool { return false },
		})
	})
	rejectTS := httptest.NewServer(rejectMux)
	t.Cleanup(rejectTS.Close)
	rejectConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(rejectTS.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatalf("rejected websocket dial: %v", err)
	}
	defer rejectConn.Close()
	_ = rejectConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := rejectConn.ReadMessage(); err == nil {
		t.Fatal("connection was registered even though Allow returned false")
	}
}

func TestUploadQuotaPrecheckBeforeStreamingAndDiskCleanup(t *testing.T) {
	cfg := config.Config{
		Port: "0", DataDir: t.TempDir(), FileRetentionDays: 7,
		MaxUploadMB: 10, MaxStorageMB: 1, SessionDays: 0, TrustProxy: true,
	}
	ts, _, st, dir := newTestEnvFromConfig(t, cfg)
	client := &http.Client{}
	ss := st.ForSpace("default")

	status, res := postUploadParts(t, client, ts.URL, []uploadFilePart{
		{Name: "big.bin", Data: bytes.Repeat([]byte("x"), 2*1024*1024)},
	}, "", false, false, "quota-precheck-big")
	if status != http.StatusRequestEntityTooLarge || res.Code != "quota_exceeded" {
		t.Fatalf("quota upload: status=%d res=%+v", status, res)
	}
	msgs, _, err := ss.ListMessages(store.ListFilter{Limit: 10})
	if err != nil || len(msgs) != 0 {
		t.Fatalf("quota upload left messages: %+v err=%v", msgs, err)
	}
	if files := countFilesInDir(t, filepath.Join(dir, "files")); files != 0 {
		t.Fatalf("quota upload left %d file(s) on disk", files)
	}

	if err := ss.CreateMessage(&store.Message{
		Type: "file", FileName: "full.bin", FilePath: "2026-01/full.bin",
		FileSize: 1024 * 1024, CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/messages/upload", strings.NewReader(""))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=broken")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || body["code"] != "quota_exceeded" {
		t.Fatalf("full quota pre-check: status=%d body=%+v", resp.StatusCode, body)
	}
}

func TestConfigMaxBatchUnlimitedAndStorageLimit(t *testing.T) {
	t.Setenv("TOOKO_SPACES", "")
	t.Setenv("TOOKO_MAX_UPLOAD_MB", "10")
	t.Setenv("TOOKO_MAX_BATCH_MB", "0")
	cfg, err := config.Load()
	if err != nil || !cfg.MaxBatchUnlimited || cfg.MaxBatchMB != 0 {
		t.Fatalf("explicit TOOKO_MAX_BATCH_MB=0: cfg=%+v err=%v", cfg, err)
	}

	t.Setenv("TOOKO_MAX_BATCH_MB", "")
	cfg, err = config.Load()
	if err != nil || cfg.MaxBatchUnlimited {
		t.Fatalf("unset TOOKO_MAX_BATCH_MB should default to limited: cfg=%+v err=%v", cfg, err)
	}

	t.Setenv("TOOKO_MAX_STORAGE_MB", fmt.Sprintf("%d", config.MaxStorageMBLimit+1))
	if _, err := config.Load(); err == nil {
		t.Fatal("expected TOOKO_MAX_STORAGE_MB over limit to be rejected")
	}
	t.Setenv("TOOKO_MAX_STORAGE_MB", "")
	t.Setenv("TOOKO_MAX_BATCH_MB", "10")
	t.Setenv("TOOKO_SPACES", fmt.Sprintf(`[{"id":"work","password":"work-pass","maxStorageMB":%d}]`, config.MaxStorageMBLimit+1))
	if _, err := config.Load(); err == nil {
		t.Fatal("expected per-space maxStorageMB over limit to be rejected")
	}
}

func TestMaxBatchUnlimitedAllowsBatchBeyondDefaultFourTimesLimit(t *testing.T) {
	cfg := config.Config{
		Port: "0", DataDir: t.TempDir(), FileRetentionDays: 7,
		MaxUploadMB: 1, MaxBatchMB: 0, MaxBatchUnlimited: true,
		SessionDays: 0, TrustProxy: true,
	}
	ts, _, _, _ := newTestEnvFromConfig(t, cfg)
	client := &http.Client{}

	resp, err := client.Get(ts.URL + "/api/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	var statusResp struct {
		Config struct {
			MaxBatchUnlimited bool `json:"maxBatchUnlimited"`
		} `json:"config"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !statusResp.Config.MaxBatchUnlimited {
		t.Fatal("auth status config is missing maxBatchUnlimited=true")
	}

	files := make([]uploadFilePart, 5)
	for i := range files {
		files[i] = uploadFilePart{
			Name: fmt.Sprintf("part-%d.bin", i),
			Data: bytes.Repeat([]byte{byte('a' + i)}, 900*1024),
		}
	}
	status, res := postUploadParts(t, client, ts.URL, files, "", false, false, "unlimited-batch")
	if status != http.StatusCreated || len(res.Messages) != 5 {
		t.Fatalf("unlimited batch upload: status=%d res=%+v", status, res)
	}

	limitedCfg := cfg
	limitedCfg.DataDir = t.TempDir()
	limitedCfg.MaxBatchUnlimited = false
	tsLimited, _, _, _ := newTestEnvFromConfig(t, limitedCfg)
	status, res = postUploadParts(t, client, tsLimited.URL, files, "", false, false, "limited-batch")
	if status != http.StatusRequestEntityTooLarge || res.Code != "batch_too_large" {
		t.Fatalf("default 4x batch limit: status=%d res=%+v", status, res)
	}
}

func TestDynamicSnapshotConcurrentUpsertRace(t *testing.T) {
	mgr, err := auth.NewWithSpaces(t.TempDir(), []config.SpaceConfig{
		{ID: "default", Password: "admin-password"},
	}, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	hash, salt, iters, err := auth.HashDynamicPassword("guest-password-1")
	if err != nil {
		t.Fatal(err)
	}
	base := store.DynamicSpace{
		SpaceID:        "guest",
		PasswordHash:   hash,
		PasswordSalt:   salt,
		PasswordIters:  iters,
		SessionVersion: 1,
	}
	if err := mgr.UpsertDynamicSpace(base); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		ver := 2
		for {
			select {
			case <-stop:
				return
			default:
				updated := base
				updated.Disabled = ver%2 == 0
				updated.SessionVersion = ver
				ver++
				_ = mgr.UpsertDynamicSpace(updated)
			}
		}
	}()

	for i := 0; i < 6; i++ {
		_, _ = mgr.MatchPasswordContext(context.Background(), "wrong-password")
		_ = mgr.CheckPasswordAvailableContext(context.Background(), "another-password")
	}
	close(stop)
	wg.Wait()
}

func TestRemovedEnvSpaceBlocksPublicShare(t *testing.T) {
	dataDir := t.TempDir()
	cfg1 := config.Config{
		Port: "0", DataDir: dataDir, FileRetentionDays: 7,
		MaxUploadMB: 10, MaxBatchMB: 10, SessionDays: 0, TrustProxy: false,
		Spaces: []config.SpaceConfig{
			{ID: "default", Password: "default-pass"},
			{ID: "work", Password: "work-pass"},
		},
	}
	ts1, _, st1, _ := newTestEnvFromConfig(t, cfg1)

	workClient := loginClient(t, ts1.URL, "work-pass")
	status, upRes := postUploadParts(t, workClient, ts1.URL, []uploadFilePart{
		{Name: "doc.txt", Data: []byte("secret-work-doc")},
	}, "caption", false, false, "removed-env-share")
	if status != http.StatusCreated || len(upRes.Messages) != 1 || len(upRes.Messages[0].Attachments) != 1 {
		t.Fatalf("upload failed: status=%d res=%+v", status, upRes)
	}
	msgID := upRes.Messages[0].ID
	attID := upRes.Messages[0].Attachments[0].ID

	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/messages/%d/share", ts1.URL, msgID), strings.NewReader(`{"ttlMinutes":60}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := workClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var shareRes struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&shareRes); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || shareRes.Token == "" {
		t.Fatalf("create share: status=%d token=%q", resp.StatusCode, shareRes.Token)
	}

	ts1.Close()
	_ = st1.Close()

	// Restart server with "work" removed from TOOKO_SPACES.
	cfg2 := cfg1
	cfg2.Spaces = []config.SpaceConfig{
		{ID: "default", Password: "default-pass"},
	}
	ts2, _, _, _ := newTestEnvFromConfig(t, cfg2)
	anon := &http.Client{}

	pageResp, err := anon.Get(ts2.URL + "/s/" + shareRes.Token + "?lang=en")
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(pageResp.Body)
	_ = pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusGone || strings.Contains(string(pageBody), "caption") {
		t.Fatalf("removed env space share page leaked: status=%d body=%q", pageResp.StatusCode, string(pageBody))
	}

	fileResp, err := anon.Get(ts2.URL + "/s/" + shareRes.Token + "/file")
	if err != nil {
		t.Fatal(err)
	}
	_ = fileResp.Body.Close()
	if fileResp.StatusCode != http.StatusNotFound {
		t.Fatalf("removed env space share file leaked: status=%d, want 404", fileResp.StatusCode)
	}

	attResp, err := anon.Get(fmt.Sprintf("%s/s/%s/file/%d", ts2.URL, shareRes.Token, attID))
	if err != nil {
		t.Fatal(err)
	}
	_ = attResp.Body.Close()
	if attResp.StatusCode != http.StatusNotFound {
		t.Fatalf("removed env space share attachment leaked: status=%d, want 404", attResp.StatusCode)
	}
}
