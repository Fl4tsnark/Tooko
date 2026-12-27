package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tooko/internal/auth"
	"tooko/internal/config"
	"tooko/internal/hub"
	"tooko/internal/store"
)

const (
	maxTextBytes           = 512 * 1024 // 512 KB max single text message
	maxRemarkBytes         = 64 * 1024
	maxShareFieldBytes     = 128 * 1024
	maxBatchFiles          = 32
	multipartOverhead      = 4 * 1024 * 1024
	idempotencyTTL         = 60 * time.Second
	idempotencyMaxEntries  = 256
	idempotencyWaitTimeout = 30 * time.Second
)

type uploadFailure struct {
	Status  int
	Code    string
	Message string
}

type uploadFileTooLargeError struct {
	message string
}

func (e *uploadFileTooLargeError) Error() string {
	return e.message
}

func (s *Server) maxUploadBytes() int64 {
	maxBytes := s.cfg.MaxUploadMB * 1024 * 1024
	if maxBytes <= 0 {
		maxBytes = 256 * 1024 * 1024
	}
	return maxBytes
}

func (s *Server) maxBatchBytes(maxFileBytes int64) (int64, int64) {
	if s.cfg.MaxBatchUnlimited {
		return 0, 0
	}
	batchBytes := s.cfg.MaxBatchMB * 1024 * 1024
	if batchBytes <= 0 {
		batchBytes = 4 * maxFileBytes
	}
	return batchBytes, batchBytes / (1024 * 1024)
}

func uploadBodyLimit(budgetBytes, maxFileBytes int64) int64 {
	if budgetBytes > 0 {
		return budgetBytes + multipartOverhead
	}
	return int64(maxBatchFiles)*maxFileBytes + multipartOverhead
}

// beginUploadBudget computes the effective per-request upload budget, applying
// the space storage quota before any multipart part is read. A zero budget
// means no batch total limit (only per-file and file-count limits apply).
func (s *Server) beginUploadBudget(ss store.SpaceStore, maxStorageBytes, maxFileBytes int64) (budgetBytes, batchLimitMB int64, quotaCapped bool, err error) {
	budgetBytes, batchLimitMB = s.maxBatchBytes(maxFileBytes)
	if maxStorageBytes <= 0 {
		return budgetBytes, batchLimitMB, false, nil
	}
	usedBytes, err := ss.UsedBytes()
	if err != nil {
		return 0, 0, false, err
	}
	if usedBytes >= maxStorageBytes {
		return 0, 0, true, store.ErrQuotaExceeded
	}
	remaining := maxStorageBytes - usedBytes
	if budgetBytes == 0 || remaining < budgetBytes {
		budgetBytes = remaining
		quotaCapped = true
	}
	return budgetBytes, batchLimitMB, quotaCapped, nil
}

func isJSONContentType(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(r.Header.Get("Content-Type")))
	return err == nil && strings.EqualFold(mediaType, "application/json")
}

func (s *Server) requireJSONContentType(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 && !isJSONContentType(r) {
			writeError(w, http.StatusUnsupportedMediaType, "请求格式错误")
			return
		}
		next(w, r)
	}
}

func (s *Server) isSameOriginRequest(r *http.Request) bool {
	if site := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); site != "" {
		if !strings.EqualFold(site, "same-origin") && !strings.EqualFold(site, "none") {
			return false
		}
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	if s.auth.IsSecureRequest(r) {
		return strings.EqualFold(u.Scheme, "https")
	}
	return strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")
}

type Server struct {
	cfg    config.Config
	store  *store.Store
	auth   *auth.Manager
	hub    *hub.Hub
	idemMu sync.Mutex
	idems  map[string]*idempotencyCache
	static fs.FS
	mux    *http.ServeMux
}

func New(cfg config.Config, st *store.Store, am *auth.Manager, h *hub.Hub, staticFS fs.FS) *Server {
	s := &Server{
		cfg:    cfg,
		store:  st,
		auth:   am,
		hub:    h,
		idems:  make(map[string]*idempotencyCache),
		static: staticFS,
		mux:    http.NewServeMux(),
	}
	s.routes()
	return s
}

type principalContextKey struct{}

func withPrincipal(ctx context.Context, p auth.Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

func (s *Server) spaceFromContext(r *http.Request) (auth.Principal, store.SpaceStore, bool) {
	p, ok := r.Context().Value(principalContextKey{}).(auth.Principal)
	if !ok || p.SpaceID == "" {
		return auth.Principal{}, store.SpaceStore{}, false
	}
	return p, s.store.ForSpace(p.SpaceID), true
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	s.mux.HandleFunc("GET /api/messages", s.requireAuth(s.handleListMessages))
	s.mux.HandleFunc("POST /api/messages/text", s.requireAuth(s.requireJSONContentType(s.withIdempotency("messages:text", s.handleCreateText))))
	s.mux.HandleFunc("POST /api/messages/upload", s.requireAuth(s.withIdempotency("messages:upload", s.handleUpload)))
	s.mux.HandleFunc("PATCH /api/messages/reorder", s.requireAuth(s.requireJSONContentType(s.handleReorderMessages)))
	s.mux.HandleFunc("PATCH /api/messages/{id}", s.requireAuth(s.requireJSONContentType(s.handlePatchMessage)))
	s.mux.HandleFunc("PATCH /api/messages/{id}/expiry", s.requireAuth(s.requireJSONContentType(s.handlePatchMessageExpiry)))
	s.mux.HandleFunc("DELETE /api/messages/todos/completed", s.requireAuth(s.handleClearCompletedTodos))
	s.mux.HandleFunc("DELETE /api/messages/{id}", s.requireAuth(s.handleDeleteMessage))
	s.mux.HandleFunc("POST /api/messages/{id}/share", s.requireAuth(s.requireJSONContentType(s.handleCreateShare)))
	s.mux.HandleFunc("GET /api/messages/{id}/shares", s.requireAuth(s.handleListShares))
	s.mux.HandleFunc("DELETE /api/messages/{id}/shares", s.requireAuth(s.handleRevokeMessageShares))
	s.mux.HandleFunc("DELETE /api/shares/{token}", s.requireAuth(s.handleRevokeShare))
	s.mux.HandleFunc("GET /api/storage", s.requireAuth(s.handleStorageSummary))
	s.mux.HandleFunc("PATCH /api/storage/policy", s.requireAuth(s.requireJSONContentType(s.handleUpdateOwnPolicy)))
	s.mux.HandleFunc("DELETE /api/storage/expirable", s.requireAuth(s.handlePurgeExpirable))
	s.mux.HandleFunc("GET /api/admin/storage", s.requireAuth(s.handleAdminStorage))
	s.mux.HandleFunc("PATCH /api/admin/spaces/{spaceId}/policy", s.requireAuth(s.requireJSONContentType(s.handleAdminPatchSpacePolicy)))
	s.mux.HandleFunc("PATCH /api/admin/spaces/{spaceId}/status", s.requireAuth(s.requireJSONContentType(s.handleAdminPatchSpaceStatus)))
	s.mux.HandleFunc("POST /api/admin/invites", s.requireAuth(s.requireJSONContentType(s.handleCreateInvite)))
	s.mux.HandleFunc("GET /api/admin/invites", s.requireAuth(s.handleListInvites))
	s.mux.HandleFunc("DELETE /api/admin/invites/{id}", s.requireAuth(s.handleRevokeInvite))
	s.mux.HandleFunc("GET /api/files/{id}", s.requireAuth(s.handleServeFile))
	s.mux.HandleFunc("GET /api/files/{id}/{attId}", s.requireAuth(s.handleServeAttachment))
	s.mux.HandleFunc("GET /api/ws", s.requireAuth(s.handleWS))

	s.mux.HandleFunc("GET /join/{token}", s.handleJoinPage)
	s.mux.HandleFunc("POST /join/{token}", s.handleJoinSubmit)

	// PWA Web Share Target endpoint
	s.mux.HandleFunc("POST /share", s.handleWebShareTarget)

	// Temporary public read-only short links
	s.mux.HandleFunc("GET /s/{token}", s.handleViewShare)
	s.mux.HandleFunc("GET /s/{token}/file", s.handleServeSharedFile)
	s.mux.HandleFunc("GET /s/{token}/file/{attId}", s.handleServeSharedAttachment)

	s.mux.Handle("GET /", s.staticHandler())
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := s.auth.Authenticate(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !s.isSameOriginRequest(r) {
				writeError(w, http.StatusForbidden, "请求来源无效")
				return
			}
		}
		if requested := strings.TrimSpace(r.Header.Get("X-Tooko-Space")); requested != "" && requested != principal.SpaceID {
			writeError(w, http.StatusConflict, "space changed")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r.WithContext(withPrincipal(r.Context(), principal)))
	}
}

func (s *Server) RunCleanup() int {
	if _, err := s.store.PruneExpiredShares(time.Now().UnixMilli()); err != nil {
		log.Printf("prune shares error: %v", err)
	}
	if _, err := s.store.PruneInactiveSpaceInvites(time.Now().Add(-7 * 24 * time.Hour).UnixMilli()); err != nil {
		log.Printf("prune space invites error: %v", err)
	}

	batches, err := s.store.DeleteExpired(time.Now().UnixMilli())
	if err != nil {
		log.Printf("cleanup error: %v", err)
		return 0
	}
	total := 0
	for spaceID, batch := range batches {
		for _, p := range batch.Paths {
			if err := s.store.RemoveFile(p); err != nil {
				log.Printf("remove file %q: %v", p, err)
			}
		}
		if len(batch.IDs) > 0 {
			s.hub.Broadcast(spaceID, "messages:cleaned", map[string]any{"ids": batch.IDs})
			total += len(batch.IDs)
		}
	}
	if total > 0 {
		log.Printf("cleanup removed %d expired item(s)", total)
	}
	if removed, err := s.store.CleanupOrphanFiles(time.Hour); err != nil {
		log.Printf("cleanup orphan files error: %v", err)
	} else if removed > 0 {
		log.Printf("cleanup removed %d orphan file(s)", removed)
	}
	return total
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	principal, authed := s.auth.Authenticate(r)
	if authed {
		s.auth.RefreshSessionIfPermanent(w, r, principal)
	}
	fileRetentionDays := s.cfg.FileRetentionDays
	maxStorageMB := s.cfg.MaxStorageMB
	isAdmin := false
	if authed {
		fileRetentionDays, maxStorageMB = s.effectivePolicy(principal.SpaceID)
		isAdmin = s.isAdminPrincipal(principal)
	}
	resp := map[string]any{
		"authenticated": authed,
		"authRequired":  s.auth.Enabled(),
		"isAdmin":       isAdmin,
		"config": map[string]any{
			"maxUploadMB":       s.cfg.MaxUploadMB,
			"maxBatchMB":        s.cfg.MaxBatchMB,
			"maxBatchUnlimited": s.cfg.MaxBatchUnlimited,
			"fileRetentionDays": fileRetentionDays,
			"maxStorageMB":      maxStorageMB,
			"permanentSession":  s.cfg.SessionDays <= 0,
		},
	}
	if authed {
		resp["canInvite"] = s.canManageInvites(principal)
	}
	if authed && s.auth.MultiSpace() {
		resp["multiSpace"] = true
		resp["spaceId"] = principal.SpaceID
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOriginRequest(r) {
		writeError(w, http.StatusForbidden, "请求来源无效")
		return
	}
	if !isJSONContentType(r) {
		writeError(w, http.StatusUnsupportedMediaType, "请求格式错误")
		return
	}
	if !s.auth.Enabled() {
		writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
		return
	}
	release, ok := s.auth.BeginLoginAttempt(r)
	if !ok {
		writeError(w, http.StatusTooManyRequests, "尝试次数过多，请 5 分钟后再试")
		return
	}
	defer release()

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	spaceID, ok := s.auth.MatchPasswordContext(r.Context(), req.Password)
	if !ok {
		s.auth.RecordLoginFailure(r)
		writeError(w, http.StatusUnauthorized, "密码错误")
		return
	}

	if !s.auth.MultiSpace() {
		s.auth.ClearLoginFailures(r)
	}
	s.auth.SetSessionCookie(w, r, spaceID)
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOriginRequest(r) {
		writeError(w, http.StatusForbidden, "请求来源无效")
		return
	}
	s.auth.ClearSessionCookie(w, r)
	if s.auth.IsSecureRequest(r) {
		w.Header().Set("Clear-Site-Data", "\"cache\"")
	}
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	beforeID, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	afterID, _ := strconv.ParseInt(q.Get("after"), 10, 64)

	filter := store.ListFilter{
		Type:     q.Get("type"),
		Query:    q.Get("q"),
		BeforeID: beforeID,
		AfterID:  afterID,
		Limit:    limit,
	}
	msgs, hasMore, err := ss.ListMessages(filter)
	if err != nil {
		log.Printf("list messages error: %v", err)
		writeError(w, http.StatusInternalServerError, "加载失败")
		return
	}
	stats, err := ss.Stats()
	if err != nil {
		log.Printf("stats error: %v", err)
	}
	pinnedCount, err := ss.CountActivePinned(filter)
	if err != nil {
		log.Printf("count active pinned error: %v", err)
		pinnedCount = 0
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"messages":    msgs,
		"hasMore":     hasMore,
		"stats":       stats,
		"pinnedCount": pinnedCount,
	})
}

func (s *Server) handleReorderMessages(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "无法调整排序")
		return
	}
	if err := ss.ReorderMessages(req.IDs); err != nil {
		if errors.Is(err, store.ErrInvalidReorder) {
			writeError(w, http.StatusBadRequest, "无法调整排序")
			return
		}
		log.Printf("reorder messages error: %v", err)
		writeError(w, http.StatusInternalServerError, "保存失败")
		return
	}
	s.hub.Broadcast(p.SpaceID, "messages:reordered", map[string]any{"ids": req.IDs})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleCreateText(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTextBytes)
	var req struct {
		Content string `json:"content"`
		Type    string `json:"type"`
		IsTodo  bool   `json:"isTodo"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "文本格式错误或超过大小限制")
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeError(w, http.StatusBadRequest, "内容不能为空")
		return
	}

	isTodo := req.IsTodo
	if req.Type == "todo" {
		isTodo = true
	} else if req.Type != "" && req.Type != "text" {
		writeError(w, http.StatusBadRequest, "不支持的类型")
		return
	}

	msg := &store.Message{
		Type:      "text",
		Content:   req.Content,
		IsTodo:    isTodo,
		Device:    detectDevice(r.UserAgent()),
		CreatedAt: time.Now().UnixMilli(),
	}
	if err := ss.CreateMessage(msg); err != nil {
		log.Printf("create text error: %v", err)
		writeError(w, http.StatusInternalServerError, "发送失败")
		return
	}

	s.hub.Broadcast(p.SpaceID, "message:created", msg)
	writeJSON(w, http.StatusCreated, msg)
}

func (s *Server) handlePatchMessage(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的消息 ID")
		return
	}

	existing, err := ss.GetMessage(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取失败")
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTextBytes)
	var req struct {
		Type      *string `json:"type"`
		IsTodo    *bool   `json:"isTodo"`
		Content   *string `json:"content"`
		Pinned    *bool   `json:"pinned"`
		Completed *bool   `json:"completed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	// Backward compatibility: map legacy type="todo"/"text" onto isTodo flag.
	isTodoField := req.IsTodo
	if isTodoField == nil && req.Type != nil {
		switch *req.Type {
		case "todo":
			t := true
			isTodoField = &t
		case "text":
			f := false
			isTodoField = &f
		default:
			writeError(w, http.StatusBadRequest, "不支持的类型切换")
			return
		}
	}

	targetIsTodo := existing.IsTodo
	if isTodoField != nil {
		targetIsTodo = *isTodoField
		if !targetIsTodo && req.Completed == nil {
			f := false
			req.Completed = &f
		}
	}

	if req.Content != nil {
		if existing.Type != "text" {
			writeError(w, http.StatusBadRequest, "仅支持编辑文本记录")
			return
		}
		if strings.TrimSpace(*req.Content) == "" {
			writeError(w, http.StatusBadRequest, "内容不能为空")
			return
		}
	}

	if req.Completed != nil && !targetIsTodo && (isTodoField == nil || *isTodoField) {
		writeError(w, http.StatusBadRequest, "仅待办支持勾选完成")
		return
	}

	if isTodoField == nil && req.Content == nil && req.Pinned == nil && req.Completed == nil {
		writeJSON(w, http.StatusOK, existing)
		return
	}

	updated, err := ss.UpdateMessage(id, store.UpdateFields{
		Content:   req.Content,
		Pinned:    req.Pinned,
		IsTodo:    isTodoField,
		Completed: req.Completed,
	}, time.Now().UnixMilli())
	if err != nil {
		log.Printf("patch message error: %v", err)
		writeError(w, http.StatusInternalServerError, "更新失败")
		return
	}
	if updated == nil {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}

	s.hub.Broadcast(p.SpaceID, "message:updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleClearCompletedTodos(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ids, paths, err := ss.DeleteCompletedTodos()
	if err != nil {
		log.Printf("clear completed todos error: %v", err)
		writeError(w, http.StatusInternalServerError, "清理失败")
		return
	}
	for _, p := range paths {
		if err := s.store.RemoveFile(p); err != nil {
			log.Printf("remove file %q: %v", p, err)
		}
	}
	if len(ids) > 0 {
		s.hub.Broadcast(p.SpaceID, "messages:cleaned", map[string]any{"ids": ids})
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": len(ids), "ids": ids})
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	created, failure := s.processMultipartUpload(w, r, []string{"file"})
	if failure != nil {
		if failure.Code != "" {
			writeErrorCode(w, failure.Status, failure.Code, failure.Message)
		} else {
			writeError(w, failure.Status, failure.Message)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"messages": created})
}

func (s *Server) handleWebShareTarget(w http.ResponseWriter, r *http.Request) {
	redirectError := func(reason string) {
		http.Redirect(w, r, "/?share_error="+url.QueryEscape(reason), http.StatusSeeOther)
	}
	if !s.isSameOriginRequest(r) {
		http.Error(w, "invalid request origin", http.StatusForbidden)
		return
	}
	principal, ok := s.auth.Authenticate(r)
	if !ok {
		redirectError("unauthorized")
		return
	}
	ss := s.store.ForSpace(principal.SpaceID)
	effectiveDays, maxStorageMB := s.effectivePolicy(principal.SpaceID)
	maxStorageBytes := maxStorageMB * 1024 * 1024

	maxBytes := s.maxUploadBytes()
	budgetBytes, _, quotaCapped, err := s.beginUploadBudget(ss, maxStorageBytes, maxBytes)
	if err != nil {
		if errors.Is(err, store.ErrQuotaExceeded) {
			redirectError("quota_exceeded")
		} else {
			log.Printf("share target quota check error: %v", err)
			redirectError("failed")
		}
		return
	}
	budgetExceeded := func() {
		if quotaCapped {
			redirectError("quota_exceeded")
		} else {
			redirectError("too_large")
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, uploadBodyLimit(budgetBytes, maxBytes))

	mr, err := r.MultipartReader()
	if err != nil {
		redirectError("failed")
		return
	}

	var title, text, sharedURL string
	var savedPaths []string
	var uploaded []*store.Message
	var totalWritten int64
	fileCount := 0
	device := detectDevice(r.UserAgent())

	cleanupFiles := func() {
		for _, p := range savedPaths {
			if err := s.store.RemoveFile(p); err != nil {
				log.Printf("remove file %q: %v", p, err)
			}
		}
	}

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanupFiles()
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				budgetExceeded()
			} else {
				redirectError("failed")
			}
			return
		}
		name := part.FormName()
		if part.FileName() != "" && (name == "files" || name == "file") {
			fileCount++
			if fileCount > maxBatchFiles {
				_ = part.Close()
				cleanupFiles()
				redirectError("failed")
				return
			}
			if budgetBytes > 0 && totalWritten >= budgetBytes {
				_ = part.Close()
				cleanupFiles()
				budgetExceeded()
				return
			}
			fileMax := maxBytes
			if budgetBytes > 0 {
				if remaining := budgetBytes - totalWritten; remaining < fileMax {
					fileMax = remaining
				}
			}
			msg, relPath, status, saveErr := s.saveUploadedPart(part, fileMax, effectiveDays, device)
			_ = part.Close()
			if saveErr != nil {
				cleanupFiles()
				var tooLargeErr *uploadFileTooLargeError
				if status == http.StatusRequestEntityTooLarge || errors.As(saveErr, &tooLargeErr) {
					if fileMax < maxBytes {
						budgetExceeded()
					} else {
						redirectError("too_large")
					}
				} else {
					redirectError("failed")
				}
				return
			}
			totalWritten += msg.FileSize
			if budgetBytes > 0 && totalWritten > budgetBytes {
				_ = s.store.RemoveFile(relPath)
				cleanupFiles()
				budgetExceeded()
				return
			}
			savedPaths = append(savedPaths, relPath)
			uploaded = append(uploaded, msg)
			continue
		}
		val, readErr := readShareField(part)
		if readErr != nil {
			cleanupFiles()
			redirectError("failed")
			return
		}
		switch name {
		case "title":
			title = val
		case "text":
			text = val
		case "url":
			sharedURL = val
		}
	}

	combined := combineShareText(title, text, sharedURL)

	if len(uploaded) > 0 {
		atts := make([]store.Attachment, len(uploaded))
		for i, partMsg := range uploaded {
			attType := "file"
			if store.IsSafeRasterImageMIME(partMsg.MimeType) {
				attType = "image"
			}
			atts[i] = store.Attachment{
				Type:      attType,
				FileName:  partMsg.FileName,
				FilePath:  partMsg.FilePath,
				FileSize:  partMsg.FileSize,
				MimeType:  partMsg.MimeType,
				Width:     partMsg.Width,
				Height:    partMsg.Height,
				SortOrder: i,
			}
		}
		first := uploaded[0]
		msg := &store.Message{
			Type:        "file",
			Content:     combined,
			Attachments: atts,
			Device:      device,
			CreatedAt:   first.CreatedAt,
			ExpiresAt:   first.ExpiresAt,
		}
		if err := ss.CreateMessagesWithQuota([]*store.Message{msg}, maxStorageBytes); err != nil {
			log.Printf("save shared files db error: %v", err)
			cleanupFiles()
			if errors.Is(err, store.ErrQuotaExceeded) {
				redirectError("quota_exceeded")
			} else {
				redirectError("failed")
			}
			return
		}
		s.hub.Broadcast(principal.SpaceID, "message:created", msg)
	} else if combined != "" {
		msg := &store.Message{
			Type:      "text",
			Content:   combined,
			Device:    device,
			CreatedAt: time.Now().UnixMilli(),
		}
		if err := ss.CreateMessage(msg); err == nil {
			s.hub.Broadcast(principal.SpaceID, "message:created", msg)
		} else {
			log.Printf("save shared text db error: %v", err)
			redirectError("failed")
			return
		}
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func readShareField(part *multipart.Part) (string, error) {
	data, err := io.ReadAll(io.LimitReader(part, maxShareFieldBytes+1))
	_ = part.Close()
	if err != nil {
		return "", err
	}
	if len(data) > maxShareFieldBytes {
		data = data[:maxShareFieldBytes]
	}
	data = trimIncompleteUTF8(data)
	return strings.TrimSpace(string(data)), nil
}

func trimIncompleteUTF8(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	for drop := 1; drop < utf8.UTFMax && drop <= len(data); drop++ {
		if utf8.Valid(data[:len(data)-drop]) {
			return data[:len(data)-drop]
		}
	}
	return []byte(strings.ToValidUTF8(string(data), ""))
}

func combineShareText(title, text, sharedURL string) string {
	var parts []string
	if title != "" && title != text && !strings.Contains(text, title) {
		parts = append(parts, title)
	}
	if text != "" {
		parts = append(parts, text)
	}
	if sharedURL != "" && !strings.Contains(text, sharedURL) && !strings.Contains(title, sharedURL) {
		parts = append(parts, sharedURL)
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func (s *Server) processMultipartUpload(w http.ResponseWriter, r *http.Request, fileFields []string) ([]*store.Message, *uploadFailure) {
	principal, ss, ok := s.spaceFromContext(r)
	if !ok {
		return nil, &uploadFailure{Status: http.StatusUnauthorized, Message: "unauthorized"}
	}
	effectiveDays, maxStorageMB := s.effectivePolicy(principal.SpaceID)
	maxStorageBytes := maxStorageMB * 1024 * 1024
	maxBytes := s.maxUploadBytes()
	budgetBytes, batchLimitMB, quotaCapped, err := s.beginUploadBudget(ss, maxStorageBytes, maxBytes)
	if err != nil {
		if errors.Is(err, store.ErrQuotaExceeded) {
			return nil, uploadBudgetFailure(true, 0)
		}
		log.Printf("upload quota check error: %v", err)
		return nil, &uploadFailure{Status: http.StatusInternalServerError, Message: "保存记录失败"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, uploadBodyLimit(budgetBytes, maxBytes))

	mr, err := r.MultipartReader()
	if err != nil {
		return nil, &uploadFailure{Status: http.StatusBadRequest, Message: "无效的上传请求"}
	}

	fieldAllowed := func(name string) bool {
		for _, f := range fileFields {
			if name == f {
				return true
			}
		}
		return false
	}

	var savedPaths []string
	var created []*store.Message
	var caption string
	var isTodo bool
	var grouped bool
	var totalWritten int64
	fileCount := 0
	device := detectDevice(r.UserAgent())

	cleanupFiles := func() {
		for _, p := range savedPaths {
			if err := s.store.RemoveFile(p); err != nil {
				log.Printf("remove file %q: %v", p, err)
			}
		}
	}

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanupFiles()
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return nil, uploadBudgetFailure(quotaCapped, batchLimitMB)
			}
			return nil, &uploadFailure{Status: http.StatusBadRequest, Message: "读取上传内容失败"}
		}

		formName := part.FormName()
		if formName == "content" {
			data, readErr := io.ReadAll(io.LimitReader(part, maxRemarkBytes+1))
			_ = part.Close()
			if readErr != nil {
				cleanupFiles()
				return nil, &uploadFailure{Status: http.StatusBadRequest, Message: "读取上传内容失败"}
			}
			if len(data) > maxRemarkBytes {
				cleanupFiles()
				return nil, &uploadFailure{
					Status:  http.StatusBadRequest,
					Code:    "remark_too_large",
					Message: "备注超过大小限制",
				}
			}
			caption = strings.TrimSpace(string(data))
			continue
		}
		if formName == "isTodo" {
			data, _ := io.ReadAll(io.LimitReader(part, 32))
			_ = part.Close()
			val := strings.TrimSpace(strings.ToLower(string(data)))
			isTodo = val == "1" || val == "true"
			continue
		}
		if formName == "group" {
			data, _ := io.ReadAll(io.LimitReader(part, 32))
			_ = part.Close()
			val := strings.TrimSpace(strings.ToLower(string(data)))
			grouped = val == "1" || val == "true"
			continue
		}
		if !fieldAllowed(formName) || part.FileName() == "" {
			_ = part.Close()
			continue
		}

		fileCount++
		if fileCount > maxBatchFiles {
			_ = part.Close()
			cleanupFiles()
			return nil, &uploadFailure{
				Status:  http.StatusBadRequest,
				Code:    "too_many_files",
				Message: "单次最多上传 32 个文件",
			}
		}

		if budgetBytes > 0 && totalWritten >= budgetBytes {
			_ = part.Close()
			cleanupFiles()
			return nil, uploadBudgetFailure(quotaCapped, batchLimitMB)
		}
		fileMax := maxBytes
		if quotaCapped && budgetBytes > 0 {
			if remaining := budgetBytes - totalWritten; remaining < fileMax {
				fileMax = remaining
			}
		}
		msg, relPath, status, msgErr := s.saveUploadedPart(part, fileMax, effectiveDays, device)
		_ = part.Close()
		if msgErr != nil {
			cleanupFiles()
			var tooLargeErr *uploadFileTooLargeError
			if errors.As(msgErr, &tooLargeErr) {
				if fileMax < maxBytes {
					return nil, uploadBudgetFailure(quotaCapped, batchLimitMB)
				}
				return nil, &uploadFailure{Status: status, Code: "file_too_large", Message: msgErr.Error()}
			}
			if status == http.StatusRequestEntityTooLarge {
				if quotaCapped && fileMax < maxBytes {
					return nil, uploadBudgetFailure(true, batchLimitMB)
				}
				if len(created) > 0 || budgetBytes > 0 {
					return nil, uploadBudgetFailure(quotaCapped, batchLimitMB)
				}
				return nil, &uploadFailure{Status: status, Code: "file_too_large", Message: msgErr.Error()}
			}
			return nil, &uploadFailure{Status: status, Code: "", Message: msgErr.Error()}
		}
		savedPaths = append(savedPaths, relPath)
		totalWritten += msg.FileSize
		if budgetBytes > 0 && totalWritten > budgetBytes {
			cleanupFiles()
			return nil, uploadBudgetFailure(quotaCapped, batchLimitMB)
		}
		created = append(created, msg)
	}

	if len(created) == 0 {
		return nil, &uploadFailure{Status: http.StatusBadRequest, Message: "未选择任何文件"}
	}

	if grouped {
		atts := make([]store.Attachment, len(created))
		for i, partMsg := range created {
			attType := "file"
			if store.IsSafeRasterImageMIME(partMsg.MimeType) {
				attType = "image"
			}
			atts[i] = store.Attachment{
				Type:      attType,
				FileName:  partMsg.FileName,
				FilePath:  partMsg.FilePath,
				FileSize:  partMsg.FileSize,
				MimeType:  partMsg.MimeType,
				Width:     partMsg.Width,
				Height:    partMsg.Height,
				SortOrder: i,
			}
		}
		first := created[0]
		groupedMsg := &store.Message{
			Type:        "file",
			Content:     caption,
			Attachments: atts,
			IsTodo:      isTodo,
			Device:      device,
			CreatedAt:   first.CreatedAt,
			ExpiresAt:   first.ExpiresAt,
		}
		if err := ss.CreateMessagesWithQuota([]*store.Message{groupedMsg}, maxStorageBytes); err != nil {
			return nil, uploadCreateFailure(err, cleanupFiles)
		}
		s.hub.Broadcast(principal.SpaceID, "message:created", groupedMsg)
		return []*store.Message{groupedMsg}, nil
	}

	if caption != "" {
		created[0].Content = caption
	}
	if isTodo {
		for _, msg := range created {
			msg.IsTodo = true
		}
	}

	if err := ss.CreateMessagesWithQuota(created, maxStorageBytes); err != nil {
		return nil, uploadCreateFailure(err, cleanupFiles)
	}

	for _, msg := range created {
		s.hub.Broadcast(principal.SpaceID, "message:created", msg)
	}
	return created, nil
}

func uploadCreateFailure(err error, cleanup func()) *uploadFailure {
	if errors.Is(err, store.ErrQuotaExceeded) {
		cleanup()
		return &uploadFailure{Status: http.StatusRequestEntityTooLarge, Code: "quota_exceeded", Message: "空间容量不足"}
	}
	log.Printf("save upload db error: %v", err)
	cleanup()
	return &uploadFailure{Status: http.StatusInternalServerError, Message: "保存记录失败"}
}

func uploadBudgetFailure(quotaCapped bool, batchLimitMB int64) *uploadFailure {
	if quotaCapped {
		return &uploadFailure{Status: http.StatusRequestEntityTooLarge, Code: "quota_exceeded", Message: "空间容量不足"}
	}
	message := "单次上传总大小超过限制"
	if batchLimitMB > 0 {
		message = fmt.Sprintf("单次上传总大小超过 %d MB 限制", batchLimitMB)
	}
	return &uploadFailure{
		Status:  http.StatusRequestEntityTooLarge,
		Code:    "batch_too_large",
		Message: message,
	}
}

func (s *Server) saveUploadedPart(part *multipart.Part, maxBytes int64, retentionDays int, device string) (*store.Message, string, int, error) {
	origName := sanitizeFileName(part.FileName())

	now := time.Now()
	subDir := now.Format("2006-01")
	targetDir := filepath.Join(s.store.FilesDir(), subDir)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, "", http.StatusInternalServerError, errors.New("创建存储目录失败")
	}

	ext := strings.ToLower(filepath.Ext(origName))
	if len(ext) > 16 || strings.ContainsAny(ext, `/\ :*?"<>|`) {
		ext = ""
	}
	storedName := randomHex(12) + ext
	relPath := path.Join(subDir, storedName)
	absPath, err := s.store.ResolveFilePath(relPath)
	if err != nil {
		return nil, "", http.StatusInternalServerError, errors.New("文件路径异常")
	}

	head := make([]byte, 512)
	nHead, readErr := io.ReadFull(part, head)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		var maxErr *http.MaxBytesError
		if errors.As(readErr, &maxErr) {
			return nil, "", http.StatusRequestEntityTooLarge, fmt.Errorf("文件超过 %d MB 限制", maxBytes/(1024*1024))
		}
		return nil, "", http.StatusBadRequest, errors.New("读取文件失败")
	}
	head = head[:nHead]

	dst, err := os.OpenFile(absPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return nil, "", http.StatusInternalServerError, errors.New("写入文件失败")
	}

	written, copyErr := io.Copy(dst, io.MultiReader(bytes.NewReader(head), io.LimitReader(part, maxBytes+1)))
	closeErr := dst.Close()

	if copyErr != nil {
		_ = os.Remove(absPath)
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			return nil, "", http.StatusRequestEntityTooLarge, fmt.Errorf("文件超过 %d MB 限制", maxBytes/(1024*1024))
		}
		return nil, "", http.StatusInternalServerError, errors.New("保存文件失败")
	}
	if closeErr != nil {
		_ = os.Remove(absPath)
		return nil, "", http.StatusInternalServerError, errors.New("关闭文件失败")
	}
	if written > maxBytes {
		_ = os.Remove(absPath)
		return nil, "", http.StatusRequestEntityTooLarge, &uploadFileTooLargeError{
			message: fmt.Sprintf("单个文件超过 %d MB 限制", maxBytes/(1024*1024)),
		}
	}

	detectedMime := detectSafeMime(head, ext)
	msgType := "file"
	var imgW, imgH int
	if isSafeRasterImage(detectedMime) {
		msgType = "image"
		imgW, imgH = readImageDimensions(absPath)
	}

	var expiresAt *int64
	if retentionDays > 0 {
		exp := now.Add(time.Duration(retentionDays) * 24 * time.Hour).UnixMilli()
		expiresAt = &exp
	}

	return &store.Message{
		Type:      msgType,
		FileName:  origName,
		FilePath:  relPath,
		FileSize:  written,
		MimeType:  detectedMime,
		Width:     imgW,
		Height:    imgH,
		Device:    device,
		CreatedAt: now.UnixMilli(),
		ExpiresAt: expiresAt,
	}, relPath, http.StatusCreated, nil
}

func (s *Server) handleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的消息 ID")
		return
	}

	filePaths, deleted, err := ss.DeleteMessage(id)
	if err != nil {
		log.Printf("delete message error: %v", err)
		writeError(w, http.StatusInternalServerError, "删除失败")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}
	for _, filePath := range filePaths {
		if err := s.store.RemoveFile(filePath); err != nil {
			log.Printf("remove file %q: %v", filePath, err)
		}
	}

	s.hub.Broadcast(p.SpaceID, "message:deleted", map[string]int64{"id": id})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleServeFile(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	msg, err := ss.GetMessage(id)
	if err != nil || msg == nil {
		http.NotFound(w, r)
		return
	}
	att := firstAttachmentForMessage(msg)
	if att == nil || att.FilePath == "" {
		http.NotFound(w, r)
		return
	}
	s.serveAttachmentFile(w, r, att, false)
}

func (s *Server) handleServeAttachment(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	attID, err := parsePathInt64(r, "attId")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	att, err := ss.GetAttachment(id, attID)
	if err != nil || att == nil || att.FilePath == "" {
		http.NotFound(w, r)
		return
	}
	s.serveAttachmentFile(w, r, att, false)
}

func firstAttachmentForMessage(msg *store.Message) *store.Attachment {
	if msg == nil {
		return nil
	}
	if len(msg.Attachments) > 0 && msg.Attachments[0].FilePath != "" {
		return &msg.Attachments[0]
	}
	if msg.FilePath == "" {
		return nil
	}
	attType := "file"
	if store.IsSafeRasterImageMIME(msg.MimeType) {
		attType = "image"
	}
	return &store.Attachment{
		MessageID: msg.ID,
		Type:      attType,
		FileName:  msg.FileName,
		FilePath:  msg.FilePath,
		FileSize:  msg.FileSize,
		MimeType:  msg.MimeType,
		Width:     msg.Width,
		Height:    msg.Height,
		SortOrder: 0,
	}
}

func (s *Server) serveAttachmentFile(w http.ResponseWriter, r *http.Request, att *store.Attachment, isPublicShare bool) {
	switch {
	case isPublicShare:
		w.Header().Set("Cache-Control", "no-store")
	case s.auth.Enabled() || s.auth.MultiSpace():
		w.Header().Set("Cache-Control", "private, no-store")
	default:
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	absPath, err := s.store.ResolveFilePath(att.FilePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(absPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	forceDownload := r.URL.Query().Get("download") == "1"
	inlineSafe := !forceDownload && store.IsSafeRasterImageMIME(att.MimeType)

	if inlineSafe {
		w.Header().Set("Content-Type", att.MimeType)
		w.Header().Set("Content-Disposition", buildContentDisposition("inline", att.FileName))
	} else {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", buildContentDisposition("attachment", att.FileName))
	}

	http.ServeContent(w, r, att.FileName, info.ModTime(), f)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if space := strings.TrimSpace(r.URL.Query().Get("space")); space != "" && space != p.SpaceID {
		writeError(w, http.StatusConflict, "space changed")
		return
	}
	s.hub.ServeWSWithOptions(p.SpaceID, w, r, hub.WSOptions{
		OriginCheck: s.isSameOriginRequest,
		ExpiresAt:   p.ExpiresAt,
		Allow: func() bool {
			return !s.auth.IsSpaceDisabled(p.SpaceID)
		},
	})
}

func (s *Server) staticHandler() http.Handler {
	fileServer := http.FileServer(http.FS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasSuffix(p, ".png") || strings.HasSuffix(p, ".jpg") || strings.HasSuffix(p, ".webp") || strings.HasSuffix(p, ".svg") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func parsePathID(r *http.Request) (int64, error) {
	return parsePathInt64(r, "id")
}

func parsePathInt64(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	err := json.NewDecoder(r.Body).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeErrorCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"code": code, "error": msg})
}

type idempotencyEntry struct {
	done    chan struct{}
	status  int
	payload []byte
	expires time.Time
}

type idempotencyCache struct {
	mu      sync.Mutex
	entries map[string]*idempotencyEntry
}

func newIdempotencyCache() *idempotencyCache {
	return &idempotencyCache{entries: make(map[string]*idempotencyEntry)}
}

func (c *idempotencyCache) pruneLocked(now time.Time) {
	for key, entry := range c.entries {
		if !entry.expires.IsZero() && !now.Before(entry.expires) {
			delete(c.entries, key)
		}
	}
}

// begin returns a cached entry, an in-flight entry to wait on, or a new entry owned by the caller.
func (c *idempotencyCache) begin(key string, now time.Time) (entry *idempotencyEntry, cached bool, owner bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)

	if existing, ok := c.entries[key]; ok {
		select {
		case <-existing.done:
			if existing.status >= 200 && existing.status < 300 {
				return existing, true, false
			}
			delete(c.entries, key)
		default:
			return existing, false, false
		}
	}

	entry = &idempotencyEntry{done: make(chan struct{})}
	c.entries[key] = entry
	return entry, false, true
}

// finish stores successful creations for idempotencyTTL and releases waiters for failed ones.
func (c *idempotencyCache) finish(key string, entry *idempotencyEntry, status int, payload []byte, now time.Time) {
	c.mu.Lock()
	if status >= 200 && status < 300 {
		entry.status = status
		entry.payload = append([]byte(nil), payload...)
		entry.expires = now.Add(idempotencyTTL)
		c.entries[key] = entry
		c.pruneLocked(now)
		for len(c.entries) > idempotencyMaxEntries {
			oldestKey := ""
			var oldestExp time.Time
			for k, e := range c.entries {
				select {
				case <-e.done:
					if oldestKey == "" || e.expires.Before(oldestExp) {
						oldestKey = k
						oldestExp = e.expires
					}
				default:
				}
			}
			if oldestKey == "" {
				break
			}
			delete(c.entries, oldestKey)
		}
	} else if existing, ok := c.entries[key]; ok && existing == entry {
		delete(c.entries, key)
	}
	c.mu.Unlock()
	close(entry.done)
}

type idempotencyRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (rec *idempotencyRecorder) Header() http.Header {
	return rec.header
}

func (rec *idempotencyRecorder) WriteHeader(status int) {
	if rec.status == 0 {
		rec.status = status
	}
}

func (rec *idempotencyRecorder) Write(p []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return rec.body.Write(p)
}

func (s *Server) idempotencyFor(spaceID string) *idempotencyCache {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	cache := s.idems[spaceID]
	if cache == nil {
		cache = newIdempotencyCache()
		s.idems[spaceID] = cache
	}
	return cache
}

func (s *Server) withIdempotency(endpoint string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, _, ok := s.spaceFromContext(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		rawKey := strings.TrimSpace(r.Header.Get("X-Idempotency-Key"))
		if rawKey == "" || len(rawKey) > 128 {
			next(w, r)
			return
		}
		cache := s.idempotencyFor(p.SpaceID)
		key := endpoint + ":" + rawKey

		for {
			entry, cached, owner := cache.begin(key, time.Now())
			if cached {
				writeIdempotentResponse(w, entry.status, entry.payload)
				return
			}
			if !owner {
				timer := time.NewTimer(idempotencyWaitTimeout)
				select {
				case <-entry.done:
					timer.Stop()
					if entry.status >= 200 && entry.status < 300 && len(entry.payload) > 0 {
						writeIdempotentResponse(w, entry.status, entry.payload)
						return
					}
					// The first attempt failed; retry as the new owner.
					continue
				case <-timer.C:
					w.Header().Set("Retry-After", "2")
					writeError(w, http.StatusServiceUnavailable, "request still in progress")
					return
				case <-r.Context().Done():
					timer.Stop()
					return
				}
			}

			rec := &idempotencyRecorder{header: make(http.Header)}
			panicked := true
			defer func() {
				if panicked {
					cache.finish(key, entry, http.StatusInternalServerError, nil, time.Now())
				}
			}()
			next(rec, r)
			panicked = false
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			cache.finish(key, entry, status, rec.body.Bytes(), time.Now())

			for k, values := range rec.header {
				for _, v := range values {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(status)
			_, _ = w.Write(rec.body.Bytes())
			return
		}
	}
}

func writeIdempotentResponse(w http.ResponseWriter, status int, payload []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func detectSafeMime(head []byte, ext string) string {
	sniffed := ""
	if len(head) > 0 {
		sniffed = strings.Split(http.DetectContentType(head), ";")[0]
	}
	if isSafeRasterImage(sniffed) {
		return sniffed
	}
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		brand := string(head[8:12])
		if brand == "avif" || brand == "avis" {
			return "image/avif"
		}
	}
	if ext != "" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			clean := strings.Split(byExt, ";")[0]
			if !isSafeRasterImage(clean) {
				return clean
			}
		}
	}
	if sniffed != "" {
		return sniffed
	}
	return "application/octet-stream"
}

func isSafeRasterImage(mimeType string) bool {
	return store.IsSafeRasterImageMIME(mimeType)
}

func readImageDimensions(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func sanitizeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || clean == "." || clean == ".." {
		return "unnamed"
	}
	if utf8.RuneCountInString(clean) > 180 {
		ext := filepath.Ext(clean)
		base := strings.TrimSuffix(clean, ext)
		runes := []rune(base)
		maxBase := 180 - utf8.RuneCountInString(ext)
		if maxBase < 1 {
			maxBase = 180
			ext = ""
		}
		if len(runes) > maxBase {
			runes = runes[:maxBase]
		}
		clean = string(runes) + ext
	}
	return clean
}

func buildContentDisposition(dispType, filename string) string {
	var ascii strings.Builder
	for _, r := range filename {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	fallback := ascii.String()
	if fallback == "" {
		fallback = "download"
	}
	encoded := url.PathEscape(filename)
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, dispType, fallback, encoded)
}

func detectDevice(ua string) string {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "iphone"):
		return "iPhone"
	case strings.Contains(u, "ipad"):
		return "iPad"
	case strings.Contains(u, "android"):
		return "Android"
	case strings.Contains(u, "windows"):
		return "Windows"
	case strings.Contains(u, "macintosh") || strings.Contains(u, "mac os x"):
		return "macOS"
	case strings.Contains(u, "linux"):
		return "Linux"
	case strings.Contains(u, "curl/"):
		return "CLI"
	default:
		return ""
	}
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
