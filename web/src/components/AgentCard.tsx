// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { Card } from './kit';
import CopyButton from './CopyButton';

const CMD = 'krytonctl mcp serve';

/** Settings card: connect an AI agent through the MCP server. Read-only by default; the snippets never hold a key. */
export function AgentCard() {
  const [write, setWrite] = useState(false);
  const url = window.location.origin;
  const args = write ? ['mcp', 'serve', '--allow-write'] : ['mcp', 'serve'];
  const cli = `claude mcp add kryton --env KRYTON_URL=${url} --env KRYTON_TOKEN="$KRYTON_TOKEN" -- ${CMD}${write ? ' --allow-write' : ''}`;
  const desktop = JSON.stringify({ mcpServers: { kryton: { command: 'krytonctl', args, env: { KRYTON_URL: url, KRYTON_TOKEN: '<an operator or viewer key, not an admin key>' } } } }, null, 2);
  return (
    <Card
      eyebrow="Agents"
      title="Connect an agent"
      lede="Let Claude Code, Claude Desktop or any MCP client list and manage machines through this Kryton. The server is read-only until you opt in, and every call is still checked against the key you give it."
      actions={
        <label className="agent-toggle">
          <input type="checkbox" checked={write} onChange={(e) => setWrite(e.target.checked)} /> Allow writes
        </label>
      }
    >
      <div className="agent-blocks">
        <div className="snippet">
          <div className="snippet-head">
            <strong>Claude Code</strong>
            <CopyButton value={cli} label="the Claude Code command" />
          </div>
          <pre tabIndex={0}>{cli}</pre>
        </div>
        <div className="snippet">
          <div className="snippet-head">
            <strong>Claude Desktop</strong> <span className="muted">claude_desktop_config.json</span>
            <CopyButton value={desktop} label="the Claude Desktop config" />
          </div>
          <pre tabIndex={0}>{desktop}</pre>
        </div>
      </div>
      <p className="muted">
        Give the agent its own key: a viewer key makes every write fail even with <code>--allow-write</code>. Details in the{' '}
        <a href="https://zyvorai.github.io/zyvor-kryton/docs/MCP/" target="_blank" rel="noopener noreferrer">
          MCP guide
        </a>
        .
      </p>
    </Card>
  );
}
