package server

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"tooko/internal/auth"
	"tooko/internal/config"
)

func (s *Server) effectivePolicy(spaceID string) (fileRetentionDays int, maxStorageMB int64) {
	fileRetentionDays, maxStorageMB, _ = s.cfg.BaseSpacePolicy(spaceID)
	override, err := s.store.GetSpacePolicyOverride(spaceID)
	if err != nil {
		log.Printf("get space policy override %q: %v", spaceID, err)
		return fileRetentionDays, maxStorageMB
	}
	if override != nil {
		if override.FileRetentionDays != nil {
			fileRetentionDays = *override.FileRetentionDays
		}
		if override.MaxStorageMB != nil {
			maxStorageMB = *override.MaxStorageMB
		}
	}
	return fileRetentionDays, maxStorageMB
}

func (s *Server) isAdminPrincipal(p auth.Principal) bool {
	if p.SpaceID != config.DefaultSpaceID {
		return false
	}
	if s.auth.MultiSpace() {
		return p.Source != "open"
	}
	return true
}

func (s *Server) isConfiguredSpace(spaceID string) bool {
	if _, _, ok := s.cfg.BaseSpacePolicy(spaceID); ok {
		return true
	}
	return s.auth.HasSpace(spaceID)
}

func (s *Server) configuredSpaceIDs() []string {
	seen := map[string]struct{}{}
	ids := make([]string, 0, len(s.cfg.Spaces)+len(s.auth.AllSpaceIDs())+1)
	add := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	add(config.DefaultSpaceID)
	for _, sp := range s.cfg.Spaces {
		add(sp.ID)
	}
	for _, id := range s.auth.AllSpaceIDs() {
		add(id)
	}
	return ids
}

func policyPayload(spaceID string, fileRetentionDays int, maxStorageMB int64) map[string]any {
	return map[string]any{
		"spaceId":           spaceID,
		"fileRetentionDays": fileRetentionDays,
		"maxStorageMB":      maxStorageMB,
	}
}

func (s *Server) handleStorageSummary(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	summary, err := ss.StorageSummary(6)
	if err != nil {
		log.Printf("storage summary error: %v", err)
		writeError(w, http.StatusInternalServerError, "加载失败")
		return
	}
	fileRetentionDays, maxStorageMB := s.effectivePolicy(p.SpaceID)
	isAdmin := s.isAdminPrincipal(p)
	resp := map[string]any{
		"totalBytes": summary.TotalBytes,
		"images":     summary.Images,
		"files":      summary.Files,
		"kept":       summary.Kept,
		"expirable":  summary.Expirable,
		"largest":    summary.Largest,
		"policy": map[string]any{
			"fileRetentionDays": fileRetentionDays,
			"maxStorageMB":      maxStorageMB,
		},
		"isAdmin":   isAdmin,
		"canInvite": s.canManageInvites(p),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdateOwnPolicy(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var raw struct {
		FileRetentionDays json.RawMessage `json:"fileRetentionDays"`
		ApplyExisting     bool            `json:"applyExisting"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	var retentionDays *int
	clearRetention := false
	if len(raw.FileRetentionDays) > 0 {
		if strings.TrimSpace(string(raw.FileRetentionDays)) == "null" {
			clearRetention = true
		} else {
			var days int
			if err := json.Unmarshal(raw.FileRetentionDays, &days); err != nil || days < 0 || days > 36500 {
				writeError(w, http.StatusBadRequest, "无效的保留天数")
				return
			}
			retentionDays = &days
		}
	}

	nowMs := time.Now().UnixMilli()
	baseDays, _, _ := s.cfg.BaseSpacePolicy(p.SpaceID)
	effDays, updated, err := s.store.SetSpacePolicyAndApply(
		p.SpaceID, retentionDays, nil, clearRetention, false, baseDays, raw.ApplyExisting, nowMs,
	)
	if err != nil {
		log.Printf("set own space policy override error: %v", err)
		writeError(w, http.StatusInternalServerError, "更新失败")
		return
	}
	_, effQuota := s.effectivePolicy(p.SpaceID)

	payload := policyPayload(p.SpaceID, effDays, effQuota)
	payload["appliedExisting"] = updated
	s.hub.Broadcast(p.SpaceID, "policy:changed", payload)
	if raw.ApplyExisting {
		s.hub.Broadcast(p.SpaceID, "storage:changed", map[string]any{"appliedExisting": updated})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy": map[string]any{
			"fileRetentionDays": effDays,
			"maxStorageMB":      effQuota,
		},
		"updatedExisting": updated,
	})
}

func (s *Server) handlePurgeExpirable(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ids, paths, deletedBytes, err := ss.DeleteExpirableAttachments()
	if err != nil {
		log.Printf("purge expirable attachments error: %v", err)
		writeError(w, http.StatusInternalServerError, "清理失败")
		return
	}
	for _, filePath := range paths {
		if err := s.store.RemoveFile(filePath); err != nil {
			log.Printf("remove file %q: %v", filePath, err)
		}
	}
	if len(ids) > 0 {
		s.hub.Broadcast(p.SpaceID, "messages:cleaned", map[string]any{"ids": ids})
		s.hub.Broadcast(p.SpaceID, "storage:changed", map[string]any{"deletedBytes": deletedBytes})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":      len(ids),
		"deletedBytes": deletedBytes,
		"ids":          ids,
	})
}

func (s *Server) handlePatchMessageExpiry(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		ExtendDays int  `json:"extendDays"`
		Permanent  bool `json:"permanent"`
		Reset      bool `json:"reset"`
		SetDays    *int `json:"setDays"`
	}
	if err := decodeOptionalJSON(w, r, &req, 4096); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	existing, err := ss.GetMessage(id)
	if err != nil {
		log.Printf("get message for expiry error: %v", err)
		writeError(w, http.StatusInternalServerError, "读取失败")
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "消息不存在")
		return
	}
	if existing.FilePath == "" {
		writeError(w, http.StatusBadRequest, "仅附件支持调整保留时间")
		return
	}

	effectiveDays, _ := s.effectivePolicy(p.SpaceID)
	nowMs := time.Now().UnixMilli()

	if req.Reset {
		days := effectiveDays
		if days <= 0 {
			days = s.cfg.FileRetentionDays
			if days <= 0 {
				days = 7
			}
		}
		v := nowMs + int64(days)*86400000
		target := &v
		updated, err := ss.UpdateMessageExpiry(id, target, nowMs)
		if err != nil {
			log.Printf("reset message expiry error: %v", err)
			writeError(w, http.StatusInternalServerError, "更新失败")
			return
		}
		if updated == nil {
			writeError(w, http.StatusNotFound, "消息不存在")
			return
		}
		s.hub.Broadcast(p.SpaceID, "message:updated", updated)
		writeJSON(w, http.StatusOK, updated)
		return
	}

	if req.SetDays != nil {
		if *req.SetDays < 0 || *req.SetDays > 3650 {
			writeError(w, http.StatusBadRequest, "无效的保留天数")
			return
		}
		var target *int64
		if *req.SetDays > 0 {
			v := nowMs + int64(*req.SetDays)*86400000
			target = &v
		}
		updated, err := ss.UpdateMessageExpiry(id, target, nowMs)
		if err != nil {
			log.Printf("set message expiry error: %v", err)
			writeError(w, http.StatusInternalServerError, "更新失败")
			return
		}
		if updated == nil {
			writeError(w, http.StatusNotFound, "消息不存在")
			return
		}
		s.hub.Broadcast(p.SpaceID, "message:updated", updated)
		writeJSON(w, http.StatusOK, updated)
		return
	}

	if req.Permanent {
		if existing.ExpiresAt == nil {
			writeJSON(w, http.StatusOK, existing)
			return
		}
		updated, err := ss.UpdateMessageExpiry(id, nil, nowMs)
		if err != nil {
			log.Printf("update permanent expiry error: %v", err)
			writeError(w, http.StatusInternalServerError, "更新失败")
			return
		}
		if updated == nil {
			writeError(w, http.StatusNotFound, "消息不存在")
			return
		}
		s.hub.Broadcast(p.SpaceID, "message:updated", updated)
		writeJSON(w, http.StatusOK, updated)
		return
	}

	if req.ExtendDays <= 0 {
		writeError(w, http.StatusBadRequest, "无效的保留天数")
		return
	}
	if req.ExtendDays > 3650 {
		req.ExtendDays = 3650
	}
	if existing.ExpiresAt == nil {
		writeJSON(w, http.StatusOK, existing)
		return
	}

	updated, err := ss.ExtendMessageExpiry(id, req.ExtendDays, nowMs)
	if err != nil {
		log.Printf("update message expiry error: %v", err)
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

func (s *Server) handleAdminStorage(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.isAdminPrincipal(p) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	overrides, err := s.store.ListSpacePolicyOverrides()
	if err != nil {
		log.Printf("list space policy overrides error: %v", err)
		writeError(w, http.StatusInternalServerError, "加载失败")
		return
	}
	usedBytes, err := s.store.SpaceUsedBytesMap()
	if err != nil {
		log.Printf("space used bytes map error: %v", err)
		writeError(w, http.StatusInternalServerError, "加载失败")
		return
	}
	spaceIDs := s.configuredSpaceIDs()
	spaces := make([]map[string]any, 0, len(spaceIDs))
	for _, spaceID := range spaceIDs {
		source := "dynamic"
		if spaceID == config.DefaultSpaceID {
			source = "default"
		} else if _, _, ok := s.cfg.BaseSpacePolicy(spaceID); ok {
			source = "env"
		}
		days, maxMB, _ := s.cfg.BaseSpacePolicy(spaceID)
		hasRetentionOverride := false
		hasQuotaOverride := false
		if ov, ok := overrides[spaceID]; ok {
			if ov.FileRetentionDays != nil {
				days = *ov.FileRetentionDays
				hasRetentionOverride = true
			}
			if ov.MaxStorageMB != nil {
				maxMB = *ov.MaxStorageMB
				hasQuotaOverride = true
			}
		}
		spaces = append(spaces, map[string]any{
			"spaceId":              spaceID,
			"source":               source,
			"disabled":             s.auth.IsSpaceDisabled(spaceID),
			"fileRetentionDays":    days,
			"maxStorageMB":         maxMB,
			"hasRetentionOverride": hasRetentionOverride,
			"hasQuotaOverride":     hasQuotaOverride,
			"usedBytes":            usedBytes[spaceID],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spaces": spaces,
	})
}

func (s *Server) handleAdminPatchSpacePolicy(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.spaceFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.isAdminPrincipal(p) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	spaceID := r.PathValue("spaceId")
	if !s.isConfiguredSpace(spaceID) {
		writeError(w, http.StatusNotFound, "空间不存在")
		return
	}

	var raw struct {
		FileRetentionDays json.RawMessage `json:"fileRetentionDays"`
		MaxStorageMB      json.RawMessage `json:"maxStorageMB"`
		ApplyExisting     bool            `json:"applyExisting"`
	}
	if err := decodeOptionalJSON(w, r, &raw, 4096); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	var retentionDays *int
	var maxStorageMB *int64
	clearRetention := false
	clearMaxStorage := false
	if len(raw.FileRetentionDays) > 0 {
		if strings.TrimSpace(string(raw.FileRetentionDays)) == "null" {
			clearRetention = true
		} else {
			var days int
			if err := json.Unmarshal(raw.FileRetentionDays, &days); err != nil || days < 0 || days > 36500 {
				writeError(w, http.StatusBadRequest, "无效的保留天数")
				return
			}
			retentionDays = &days
		}
	}
	if len(raw.MaxStorageMB) > 0 {
		if strings.TrimSpace(string(raw.MaxStorageMB)) == "null" {
			clearMaxStorage = true
		} else {
			var mb int64
			if err := json.Unmarshal(raw.MaxStorageMB, &mb); err != nil || mb < 0 || mb > config.MaxStorageMBLimit {
				writeError(w, http.StatusBadRequest, "无效的容量上限")
				return
			}
			maxStorageMB = &mb
		}
	}

	nowMs := time.Now().UnixMilli()
	baseDays, _, _ := s.cfg.BaseSpacePolicy(spaceID)
	days, applied, err := s.store.SetSpacePolicyAndApply(
		spaceID, retentionDays, maxStorageMB, clearRetention, clearMaxStorage, baseDays, raw.ApplyExisting, nowMs,
	)
	if err != nil {
		log.Printf("set space policy override error: %v", err)
		writeError(w, http.StatusInternalServerError, "更新失败")
		return
	}
	_, maxMB := s.effectivePolicy(spaceID)
	hasRetentionOverride := false
	hasQuotaOverride := false
	if ov, err := s.store.GetSpacePolicyOverride(spaceID); err == nil && ov != nil {
		hasRetentionOverride = ov.FileRetentionDays != nil
		hasQuotaOverride = ov.MaxStorageMB != nil
	}

	payload := policyPayload(spaceID, days, maxMB)
	payload["appliedExisting"] = applied
	s.hub.Broadcast(spaceID, "policy:changed", payload)
	if applied > 0 {
		s.hub.Broadcast(spaceID, "storage:changed", map[string]any{"appliedExisting": applied})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spaceId":              spaceID,
		"fileRetentionDays":    days,
		"maxStorageMB":         maxMB,
		"hasRetentionOverride": hasRetentionOverride,
		"hasQuotaOverride":     hasQuotaOverride,
		"appliedExisting":      applied,
	})
}
