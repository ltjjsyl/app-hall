import { renderQRCodeSVG } from "./qrcode-svg.js";

const PRESETS = {
  ios_simulator: {
    app_name: "PulsePay iOS",
    bundle_id: "com.apphall.pulsepay.ios",
    repo_url: "https://github.com/ltjjsyl/pulsepay-ios.git",
    branch: "feat/swiftui-checkout",
    scheme: "PulsePayApp",
    target_device: "iPhone 16 Pro (iOS 18.2)",
  },
  macos_vm: {
    app_name: "CraftCanvas Mac",
    bundle_id: "com.apphall.craftcanvas.mac",
    repo_url: "https://github.com/ltjjsyl/craftcanvas-macos.git",
    branch: "main",
    scheme: "CraftCanvasMac",
    target_device: "macOS 15 Sequoia VM (1280×800 HiDPI)",
  },
};

let currentPlatform = "ios_simulator";
let selectedBuildId = "bld-ios-finpulse";
let buildsCache = [];
let activeDockBuildId = null;

const el = (id) => document.getElementById(id);

function setPlatformForm(platform) {
  currentPlatform = platform;
  el("seg-platform-ios").classList.toggle("active", platform === "ios_simulator");
  el("seg-platform-macos").classList.toggle("active", platform === "macos_vm");

  const p = PRESETS[platform];
  el("input-app-name").value = p.app_name;
  el("input-bundle-id").value = p.bundle_id;
  el("input-repo-url").value = p.repo_url;
  el("input-branch").value = p.branch;
  el("input-scheme").value = p.scheme;
  el("input-target-device").value = p.target_device;
}

async function fetchClusterState() {
  try {
    const [healthRes, workersRes, buildsRes, fbRes] = await Promise.all([
      fetch("/api/v1/health"),
      fetch("/api/v1/workers"),
      fetch("/api/v1/builds"),
      fetch("/api/v1/feedback"),
    ]);
    const health = await healthRes.json();
    const workersData = await workersRes.json();
    const buildsData = await buildsRes.json();
    const fbData = fbRes.ok ? await fbRes.json() : { feedback: [] };

    renderTopStrip(health);
    renderWorkers(workersData.workers || []);
    buildsCache = buildsData.builds || [];
    if (!selectedBuildId && buildsCache.length > 0) {
      selectedBuildId = buildsCache[0].id;
    }
    renderBuilds(buildsCache);
    renderFeedbackLoops(fbData.feedback || []);
    updateDockSummary();
  } catch (err) {
    el("cluster-health-dot").classList.add("offline");
    el("cluster-health-text").textContent = "控制面连接断开";
  }
}

function renderFeedbackLoops(items) {
  const container = el("feedback-container");
  if (!container) return;
  if (!items.length) {
    container.innerHTML = `<p class="panel-desc">暂无手机端反馈记录。唤醒右侧预览后点击底部「提意见」，即可体验云端改码→自动编译自愈→原位热更新全闭环。</p>`;
    return;
  }

  container.innerHTML = items
    .map((fb) => {
      const badge =
        fb.status === "hot_reloaded"
          ? `<span class="tag tag-ready">已原位热更新至 v${fb.revision}</span>`
          : fb.status === "failed"
          ? `<span class="tag tag-failed">校验失败</span>`
          : `<span class="tag tag-building">闭环执行中 (${escapeHTML(fb.status)})</span>`;
      const diffPreview = fb.unified_diff
        ? `<details style="margin-top:8px;"><summary style="font-size:0.78rem;cursor:pointer;color:var(--accent-blue);font-weight:600;">查看生成的 SwiftUI Unified Diff (${escapeHTML(fb.commit_sha || "pending")})</summary><pre class="build-log-box mono" style="max-height:170px;">${escapeHTML(fb.unified_diff)}</pre></details>`
        : "";
      return `
      <article class="build-item" id="feedback-card-${fb.id}">
        <div class="build-top">
          <div class="build-name-group">
            <span class="build-name">${escapeHTML(fb.app_name)} · v${fb.revision}</span>
            ${badge}
            <span class="tag tag-ios">${escapeHTML(fb.coder_backend || "builtin")}</span>
            <span class="tag tag-macos">自愈校验 ${fb.attempts || 1} 轮</span>
          </div>
          <span class="mono" style="font-size:0.75rem;color:var(--text-tertiary)">${escapeHTML(fb.branch)}</span>
        </div>
        <div class="build-meta-row">
          <span><strong>反馈：</strong>${escapeHTML(fb.comment)}</span>
        </div>
        ${fb.summary ? `<div class="build-meta-row"><span><strong>云端改动：</strong>${escapeHTML(fb.summary)}</span></div>` : ""}
        ${diffPreview}
      </article>`;
    })
    .join("");
}

function renderTopStrip(h) {
  const online = (h.healthy_mac_workers || 0) > 0;
  el("cluster-health-dot").classList.toggle("offline", !online);
  el("cluster-health-text").textContent = online
    ? `${h.healthy_mac_workers} 台 Apple Silicon 节点在线`
    : "等待 Mac 节点注册";
  el("metric-ios-slots").textContent = `${h.ios_slots_free ?? 0} / ${h.ios_slots_total ?? 0}`;
  el("metric-mac-slots").textContent = `${h.macos_vm_slots_free ?? 0} / ${h.macos_vm_slots_total ?? 0}`;
  el("metric-active-sessions").textContent = `${h.active_sessions ?? 0}`;
}

function renderWorkers(workers) {
  const container = el("workers-container");
  if (!workers.length) {
    container.innerHTML = `<p class="panel-desc">暂无在线 Mac Worker 节点。请启动 <code>mac-worker</code> 守护进程。</p>`;
    return;
  }

  container.innerHTML = workers
    .map((w) => {
      const iosPct = w.max_ios_slots ? Math.round((w.active_ios_slots / w.max_ios_slots) * 100) : 0;
      const macPct = w.max_macos_slots ? Math.round((w.active_macos_slots / w.max_macos_slots) * 100) : 0;
      const macFull = w.active_macos_slots >= w.max_macos_slots;
      const modeBadge =
        w.mode === "simbox"
          ? `<span class="tag tag-ready">Ubuntu simbox</span>`
          : w.mode === "darwin"
          ? `<span class="tag tag-ios">macOS Darwin</span>`
          : `<span class="tag tag-macos">Simulated</span>`;
      return `
      <div class="worker-row" id="worker-card-${w.id}">
        <div>
          <div class="worker-title" style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
            <span>${escapeHTML(w.hostname || w.id)}</span>
            ${modeBadge}
          </div>
          <div class="worker-sub">${escapeHTML(w.chip)} · ${w.memory_gb}GB 内存 · SDK/Xcode ${escapeHTML(w.xcode_version)}</div>
        </div>
        <div class="quota-bars tabular">
          <div class="quota-box">
            <div class="quota-label">
              <span>编译槽位</span>
              <strong>${w.active_build_slots}/${w.max_build_slots}</strong>
            </div>
            <div class="quota-track"><div class="quota-fill" style="width:${Math.min(100, (w.active_build_slots / Math.max(1, w.max_build_slots)) * 100)}%"></div></div>
          </div>
          <div class="quota-box">
            <div class="quota-label">
              <span>iOS 模拟器池</span>
              <strong>${w.active_ios_slots}/${w.max_ios_slots}</strong>
            </div>
            <div class="quota-track"><div class="quota-fill" style="width:${iosPct}%"></div></div>
          </div>
          <div class="quota-box">
            <div class="quota-label">
              <span>macOS VM (SLA≤2)</span>
              <strong>${w.active_macos_slots}/${w.max_macos_slots}</strong>
            </div>
            <div class="quota-track"><div class="quota-fill ${macFull ? "sla-warn" : ""}" style="width:${macPct}%"></div></div>
          </div>
        </div>
      </div>`;
    })
    .join("");
}

function statusBadge(status) {
  switch (status) {
    case "ready":
      return `<span class="tag tag-ready">制品就绪 · 免签包</span>`;
    case "failed":
      return `<span class="tag tag-failed">构建失败</span>`;
    default:
      return `<span class="tag tag-building">构建中 (${escapeHTML(status)})</span>`;
  }
}

function renderBuilds(builds) {
  const container = el("builds-container");
  if (!builds.length) {
    container.innerHTML = `<p class="panel-desc">暂无构建记录。</p>`;
    return;
  }

  container.innerHTML = builds
    .map((b) => {
      const isMac = b.platform === "macos_vm";
      const isSelected = b.id === selectedBuildId;
      const durSec = b.total_duration_ms ? `${(b.total_duration_ms / 1000).toFixed(1)}s` : "执行中...";
      const cachePct = b.cache_hit_ratio ? `${Math.round(b.cache_hit_ratio * 100)}% 缓存命中` : "增量预热";
      const stagesHTML = (b.stages || [])
        .map((st) => `<span class="stage-pill tabular">${escapeHTML(st.stage)}: ${st.duration_ms}ms</span>`)
        .join("");

      return `
      <article class="build-item ${isSelected ? "selected" : ""}" id="build-card-${b.id}">
        <div class="build-top">
          <div class="build-name-group">
            <span class="build-name">${escapeHTML(b.app_name)}</span>
            <span class="tag ${isMac ? "tag-macos" : "tag-ios"}">${isMac ? "macOS Tart VM" : "iOS arm64 Sim"}</span>
            ${statusBadge(b.status)}
          </div>
          <span class="mono tabular" style="font-size:0.76rem;color:var(--text-tertiary)">${escapeHTML(b.id)}</span>
        </div>

        <div class="build-meta-row tabular">
          <span>设备: ${escapeHTML(b.target_device)}</span>
          <span>Scheme: <code>${escapeHTML(b.scheme)}</code></span>
          <span>耗时: <strong>${durSec}</strong></span>
          <span>${cachePct}</span>
          ${b.artifact_size_mb ? `<span>包体: ${b.artifact_size_mb.toFixed(1)} MB</span>` : ""}
        </div>

        ${stagesHTML ? `<div class="stage-strip">${stagesHTML}</div>` : ""}

        <div class="build-actions">
          <span class="decouple-note">
            ${b.status === "ready" && !b.build_slot_active ? "✓ 构建算力已释放 · 按需扫码零空转" : "正在占用编译工作区..."}
          </span>
          <div style="display:flex;gap:8px;">
            <button type="button" class="btn-secondary" data-action="select-qr" data-build-id="${b.id}" id="btn-qr-${b.id}">
              二维码与日志
            </button>
            ${
              b.status === "ready"
                ? `<button type="button" class="btn-primary" style="padding:7px 13px;font-size:0.81rem;" data-action="dock-preview" data-build-id="${b.id}" id="btn-preview-${b.id}">
                    手机端实时预览
                  </button>`
                : ""
            }
          </div>
        </div>
      </article>`;
    })
    .join("");
}

function updateDockSummary() {
  const job = buildsCache.find((b) => b.id === selectedBuildId) || buildsCache[0];
  if (!job) return;

  const fullURL = job.preview_url || `${window.location.origin}/m.html?build=${job.id}`;
  el("qr-app-title").textContent = `${job.app_name} (${job.platform === "macos_vm" ? "macOS" : "iOS"})`;
  el("qr-preview-link").href = fullURL;
  el("qr-preview-link").textContent = fullURL;
  el("link-open-mobile-fullscreen").href = fullURL;
  el("qr-svg-box").innerHTML = renderQRCodeSVG(fullURL);

  const logBox = el("selected-build-logs");
  logBox.textContent = (job.logs || []).join("\n");
  logBox.scrollTop = logBox.scrollHeight;
}

function launchDockedMobilePreview(buildId) {
  selectedBuildId = buildId;
  activeDockBuildId = buildId;
  renderBuilds(buildsCache);
  updateDockSummary();

  const iframe = el("docked-mobile-iframe");
  iframe.src = `/m.html?build=${encodeURIComponent(buildId)}&embed=1`;
  el("dock-placeholder").hidden = true;
  iframe.hidden = false;
  el("btn-close-dock-preview").hidden = false;
}

function closeDockedMobilePreview() {
  activeDockBuildId = null;
  const iframe = el("docked-mobile-iframe");
  iframe.src = "about:blank";
  iframe.hidden = true;
  el("dock-placeholder").hidden = false;
  el("btn-close-dock-preview").hidden = true;
  setTimeout(fetchClusterState, 250);
}

async function handleBuildSubmit(ev) {
  ev.preventDefault();
  const submitBtn = el("btn-trigger-build");
  submitBtn.disabled = true;
  submitBtn.textContent = "正在派发极速构建...";

  try {
    const payload = {
      app_name: el("input-app-name").value.trim(),
      bundle_id: el("input-bundle-id").value.trim(),
      platform: currentPlatform,
      repo_url: el("input-repo-url").value.trim(),
      branch: el("input-branch").value.trim(),
      scheme: el("input-scheme").value.trim(),
      target_device: el("input-target-device").value.trim(),
      xcode_version: "16.2",
      use_warm_cache: el("input-warm-cache").checked,
    };

    const res = await fetch("/api/v1/builds", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const created = await res.json();
    selectedBuildId = created.id;
    await fetchClusterState();
  } catch (err) {
    alert(`构建提交失败: ${err.message}`);
  } finally {
    submitBtn.disabled = false;
    submitBtn.textContent = "立即云端极速构建";
  }
}

function escapeHTML(str) {
  return String(str ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

document.addEventListener("DOMContentLoaded", () => {
  setPlatformForm("ios_simulator");

  el("seg-platform-ios").addEventListener("click", () => setPlatformForm("ios_simulator"));
  el("seg-platform-macos").addEventListener("click", () => setPlatformForm("macos_vm"));
  el("fast-build-form").addEventListener("submit", handleBuildSubmit);

  el("builds-container").addEventListener("click", (e) => {
    const btn = e.target.closest("button[data-action]");
    if (!btn) return;
    const buildId = btn.dataset.buildId;
    if (btn.dataset.action === "select-qr") {
      selectedBuildId = buildId;
      renderBuilds(buildsCache);
      updateDockSummary();
    } else if (btn.dataset.action === "dock-preview") {
      launchDockedMobilePreview(buildId);
    }
  });

  el("btn-launch-dock-preview").addEventListener("click", () => {
    if (selectedBuildId) launchDockedMobilePreview(selectedBuildId);
  });
  el("btn-close-dock-preview").addEventListener("click", closeDockedMobilePreview);

  fetchClusterState();
  setInterval(fetchClusterState, 1200);
});
