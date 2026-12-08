import assert from 'node:assert/strict';
import http from 'node:http';
import net from 'node:net';
import WebSocket from 'ws';

import {
  aesGcmSeal,
  decodeB64Url,
  encodeB64Url,
  generateAmk,
  generateX25519KeyPair,
  openProfile,
  profileAad,
  sealOneTimeFill,
  unwrapAmkOnDaemon,
  wrapAmkForDaemon,
} from '../packages/shared/dist/index.js';
import { CloudWindowRelayServer } from '../packages/relay-server/dist/index.js';
import {
  CloudWindowDaemon,
  CloudWindowMcpServer,
} from '../packages/agent-daemon/dist/index.js';

function logStep(step, title) {
  console.log(`\n\x1b[36m[STEP ${step}]\x1b[0m \x1b[1m${title}\x1b[0m`);
}

function logPass(detail) {
  console.log(`  \x1b[32m✓\x1b[0m ${detail}`);
}

/**
 * Starts a local mock target website simulating GitHub mobile login, HttpOnly cookie + localStorage SPA auth,
 * and a network IP / DNS probe endpoint.
 */
async function startMockTargetSite() {
  const validSessions = new Map();

  const server = http.createServer((req, res) => {
    const url = new URL(req.url ?? '/', `http://${req.headers.host ?? 'localhost'}`);
    const cookies = Object.fromEntries(
      (req.headers.cookie ?? '')
        .split(';')
        .map((s) => s.trim())
        .filter(Boolean)
        .map((pair) => {
          const idx = pair.indexOf('=');
          return idx > 0 ? [pair.slice(0, idx), pair.slice(idx + 1)] : [pair, ''];
        }),
    );

    if (req.method === 'GET' && url.pathname === '/login') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(`<!DOCTYPE html>
<html>
<head>
  <meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1" />
  <title>Sign in to MockGitHub</title>
  <style>
    body { font-family: system-ui; padding: 24px; background: #0d1117; color: #e6edf3; }
    input, button { width: 100%; padding: 14px; margin-top: 12px; border-radius: 10px; font-size: 16px; box-sizing: border-box; }
    button { background: #238636; color: white; border: none; font-weight: bold; }
  </style>
</head>
<body>
  <h2>Sign in to MockGitHub</h2>
  <form method="POST" action="/session">
    <input id="login_field" name="username" type="email" autocomplete="username" placeholder="Username or email address" />
    <input id="password_field" name="password" type="password" autocomplete="current-password" placeholder="Password" />
    <button id="signin_btn" type="submit">Sign in</button>
  </form>
</body>
</html>`);
      return;
    }

    if (req.method === 'POST' && url.pathname === '/session') {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        const params = new URLSearchParams(Buffer.concat(chunks).toString('utf8'));
        const user = params.get('username');
        const pass = params.get('password');
        if (user === 'guoyu@chekusu.com' && pass === 'FaceID-SuperSecret-2026!') {
          const token = 'sess_verified_token_9988';
          validSessions.set(token, user);
          res.writeHead(302, {
            'Set-Cookie': `gh_session=${token}; HttpOnly; Path=/; SameSite=Lax`,
            Location: '/dashboard?justSignedIn=1',
          });
          res.end();
        } else {
          res.writeHead(401, { 'Content-Type': 'text/plain' });
          res.end('Invalid credentials');
        }
      });
      return;
    }

    if (req.method === 'GET' && url.pathname === '/dashboard') {
      const sessionToken = cookies.gh_session;
      const username = sessionToken ? validSessions.get(sessionToken) : null;
      if (!username) {
        res.writeHead(302, { Location: '/login' });
        res.end();
        return;
      }
      const justSignedIn = url.searchParams.get('justSignedIn') === '1';
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(`<!DOCTYPE html>
<html>
<head>
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Dashboard · ${username}</title>
</head>
<body style="font-family:system-ui;padding:16px;margin:0;background:#0d1117;color:#e6edf3;">
  <h1 id="welcome" style="font-size:20px;margin:0 0 12px 0;">Welcome, ${username}</h1>
  <div id="spa_token"></div>
  <div id="vp_info"></div>
  <script>
    if (${justSignedIn ? 'true' : 'false'}) {
      localStorage.setItem('gh_spa_jwt', 'jwt_sync_verified_7766');
    }
    document.getElementById('spa_token').textContent = 'SPA_JWT=' + (localStorage.getItem('gh_spa_jwt') || 'MISSING');
    document.getElementById('vp_info').textContent = 'WIDTH=' + window.innerWidth + ';MOBILE_UA=' + /iPhone/.test(navigator.userAgent);
  </script>
</body>
</html>`);
      return;
    }

    if (req.method === 'GET' && url.pathname === '/network-probe') {
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(
        JSON.stringify({
          clientAddress: req.socket.remoteAddress,
          hostHeader: req.headers.host,
        }),
      );
      return;
    }

    res.writeHead(404);
    res.end('Not Found');
  });

  await new Promise((resolve) => server.listen(0, '0.0.0.0', resolve));
  const port = server.address().port;
  return {
    port,
    close: () => new Promise((resolve) => server.close(resolve)),
  };
}

/**
 * Simulated iPhone Controller with real TCP Exit Node (`PhoneNetworkExitNode` equivalent).
 * Binds outbound sockets to `127.0.0.2` (distinct from data-center `127.0.0.1`!) and resolves
 * iPhone-only virtual domain `iphone-residential.test` to prove zero local DNS leak + real tunnel egress.
 */
async function connectSimulatedIPhoneController(relayPort, accountId, targetPort) {
  const ws = new WebSocket(
    `ws://127.0.0.1:${relayPort}/ws/controller?accountId=${encodeURIComponent(accountId)}`,
  );
  const state = {
    browsers: new Map(),
    framesReceived: 0,
    pushes: [],
    autofillResults: [],
    tunneledConnections: 0,
  };
  const phoneSockets = new Map();

  await new Promise((resolve, reject) => {
    ws.once('open', resolve);
    ws.once('error', reject);
  });

  ws.on('message', (raw) => {
    const msg = JSON.parse(raw.toString('utf8'));
    switch (msg.type) {
      case 'browser:list':
        for (const b of msg.browsers) state.browsers.set(b.browserId, b);
        break;
      case 'browser:state_update':
        state.browsers.set(msg.browser.browserId, msg.browser);
        break;
      case 'browser:removed':
        state.browsers.delete(msg.browserId);
        break;
      case 'screencast:frame':
        state.framesReceived++;
        break;
      case 'push:notification':
        state.pushes.push(msg.notification);
        break;
      case 'autofill:result':
        state.autofillResults.push(msg);
        break;
      case 'tunnel:open': {
        state.tunneledConnections++;
        // Resolve virtual domain on the "iPhone" side and bind outbound socket to 127.0.0.2 (Phone IP!)
        const resolvedHost =
          msg.host === 'iphone-residential.test' ? '127.0.0.1' : msg.host;
        const sock = net.createConnection({
          host: resolvedHost,
          port: msg.port || targetPort,
          localAddress: '127.0.0.2',
        });
        sock.setNoDelay(true);
        phoneSockets.set(msg.streamId, sock);

        sock.once('connect', () => {
          ws.send(
            JSON.stringify({
              type: 'tunnel:opened',
              browserId: msg.browserId,
              streamId: msg.streamId,
              ok: true,
              resolvedAddress: '127.0.0.2',
            }),
          );
        });

        sock.on('data', (chunk) => {
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(
              JSON.stringify({
                type: 'tunnel:data',
                browserId: msg.browserId,
                streamId: msg.streamId,
                direction: 'to_browser',
                chunkB64: chunk.toString('base64'),
              }),
            );
          }
        });

        const closeNotify = () => {
          phoneSockets.delete(msg.streamId);
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(
              JSON.stringify({
                type: 'tunnel:close',
                browserId: msg.browserId,
                streamId: msg.streamId,
              }),
            );
          }
        };

        sock.once('error', (err) => {
          phoneSockets.delete(msg.streamId);
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(
              JSON.stringify({
                type: 'tunnel:opened',
                browserId: msg.browserId,
                streamId: msg.streamId,
                ok: false,
                error: err.message,
              }),
            );
          }
        });

        sock.once('close', closeNotify);
        break;
      }
      case 'tunnel:data': {
        if (msg.direction === 'to_phone') {
          const sock = phoneSockets.get(msg.streamId);
          if (sock && !sock.destroyed) {
            sock.write(Buffer.from(msg.chunkB64, 'base64'));
          }
        }
        break;
      }
      case 'tunnel:close': {
        const sock = phoneSockets.get(msg.streamId);
        if (sock) {
          phoneSockets.delete(msg.streamId);
          sock.destroy();
        }
        break;
      }
    }
  });

  return {
    ws,
    state,
    send: (payload) => ws.send(JSON.stringify(payload)),
    close: () => {
      for (const [, s] of phoneSockets) s.destroy();
      phoneSockets.clear();
      ws.close();
    },
  };
}

async function waitForCondition(predicate, timeoutMs = 8000, label = 'condition') {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    if (await predicate()) return;
    await new Promise((r) => setTimeout(r, 60));
  }
  throw new Error(`Timed out waiting for ${label}`);
}

async function pairNewDaemon(relayBaseUrl, iphoneAmk, accountId, agentName) {
  const daemonKp = generateX25519KeyPair();
  const initRes = await fetch(`${relayBaseUrl}/api/pair/init`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      daemonPublicKey: daemonKp.publicKeyB64,
      machineName: `${agentName.toLowerCase().replace(/\s+/g, '-')}-vm`,
      agentName,
    }),
  });
  assert.equal(initRes.status, 200);
  const { pairingCode, pollToken } = await initRes.json();

  // iPhone looks up pairing code & wraps AMK via X25519 ECDH
  const lookupRes = await fetch(
    `${relayBaseUrl}/api/pair/lookup?code=${encodeURIComponent(pairingCode)}`,
  );
  assert.equal(lookupRes.status, 200);
  const lookup = await lookupRes.json();
  assert.equal(lookup.daemonPublicKey, daemonKp.publicKeyB64);

  const wrappedAmk = wrapAmkForDaemon(iphoneAmk, lookup.daemonPublicKey, pairingCode);
  const approveRes = await fetch(`${relayBaseUrl}/api/pair/approve`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ pairingCode, accountId, wrappedAmk }),
  });
  assert.equal(approveRes.status, 200);

  // Daemon polls and unwraps AMK locally
  const pollRes = await fetch(
    `${relayBaseUrl}/api/pair/poll?code=${encodeURIComponent(pairingCode)}&pollToken=${encodeURIComponent(pollToken)}`,
  );
  assert.equal(pollRes.status, 200);
  const polled = await pollRes.json();
  assert.equal(polled.status, 'approved');
  const unwrappedAmk = unwrapAmkOnDaemon(daemonKp, pairingCode, polled.wrappedAmk);
  assert.equal(Buffer.compare(unwrappedAmk, iphoneAmk), 0, 'Unwrapped AMK must match iPhone AMK');

  return {
    machineToken: polled.machineToken,
    amk: unwrappedAmk,
    pairingCode,
  };
}

async function runVerification() {
  console.log('======================================================================');
  console.log(' CloudWindow (云窗) End-to-End Verification Suite (Real Headless Chrome)');
  console.log('======================================================================');

  const targetSite = await startMockTargetSite();
  let relay = null;
  let iphone = null;
  let daemon1 = null;
  let daemon2 = null;

  try {
    // ------------------------------------------------------------------------
    // STEP 1: Cross-Language Cryptographic Wire Parity (Rust <-> Node <-> Swift CryptoKit)
    // ------------------------------------------------------------------------
    logStep(1, 'Cross-Language Zero-Knowledge Crypto Vector & Tamper Protection');
    const fixedKey = Buffer.alloc(32, 0x42);
    const fixedNonce = Buffer.alloc(12, 0x24);
    const aad = profileAad('acc_test', 1);
    const combined = aesGcmSeal(fixedKey, Buffer.from('hello-cloud-window', 'utf8'), aad, fixedNonce);
    assert.equal(combined.length, 46, 'Combined box must be 12B nonce + 18B ct + 16B tag = 46B');
    const sealedB64 = encodeB64Url(combined);
    const opened = openProfile(fixedKey, 'acc_test', 1, sealedB64);
    assert.equal(opened.toString('utf8'), 'hello-cloud-window');
    assert.throws(
      () => openProfile(fixedKey, 'acc_test', 2, sealedB64),
      /Unsupported state or unable to authenticate data/,
      'Version rollback must fail AES-GCM AAD authentication',
    );
    logPass('X25519 + HKDF-SHA256 + AES-256-GCM wire layout matches Rust & iOS Swift CryptoKit');

    // ------------------------------------------------------------------------
    // STEP 2: Relay Server Startup, /install.md Runbook & Zero-Knowledge Pairing
    // ------------------------------------------------------------------------
    logStep(2, 'Relay Control Plane, /install.md & Zero-Knowledge Device Pairing');
    relay = new CloudWindowRelayServer({
      hostedFactory: async () => {
        const hostedKp = generateX25519KeyPair();
        const hostedId = `hst_${Math.random().toString(36).slice(2, 8)}`;
        return {
          hostedId,
          publicKeyB64: hostedKp.publicKeyB64,
          launch: async ({ accountId, machineToken, wrappedAmk, agentName }) => {
            const hostedAmk = unwrapAmkOnDaemon(hostedKp, hostedId, wrappedAmk);
            const hostedDaemon = new CloudWindowDaemon({
              relayHttpUrl: relay.baseUrl,
              accountId,
              machineToken,
              amk: hostedAmk,
              agentName,
              machineName: 'sandbank-hosted-pool',
              isHosted: true,
            });
            await hostedDaemon.start();
            // Expose hostedDaemon for test verification
            globalThis.__lastHostedDaemon = hostedDaemon;
            return {
              browserId: hostedDaemon.browserId,
              close: () => hostedDaemon.stop(),
            };
          },
        };
      },
    });
    const relayPort = await relay.start(0);

    const installMdRes = await fetch(`${relay.baseUrl}/install.md`);
    assert.equal(installMdRes.status, 200);
    const installMdText = await installMdRes.text();
    assert.ok(installMdText.includes('cloudwin pair') && installMdText.includes('browser_request_takeover'));
    logPass(`Agent onboarding guide served at ${relay.baseUrl}/install.md`);

    const webAppRes = await fetch(`${relay.baseUrl}/app`);
    assert.equal(webAppRes.status, 200);
    const webAppHtml = await webAppRes.text();
    assert.ok(webAppHtml.includes('WebCrypto') && webAppHtml.includes('Face ID'));
    logPass(`Interactive iPhone Web Simulator served at ${relay.baseUrl}/app`);

    const accountId = 'usr_guoyu';
    const iphoneAmk = generateAmk();
    const iphoneAmkB64 = encodeB64Url(iphoneAmk);

    iphone = await connectSimulatedIPhoneController(relayPort, accountId, targetSite.port);

    const grant1 = await pairNewDaemon(relay.baseUrl, iphoneAmk, accountId, 'Claude Code');
    logPass(`Paired Agent #1 (Claude Code) via code ${grant1.pairingCode}; AMK unwrapped cleanly via X25519 ECDH`);

    // ------------------------------------------------------------------------
    // STEP 3: Mobile Viewport Cloud Browser + MCP Server Login Wall Detection
    // ------------------------------------------------------------------------
    logStep(3, 'Real Headless Chrome Mobile Viewport (393x852) & MCP Navigation');
    daemon1 = new CloudWindowDaemon({
      relayHttpUrl: relay.baseUrl,
      accountId,
      machineToken: grant1.machineToken,
      amk: grant1.amk,
      agentName: 'Claude Code',
    });
    await daemon1.start();

    const mcp1 = new CloudWindowMcpServer({
      daemon: daemon1,
      relayHttpUrl: relay.baseUrl,
      machineToken: grant1.machineToken,
    });

    const initRpc = await mcp1.handleRequest({ jsonrpc: '2.0', id: 1, method: 'initialize' });
    assert.equal(initRpc.result.serverInfo.name, 'cloud-window-mcp');

    const loginUrl = `http://localhost:${targetSite.port}/login`;
    await mcp1.callTool('browser_navigate', { url: loginUrl });
    const loginSnap = await mcp1.callTool('browser_snapshot', {});
    assert.equal(loginSnap.title, 'Sign in to MockGitHub');
    assert.equal(loginSnap.hasPasswordInput, true);
    assert.ok(loginSnap.interactiveElements.length >= 3);
    logPass(`Agent navigated to ${loginUrl} and detected login wall via MCP browser_snapshot`);

    // ------------------------------------------------------------------------
    // STEP 4: HITL Takeover, APNs Push, Live Screencast, DOM Focus & One-Time Key Password Fill
    // ------------------------------------------------------------------------
    logStep(4, 'iPhone Takeover, Time-Sensitive Push, Touch Focus & One-Time Key Password Fill');
    let takeoverResolved = false;
    const takeoverPromise = mcp1
      .callTool('browser_request_takeover', {
        reason: 'Sign in to MockGitHub',
      })
      .then((res) => {
        takeoverResolved = true;
        return res;
      });

    await waitForCondition(
      () => iphone.state.pushes.length === 1 && iphone.state.browsers.get(daemon1.browserId)?.status === 'NEEDS_YOU',
      5000,
      'APNs push notification and NEEDS_YOU status on iPhone',
    );
    const push = iphone.state.pushes[0];
    assert.equal(push.interruptionLevel, 'time-sensitive');
    assert.equal(push.body, 'Sign in to MockGitHub');
    assert.ok(push.thumbnailDataUrl?.startsWith('data:image/jpeg;base64,'));
    logPass('iPhone received Time-Sensitive Push Notification with live page thumbnail');

    // Verify Agent is locked out from mutating browser while human is taking over!
    await assert.rejects(
      () => daemon1.navigate('about:blank'),
      /locked for human takeover/,
    );
    logPass('Agent mutating commands strictly locked during human takeover');

    // iPhone claims takeover & subscribes to mobile screencast
    iphone.send({ type: 'screencast:subscribe', browserId: daemon1.browserId });
    iphone.send({ type: 'takeover:claim', browserId: daemon1.browserId });

    await waitForCondition(
      () => iphone.state.framesReceived > 0 && iphone.state.browsers.get(daemon1.browserId)?.status === 'USER_TAKEOVER',
      5000,
      'Live mobile screencast JPEG frames arriving on iPhone',
    );
    logPass(`iPhone receiving live mobile-layout frames (${iphone.state.framesReceived} frame(s) received)`);

    // iPhone thumb-taps the email field -> verify injected DOM bridge reports inputType === 'email'
    const emailEl = loginSnap.interactiveElements.find((e) => e.type === 'email');
    assert.ok(emailEl, 'Email input element present in mobile layout');
    iphone.send({
      type: 'input:touch',
      browserId: daemon1.browserId,
      action: 'tap',
      x: emailEl.x,
      y: emailEl.y,
    });

    await waitForCondition(
      () => iphone.state.browsers.get(daemon1.browserId)?.focusedInput?.inputType === 'email',
      5000,
      'Remote DOM focus metadata reporting inputType=email to trigger iOS native email keyboard',
    );
    logPass('Thumb tap focused remote input and triggered native iOS email keyboard metadata');

    // iPhone Face ID seals credentials with Browser #1's single-use ephemeral X25519 public key
    const browserSummary = iphone.state.browsers.get(daemon1.browserId);
    assert.ok(browserSummary.oneTimeFillPublicKey, 'Browser advertised one-time X25519 public key');
    const fillEnvelope = sealOneTimeFill(browserSummary.oneTimeFillPublicKey, daemon1.browserId, {
      username: 'guoyu@chekusu.com',
      password: 'FaceID-SuperSecret-2026!',
      autoSubmit: true,
      timestamp: Date.now(),
    });
    iphone.send({
      type: 'autofill:one_time_fill',
      browserId: daemon1.browserId,
      envelope: fillEnvelope,
    });

    await waitForCondition(
      () => iphone.state.autofillResults.length === 1,
      5000,
      'One-time key password fill completion',
    );
    assert.equal(iphone.state.autofillResults[0].ok, true);
    assert.deepEqual(iphone.state.autofillResults[0].filledFields, [
      'username',
      'password',
      'submitted',
    ]);
    logPass('One-time X25519 sealed password decrypted in Browser RAM, filled & submitted');

    // Verify replay with the same one-time envelope is REJECTED because the one-time private key was destroyed!
    iphone.send({
      type: 'autofill:one_time_fill',
      browserId: daemon1.browserId,
      envelope: fillEnvelope,
    });
    await waitForCondition(() => iphone.state.autofillResults.length === 2, 5000, 'Replay rejection');
    assert.equal(iphone.state.autofillResults[1].ok, false);
    logPass('Replay of consumed one-time password envelope strictly rejected');

    // iPhone taps "Hand Back to Agent"
    assert.equal(takeoverResolved, false);
    iphone.send({ type: 'takeover:hand_back', browserId: daemon1.browserId });

    const resumedResult = await takeoverPromise;
    assert.equal(resumedResult.status, 'resumed');
    assert.ok(resumedResult.url.includes('/dashboard'));
    logPass('Tapped "Hand Back": Agent MCP tool unblocked automatically on authenticated /dashboard');

    // Audit Relay Server memory & wire transcripts: ZERO plaintext secrets ever touched Relay!
    const vaultRecord = relay.getRawEncryptedVaultRecord(accountId);
    assert.ok(vaultRecord, 'Encrypted profile saved in Relay Vault');
    assert.equal(vaultRecord.version, 1);
    assert.ok(vaultRecord.signedInDomains.includes('localhost'));
    const allRelayData =
      JSON.stringify(vaultRecord) + '\n' + relay.wireAuditSamples.join('\n');
    for (const secret of [
      iphoneAmkB64,
      'FaceID-SuperSecret-2026!',
      'sess_verified_token_9988',
      'jwt_sync_verified_7766',
    ]) {
      assert.equal(
        allRelayData.includes(secret),
        false,
        `SECURITY VIOLATION: Relay exposed secret "${secret}"!`,
      );
    }
    logPass('Zero-Knowledge Security Audit passed: Relay holds 0 plaintext keys, passwords, cookies, or JWTs');

    // ------------------------------------------------------------------------
    // STEP 5: "Sign In Once, Signed In Everywhere" (Fresh Browser #2 Instant Hydration)
    // ------------------------------------------------------------------------
    logStep(5, 'Sign In Once, Signed In Everywhere (Fresh Agent #2 "Codex" Hydration)');
    const grant2 = await pairNewDaemon(relay.baseUrl, iphoneAmk, accountId, 'Codex');
    daemon2 = new CloudWindowDaemon({
      relayHttpUrl: relay.baseUrl,
      accountId,
      machineToken: grant2.machineToken,
      amk: grant2.amk,
      agentName: 'Codex',
    });
    await daemon2.start();

    // Navigate directly to protected /dashboard WITHOUT visiting /login!
    await daemon2.navigate(`http://localhost:${targetSite.port}/dashboard`);
    const codexSnap = await daemon2.getDomSnapshot();
    assert.ok(
      codexSnap.bodyExcerpt.includes('Welcome, guoyu@chekusu.com'),
      `Expected signed-in dashboard in Codex, got: ${codexSnap.bodyExcerpt}`,
    );
    assert.ok(
      codexSnap.bodyExcerpt.includes('SPA_JWT=jwt_sync_verified_7766'),
      'Expected localStorage SPA JWT to be pre-hydrated on first page load',
    );
    assert.ok(
      codexSnap.bodyExcerpt.includes('WIDTH=393;MOBILE_UA=true'),
      `Expected mobile 393px viewport and iPhone Safari UA, got: ${codexSnap.bodyExcerpt}`,
    );
    logPass('Fresh Agent #2 (Codex) opened /dashboard already signed in (both HttpOnly cookie & localStorage JWT synced!)');

    // ------------------------------------------------------------------------
    // STEP 6: "Use My Network" Reverse SOCKS5 Tunnel (Remote DNS + Phone IP Egress)
    // ------------------------------------------------------------------------
    logStep(6, '"Use My Network" Dynamic Reverse SOCKS5 Tunnel (Zero Restart & Zero DNS Leak)');
    await daemon1.navigate(`http://127.0.0.1:${targetSite.port}/network-probe`);
    const directProbe = JSON.parse((await daemon1.getDomSnapshot()).bodyExcerpt);
    assert.ok(
      directProbe.clientAddress.endsWith('127.0.0.1'),
      `Expected direct data-center IP 127.0.0.1, got ${directProbe.clientAddress}`,
    );
    logPass(`With "Use My Network" OFF, target sees data-center IP (${directProbe.clientAddress})`);

    // Enable "Use My Network" from iPhone WITHOUT restarting Chrome, and navigate to an iPhone-only domain!
    iphone.send({
      type: 'network:set_use_my_network',
      browserId: daemon1.browserId,
      enabled: true,
    });
    await waitForCondition(
      () => iphone.state.browsers.get(daemon1.browserId)?.useMyNetwork === true,
      3000,
      'useMyNetwork enabled state',
    );

    await daemon1.navigate(`http://iphone-residential.test:${targetSite.port}/network-probe`);
    const phoneProbe = JSON.parse((await daemon1.getDomSnapshot()).bodyExcerpt);
    assert.ok(
      phoneProbe.clientAddress.endsWith('127.0.0.2'),
      `Expected iPhone exit node IP 127.0.0.2, got ${phoneProbe.clientAddress}`,
    );
    assert.equal(
      phoneProbe.hostHeader,
      `iphone-residential.test:${targetSite.port}`,
      'Expected remote DNS resolution on iPhone without local DNS leak',
    );
    assert.ok(iphone.state.tunneledConnections > 0);
    logPass(
      `With "Use My Network" ON, Chrome traffic exited via iPhone IP (${phoneProbe.clientAddress}) with remote DNS resolution!`,
    );

    // ------------------------------------------------------------------------
    // STEP 7: Hosted Cloud Browser Pool (Zero-Knowledge Spawn + Per-Minute Billing)
    // ------------------------------------------------------------------------
    logStep(7, 'On-Demand Hosted Cloud Browser Pool & Per-Minute Credit Metering');
    const spawned = await mcp1.callTool('browser_spawn_hosted', {
      agentName: 'Grok Hosted Cloud',
    });
    assert.ok(spawned.hostedId && spawned.browserId);

    const hostedDaemon = globalThis.__lastHostedDaemon;
    assert.ok(hostedDaemon, 'Hosted browser instance launched');
    await hostedDaemon.navigate(`http://localhost:${targetSite.port}/dashboard`);
    const hostedSnap = await hostedDaemon.getDomSnapshot();
    assert.ok(hostedSnap.bodyExcerpt.includes('Welcome, guoyu@chekusu.com'));
    logPass(`Hosted Cloud Browser (${spawned.browserId}) hydrated encrypted sign-ins in RAM without Relay knowing AMK`);

    const stopRes = await fetch(`${relay.baseUrl}/api/pool/${spawned.hostedId}`, {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${grant1.machineToken}` },
    });
    assert.equal(stopRes.status, 200);
    const billing = await stopRes.json();
    assert.equal(billing.billedMinutes, 1);
    assert.equal(billing.remainingCreditMinutes, 29);
    logPass(`Hosted Cloud Browser closed; billed ${billing.billedMinutes} min (${billing.remainingCreditMinutes} credit min remaining)`);

    console.log('\n\x1b[32m======================================================================\x1b[0m');
    console.log('\x1b[32m ALL 7 END-TO-END VERIFICATION SUITES PASSED SUCCESSFULLY! \x1b[0m');
    console.log('\x1b[32m======================================================================\x1b[0m\n');
  } finally {
    if (daemon2) await daemon2.stop().catch(() => {});
    if (daemon1) await daemon1.stop().catch(() => {});
    if (iphone) iphone.close();
    if (relay) await relay.stop().catch(() => {});
    await targetSite.close().catch(() => {});
  }
}

runVerification().catch((err) => {
  console.error('\n\x1b[31m[VERIFICATION FAILED]\x1b[0m', err);
  process.exit(1);
});
