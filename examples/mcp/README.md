# MCP client configuration examples

Copy the file that matches your client; see [docs/MCP.md](../../docs/MCP.md) for what every flag does and the safety model. Replace the URL and token path. Keys are read from `KRYTON_TOKEN` or `--token-file`, never from an argument.

| File | Client |
|------|--------|
| `claude-code.mcp.json` | Claude Code project `.mcp.json` |
| `claude-desktop.json` | Claude Desktop `claude_desktop_config.json` |
| `cursor.mcp.json` | Cursor `.cursor/mcp.json` |
| `remote-http.mcp.json` | Any client talking to a shared `krytonctl mcp serve --http` (or the Helm `mcp.enabled` Deployment) |

These follow each client's documented `mcpServers` format; they have not been run in the clients themselves.
