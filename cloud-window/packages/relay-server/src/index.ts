import { fileURLToPath } from 'node:url';
import { CloudWindowRelayServer } from './server.js';

export * from './server.js';
export * from './install-md.js';
export * from './web-simulator-html.js';

const isMain = process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1];

if (isMain) {
  const port = Number(process.env.PORT ?? 8787);
  const server = new CloudWindowRelayServer();
  server.start(port).then((actualPort) => {
    console.log(`[CloudWindow Relay] Listening on http://127.0.0.1:${actualPort}`);
    console.log(`  iPhone Web Simulator : http://127.0.0.1:${actualPort}/app`);
    console.log(`  Agent Setup Guide    : http://127.0.0.1:${actualPort}/install.md`);
  });
}
