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
      if (
        msg.message === "idle_timeout_reclaimed" ||
        msg.message === "max_session_duration_reached" ||
        msg.message === "user_closed_preview"
      ) {
        showEndedOverlay(`云端会话已回收 (${msg.message})`);
      }
    }
  });

  ws.addEventListener("close", () => {
    el("live-dot").className = "m-live-dot closed";
  });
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
    const norm = renderer.clientToNormalized(e.clientX, e.clientY);
    spawnRipple(e.clientX, e.clientY);
    if (session?.platform === "macos_vm") {
      sendHID({
        type: "mouse_click",
        button: e.button === 2 ? "right" : "left",
        x: norm.x,
        y: norm.y,
      });
    } else {
      sendHID({ type: "touch_down", x: norm.x, y: norm.y });
    }
  });

  canvas.addEventListener("pointermove", (e) => {
    if (!activePointers.has(e.pointerId)) return;
    const prev = activePointers.get(e.pointerId);
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

    // Two-finger drag on macOS => Smooth scroll wheel
    if (session?.platform === "macos_vm" && activePointers.size >= 2 && prev) {
      const rect = canvas.getBoundingClientRect();
      const dy = (e.clientY - prev.y) / Math.max(1, rect.height);
      const dx = (e.clientX - prev.x) / Math.max(1, rect.width);
      sendHID({ type: "mouse_scroll", dx, dy });
      return;
    }

    if (session?.platform === "macos_vm" && macMode === "trackpad" && lastTrackpadPos) {
      const rect = canvas.getBoundingClientRect();
      const gain = 1.35; // Comfortable single-thumb reach across 1280x800 desktop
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

  // Desktop mouse wheel support when previewing inside browser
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

function closeIMESheet() {
  el("ime-sheet").hidden = true;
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
    closeIMESheet();
  });
  el("ime-sheet").addEventListener("click", (e) => {
    if (e.target === el("ime-sheet")) closeIMESheet();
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
