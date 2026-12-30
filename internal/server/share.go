package server

import (
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"tooko/internal/store"
)

const sharePageCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'"

type shareAttachmentData struct {
	ID       int64
	Type     string
	FileName string
	SizeText string
}

type sharePageData struct {
	Lang         string
	Title        string
	Badge        string
	CopyText     string
	CopiedText   string
	DownloadImg  string
	DownloadFile string
	Token        string
	Msg          *store.Message
	SizeText     string
	Attachments  []shareAttachmentData
}

type shareExpiredData struct {
	Lang    string
	Message string
}

var sharePageTmpl = template.Must(template.New("share").Parse(`<!DOCTYPE html>
<html lang="{{if eq .Lang "zh"}}zh-CN{{else}}en{{end}}">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>{{.Title}}</title>
  <link rel="icon" type="image/png" href="/favicon.png" />
  <style>
    :root { --bg:#f8f8f7; --surface:#fff; --subtle:#f2f2f0; --border:#e5e5e2; --text:#1a1a19; --muted:#8c8c87; --accent:#2f6a8e; }
    @media (prefers-color-scheme: dark) {
      :root { --bg:#141414; --surface:#1b1b1b; --subtle:#232323; --border:#2c2c2c; --text:#ebebea; --muted:#777; --accent:#629cc0; }
    }
    * { box-sizing: border-box; }
    body { margin:0; padding:24px 16px; background:var(--bg); color:var(--text); font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif; font-size:14.5px; line-height:1.6; }
    .wrap { max-width:680px; margin:0 auto; }
    .head { display:flex; align-items:center; justify-content:space-between; gap:12px; margin-bottom:12px; font-size:13px; color:var(--muted); }
    .brand { display:flex; align-items:center; gap:8px; color:var(--text); font-weight:600; font-size:14.5px; flex-shrink:0; }
    .brand img { width:22px; height:22px; border-radius:5px; }
    .card { background:var(--surface); border:1px solid var(--border); border-radius:10px; padding:16px; }
    .text { white-space:pre-wrap; word-break:break-word; margin:0; }
    .img { display:block; max-width:100%; max-height:70vh; margin:0 auto; border-radius:6px; border:1px solid var(--border); }
    .file-title { font-weight:600; word-break:break-all; margin-bottom:4px; }
    .sub { font-size:12.5px; color:var(--muted); }
    .actions { margin-top:14px; display:flex; gap:8px; }
    .btn { display:inline-block; padding:6px 14px; border-radius:7px; border:none; background:var(--accent); color:#fff; font-size:13px; font-family:inherit; text-decoration:none; cursor:pointer; }
    .multi-remark { margin-bottom:12px; }
    .multi-list { display:flex; flex-direction:column; gap:12px; }
    .att-card { display:flex; flex-direction:column; gap:8px; }
    .att-img { width:auto; max-height:280px; margin:0; }
    .att-row { display:flex; align-items:center; justify-content:space-between; gap:12px; }
    .att-info { min-width:0; }
    .att-info .file-title { margin-bottom:2px; }
    .att-btn { flex-shrink:0; }
  </style>
</head>
<body>
  <div class="wrap">
    <div class="head">
      <span class="brand"><img src="/icon-192.png" alt="" />Tooko</span>
      <span>{{.Badge}}</span>
    </div>
    <div class="card">
      {{- if or (eq .Msg.Type "text") (eq .Msg.Type "todo")}}
      <div id="content" class="text">{{.Msg.Content}}</div>
      <div class="actions">
        <button id="copy-btn" type="button" class="btn" data-copy-label="{{.CopyText}}" data-copied-label="{{.CopiedText}}">{{.CopyText}}</button>
      </div>
      {{- else if le (len .Attachments) 1}}
        {{- if eq .Msg.Type "image"}}
        <img class="img" src="/s/{{.Token}}/file" alt="{{.Msg.FileName}}" />
        {{- if .Msg.Content}}<div class="text" style="margin-top:10px">{{.Msg.Content}}</div>{{- end}}
        <div class="actions">
          <a class="btn" href="/s/{{.Token}}/file?download=1" download>{{.DownloadImg}}</a>
        </div>
        {{- else}}
        <div class="file-title">{{.Msg.FileName}}</div>
        <div class="sub">{{.SizeText}}</div>
        {{- if .Msg.Content}}<div class="text" style="margin-top:10px">{{.Msg.Content}}</div>{{- end}}
        <div class="actions">
          <a class="btn" href="/s/{{.Token}}/file?download=1" download>{{.DownloadFile}}</a>
        </div>
        {{- end}}
      {{- else}}
      {{- if .Msg.Content}}<div class="text multi-remark">{{.Msg.Content}}</div>{{- end}}
      <div class="multi-list">
        {{- range .Attachments}}
        <div class="att-card">
          {{- if eq .Type "image"}}
          <img class="img att-img" src="/s/{{$.Token}}/file/{{.ID}}" alt="{{.FileName}}" />
          {{- end}}
          <div class="att-row">
            <div class="att-info">
              <div class="file-title">{{.FileName}}</div>
              <div class="sub">{{.SizeText}}</div>
            </div>
            <a class="btn att-btn" href="/s/{{$.Token}}/file/{{.ID}}?download=1" download>{{$.DownloadFile}}</a>
          </div>
        </div>
        {{- end}}
      </div>
      {{- end}}
    </div>
  </div>
  <script>
    var btn = document.getElementById('copy-btn');
    if (btn) {
      var copyLabel = btn.getAttribute('data-copy-label');
      var copiedLabel = btn.getAttribute('data-copied-label');
      btn.addEventListener('click', function () {
        var txt = document.getElementById('content').textContent;
        if (navigator.clipboard && window.isSecureContext) {
          navigator.clipboard.writeText(txt).then(done);
        } else {
          var ta = document.createElement('textarea');
          ta.value = txt; document.body.appendChild(ta); ta.select();
          document.execCommand('copy'); ta.remove(); done();
        }
        function done() { btn.textContent = copiedLabel; setTimeout(function(){ btn.textContent = copyLabel; }, 1500); }
      });
    }
  </script>
</body>
</html>`))

var shareExpiredTmpl = template.Must(template.New("share-expired").Parse(`<!DOCTYPE html>
<html lang="{{if eq .Lang "zh"}}zh-CN{{else}}en{{end}}">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Tooko</title>
  <style>
    body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center; padding:24px; background:#f8f8f7; color:#777; font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif; font-size:14px; text-align:center; }
    @media (prefers-color-scheme: dark) { body { background:#141414; color:#888; } }
  </style>
</head>
<body>{{.Message}}</body>
</html>`))

func setSharePageHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", sharePageCSP)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}

func detectShareLang(r *http.Request) string {
	queryLang := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang")))
	if strings.HasPrefix(queryLang, "zh") {
		return "zh"
	}
	if strings.HasPrefix(queryLang, "en") {
		return "en"
	}

	header := strings.ToLower(r.Header.Get("Accept-Language"))
	type preference struct {
		lang  string
		q     float64
		order int
	}
	var prefs []preference
	for i, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		pieces := strings.SplitN(part, ";", 2)
		tag := strings.TrimSpace(pieces[0])
		lang := ""
		switch {
		case strings.HasPrefix(tag, "zh"):
			lang = "zh"
		case strings.HasPrefix(tag, "en"):
			lang = "en"
		}
		if lang == "" {
			continue
		}
		weight := 1.0
		if len(pieces) == 2 {
			for _, rawParam := range strings.Split(pieces[1], ";") {
				kv := strings.SplitN(strings.TrimSpace(rawParam), "=", 2)
				if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64); err == nil {
						weight = parsed
					}
				}
			}
		}
		if weight <= 0 {
			continue
		}
		prefs = append(prefs, preference{lang: lang, q: weight, order: i})
	}
	sort.SliceStable(prefs, func(i, j int) bool {
		if prefs[i].q == prefs[j].q {
			return prefs[i].order < prefs[j].order
		}
		return prefs[i].q > prefs[j].q
	})
	if len(prefs) > 0 {
		return prefs[0].lang
	}
	if strings.Contains(header, "zh") {
		return "zh"
	}
	return "en"
}

func (s *Server) renderShareExpired(w http.ResponseWriter, r *http.Request) {
	lang := detectShareLang(r)
	message := "This share link has expired or the item was deleted"
	if lang == "zh" {
		message = "分享链接已失效或内容已删除"
	}
	setSharePageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusGone)
	if err := shareExpiredTmpl.Execute(w, shareExpiredData{Lang: lang, Message: message}); err != nil {
		log.Printf("render expired share page: %v", err)
	}
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的消息 ID")
		return
	}
	msg, err := ss.GetMessage(id)
	if err != nil || msg == nil {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}

	ttlMinutes := 10
	if r.Body != nil {
		var req struct {
			TTLMinutes int `json:"ttlMinutes"`
		}
		if err := decodeOptionalJSON(w, r, &req, 1024); err == nil && req.TTLMinutes > 0 {
			if req.TTLMinutes > 1440 {
				req.TTLMinutes = 1440
			}
			ttlMinutes = req.TTLMinutes
		}
	}

	now := time.Now()
	token := randomHex(16)
	share, created, err := ss.CreateShare(token, msg.ID, now.UnixMilli(), now.Add(time.Duration(ttlMinutes)*time.Minute).UnixMilli())
	if err != nil {
		log.Printf("create share error: %v", err)
		writeError(w, http.StatusInternalServerError, "生成分享链接失败")
		return
	}
	if !created {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":     share.Token,
		"url":       "/s/" + share.Token,
		"expiresAt": share.ExpiresAt,
	})
}

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的消息 ID")
		return
	}
	msg, err := ss.GetMessage(id)
	if err != nil {
		log.Printf("get message for shares error: %v", err)
		writeError(w, http.StatusInternalServerError, "读取失败")
		return
	}
	if msg == nil {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}

	shares, err := ss.ListSharesForMessage(id, time.Now().UnixMilli())
	if err != nil {
		log.Printf("list shares error: %v", err)
		writeError(w, http.StatusInternalServerError, "读取失败")
		return
	}
	items := make([]map[string]any, 0, len(shares))
	for _, share := range shares {
		items = append(items, map[string]any{
			"token":     share.Token,
			"url":       "/s/" + share.Token,
			"createdAt": share.CreatedAt,
			"expiresAt": share.ExpiresAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": items})
}

func (s *Server) handleRevokeMessageShares(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的消息 ID")
		return
	}
	msg, err := ss.GetMessage(id)
	if err != nil {
		log.Printf("get message for revoking shares error: %v", err)
		writeError(w, http.StatusInternalServerError, "读取失败")
		return
	}
	if msg == nil {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}
	revoked, err := ss.DeleteSharesForMessage(id)
	if err != nil {
		log.Printf("revoke message shares error: %v", err)
		writeError(w, http.StatusInternalServerError, "撤销分享失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": revoked})
}

func (s *Server) handleRevokeShare(w http.ResponseWriter, r *http.Request) {
	_, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	token := r.PathValue("token")
	revoked, err := ss.DeleteShare(token)
	if err != nil {
		log.Printf("revoke share error: %v", err)
		writeError(w, http.StatusInternalServerError, "撤销分享失败")
		return
	}
	if !revoked {
		writeError(w, http.StatusNotFound, "分享不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleViewShare(w http.ResponseWriter, r *http.Request) {
	setSharePageHeaders(w)
	token := r.PathValue("token")
	share, msg, err := s.store.ResolvePublicShare(token, time.Now().UnixMilli())
	if err != nil {
		log.Printf("resolve share error: %v", err)
		s.renderShareExpired(w, r)
		return
	}
	if share == nil || msg == nil || !s.auth.HasSpace(msg.SpaceID) || s.auth.IsSpaceDisabled(msg.SpaceID) {
		s.renderShareExpired(w, r)
		return
	}

	lang := detectShareLang(r)
	remainMin := int((share.ExpiresAt - time.Now().UnixMilli() + 59999) / 60000)
	if remainMin < 1 {
		remainMin = 1
	}
	sizeText := formatBytesHuman(msg.FileSize)
	attachments := make([]shareAttachmentData, 0, len(msg.Attachments))
	for _, att := range msg.Attachments {
		attachments = append(attachments, shareAttachmentData{
			ID:       att.ID,
			Type:     att.Type,
			FileName: att.FileName,
			SizeText: formatBytesHuman(att.FileSize),
		})
	}
	data := sharePageData{
		Lang:         lang,
		Token:        token,
		Msg:          msg,
		SizeText:     sizeText,
		Attachments:  attachments,
		CopyText:     "复制文本",
		CopiedText:   "已复制",
		DownloadImg:  fmt.Sprintf("下载原图（%s）", sizeText),
		Title:        "Tooko · 临时分享",
		Badge:        fmt.Sprintf("临时只读 · 剩余约 %d 分钟", remainMin),
		DownloadFile: "下载文件",
	}
	if lang == "en" {
		data.Title = "Tooko · Temporary share"
		data.Badge = fmt.Sprintf("Temporary read-only · ~%d min left", remainMin)
		data.CopyText = "Copy text"
		data.CopiedText = "Copied"
		data.DownloadImg = fmt.Sprintf("Download image (%s)", sizeText)
		data.DownloadFile = "Download file"
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := sharePageTmpl.Execute(w, data); err != nil {
		log.Printf("render share page: %v", err)
	}
}

func (s *Server) handleServeSharedFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token := r.PathValue("token")
	share, msg, err := s.store.ResolvePublicShare(token, time.Now().UnixMilli())
	if err != nil {
		log.Printf("resolve share error: %v", err)
		http.NotFound(w, r)
		return
	}
	if share == nil || msg == nil || !s.auth.HasSpace(msg.SpaceID) || s.auth.IsSpaceDisabled(msg.SpaceID) {
		http.NotFound(w, r)
		return
	}
	att := firstAttachmentForMessage(msg)
	if att == nil || att.FilePath == "" {
		http.NotFound(w, r)
		return
	}
	s.serveAttachmentFile(w, r, att, true)
}

func (s *Server) handleServeSharedAttachment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token := r.PathValue("token")
	attID, err := parsePathInt64(r, "attId")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	att, spaceID, err := s.store.ResolvePublicShareAttachmentWithSpace(token, attID, time.Now().UnixMilli())
	if err != nil {
		log.Printf("resolve share attachment error: %v", err)
		http.NotFound(w, r)
		return
	}
	if att == nil || att.FilePath == "" || !s.auth.HasSpace(spaceID) || s.auth.IsSpaceDisabled(spaceID) {
		http.NotFound(w, r)
		return
	}
	s.serveAttachmentFile(w, r, att, true)
}

func formatBytesHuman(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB"}
	val := float64(b)
	idx := 0
	for val >= 1024 && idx < len(units)-1 {
		val /= 1024
		idx++
	}
	if val < 10 && idx > 0 {
		return fmt.Sprintf("%.1f %s", val, units[idx])
	}
	return fmt.Sprintf("%.0f %s", val, units[idx])
}
