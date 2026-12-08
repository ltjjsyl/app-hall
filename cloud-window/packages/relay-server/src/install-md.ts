export function renderInstallMarkdown(baseUrl: string): string {
  return `# CloudWindow (云窗) — Agent One-Sentence Setup Guide

Put this cloud browser on the user's iPhone with end-to-end encrypted sign-in sync, Face ID password autofill, and mobile touch takeover.

## 1. Install & Build (if running from source) or Run CLI

\`\`\`bash
# Option A: If inside the cloud-window workspace
npm run build
export CLOUD_WINDOW_RELAY="${baseUrl}"
export CLOUD_WINDOW_AGENT="Claude Code"

# Step 1: Pair this machine with the user's iPhone (displays a 6-character pairing code)
npx cloudwin pair
\`\`\`

Show the **Pairing Code** (e.g. \`CW-4829\`) to the user so they can approve it in the **CloudWindow iPhone App** (or open \`${baseUrl}/app\` in the mobile simulator). Pairing performs an \`X25519 + HKDF-SHA256 + AES-256-GCM\` key exchange so your Account Master Key never touches the relay in plaintext.

## 2. Register the MCP Server

Add CloudWindow to your agent's MCP configuration (Claude Code, Codex, Cursor, Windsurf):

\`\`\`bash
claude mcp add cloud-window -- env CLOUD_WINDOW_RELAY="${baseUrl}" npx cloudwin mcp
\`\`\`

Or in \`mcp.json\`:

\`\`\`json
{
  "mcpServers": {
    "cloud-window": {
      "command": "npx",
      "args": ["cloudwin", "mcp"],
      "env": {
        "CLOUD_WINDOW_RELAY": "${baseUrl}",
        "CLOUD_WINDOW_AGENT": "Claude Code"
      }
    }
  }
}
\`\`\`

## 3. Human-in-the-Loop (HITL) Takeover Best Practices

- Navigate normally with \`browser_navigate\` and inspect elements with \`browser_snapshot\`.
- All sign-ins made in any paired browser are automatically available in new browsers.
- Whenever you encounter a **login wall, 2FA/OTP prompt, payment confirmation, or anti-bot verification**, call:
  \`browser_request_takeover({ "reason": "Sign in to GitHub and complete 2FA" })\`
  Do **not** ask the user to paste passwords into chat. They will receive an instant push notification on their iPhone, fill credentials via Face ID (sealed with a one-time key), and tap **Hand Back** so your tool call resumes automatically.
`;
}
