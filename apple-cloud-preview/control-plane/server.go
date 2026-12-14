package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// Server exposes the Control Plane HTTP REST API, WebSocket Session Relay, and static web UI.
type Server struct {
	cfg   Config
	store *ControlStore
	mux   *http.ServeMux
}

func NewServer(cfg Config, store *ControlStore) *Server {
	if store == nil {
		store = NewControlStore(cfg)
	}
	s := &Server{
		cfg:   cfg,
		store: store,
		mux:   http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Store() *ControlStore {
	return s.store
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Support CORS for mobile webviews and standalone dev servers
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// StartReaper periodically reclaims idle or expired preview sessions to save Mac compute.
func (s *Server) StartReaper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				reaped := s.store.ReapExpiredSessions(now)
				if len(reaped) > 0 {
					log.Printf("[reaper] reclaimed %d expired preview session(s): %v", len(reaped), reaped)
				}
			}
		}
	}()
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/workers", s.handleListWorkers)
	s.mux.HandleFunc("POST /api/v1/workers/register", s.handleRegisterWorker)
	s.mux.HandleFunc("POST /api/v1/workers/{id}/poll", s.handlePollWorker)

	s.mux.HandleFunc("GET /api/v1/builds", s.handleListBuilds)
	s.mux.HandleFunc("POST /api/v1/builds", s.handleCreateBuild)
	s.mux.HandleFunc("GET /api/v1/builds/{id}", s.handleGetBuild)
	s.mux.HandleFunc("GET /api/v1/builds/{id}/revisions", s.handleListRevisions)
	s.mux.HandleFunc("POST /api/v1/builds/{id}/progress", s.handleBuildProgress)

	s.mux.HandleFunc("GET /api/v1/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/v1/sessions", s.handleCreateSession)
	s.mux.HandleFunc("GET /api/v1/sessions/{id}", s.handleGetSession)
	s.mux.HandleFunc("DELETE /api/v1/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("POST /api/v1/sessions/{id}/rollback", s.handleRollbackSession)
	s.mux.HandleFunc("GET /api/v1/sessions/{id}/ws", s.handleSessionWS)

	s.mux.HandleFunc("GET /api/v1/coders", s.handleListCoders)
	s.mux.HandleFunc("GET /api/v1/feedback", s.handleListFeedback)
	s.mux.HandleFunc("POST /api/v1/feedback", s.handleSubmitFeedback)
	s.mux.HandleFunc("GET /api/v1/feedback/{id}", s.handleGetFeedback)
	s.mux.HandleFunc("POST /api/v1/feedback/{id}/pr", s.handleCreateFeedbackPR)

	// Static Web Portal & Mobile H5/PWA Viewer
	if s.cfg.WebDir != "" {
		if info, err := os.Stat(s.cfg.WebDir); err == nil && info.IsDir() {
			absDir, err := filepath.Abs(s.cfg.WebDir)
			if err == nil {
				s.mux.Handle("/", http.FileServer(http.Dir(absDir)))
				return
			}
		}
	}
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"service": "apple-cloud-preview control-plane",
			"status":  "running",
		})
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func requestBaseURL(r *http.Request, fallback string) string {
	if r.Host == "" {
		return fallback
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	workers := s.store.ListWorkers(now)
	builds := s.store.ListBuilds()
	sessions := s.store.ListSessions()

	var healthyWorkers, freeIOS, totalIOS, freeMac, totalMac, activeBuilds int
	for _, wk := range workers {
		if !wk.Healthy {
			continue
		}
		healthyWorkers++
		totalIOS += wk.MaxIOSSlots
		freeIOS += wk.MaxIOSSlots - wk.ActiveIOSSlots
		totalMac += wk.MaxMacOSSlots
		freeMac += wk.MaxMacOSSlots - wk.ActiveMacOSSlots
		activeBuilds += wk.ActiveBuildSlots
	}

	var activeSessions int
	for _, ses := range sessions {
		if ses.Status != protocol.SessionTerminated {
			activeSessions++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                "ok",
		"healthy_mac_workers":   healthyWorkers,
		"active_build_slots":    activeBuilds,
		"ios_slots_free":        freeIOS,
		"ios_slots_total":       totalIOS,
		"macos_vm_slots_free":   freeMac,
		"macos_vm_slots_total":  totalMac,
		"apple_sla_max_vm_host": protocol.AppleSLAMaxMacOSVMsPerHost,
		"total_builds":          len(builds),
		"active_sessions":       activeSessions,
		"server_time":           now.Format(time.RFC3339),
	})
}

func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"workers": s.store.ListWorkers(time.Now()),
	})
}

func (s *Server) handleRegisterWorker(w http.ResponseWriter, r *http.Request) {
	var node protocol.WorkerNode
	if err := json.NewDecoder(r.Body).Decode(&node); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid worker payload")
		return
	}
	if node.ID == "" {
		writeErr(w, http.StatusBadRequest, "worker id is required")
		return
	}
	registered := s.store.RegisterOrHeartbeatWorker(node, time.Now())
	writeJSON(w, http.StatusOK, registered)
}

func (s *Server) handlePollWorker(w http.ResponseWriter, r *http.Request) {
	workerID := r.PathValue("id")
	resp, err := s.store.PollWorkerTasks(workerID, time.Now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "worker not registered")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListBuilds(w http.ResponseWriter, r *http.Request) {
	base := requestBaseURL(r, s.cfg.PublicBaseURL)
	builds := s.store.ListBuilds()
	for i := range builds {
		builds[i].PreviewURL = base + "/m.html?build=" + builds[i].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"builds": builds})
}

func (s *Server) handleCreateBuild(w http.ResponseWriter, r *http.Request) {
	var req protocol.BuildRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid build request JSON")
		return
	}
	base := requestBaseURL(r, s.cfg.PublicBaseURL)
	job := s.store.CreateBuild(req, base, time.Now())
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) handleGetBuild(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.store.GetBuild(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "build not found")
		return
	}
	job.PreviewURL = requestBaseURL(r, s.cfg.PublicBaseURL) + "/m.html?build=" + job.ID
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleBuildProgress(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var upd protocol.BuildProgressUpdate
	if err := json.NewDecoder(r.Body).Decode(&upd); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid progress JSON")
		return
	}
	upd.BuildID = id
	job, err := s.store.UpdateBuildProgress(upd, time.Now())
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.store.ListSessions()})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BuildID string `json:"build_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.BuildID == "" {
		writeErr(w, http.StatusBadRequest, "build_id is required")
		return
	}
	sess, err := s.store.CreateSession(body.BuildID, time.Now())
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "build not found")
		case errors.Is(err, ErrBuildNotReady):
			writeErr(w, http.StatusConflict, "build is still compiling; preview will be available once artifact is ready")
		case errors.Is(err, ErrNoCapacity):
			writeErr(w, http.StatusTooManyRequests, "no free Mac sandbox slots available (note: macOS VMs are capped at 2 per physical Mac per Apple SLA)")
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.store.GetSession(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.store.TerminateSession(id, "user_closed_preview", time.Now())
	if err != nil {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleListRevisions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	revs, err := s.store.ListRevisions(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "build not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": revs})
}

func (s *Server) handleRollbackSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Revision int `json:"revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Revision <= 0 {
		writeErr(w, http.StatusBadRequest, "positive revision number is required")
		return
	}
	rev, err := s.store.RollbackSession(id, body.Revision)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rev)
}

func (s *Server) handleListCoders(w http.ResponseWriter, r *http.Request) {
	activeDefault, providers := s.store.ListCoderProviders()
	writeJSON(w, http.StatusOK, map[string]any{
		"default_provider": activeDefault,
		"providers":        providers,
	})
}

func (s *Server) handleListFeedback(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"feedback": s.store.ListFeedbacks()})
}

func (s *Server) handleSubmitFeedback(w http.ResponseWriter, r *http.Request) {
	var req protocol.FeedbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid feedback JSON")
		return
	}
	base := requestBaseURL(r, s.cfg.PublicBaseURL)
	fb, err := s.store.SubmitFeedback(context.Background(), req, base)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "target build or session not found")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, fb)
}

func (s *Server) handleGetFeedback(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fb, err := s.store.GetFeedback(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "feedback task not found")
		return
	}
	writeJSON(w, http.StatusOK, fb)
}

func (s *Server) handleCreateFeedbackPR(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	base := requestBaseURL(r, s.cfg.PublicBaseURL)
	pr, err := s.store.GetOrBuildPRDraft(id, base)
	if err != nil {
		writeErr(w, http.StatusNotFound, "feedback task not found")
		return
	}
	writeJSON(w, http.StatusOK, pr)
}

func (s *Server) handleSessionWS(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	role := r.URL.Query().Get("role")
	if role == "" {
		role = "viewer"
	}

	room, ok := s.store.GetRelayRoom(sessionID)
	if !ok {
		writeErr(w, http.StatusNotFound, "active session relay room not found")
		return
	}

	ws, err := UpgradeWebSocket(w, r)
	if err != nil {
		return
	}

	if role == "worker" {
		_, _ = s.store.MarkSessionStreaming(sessionID, time.Now())
		room.SetWorker(ws)
		defer func() {
			room.ClearWorker(ws)
			_ = ws.Close()
		}()

		room.BroadcastToViewers(protocol.WSMessage{
			Type:     "session_event",
			Message:  "mac_streamer_connected",
			ServerTs: time.Now().UnixMilli(),
		})

		for {
			var msg protocol.WSMessage
			if err := ws.ReadJSON(&msg); err != nil {
				return
			}
			msg.ServerTs = time.Now().UnixMilli()
			room.BroadcastToViewers(msg)
		}
	}

	// Mobile Viewer connection
	lastFrame, logs := room.AddViewer(ws)
	defer func() {
		room.RemoveViewer(ws)
		_ = ws.Close()
	}()

	if lastFrame != nil {
		_ = ws.WriteJSON(protocol.WSMessage{
			Type:     "frame_state",
			Frame:    lastFrame,
			ServerTs: time.Now().UnixMilli(),
		})
	}
	for _, line := range logs {
		_ = ws.WriteJSON(protocol.WSMessage{
			Type:     "console_log",
			LogLine:  line,
			ServerTs: time.Now().UnixMilli(),
		})
	}

	for {
		var msg protocol.WSMessage
		if err := ws.ReadJSON(&msg); err != nil {
			return
		}
		now := time.Now()
		s.store.TouchSession(sessionID, now)

		if msg.Type == "hid_event" && msg.HID != nil {
			if msg.HID.Type == protocol.HIDSystemAction && msg.HID.Action == "ping" {
				_ = ws.WriteJSON(protocol.WSMessage{
					Type:     "pong",
					ClientTs: msg.HID.ClientTs,
					ServerTs: now.UnixMilli(),
				})
				continue
			}
			_ = room.ForwardToWorker(msg)
		}
	}
}
