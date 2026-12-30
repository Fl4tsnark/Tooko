package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tooko/internal/config"
	"tooko/internal/store"
)

const (
	cookieName                 = "tooko_session"
	browserMaxCookieTTL        = 400 * 24 * time.Hour // RFC 6265bis browser cap; auto-refreshed on visit
	DynamicPBKDF2Iterations    = 210000
	dynamicPasswordAlgorithm   = "pbkdf2-sha256-v1"
	dynamicPasswordMinIters    = 10000
	dynamicPasswordHashBytes   = 32
	dynamicPasswordSaltBytes   = 16
	dynamicPasswordVerifySlots = 4
	loginFailureWindow         = 5 * time.Minute
	maxLoginFailures           = 10
	maxTrackedIPs              = 10000
)

type Principal struct {
	SpaceID   string
	Source    string // "cookie" | "bearer" | "open"
	ExpiresAt time.Time
}

type spaceCredential struct {
	id           string
	password     string
	passHash     [32]byte
	hasPassword  bool
	apiTokenHash [32]byte
	hasAPIToken  bool
	v2SigningKey []byte
	v1SigningKey []byte // only set for the "default" space
}

type dynamicCredential struct {
	id             string
	passwordHash   []byte
	passwordSalt   []byte
	passwordIters  int
	passwordAlgo   string
	sessionVersion int
	disabled       bool
	v2SigningKey   []byte
}

type Manager struct {
	envSpaces   []spaceCredential
	secret      []byte
	dynMu       sync.RWMutex
	dynSpaces   []dynamicCredential
	mutMu       sync.Mutex
	verifySem   chan struct{}
	enabled     bool
	hasAPIToken bool
	permanent   bool
	sessionTTL  time.Duration
	trustProxy  bool
	rateMu      sync.Mutex
	attempts    map[string][]time.Time
	inFlight    map[string]int
	lastCleanup time.Time
}

func New(dataDir, password, apiToken string, sessionDays int, trustProxy bool) (*Manager, error) {
	return NewWithSpaces(dataDir, []config.SpaceConfig{{
		ID:       config.DefaultSpaceID,
		Password: password,
		APIToken: apiToken,
	}}, sessionDays, trustProxy)
}

func NewWithSpaces(dataDir string, spaces []config.SpaceConfig, sessionDays int, trustProxy bool) (*Manager, error) {
	permanent := sessionDays <= 0
	ttl := browserMaxCookieTTL
	if !permanent {
		ttl = time.Duration(sessionDays) * 24 * time.Hour
	}
	secret, err := loadOrCreateSecret(filepath.Join(dataDir, ".secret"))
	if err != nil {
		return nil, err
	}
	if len(spaces) == 0 {
		spaces = []config.SpaceConfig{{ID: config.DefaultSpaceID}}
	}

	creds := make([]spaceCredential, 0, len(spaces))
	seen := make(map[string]struct{}, len(spaces))
	enabled := false
	hasAPIToken := false

	for _, sp := range spaces {
		if sp.ID == "" {
			return nil, errors.New("space id is required")
		}
		if _, dup := seen[sp.ID]; dup {
			return nil, fmt.Errorf("duplicate space id %q", sp.ID)
		}
		seen[sp.ID] = struct{}{}

		cred := spaceCredential{
			id:           sp.ID,
			password:     sp.Password,
			passHash:     sha256.Sum256([]byte(sp.Password)),
			hasPassword:  sp.Password != "",
			v2SigningKey: deriveV2SigningKey(secret, sp.ID, sp.Password),
		}
		if sp.ID == config.DefaultSpaceID {
			cred.v1SigningKey = deriveV1SigningKey(secret, sp.Password)
		}
		if cred.hasPassword {
			enabled = true
		}

		token := strings.TrimSpace(sp.APIToken)
		if token != "" {
			cred.apiTokenHash = sha256.Sum256([]byte(token))
			cred.hasAPIToken = true
			hasAPIToken = true
		}
		creds = append(creds, cred)
	}

	return &Manager{
		envSpaces:   creds,
		secret:      append([]byte(nil), secret...),
		verifySem:   make(chan struct{}, dynamicPasswordVerifySlots),
		enabled:     enabled,
		hasAPIToken: hasAPIToken,
		permanent:   permanent,
		sessionTTL:  ttl,
		trustProxy:  trustProxy,
		attempts:    make(map[string][]time.Time),
		inFlight:    make(map[string]int),
		lastCleanup: time.Now(),
	}, nil
}

func deriveV2SigningKey(secret []byte, spaceID, password string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("tooko-session-v2:" + strconv.Itoa(len(spaceID)) + ":" + spaceID + ":" + strconv.Itoa(len(password)) + ":" + password))
	return mac.Sum(nil)
}

func deriveDynamicV2SigningKey(secret []byte, ds store.DynamicSpace) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("tooko-dynamic-session-v1:"))
	mac.Write([]byte(strconv.Itoa(len(ds.SpaceID))))
	mac.Write([]byte(":"))
	mac.Write([]byte(ds.SpaceID))
	mac.Write([]byte(":"))
	mac.Write([]byte(hex.EncodeToString(ds.PasswordHash)))
	mac.Write([]byte(":"))
	mac.Write([]byte(strconv.Itoa(ds.SessionVersion)))
	return mac.Sum(nil)
}

func deriveV1SigningKey(secret []byte, password string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("tooko-session-v1:"))
	mac.Write([]byte(password))
	return mac.Sum(nil)
}

func HashDynamicPassword(password string) (hash, salt []byte, iters int, err error) {
	salt = make([]byte, dynamicPasswordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, 0, err
	}
	hash, err = pbkdf2.Key(sha256.New, password, salt, DynamicPBKDF2Iterations, dynamicPasswordHashBytes)
	if err != nil {
		return nil, nil, 0, err
	}
	return hash, salt, DynamicPBKDF2Iterations, nil
}

func VerifyDynamicPassword(password string, hash, salt []byte, iters int) bool {
	if iters < dynamicPasswordMinIters || len(hash) != dynamicPasswordHashBytes || len(salt) != dynamicPasswordSaltBytes {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt, iters, dynamicPasswordHashBytes)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, hash) == 1
}

func ValidateDynamicPassword(password string) error {
	if len(password) > 256 {
		return errors.New("password must be at most 256 bytes")
	}
	if utf8.RuneCountInString(password) < 8 {
		return errors.New("password must contain at least 8 characters")
	}
	if strings.TrimSpace(password) == "" {
		return errors.New("password cannot be blank")
	}
	return nil
}

func (m *Manager) verifyDynamicPassword(password string, hash, salt []byte, iters int) bool {
	return m.verifyDynamicPasswordContext(context.Background(), password, hash, salt, iters)
}

func (m *Manager) verifyDynamicPasswordContext(ctx context.Context, password string, hash, salt []byte, iters int) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false
	}
	if m.verifySem != nil {
		select {
		case m.verifySem <- struct{}{}:
			defer func() { <-m.verifySem }()
		case <-ctx.Done():
			return false
		}
	}
	return VerifyDynamicPassword(password, hash, salt, iters)
}

func (m *Manager) envSpaceIDs() map[string]struct{} {
	ids := make(map[string]struct{}, len(m.envSpaces))
	for i := range m.envSpaces {
		ids[m.envSpaces[i].id] = struct{}{}
	}
	return ids
}

func (m *Manager) buildDynamicCredential(ds store.DynamicSpace, envIDs map[string]struct{}) (dynamicCredential, error) {
	if ds.SpaceID == "" {
		return dynamicCredential{}, errors.New("dynamic space id is required")
	}
	if ds.SpaceID == config.DefaultSpaceID {
		return dynamicCredential{}, errors.New(`dynamic space id "default" is reserved`)
	}
	if _, exists := envIDs[ds.SpaceID]; exists {
		return dynamicCredential{}, fmt.Errorf("dynamic space %q collides with an env space", ds.SpaceID)
	}
	algo := ds.PasswordAlgo
	if algo == "" {
		algo = dynamicPasswordAlgorithm
	}
	if algo != dynamicPasswordAlgorithm {
		return dynamicCredential{}, fmt.Errorf("dynamic space %q uses unsupported password algorithm %q", ds.SpaceID, algo)
	}
	if ds.PasswordIters < dynamicPasswordMinIters {
		return dynamicCredential{}, fmt.Errorf("dynamic space %q has invalid password iteration count", ds.SpaceID)
	}
	if len(ds.PasswordHash) != dynamicPasswordHashBytes || len(ds.PasswordSalt) != dynamicPasswordSaltBytes {
		return dynamicCredential{}, fmt.Errorf("dynamic space %q has invalid password verifier", ds.SpaceID)
	}
	if ds.SessionVersion < 1 {
		return dynamicCredential{}, fmt.Errorf("dynamic space %q has invalid session version", ds.SpaceID)
	}
	return dynamicCredential{
		id:             ds.SpaceID,
		passwordHash:   append([]byte(nil), ds.PasswordHash...),
		passwordSalt:   append([]byte(nil), ds.PasswordSalt...),
		passwordIters:  ds.PasswordIters,
		passwordAlgo:   algo,
		sessionVersion: ds.SessionVersion,
		disabled:       ds.Disabled,
		v2SigningKey:   deriveDynamicV2SigningKey(m.secret, ds),
	}, nil
}

func (m *Manager) LoadDynamicSpaces(list []store.DynamicSpace) error {
	if len(list) > 0 && !m.Enabled() {
		return errors.New("TOOKO_PASSWORD is required when dynamic spaces exist")
	}

	envIDs := m.envSpaceIDs()

	seen := make(map[string]struct{}, len(list))
	next := make([]dynamicCredential, 0, len(list))
	for _, ds := range list {
		if _, dup := seen[ds.SpaceID]; dup {
			return fmt.Errorf("duplicate dynamic space id %q", ds.SpaceID)
		}
		seen[ds.SpaceID] = struct{}{}

		cred, err := m.buildDynamicCredential(ds, envIDs)
		if err != nil {
			return err
		}

		for j := range m.envSpaces {
			env := &m.envSpaces[j]
			if !env.hasPassword {
				continue
			}
			if m.verifyDynamicPassword(env.password, ds.PasswordHash, ds.PasswordSalt, ds.PasswordIters) {
				return fmt.Errorf("dynamic space %q reuses an env password", ds.SpaceID)
			}
		}

		next = append(next, cred)
	}

	m.dynMu.Lock()
	m.dynSpaces = next
	m.dynMu.Unlock()
	return nil
}

// UpsertDynamicSpace validates and inserts or replaces a single dynamic space
// without reloading and re-verifying every other dynamic space.
func (m *Manager) UpsertDynamicSpace(ds store.DynamicSpace) error {
	if !m.Enabled() {
		return errors.New("TOOKO_PASSWORD is required when dynamic spaces exist")
	}
	cred, err := m.buildDynamicCredential(ds, m.envSpaceIDs())
	if err != nil {
		return err
	}

	m.dynMu.RLock()
	var existing *dynamicCredential
	for i := range m.dynSpaces {
		if m.dynSpaces[i].id == cred.id {
			copied := m.dynSpaces[i]
			existing = &copied
			break
		}
	}
	m.dynMu.RUnlock()

	unchangedVerifier := existing != nil &&
		existing.passwordIters == cred.passwordIters &&
		existing.passwordAlgo == cred.passwordAlgo &&
		bytes.Equal(existing.passwordHash, cred.passwordHash) &&
		bytes.Equal(existing.passwordSalt, cred.passwordSalt)
	if !unchangedVerifier {
		for j := range m.envSpaces {
			env := &m.envSpaces[j]
			if !env.hasPassword {
				continue
			}
			if m.verifyDynamicPasswordContext(context.Background(), env.password, ds.PasswordHash, ds.PasswordSalt, ds.PasswordIters) {
				return fmt.Errorf("dynamic space %q reuses an env password", ds.SpaceID)
			}
		}
	}

	m.dynMu.Lock()
	defer m.dynMu.Unlock()
	for i := range m.dynSpaces {
		if m.dynSpaces[i].id == cred.id {
			m.dynSpaces[i] = cred
			return nil
		}
	}
	m.dynSpaces = append(m.dynSpaces, cred)
	return nil
}

func loadOrCreateSecret(path string) ([]byte, error) {
	if raw, err := os.ReadFile(path); err == nil && len(raw) >= 32 {
		return raw, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	encoded := []byte(hex.EncodeToString(buf))
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		return nil, err
	}
	return encoded, nil
}

func (m *Manager) Enabled() bool {
	return m.enabled
}

func (m *Manager) HasAPIToken() bool {
	return m.hasAPIToken
}

func (m *Manager) MultiSpace() bool {
	m.dynMu.RLock()
	hasDynamic := len(m.dynSpaces) > 0
	m.dynMu.RUnlock()
	return len(m.envSpaces) > 1 || hasDynamic
}

func (m *Manager) AllSpaceIDs() []string {
	m.dynMu.RLock()
	defer m.dynMu.RUnlock()

	ids := make([]string, 0, len(m.envSpaces)+len(m.dynSpaces))
	for i := range m.envSpaces {
		ids = append(ids, m.envSpaces[i].id)
	}
	for i := range m.dynSpaces {
		ids = append(ids, m.dynSpaces[i].id)
	}
	return ids
}

func (m *Manager) HasSpace(spaceID string) bool {
	if m.findEnvSpace(spaceID) != nil {
		return true
	}
	_, ok := m.dynamicSpace(spaceID)
	return ok
}

func (m *Manager) IsDynamicSpace(spaceID string) bool {
	_, ok := m.dynamicSpace(spaceID)
	return ok
}

func (m *Manager) IsSpaceDisabled(spaceID string) bool {
	sp, ok := m.dynamicSpace(spaceID)
	return ok && sp.disabled
}

func (m *Manager) WithCredentialLock(fn func() error) error {
	m.mutMu.Lock()
	defer m.mutMu.Unlock()
	return fn()
}

func (m *Manager) dynamicSnapshot() []dynamicCredential {
	m.dynMu.RLock()
	defer m.dynMu.RUnlock()
	return slices.Clone(m.dynSpaces)
}

func (m *Manager) dynamicSpace(spaceID string) (dynamicCredential, bool) {
	m.dynMu.RLock()
	defer m.dynMu.RUnlock()
	for i := range m.dynSpaces {
		if m.dynSpaces[i].id == spaceID {
			return m.dynSpaces[i], true
		}
	}
	return dynamicCredential{}, false
}

// MatchPassword scans every configured space and returns the matched space ID.
// Dynamic-space verification runs outside dynMu; when auth is disabled it
// reports the default space.
func (m *Manager) MatchPassword(candidate string) (string, bool) {
	return m.MatchPasswordContext(context.Background(), candidate)
}

func (m *Manager) MatchPasswordContext(ctx context.Context, candidate string) (string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.Enabled() {
		return config.DefaultSpaceID, true
	}
	sum := sha256.Sum256([]byte(candidate))
	envMatched := ""
	envFound := false
	for i := range m.envSpaces {
		sp := &m.envSpaces[i]
		cmp := subtle.ConstantTimeCompare(sum[:], sp.passHash[:])
		if cmp == 1 && sp.hasPassword && !envFound {
			envMatched = sp.id
			envFound = true
		}
	}

	dynamic := m.dynamicSnapshot()
	dynamicMatched := ""
	dynamicVersion := 0
	dynamicFound := false
	for i := range dynamic {
		if ctx.Err() != nil {
			return "", false
		}
		sp := &dynamic[i]
		matches := m.verifyDynamicPasswordContext(ctx, candidate, sp.passwordHash, sp.passwordSalt, sp.passwordIters)
		if matches && !sp.disabled && !dynamicFound {
			dynamicMatched = sp.id
			dynamicVersion = sp.sessionVersion
			dynamicFound = true
		}
	}

	if envFound {
		return envMatched, true
	}
	if dynamicFound {
		current, ok := m.dynamicSpace(dynamicMatched)
		if ok && !current.disabled && current.sessionVersion == dynamicVersion {
			return dynamicMatched, true
		}
	}
	return "", false
}

func (m *Manager) CheckPassword(candidate string) bool {
	_, ok := m.MatchPassword(candidate)
	return ok
}

func (m *Manager) CheckPasswordAvailable(candidate string) bool {
	return m.CheckPasswordAvailableContext(context.Background(), candidate)
}

func (m *Manager) CheckPasswordAvailableContext(ctx context.Context, candidate string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	available := true
	sum := sha256.Sum256([]byte(candidate))
	for i := range m.envSpaces {
		sp := &m.envSpaces[i]
		if sp.hasPassword && subtle.ConstantTimeCompare(sum[:], sp.passHash[:]) == 1 {
			available = false
		}
	}
	dynamic := m.dynamicSnapshot()
	for i := range dynamic {
		if ctx.Err() != nil {
			return false
		}
		sp := &dynamic[i]
		if m.verifyDynamicPasswordContext(ctx, candidate, sp.passwordHash, sp.passwordSalt, sp.passwordIters) {
			available = false
		}
	}
	return available
}

func bearerToken(r *http.Request) (string, bool) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader == "" || len(authHeader) < 6 || !strings.EqualFold(authHeader[:6], "Bearer") {
		return "", false
	}
	if len(authHeader) == 6 {
		return "", true
	}
	if authHeader[6] != ' ' {
		return "", false
	}
	return strings.TrimSpace(authHeader[7:]), true
}

func (m *Manager) matchAPIToken(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(token))
	matched := ""
	found := false
	for i := range m.envSpaces {
		sp := &m.envSpaces[i]
		cmp := subtle.ConstantTimeCompare(sum[:], sp.apiTokenHash[:])
		if cmp == 1 && sp.hasAPIToken && !found {
			matched = sp.id
			found = true
		}
	}
	return matched, found
}

func (m *Manager) AllowLoginAttempt(r *http.Request) bool {
	release, ok := m.BeginLoginAttempt(r)
	if !ok {
		return false
	}
	release()
	return true
}

// BeginLoginAttempt reserves an in-flight login attempt slot for the client
// IP. Call the returned release function when the attempt finishes. Concurrent
// attempts that would push recent failures plus in-flight attempts over the
// limit are rejected immediately.
func (m *Manager) BeginLoginAttempt(r *http.Request) (func(), bool) {
	ip := m.clientIP(r)
	now := time.Now()

	m.rateMu.Lock()
	defer m.rateMu.Unlock()

	if now.Sub(m.lastCleanup) > 10*time.Minute || len(m.attempts) >= maxTrackedIPs {
		m.pruneAllAttemptsLocked(now)
		m.lastCleanup = now
		if len(m.attempts) > maxTrackedIPs {
			m.evictOldestAttemptsLocked(len(m.attempts) - maxTrackedIPs)
		}
	}

	recent := pruneTimes(m.attempts[ip], now.Add(-loginFailureWindow))
	if len(recent) == 0 {
		delete(m.attempts, ip)
	} else {
		m.attempts[ip] = recent
	}

	if len(recent)+m.inFlight[ip] >= maxLoginFailures {
		return func() {}, false
	}
	m.inFlight[ip]++
	var once sync.Once
	release := func() {
		once.Do(func() {
			m.rateMu.Lock()
			if m.inFlight[ip] <= 1 {
				delete(m.inFlight, ip)
			} else {
				m.inFlight[ip]--
			}
			m.rateMu.Unlock()
		})
	}
	return release, true
}

func (m *Manager) RecordLoginFailure(r *http.Request) {
	ip := m.clientIP(r)
	now := time.Now()
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	if _, exists := m.attempts[ip]; !exists && len(m.attempts) >= maxTrackedIPs {
		m.pruneAllAttemptsLocked(now)
		if len(m.attempts) >= maxTrackedIPs {
			m.evictOldestAttemptsLocked(len(m.attempts) - maxTrackedIPs + 1)
		}
	}
	m.attempts[ip] = append(m.attempts[ip], now)
}

func (m *Manager) ClearLoginFailures(r *http.Request) {
	ip := m.clientIP(r)
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	delete(m.attempts, ip)
}

func (m *Manager) pruneAllAttemptsLocked(now time.Time) {
	cutoff := now.Add(-loginFailureWindow)
	for k, times := range m.attempts {
		pruned := pruneTimes(times, cutoff)
		if len(pruned) == 0 {
			delete(m.attempts, k)
		} else {
			m.attempts[k] = pruned
		}
	}
}

func (m *Manager) evictOldestAttemptsLocked(count int) {
	if count <= 0 || len(m.attempts) == 0 {
		return
	}
	type trackedIP struct {
		ip   string
		last time.Time
	}
	entries := make([]trackedIP, 0, len(m.attempts))
	for ip, times := range m.attempts {
		var last time.Time
		if len(times) > 0 {
			last = times[len(times)-1]
		}
		entries = append(entries, trackedIP{ip: ip, last: last})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].last.Before(entries[j].last)
	})
	if count > len(entries) {
		count = len(entries)
	}
	for i := 0; i < count; i++ {
		delete(m.attempts, entries[i].ip)
	}
}

func pruneTimes(times []time.Time, cutoff time.Time) []time.Time {
	out := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			out = append(out, t)
		}
	}
	return out
}

func (m *Manager) clientIP(r *http.Request) string {
	if m.trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				if ip := strings.TrimSpace(parts[i]); ip != "" {
					return ip
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-Ip")); xri != "" {
			return xri
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (m *Manager) SetSessionCookie(w http.ResponseWriter, r *http.Request, spaceID string) {
	var tokenExp int64
	cookieTTL := m.sessionTTL
	if m.permanent {
		tokenExp = 0 // never expires server-side until password changes or logout
		cookieTTL = browserMaxCookieTTL
	} else {
		tokenExp = time.Now().Add(cookieTTL).Unix()
	}
	token, ok := m.signToken(spaceID, tokenExp)
	if !ok {
		return
	}
	cookieExpires := time.Now().Add(cookieTTL)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		Expires:  cookieExpires,
		MaxAge:   int(cookieTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.isSecureRequest(r),
	})
}

// RefreshSessionIfPermanent re-issues the session cookie for authenticated
// cookie sessions when server-side tokens never expire. Legacy v1 cookies are
// transparently upgraded to v2.
func (m *Manager) RefreshSessionIfPermanent(w http.ResponseWriter, r *http.Request, p Principal) {
	if !m.Enabled() || !m.permanent || p.Source != "cookie" || p.SpaceID == "" {
		return
	}
	if _, ok := m.signingKeyForSpace(p.SpaceID); !ok {
		return
	}
	m.SetSessionCookie(w, r, p.SpaceID)
}

func (m *Manager) ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.isSecureRequest(r),
	})
}

// Authenticate resolves the request principal from the Authorization header or
// session cookie. Bearer tokens never silently fall back to a cookie in
// multi-space mode.
func (m *Manager) Authenticate(r *http.Request) (Principal, bool) {
	if !m.Enabled() && !m.HasAPIToken() && !m.MultiSpace() {
		return Principal{SpaceID: config.DefaultSpaceID, Source: "open"}, true
	}

	if token, present := bearerToken(r); present {
		if spaceID, ok := m.matchAPIToken(token); ok {
			return Principal{SpaceID: spaceID, Source: "bearer"}, true
		}
		if m.MultiSpace() {
			return Principal{}, false
		}
	}

	if !m.Enabled() && !m.MultiSpace() {
		return Principal{SpaceID: config.DefaultSpaceID, Source: "open"}, true
	}

	spaceID, exp, ok := m.authenticateCookie(r)
	if !ok {
		return Principal{}, false
	}
	var expiresAt time.Time
	if exp > 0 {
		expiresAt = time.Unix(exp, 0)
	}
	return Principal{SpaceID: spaceID, Source: "cookie", ExpiresAt: expiresAt}, true
}

func (m *Manager) IsAuthenticated(r *http.Request) bool {
	_, ok := m.Authenticate(r)
	return ok
}

func (m *Manager) findEnvSpace(spaceID string) *spaceCredential {
	for i := range m.envSpaces {
		if m.envSpaces[i].id == spaceID {
			return &m.envSpaces[i]
		}
	}
	return nil
}

func (m *Manager) signingKeyForSpace(spaceID string) ([]byte, bool) {
	if sp := m.findEnvSpace(spaceID); sp != nil {
		return sp.v2SigningKey, true
	}
	sp, ok := m.dynamicSpace(spaceID)
	if !ok || sp.disabled {
		return nil, false
	}
	return sp.v2SigningKey, true
}

func (m *Manager) authenticateCookie(r *http.Request) (string, int64, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return "", 0, false
	}
	return m.verifyToken(c.Value)
}

func (m *Manager) signToken(spaceID string, exp int64) (string, bool) {
	key, ok := m.signingKeyForSpace(spaceID)
	if !ok {
		return "", false
	}
	expStr := strconv.FormatInt(exp, 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("v2:"))
	mac.Write([]byte(spaceID))
	mac.Write([]byte(":"))
	mac.Write([]byte(expStr))
	return "v2." + spaceID + "." + expStr + "." + hex.EncodeToString(mac.Sum(nil)), true
}

func (m *Manager) verifyToken(token string) (string, int64, bool) {
	parts := strings.Split(token, ".")
	if len(parts) == 4 && parts[0] == "v2" {
		spaceID := parts[1]
		expStr := parts[2]
		sigHex := parts[3]
		key, ok := m.signingKeyForSpace(spaceID)
		if !ok || !m.validExpiry(expStr) {
			return "", 0, false
		}
		sig, err := hex.DecodeString(sigHex)
		if err != nil {
			return "", 0, false
		}
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("v2:"))
		mac.Write([]byte(spaceID))
		mac.Write([]byte(":"))
		mac.Write([]byte(expStr))
		if !hmac.Equal(sig, mac.Sum(nil)) {
			return "", 0, false
		}
		exp, _ := strconv.ParseInt(expStr, 10, 64)
		return spaceID, exp, true
	}

	if len(parts) == 2 {
		expStr := parts[0]
		sigHex := parts[1]
		sp := m.findEnvSpace(config.DefaultSpaceID)
		if sp == nil || sp.v1SigningKey == nil || !m.validExpiry(expStr) {
			return "", 0, false
		}
		sig, err := hex.DecodeString(sigHex)
		if err != nil {
			return "", 0, false
		}
		mac := hmac.New(sha256.New, sp.v1SigningKey)
		mac.Write([]byte(expStr))
		if !hmac.Equal(sig, mac.Sum(nil)) {
			return "", 0, false
		}
		exp, _ := strconv.ParseInt(expStr, 10, 64)
		return config.DefaultSpaceID, exp, true
	}

	return "", 0, false
}

func (m *Manager) validExpiry(expStr string) bool {
	if expStr == "" {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp < 0 {
		return false
	}
	if exp == 0 {
		return m.permanent
	}
	return time.Now().Unix() <= exp
}

func (m *Manager) isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if m.trustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

func (m *Manager) IsSecureRequest(r *http.Request) bool {
	return m.isSecureRequest(r)
}
