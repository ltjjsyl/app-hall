import crypto from 'node:crypto';
import http from 'node:http';
import { WebSocketServer, WebSocket } from 'ws';
import type {
  BrowserSessionSummary,
  EncryptedVaultRecord,
  PushNotificationEvent,
  RelayMessage,
  WrappedAmkEnvelope,
} from '@cloud-window/shared';
import { renderInstallMarkdown } from './install-md.js';
import { renderWebSimulatorHtml } from './web-simulator-html.js';

interface PairingSession {
  pairingCode: string;
  pollToken: string;
  daemonPublicKey: string;
  machineName: string;
  agentName: string;
  createdAt: number;
  expiresAt: number;
  approved?: {
    accountId: string;
    machineToken: string;
    wrappedAmk: WrappedAmkEnvelope;
  };
}

interface MachineGrant {
  machineToken: string;
  accountId: string;
  machineName: string;
  agentName: string;
  createdAt: number;
}

export interface HostedRunnerHandle {
  hostedId: string;
  publicKeyB64: string;
  launch: (params: {
    accountId: string;
    machineToken: string;
    wrappedAmk: WrappedAmkEnvelope;
    agentName: string;
  }) => Promise<{ browserId: string; close: () => Promise<void> }>;
}

export type HostedRunnerFactory = () => Promise<HostedRunnerHandle>;

interface ActiveHostedInstance {
  hostedId: string;
  browserId: string;
  accountId: string;
  agentName: string;
  startedAt: number;
  stoppedAt?: number;
  close: () => Promise<void>;
}

/**
 * Zero-Knowledge Relay & Control Plane Server.
 * Never holds or sees plaintext Account Master Keys (AMK), browser cookies, or autofill passwords.
 */
export class CloudWindowRelayServer {
  private httpServer: http.Server;
  private wss: WebSocketServer;
  private listenPort = 0;

  private pairingSessions = new Map<string, PairingSession>();
  private machineGrants = new Map<string, MachineGrant>();
  // Zero-knowledge encrypted profile blobs indexed by accountId
  private encryptedVault = new Map<string, EncryptedVaultRecord>();
  // Origin write leases to prevent OAuth2 Refresh Token Rotation collisions across concurrent agents
  private originLeases = new Map<string, { browserId: string; expiresAt: number }>();

  // Connected sockets
  private daemonSockets = new Map<string, { ws: WebSocket; accountId: string }>();
  private browserSummaries = new Map<string, BrowserSessionSummary>();
  private controllerSockets = new Map<string, Set<WebSocket>>();
  private pushLog: PushNotificationEvent[] = [];
  // Audit log of raw relay messages for security verification tests (proving zero plaintext leaks)
  public readonly wireAuditSamples: string[] = [];

  // Hosted Cloud Browser Pool & Per-Minute Credit Ledger
  private hostedFactory?: HostedRunnerFactory;
  private pendingHosted = new Map<string, HostedRunnerHandle>();
  private activeHosted = new Map<string, ActiveHostedInstance>();
  private accountCreditMinutes = new Map<string, number>();

  constructor(options?: { hostedFactory?: HostedRunnerFactory }) {
    this.hostedFactory = options?.hostedFactory;
    this.httpServer = http.createServer((req, res) => this.handleHttp(req, res));
    this.wss = new WebSocketServer({ noServer: true });

    this.httpServer.on('upgrade', (req, socket, head) => {
      const url = new URL(req.url ?? '/', 'http://127.0.0.1');
      if (url.pathname === '/ws/daemon' || url.pathname === '/ws/controller') {
        this.wss.handleUpgrade(req, socket, head, (ws) => {
          if (url.pathname === '/ws/daemon') {
            this.handleDaemonSocket(ws, url);
          } else {
            this.handleControllerSocket(ws, url);
          }
        });
      } else {
        socket.destroy();
      }
    });
  }

  public get port(): number {
    return this.listenPort;
  }

  public get baseUrl(): string {
    return `http://127.0.0.1:${this.listenPort}`;
  }

  public getPushNotifications(accountId?: string): PushNotificationEvent[] {
    return accountId
      ? this.pushLog.filter((p) => p.accountId === accountId)
      : [...this.pushLog];
  }

  public getRawEncryptedVaultRecord(accountId: string): EncryptedVaultRecord | undefined {
    return this.encryptedVault.get(accountId);
  }

  public grantPrepaidMinutes(accountId: string, minutes: number): number {
    const next = (this.accountCreditMinutes.get(accountId) ?? 30) + minutes;
    this.accountCreditMinutes.set(accountId, next);
    return next;
  }

  public async start(port = 0): Promise<number> {
    await new Promise<void>((resolve, reject) => {
      this.httpServer.once('error', reject);
      this.httpServer.listen(port, '127.0.0.1', () => {
        const addr = this.httpServer.address();
        if (addr && typeof addr === 'object') {
          this.listenPort = addr.port;
        }
        resolve();
      });
    });
    return this.listenPort;
  }

  public async stop(): Promise<void> {
    for (const [, inst] of this.activeHosted) {
      await inst.close().catch(() => {});
    }
    this.activeHosted.clear();

    for (const [, entry] of this.daemonSockets) {
      entry.ws.close();
    }
    for (const [, set] of this.controllerSockets) {
      for (const ws of set) ws.close();
    }
    await new Promise<void>((resolve) => this.wss.close(() => resolve()));
    await new Promise<void>((resolve) => this.httpServer.close(() => resolve()));
  }

  // ==========================================================================
  // HTTP REST Endpoints
  // ==========================================================================

  private async handleHttp(req: http.IncomingMessage, res: http.ServerResponse): Promise<void> {
    try {
      const hostHeader = req.headers.host ?? `127.0.0.1:${this.listenPort}`;
      const url = new URL(req.url ?? '/', `http://${hostHeader}`);
      const base = `http://${hostHeader}`;

      if (req.method === 'GET' && url.pathname === '/health') {
        this.sendJson(res, 200, { ok: true, browsersOnline: this.browserSummaries.size });
        return;
      }

      if (req.method === 'GET' && (url.pathname === '/install.md' || url.pathname === '/install')) {
        res.writeHead(200, { 'Content-Type': 'text/markdown; charset=utf-8' });
        res.end(renderInstallMarkdown(base));
        return;
      }

      if (req.method === 'GET' && (url.pathname === '/app' || url.pathname === '/')) {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
        res.end(renderWebSimulatorHtml());
        return;
      }

      // 1. Device Pairing Flow (RFC 8628 + Zero-Knowledge ECDH AMK Wrapping)
      if (req.method === 'POST' && url.pathname === '/api/pair/init') {
        const body = await this.readJson(req);
        const digits = String(crypto.randomInt(1000, 9999));
        const pairingCode = `CW-${digits}`;
        const pollToken = crypto.randomBytes(16).toString('hex');
        const session: PairingSession = {
          pairingCode,
          pollToken,
          daemonPublicKey: String(body.daemonPublicKey),
          machineName: String(body.machineName ?? 'cloud-vm'),
          agentName: String(body.agentName ?? 'Claude Code'),
          createdAt: Date.now(),
          expiresAt: Date.now() + 300_000,
        };
        this.pairingSessions.set(pairingCode, session);
        this.sendJson(res, 200, { pairingCode, pollToken, expiresInSec: 300 });
        return;
      }

      if (req.method === 'GET' && url.pathname === '/api/pair/lookup') {
        const code = (url.searchParams.get('code') ?? '').trim().toUpperCase();
        const session = this.pairingSessions.get(code);
        if (!session || session.expiresAt < Date.now()) {
          this.sendJson(res, 404, { error: 'Pairing code not found or expired' });
          return;
        }
        this.sendJson(res, 200, {
          pairingCode: session.pairingCode,
          daemonPublicKey: session.daemonPublicKey,
          machineName: session.machineName,
          agentName: session.agentName,
        });
        return;
      }

      if (req.method === 'POST' && url.pathname === '/api/pair/approve') {
        const body = await this.readJson(req);
        this.wireAuditSamples.push(JSON.stringify(body));
        const code = String(body.pairingCode ?? '').trim().toUpperCase();
        const session = this.pairingSessions.get(code);
        if (!session || session.expiresAt < Date.now()) {
          this.sendJson(res, 404, { error: 'Pairing code not found or expired' });
          return;
        }
        const accountId = String(body.accountId ?? 'usr_default');
        const machineToken = `mch_${crypto.randomBytes(18).toString('base64url')}`;
        this.machineGrants.set(machineToken, {
          machineToken,
          accountId,
          machineName: session.machineName,
          agentName: session.agentName,
          createdAt: Date.now(),
        });
        session.approved = {
          accountId,
          machineToken,
          wrappedAmk: body.wrappedAmk as WrappedAmkEnvelope,
        };
        this.sendJson(res, 200, { ok: true, accountId });
        return;
      }

      if (req.method === 'GET' && url.pathname === '/api/pair/poll') {
        const code = (url.searchParams.get('code') ?? '').trim().toUpperCase();
        const pollToken = url.searchParams.get('pollToken') ?? '';
        const session = this.pairingSessions.get(code);
        if (!session || session.pollToken !== pollToken || session.expiresAt < Date.now()) {
          this.sendJson(res, 404, { error: 'Invalid or expired pairing session' });
          return;
        }
        if (!session.approved) {
          this.sendJson(res, 200, { status: 'pending' });
          return;
        }
        const approved = session.approved;
        this.pairingSessions.delete(code);
        this.sendJson(res, 200, {
          status: 'approved',
          accountId: approved.accountId,
          machineToken: approved.machineToken,
          wrappedAmk: approved.wrappedAmk,
        });
        return;
      }

      // 2. Zero-Knowledge Encrypted Profile Vault + Origin Lease API
      if (url.pathname === '/api/vault/profile') {
        const grant = this.authenticateMachine(req);
        if (!grant) {
          this.sendJson(res, 401, { error: 'Unauthorized machine token' });
          return;
        }

        if (req.method === 'GET') {
          const record = this.encryptedVault.get(grant.accountId) ?? null;
          this.sendJson(res, 200, { record });
          return;
        }

        if (req.method === 'PUT') {
          const body = await this.readJson(req);
          this.wireAuditSamples.push(JSON.stringify(body));
          const existing = this.encryptedVault.get(grant.accountId);
          const incomingVersion = Number(body.version);
          if (existing && incomingVersion <= existing.version) {
            this.sendJson(res, 409, {
              error: 'Profile version conflict',
              currentVersion: existing.version,
            });
            return;
          }
          const record: EncryptedVaultRecord = {
            accountId: grant.accountId,
            version: incomingVersion,
            sealedProfileB64: String(body.sealedProfileB64),
            signedInDomains: Array.isArray(body.signedInDomains)
              ? body.signedInDomains.map(String)
              : [],
            updatedAt: Date.now(),
            updatedByBrowserId: String(body.updatedByBrowserId ?? 'unknown'),
          };
          this.encryptedVault.set(grant.accountId, record);

          // Notify all other online browsers on this account to hot-hydrate new sign-ins!
          this.broadcastToAccountDaemons(grant.accountId, {
            type: 'profile:updated_notify',
            accountId: grant.accountId,
            version: record.version,
            sourceBrowserId: record.updatedByBrowserId,
            signedInDomains: record.signedInDomains,
          });

          this.sendJson(res, 200, { ok: true, version: record.version });
          return;
        }
      }

      if (req.method === 'POST' && url.pathname === '/api/vault/lease') {
        const grant = this.authenticateMachine(req);
        if (!grant) {
          this.sendJson(res, 401, { error: 'Unauthorized' });
          return;
        }
        const body = await this.readJson(req);
        const key = `${grant.accountId}:${String(body.domain).toLowerCase()}`;
        const browserId = String(body.browserId);
        const current = this.originLeases.get(key);
        if (current && current.expiresAt > Date.now() && current.browserId !== browserId) {
          this.sendJson(res, 200, { granted: false, holderBrowserId: current.browserId });
          return;
        }
        this.originLeases.set(key, { browserId, expiresAt: Date.now() + 30_000 });
        this.sendJson(res, 200, { granted: true, leaseTtlMs: 30_000 });
        return;
      }

      // 3. Hosted Cloud Browser Pool (Zero-Knowledge Two-Step Prepare/Launch & Per-Minute Billing)
      if (req.method === 'POST' && url.pathname === '/api/pool/prepare') {
        const grant = this.authenticateMachine(req);
        if (!grant) {
          this.sendJson(res, 401, { error: 'Unauthorized' });
          return;
        }
        if (!this.hostedFactory) {
          this.sendJson(res, 501, { error: 'Hosted browser pool factory not configured' });
          return;
        }
        const credits = this.accountCreditMinutes.get(grant.accountId) ?? 30;
        if (credits <= 0) {
          this.sendJson(res, 402, { error: 'Insufficient prepaid cloud browser minutes' });
          return;
        }
        const handle = await this.hostedFactory();
        this.pendingHosted.set(handle.hostedId, handle);
        this.sendJson(res, 200, {
          hostedId: handle.hostedId,
          hostedPublicKey: handle.publicKeyB64,
          availableCreditMinutes: credits,
        });
        return;
      }

      if (req.method === 'POST' && url.pathname === '/api/pool/launch') {
        const grant = this.authenticateMachine(req);
        if (!grant) {
          this.sendJson(res, 401, { error: 'Unauthorized' });
          return;
        }
        const body = await this.readJson(req);
        const hostedId = String(body.hostedId);
        const handle = this.pendingHosted.get(hostedId);
        if (!handle) {
          this.sendJson(res, 404, { error: 'Prepared hosted browser handle not found' });
          return;
        }
        this.pendingHosted.delete(hostedId);

        const hostedToken = `mch_hosted_${crypto.randomBytes(14).toString('base64url')}`;
        const agentName = String(body.agentName ?? 'Hosted Cloud Browser');
        this.machineGrants.set(hostedToken, {
          machineToken: hostedToken,
          accountId: grant.accountId,
          machineName: 'sandbank-cloud-pool',
          agentName,
          createdAt: Date.now(),
        });

        const launched = await handle.launch({
          accountId: grant.accountId,
          machineToken: hostedToken,
          wrappedAmk: body.wrappedAmk as WrappedAmkEnvelope,
          agentName,
        });

        this.activeHosted.set(hostedId, {
          hostedId,
          browserId: launched.browserId,
          accountId: grant.accountId,
          agentName,
          startedAt: Date.now(),
          close: launched.close,
        });

        this.sendJson(res, 200, {
          ok: true,
          hostedId,
          browserId: launched.browserId,
          billingRate: '1 credit minute / active minute',
        });
        return;
      }

      if (req.method === 'DELETE' && url.pathname.startsWith('/api/pool/')) {
        const grant = this.authenticateMachine(req);
        if (!grant) {
          this.sendJson(res, 401, { error: 'Unauthorized' });
          return;
        }
        const hostedId = url.pathname.slice('/api/pool/'.length);
        const inst = this.activeHosted.get(hostedId);
        if (!inst || inst.accountId !== grant.accountId) {
          this.sendJson(res, 404, { error: 'Active hosted browser not found' });
          return;
        }
        this.activeHosted.delete(hostedId);
        inst.stoppedAt = Date.now();
        await inst.close();

        const elapsedMs = Math.max(1, inst.stoppedAt - inst.startedAt);
        // Minimum 1 billed minute upon spin-up, exact ceil(minutes) thereafter
        const billedMinutes = Math.max(1, Math.ceil(elapsedMs / 60_000));
        const prevCredits = this.accountCreditMinutes.get(grant.accountId) ?? 30;
        const remainingCredits = Math.max(0, prevCredits - billedMinutes);
        this.accountCreditMinutes.set(grant.accountId, remainingCredits);

        this.sendJson(res, 200, {
          ok: true,
          hostedId,
          elapsedMs,
          billedMinutes,
          remainingCreditMinutes: remainingCredits,
        });
        return;
      }

      this.sendJson(res, 404, { error: `Not found: ${url.pathname}` });
    } catch (err) {
      this.sendJson(res, 500, {
        error: err instanceof Error ? err.message : 'Internal server error',
      });
    }
  }

  // ==========================================================================
  // Real-Time Multiplexed WebSocket Routing (Daemon <-> Relay <-> iPhone)
  // ==========================================================================

  private handleDaemonSocket(ws: WebSocket, url: URL): void {
    const token = url.searchParams.get('token') ?? '';
    const browserId = url.searchParams.get('browserId') ?? '';
    const grant = this.machineGrants.get(token);
    if (!grant || !browserId) {
      ws.close(1008, 'Unauthorized daemon');
      return;
    }

    this.daemonSockets.set(browserId, { ws, accountId: grant.accountId });

    ws.on('message', (raw) => {
      const str = raw.toString('utf8');
      if (!str.includes('screencast:frame')) {
        this.wireAuditSamples.push(str);
      }
      try {
        const msg = JSON.parse(str) as RelayMessage;
        this.routeFromDaemon(grant.accountId, browserId, msg);
      } catch {
        // Ignore malformed
      }
    });

    ws.on('close', () => {
      this.daemonSockets.delete(browserId);
      this.browserSummaries.delete(browserId);
      this.broadcastToControllers(grant.accountId, {
        type: 'browser:removed',
        browserId,
      });
    });
  }

  private handleControllerSocket(ws: WebSocket, url: URL): void {
    const accountId = url.searchParams.get('accountId') ?? 'usr_default';
    let set = this.controllerSockets.get(accountId);
    if (!set) {
      set = new Set();
      this.controllerSockets.set(accountId, set);
    }
    set.add(ws);

    // Immediately send current online browser list
    const accountBrowsers = Array.from(this.browserSummaries.values()).filter(
      (b) => b.accountId === accountId,
    );
    ws.send(
      JSON.stringify({
        type: 'browser:list',
        browsers: accountBrowsers,
        phoneNetworkConnected: true,
      } satisfies RelayMessage),
    );

    ws.on('message', (raw) => {
      const str = raw.toString('utf8');
      this.wireAuditSamples.push(str);
      try {
        const msg = JSON.parse(str) as RelayMessage;
        this.routeFromController(accountId, msg);
      } catch {
        // Ignore malformed
      }
    });

    ws.on('close', () => {
      const controllers = this.controllerSockets.get(accountId);
      controllers?.delete(ws);
      if (!controllers || controllers.size === 0) {
        // iOS app entered background / closed -> auto-disable Use My Network gracefully!
        for (const [bId, summary] of this.browserSummaries.entries()) {
          if (summary.accountId === accountId && summary.useMyNetwork) {
            this.sendToDaemon(bId, {
              type: 'network:set_use_my_network',
              browserId: bId,
              enabled: false,
            });
          }
        }
      }
    });
  }

  private routeFromDaemon(accountId: string, browserId: string, msg: RelayMessage): void {
    switch (msg.type) {
      case 'browser:state_update': {
        this.browserSummaries.set(browserId, msg.browser);
        this.broadcastToControllers(accountId, msg);
        break;
      }

      case 'takeover:request': {
        const summary = this.browserSummaries.get(browserId);
        const pushEvent: PushNotificationEvent = {
          id: `psh_${crypto.randomBytes(6).toString('hex')}`,
          accountId,
          browserId,
          agentName: summary?.agentName ?? 'AI Agent',
          title: `${summary?.agentName ?? 'Agent'} 需要你接管`,
          body: msg.reason,
          interruptionLevel: 'time-sensitive',
          currentUrl: summary?.currentUrl ?? '',
          thumbnailDataUrl: msg.thumbnailDataUrl,
          createdAt: Date.now(),
        };
        this.pushLog.push(pushEvent);
        this.broadcastToControllers(accountId, {
          type: 'push:notification',
          notification: pushEvent,
        });
        break;
      }

      case 'screencast:frame':
      case 'autofill:result':
      case 'tunnel:open':
      case 'tunnel:data':
      case 'tunnel:close': {
        this.broadcastToControllers(accountId, msg);
        break;
      }

      default:
        break;
    }
  }

  private routeFromController(accountId: string, msg: RelayMessage): void {
    if ('browserId' in msg && typeof msg.browserId === 'string') {
      const target = this.daemonSockets.get(msg.browserId);
      if (target && target.accountId === accountId) {
        this.sendToDaemon(msg.browserId, msg);
      }
    }
  }

  private sendToDaemon(browserId: string, msg: RelayMessage): void {
    const entry = this.daemonSockets.get(browserId);
    if (entry && entry.ws.readyState === WebSocket.OPEN) {
      entry.ws.send(JSON.stringify(msg));
    }
  }

  private broadcastToAccountDaemons(accountId: string, msg: RelayMessage): void {
    const payload = JSON.stringify(msg);
    for (const [, entry] of this.daemonSockets) {
      if (entry.accountId === accountId && entry.ws.readyState === WebSocket.OPEN) {
        entry.ws.send(payload);
      }
    }
  }

  private broadcastToControllers(accountId: string, msg: RelayMessage): void {
    const set = this.controllerSockets.get(accountId);
    if (!set) return;
    const payload = JSON.stringify(msg);
    for (const ws of set) {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(payload);
      }
    }
  }

  private authenticateMachine(req: http.IncomingMessage): MachineGrant | null {
    const auth = req.headers.authorization ?? '';
    if (!auth.startsWith('Bearer ')) return null;
    const token = auth.slice('Bearer '.length).trim();
    return this.machineGrants.get(token) ?? null;
  }

  private readJson(req: http.IncomingMessage): Promise<Record<string, any>> {
    return new Promise((resolve, reject) => {
      const chunks: Buffer[] = [];
      req.on('data', (c: Buffer) => chunks.push(c));
      req.on('end', () => {
        try {
          const raw = Buffer.concat(chunks).toString('utf8');
          resolve(raw ? JSON.parse(raw) : {});
        } catch (err) {
          reject(err);
        }
      });
      req.on('error', reject);
    });
  }

  private sendJson(res: http.ServerResponse, status: number, body: unknown): void {
    res.writeHead(status, {
      'Content-Type': 'application/json; charset=utf-8',
      'Access-Control-Allow-Origin': '*',
    });
    res.end(JSON.stringify(body));
  }
}
