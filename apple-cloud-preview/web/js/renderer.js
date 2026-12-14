/**
 * High-DPI Retina Canvas Stream Renderer for iOS Simulator & macOS Tart VM FrameStates.
 * Supports:
 *  - iOS 18 Portrait & Landscape device scenes, SpringBoard, and Shake Developer Sheet
 *  - macOS 15 Sequoia Desktop, Menu Bar, Hover-reactive AppKit/SwiftUI controls,
 *    Right-Click Context Menus (NSMenu), AXUIElement Window Auto-Fit zoom, and Virtual Cursor.
 */

export class StreamCanvasRenderer {
  constructor(canvas) {
    this.canvas = canvas;
    this.ctx = canvas.getContext("2d");
    this.lastFrame = null;
    this.showVirtualCursor = false;
  }

  /**
   * Maps a client pointer coordinate on the <canvas> into normalized [0, 1] host display coordinates,
   * accounting for macOS Window Auto-Fit crop when enabled.
   */
  clientToNormalized(clientX, clientY) {
    const rect = this.canvas.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) return { x: 0.5, y: 0.5 };
    let nx = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width));
    let ny = Math.min(1, Math.max(0, (clientY - rect.top) / rect.height));

    if (this.lastFrame && this.lastFrame.platform === "macos_vm" && this.lastFrame.window_auto_fit) {
      const fw = this.lastFrame.focused_window;
      if (fw && fw.w > 0 && fw.h > 0) {
        nx = fw.x + nx * fw.w;
        ny = fw.y + ny * fw.h;
      }
    }
    return { x: nx, y: ny };
  }

  render(frame, options = {}) {
    if (!frame) return;
    this.lastFrame = frame;
    this.showVirtualCursor = Boolean(options.showVirtualCursor);

    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const logicalW = frame.viewport_w || (frame.platform === "macos_vm" ? 1280 : 393);
    const logicalH = frame.viewport_h || (frame.platform === "macos_vm" ? 800 : 852);

    // Fit canvas cleanly into parent stage while preserving exact aspect ratio
    const stage = this.canvas.parentElement?.parentElement;
    if (stage) {
      const maxW = Math.max(240, stage.clientWidth - 20);
      const maxH = Math.max(240, stage.clientHeight - 20);
      const scale = Math.min(maxW / logicalW, maxH / logicalH);
      const cssW = Math.round(logicalW * scale);
      const cssH = Math.round(logicalH * scale);
      if (this.canvas.style.width !== `${cssW}px` || this.canvas.style.height !== `${cssH}px`) {
        this.canvas.style.width = `${cssW}px`;
        this.canvas.style.height = `${cssH}px`;
      }
    }

    const targetPixelW = Math.round(logicalW * dpr);
    const targetPixelH = Math.round(logicalH * dpr);
    if (this.canvas.width !== targetPixelW || this.canvas.height !== targetPixelH) {
      this.canvas.width = targetPixelW;
      this.canvas.height = targetPixelH;
    }

    const ctx = this.ctx;
    ctx.save();
    ctx.scale(dpr, dpr);

    if (frame.platform === "macos_vm") {
      this.renderMacOSFrame(ctx, frame, logicalW, logicalH);
    } else {
      this.renderIOSFrame(ctx, frame, logicalW, logicalH);
    }

    ctx.restore();
  }

  hitTestElement(normX, normY) {
    if (!this.lastFrame || !this.lastFrame.elements) return null;
    for (const el of this.lastFrame.elements) {
      const b = el.bounds;
      if (b && normX >= b.x && normX <= b.x + b.w && normY >= b.y && normY <= b.y + b.h) {
        return el;
      }
    }
    return null;
  }

  renderIOSFrame(ctx, f, W, H) {
    const theme = f.theme || {};
    const dark = Boolean(theme.dark_surface);
    const accent = theme.accent_color || "#0071e3";

    // Clean iOS 18 light or dark system background
    ctx.fillStyle = dark ? "#0f172a" : "#f4f6fa";
    ctx.fillRect(0, 0, W, H);

    // Status bar
    ctx.fillStyle = dark ? "#f8fafc" : "#111827";
    ctx.font = "600 13px -apple-system, Inter, sans-serif";
    const nowStr = new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
    ctx.fillText(nowStr, 26, 26);

    // Dynamic Island
    const islandW = 106;
    const islandH = 26;
    this.roundRect(ctx, (W - islandW) / 2, 10, islandW, islandH, 13, "#090d16");

    ctx.font = "600 11px -apple-system, Inter, sans-serif";
    ctx.fillStyle = dark ? "#f8fafc" : "#111827";
    ctx.textAlign = "right";
    ctx.fillText("5G  100%", W - 24, 26);
    ctx.textAlign = "left";

    if (f.active_screen === "springboard") {
      this.renderIOSSpringBoard(ctx, f, W, H);
      return;
    }

    // App Navigation Header + Live Revision Pill
    ctx.fillStyle = dark ? "#f8fafc" : "#0f172a";
    ctx.font = "700 22px -apple-system, Inter, sans-serif";
    ctx.fillText(f.app_name || "iOS App", 24, 76);

    const revLabel = `v${f.revision || 1}`;
    this.roundRect(ctx, W - 70, 56, 46, 24, 12, accent);
    ctx.fillStyle = "#ffffff";
    ctx.font = "700 12px JetBrains Mono, monospace";
    ctx.textAlign = "center";
    ctx.fillText(revLabel, W - 47, 72);
    ctx.textAlign = "left";

    ctx.fillStyle = dark ? "#94a3b8" : "#475569";
    ctx.font = "500 12px -apple-system, Inter, sans-serif";
    ctx.fillText((f.status_banner || "arm64 Native Simulator").slice(0, 44), 24, 96);

    // Hero Live Telemetry Card
    this.roundRect(ctx, 24, 114, W - 48, 152, 18, dark ? "#1e293b" : "#0f172a");
    ctx.fillStyle = "#94a3b8";
    ctx.font = "500 12px -apple-system, Inter, sans-serif";
    const sectionTitles = {
      overview: "实时资产与渲染脉冲 (Overview)",
      analytics: "WebRTC 帧率与抖动遥测 (Telemetry)",
      settings: "云端免签沙箱信息 (Sandbox Info)",
    };
    ctx.fillText(sectionTitles[f.active_tab] || sectionTitles.overview, 40, 142);

    ctx.fillStyle = "#ffffff";
    ctx.font = "700 32px -apple-system, Inter, sans-serif";
    ctx.fillText(`${(f.metric_value || 0).toLocaleString()}`, 40, 184);

    // Mini sparkline waveform inside Hero Card
    ctx.strokeStyle = theme.accent_color || "#38bdf8";
    ctx.lineWidth = 2.2;
    ctx.beginPath();
    const basePts = [0.65, 0.52, 0.58, 0.36, 0.44, 0.25, 0.31, 0.18];
    const phase = ((f.seq || 0) % 10) * 0.015;
    basePts.forEach((pt, idx) => {
      const px = 40 + idx * ((W - 96) / (basePts.length - 1));
      const py = 204 + Math.sin(idx + phase * 8) * 8 + pt * 36;
      if (idx === 0) ctx.moveTo(px, py);
      else ctx.lineTo(px, py);
    });
    ctx.stroke();

    ctx.fillStyle = theme.accent_color || "#38bdf8";
    ctx.font = "500 11px JetBrains Mono, monospace";
    ctx.fillText(`${f.capture_backend || "ScreenCaptureKit 60fps"} • ${f.commit_sha || "base0001"}`, 40, 250);

    // Render interactive SwiftUI elements
    for (const el of f.elements || []) {
      this.renderIOSElement(ctx, el, W, H, theme);
    }

    if (f.active_screen === "debug_sheet") {
      ctx.fillStyle = "rgba(15, 23, 42, 0.56)";
      ctx.fillRect(0, 0, W, H);
      this.roundRect(ctx, 22, H * 0.25, W - 44, H * 0.46, 20, dark ? "#1e293b" : "#ffffff");
      ctx.fillStyle = dark ? "#f8fafc" : "#0f172a";
      ctx.font = "700 17px -apple-system, Inter, sans-serif";
      ctx.fillText("开发者摇一摇调试菜单 (Shake Menu)", 40, H * 0.30);
      for (const el of f.elements || []) {
        this.renderIOSElement(ctx, el, W, H, theme);
      }
    }

    // Bottom iOS Home Indicator
    this.roundRect(ctx, (W - 128) / 2, H - 14, 128, 5, 2.5, dark ? "#94a3b8" : "#1e293b");
  }

  renderIOSSpringBoard(ctx, f, W, H) {
    // Clean iOS Wallpaper tone
    ctx.fillStyle = "#dbeafe";
    ctx.fillRect(0, 44, W, H - 44);

    ctx.fillStyle = "#1e3a8a";
    ctx.font = "600 14px -apple-system, Inter, sans-serif";
    ctx.fillText("iOS 18.2 Simulator 主屏幕 (点击图标返回应用)", 24, 92);

    for (const el of f.elements || []) {
      const x = el.bounds.x * W;
      const y = el.bounds.y * H;
      const w = el.bounds.w * W;
      const h = el.bounds.h * H;
      this.roundRect(ctx, x, y, 68, 68, 16, el.active ? (f.theme?.accent_color || "#0071e3") : "#475569");
      ctx.fillStyle = "#ffffff";
      ctx.font = "700 22px -apple-system, Inter, sans-serif";
      ctx.fillText((el.label || "A").slice(0, 1), x + 25, y + 43);

      ctx.fillStyle = "#0f172a";
      ctx.font = "600 12px -apple-system, Inter, sans-serif";
      ctx.fillText(el.label, x, y + 88, w + 30);
    }
  }

  renderIOSElement(ctx, el, W, H, theme = {}) {
    const x = el.bounds.x * W;
    const y = el.bounds.y * H;
    const w = el.bounds.w * W;
    const h = el.bounds.h * H;
    const dark = Boolean(theme.dark_surface);
    const accent = theme.accent_color || "#0071e3";
    const btnRadius = theme.button_corner_radius || 13;

    if (el.kind === "button") {
      this.roundRect(ctx, x, y, w, h, btnRadius, el.active ? accent : dark ? "#334155" : "#e2e8f0");
      ctx.fillStyle = el.active || dark ? "#ffffff" : "#0f172a";
      ctx.font = "600 14px -apple-system, Inter, sans-serif";
      ctx.fillText(el.label, x + 16, y + 26);
      if (el.subtitle) {
        ctx.font = "500 12px -apple-system, Inter, sans-serif";
        ctx.fillStyle = el.active ? "rgba(255,255,255,0.86)" : dark ? "#cbd5e1" : "#475569";
        ctx.fillText(el.subtitle, x + 16, y + 46);
      }
    } else if (el.kind === "input") {
      this.roundRect(ctx, x, y, w, h, 12, dark ? "#1e293b" : "#ffffff", dark ? "#334155" : "#cbd5e1");
      ctx.fillStyle = dark ? "#94a3b8" : "#64748b";
      ctx.font = "600 10px -apple-system, Inter, sans-serif";
      ctx.fillText(el.label, x + 14, y + 18);
      ctx.fillStyle = dark ? "#f8fafc" : "#0f172a";
      ctx.font = "500 13px -apple-system, Inter, sans-serif";
      ctx.fillText((el.value || "").slice(0, 26), x + 14, y + 40);
    } else if (el.kind === "switch") {
      this.roundRect(ctx, x, y, w, h, 12, dark ? "#1e293b" : "#ffffff", dark ? "#334155" : "#e2e8f0");
      ctx.fillStyle = dark ? "#f8fafc" : "#0f172a";
      ctx.font = "500 13px -apple-system, Inter, sans-serif";
      ctx.fillText(el.label, x + 14, y + h / 2 + 5);

      // iOS UISwitch pill
      const swW = 46;
      const swH = 26;
      const swX = x + w - swW - 14;
      const swY = y + (h - swH) / 2;
      this.roundRect(ctx, swX, swY, swW, swH, 13, el.active ? "#16a34a" : "#64748b");
      ctx.fillStyle = "#ffffff";
      ctx.beginPath();
      ctx.arc(el.active ? swX + swW - 13 : swX + 13, swY + 13, 10.5, 0, Math.PI * 2);
      ctx.fill();
    } else if (el.kind === "tab") {
      this.roundRect(ctx, x, y, w, h, 12, el.active ? (dark ? "#1e293b" : "#dbeafe") : "transparent");
      ctx.fillStyle = el.active ? accent : dark ? "#94a3b8" : "#64748b";
      ctx.font = "600 13px -apple-system, Inter, sans-serif";
      ctx.textAlign = "center";
      ctx.fillText(el.label, x + w / 2, y + h / 2 + 5);
      ctx.textAlign = "left";
    }
  }

  renderMacOSFrame(ctx, f, W, H) {
    ctx.save();

    // Apply AXUIElement Window Auto-Fit zoom transform if active!
    if (f.window_auto_fit && f.focused_window && f.focused_window.w > 0) {
      const fw = f.focused_window;
      ctx.scale(1 / fw.w, 1 / fw.h);
      ctx.translate(-fw.x * W, -fw.y * H);
    }

    // macOS Sequoia Studio Desktop Wallpaper
    ctx.fillStyle = "#1e293b";
    ctx.fillRect(0, 0, W, H);

    // Top macOS System Menu Bar
    ctx.fillStyle = "rgba(15, 23, 42, 0.88)";
    ctx.fillRect(0, 0, W, 30);
    ctx.fillStyle = "#f8fafc";
    ctx.font = "600 13px -apple-system, Inter, sans-serif";
    ctx.fillText(`  ${f.app_name || "DeskFlow Studio"}    File    Edit    View    Window    Help`, 16, 20);

    ctx.textAlign = "right";
    ctx.font = "500 12px JetBrains Mono, monospace";
    ctx.fillStyle = "#cbd5e1";
    ctx.fillText(f.status_banner || "Tart VM Isolated • 1280×800 HiDPI", W - 16, 20);
    ctx.textAlign = "left";

    // Active NSWindow Frame
    const theme = f.theme || {};
    const dark = Boolean(theme.dark_surface);
    const accent = theme.accent_color || "#0071e3";
    const btnRad = theme.button_corner_radius ? Math.min(18, theme.button_corner_radius) : 7;

    const win = f.focused_window || { x: 0.06, y: 0.07, w: 0.88, h: 0.86 };
    const wx = win.x * W;
    const wy = win.y * H;
    const ww = win.w * W;
    const wh = win.h * H;

    this.roundRect(ctx, wx, wy, ww, wh, 12, dark ? "#0f172a" : "#ffffff", dark ? "#334155" : "#94a3b8");

    // NSWindow Titlebar + Toolbar area
    this.roundRect(ctx, wx, wy, ww, 58, 12, dark ? "#1e293b" : "#f1f5f9");
    ctx.fillStyle = dark ? "#1e293b" : "#f1f5f9";
    ctx.fillRect(wx, wy + 44, ww, 14);
    ctx.strokeStyle = dark ? "#334155" : "#cbd5e1";
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(wx, wy + 58);
    ctx.lineTo(wx + ww, wy + 58);
    ctx.stroke();

    // Left NSSplitView Sidebar background
    ctx.fillStyle = dark ? "#162032" : "#f8fafc";
    ctx.fillRect(wx + 1, wy + 59, ww * 0.245, wh - 60);
    ctx.beginPath();
    ctx.moveTo(wx + ww * 0.245, wy + 59);
    ctx.lineTo(wx + ww * 0.245, wy + wh - 1);
    ctx.stroke();

    // Document Tab Strip inside main editor pane
    const tabStartX = wx + ww * 0.265;
    const tabY = wy + 72;
    (f.open_tabs || ["MainBoard.flow"]).forEach((tabName, idx) => {
      const tx = tabStartX + idx * 156;
      const isAct = idx === (f.open_tabs.length - 1);
      this.roundRect(ctx, tx, tabY, 148, 30, 7, isAct ? (dark ? "#1e3a5f" : "#e0f2fe") : (dark ? "#1e293b" : "#f1f5f9"), isAct ? accent : (dark ? "#334155" : "#cbd5e1"));
      ctx.fillStyle = isAct ? (dark ? "#f8fafc" : accent) : (dark ? "#94a3b8" : "#475569");
      ctx.font = "600 12px -apple-system, Inter, sans-serif";
      ctx.fillText(tabName, tx + 12, tabY + 19);
    });

    // Interactive macOS UI Elements (with real-time onHover highlight!)
    const tlColors = { tl_close: "#ef4444", tl_min: "#f59e0b", tl_zoom: "#22c55e" };
    for (const el of f.elements || []) {
      if (el.kind === "menuitem") continue; // Draw context menu on top layer
      const x = el.bounds.x * W;
      const y = el.bounds.y * H;
      const w = el.bounds.w * W;
      const h = el.bounds.h * H;

      if (el.kind === "traffic_light") {
        ctx.fillStyle = tlColors[el.id] || "#94a3b8";
        ctx.beginPath();
        ctx.arc(x + 8, y + 10, el.hovered ? 8.5 : 7, 0, Math.PI * 2);
        ctx.fill();
        if (el.hovered) {
          ctx.strokeStyle = "#0f172a";
          ctx.lineWidth = 1.5;
          ctx.stroke();
        }
      } else if (el.kind === "button") {
        const bg = el.hovered
          ? accent
          : el.active
          ? accent
          : dark
          ? "#334155"
          : "#ffffff";
        const fg = el.hovered || el.active || dark ? "#ffffff" : "#0f172a";
        this.roundRect(ctx, x, y, w, h, btnRad, bg, dark ? "#475569" : "#cbd5e1");
        ctx.fillStyle = fg;
        ctx.font = "600 13px -apple-system, Inter, sans-serif";
        ctx.fillText(el.label, x + 12, y + h / 2 + 5);
      } else if (el.kind === "sidebar") {
        const bg = el.active ? (dark ? "#1e3a5f" : "#dbeafe") : el.hovered ? (dark ? "#334155" : "#e2e8f0") : "transparent";
        this.roundRect(ctx, x, y, w, h, 8, bg);
        ctx.fillStyle = el.active ? (dark ? "#f8fafc" : accent) : dark ? "#cbd5e1" : "#1e293b";
        ctx.font = el.active ? "600 13px -apple-system, Inter, sans-serif" : "500 13px -apple-system, Inter, sans-serif";
        ctx.fillText(el.label, x + 12, y + h / 2 + 5);
      } else if (el.kind === "input") {
        this.roundRect(ctx, x, y, w, h, 10, dark ? "#1e293b" : el.hovered ? "#f8fafc" : "#ffffff", el.hovered ? accent : dark ? "#334155" : "#cbd5e1");
        ctx.fillStyle = dark ? "#94a3b8" : "#64748b";
        ctx.font = "600 12px -apple-system, Inter, sans-serif";
        ctx.fillText(`${el.label}  •  ${el.subtitle || ""}`, x + 16, y + 26);
        ctx.fillStyle = dark ? "#f8fafc" : "#0f172a";
        ctx.font = "500 15px -apple-system, Inter, sans-serif";
        ctx.fillText((el.value || "").slice(0, 48), x + 16, y + 58);
      } else if (el.kind === "card" || el.kind === "switch") {
        this.roundRect(ctx, x, y, w, h, 10, dark ? "#1e293b" : el.hovered ? "#f0f9ff" : "#f8fafc", el.hovered ? accent : dark ? "#334155" : "#e2e8f0");
        ctx.fillStyle = dark ? "#cbd5e1" : "#334155";
        ctx.font = "600 13px -apple-system, Inter, sans-serif";
        ctx.fillText(el.label, x + 16, y + 34);
        ctx.fillStyle = dark ? "#f8fafc" : "#0f172a";
        ctx.font = "700 24px -apple-system, Inter, sans-serif";
        const valText = el.kind === "switch" ? (el.active ? "已开启 (ON)" : "已关闭 (OFF)") : el.value || "";
        ctx.fillText(valText, x + 16, y + 76);
      }
    }

    // Bottom Inspector Telemetry Footer inside NSWindow
    ctx.fillStyle = "#64748b";
    ctx.font = "500 12px JetBrains Mono, monospace";
    ctx.fillText(
      `Hovered: ${f.hovered_id || "none"}  |  Scroll: ${Math.round(f.scroll_offset || 0)}px  |  Auto-Fit: ${f.window_auto_fit ? "ON" : "OFF"}  |  ${f.encoder_codec || "H.264"}`,
      wx + ww * 0.265,
      wy + wh - 22
    );

    // Right-Click macOS NSMenu Context Menu
    if (f.context_menu && f.context_menu.visible) {
      const menuItems = (f.elements || []).filter((e) => e.kind === "menuitem");
      if (menuItems.length > 0) {
        const first = menuItems[0].bounds;
        const totalH = menuItems.length * first.h * H + 8;
        this.roundRect(ctx, first.x * W - 4, first.y * H - 4, first.w * W + 8, totalH, 9, "#1e293b", "#475569");
        for (const item of menuItems) {
          const ix = item.bounds.x * W;
          const iy = item.bounds.y * H;
          const iw = item.bounds.w * W;
          const ih = item.bounds.h * H;
          if (item.hovered) {
            this.roundRect(ctx, ix, iy, iw, ih - 2, 6, "#0284c7");
          }
          ctx.fillStyle = "#f8fafc";
          ctx.font = "500 13px -apple-system, Inter, sans-serif";
          ctx.fillText(item.label, ix + 12, iy + ih / 2 + 4);
        }
      }
    }

    // Precision macOS Virtual Trackpad Pointer Cursor
    if (this.showVirtualCursor) {
      const cx = (f.cursor_x ?? 0.5) * W;
      const cy = (f.cursor_y ?? 0.5) * H;
      ctx.save();
      ctx.translate(cx, cy);
      ctx.fillStyle = "#111827";
      ctx.strokeStyle = "#ffffff";
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.moveTo(0, 0);
      ctx.lineTo(0, 22);
      ctx.lineTo(5.5, 17);
      ctx.lineTo(10, 26);
      ctx.lineTo(13.5, 24.5);
      ctx.lineTo(9, 15.5);
      ctx.lineTo(16, 15.5);
      ctx.closePath();
      ctx.stroke();
      ctx.fill();
      ctx.restore();
    }

    ctx.restore();
  }

  roundRect(ctx, x, y, w, h, r, fill, stroke) {
    ctx.beginPath();
    ctx.roundRect(x, y, w, h, r);
    if (fill && fill !== "transparent") {
      ctx.fillStyle = fill;
      ctx.fill();
    }
    if (stroke) {
      ctx.strokeStyle = stroke;
      ctx.lineWidth = 1;
      ctx.stroke();
    }
  }
}
