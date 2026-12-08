import { spawn, type ChildProcess } from 'node:child_process';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import WebSocket from 'ws';

const CANDIDATE_CHROME_PATHS = [
  process.env.CHROME_PATH,
  '/usr/bin/google-chrome',
  '/usr/bin/google-chrome-stable',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
].filter((p): p is string => Boolean(p));

export function detectChromeExecutable(): string {
  for (const candidate of CANDIDATE_CHROME_PATHS) {
    if (fs.existsSync(candidate)) {
      return candidate;
    }
  }
  throw new Error(
    'Could not locate Google Chrome / Chromium executable. Set CHROME_PATH environment variable.',
  );
}

export interface LaunchedChrome {
  process: ChildProcess;
  wsEndpoint: string;
  httpPort: number;
  userDataDir: string;
  close: () => Promise<void>;
}

export async function launchHeadlessChrome(options: {
  socksProxyPort: number;
  userDataDir?: string;
}): Promise<LaunchedChrome> {
  const exe = detectChromeExecutable();
  const userDataDir =
    options.userDataDir ?? fs.mkdtempSync(path.join(os.tmpdir(), 'cloud-window-chrome-'));

  const args = [
    '--headless=new',
    '--no-sandbox',
    '--disable-setuid-sandbox',
    '--disable-dev-shm-usage',
    '--disable-gpu',
    '--no-first-run',
    '--no-default-browser-check',
    '--disable-background-timer-throttling',
    '--disable-backgrounding-occluded-windows',
    '--disable-renderer-backgrounding',
    '--remote-debugging-port=0',
    `--user-data-dir=${userDataDir}`,
    `--proxy-server=socks5://127.0.0.1:${options.socksProxyPort}`,
    '--proxy-bypass-list=<-loopback>',
    // Prevent local DNS leaks when "Use My Network" is active: pass domain names into SOCKS5 ATYP=0x03
    '--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1',
    'about:blank',
  ];

  const child = spawn(exe, args, {
    stdio: ['ignore', 'pipe', 'pipe'],
  });

  const wsEndpoint = await new Promise<string>((resolve, reject) => {
    const timeout = setTimeout(() => {
      reject(new Error('Timed out waiting for Chrome DevTools listening endpoint'));
    }, 15_000);

    let stderrAcc = '';
    child.stderr?.on('data', (chunk: Buffer) => {
      stderrAcc += chunk.toString('utf8');
      const match = stderrAcc.match(/DevTools listening on (ws:\/\/[^\s]+)/);
      if (match) {
        clearTimeout(timeout);
        resolve(match[1]);
      }
    });

    child.once('exit', (code) => {
      clearTimeout(timeout);
      reject(new Error(`Chrome exited prematurely with code ${code}: ${stderrAcc}`));
    });
  });

  const parsedUrl = new URL(wsEndpoint);
  const httpPort = Number(parsedUrl.port);

  const close = async () => {
    if (!child.killed && child.exitCode === null) {
      child.kill('SIGTERM');
      await new Promise<void>((resolve) => {
        const timer = setTimeout(() => {
          if (child.exitCode === null) child.kill('SIGKILL');
          resolve();
        }, 2_000);
        child.once('exit', () => {
          clearTimeout(timer);
          resolve();
        });
      });
    }
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true });
    } catch {
      // Ignore cleanup race
    }
  };

  return {
    process: child,
    wsEndpoint,
    httpPort,
    userDataDir,
    close,
  };
}

/**
 * Lightweight raw Chrome DevTools Protocol (CDP) WebSocket client supporting target sessions.
 */
export class CdpPageClient extends EventEmitter {
  private ws: WebSocket;
  private nextId = 1;
  private pending = new Map<
    number,
    { resolve: (val: any) => void; reject: (err: Error) => void }
  >();

  private constructor(ws: WebSocket) {
    super();
    this.ws = ws;
    this.ws.on('message', (raw) => {
      try {
        const msg = JSON.parse(raw.toString('utf8'));
        if (typeof msg.id === 'number') {
          const entry = this.pending.get(msg.id);
          if (entry) {
            this.pending.delete(msg.id);
            if (msg.error) {
              entry.reject(new Error(`CDP Error (${msg.error.code}): ${msg.error.message}`));
            } else {
              entry.resolve(msg.result ?? {});
            }
          }
        } else if (typeof msg.method === 'string') {
          this.emit(msg.method, msg.params ?? {});
        }
      } catch {
        // Ignore malformed messages
      }
    });

    this.ws.on('close', () => {
      for (const [, entry] of this.pending) {
        entry.reject(new Error('CDP WebSocket closed'));
      }
      this.pending.clear();
      this.emit('close');
    });
  }

  public static async connectFirstPage(httpPort: number): Promise<CdpPageClient> {
    const res = await fetch(`http://127.0.0.1:${httpPort}/json/list`);
    const targets = (await res.json()) as Array<{
      id: string;
      type: string;
      webSocketDebuggerUrl: string;
    }>;
    let pageTarget = targets.find((t) => t.type === 'page' && t.webSocketDebuggerUrl);
    if (!pageTarget) {
      const newRes = await fetch(`http://127.0.0.1:${httpPort}/json/new?about:blank`, {
        method: 'PUT',
      });
      pageTarget = (await newRes.json()) as {
        id: string;
        type: string;
        webSocketDebuggerUrl: string;
      };
    }

    const ws = new WebSocket(pageTarget.webSocketDebuggerUrl);
    await new Promise<void>((resolve, reject) => {
      ws.once('open', () => resolve());
      ws.once('error', reject);
    });
    return new CdpPageClient(ws);
  }

  public send<T = any>(method: string, params: Record<string, any> = {}): Promise<T> {
    if (this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error(`CDP socket not open when calling ${method}`));
    }
    const id = this.nextId++;
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }

  public close(): void {
    if (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING) {
      this.ws.close();
    }
  }
}
