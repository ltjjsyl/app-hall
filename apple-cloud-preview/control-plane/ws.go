package controlplane

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	wsOpContinuation = 0x0
	wsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA
)

// WSConn implements RFC 6455 WebSocket framing for both server upgrades and worker clients
// with zero external dependencies.
type WSConn struct {
	conn     net.Conn
	br       *bufio.Reader
	isClient bool
	writeMu  sync.Mutex
	closed   bool
}

// UpgradeWebSocket upgrades an incoming HTTP request to an RFC 6455 WebSocket connection.
func UpgradeWebSocket(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if !strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") ||
		!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return nil, errors.New("missing websocket upgrade headers")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return nil, errors.New("response writer does not support hijacking")
	}

	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack connection: %w", err)
	}

	accept := computeWSAccept(key)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write handshake: %w", err)
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("flush handshake: %w", err)
	}

	return &WSConn{
		conn:     conn,
		br:       rw.Reader,
		isClient: false,
	}, nil
}

// DialWebSocket connects as an RFC 6455 WebSocket client (used by mac-worker).
func DialWebSocket(rawURL string) (*WSConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse ws url: %w", err)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", host, err)
	}

	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	key := base64.StdEncoding.EncodeToString(keyBytes)

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}

	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, key,
	)
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send ws handshake: %w", err)
	}

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read handshake status: %w", err)
	}
	if !strings.Contains(statusLine, "101") {
		_ = conn.Close()
		return nil, fmt.Errorf("unexpected handshake status: %s", strings.TrimSpace(statusLine))
	}

	var gotAccept string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("read handshake header: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if idx := strings.Index(line, ":"); idx > 0 {
			k := strings.TrimSpace(line[:idx])
			v := strings.TrimSpace(line[idx+1:])
			if strings.EqualFold(k, "Sec-WebSocket-Accept") {
				gotAccept = v
			}
		}
	}
	if gotAccept != computeWSAccept(key) {
		_ = conn.Close()
		return nil, errors.New("Sec-WebSocket-Accept mismatch")
	}

	return &WSConn{
		conn:     conn,
		br:       br,
		isClient: true,
	}, nil
}

func computeWSAccept(key string) string {
	h := sha1.New()
	h.Write([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// ReadJSON reads the next text/binary frame and decodes it as JSON.
func (c *WSConn) ReadJSON(v any) error {
	payload, err := c.ReadMessage()
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, v)
}

// WriteJSON encodes v as JSON and writes it as a text WebSocket frame.
func (c *WSConn) WriteJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteFrame(wsOpText, data)
}

// ReadMessage reads a complete WebSocket data message, automatically answering Ping frames.
func (c *WSConn) ReadMessage() ([]byte, error) {
	var fullPayload []byte
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
			return nil, err
		}
		fin := (hdr[0] & 0x80) != 0
		opcode := hdr[0] & 0x0F
		masked := (hdr[1] & 0x80) != 0
		length := uint64(hdr[1] & 0x7F)

		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}

		if length > 16*1024*1024 {
			return nil, errors.New("websocket frame exceeds 16MB limit")
		}

		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
				return nil, err
			}
		}

		payload := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(c.br, payload); err != nil {
				return nil, err
			}
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}

		switch opcode {
		case wsOpClose:
			_ = c.Close()
			return nil, io.EOF
		case wsOpPing:
			_ = c.WriteFrame(wsOpPong, payload)
			continue
		case wsOpPong:
			continue
		case wsOpText, wsOpBinary, wsOpContinuation:
			fullPayload = append(fullPayload, payload...)
			if fin {
				return fullPayload, nil
			}
		default:
			return nil, fmt.Errorf("unsupported opcode %d", opcode)
		}
	}
}

// WriteFrame writes a single RFC 6455 frame (masked if client, unmasked if server).
func (c *WSConn) WriteFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.closed {
		return net.ErrClosed
	}

	var buf []byte
	buf = append(buf, 0x80|opcode)

	maskBit := byte(0)
	if c.isClient {
		maskBit = 0x80
	}

	n := len(payload)
	switch {
	case n < 126:
		buf = append(buf, maskBit|byte(n))
	case n <= 65535:
		buf = append(buf, maskBit|126, byte(n>>8), byte(n))
	default:
		buf = append(buf, maskBit|127,
			byte(n>>56), byte(n>>48), byte(n>>40), byte(n>>32),
			byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}

	if c.isClient {
		var maskKey [4]byte
		_, _ = rand.Read(maskKey[:])
		buf = append(buf, maskKey[:]...)
		maskedPayload := make([]byte, n)
		for i := 0; i < n; i++ {
			maskedPayload[i] = payload[i] ^ maskKey[i%4]
		}
		buf = append(buf, maskedPayload...)
	} else {
		buf = append(buf, payload...)
	}

	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.conn.Write(buf)
	return err
}

// Close sends a close frame and closes the underlying TCP socket.
func (c *WSConn) Close() error {
	c.writeMu.Lock()
	if c.closed {
		c.writeMu.Unlock()
		return nil
	}
	c.closed = true
	c.writeMu.Unlock()
	return c.conn.Close()
}

// SessionRelayRoom connects one Mac Worker Streamer with one or more Mobile Viewers
// for low-latency FrameState + ConsoleLog broadcast and reverse HID event forwarding.
type SessionRelayRoom struct {
	mu         sync.RWMutex
	sessionID  string
	workerConn *WSConn
	viewers    map[*WSConn]struct{}
	lastFrame  *protocol.FrameState
	recentLogs []string
}

func NewSessionRelayRoom(sessionID string) *SessionRelayRoom {
	return &SessionRelayRoom{
		sessionID: sessionID,
		viewers:   make(map[*WSConn]struct{}),
	}
}

func (r *SessionRelayRoom) SetWorker(conn *WSConn) {
	r.mu.Lock()
	old := r.workerConn
	r.workerConn = conn
	r.mu.Unlock()
	if old != nil && old != conn {
		_ = old.Close()
	}
}

func (r *SessionRelayRoom) ClearWorker(conn *WSConn) {
	r.mu.Lock()
	if r.workerConn == conn {
		r.workerConn = nil
	}
	r.mu.Unlock()
}

func (r *SessionRelayRoom) AddViewer(conn *WSConn) (*protocol.FrameState, []string) {
	r.mu.Lock()
	r.viewers[conn] = struct{}{}
	frame := r.lastFrame
	logs := append([]string(nil), r.recentLogs...)
	r.mu.Unlock()
	return frame, logs
}

func (r *SessionRelayRoom) RemoveViewer(conn *WSConn) {
	r.mu.Lock()
	delete(r.viewers, conn)
	r.mu.Unlock()
}

func (r *SessionRelayRoom) BroadcastToViewers(msg protocol.WSMessage) {
	r.mu.Lock()
	if msg.Type == "frame_state" && msg.Frame != nil {
		r.lastFrame = msg.Frame
	}
	if msg.Type == "console_log" && msg.LogLine != "" {
		r.recentLogs = append(r.recentLogs, msg.LogLine)
		if len(r.recentLogs) > 120 {
			r.recentLogs = r.recentLogs[len(r.recentLogs)-120:]
		}
	}
	targets := make([]*WSConn, 0, len(r.viewers))
	for v := range r.viewers {
		targets = append(targets, v)
	}
	r.mu.Unlock()

	for _, v := range targets {
		if err := v.WriteJSON(msg); err != nil {
			r.RemoveViewer(v)
			_ = v.Close()
		}
	}
}

func (r *SessionRelayRoom) ForwardToWorker(msg protocol.WSMessage) error {
	r.mu.RLock()
	w := r.workerConn
	r.mu.RUnlock()
	if w == nil {
		return errors.New("mac streamer not connected yet")
	}
	return w.WriteJSON(msg)
}

func (r *SessionRelayRoom) CloseAll(reason string) {
	notice := protocol.WSMessage{
		Type:     "session_event",
		Message:  reason,
		ServerTs: time.Now().UnixMilli(),
	}
	r.mu.Lock()
	w := r.workerConn
	r.workerConn = nil
	viewers := make([]*WSConn, 0, len(r.viewers))
	for v := range r.viewers {
		viewers = append(viewers, v)
	}
	r.viewers = make(map[*WSConn]struct{})
	r.mu.Unlock()

	for _, v := range viewers {
		_ = v.WriteJSON(notice)
		_ = v.Close()
	}
	if w != nil {
		_ = w.WriteJSON(notice)
		_ = w.Close()
	}
}
