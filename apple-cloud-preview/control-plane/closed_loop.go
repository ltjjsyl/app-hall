package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	coderagent "github.com/ltjjsyl/app-hall/apple-cloud-preview/coder-agent"
	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// SubmitFeedback creates a new cloud closed-loop feedback task and starts the asynchronous
// AI code-edit -> self-healing incremental build -> in-place mobile hot-reload pipeline.
func (s *ControlStore) SubmitFeedback(ctx context.Context, req protocol.FeedbackRequest, baseURL string) (*protocol.FeedbackTask, error) {
	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		return nil, errors.New("feedback comment is required")
	}

	s.mu.Lock()
	var build *protocol.BuildJob
	var sess *protocol.PreviewSession

	if req.SessionID != "" {
		if foundSess, ok := s.sessions[req.SessionID]; ok {
			sess = foundSess
			if req.BuildID == "" {
				req.BuildID = foundSess.BuildID
			}
		}
	}
	if req.BuildID != "" {
		build = s.builds[req.BuildID]
	}
	if build == nil {
		s.mu.Unlock()
		return nil, ErrNotFound
	}

	rootID := s.rootBuildIDLocked(build.ID)
	s.ensureInitialRevisionLocked(rootID)
	nextRev := len(s.revisions[rootID]) + 1

	now := time.Now()
	fbID := shortID("fb")
	branch := fmt.Sprintf("preview/%s", rootID)
	var annCopy *protocol.Rect
	if req.Annotation != nil {
		ac := *req.Annotation
		annCopy = &ac
	}

	resolvedProvider := s.coder.ResolveProvider(req.CoderProvider)
	fb := &protocol.FeedbackTask{
		ID:           fbID,
		SessionID:    req.SessionID,
		BuildID:      build.ID,
		AppName:      build.AppName,
		Platform:     build.Platform,
		Branch:       branch,
		Revision:     nextRev,
		Status:       protocol.FeedbackReceived,
		CoderBackend: resolvedProvider,
		Comment:      comment,
		Annotation:   annCopy,
		ElementID:    req.ElementID,
		ElementLabel: req.ElementLabel,
		RecentLogs:   append([]string(nil), req.RecentLogs...),
		Logs: []string{
			fmt.Sprintf("[feedback] Received mobile feedback %s for %s (target rev v%d, coder=%s): %q", fbID, build.AppName, nextRev, resolvedProvider, comment),
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if sess != nil {
		fb.SessionID = sess.ID
	}

	s.feedbacks[fbID] = fb
	s.feedbackOrder = append([]string{fbID}, s.feedbackOrder...)
	cp := cloneFeedback(fb)
	s.mu.Unlock()

	if baseURL == "" {
		baseURL = s.cfg.PublicBaseURL
	}

	go s.runClosedLoopPipeline(ctx, fbID, rootID, req, baseURL)
	return &cp, nil
}

// ListCoderProviders returns all supported cloud coding agents (Claude Code, Codex, Antigravity, etc.)
// along with host availability and the active default backend.
func (s *ControlStore) ListCoderProviders() (string, []protocol.CoderProviderInfo) {
	return s.coder.BackendName(), s.coder.ListProviders()
}

func (s *ControlStore) runClosedLoopPipeline(ctx context.Context, fbID, rootID string, req protocol.FeedbackRequest, baseURL string) {
	maxAttempts := s.coder.MaxHealAttempts()
	var lastStderr string
	resolvedProvider := s.coder.ResolveProvider(req.CoderProvider)

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		s.mu.Lock()
		fb, ok := s.feedbacks[fbID]
		if !ok {
			s.mu.Unlock()
			return
		}
		baseBuild := s.builds[fb.BuildID]
		if baseBuild == nil {
			baseBuild = s.builds[rootID]
		}
		var prevTheme *protocol.UIThemeOverrides
		if revs := s.revisions[rootID]; len(revs) > 0 && revs[len(revs)-1].Overrides != nil {
			t := *revs[len(revs)-1].Overrides
			prevTheme = &t
		}
		fb.Status = protocol.FeedbackCoding
		fb.Attempts = attempt
		fb.UpdatedAt = time.Now()
		msg := fmt.Sprintf("[cloud-coder] Attempt %d/%d: analyzing feedback & generating SwiftUI patch (%s)", attempt, maxAttempts, resolvedProvider)
		fb.Logs = append(fb.Logs, msg)
		sessID := fb.SessionID
		appName := fb.AppName
		platform := fb.Platform
		rev := fb.Revision
		s.mu.Unlock()

		s.broadcastSessionLog(sessID, msg)
		s.broadcastSessionEvent(sessID, fmt.Sprintf("feedback_coding:%s:%d", fbID, attempt))

		patch, err := s.coder.GeneratePatch(ctx, coderagent.PatchInput{
			AppName:        appName,
			Platform:       platform,
			Revision:       rev,
			PreviousTheme:  prevTheme,
			Feedback:       req,
			CompilerStderr: lastStderr,
		})
		if err != nil {
			s.failFeedback(fbID, sessID, fmt.Sprintf("[cloud-coder] patch generation error: %v", err))
			return
		}

		// Create incremental child BuildJob in ControlStore (dispatched to online worker!)
		now := time.Now()
		childBuild := s.createRevisionBuild(baseBuild, rootID, fbID, rev, patch, baseURL, now)

		s.mu.Lock()
		fb = s.feedbacks[fbID]
		fb.Status = protocol.FeedbackVerifying
		fb.NewBuildID = childBuild.ID
		fb.CommitSHA = patch.CommitSHA
		fb.CoderBackend = patch.Backend
		fb.Summary = patch.Summary
		fb.UnifiedDiff = patch.UnifiedDiff
		fb.SwiftSource = patch.SwiftSource
		ov := patch.Overrides
		fb.Overrides = &ov
		fb.UpdatedAt = now
		verifyLog := fmt.Sprintf("[self-heal] Queued incremental build %s (commit %s, v%d) for verification", childBuild.ID, patch.CommitSHA, rev)
		fb.Logs = append(fb.Logs, verifyLog)
		s.mu.Unlock()

		s.broadcastSessionLog(sessID, verifyLog)
		s.broadcastSessionEvent(sessID, fmt.Sprintf("feedback_verifying:%s:%d", fbID, attempt))

		// Optional deterministic fault injection to verify the AI Self-Healing Build Loop!
		if req.SimulateCompileError && attempt == 1 {
			lastStderr = "Sources/ContentView.swift:12:38: error: cannot convert value of type 'String' to expected argument type 'CGFloat'"
			_, _ = s.UpdateBuildProgress(protocol.BuildProgressUpdate{
				BuildID: childBuild.ID,
				Status:  protocol.BuildFailed,
				LogLine: "[swiftc error] " + lastStderr,
			}, time.Now())

			healLog := fmt.Sprintf("[self-heal] Attempt 1 build failed (%s) -> feeding stderr back to Cloud Coder for auto-fix", lastStderr)
			s.appendFeedbackLog(fbID, healLog)
			s.broadcastSessionLog(sessID, healLog)
			continue
		}

		// Wait for online Mac/Ubuntu worker to finish incremental compilation.
		builtJob, buildErr := s.waitForBuildCompletion(ctx, childBuild.ID, 15*time.Second)
		if buildErr != nil {
			lastStderr = buildErr.Error()
			healLog := fmt.Sprintf("[self-heal] Attempt %d build failed (%s); retrying...", attempt, lastStderr)
			s.appendFeedbackLog(fbID, healLog)
			s.broadcastSessionLog(sessID, healLog)
			continue
		}

		// Build succeeded! Record immutable revision & dispatch IN-PLACE HotReloadTask to active session!
		s.mu.Lock()
		ovCopy := patch.Overrides
		s.revisions[rootID] = append(s.revisions[rootID], protocol.RevisionEntry{
			Revision:   rev,
			BuildID:    builtJob.ID,
			CommitSHA:  patch.CommitSHA,
			Summary:    patch.Summary,
			FeedbackID: fbID,
			Overrides:  &ovCopy,
			CreatedAt:  time.Now(),
		})

		fb = s.feedbacks[fbID]
		fb.Status = protocol.FeedbackHotReloaded
		fb.UpdatedAt = time.Now()
		previewURL := builtJob.PreviewURL
		fb.PRDraft = coderagent.BuildPRDraft(*fb, previewURL)
		doneLog := fmt.Sprintf("[hot-reload] Incremental build %s verified! Hot-reloading active preview to v%d (%s)", builtJob.ID, rev, patch.CommitSHA)
		fb.Logs = append(fb.Logs, doneLog)

		// Enqueue in-place hot-reload for the triggering session (and any active session on the same root app)
		reloadedSessions := s.enqueueHotReloadLocked(sessID, rootID, protocol.HotReloadTask{
			NewBuildID: builtJob.ID,
			Revision:   rev,
			CommitSHA:  patch.CommitSHA,
			Summary:    patch.Summary,
			Overrides:  &ovCopy,
		})
		s.mu.Unlock()

		for _, sid := range reloadedSessions {
			s.broadcastSessionLog(sid, doneLog)
			s.broadcastSessionEvent(sid, fmt.Sprintf("hot_reloaded:v%d:%s:%s", rev, patch.CommitSHA, fbID))
		}
		if len(reloadedSessions) == 0 && sessID != "" {
			s.broadcastSessionLog(sessID, doneLog)
			s.broadcastSessionEvent(sessID, fmt.Sprintf("hot_reloaded:v%d:%s:%s", rev, patch.CommitSHA, fbID))
		}
		return
	}

	s.failFeedback(fbID, req.SessionID, fmt.Sprintf("[self-heal] exhausted %d attempts; last error: %s", maxAttempts, lastStderr))
}

func (s *ControlStore) createRevisionBuild(base *protocol.BuildJob, rootID, fbID string, rev int, patch coderagent.PatchOutput, baseURL string, now time.Time) *protocol.BuildJob {
	s.mu.Lock()
	defer s.mu.Unlock()

	id := shortID("bld")
	ovCopy := patch.Overrides
	job := &protocol.BuildJob{
		ID:            id,
		AppName:       base.AppName,
		BundleID:      base.BundleID,
		Platform:      base.Platform,
		RepoURL:       base.RepoURL,
		Branch:        fmt.Sprintf("preview/%s", rootID),
		Scheme:        base.Scheme,
		TargetDevice:  base.TargetDevice,
		XcodeVersion:  base.XcodeVersion,
		UseWarmCache:  true,
		Status:        protocol.BuildQueued,
		Revision:      rev,
		ParentBuildID: rootID,
		CommitSHA:     patch.CommitSHA,
		FeedbackID:    fbID,
		Overrides:     &ovCopy,
		Logs: []string{
			fmt.Sprintf("[closed-loop] Incremental rebuild %s queued for v%d (%s) from feedback %s", id, rev, patch.CommitSHA, fbID),
		},
		PreviewURL: baseURL + "/m.html?build=" + id,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	s.builds[id] = job
	s.buildOrder = append([]string{id}, s.buildOrder...)
	cp := cloneBuild(job)
	return &cp
}

func (s *ControlStore) waitForBuildCompletion(ctx context.Context, buildID string, timeout time.Duration) (*protocol.BuildJob, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		s.mu.Lock()
		job := s.builds[buildID]
		hasWorker := false
		now := time.Now()
		for _, w := range s.workers {
			if now.Sub(w.LastHeartbeat) <= s.cfg.WorkerStaleAfter {
				hasWorker = true
				break
			}
		}
		if job == nil {
			s.mu.Unlock()
			return nil, ErrNotFound
		}
		if job.Status == protocol.BuildReady {
			cp := cloneBuild(job)
			s.mu.Unlock()
			return &cp, nil
		}
		if job.Status == protocol.BuildFailed {
			errMsg := "build failed"
			if len(job.Logs) > 0 {
				errMsg = job.Logs[len(job.Logs)-1]
			}
			s.mu.Unlock()
			return nil, errors.New(errMsg)
		}
		s.mu.Unlock()

		// If no external worker is attached at all, fail fast with a clear message instead of hanging.
		if !hasWorker && time.Since(job.CreatedAt) > 1500*time.Millisecond {
			return nil, errors.New("no healthy build worker online to verify incremental build")
		}
		time.Sleep(40 * time.Millisecond)
	}
	return nil, errors.New("timed out waiting for incremental build verification")
}

func (s *ControlStore) enqueueHotReloadLocked(targetSessionID, rootID string, task protocol.HotReloadTask) []string {
	var reloaded []string
	for _, sess := range s.sessions {
		if sess.Status == protocol.SessionTerminated {
			continue
		}
		match := (targetSessionID != "" && sess.ID == targetSessionID) || s.rootBuildIDLocked(sess.BuildID) == rootID
		if !match {
			continue
		}
		sess.BuildID = task.NewBuildID
		sess.LastActiveAt = time.Now()
		item := task
		item.SessionID = sess.ID
		item.SandboxID = sess.SandboxID
		s.hotReloadQueue[sess.WorkerID] = append(s.hotReloadQueue[sess.WorkerID], item)
		reloaded = append(reloaded, sess.ID)
	}
	return reloaded
}

// RollbackSession restores an active preview session IN PLACE to a target revision (e.g., v1)
// without disconnecting the mobile viewer or tearing down the simulator/VM.
func (s *ControlStore) RollbackSession(sessionID string, targetRevision int) (*protocol.RevisionEntry, error) {
	s.mu.Lock()
	sess, ok := s.sessions[sessionID]
	if !ok || sess.Status == protocol.SessionTerminated {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	rootID := s.rootBuildIDLocked(sess.BuildID)
	s.ensureInitialRevisionLocked(rootID)

	var found *protocol.RevisionEntry
	for i := range s.revisions[rootID] {
		if s.revisions[rootID][i].Revision == targetRevision {
			cp := s.revisions[rootID][i]
			if cp.Overrides != nil {
				ov := *cp.Overrides
				cp.Overrides = &ov
			}
			found = &cp
			break
		}
	}
	if found == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("revision v%d not found", targetRevision)
	}

	sess.BuildID = found.BuildID
	sess.LastActiveAt = time.Now()
	s.hotReloadQueue[sess.WorkerID] = append(s.hotReloadQueue[sess.WorkerID], protocol.HotReloadTask{
		SessionID:  sess.ID,
		SandboxID:  sess.SandboxID,
		NewBuildID: found.BuildID,
		Revision:   found.Revision,
		CommitSHA:  found.CommitSHA,
		Summary:    fmt.Sprintf("已回滚至 v%d (%s)", found.Revision, found.Summary),
		Overrides:  found.Overrides,
	})
	s.mu.Unlock()

	msg := fmt.Sprintf("[rollback] Restored active session %s in place to v%d (%s)", sessionID, found.Revision, found.CommitSHA)
	s.broadcastSessionLog(sessionID, msg)
	s.broadcastSessionEvent(sessionID, fmt.Sprintf("hot_reloaded:v%d:%s:rollback", found.Revision, found.CommitSHA))
	return found, nil
}

// ListFeedbacks returns all closed-loop feedback tasks newest-first.
func (s *ControlStore) ListFeedbacks() []protocol.FeedbackTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.FeedbackTask, 0, len(s.feedbackOrder))
	for _, id := range s.feedbackOrder {
		if fb, ok := s.feedbacks[id]; ok {
			out = append(out, cloneFeedback(fb))
		}
	}
	return out
}

// GetFeedback returns a feedback task by ID.
func (s *ControlStore) GetFeedback(id string) (*protocol.FeedbackTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fb, ok := s.feedbacks[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneFeedback(fb)
	return &cp, nil
}

// ListRevisions returns the full v1..vN revision timeline for a build or session's app family.
func (s *ControlStore) ListRevisions(buildID string) ([]protocol.RevisionEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.builds[buildID]; !ok {
		return nil, ErrNotFound
	}
	rootID := s.rootBuildIDLocked(buildID)
	s.ensureInitialRevisionLocked(rootID)
	out := make([]protocol.RevisionEntry, 0, len(s.revisions[rootID]))
	for _, r := range s.revisions[rootID] {
		cp := r
		if r.Overrides != nil {
			ov := *r.Overrides
			cp.Overrides = &ov
		}
		out = append(out, cp)
	}
	return out, nil
}

// GetOrBuildPRDraft generates a ready-to-submit GitHub PR payload for a completed feedback iteration.
func (s *ControlStore) GetOrBuildPRDraft(fbID, baseURL string) (*protocol.PRDraft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fb, ok := s.feedbacks[fbID]
	if !ok {
		return nil, ErrNotFound
	}
	if baseURL == "" {
		baseURL = s.cfg.PublicBaseURL
	}
	previewBuildID := fb.NewBuildID
	if previewBuildID == "" {
		previewBuildID = fb.BuildID
	}
	previewURL := baseURL + "/m.html?build=" + previewBuildID
	fb.PRDraft = coderagent.BuildPRDraft(*fb, previewURL)
	cp := *fb.PRDraft
	return &cp, nil
}

func (s *ControlStore) rootBuildIDLocked(buildID string) string {
	cur := buildID
	for i := 0; i < 16; i++ {
		b, ok := s.builds[cur]
		if !ok || b.ParentBuildID == "" || b.ParentBuildID == cur {
			return cur
		}
		cur = b.ParentBuildID
	}
	return cur
}

func (s *ControlStore) ensureInitialRevisionLocked(rootID string) {
	if len(s.revisions[rootID]) > 0 {
		return
	}
	b, ok := s.builds[rootID]
	if !ok {
		return
	}
	if b.Revision <= 0 {
		b.Revision = 1
	}
	if b.CommitSHA == "" {
		b.CommitSHA = "base0001"
	}
	s.revisions[rootID] = []protocol.RevisionEntry{
		{
			Revision:  1,
			BuildID:   b.ID,
			CommitSHA: b.CommitSHA,
			Summary:   "初始基线版本 (v1)",
			CreatedAt: b.CreatedAt,
		},
	}
}

func (s *ControlStore) appendFeedbackLog(fbID, line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fb, ok := s.feedbacks[fbID]; ok {
		fb.Logs = append(fb.Logs, line)
		fb.UpdatedAt = time.Now()
	}
}

func (s *ControlStore) failFeedback(fbID, sessID, reason string) {
	s.mu.Lock()
	if fb, ok := s.feedbacks[fbID]; ok {
		fb.Status = protocol.FeedbackFailed
		fb.Logs = append(fb.Logs, reason)
		fb.UpdatedAt = time.Now()
	}
	s.mu.Unlock()
	s.broadcastSessionLog(sessID, reason)
	s.broadcastSessionEvent(sessID, "feedback_failed:"+fbID)
}

func (s *ControlStore) broadcastSessionLog(sessID, line string) {
	if sessID == "" || line == "" {
		return
	}
	if room, ok := s.GetRelayRoom(sessID); ok {
		room.BroadcastToViewers(protocol.WSMessage{
			Type:     "console_log",
			LogLine:  line,
			ServerTs: time.Now().UnixMilli(),
		})
	}
}

func (s *ControlStore) broadcastSessionEvent(sessID, evt string) {
	if sessID == "" || evt == "" {
		return
	}
	if room, ok := s.GetRelayRoom(sessID); ok {
		room.BroadcastToViewers(protocol.WSMessage{
			Type:     "session_event",
			Message:  evt,
			ServerTs: time.Now().UnixMilli(),
		})
	}
}

func cloneFeedback(fb *protocol.FeedbackTask) protocol.FeedbackTask {
	cp := *fb
	cp.Logs = append([]string(nil), fb.Logs...)
	cp.RecentLogs = append([]string(nil), fb.RecentLogs...)
	if fb.Annotation != nil {
		ac := *fb.Annotation
		cp.Annotation = &ac
	}
	if fb.Overrides != nil {
		ov := *fb.Overrides
		cp.Overrides = &ov
	}
	if fb.PRDraft != nil {
		pr := *fb.PRDraft
		cp.PRDraft = &pr
	}
	return cp
}
