import net from 'node:net';
import crypto from 'node:crypto';

export interface TunnelBridge {
  isEnabled(): boolean;
  openStream(
    streamId: string,
    host: string,
    port: number,
    callbacks: {
      onOpened: (ok: boolean, error?: string) => void;
      onData: (chunk: Buffer) => void;
      onClose: () => void;
    },
  ): void;
  sendData(streamId: string, chunk: Buffer): void;
  closeStream(streamId: string): void;
}

/**
 * Local RFC 1928 SOCKS5 Proxy bound strictly to 127.0.0.1.
 * Dynamically routes outbound browser TCP streams either:
 * - Through the user's iPhone ("Use My Network" reverse tunnel, with remote DNS resolution on iPhone), or
 * - Directly out from the local machine when "Use My Network" is off.
 * Zero Chrome restarts required when toggling modes.
 */
export class DynamicSocks5Proxy {
  private server: net.Server | null = null;
  private listenPort = 0;
  private readonly tunnel: TunnelBridge;

  constructor(tunnel: TunnelBridge) {
    this.tunnel = tunnel;
  }

  public get port(): number {
    return this.listenPort;
  }

  public async start(): Promise<number> {
    if (this.server) {
      return this.listenPort;
    }
    this.server = net.createServer((socket) => this.handleClient(socket));
    await new Promise<void>((resolve, reject) => {
      this.server!.once('error', reject);
      this.server!.listen(0, '127.0.0.1', () => {
        const addr = this.server!.address();
        if (addr && typeof addr === 'object') {
          this.listenPort = addr.port;
        }
        resolve();
      });
    });
    return this.listenPort;
  }

  public async stop(): Promise<void> {
    if (!this.server) return;
    const srv = this.server;
    this.server = null;
    await new Promise<void>((resolve) => srv.close(() => resolve()));
  }

  private handleClient(client: net.Socket): void {
    client.setNoDelay(true);
    let stage: 'greeting' | 'request' | 'streaming' = 'greeting';
    let buffer = Buffer.alloc(0);

    const onReadableData = (chunk: Buffer) => {
      if (stage === 'streaming') return;
      buffer = Buffer.concat([buffer, chunk]);

      if (stage === 'greeting') {
        if (buffer.length < 2) return;
        const ver = buffer[0];
        const nmethods = buffer[1];
        if (ver !== 0x05) {
          client.destroy();
          return;
        }
        if (buffer.length < 2 + nmethods) return;
        buffer = buffer.subarray(2 + nmethods);
        // Reply: SOCKS5, NO AUTH (0x00)
        client.write(Buffer.from([0x05, 0x00]));
        stage = 'request';
      }

      if (stage === 'request') {
        if (buffer.length < 4) return;
        const ver = buffer[0];
        const cmd = buffer[1];
        const atyp = buffer[3];
        if (ver !== 0x05 || cmd !== 0x01) {
          // Only CONNECT (0x01) supported
          client.write(Buffer.from([0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0]));
          client.destroy();
          return;
        }

        let host = '';
        let offset = 4;
        if (atyp === 0x01) {
          // IPv4
          if (buffer.length < offset + 4 + 2) return;
          host = `${buffer[offset]}.${buffer[offset + 1]}.${buffer[offset + 2]}.${buffer[offset + 3]}`;
          offset += 4;
        } else if (atyp === 0x03) {
          // Domain name (no local DNS leak!)
          if (buffer.length < offset + 1) return;
          const domainLen = buffer[offset];
          offset += 1;
          if (buffer.length < offset + domainLen + 2) return;
          host = buffer.subarray(offset, offset + domainLen).toString('utf8');
          offset += domainLen;
        } else if (atyp === 0x04) {
          // IPv6
          if (buffer.length < offset + 16 + 2) return;
          const parts: string[] = [];
          for (let i = 0; i < 16; i += 2) {
            parts.push(buffer.readUInt16BE(offset + i).toString(16));
          }
          host = parts.join(':');
          offset += 16;
        } else {
          client.write(Buffer.from([0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0]));
          client.destroy();
          return;
        }

        const port = buffer.readUInt16BE(offset);
        offset += 2;
        const remainingPayload = buffer.subarray(offset);
        buffer = Buffer.alloc(0);
        stage = 'streaming';
        client.off('data', onReadableData);

        if (this.tunnel.isEnabled()) {
          this.connectViaPhoneTunnel(client, host, port, remainingPayload);
        } else {
          this.connectDirect(client, host, port, remainingPayload);
        }
      }
    };

    client.on('data', onReadableData);
    client.on('error', () => {
      client.destroy();
    });
  }

  private connectDirect(
    client: net.Socket,
    host: string,
    port: number,
    initialData: Buffer,
  ): void {
    const upstream = net.createConnection({ host, port });
    upstream.setNoDelay(true);

    upstream.once('connect', () => {
      if (client.destroyed) {
        upstream.destroy();
        return;
      }
      client.write(Buffer.from([0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0]));
      if (initialData.length > 0) {
        upstream.write(initialData);
      }
      client.pipe(upstream);
      upstream.pipe(client);
    });

    upstream.on('error', () => {
      if (!client.destroyed) {
        client.write(Buffer.from([0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0]));
        client.destroy();
      }
    });

    client.on('close', () => upstream.destroy());
    upstream.on('close', () => client.destroy());
  }

  private connectViaPhoneTunnel(
    client: net.Socket,
    host: string,
    port: number,
    initialData: Buffer,
  ): void {
    const streamId = `stm_${crypto.randomBytes(6).toString('hex')}`;
    let opened = false;
    let closed = false;

    this.tunnel.openStream(streamId, host, port, {
      onOpened: (ok) => {
        if (closed || client.destroyed) return;
        if (!ok) {
          client.write(Buffer.from([0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0]));
          client.destroy();
          return;
        }
        opened = true;
        client.write(Buffer.from([0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0]));
        if (initialData.length > 0) {
          this.tunnel.sendData(streamId, initialData);
        }
        client.on('data', (chunk: Buffer) => {
          if (!closed) {
            this.tunnel.sendData(streamId, chunk);
          }
        });
      },
      onData: (chunk) => {
        if (!closed && !client.destroyed) {
          client.write(chunk);
        }
      },
      onClose: () => {
        closed = true;
        if (!client.destroyed) {
          client.end();
        }
      },
    });

    const cleanup = () => {
      if (!closed) {
        closed = true;
        if (opened) {
          this.tunnel.closeStream(streamId);
        } else {
          this.tunnel.closeStream(streamId);
        }
      }
    };

    client.on('close', cleanup);
    client.on('error', cleanup);
  }
}
