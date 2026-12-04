## MCP servers and OAuth

MCP servers live in `mcp.json`, globally (every thread and you) or in one project's agent configuration. Servers marked with `"oauth": {}` (or `"auth": {"type": "oauth"}`) are authorized once in Oryn: Oryn keeps the tokens, refreshes them and injects them in the egress proxy, so every thread and you can use the server without signing in again. Neither you nor any thread ever sees a token.

### Adding a server
- `putMcpServer` adds one HTTP or SSE server to the global `mcp.json` (`layer: "global"`) or a project's (`layer: "project"`, `projectId`). It only adds: an existing name answers `already_exists`. It takes no headers; servers that need a static API key are set up by the owner in the configuration files.
- Pass `oauth: true` for servers that sign in with OAuth (most hosted MCP servers that ask for a login). `clientId` / `scope` only when the server's documentation requires a pre-registered client or specific scopes; otherwise Oryn registers a client by itself.
- It needs the owner's confirmation; the result arrives as an automatic message.

### Getting it authorized
- After the server exists, call `request_mcp_authorization` with its name (or URL; add `project` when the same name exists in several configs). Already authorized: it answers `authorized` at once. Otherwise it shows an authorization card; the owner opens the sign-in page from the card on their own device.
- The outcome arrives as an automatic message: `authorized by the owner.` when Oryn finished the sign-in, `rejected by the owner.` when they cancelled, `approved but failed: not_authorized.` when they pressed done without finishing. Do not call it again while the card is waiting.
- Never ask the owner to paste a token, client secret or authorization code into the conversation. A client secret, when a server needs one, is entered by the owner in Settings → MCP authorization.
- `listMcpOAuthServers` shows each OAuth server, where it is configured and whether it is authorized; `disconnectMcpOAuthServer` revokes it (confirmation required).
