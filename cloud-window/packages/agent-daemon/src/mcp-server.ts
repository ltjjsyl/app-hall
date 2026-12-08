import readline from 'node:readline';
import type { CloudWindowDaemon } from './daemon.js';

interface JsonRpcRequest {
  jsonrpc: '2.0';
  id?: number | string | null;
  method: string;
  params?: any;
}

/**
 * Standard Model Context Protocol (MCP) JSON-RPC 2.0 Server over stdio.
 * Compatible with Claude Code, Codex, Cursor, Windsurf, and any MCP client.
 */
export class CloudWindowMcpServer {
  private readonly daemon: CloudWindowDaemon;
  private readonly relayHttpUrl: string;
  private readonly machineToken: string;

  constructor(options: {
    daemon: CloudWindowDaemon;
    relayHttpUrl: string;
    machineToken: string;
  }) {
    this.daemon = options.daemon;
    this.relayHttpUrl = options.relayHttpUrl.replace(/\/$/, '');
    this.machineToken = options.machineToken;
  }

  public startStdio(): void {
    const rl = readline.createInterface({
      input: process.stdin,
      terminal: false,
    });

    rl.on('line', async (line) => {
      const trimmed = line.trim();
      if (!trimmed) return;
      try {
        const req = JSON.parse(trimmed) as JsonRpcRequest;
        const response = await this.handleRequest(req);
        if (response !== null) {
          process.stdout.write(JSON.stringify(response) + '\n');
        }
      } catch (err) {
        process.stdout.write(
          JSON.stringify({
            jsonrpc: '2.0',
            id: null,
            error: {
              code: -32700,
              message: err instanceof Error ? err.message : 'Parse error',
            },
          }) + '\n',
        );
      }
    });
  }

  public async handleRequest(req: JsonRpcRequest): Promise<Record<string, any> | null> {
    if (req.id === undefined) {
      // Notification (e.g., notifications/initialized)
      return null;
    }

    try {
      switch (req.method) {
        case 'initialize':
          return {
            jsonrpc: '2.0',
            id: req.id,
            result: {
              protocolVersion: '2024-11-05',
              capabilities: {
                tools: {},
              },
              serverInfo: {
                name: 'cloud-window-mcp',
                version: '0.1.0',
              },
            },
          };

        case 'tools/list':
          return {
            jsonrpc: '2.0',
            id: req.id,
            result: {
              tools: [
                {
                  name: 'browser_navigate',
                  description:
                    'Navigate the signed-in CloudWindow browser (mobile-ready, synced with user sign-ins) to a URL.',
                  inputSchema: {
                    type: 'object',
                    properties: {
                      url: { type: 'string', description: 'Target URL to open' },
                    },
                    required: ['url'],
                  },
                },
                {
                  name: 'browser_snapshot',
                  description:
                    'Read the current page title, URL, visible text excerpt, and interactive elements with ref IDs.',
                  inputSchema: {
                    type: 'object',
                    properties: {},
                  },
                },
                {
                  name: 'browser_click',
                  description: 'Tap/click an interactive element by ref ID from browser_snapshot.',
                  inputSchema: {
                    type: 'object',
                    properties: {
                      ref: { type: 'number', description: 'Interactive element ref ID' },
                    },
                    required: ['ref'],
                  },
                },
                {
                  name: 'browser_type',
                  description: 'Type text into the currently focused input element.',
                  inputSchema: {
                    type: 'object',
                    properties: {
                      text: { type: 'string' },
                      submit: { type: 'boolean', default: false },
                    },
                    required: ['text'],
                  },
                },
                {
                  name: 'browser_request_takeover',
                  description:
                    'Hand over the browser to the user on their iPhone when hitting a login wall, 2FA, payment confirmation, or CAPTCHA. Sends a push notification and waits until the user finishes and hands back control.',
                  inputSchema: {
                    type: 'object',
                    properties: {
                      reason: {
                        type: 'string',
                        description: 'Clear action prompt shown on iPhone, e.g. "Sign in to GitHub"',
                      },
                    },
                    required: ['reason'],
                  },
                },
                {
                  name: 'browser_spawn_hosted',
                  description:
                    'Open a fresh cloud-hosted browser (billed by the minute) pre-loaded with the user encrypted sign-ins.',
                  inputSchema: {
                    type: 'object',
                    properties: {
                      agentName: { type: 'string' },
                    },
                  },
                },
              ],
            },
          };

        case 'tools/call': {
          const toolName = req.params?.name as string;
          const args = (req.params?.arguments ?? {}) as Record<string, any>;
          const toolOutput = await this.callTool(toolName, args);
          return {
            jsonrpc: '2.0',
            id: req.id,
            result: {
              content: [
                {
                  type: 'text',
                  text: JSON.stringify(toolOutput, null, 2),
                },
              ],
            },
          };
        }

        default:
          return {
            jsonrpc: '2.0',
            id: req.id,
            error: {
              code: -32601,
              message: `Method not found: ${req.method}`,
            },
          };
      }
    } catch (err) {
      return {
        jsonrpc: '2.0',
        id: req.id,
        error: {
          code: -32000,
          message: err instanceof Error ? err.message : 'Tool execution failed',
        },
      };
    }
  }

  public async callTool(name: string, args: Record<string, any>): Promise<any> {
    switch (name) {
      case 'browser_navigate':
        return await this.daemon.navigate(String(args.url));
      case 'browser_snapshot':
        return await this.daemon.getDomSnapshot();
      case 'browser_click':
        await this.daemon.clickByRefOrCoords({ ref: Number(args.ref) });
        return { clicked: Number(args.ref) };
      case 'browser_type':
        await this.daemon.typeText(String(args.text), Boolean(args.submit));
        return { typed: true };
      case 'browser_request_takeover':
        return await this.daemon.requestHumanTakeover(String(args.reason));
      case 'browser_spawn_hosted': {
        return await this.daemon.spawnHostedBrowser(
          typeof args.agentName === 'string' ? args.agentName : 'Hosted Cloud Agent',
        );
      }
      default:
        throw new Error(`Unknown MCP tool: ${name}`);
    }
  }
}
