export function renderWebSimulatorHtml(): string {
  return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>CloudWindow (云窗) · iPhone Controller Preview</title>
  <style>
    :root {
      --bg: #0b0d12;
      --phone-bg: #12151e;
      --card: #1b2030;
      --card-border: #2a3148;
      --accent: #4f8cff;
      --warn: #ff9f43;
      --ok: #2ecc71;
      --text: #f3f5fa;
      --muted: #8f9bb3;
    }
    * { box-sizing: border-box; margin: 0; padding: 0; font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", sans-serif; }
    body {
      background: radial-gradient(circle at top, #192038 0%, var(--bg) 65%);
      color: var(--text);
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
      gap: 28px;
      flex-wrap: wrap;
    }
    .iphone-shell {
      width: 415px;
      height: 860px;
      background: var(--phone-bg);
      border-radius: 48px;
      border: 8px solid #262c3f;
      box-shadow: 0 28px 80px rgba(0,0,0,0.65);
      display: flex;
      flex-direction: column;
      overflow: hidden;
      position: relative;
    }
    .dynamic-island {
      margin: 10px auto 6px;
      background: #050608;
      border-radius: 20px;
      padding: 6px 16px;
      font-size: 12px;
      display: flex;
      align-items: center;
      gap: 8px;
      color: var(--muted);
      max-width: 90%;
    }
    .dynamic-island.alert { color: #111; background: var(--warn); font-weight: 600; cursor: pointer; }
    .header {
      padding: 12px 18px;
      display: flex;
      justify-content: space-between;
      align-items: center;
      border-bottom: 1px solid var(--card-border);
    }
    .header h1 { font-size: 18px; font-weight: 700; }
    .btn {
      background: var(--accent);
      color: #fff;
      border: none;
      border-radius: 10px;
      padding: 7px 12px;
      font-size: 13px;
      font-weight: 600;
      cursor: pointer;
    }
    .btn.secondary { background: #283046; color: var(--text); }
    .btn.warn { background: var(--warn); color: #141414; }
    .btn.ok { background: var(--ok); color: #0b1a12; }
    .home-scroll { flex: 1; overflow-y: auto; padding: 14px 16px; display: flex; flex-direction: column; gap: 12px; }
    .section-label { font-size: 12px; text-transform: uppercase; letter-spacing: 0.06em; color: var(--muted); margin-top: 4px; }
    .browser-card {
      background: var(--card);
      border: 1px solid var(--card-border);
      border-radius: 16px;
      padding: 12px;
      cursor: pointer;
      transition: transform 0.12s ease, border-color 0.12s ease;
      display: flex;
      gap: 12px;
      align-items: center;
    }
    .browser-card:hover { transform: translateY(-1px); border-color: var(--accent); }
    .browser-card.needs-you { border-color: var(--warn); box-shadow: 0 0 0 1px rgba(255,159,67,0.3); }
    .thumb {
      width: 60px; height: 96px; border-radius: 10px; background: #0d1018;
      object-fit: cover; border: 1px solid #2b3248; flex-shrink: 0;
    }
    .card-meta { flex: 1; min-width: 0; }
    .agent-pill {
      display: inline-block; font-size: 11px; padding: 2px 8px; border-radius: 99px;
      background: #28324e; color: #a9c4ff; margin-bottom: 4px; font-weight: 600;
    }
    .needs-pill { background: rgba(255,159,67,0.2); color: var(--warn); margin-left: 6px; }
    .card-title { font-size: 14px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
    .card-url { font-size: 12px; color: var(--muted); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; margin-top: 2px; }
    .domain-tags { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 6px; }
    .domain-tag { font-size: 10px; padding: 2px 6px; border-radius: 6px; background: #131722; color: #7ee2a8; }

    /* Takeover Full View */
    .takeover-view { display: none; flex-direction: column; flex: 1; overflow: hidden; background: #090b10; }
    .takeover-view.active { display: flex; }
    .takeover-banner {
      background: #261d10; border-bottom: 1px solid rgba(255,159,67,0.35);
      padding: 8px 12px; display: flex; align-items: center; justify-content: space-between; gap: 8px;
    }
    .takeover-banner span { font-size: 12px; color: #ffd09b; flex: 1; }
    .viewport-wrap {
      flex: 1; position: relative; display: flex; align-items: center; justify-content: center;
      overflow: hidden; background: #050608;
    }
    #screenImg {
      width: 100%; height: 100%; object-fit: contain; cursor: pointer; user-select: none;
    }
    .safari-bar {
      background: #171b28; border-top: 1px solid var(--card-border);
      padding: 8px 10px 12px; display: flex; flex-direction: column; gap: 8px;
    }
    .url-row { display: flex; gap: 6px; align-items: center; }
    .url-input {
      flex: 1; background: #0e111a; border: 1px solid #2b334a; color: var(--text);
      border-radius: 10px; padding: 7px 10px; font-size: 12px;
    }
    .toolbar-row { display: flex; justify-content: space-between; gap: 6px; }
    .modal {
      position: absolute; inset: 0; background: rgba(6,8,14,0.84);
      display: none; align-items: center; justify-content: center; padding: 20px; z-index: 20;
    }
    .modal.open { display: flex; }
    .modal-box {
      width: 100%; background: var(--card); border: 1px solid var(--card-border);
      border-radius: 20px; padding: 18px; display: flex; flex-direction: column; gap: 10px;
    }
    .modal-box h3 { font-size: 16px; }
    .modal-box input {
      background: #0e111a; border: 1px solid #2e3750; color: var(--text);
      border-radius: 10px; padding: 9px 12px; font-size: 13px;
    }
    .side-info { max-width: 360px; display: flex; flex-direction: column; gap: 12px; }
    .side-card { background: var(--card); border: 1px solid var(--card-border); border-radius: 16px; padding: 16px; font-size: 13px; line-height: 1.55; }
    code { background: #0d1018; padding: 2px 6px; border-radius: 6px; color: #8ec5ff; font-family: monospace; }
  </style>
</head>
<body>
  <div class="iphone-shell">
    <div id="island" class="dynamic-island">● 云窗 CloudWindow · 零知识已就绪</div>

    <div id="homeView" style="display:flex;flex-direction:column;flex:1;overflow:hidden;">
      <div class="header">
        <h1>云窗 Browsers</h1>
        <button class="btn" id="openPairBtn">+ 配对 Agent</button>
      </div>
      <div class="home-scroll" id="browserList"></div>
    </div>

    <div id="takeoverView" class="takeover-view">
      <div class="takeover-banner">
        <button class="btn secondary" id="backHomeBtn" style="padding:5px 9px;">‹ 返回</button>
        <span id="takeoverReasonText">正在实时查看云浏览器</span>
        <button class="btn ok" id="handBackBtn" style="padding:5px 10px;">交还 Agent</button>
      </div>
      <div class="viewport-wrap">
        <img id="screenImg" alt="Live Mobile Cloud Browser" />
      </div>
      <div class="safari-bar">
        <div class="url-row">
          <input id="addressInput" class="url-input" placeholder="输入网址..." />
          <button class="btn secondary" id="goUrlBtn">前往</button>
        </div>
        <div class="toolbar-row">
          <button class="btn secondary" id="keyboardBtn">⌨️ 键盘输入</button>
          <button class="btn warn" id="fillPwBtn">🔑 Face ID 填密码</button>
          <button class="btn secondary" id="netToggleBtn">🌐 用我的网络: 关</button>
        </div>
      </div>
    </div>

    <!-- Pairing Modal -->
    <div id="pairModal" class="modal">
      <div class="modal-box">
        <h3>配对新 Agent 浏览器</h3>
        <p style="font-size:12px;color:var(--muted);">通过 X25519 ECDH 端到端下发账户主密钥 (AMK)，中继服务器不可见。</p>
        <input id="pairCodeInput" placeholder="输入 6 位配对码 (如 CW-4829)" />
        <div style="display:flex;gap:8px;justify-content:flex-end;">
          <button class="btn secondary" id="closePairBtn">取消</button>
          <button class="btn" id="approvePairBtn">Face ID 授权配对</button>
        </div>
      </div>
    </div>

    <!-- Face ID One-Time Password Fill Modal -->
    <div id="fillModal" class="modal">
      <div class="modal-box">
        <h3>Face ID 一次性密钥填充</h3>
        <p style="font-size:12px;color:var(--muted);">使用目标浏览器内存中的一次性 X25519 公钥加密，明文永不经过中继。</p>
        <input id="fillUser" autocomplete="username" placeholder="用户名 / 邮箱" />
        <input id="fillPass" type="password" autocomplete="current-password" placeholder="密码 (支持系统密码库自动填充)" />
        <input id="fillOtp" autocomplete="one-time-code" placeholder="2FA 验证码 (可选)" />
        <div style="display:flex;gap:8px;justify-content:flex-end;">
          <button class="btn secondary" id="closeFillBtn">取消</button>
          <button class="btn warn" id="confirmFillBtn">加密填入并提交</button>
        </div>
      </div>
    </div>
  </div>

  <div class="side-info">
    <div class="side-card">
      <strong>CloudWindow iPhone 控制器预览</strong>
      <p style="margin-top:6px;color:var(--muted);">
        本页面使用浏览器原生 <code>WebCrypto (X25519 + HKDF-SHA256 + AES-256-GCM)</code> 实现与原生 iOS Swift <code>CryptoKit</code> 完全一致的零知识协议。
      </p>
      <p style="margin-top:8px;color:var(--muted);">
        对你的 AI Agent 发送：<br/>
        <code id="installCmd"></code>
      </p>
    </div>
    <div class="side-card" id="cryptoStatusCard">
      <div>账户 ID: <code id="accIdLabel">usr_demo</code></div>
      <div style="margin-top:4px;">本地主密钥指纹: <code id="amkFpLabel">生成中...</code></div>
      <div style="margin-top:4px;">最新推送通知: <span id="lastPushLabel" style="color:var(--warn);">暂无</span></div>
    </div>
  </div>

  <script type="module">
    const enc = new TextEncoder();
    const toB64Url = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf)))
      .replace(/\\+/g, '-').replace(/\\//g, '_').replace(/=+$/, '');
    const fromB64Url = (s) => {
      const pad = s.replace(/-/g, '+').replace(/_/g, '/');
      const bin = atob(pad + '='.repeat((4 - (pad.length % 4)) % 4));
      return Uint8Array.from(bin, (c) => c.charCodeAt(0));
    };

    document.getElementById('installCmd').textContent =
      'Read ' + location.origin + '/install.md and set up CloudWindow for me';

    // Load or generate persistent 256-bit Account Master Key (AMK) locally in browser storage
    const accountId = localStorage.getItem('cw_account_id') || 'usr_default';
    localStorage.setItem('cw_account_id', accountId);
    document.getElementById('accIdLabel').textContent = accountId;

    let amkBytes;
    const savedAmk = localStorage.getItem('cw_amk_b64');
    if (savedAmk) {
      amkBytes = fromB64Url(savedAmk);
    } else {
      amkBytes = crypto.getRandomValues(new Uint8Array(32));
      localStorage.setItem('cw_amk_b64', toB64Url(amkBytes));
    }
    const fpHash = await crypto.subtle.digest('SHA-256', amkBytes);
    document.getElementById('amkFpLabel').textContent = toB64Url(fpHash).slice(0, 12);

    async function aesGcmSealCombined(rawKey32, plaintextBytes, aadBytes) {
      const nonce = crypto.getRandomValues(new Uint8Array(12));
      const key = await crypto.subtle.importKey('raw', rawKey32, 'AES-GCM', false, ['encrypt']);
      const ctAndTag = new Uint8Array(
        await crypto.subtle.encrypt({ name: 'AES-GCM', iv: nonce, additionalData: aadBytes }, key, plaintextBytes)
      );
      const combined = new Uint8Array(12 + ctAndTag.length);
      combined.set(nonce, 0);
      combined.set(ctAndTag, 12);
      return combined;
    }

    async function x25519DeriveAndSeal(peerPubB64, saltBytes, infoStr, plaintextBytes, aadBuilder) {
      const peerPubRaw = fromB64Url(peerPubB64);
      const peerKey = await crypto.subtle.importKey('raw', peerPubRaw, { name: 'X25519' }, false, []);
      const eph = await crypto.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
      const ephPubRaw = new Uint8Array(await crypto.subtle.exportKey('raw', eph.publicKey));
      const sharedBits = await crypto.subtle.deriveBits({ name: 'X25519', public: peerKey }, eph.privateKey, 256);
      const hkdfBase = await crypto.subtle.importKey('raw', sharedBits, 'HKDF', false, ['deriveBits']);
      const derivedKey = new Uint8Array(
        await crypto.subtle.deriveBits(
          { name: 'HKDF', hash: 'SHA-256', salt: saltBytes, info: enc.encode(infoStr) },
          hkdfBase,
          256
        )
      );
      const aad = aadBuilder(peerPubRaw, ephPubRaw);
      const sealed = await aesGcmSealCombined(derivedKey, plaintextBytes, aad);
      return { senderPublicKey: toB64Url(ephPubRaw), targetPublicKey: toB64Url(peerPubRaw), sealedBox: toB64Url(sealed) };
    }

    let browsers = [];
    let activeBrowserId = null;
    const wsProto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const ws = new WebSocket(wsProto + '//' + location.host + '/ws/controller?accountId=' + encodeURIComponent(accountId));

    ws.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.type === 'browser:list') {
        browsers = msg.browsers;
        renderHome();
      } else if (msg.type === 'browser:state_update') {
        const idx = browsers.findIndex((b) => b.browserId === msg.browser.browserId);
        if (idx >= 0) browsers[idx] = msg.browser;
        else browsers.unshift(msg.browser);
        renderHome();
        if (activeBrowserId === msg.browser.browserId) updateTakeoverChrome(msg.browser);
      } else if (msg.type === 'browser:removed') {
        browsers = browsers.filter((b) => b.browserId !== msg.browserId);
        renderHome();
      } else if (msg.type === 'screencast:frame' && msg.browserId === activeBrowserId) {
        document.getElementById('screenImg').src = 'data:image/jpeg;base64,' + msg.dataB64;
      } else if (msg.type === 'push:notification') {
        document.getElementById('lastPushLabel').textContent =
          msg.notification.agentName + ': ' + msg.notification.body;
      }
    };

    function renderHome() {
      const listEl = document.getElementById('browserList');
      const island = document.getElementById('island');
      const needsYou = browsers.filter((b) => b.status === 'NEEDS_YOU');
      if (needsYou.length > 0) {
        island.className = 'dynamic-island alert';
        island.textContent = '⚠️ ' + needsYou[0].agentName + ': ' + (needsYou[0].takeoverReason || '需要你接管');
        island.onclick = () => openTakeover(needsYou[0].browserId);
      } else {
        island.className = 'dynamic-island';
        island.textContent = '● 云窗 CloudWindow · ' + browsers.length + ' 台云浏览器在线';
        island.onclick = null;
      }

      if (browsers.length === 0) {
        listEl.innerHTML = '<div style="text-align:center;color:var(--muted);padding:48px 16px;font-size:13px;">尚无在线云浏览器。<br/>让你的 Agent 阅读 <code>/install.md</code> 或点击右上角配对。</div>';
        return;
      }

      const sorted = [...browsers].sort((a, b) => (a.status === 'NEEDS_YOU' ? -1 : 1) - (b.status === 'NEEDS_YOU' ? -1 : 1));
      listEl.innerHTML = '<div class="section-label">所有 Agent 云浏览器</div>' + sorted.map((b) => {
        const isNeeds = b.status === 'NEEDS_YOU';
        const domains = (b.signedInDomains || []).map((d) => '<span class="domain-tag">✓ ' + d + '</span>').join('');
        return '<div class="browser-card ' + (isNeeds ? 'needs-you' : '') + '" data-id="' + b.browserId + '">' +
          (b.thumbnailDataUrl ? '<img class="thumb" src="' + b.thumbnailDataUrl + '"/>' : '<div class="thumb"></div>') +
          '<div class="card-meta">' +
            '<span class="agent-pill">' + b.agentName + '</span>' +
            (isNeeds ? '<span class="agent-pill needs-pill">待你接管</span>' : '') +
            '<div class="card-title">' + (b.takeoverReason || b.currentTitle || 'New Tab') + '</div>' +
            '<div class="card-url">' + b.currentUrl + '</div>' +
            '<div class="domain-tags">' + domains + '</div>' +
          '</div></div>';
      }).join('');

      listEl.querySelectorAll('.browser-card').forEach((el) => {
        el.addEventListener('click', () => openTakeover(el.getAttribute('data-id')));
      });
    }

    function openTakeover(browserId) {
      activeBrowserId = browserId;
      document.getElementById('homeView').style.display = 'none';
      document.getElementById('takeoverView').classList.add('active');
      const b = browsers.find((x) => x.browserId === browserId);
      if (b) {
        if (b.thumbnailDataUrl) document.getElementById('screenImg').src = b.thumbnailDataUrl;
        updateTakeoverChrome(b);
      }
      ws.send(JSON.stringify({ type: 'screencast:subscribe', browserId }));
      ws.send(JSON.stringify({ type: 'takeover:claim', browserId }));
    }

    function updateTakeoverChrome(b) {
      document.getElementById('addressInput').value = b.currentUrl || '';
      document.getElementById('takeoverReasonText').textContent =
        b.takeoverReason ? (b.agentName + ': ' + b.takeoverReason) : (b.agentName + ' · 手机视口 ' + b.viewportWidth + '×' + b.viewportHeight);
      document.getElementById('netToggleBtn').textContent =
        '🌐 用我的网络: ' + (b.useMyNetwork ? '开' : '关');
    }

    document.getElementById('backHomeBtn').onclick = () => {
      if (activeBrowserId) ws.send(JSON.stringify({ type: 'screencast:unsubscribe', browserId: activeBrowserId }));
      activeBrowserId = null;
      document.getElementById('takeoverView').classList.remove('active');
      document.getElementById('homeView').style.display = 'flex';
    };

    document.getElementById('handBackBtn').onclick = () => {
      if (!activeBrowserId) return;
      ws.send(JSON.stringify({ type: 'takeover:hand_back', browserId: activeBrowserId }));
      ws.send(JSON.stringify({ type: 'screencast:unsubscribe', browserId: activeBrowserId }));
      activeBrowserId = null;
      document.getElementById('takeoverView').classList.remove('active');
      document.getElementById('homeView').style.display = 'flex';
    };

    document.getElementById('screenImg').addEventListener('click', (e) => {
      const b = browsers.find((x) => x.browserId === activeBrowserId);
      if (!b) return;
      const rect = e.target.getBoundingClientRect();
      const x = Math.round(((e.clientX - rect.left) / rect.width) * b.viewportWidth);
      const y = Math.round(((e.clientY - rect.top) / rect.height) * b.viewportHeight);
      ws.send(JSON.stringify({ type: 'input:touch', browserId: activeBrowserId, action: 'tap', x, y }));
    });

    document.getElementById('goUrlBtn').onclick = () => {
      if (!activeBrowserId) return;
      let url = document.getElementById('addressInput').value.trim();
      if (url && !/^https?:\\/\\//i.test(url)) url = 'https://' + url;
      ws.send(JSON.stringify({ type: 'input:navigate', browserId: activeBrowserId, action: 'goto', url }));
    };

    document.getElementById('keyboardBtn').onclick = () => {
      if (!activeBrowserId) return;
      const text = prompt('使用手机原生键盘输入或粘贴文本：');
      if (text !== null) {
        ws.send(JSON.stringify({ type: 'input:text', browserId: activeBrowserId, text, submit: false }));
      }
    };

    document.getElementById('netToggleBtn').onclick = () => {
      const b = browsers.find((x) => x.browserId === activeBrowserId);
      if (!b) return;
      ws.send(JSON.stringify({ type: 'network:set_use_my_network', browserId: activeBrowserId, enabled: !b.useMyNetwork }));
    };

    // Pairing Flow
    document.getElementById('openPairBtn').onclick = () => document.getElementById('pairModal').classList.add('open');
    document.getElementById('closePairBtn').onclick = () => document.getElementById('pairModal').classList.remove('open');
    document.getElementById('approvePairBtn').onclick = async () => {
      const code = document.getElementById('pairCodeInput').value.trim();
      if (!code) return;
      const lookupRes = await fetch('/api/pair/lookup?code=' + encodeURIComponent(code));
      if (!lookupRes.ok) { alert('配对码无效或已过期'); return; }
      const info = await lookupRes.json();
      const env = await x25519DeriveAndSeal(
        info.daemonPublicKey,
        enc.encode(code),
        'cloud-window/v1/pairing-amk-wrap',
        amkBytes,
        (daemonPub, ephPub) => {
          const aad = new Uint8Array(64);
          aad.set(daemonPub, 0);
          aad.set(ephPub, 32);
          return aad;
        }
      );
      const appRes = await fetch('/api/pair/approve', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          pairingCode: code,
          accountId,
          wrappedAmk: { senderPublicKey: env.senderPublicKey, sealedBox: env.sealedBox }
        })
      });
      if (appRes.ok) {
        document.getElementById('pairModal').classList.remove('open');
        document.getElementById('pairCodeInput').value = '';
      }
    };

    // One-Time Key Password Fill Flow
    document.getElementById('fillPwBtn').onclick = () => document.getElementById('fillModal').classList.add('open');
    document.getElementById('closeFillBtn').onclick = () => document.getElementById('fillModal').classList.remove('open');
    document.getElementById('confirmFillBtn').onclick = async () => {
      const b = browsers.find((x) => x.browserId === activeBrowserId);
      if (!b || !b.oneTimeFillPublicKey) { alert('当前浏览器尚未就绪一次性密钥'); return; }
      const creds = {
        username: document.getElementById('fillUser').value,
        password: document.getElementById('fillPass').value,
        otp: document.getElementById('fillOtp').value || undefined,
        autoSubmit: true,
        timestamp: Date.now()
      };
      const env = await x25519DeriveAndSeal(
        b.oneTimeFillPublicKey,
        fromB64Url(b.oneTimeFillPublicKey),
        'cloud-window/v1/one-time-password-fill',
        enc.encode(JSON.stringify(creds)),
        () => enc.encode(b.browserId)
      );
      ws.send(JSON.stringify({ type: 'autofill:one_time_fill', browserId: b.browserId, envelope: env }));
      document.getElementById('fillPass').value = '';
      document.getElementById('fillOtp').value = '';
      document.getElementById('fillModal').classList.remove('open');
    };
  </script>
</body>
</html>`;
}
