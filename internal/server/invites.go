package server

import (
	"crypto/sha256"
	"errors"
	"html/template"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tooko/internal/auth"
	"tooko/internal/config"
	"tooko/internal/store"
)

const joinPageCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; form-action 'self'; frame-ancestors 'none'"

var (
	dynamicSpaceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	errJoinSpaceTaken     = errors.New("join space id is unavailable")
	errJoinPasswordUsed   = errors.New("join password is unavailable")
)

type joinFormData struct {
	Lang          string
	Token         string
	SpaceID       string
	Title         string
	Heading       string
	Subtitle      string
	SpaceLabel    string
	SpaceHint     string
	PasswordLabel string
	PasswordHint  string
	ConfirmLabel  string
	SubmitLabel   string
	RetentionHint string
	ErrorZh       string
	ErrorEn       string
}

type joinMessageData struct {
	Lang      string
	Title     string
	MessageZh string
	MessageEn string
}

var joinFormTmpl = template.Must(template.New("join-form").Parse(`<!DOCTYPE html>
<html lang="{{if eq .Lang "zh"}}zh-CN{{else}}en{{end}}">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta name="color-scheme" content="light dark" />
  <title>{{.Title}}</title>
  <link rel="icon" type="image/png" href="/icon-192.png" />
  <style>
    :root { --bg:#f8f8f7; --surface:#fff; --border:#e5e5e2; --text:#1a1a19; --muted:#8c8c87; --accent:#2f6a8e; --danger:#b4534b; }
    @media (prefers-color-scheme: dark) {
      :root { --bg:#141414; --surface:#1b1b1b; --border:#2c2c2c; --text:#ebebea; --muted:#777; --accent:#629cc0; --danger:#d58a82; }
    }
    * { box-sizing: border-box; }
    body { margin:0; min-height:100vh; min-height:100dvh; display:flex; align-items:center; justify-content:center; padding:24px; background:var(--bg); color:var(--text); font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif; font-size:14px; }
    .card { width:100%; max-width:340px; background:var(--surface); border:1px solid var(--border); border-radius:14px; padding:28px 24px 24px; text-align:center; }
    .logo { width:64px; height:64px; border-radius:14px; object-fit:cover; display:block; margin:0 auto 12px; }
    h1 { margin:0 0 6px; font-size:18px; font-weight:600; letter-spacing:-0.01em; }
    .sub { margin:0 0 18px; color:var(--muted); font-size:12.5px; }
    .field { text-align:left; margin-top:12px; }
    .field label { display:block; margin-bottom:5px; color:var(--muted); font-size:12px; }
    .field input { width:100%; height:38px; padding:0 12px; border:1px solid var(--border); border-radius:8px; background:var(--bg); color:var(--text); font-family:inherit; font-size:14px; outline:none; }
    .field input:focus { border-color:var(--accent); }
    .hint { margin-top:5px; color:var(--muted); font-size:11.5px; line-height:1.45; }
    .error { margin-top:10px; color:var(--danger); font-size:12.5px; text-align:left; line-height:1.45; }
    .error-en { margin-top:3px; opacity:.85; }
    button { width:100%; height:38px; margin-top:16px; border:none; border-radius:8px; background:var(--accent); color:#fff; font-family:inherit; font-size:14px; font-weight:500; cursor:pointer; }
    .retention { margin-top:12px; color:var(--muted); font-size:11.5px; }
  </style>
</head>
<body>
  <main class="card">
    <img class="logo" src="/icon-192.png" alt="Tooko" />
    <h1>{{.Heading}}</h1>
    <p class="sub">{{.Subtitle}}</p>
    <form method="post" action="/join/{{.Token}}" autocomplete="off">
      <div class="field">
        <label for="spaceId">{{.SpaceLabel}}</label>
        <input id="spaceId" name="spaceId" type="text" value="{{.SpaceID}}" pattern="[a-z0-9][a-z0-9_-]{0,31}" maxlength="32" autocapitalize="none" spellcheck="false" required />
        <div class="hint">{{.SpaceHint}}</div>
      </div>
      <div class="field">
        <label for="password">{{.PasswordLabel}}</label>
        <input id="password" name="password" type="password" minlength="8" maxlength="256" autocomplete="new-password" required />
        <div class="hint">{{.PasswordHint}}</div>
      </div>
      <div class="field">
        <label for="confirmPassword">{{.ConfirmLabel}}</label>
        <input id="confirmPassword" name="confirmPassword" type="password" minlength="8" maxlength="256" autocomplete="new-password" required />
      </div>
      {{if or .ErrorZh .ErrorEn}}
      <div class="error" role="alert">
        {{if .ErrorZh}}<div>{{.ErrorZh}}</div>{{end}}
        {{if .ErrorEn}}<div class="error-en">{{.ErrorEn}}</div>{{end}}
      </div>
      {{end}}
      <button type="submit">{{.SubmitLabel}}</button>
    </form>
    <div class="retention">{{.RetentionHint}}</div>
  </main>
</body>
</html>`))

var joinMessageTmpl = template.Must(template.New("join-message").Parse(`<!DOCTYPE html>
<html lang="{{if eq .Lang "zh"}}zh-CN{{else}}en{{end}}">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta name="color-scheme" content="light dark" />
  <title>{{.Title}}</title>
  <link rel="icon" type="image/png" href="/icon-192.png" />
  <style>
    :root { --bg:#f8f8f7; --surface:#fff; --border:#e5e5e2; --text:#1a1a19; --muted:#8c8c87; }
    @media (prefers-color-scheme: dark) {
      :root { --bg:#141414; --surface:#1b1b1b; --border:#2c2c2c; --text:#ebebea; --muted:#777; }
    }
    * { box-sizing: border-box; }
    body { margin:0; min-height:100vh; min-height:100dvh; display:flex; align-items:center; justify-content:center; padding:24px; background:var(--bg); color:var(--text); font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif; font-size:14px; }
    .card { width:100%; max-width:340px; padding:28px 24px; background:var(--surface); border:1px solid var(--border); border-radius:14px; text-align:center; }
    img { width:56px; height:56px; border-radius:12px; display:block; margin:0 auto 14px; }
    .zh { margin:0 0 6px; font-size:15px; font-weight:500; }
    .en { margin:0; color:var(--muted); font-size:13px; line-height:1.5; }
  </style>
</head>
<body>
  <main class="card">
    <img src="/icon-192.png" alt="Tooko" />
    <p class="zh">{{.MessageZh}}</p>
    <p class="en">{{.MessageEn}}</p>
  </main>
</body>
</html>`))

func (s *Server) canManageInvites(p auth.Principal) bool {
	return p.SpaceID == config.DefaultSpaceID &&
		(p.Source == "cookie" || p.Source == "bearer") &&
		strings.TrimSpace(s.cfg.Password) != ""
}

func setJoinPageHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Security-Policy", joinPageCSP)
}

func joinTokenHash(token string) [32]byte {
	return sha256.Sum256([]byte(token))
}

func renderJoinMessage(w http.ResponseWriter, r *http.Request, status int, messageZh, messageEn string) {
	setJoinPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	data := joinMessageData{
		Lang:      detectShareLang(r),
		Title:     "Tooko",
		MessageZh: messageZh,
		MessageEn: messageEn,
	}
	if err := joinMessageTmpl.Execute(w, data); err != nil {
		log.Printf("render join message page: %v", err)
	}
}

func renderJoinForm(w http.ResponseWriter, r *http.Request, status int, token string, inv *store.SpaceInvite, spaceID, errorZh, errorEn string) {
	setJoinPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	lang := detectShareLang(r)
	data := joinFormData{
		Lang:    lang,
		Token:   token,
		SpaceID: spaceID,
		ErrorZh: errorZh,
		ErrorEn: errorEn,
	}
	if lang == "zh" {
		data.Title = "加入 Tooko"
		data.Heading = "加入专属空间"
		data.Subtitle = "设置空间名称和访问密码"
		data.SpaceLabel = "空间名称"
		data.SpaceHint = "小写字母、数字、- 或 _，1–32 位"
		data.PasswordLabel = "访问密码"
		data.PasswordHint = "至少 8 个字符"
		data.ConfirmLabel = "确认密码"
		data.SubmitLabel = "创建并进入"
		if inv.FileRetentionDays == 0 {
			data.RetentionHint = "文件永久保留"
		} else {
			data.RetentionHint = "文件默认保留 " + strconv.Itoa(inv.FileRetentionDays) + " 天"
		}
	} else {
		data.Title = "Join Tooko"
		data.Heading = "Create your space"
		data.Subtitle = "Choose a space name and access password"
		data.SpaceLabel = "Space name"
		data.SpaceHint = "Lowercase letters, digits, - or _, 1–32 characters"
		data.PasswordLabel = "Access password"
		data.PasswordHint = "At least 8 characters"
		data.ConfirmLabel = "Confirm password"
		data.SubmitLabel = "Create and enter"
		if inv.FileRetentionDays == 0 {
			data.RetentionHint = "Files are kept permanently"
		} else {
			data.RetentionHint = "Files are kept for " + strconv.Itoa(inv.FileRetentionDays) + " days by default"
		}
	}

	w.WriteHeader(status)
	if err := joinFormTmpl.Execute(w, data); err != nil {
		log.Printf("render join form page: %v", err)
	}
}

func (s *Server) handleJoinPage(w http.ResponseWriter, r *http.Request) {
	if !s.auth.Enabled() {
		renderJoinMessage(w, r, http.StatusGone, "邀请链接已失效或已被使用", "This invite link has expired or was already used")
		return
	}
	token := r.PathValue("token")
	hash := joinTokenHash(token)
	inv, err := s.store.GetActiveSpaceInviteByHash(hash[:], time.Now().UnixMilli())
	if err != nil {
		log.Printf("get active space invite error: %v", err)
		renderJoinMessage(w, r, http.StatusInternalServerError, "暂时无法处理邀请，请稍后再试", "The invite could not be loaded. Please try again later.")
		return
	}
	if inv == nil {
		renderJoinMessage(w, r, http.StatusGone, "邀请链接已失效或已被使用", "This invite link has expired or was already used")
		return
	}
	renderJoinForm(w, r, http.StatusOK, token, inv, inv.SuggestedSpaceID, "", "")
}

func (s *Server) handleJoinSubmit(w http.ResponseWriter, r *http.Request) {
	setJoinPageHeaders(w)
	if !s.isSameOriginRequest(r) {
		renderJoinMessage(w, r, http.StatusForbidden, "请求来源无效", "Invalid request origin")
		return
	}
	release, ok := s.auth.BeginLoginAttempt(r)
	if !ok {
		renderJoinMessage(w, r, http.StatusTooManyRequests, "尝试次数过多，请稍后再试", "Too many attempts. Please try again later.")
		return
	}
	defer release()
	if !s.auth.Enabled() {
		renderJoinMessage(w, r, http.StatusGone, "邀请链接已失效或已被使用", "This invite link has expired or was already used")
		return
	}

	token := r.PathValue("token")
	hash := joinTokenHash(token)
	nowMs := time.Now().UnixMilli()

	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := r.ParseForm(); err != nil {
		s.auth.RecordLoginFailure(r)
		renderJoinMessage(w, r, http.StatusBadRequest, "请求格式错误", "Invalid form submission")
		return
	}

	inv, err := s.store.GetActiveSpaceInviteByHash(hash[:], nowMs)
	if err != nil {
		log.Printf("get active space invite error: %v", err)
		renderJoinMessage(w, r, http.StatusInternalServerError, "暂时无法处理邀请，请稍后再试", "The invite could not be loaded. Please try again later.")
		return
	}
	if inv == nil {
		s.auth.RecordLoginFailure(r)
		renderJoinMessage(w, r, http.StatusGone, "邀请链接已失效或已被使用", "This invite link has expired or was already used")
		return
	}

	spaceID := strings.TrimSpace(r.PostForm.Get("spaceId"))
	password := r.PostForm.Get("password")
	confirmPassword := r.PostForm.Get("confirmPassword")
	formSpaceID := spaceID
	if !dynamicSpaceIDPattern.MatchString(spaceID) || spaceID == config.DefaultSpaceID {
		if formSpaceID == "" || len(formSpaceID) > 32 {
			formSpaceID = inv.SuggestedSpaceID
		}
		s.auth.RecordLoginFailure(r)
		renderJoinForm(w, r, http.StatusBadRequest, token, inv, formSpaceID,
			"空间名称需为 1–32 位小写字母、数字、- 或 _",
			"Space name must be 1–32 lowercase letters, digits, - or _")
		return
	}
	if password != confirmPassword {
		s.auth.RecordLoginFailure(r)
		renderJoinForm(w, r, http.StatusBadRequest, token, inv, formSpaceID,
			"两次输入的密码不一致",
			"Passwords do not match")
		return
	}
	if err := auth.ValidateDynamicPassword(password); err != nil {
		s.auth.RecordLoginFailure(r)
		renderJoinForm(w, r, http.StatusBadRequest, token, inv, formSpaceID,
			"密码需至少 8 个字符，且不超过 256 字节",
			"Password must contain at least 8 characters and be no more than 256 bytes")
		return
	}

	var created *store.DynamicSpace
	err = s.auth.WithCredentialLock(func() error {
		active, err := s.store.GetActiveSpaceInviteByHash(hash[:], time.Now().UnixMilli())
		if err != nil {
			return err
		}
		if active == nil {
			return store.ErrInviteUnavailable
		}
		if s.auth.HasSpace(spaceID) {
			return errJoinSpaceTaken
		}
		hasData, err := s.store.SpaceHasData(spaceID)
		if err != nil {
			return err
		}
		if hasData {
			return errJoinSpaceTaken
		}
		if !s.auth.CheckPasswordAvailableContext(r.Context(), password) {
			return errJoinPasswordUsed
		}
		passwordHash, passwordSalt, passwordIters, err := auth.HashDynamicPassword(password)
		if err != nil {
			return err
		}
		redeemNow := time.Now().UnixMilli()
		redeemed, err := s.store.RedeemSpaceInvite(hash[:], store.DynamicSpace{
			SpaceID:        spaceID,
			PasswordHash:   passwordHash,
			PasswordSalt:   passwordSalt,
			PasswordIters:  passwordIters,
			PasswordAlgo:   "pbkdf2-sha256-v1",
			SessionVersion: 1,
			CreatedAt:      redeemNow,
			UpdatedAt:      redeemNow,
		}, redeemNow)
		if err != nil {
			return err
		}
		if err := s.auth.UpsertDynamicSpace(*redeemed); err != nil {
			return err
		}
		created = redeemed
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, errJoinSpaceTaken), errors.Is(err, store.ErrSpaceExists), errors.Is(err, store.ErrSpaceHasOrphanData):
			s.auth.RecordLoginFailure(r)
			renderJoinForm(w, r, http.StatusBadRequest, token, inv, formSpaceID,
				"该空间名称已被使用，请换一个",
				"This space name is already in use. Please choose another.")
		case errors.Is(err, errJoinPasswordUsed):
			s.auth.RecordLoginFailure(r)
			renderJoinForm(w, r, http.StatusBadRequest, token, inv, formSpaceID,
				"该密码不可用，请更换一个更强的密码",
				"That password is unavailable. Please choose a stronger one.")
		case errors.Is(err, store.ErrInviteUnavailable):
			s.auth.RecordLoginFailure(r)
			renderJoinMessage(w, r, http.StatusGone, "邀请链接已失效或已被使用", "This invite link has expired or was already used")
		default:
			log.Printf("redeem space invite error: %v", err)
			renderJoinMessage(w, r, http.StatusInternalServerError, "暂时无法处理邀请，请稍后再试", "The invite could not be processed. Please try again later.")
		}
		return
	}

	s.auth.ClearLoginFailures(r)
	s.auth.SetSessionCookie(w, r, created.SpaceID)
	s.hub.Broadcast(config.DefaultSpaceID, "spaces:changed", map[string]any{
		"spaceId":  created.SpaceID,
		"disabled": false,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.canManageInvites(p) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req struct {
		SuggestedSpaceID  string `json:"suggestedSpaceId"`
		FileRetentionDays *int   `json:"fileRetentionDays"`
		TTLHours          *int   `json:"ttlHours"`
	}
	if err := decodeOptionalJSON(w, r, &req, 4096); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	retentionDays := 7
	if req.FileRetentionDays != nil {
		retentionDays = *req.FileRetentionDays
	}
	switch retentionDays {
	case 0, 7, 30, 90:
	default:
		writeError(w, http.StatusBadRequest, "无效的保留天数")
		return
	}
	ttlHours := 24
	if req.TTLHours != nil {
		ttlHours = *req.TTLHours
	}
	switch ttlHours {
	case 1, 24, 168:
	default:
		writeError(w, http.StatusBadRequest, "无效的邀请有效期")
		return
	}
	suggestedSpaceID := strings.TrimSpace(req.SuggestedSpaceID)
	if suggestedSpaceID != "" {
		if suggestedSpaceID == config.DefaultSpaceID || !dynamicSpaceIDPattern.MatchString(suggestedSpaceID) {
			writeError(w, http.StatusBadRequest, "无效的空间名称")
			return
		}
	}

	now := time.Now()
	token := randomHex(16)
	tokenHash := joinTokenHash(token)
	inv, err := s.store.CreateSpaceInvite(
		tokenHash[:],
		suggestedSpaceID,
		retentionDays,
		now.UnixMilli(),
		now.Add(time.Duration(ttlHours)*time.Hour).UnixMilli(),
	)
	if err != nil {
		log.Printf("create space invite error: %v", err)
		writeError(w, http.StatusInternalServerError, "创建邀请失败")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":                inv.ID,
		"path":              "/join/" + token,
		"suggestedSpaceId":  inv.SuggestedSpaceID,
		"fileRetentionDays": inv.FileRetentionDays,
		"expiresAt":         inv.ExpiresAt,
	})
}

func (s *Server) handleListInvites(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.canManageInvites(p) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	invites, err := s.store.ListActiveSpaceInvites(time.Now().UnixMilli())
	if err != nil {
		log.Printf("list space invites error: %v", err)
		writeError(w, http.StatusInternalServerError, "加载失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (s *Server) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.canManageInvites(p) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的邀请 ID")
		return
	}
	revoked, err := s.store.RevokeSpaceInvite(id, time.Now().UnixMilli())
	if err != nil {
		log.Printf("revoke space invite error: %v", err)
		writeError(w, http.StatusInternalServerError, "撤销失败")
		return
	}
	if !revoked {
		writeError(w, http.StatusNotFound, "邀请不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleAdminPatchSpaceStatus(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.canManageInvites(p) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	spaceID := r.PathValue("spaceId")
	if spaceID == config.DefaultSpaceID {
		writeError(w, http.StatusBadRequest, "默认空间不可停用")
		return
	}
	if !s.auth.IsDynamicSpace(spaceID) {
		writeError(w, http.StatusNotFound, "空间不存在")
		return
	}

	var req struct {
		Disabled *bool `json:"disabled"`
	}
	if err := decodeOptionalJSON(w, r, &req, 4096); err != nil || req.Disabled == nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	var updated *store.DynamicSpace
	err := s.auth.WithCredentialLock(func() error {
		next, err := s.store.SetDynamicSpaceDisabled(spaceID, *req.Disabled, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		if err := s.auth.UpsertDynamicSpace(*next); err != nil {
			return err
		}
		updated = next
		if updated.Disabled {
			s.hub.DisconnectSpace(spaceID)
		}
		s.hub.Broadcast(config.DefaultSpaceID, "spaces:changed", map[string]any{
			"spaceId":  spaceID,
			"disabled": updated.Disabled,
		})
		return nil
	})
	if errors.Is(err, store.ErrSpaceNotFound) {
		writeError(w, http.StatusNotFound, "空间不存在")
		return
	}
	if err != nil {
		log.Printf("update dynamic space status error: %v", err)
		writeError(w, http.StatusInternalServerError, "更新失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spaceId":  spaceID,
		"disabled": updated.Disabled,
	})
}
