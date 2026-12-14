import { StreamCanvasRenderer } from "./renderer.js";

const el = (id) => document.getElementById(id);

let session = null;
let ws = null;
let renderer = null;
let seq = 0;
let rttMs = 18;
let frameCount = 0;
let currentFps = 60;
let lastInteractTs = Date.now();
let currentRevision = 1;
let latestFeedback = null;
let lastHitElement = null;
const recentLogBuffer = [];

// macOS mobile interaction state
let macMode = "trackpad"; // "trackpad" | "direct"
const stickyModifiers = new Set();

// Pointer tracking
const activePointers = new Map();
let dragOrigin = null;
let lastTrackpadPos = null;

function sendHID(payload) {
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  seq += 1;
  lastInteractTs = Date.now();
  ws.send(
    JSON.stringify({
      type: "hid_event",
      hid: {
        seq,
        client_ts: Date.now(),
        ...payload,
      },
    })
  );
}

function spawnRipple(clientX, clientY) {
  const stage = el("viewport-box");
  const rect = stage.getBoundingClientRect();
  const ripple = document.createElement("div");
  ripple.className = "touch-ripple";
  ripple.style.left = `${clientX - rect.left}px`;
  ripple.style.top = `${clientY - rect.top}px`;
  stage.appendChild(ripple);
  requestAnimationFrame(() => ripple.classList.add("fade"));
  setTimeout(() => ripple.remove(), 340);
}

function appendConsoleLog(line) {
  recentLogBuffer.push(line);
  if (recentLogBuffer.length > 50) recentLogBuffer.shift();
  const box = el("console-logs");
  const row = document.createElement("div");
  row.textContent = line;
  box.appendChild(row);
  while (box.children.length > 120) {
    box.removeChild(box.firstChild);
  }
  box.scrollTop = box.scrollHeight;
}

function updatePlatformChrome(platform) {
  const isMac = platform === "macos_vm";
  el("viewport-box").classList.toggle("macos-mode", isMac);
  el("mac-mode-bar").hidden = !isMac;
  el("mac-shortcut-bar").hidden = !isMac;
  el("ios-assistive-bar").hidden = isMac;
  el("platform-badge").textContent = isMac ? "macOS Tart VM" : "iOS arm64 Sim";
}

function showLoopToast(text) {
  el("loop-toast-text").textContent = text;
  el("closed-loop-toast").hidden = false;
}

async function bootOrJoinSession() {
  const params = new URLSearchParams(window.location.search);
  const existingSessionId = params.get("session");
  const buildId = params.get("build") || "bld-ios-finpulse";

  try {
    el("status-overlay").hidden = false;
    el("overlay-title").textContent = "正在唤醒预热云端沙箱...";
    el("overlay-desc").textContent = "内网高速挂载免签 .app 并建立低延迟推流通道";

    let res;
    if (existingSessionId) {
      res = await fetch(`/api/v1/sessions/${encodeURIComponent(existingSessionId)}`);
    } else {
      res = await fetch("/api/v1/sessions", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ build_id: buildId }),
      });
    }

    const data = await res.json();
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }

    session = data;
    el("app-title").textContent = session.app_name;
    updatePlatformChrome(session.platform);
    appendConsoleLog(`[Session] Allocated ${session.sandbox_id} on ${session.worker_id} (${session.isolation_type})`);
    appendConsoleLog(`[LiveKit] Signed WebRTC Room JWT for room=${session.livekit_room}`);

    connectStreamWebSocket(session);
  } catch (err) {
    el("live-dot").className = "m-live-dot closed";
    el("overlay-title").textContent = "无法分配云端预览实例";
    el("overlay-desc").textContent = err.message;
    el("btn-retry-session").hidden = false;
  }
}

function connectStreamWebSocket(sess) {
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  const url = `${proto}//${window.location.host}${sess.relay_ws_path}?role=viewer`;
  ws = new WebSocket(url);

  ws.addEventListener("open", () => {
    el("live-dot").className = "m-live-dot";
    lastInteractTs = Date.now();
  });

  ws.addEventListener("message", (ev) => {
    let msg;
    try {
      msg = JSON.parse(ev.data);
    } catch {
      return;
    }

    if (msg.type === "frame_state" && msg.frame) {
      el("status-overlay").hidden = true;
      frameCount += 1;
      if (msg.frame.revision && msg.frame.revision !== currentRevision) {
        currentRevision = msg.frame.revision;
      }
      el("btn-rev-badge").textContent = `v${msg.frame.revision || 1}`;

      if (msg.frame.ack_client_ts > 0) {
        rttMs = Math.max(1, Date.now() - msg.frame.ack_client_ts);
        el("hud-rtt").textContent = `${rttMs}ms`;
      }
      if (session && session.platform === "macos_vm") {
        el("btn-mac-autofit").classList.toggle("active", Boolean(msg.frame.window_auto_fit));
      }
      renderer.render(msg.frame, {
        showVirtualCursor: session?.platform === "macos_vm" && macMode === "trackpad",
      });
    } else if (msg.type === "console_log" && msg.log_line) {
      appendConsoleLog(msg.log_line);
    } else if (msg.type === "pong" && msg.client_ts) {
      rttMs = Math.max(1, Date.now() - msg.client_ts);
      el("hud-rtt").textContent = `${rttMs}ms`;
    } else if (msg.type === "session_event") {
      appendConsoleLog(`[Event] ${msg.message}`);
      handleSessionEvent(msg.message);
    }
  });

  ws.addEventListener("close", () => {
    el("live-dot").className = "m-live-dot closed";
  });
}

async function handleSessionEvent(eventMsg) {
  if (
    eventMsg === "idle_timeout_reclaimed" ||
    eventMsg === "max_session_duration_reached" ||
    eventMsg === "user_closed_preview"
  ) {
    showEndedOverlay(`云端会话已回收 (${eventMsg})`);
    return;
  }

  if (eventMsg.startsWith("feedback_coding:")) {
    const [, , attempt] = eventMsg.split(":");
    showLoopToast(`云端 AI 正在改码 (第 ${attempt} 轮)...`);
  } else if (eventMsg.startsWith("feedback_verifying:")) {
    const [, , attempt] = eventMsg.split(":");
    showLoopToast(`增量重编与自愈校验中 (第 ${attempt} 轮)...`);
  } else if (eventMsg.startsWith("hot_reloaded:")) {
    const [, revLabel, sha, fbId] = eventMsg.split(":");
    showLoopToast(`已原位热更新至 ${revLabel} (${sha}) · 会话不断线`);
    if (fbId && fbId !== "rollback") {
      try {
        const r = await fetch(`/api/v1/feedback/${encodeURIComponent(fbId)}`);
        if (r.ok) {
          latestFeedback = await r.json();
          el("diff-code-box").textContent = latestFeedback.unified_diff || "(无 Diff)";
          el("diff-drawer-title").textContent = `${revLabel} · ${latestFeedback.summary || "云端改码 Diff"}`;
        }
      } catch {
        // Ignore transient fetch errors
      }
    }
    refreshRevisions();
  } else if (eventMsg.startsWith("feedback_failed:")) {
    showLoopToast("改码校验失败，请点击日志抽屉排查");
  }
}

async function refreshRevisions() {
  if (!session) return;
  try {
    const res = await fetch(`/api/v1/builds/${encodeURIComponent(session.build_id)}/revisions`);
    if (!res.ok) return;
    const data = await res.json();
    const strip = el("revision-strip");
    strip.innerHTML = (data.revisions || [])
      .map(
        (r) =>
          `<button type="button" class="key-chip ${r.revision === currentRevision ? "sticky-active" : ""}" data-rollback-rev="${r.revision}" id="btn-rev-v${r.revision}">v${r.revision} (${r.commit_sha || "base"})</button>`
      )
      .join("");
  } catch {
    // Ignore
  }
}

function showEndedOverlay(reason) {
  el("live-dot").className = "m-live-dot closed";
  el("status-overlay").hidden = false;
  el("overlay-title").textContent = "预览会话已结束";
  el("overlay-desc").textContent = `${reason} — 模拟器/VM 沙箱已销毁并释放算力槽位。`;
  el("btn-retry-session").hidden = false;
}

function bindViewportGestures(canvas) {
  canvas.addEventListener("contextmenu", (e) => e.preventDefault());

  canvas.addEventListener("pointerdown", (e) => {
    canvas.setPointerCapture(e.pointerId);
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

    const normHit = renderer.clientToNormalized(e.clientX, e.clientY);
    const hitEl = renderer.hitTestElement(normHit.x, normHit.y);
    if (hitEl) lastHitElement = hitEl;

    // Two-finger tap on macOS Virtual Trackpad => Right-Click Context Menu!
    if (session?.platform === "macos_vm" && activePointers.size === 2) {
      sendHID({ type: "mouse_click", button: "right" });
      return;
    }

    if (session?.platform === "macos_vm" && macMode === "trackpad") {
      dragOrigin = { x: e.clientX, y: e.clientY, ts: Date.now(), moved: false };
      lastTrackpadPos = { x: e.clientX, y: e.clientY };
      return;
    }

    // Direct touch mode (default for iOS, optional for macOS)
    spawnRipple(e.clientX, e.clientY);
    if (session?.platform === "macos_vm") {
      sendHID({
        type: "mouse_click",
        button: e.button === 2 ? "right" : "left",
        x: normHit.x,
        y: normHit.y,
      });
    } else {
      sendHID({ type: "touch_down", x: normHit.x, y: normHit.y });
    }
  });

  canvas.addEventListener("pointermove", (e) => {
    if (!activePointers.has(e.pointerId)) return;
    const prev = activePointers.get(e.pointerId);
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

    if (session?.platform === "macos_vm" && activePointers.size >= 2 && prev) {
      const rect = canvas.getBoundingClientRect();
      const dy = (e.clientY - prev.y) / Math.max(1, rect.height);
      const dx = (e.clientX - prev.x) / Math.max(1, rect.width);
      sendHID({ type: "mouse_scroll", dx, dy });
      return;
    }

    if (session?.platform === "macos_vm" && macMode === "trackpad" && lastTrackpadPos) {
      const rect = canvas.getBoundingClientRect();
      const gain = 1.35;
      const dx = ((e.clientX - lastTrackpadPos.x) / Math.max(1, rect.width)) * gain;
      const dy = ((e.clientY - lastTrackpadPos.y) / Math.max(1, rect.height)) * gain;
      lastTrackpadPos = { x: e.clientX, y: e.clientY };
      if (dragOrigin && Math.hypot(e.clientX - dragOrigin.x, e.clientY - dragOrigin.y) > 6) {
        dragOrigin.moved = true;
      }
      sendHID({ type: "mouse_move_rel", dx, dy });
      return;
    }

    if (session?.platform === "ios_simulator") {
      const norm = renderer.clientToNormalized(e.clientX, e.clientY);
      sendHID({ type: "touch_move", x: norm.x, y: norm.y });
    }
  });

  const onPointerEnd = (e) => {
    activePointers.delete(e.pointerId);
    if (session?.platform === "macos_vm" && macMode === "trackpad" && dragOrigin) {
      const elapsed = Date.now() - dragOrigin.ts;
      if (!dragOrigin.moved && elapsed < 260) {
        sendHID({ type: "mouse_click", button: e.button === 2 ? "right" : "left" });
      }
      dragOrigin = null;
      lastTrackpadPos = null;
      return;
    }

    if (session?.platform === "ios_simulator") {
      const norm = renderer.clientToNormalized(e.clientX, e.clientY);
      sendHID({ type: "touch_up", x: norm.x, y: norm.y });
    }
  };

  canvas.addEventListener("pointerup", onPointerEnd);
  canvas.addEventListener("pointercancel", onPointerEnd);

  canvas.addEventListener(
    "wheel",
    (e) => {
      e.preventDefault();
      sendHID({
        type: "mouse_scroll",
        dx: -e.deltaX / 800,
        dy: -e.deltaY / 800,
      });
    },
    { passive: false }
  );
}

function setMacMode(mode) {
  macMode = mode;
  el("btn-mode-trackpad").classList.toggle("active", mode === "trackpad");
  el("btn-mode-direct").classList.toggle("active", mode === "direct");
  if (renderer.lastFrame) {
    renderer.render(renderer.lastFrame, {
      showVirtualCursor: session?.platform === "macos_vm" && macMode === "trackpad",
    });
  }
}

function toggleModifier(mod, btnEl) {
  if (stickyModifiers.has(mod)) {
    stickyModifiers.delete(mod);
    btnEl.classList.remove("sticky-active");
  } else {
    stickyModifiers.add(mod);
    btnEl.classList.add("sticky-active");
  }
}

function triggerKey(key, extraMods = []) {
  const mods = Array.from(new Set([...stickyModifiers, ...extraMods]));
  sendHID({ type: "key_combo", key, modifiers: mods });
  stickyModifiers.clear();
  document.querySelectorAll(".key-chip[data-mod]").forEach((b) => b.classList.remove("sticky-active"));
}

function openIMESheet() {
  el("ime-sheet").hidden = false;
  const input = el("ime-text-input");
  input.value = renderer.lastFrame?.input_text || "";
  setTimeout(() => input.focus(), 40);
}

function openFeedbackSheet() {
  const hint = lastHitElement
    ? `自动定位控件: ${lastHitElement.id} (${lastHitElement.label}) + 最近 ${recentLogBuffer.length} 条日志`
    : `已自动附带：当前视口控件树 + 最近 ${recentLogBuffer.length} 条 os_log`;
  el("feedback-context-hint").textContent = hint;
  el("feedback-sheet").hidden = false;
  setTimeout(() => el("feedback-comment-input").focus(), 40);
}

async function submitFeedbackForm(e) {
  e.preventDefault();
  if (!session) return;
  const comment = el("feedback-comment-input").value.trim();
  if (!comment) return;

  const submitBtn = el("btn-feedback-submit");
  submitBtn.disabled = true;
  submitBtn.textContent = "已提交至云端 AI...";

  try {
    let screenshotDataURL = "";
    try {
      const canvas = el("stream-viewport");
      if (canvas && typeof canvas.toDataURL === "function") {
        screenshotDataURL = canvas.toDataURL("image/png");
      }
    } catch {
      // Ignore canvas export errors
    }

    const payload = {
      session_id: session.id,
      build_id: session.build_id,
      comment,
      coder_provider: el("feedback-coder-provider")?.value || "auto",
      element_id: lastHitElement?.id || "",
      element_label: lastHitElement?.label || "",
      annotation: lastHitElement?.bounds || null,
      recent_logs: recentLogBuffer.slice(-20),
      screenshot_data_url: screenshotDataURL,
      simulate_compile_error: el("feedback-simulate-heal").checked,
    };
    const res = await fetch("/api/v1/feedback", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);

    latestFeedback = data;
    el("feedback-sheet").hidden = true;
    el("feedback-comment-input").value = "";
    showLoopToast(`反馈 ${data.id} 已接收 · 正在云端改码与重编...`);
  } catch (err) {
    alert(`反馈提交失败: ${err.message}`);
  } finally {
    submitBtn.disabled = false;
    submitBtn.textContent = "云端改码并热更新预览";
  }
}

document.addEventListener("DOMContentLoaded", () => {
  const canvas = el("stream-viewport");
  renderer = new StreamCanvasRenderer(canvas);
  bindViewportGestures(canvas);

  window.addEventListener("resize", () => {
    if (renderer.lastFrame) {
      renderer.render(renderer.lastFrame, {
        showVirtualCursor: session?.platform === "macos_vm" && macMode === "trackpad",
      });
    }
  });

  // Closed-Loop Feedback & Diff/Rollback controls
  el("btn-ios-feedback").addEventListener("click", openFeedbackSheet);
  el("btn-mac-feedback").addEventListener("click", openFeedbackSheet);
  el("btn-feedback-cancel").addEventListener("click", () => (el("feedback-sheet").hidden = true));
  el("feedback-sheet").addEventListener("click", (e) => {
    if (e.target === el("feedback-sheet")) el("feedback-sheet").hidden = true;
  });
  document.querySelectorAll(".preset-chip[data-preset]").forEach((btn) => {
    btn.addEventListener("click", () => {
      el("feedback-comment-input").value = btn.dataset.preset;
    });
  });
  el("feedback-form").addEventListener("submit", submitFeedbackForm);

  const openDiffDrawer = () => {
    refreshRevisions();
    el("diff-drawer").classList.add("open");
  };
  el("btn-rev-badge").addEventListener("click", openDiffDrawer);
  el("btn-toast-diff").addEventListener("click", openDiffDrawer);
  el("btn-toast-close").addEventListener("click", () => (el("closed-loop-toast").hidden = true));
  el("btn-close-diff-drawer").addEventListener("click", () => el("diff-drawer").classList.remove("open"));

  el("revision-strip").addEventListener("click", async (e) => {
    const btn = e.target.closest("button[data-rollback-rev]");
    if (!btn || !session) return;
    const targetRev = Number(btn.dataset.rollbackRev);
    const res = await fetch(`/api/v1/sessions/${encodeURIComponent(session.id)}/rollback`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ revision: targetRev }),
    });
    if (res.ok) {
      showLoopToast(`正在原位切换至 v${targetRev}...`);
      el("diff-drawer").classList.remove("open");
    }
  });

  el("btn-generate-pr").addEventListener("click", async () => {
    if (!latestFeedback) {
      el("diff-code-box").textContent = "请先通过「提意见」完成至少一轮云端改码闭环后再生成 PR 草案。";
      return;
    }
    const res = await fetch(`/api/v1/feedback/${encodeURIComponent(latestFeedback.id)}/pr`, { method: "POST" });
    if (res.ok) {
      const pr = await res.json();
      el("diff-drawer-title").textContent = `PR 草案已就绪 (${pr.head_branch} → ${pr.base_branch})`;
      el("diff-code-box").textContent = `# ${pr.title}\nBranch: ${pr.head_branch} -> ${pr.base_branch}\nCommit: ${pr.commit_sha}\n\n${pr.body}`;
    }
  });

  // iOS Assistive Controls
  el("btn-ios-home").addEventListener("click", () => sendHID({ type: "system_action", action: "home" }));
  el("btn-ios-rotate").addEventListener("click", () => sendHID({ type: "system_action", action: "rotate" }));
  el("btn-ios-shake").addEventListener("click", () => sendHID({ type: "system_action", action: "shake" }));
  el("btn-ios-ime").addEventListener("click", openIMESheet);
  el("btn-ios-logs").addEventListener("click", () => el("console-drawer").classList.toggle("open"));

  // macOS Virtual Trackpad & Shortcut Controls
  el("btn-mode-trackpad").addEventListener("click", () => setMacMode("trackpad"));
  el("btn-mode-direct").addEventListener("click", () => setMacMode("direct"));
  el("btn-mac-rightclick").addEventListener("click", () => sendHID({ type: "mouse_click", button: "right" }));
  el("btn-mac-autofit").addEventListener("click", () => sendHID({ type: "system_action", action: "focus_window" }));

  document.querySelectorAll(".key-chip[data-mod]").forEach((btn) => {
    btn.addEventListener("click", () => toggleModifier(btn.dataset.mod, btn));
  });

  el("btn-key-esc").addEventListener("click", () => triggerKey("Escape"));
  el("btn-key-tab").addEventListener("click", () => triggerKey("Tab"));
  el("btn-key-cmd-n").addEventListener("click", () => triggerKey("n", ["cmd"]));
  el("btn-key-cmd-w").addEventListener("click", () => triggerKey("w", ["cmd"]));
  el("btn-mac-ime").addEventListener("click", openIMESheet);
  el("btn-mac-logs").addEventListener("click", () => el("console-drawer").classList.toggle("open"));

  // Console Drawer & IME Modal
  el("btn-close-drawer").addEventListener("click", () => el("console-drawer").classList.remove("open"));
  el("ime-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const val = el("ime-text-input").value.trim();
    if (val) sendHID({ type: "text_input", text: val });
    el("ime-sheet").hidden = true;
  });
  el("ime-sheet").addEventListener("click", (e) => {
    if (e.target === el("ime-sheet")) el("ime-sheet").hidden = true;
  });

  // End Session & Retry
  el("btn-end-session").addEventListener("click", async () => {
    if (!session) return;
    await fetch(`/api/v1/sessions/${encodeURIComponent(session.id)}`, { method: "DELETE" });
    showEndedOverlay("用户主动结束预览");
  });

  el("btn-retry-session").addEventListener("click", () => {
    el("btn-retry-session").hidden = true;
    bootOrJoinSession();
  });

  // Telemetry & Ping Loop
  setInterval(() => {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(
        JSON.stringify({
          type: "hid_event",
          hid: { seq: ++seq, client_ts: Date.now(), type: "system_action", action: "ping" },
        })
      );
    }
    if (session) {
      const idleLimit = session.idle_timeout_sec || 180;
      const elapsed = Math.floor((Date.now() - lastInteractTs) / 1000);
      const remain = Math.max(0, idleLimit - elapsed);
      el("hud-idle").textContent = `${remain}s`;
    }
    currentFps = frameCount > 0 ? 60 : 0;
    el("hud-fps").textContent = `${currentFps}fps`;
    frameCount = 0;
  }, 2000);

  bootOrJoinSession();
});
