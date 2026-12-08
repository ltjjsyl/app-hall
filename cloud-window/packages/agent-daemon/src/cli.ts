#!/usr/bin/env node
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
  encodeB64Url,
  decodeB64Url,
  generateX25519KeyPair,
  unwrapAmkOnDaemon,
  type WrappedAmkEnvelope,
} from '@cloud-window/shared';
import { CloudWindowDaemon } from './daemon.js';
import { CloudWindowMcpServer } from './mcp-server.js';

interface StoredDaemonCredentials {
  relayUrl: string;
  accountId: string;
  machineToken: string;
  amkB64: string;
  agentName: string;
}

function getConfigPath(): string {
  const dir = process.env.CLOUD_WINDOW_HOME ?? path.join(os.homedir(), '.cloud-window');
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  return path.join(dir, 'credentials.json');
}

async function runPairCommand(relayUrl: string, agentName: string): Promise<void> {
  const kp = generateX25519KeyPair();
  const initRes = await fetch(`${relayUrl}/api/pair/init`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      daemonPublicKey: kp.publicKeyB64,
      machineName: os.hostname(),
      agentName,
    }),
  });
  if (!initRes.ok) {
    throw new Error(`Failed to initialize pairing: ${await initRes.text()}`);
  }
  const { pairingCode, pollToken, expiresInSec } = (await initRes.json()) as {
    pairingCode: string;
    pollToken: string;
    expiresInSec: number;
  };

  console.error(`\n[CloudWindow] Pair this agent on your iPhone (or Web Simulator at ${relayUrl}/app):`);
  console.error(`  Pairing Code : ${pairingCode}`);
  console.error(`  Agent Name   : ${agentName}`);
  console.error(`  Expires In   : ${expiresInSec}s\n`);

  const deadline = Date.now() + expiresInSec * 1000;
  while (Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 1_500));
    const pollRes = await fetch(
      `${relayUrl}/api/pair/poll?code=${encodeURIComponent(pairingCode)}&pollToken=${encodeURIComponent(pollToken)}`,
    );
    if (!pollRes.ok) continue;
    const status = (await pollRes.json()) as {
      status: 'pending' | 'approved';
      accountId?: string;
      machineToken?: string;
      wrappedAmk?: WrappedAmkEnvelope;
    };

    if (status.status === 'approved' && status.wrappedAmk && status.machineToken && status.accountId) {
      const amk = unwrapAmkOnDaemon(kp, pairingCode, status.wrappedAmk);
      const creds: StoredDaemonCredentials = {
        relayUrl,
        accountId: status.accountId,
        machineToken: status.machineToken,
        amkB64: encodeB64Url(amk),
        agentName,
      };
      fs.writeFileSync(getConfigPath(), JSON.stringify(creds, null, 2), { mode: 0o600 });
      amk.fill(0);
      console.error(`[CloudWindow] Paired successfully with account ${status.accountId}!`);
      console.error(`[CloudWindow] Credentials sealed in ${getConfigPath()}`);
      return;
    }
  }
  throw new Error('Pairing timed out');
}

async function main(): Promise<void> {
  const args = process.argv.slice(2);
  const cmd = args[0] ?? 'help';
  const relayUrl = (process.env.CLOUD_WINDOW_RELAY ?? 'http://127.0.0.1:8787').replace(/\/$/, '');
  const agentName = process.env.CLOUD_WINDOW_AGENT ?? 'Claude Code';

  if (cmd === 'pair') {
    await runPairCommand(relayUrl, agentName);
    return;
  }

  if (cmd === 'mcp' || cmd === 'daemon') {
    const cfgPath = getConfigPath();
    if (!fs.existsSync(cfgPath)) {
      throw new Error(`Not paired yet. Run 'cloudwin pair' first (missing ${cfgPath}).`);
    }
    const creds = JSON.parse(fs.readFileSync(cfgPath, 'utf8')) as StoredDaemonCredentials;
    const daemon = new CloudWindowDaemon({
      relayHttpUrl: creds.relayUrl,
      accountId: creds.accountId,
      machineToken: creds.machineToken,
      amk: decodeB64Url(creds.amkB64),
      agentName: creds.agentName,
    });
    await daemon.start();

    if (args[1]) {
      await daemon.navigate(args[1]);
    }

    if (cmd === 'mcp') {
      const mcp = new CloudWindowMcpServer({
        daemon,
        relayHttpUrl: creds.relayUrl,
        machineToken: creds.machineToken,
      });
      mcp.startStdio();
    } else {
      console.error(
        `[CloudWindow] Browser ${daemon.browserId} online and visible on your iPhone! Press Ctrl+C to stop.`,
      );
    }

    const shutdown = async () => {
      await daemon.stop();
      process.exit(0);
    };
    process.once('SIGINT', shutdown);
    process.once('SIGTERM', shutdown);
    return;
  }

  console.log(`CloudWindow Agent CLI (cloudwin)
Usage:
  CLOUD_WINDOW_RELAY=http://127.0.0.1:8787 cloudwin pair
  cloudwin daemon [initial_url]
  cloudwin mcp
`);
}

main().catch((err) => {
  console.error('[CloudWindow Error]', err instanceof Error ? err.message : err);
  process.exit(1);
});
