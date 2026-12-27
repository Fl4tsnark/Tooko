package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	writeWait  = 10 * time.Second
	pongWait   = 75 * time.Second
	pingPeriod = 30 * time.Second
)

type Envelope struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

type client struct {
	conn      *websocket.Conn
	send      chan []byte
	spaceID   string
	expiresAt time.Time
}

type Hub struct {
	mu          sync.RWMutex
	clients     map[string]map[*client]struct{}
	closed      bool
	checkOrigin func(*http.Request) bool
}

var defaultUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	CheckOrigin:     defaultOriginCheck,
}

// WSOptions controls per-connection WebSocket admission and lifetime.
type WSOptions struct {
	OriginCheck func(*http.Request) bool
	ExpiresAt   time.Time
	Allow       func() bool
}

func defaultOriginCheck(r *http.Request) bool {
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
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return strings.EqualFold(u.Scheme, "https")
	}
	return strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")
}

func New() *Hub {
	return NewWithOriginCheck(defaultOriginCheck)
}

func NewWithOriginCheck(checkOrigin func(*http.Request) bool) *Hub {
	if checkOrigin == nil {
		checkOrigin = defaultOriginCheck
	}
	return &Hub{
		clients:     make(map[string]map[*client]struct{}),
		checkOrigin: checkOrigin,
	}
}

func (h *Hub) ServeWS(spaceID string, w http.ResponseWriter, r *http.Request) {
	h.ServeWSWithOptions(spaceID, w, r, WSOptions{})
}

func (h *Hub) ServeWSWithOptions(spaceID string, w http.ResponseWriter, r *http.Request, opts WSOptions) {
	if spaceID == "" {
		http.Error(w, "missing space", http.StatusBadRequest)
		return
	}
	checkOrigin := opts.OriginCheck
	if checkOrigin == nil {
		checkOrigin = h.checkOrigin
	}
	if checkOrigin == nil {
		checkOrigin = defaultOriginCheck
	}
	upgrader := defaultUpgrader
	upgrader.CheckOrigin = checkOrigin
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	c := &client{
		conn:      conn,
		send:      make(chan []byte, 64),
		spaceID:   spaceID,
		expiresAt: opts.ExpiresAt,
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = conn.Close()
		return
	}
	if opts.Allow != nil && !opts.Allow() {
		h.mu.Unlock()
		_ = conn.Close()
		return
	}
	if h.clients[spaceID] == nil {
		h.clients[spaceID] = make(map[*client]struct{})
	}
	h.clients[spaceID][c] = struct{}{}
	h.mu.Unlock()

	go h.writePump(c)
	h.readPump(c)
}

func (h *Hub) Broadcast(spaceID, event string, data any) {
	payload, err := json.Marshal(Envelope{Event: event, Data: data})
	if err != nil {
		return
	}

	h.mu.RLock()
	var slowClients []*client
	for c := range h.clients[spaceID] {
		select {
		case c.send <- payload:
		default:
			slowClients = append(slowClients, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range slowClients {
		h.unregister(c)
		_ = c.conn.Close()
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	var clients []*client
	for spaceID, set := range h.clients {
		for c := range set {
			clients = append(clients, c)
		}
		delete(h.clients, spaceID)
	}
	h.mu.Unlock()

	for _, c := range clients {
		close(c.send)
		_ = c.conn.Close()
	}
}

func (h *Hub) DisconnectSpace(spaceID string) {
	h.mu.Lock()
	set := h.clients[spaceID]
	clients := make([]*client, 0, len(set))
	for c := range set {
		clients = append(clients, c)
	}
	delete(h.clients, spaceID)
	h.mu.Unlock()

	for _, c := range clients {
		close(c.send)
		_ = c.conn.Close()
	}
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	set := h.clients[c.spaceID]
	if _, ok := set[c]; ok {
		delete(set, c)
		close(c.send)
		if len(set) == 0 {
			delete(h.clients, c.spaceID)
		}
	}
	h.mu.Unlock()
}

func (h *Hub) readPump(c *client) {
	defer func() {
		h.unregister(c)
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(4096)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		msgType, payload, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
		if msgType == websocket.TextMessage && bytes.Equal(bytes.TrimSpace(payload), []byte("ping")) {
			h.sendDirect(c, []byte("pong"))
		}
	}
}

func (h *Hub) sendDirect(c *client, msg []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, ok := h.clients[c.spaceID][c]; !ok {
		return
	}
	select {
	case c.send <- msg:
	default:
	}
}

func (h *Hub) writePump(c *client) {
	ticker := time.NewTicker(pingPeriod)
	var expiryTimer *time.Timer
	var expiryC <-chan time.Time
	if !c.expiresAt.IsZero() {
		expiryTimer = time.NewTimer(time.Until(c.expiresAt))
		expiryC = expiryTimer.C
	}
	defer func() {
		ticker.Stop()
		if expiryTimer != nil {
			expiryTimer.Stop()
		}
		_ = c.conn.Close()
	}()

	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, nil)
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-expiryC:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			_ = c.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "session expired"))
			return
		}
	}
}
