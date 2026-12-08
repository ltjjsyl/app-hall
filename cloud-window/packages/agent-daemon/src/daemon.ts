import crypto from 'node:crypto';
import os from 'node:os';
import WebSocket from 'ws';
import {
  OneTimeFillSlot,
  openProfile,
  sealProfile,
  wrapAmkForDaemon,
  type BrowserSessionSummary,
  type BrowserStatus,
  type EncryptedVaultRecord,
  type FocusedInputMetadata,
  type OneTimeFillEnvelope,
  type OriginStorageSnapshot,
  type PortableAuthProfile,
  type RelayMessage,
  type SerializedCookie,
  type ViewportMode,
} from '@cloud-window/shared';
import { CdpPageClient, launchHeadlessChrome, type LaunchedChrome } from './cdp-client.js';
import {
  AGENT_DOM_SNAPSHOT_EXPRESSION,
  buildCredentialFillExpression,
  INJECTED_DOM_BRIDGE_SCRIPT,
} from './injected-dom-bridge.js';
import { DynamicSocks5Proxy, type TunnelBridge } from './socks5-proxy.js';

const MOBILE_UA =
  'Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1';
const DESKTOP_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';

export interface DaemonOptions {
  relayHttpUrl: string;
  accountId: string;
  machineToken: string;
  amk: Buffer; // 32-byte Account Master Key (never sent to Relay!)
  agentName?: string;
  machineName?: string;
  browserId?: string;
  isHosted?: boolean;
  initialViewport?: ViewportMode;
}

interface ActiveTunnelStream {
  onOpened: (ok: boolean, error?: string) => void;
  onData: (chunk: Buffer) => void;
  onClose: () => void;
}

export interface DomSnapshotResult {
  url: string;
  title: string;
  hasPasswordInput: boolean;
  bodyExcerpt: string;
  interactiveElements: Array<{
    ref: number;
    tag: string;
    type?: string;
    label: string;
    x: number;
    y: number;
  }>;
}

export class CloudWindowDaemon {
  public readonly browserId: string;
  public readonly accountId: string;
  private readonly relayHttpUrl: string;
  private readonly machineToken: string;
  private readonly amk: Buffer;
  private readonly agentName: string;
  private readonly machineName: string;
  private readonly isHosted: boolean;

  private socksProxy!: DynamicSocks5Proxy;
  private chrome!: LaunchedChrome;
  private cdp!: CdpPageClient;
  private relayWs: WebSocket | null = null;

  private status: BrowserStatus = 'IDLE';
  private takeoverReason?: string;
  private fillSlot: OneTimeFillSlot | null = null;
  private takeoverResolver: ((res: { status: 'resumed'; url: string; title: string }) => void) | null =
    null;

  private viewportMode: ViewportMode;
  private viewportWidth = 393;
  private viewportHeight = 852;
  private useMyNetwork = false;
  private currentUrl = 'about:blank';
  private currentTitle = 'New Tab';
  private canGoBack = false;
  private canGoForward = false;
  private signedInDomains: string[] = [];
  private thumbnailDataUrl?: string;
  private focusedInput: FocusedInputMetadata | null = null;

  private screencastSubscribed = false;
  private hydrationScriptId: string | null = null;
  private originStorageCache = new Map<string, Record<string, string>>();
  private activeStreams = new Map<string, ActiveTunnelStream>();
  private closed = false;

  constructor(options: DaemonOptions) {
    this.relayHttpUrl = options.relayHttpUrl.replace(/\/$/, '');
    this.accountId = options.accountId;
    this.machineToken = options.machineToken;
    this.amk = Buffer.from(options.amk);
    this.agentName = options.agentName ?? 'Claude Code';
    this.machineName = options.machineName ?? os.hostname();
    this.browserId = options.browserId ?? `brw_${crypto.randomBytes(5).toString('hex')}`;
    this.isHosted = options.isHosted ?? false;
    this.viewportMode = options.initialViewport ?? 'mobile';
  }

  public async start(): Promise<void> {
    const tunnelBridge: TunnelBridge = {
      isEnabled: () => this.useMyNetwork && this.relayWs?.readyState === WebSocket.OPEN,
      openStream: (streamId, host, port, callbacks) => {
        this.activeStreams.set(streamId, callbacks);
        this.sendRelay({
          type: 'tunnel:open',
          browserId: this.browserId,
          streamId,
          host,
          port,
        });
      },
      sendData: (streamId, chunk) => {
        this.sendRelay({
          type: 'tunnel:data',
          browserId: this.browserId,
          streamId,
          direction: 'to_phone',
          chunkB64: chunk.toString('base64'),
        });
      },
      closeStream: (streamId) => {
        this.activeStreams.delete(streamId);
        this.sendRelay({
          type: 'tunnel:close',
          browserId: this.browserId,
          streamId,
        });
      },
    };

    this.socksProxy = new DynamicSocks5Proxy(tunnelBridge);
    const socksPort = await this.socksProxy.start();

    this.chrome = await launchHeadlessChrome({ socksProxyPort: socksPort });
    this.cdp = await CdpPageClient.connectFirstPage(this.chrome.httpPort);

    await this.initializeCdpSession();
    await this.hydrateProfileFromVault();
    await this.connectRelayWebSocket();
    await this.refreshPageMetadataAndThumbnail();
    this.broadcastState();
  }

  public async stop(): Promise<void> {
    this.closed = true;
    for (const [, stm] of this.activeStreams) {
      stm.onClose();
    }
    this.activeStreams.clear();
    if (this.relayWs) {
      this.relayWs.close();
      this.relayWs = null;
    }
    if (this.cdp) {
      this.cdp.close();
    }
    if (this.chrome) {
      await this.chrome.close();
    }
    if (this.socksProxy) {
      await this.socksProxy.stop();
    }
    this.amk.fill(0);
  }

  public getSummary(): BrowserSessionSummary {
    return {
      browserId: this.browserId,
      accountId: this.accountId,
      agentName: this.agentName,
      machineName: this.machineName,
      isHosted: this.isHosted,
      status: this.status,
      takeoverReason: this.takeoverReason,
      oneTimeFillPublicKey: this.fillSlot?.publicKeyB64,
      currentUrl: this.currentUrl,
      currentTitle: this.currentTitle,
      canGoBack: this.canGoBack,
      canGoForward: this.canGoForward,
      viewportMode: this.viewportMode,
      viewportWidth: this.viewportWidth,
      viewportHeight: this.viewportHeight,
      useMyNetwork: this.useMyNetwork,
      signedInDomains: [...this.signedInDomains],
      thumbnailDataUrl: this.thumbnailDataUrl,
      focusedInput: this.focusedInput,
      lastActiveAt: Date.now(),
    };
  }

  // ==========================================================================
  // Agent Control Methods (Used by MCP Server & CLI)
  // ==========================================================================

  private assertAgentWritable(): void {
    if (this.status === 'NEEDS_YOU' || this.status === 'USER_TAKEOVER') {
      throw new Error(
        `Browser ${this.browserId} is currently locked for human takeover (${this.status}). Wait for takeover completion.`,
      );
    }
  }

  public async navigate(url: string): Promise<{ url: string; title: string }> {
    this.assertAgentWritable();
    this.status = 'AGENT_ACTIVE';
    await this.navigateInternal(url);
    return { url: this.currentUrl, title: this.currentTitle };
  }

  public async getDomSnapshot(): Promise<DomSnapshotResult> {
    const res = await this.cdp.send<{ result: { value: DomSnapshotResult } }>('Runtime.evaluate', {
      expression: AGENT_DOM_SNAPSHOT_EXPRESSION,
      returnByValue: true,
    });
    return res.result.value;
  }

  public async clickByRefOrCoords(target: { ref?: number; x?: number; y?: number }): Promise<void> {
    this.assertAgentWritable();
    let x = target.x;
    let y = target.y;
    if (typeof target.ref === 'number') {
      const snap = await this.getDomSnapshot();
      const el = snap.interactiveElements.find((item) => item.ref === target.ref);
      if (!el) {
        throw new Error(`Interactive element ref [${target.ref}] not found on page`);
      }
      x = el.x;
      y = el.y;
    }
    if (typeof x !== 'number' || typeof y !== 'number') {
      throw new Error('Either ref or (x, y) coordinates must be provided');
    }
    await this.dispatchTap(x, y);
    await new Promise((r) => setTimeout(r, 150));
    await this.refreshPageMetadataAndThumbnail();
    this.broadcastState();
  }

  public async typeText(text: string, submit = false): Promise<void> {
    this.assertAgentWritable();
    await this.insertTextInternal(text, submit);
  }

  public async setUseMyNetwork(enabled: boolean): Promise<void> {
    this.useMyNetwork = enabled;
    this.broadcastState();
  }

  public async spawnHostedBrowser(agentName = 'Hosted Cloud Agent'): Promise<{
    hostedId: string;
    browserId: string;
    billingRate: string;
  }> {
    const prepRes = await fetch(`${this.relayHttpUrl}/api/pool/prepare`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${this.machineToken}` },
    });
    if (!prepRes.ok) {
      throw new Error(`Pool prepare failed: ${await prepRes.text()}`);
    }
    const { hostedId, hostedPublicKey } = (await prepRes.json()) as {
      hostedId: string;
      hostedPublicKey: string;
    };
    const wrappedAmk = wrapAmkForDaemon(this.amk, hostedPublicKey, hostedId);
    const launchRes = await fetch(`${this.relayHttpUrl}/api/pool/launch`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${this.machineToken}`,
      },
      body: JSON.stringify({ hostedId, wrappedAmk, agentName }),
    });
    if (!launchRes.ok) {
      throw new Error(`Pool launch failed: ${await launchRes.text()}`);
    }
    return (await launchRes.json()) as {
      hostedId: string;
      browserId: string;
      billingRate: string;
    };
  }

  /**
   * Blocks Agent execution and notifies the user's iPhone (APNs push + Needs You banner).
   * Automatically rotates a fresh single-use X25519 keypair in RAM for Face ID password autofill.
   * When the human finishes and taps "Hand Back", syncs the new encrypted auth profile to the Vault!
   */
  public async requestHumanTakeover(
    reason: string,
    timeoutMs = 300_000,
  ): Promise<{ status: 'resumed'; url: string; title: string }> {
    this.takeoverReason = reason;
    this.fillSlot = new OneTimeFillSlot(this.browserId);
    this.status = 'NEEDS_YOU';
    await this.refreshPageMetadataAndThumbnail();
    this.broadcastState();

    this.sendRelay({
      type: 'takeover:request',
      browserId: this.browserId,
      reason,
      oneTimeFillPublicKey: this.fillSlot.publicKeyB64,
      thumbnailDataUrl: this.thumbnailDataUrl,
    });

    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.takeoverResolver = null;
        this.status = 'AGENT_ACTIVE';
        this.takeoverReason = undefined;
        this.fillSlot = null;
        this.broadcastState();
        reject(new Error(`Timed out waiting for human takeover (${timeoutMs}ms)`));
      }, timeoutMs);

      this.takeoverResolver = (result) => {
        clearTimeout(timer);
        resolve(result);
      };
    });
  }

  // ==========================================================================
  // Internal CDP & Viewport Management
  // ==========================================================================

  private async initializeCdpSession(): Promise<void> {
    await this.cdp.send('Page.enable');
    await this.cdp.send('Runtime.enable');
    await this.cdp.send('Network.enable');
    await this.cdp.send('Page.bringToFront');
    await this.cdp.send('Emulation.setFocusEmulationEnabled', { enabled: true });

    await this.cdp.send('Runtime.addBinding', { name: '__cwBridge' });
    await this.cdp.send('Page.addScriptToEvaluateOnNewDocument', {
      source: INJECTED_DOM_BRIDGE_SCRIPT,
    });

    await this.applyViewport(this.viewportMode);

    this.cdp.on('Runtime.bindingCalled', (params: { name: string; payload: string }) => {
      if (params.name !== '__cwBridge') return;
      try {
        const data = JSON.parse(params.payload);
        if (data.event === 'focus_change') {
          this.focusedInput = data.focusedInput ?? null;
          this.broadcastState();
        } else if (data.event === 'page_meta') {
          this.currentUrl = data.url || this.currentUrl;
          this.currentTitle = data.title || this.currentTitle;
          this.broadcastState();
        }
      } catch {
        // Ignore invalid binding payload
      }
    });

    this.cdp.on('Page.loadEventFired', async () => {
      await this.captureCurrentOriginStorage();
      await this.refreshPageMetadataAndThumbnail();
      this.broadcastState();
    });

    this.cdp.on(
      'Page.screencastFrame',
      async (params: { data: string; sessionId: number; metadata: any }) => {
        try {
          await this.cdp.send('Page.screencastFrameAck', { sessionId: params.sessionId });
        } catch {
          return;
        }
        this.thumbnailDataUrl = `data:image/jpeg;base64,${params.data}`;
        if (this.screencastSubscribed) {
          this.sendRelay({
            type: 'screencast:frame',
            browserId: this.browserId,
            sessionId: params.sessionId,
            dataB64: params.data,
            format: 'jpeg',
            viewportWidth: this.viewportWidth,
            viewportHeight: this.viewportHeight,
            timestamp: Date.now(),
          });
        }
      },
    );
  }

  public async applyViewport(
    mode: ViewportMode,
    customWidth?: number,
    customHeight?: number,
  ): Promise<void> {
    this.viewportMode = mode;
    if (mode === 'mobile') {
      this.viewportWidth = customWidth ?? 393;
      this.viewportHeight = customHeight ?? 852;
      await this.cdp.send('Emulation.setDeviceMetricsOverride', {
        width: this.viewportWidth,
        height: this.viewportHeight,
        screenWidth: this.viewportWidth,
        screenHeight: this.viewportHeight,
        deviceScaleFactor: 1,
        mobile: true,
      });
      await this.cdp.send('Emulation.setTouchEmulationEnabled', {
        enabled: true,
        maxTouchPoints: 5,
      });
      await this.cdp.send('Emulation.setUserAgentOverride', {
        userAgent: MOBILE_UA,
        platform: 'iPhone',
      });
    } else {
      this.viewportWidth = customWidth ?? 1280;
      this.viewportHeight = customHeight ?? 800;
      await this.cdp.send('Emulation.setDeviceMetricsOverride', {
        width: this.viewportWidth,
        height: this.viewportHeight,
        deviceScaleFactor: 1,
        mobile: false,
      });
      await this.cdp.send('Emulation.setTouchEmulationEnabled', {
        enabled: false,
      });
      await this.cdp.send('Emulation.setUserAgentOverride', {
        userAgent: DESKTOP_UA,
        platform: 'MacIntel',
      });
    }
  }

  private async navigateInternal(url: string): Promise<void> {
    const loadPromise = new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, 6_000);
      this.cdp.once('Page.loadEventFired', () => {
        clearTimeout(timer);
        resolve();
      });
    });
    await this.cdp.send('Page.navigate', { url });
    await loadPromise;
    await this.captureCurrentOriginStorage();
    await this.refreshPageMetadataAndThumbnail();
    this.broadcastState();
  }

  private async dispatchTap(x: number, y: number): Promise<void> {
    await this.cdp.send('Input.dispatchMouseEvent', {
      type: 'mouseMoved',
      x,
      y,
      button: 'none',
    });
    await this.cdp.send('Input.dispatchMouseEvent', {
      type: 'mousePressed',
      x,
      y,
      button: 'left',
      clickCount: 1,
    });
    await this.cdp.send('Input.dispatchMouseEvent', {
      type: 'mouseReleased',
      x,
      y,
      button: 'left',
      clickCount: 1,
    });
  }

  private async dispatchScroll(x: number, y: number, deltaX: number, deltaY: number): Promise<void> {
    await this.cdp.send('Input.dispatchMouseEvent', {
      type: 'mouseWheel',
      x,
      y,
      deltaX,
      deltaY,
    });
  }

  private async insertTextInternal(text: string, submit = false): Promise<void> {
    if (text.length > 0) {
      await this.cdp.send('Input.insertText', { text });
    }
    if (submit) {
      await this.dispatchSpecialKey('Enter');
    }
    await this.refreshPageMetadataAndThumbnail();
    this.broadcastState();
  }

  private async dispatchSpecialKey(key: 'Enter' | 'Backspace' | 'Tab' | 'Escape'): Promise<void> {
    const keyMap: Record<string, { code: string; keyCode: number; text?: string }> = {
      Enter: { code: 'Enter', keyCode: 13, text: '\r' },
      Backspace: { code: 'Backspace', keyCode: 8 },
      Tab: { code: 'Tab', keyCode: 9 },
      Escape: { code: 'Escape', keyCode: 27 },
    };
    const info = keyMap[key];
    if (!info) return;
    await this.cdp.send('Input.dispatchKeyEvent', {
      type: 'rawKeyDown',
      key,
      code: info.code,
      windowsVirtualKeyCode: info.keyCode,
      nativeVirtualKeyCode: info.keyCode,
    });
    if (info.text) {
      await this.cdp.send('Input.dispatchKeyEvent', {
        type: 'char',
        text: info.text,
        key,
      });
    }
    await this.cdp.send('Input.dispatchKeyEvent', {
      type: 'keyUp',
      key,
      code: info.code,
      windowsVirtualKeyCode: info.keyCode,
      nativeVirtualKeyCode: info.keyCode,
    });
  }

  private async refreshPageMetadataAndThumbnail(): Promise<void> {
    try {
      const hist = await this.cdp.send<{
        currentIndex: number;
        entries: Array<{ url: string; title: string }>;
      }>('Page.getNavigationHistory');
      const current = hist.entries[hist.currentIndex];
      if (current) {
        this.currentUrl = current.url;
        this.currentTitle = current.title || current.url;
      }
      this.canGoBack = hist.currentIndex > 0;
      this.canGoForward = hist.currentIndex < hist.entries.length - 1;

      const evalTitle = await this.cdp.send<{
        result: {
          value?: {
            url: string;
            title: string;
            focusedInput?: FocusedInputMetadata | null;
          };
        };
      }>('Runtime.evaluate', {
        expression:
          '({ url: location.href, title: document.title, focusedInput: typeof window.__cwReadFocus === "function" ? window.__cwReadFocus() : null })',
        returnByValue: true,
      });
      if (evalTitle.result?.value) {
        this.currentUrl = evalTitle.result.value.url || this.currentUrl;
        this.currentTitle = evalTitle.result.value.title || this.currentTitle;
        if (evalTitle.result.value.focusedInput !== undefined) {
          this.focusedInput = evalTitle.result.value.focusedInput;
        }
      }

      if (this.currentUrl !== 'about:blank') {
        const shot = await this.cdp.send<{ data: string }>('Page.captureScreenshot', {
          format: 'jpeg',
          quality: 65,
        });
        if (shot.data) {
          this.thumbnailDataUrl = `data:image/jpeg;base64,${shot.data}`;
          if (this.screencastSubscribed) {
            this.sendRelay({
              type: 'screencast:frame',
              browserId: this.browserId,
              sessionId: 0,
              dataB64: shot.data,
              format: 'jpeg',
              viewportWidth: this.viewportWidth,
              viewportHeight: this.viewportHeight,
              timestamp: Date.now(),
            });
          }
        }
      }
    } catch {
      // Ignore transient navigation race
    }
  }

  // ==========================================================================
  // Zero-Knowledge Profile Sync (AES-256-GCM Encrypted Cookies + localStorage)
  // ==========================================================================

  private async captureCurrentOriginStorage(): Promise<void> {
    try {
      const res = await this.cdp.send<{
        result: { value?: { origin: string; items: Record<string, string> } | null };
      }>('Runtime.evaluate', {
        expression: `(() => {
          try {
            if (!location.origin || location.origin === 'null') return null;
            const items = {};
            for (let i = 0; i < localStorage.length; i++) {
              const k = localStorage.key(i);
              if (k !== null) items[k] = localStorage.getItem(k);
            }
            return { origin: location.origin, items };
          } catch (_) { return null; }
        })()`,
        returnByValue: true,
      });
      const val = res.result?.value;
      if (val && val.origin && Object.keys(val.items).length > 0) {
        this.originStorageCache.set(val.origin, val.items);
      }
    } catch {
      // Ignore pages without localStorage access (e.g. about:blank)
    }
  }

  public async syncProfileToVault(): Promise<{ version: number; signedInDomains: string[] }> {
    await this.captureCurrentOriginStorage();
    const cookieRes = await this.cdp.send<{ cookies: SerializedCookie[] }>('Network.getAllCookies');
    const cookies = cookieRes.cookies ?? [];

    const origins: OriginStorageSnapshot[] = [];
    for (const [origin, localStorage] of this.originStorageCache.entries()) {
      origins.push({ origin, localStorage });
    }

    const domainSet = new Set<string>();
    for (const c of cookies) {
      const clean = c.domain.replace(/^\./, '').toLowerCase();
      if (clean) domainSet.add(clean);
    }
    for (const o of origins) {
      try {
        domainSet.add(new URL(o.origin).hostname.toLowerCase());
      } catch {
        // Ignore invalid origin
      }
    }
    this.signedInDomains = Array.from(domainSet).sort();

    // Fetch current vault version so we encrypt with the exact next monotonic version in AAD
    let currentVersion = 0;
    const getRes = await fetch(`${this.relayHttpUrl}/api/vault/profile`, {
      headers: { Authorization: `Bearer ${this.machineToken}` },
    });
    if (getRes.ok) {
      const existing = (await getRes.json()) as { record: EncryptedVaultRecord | null };
      if (existing.record) {
        currentVersion = existing.record.version;
      }
    }

    const nextVersion = currentVersion + 1;
    const profile: PortableAuthProfile = {
      exportedAt: Date.now(),
      sourceBrowserId: this.browserId,
      cookies,
      origins,
    };

    const sealedProfileB64 = sealProfile(
      this.amk,
      this.accountId,
      nextVersion,
      JSON.stringify(profile),
    );

    const putRes = await fetch(`${this.relayHttpUrl}/api/vault/profile`, {
      method: 'PUT',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${this.machineToken}`,
      },
      body: JSON.stringify({
        version: nextVersion,
        sealedProfileB64,
        signedInDomains: this.signedInDomains,
        updatedByBrowserId: this.browserId,
      }),
    });

    if (!putRes.ok) {
      const errText = await putRes.text();
      throw new Error(`Failed to upload encrypted profile to vault: ${errText}`);
    }

    return { version: nextVersion, signedInDomains: this.signedInDomains };
  }

  public async hydrateProfileFromVault(): Promise<boolean> {
    const res = await fetch(`${this.relayHttpUrl}/api/vault/profile`, {
      headers: { Authorization: `Bearer ${this.machineToken}` },
    });
    if (!res.ok) return false;

    const payload = (await res.json()) as { record: EncryptedVaultRecord | null };
    if (!payload.record) return false;

    const { version, sealedProfileB64, signedInDomains } = payload.record;
    const plaintext = openProfile(this.amk, this.accountId, version, sealedProfileB64);
    const profile = JSON.parse(plaintext.toString('utf8')) as PortableAuthProfile;
    plaintext.fill(0);

    if (profile.cookies.length > 0) {
      await this.cdp.send('Network.setCookies', {
        cookies: profile.cookies.map((c) => ({
          name: c.name,
          value: c.value,
          domain: c.domain,
          path: c.path || '/',
          expires: c.expires > 0 ? c.expires : undefined,
          httpOnly: c.httpOnly,
          secure: c.secure,
          sameSite: c.sameSite,
        })),
      });
    }

    const originMap: Record<string, Record<string, string>> = {};
    for (const entry of profile.origins) {
      this.originStorageCache.set(entry.origin, entry.localStorage);
      originMap[entry.origin] = entry.localStorage;
    }

    if (this.hydrationScriptId) {
      try {
        await this.cdp.send('Page.removeScriptToEvaluateOnNewDocument', {
          identifier: this.hydrationScriptId,
        });
      } catch {
        // Ignore
      }
    }

    if (Object.keys(originMap).length > 0) {
      const scriptRes = await this.cdp.send<{ identifier: string }>(
        'Page.addScriptToEvaluateOnNewDocument',
        {
          source: `(() => {
            try {
              const map = ${JSON.stringify(originMap)};
              const entries = map[location.origin];
              if (entries && !sessionStorage.getItem('__cw_ls_hydrated')) {
                for (const [k, v] of Object.entries(entries)) {
                  if (localStorage.getItem(k) === null) {
                    localStorage.setItem(k, v);
                  }
                }
                sessionStorage.setItem('__cw_ls_hydrated', '1');
              }
            } catch (_) {}
          })();`,
        },
      );
      this.hydrationScriptId = scriptRes.identifier;
    }

    this.signedInDomains = signedInDomains;
    return true;
  }

  // ==========================================================================
  // Relay WebSocket & Remote iPhone Controller Event Handling
  // ==========================================================================

  private async connectRelayWebSocket(): Promise<void> {
    const wsUrl =
      this.relayHttpUrl.replace(/^http/, 'ws') +
      `/ws/daemon?token=${encodeURIComponent(this.machineToken)}&browserId=${encodeURIComponent(this.browserId)}`;

    const ws = new WebSocket(wsUrl);
    this.relayWs = ws;

    await new Promise<void>((resolve, reject) => {
      ws.once('open', () => resolve());
      ws.once('error', reject);
    });

    ws.on('message', async (raw) => {
      try {
        const msg = JSON.parse(raw.toString('utf8')) as RelayMessage;
        await this.handleRelayMessage(msg);
      } catch (err) {
        console.error('[CloudWindowDaemon] Failed to handle relay message:', err);
      }
    });

    ws.on('close', () => {
      if (!this.closed) {
        this.screencastSubscribed = false;
      }
    });
  }

  private sendRelay(msg: RelayMessage): void {
    if (this.relayWs && this.relayWs.readyState === WebSocket.OPEN) {
      this.relayWs.send(JSON.stringify(msg));
    }
  }

  private broadcastState(): void {
    this.sendRelay({
      type: 'browser:state_update',
      browser: this.getSummary(),
    });
  }

  private async handleRelayMessage(msg: RelayMessage): Promise<void> {
    switch (msg.type) {
      case 'screencast:subscribe': {
        this.screencastSubscribed = true;
        if (!this.fillSlot) {
          this.fillSlot = new OneTimeFillSlot(this.browserId);
          this.broadcastState();
        }
        await this.cdp.send('Page.startScreencast', {
          format: 'jpeg',
          quality: 72,
          maxWidth: this.viewportWidth * 2,
          maxHeight: this.viewportHeight * 2,
          everyNthFrame: 1,
        });
        await this.refreshPageMetadataAndThumbnail();
        break;
      }

      case 'screencast:unsubscribe': {
        this.screencastSubscribed = false;
        try {
          await this.cdp.send('Page.stopScreencast');
        } catch {
          // Ignore
        }
        break;
      }

      case 'takeover:claim': {
        this.status = 'USER_TAKEOVER';
        if (!this.fillSlot) {
          this.fillSlot = new OneTimeFillSlot(this.browserId);
        }
        this.broadcastState();
        break;
      }

      case 'takeover:hand_back': {
        // Save and encrypt newly authenticated cookies/localStorage before resuming agent!
        await this.syncProfileToVault();
        this.status = 'AGENT_ACTIVE';
        this.takeoverReason = undefined;
        this.fillSlot = null;
        await this.refreshPageMetadataAndThumbnail();
        this.broadcastState();

        if (this.takeoverResolver) {
          const resolver = this.takeoverResolver;
          this.takeoverResolver = null;
          resolver({
            status: 'resumed',
            url: this.currentUrl,
            title: this.currentTitle,
          });
        }
        break;
      }

      case 'input:touch': {
        if (msg.action === 'tap' || msg.action === 'longPress') {
          await this.dispatchTap(msg.x, msg.y);
          await new Promise((r) => setTimeout(r, 120));
          await this.refreshPageMetadataAndThumbnail();
          this.broadcastState();
        } else if (msg.action === 'scroll') {
          await this.dispatchScroll(msg.x, msg.y, msg.deltaX ?? 0, msg.deltaY ?? 0);
        }
        break;
      }

      case 'input:text': {
        await this.insertTextInternal(msg.text, msg.submit ?? false);
        break;
      }

      case 'input:key': {
        await this.dispatchSpecialKey(msg.key);
        await new Promise((r) => setTimeout(r, 100));
        await this.refreshPageMetadataAndThumbnail();
        this.broadcastState();
        break;
      }

      case 'input:navigate': {
        if (msg.action === 'goto' && msg.url) {
          await this.navigateInternal(msg.url);
        } else if (msg.action === 'reload') {
          await this.cdp.send('Page.reload');
        } else if (msg.action === 'back' || msg.action === 'forward') {
          const hist = await this.cdp.send<{
            currentIndex: number;
            entries: Array<{ id: number }>;
          }>('Page.getNavigationHistory');
          const targetIdx =
            msg.action === 'back' ? hist.currentIndex - 1 : hist.currentIndex + 1;
          if (hist.entries[targetIdx]) {
            await this.cdp.send('Page.navigateToHistoryEntry', {
              entryId: hist.entries[targetIdx].id,
            });
          }
        }
        break;
      }

      case 'input:set_viewport': {
        await this.applyViewport(msg.mode, msg.width, msg.height);
        await this.refreshPageMetadataAndThumbnail();
        this.broadcastState();
        break;
      }

      case 'autofill:one_time_fill': {
        await this.handleOneTimeFill(msg.envelope);
        break;
      }

      case 'network:set_use_my_network': {
        this.useMyNetwork = msg.enabled;
        this.broadcastState();
        break;
      }

      case 'profile:updated_notify': {
        if (msg.sourceBrowserId !== this.browserId) {
          await this.hydrateProfileFromVault();
          this.broadcastState();
        }
        break;
      }

      case 'tunnel:opened': {
        const stm = this.activeStreams.get(msg.streamId);
        if (stm) {
          stm.onOpened(msg.ok, msg.error);
          if (!msg.ok) {
            this.activeStreams.delete(msg.streamId);
          }
        }
        break;
      }

      case 'tunnel:data': {
        if (msg.direction === 'to_browser') {
          const stm = this.activeStreams.get(msg.streamId);
          if (stm) {
            stm.onData(Buffer.from(msg.chunkB64, 'base64'));
          }
        }
        break;
      }

      case 'tunnel:close': {
        const stm = this.activeStreams.get(msg.streamId);
        if (stm) {
          this.activeStreams.delete(msg.streamId);
          stm.onClose();
        }
        break;
      }

      default:
        break;
    }
  }

  private async handleOneTimeFill(envelope: OneTimeFillEnvelope): Promise<void> {
    if (!this.fillSlot) {
      this.sendRelay({
        type: 'autofill:result',
        browserId: this.browserId,
        ok: false,
        filledFields: [],
        error: 'No active one-time fill key slot',
      });
      return;
    }

    try {
      const creds = this.fillSlot.consumeAndOpen(envelope);
      // Immediately rotate a fresh one-time key slot for any subsequent fill (e.g., 2FA step)
      this.fillSlot = new OneTimeFillSlot(this.browserId);

      const loadGuard = creds.autoSubmit
        ? new Promise<void>((resolve) => {
            const t = setTimeout(resolve, 1_200);
            this.cdp.once('Page.loadEventFired', () => {
              clearTimeout(t);
              resolve();
            });
          })
        : Promise.resolve();

      const evalRes = await this.cdp.send<{
        result: { value?: { ok: boolean; filledFields: string[] } };
      }>('Runtime.evaluate', {
        expression: buildCredentialFillExpression(creds),
        returnByValue: true,
      });

      // Zeroize credential strings in object reference
      creds.password = '';
      creds.username = '';
      creds.otp = undefined;

      await loadGuard;
      await this.captureCurrentOriginStorage();
      await this.refreshPageMetadataAndThumbnail();
      this.broadcastState();

      this.sendRelay({
        type: 'autofill:result',
        browserId: this.browserId,
        ok: evalRes.result?.value?.ok ?? false,
        filledFields: evalRes.result?.value?.filledFields ?? [],
      });
    } catch (err) {
      this.fillSlot = new OneTimeFillSlot(this.browserId);
      this.broadcastState();
      this.sendRelay({
        type: 'autofill:result',
        browserId: this.browserId,
        ok: false,
        filledFields: [],
        error: err instanceof Error ? err.message : 'Decryption failed',
      });
    }
  }
}
