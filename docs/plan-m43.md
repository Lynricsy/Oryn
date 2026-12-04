# M43 — 控制面统一的 MCP OAuth 与凭据存储：实施计划

> 状态：实施中（2026-12-04 主人确认 D1–D5 全部按建议执行）。本文起草时编号为 M40，上游已占用 M40/M41，改号为 M42；修订记录见文末；上游又以 M42 占用守门人计划，再改号为 M43。
> 本文自包含；行号只作提示，动手前按符号重读。Core 源码按 `core/source.json` 锁定的 `Lynricsy/oryn-core@7817e6db`（omp 19.2.0）核对。

## Context

现状（已逐条读源码核对）：

**全局助手（协调宿主）**
- `agentcfg.ParseMCP`（`internal/agentcfg/mcp.go:54-113`）只要条目带 `auth` 或 `oauth` 字段，就判为不可用（`mcpUnusable`，`:116-119`，`Reason = "oauth"`）。
- `orbs.(*DefaultSetup).coordinatorMCP`（`internal/orbs/setup.go:274-320`）只把可用的服务器写进出站路由 `/mcp/m<i>`，鉴权头留在控制面。下发到沙箱的 `mcp.json` 只有 `${ORYN_MCP_BASE}/mcp/m<i>` 和 `X-Oryn-MCP-Token`。
- M26 明确写过「不做 MCP 的 OAuth」（`docs/plan-m26.md:28`）。本计划推翻这一条。

**普通线程 orb**
- 全局 omp-home 中，只有 `models.yml` 会改写（`agentcfg.RenderWith`）；`mcp.json` 原样下发，`${VAR}` 由 orb 里的 omp 用 env 密钥展开。也就是说，静态鉴权头的明文就在 orb 的环境变量里。
- 项目层 `mcp.json` 同样原样下发（`ProjectConfigOf`，`internal/orbs/setup.go:527-533`）。
- `planSetup` 会把全局 env 密钥（`Vault.EnvSecrets`）和项目 env 条目（`Vault.ProjectEnv`）原样写进 setup 参数的 `Env`，注入每台普通 orb（`internal/orbs/setup.go:434-454`）。所以凡是放在 env 密钥里的值，orb 都读得到；改写或删除 `mcp.json` 里对它的引用，挡不住这一点。
- Core 自带完整的 MCP OAuth：
  - 发现：RFC 9728、RFC 8414；客户端注册：DCR；授权：PKCE S256，并带 RFC 8707 resource（`packages/coding-agent/src/mcp/oauth-{discovery,flow,reauth}.ts`）。
  - 令牌按服务器 URL 存进 orb 本地的 `~/.omp/agent/agent.db`（`mcpOAuthCredentialId(serverUrl)`，`oauth-flow.ts:32`）。
  - RPC 提供 `mcp_reauth`；Oryn 不拦截它（`internal/threads/route.go:33-41`），但 Web 端没有任何入口调用它。
- 全局配置同步排除 `*.db` 与 `auth.json`（`internal/agentcfg/agentcfg.go:62`）。
- 全局 omp-home 在每次 setup / resume 时整份重写（`docs/protocol.md:1945`）。
- 因此 orb 内取得的 OAuth 令牌只属于那一台 orb：新线程要重新授权，orb 删除后令牌丢失。

**Core 遇到 401 时的行为**（决定代理怎么回）
- `MCPManager.#doReconnect` 只有在装了 auth handler 时才会处理 `WWW-Authenticate` 挑战（`mcp/manager.ts:1666-1680`）。
- 全仓库非测试代码里没有调用 `setAuthHandler`（`manager.ts:754`），所以 RPC 模式下，401 只会让这个服务器连接失败，不会自动发起 OAuth。
- 没有 `auth`/`oauth` 字段、也没有 agent.db 凭据的服务器，不走 `#authRefreshHook`（`manager.ts:2214-2225`）。

**可复用的部件**
- 出站代理的 MCP 路由（`internal/egress/egress.go:551-590`，`internal/egress/web.go:38-45,225-298`）已经具备：
  - 丢掉入站 `Authorization` 后注入路由头；
  - 从响应里抹掉凭据；
  - 同源重定向改写回路由，异源重定向一律 502。
- GitHub 身份的 OAuth 实现了一整套令牌生命周期（`internal/github/identity.go`）：
  - state 一次性消费（`consumeState`）；
  - 令牌用 `secrets.Box` 加密（`sealTokens`）；
  - 提前刷新窗口（`needsRefresh`）；
  - 按授权代际做单飞刷新，领跑协程脱离调用方取消（`refreshSlot` / `doRefreshSlot`）；
  - 401 后先刷新、失败才置 reauth（`tokenRejected`）。
- 公网地址判定：`egress.PublicAddr`（`internal/egress/web.go:311`），以及只连公网的拨号控制函数 `publicOnly`（`:321`，未导出）。
- 配置热下发：`orbs.(*Service).applyOrb`（`internal/orbs/apply.go:294-321`）用同一份 `Plan` 同时下发文件并刷新出站策略。所以路由表只要在 `Plan` 里算出来，热下发自然覆盖。
- 线程里调用 omp RPC 的现成写法：`threads.(*Service).MCPServers` 发 `get_mcp_servers`（`internal/threads/agent.go:1997-2015`）。

**核心问题**：OAuth 令牌是会过期、会轮换的有状态凭据，而 Oryn 现在的凭据模型只认静态值（密钥库、占位符、路由头）。要做到「一处授权，所有线程和助手都能用，令牌不进 orb」，就得让控制面承担 OAuth 客户端的角色，并由出站代理在每个请求上注入当前有效的令牌。

## 方案选择

| 方案 | 做法 | 结论 |
|---|---|---|
| **A（采用）** | 控制面完成发现、注册、授权与刷新，令牌加密存在控制面库里；OAuth 服务器的流量一律走出站代理 `/mcp/<key>`，由代理注入 `Authorization: Bearer` | 令牌不进 orb；刷新只在一处发生，不会多端争用一次性的 refresh_token；助手和线程走同一条路 |
| B | 把 orb 里 Core 拿到的 agent.db 凭据收回中央，再分发给其它 orb | 否决：令牌进 orb，违背「凭据默认不进环境」；N 台 orb 各自用同一个一次性 refresh_token 刷新会互相作废；agent.db 是 SQLite，按行同步脆弱 |
| C | 控制面做 OAuth，但把短期 access token 以 env 或头的形式下发到 orb，过期前重新下发 | 否决：令牌仍然进 orb；access token 通常约 1 小时过期，每次轮换都要热下发并让 MCP 热重载；M38 的不可信线程无法收口 |

## Requirements（可判定）

- **R1** 全局或项目 `mcp.json` 里标记为 OAuth 的 HTTP / SSE 服务器，主人可以在 Web 的「设置 → MCP 授权」里点「授权」。在授权服务器同意后，回到该页能看到「已授权」、实际授予的 scope 与过期时间。整个过程不经过任何 orb。
- **R2** R1 完成后，在引用该服务器的任意项目或无项目线程里新开线程，`get_mcp_servers` 报告该服务器为 `connected`，且 `toolCount > 0`；线程里不需要任何授权操作。
- **R3** 全局助手对 OAuth 服务器的待遇与静态头服务器相同：未被 `disabledMcpServers` 关掉的，工具以 `mcp__<server>_<tool>` 出现；后台研究的工具白名单照常生效。
- **R4** access token、refresh token 与 client secret 不出现在以下任何位置：下发到 orb 的 omp-home 或项目层文件、setup 参数的 `Env`（即 orb 的环境变量）、经代理回到 orb 的响应（脱敏成空）。client secret 只能经主人专用接口写入，存在 `mcp_oauth_credentials.client_secret_enc`；它不进 `secrets` 表，不参与 env 注入，也不参与占位符或 `agentcfg.Resolver` 解析。
- **R5** access token 距过期不足 120 秒时，控制面在转发前先刷新。刷新期间到达的并发请求合计只向 token 端点发一次请求。
- **R6** refresh token 确定失效时（`invalid_grant` 或 `invalid_client`），设置页显示「需要重新授权」。此后经代理的请求回 401，正文含 `<public_url>/settings/mcp`，响应里没有 `WWW-Authenticate` 头。
- **R7** 「断开」会删除令牌；授权服务器声明了 `revocation_endpoint` 的，先尽力吊销。断开后经代理的请求回 401。
- **R8** 授权成功后 10 秒内，正在运行、引用该服务器的线程 agent 收到 `mcp_action reconnect`。
- **R9** 发现、注册、换令牌与刷新的请求，如果发往的主机不是 `mcp.json` 里配置的服务器主机，就只能走 https 并连到公网地址。
- **R10** 没有 OAuth 标记的服务器，在助手和普通 orb 里的行为与改动前逐字节相同（下发文件与出站策略不变）。
- **R11** 全局助手可以经 `oryn` 的 REST 操作 `putMcpServer`，在全局或某个项目的 `mcp.json` 里**新增**一个 HTTP / SSE 服务器条目（可带 OAuth 标记、`clientId`、`scope`，不接受 `headers`）。该操作是 confirm 级：主人在确认卡上点「是」之后才写入；同名条目已存在时回 409 `already_exists`。写入后照常热下发。
- **R12** 全局助手可以经 `oryn` 的原生操作 `request_mcp_authorization {server, project?}`，在对话里挂一张「MCP 授权」卡片，`server` 可以是服务器名或 URL。
  - 服务器已经是 `ok` 状态：不挂卡片，直接返回 `{status: "authorized"}`。
  - 卡片显示服务器 URL 与引用来源，提供三个按钮：「去授权」在主人的客户端调 `authorizeMcpOAuthServer` 并打开返回的地址；「我已完成」；「取消」。
  - 授权在控制面完成后，卡片自动收起，对话收到 `[Oryn confirmation · automatic] request_mcp_authorization <路由键>: authorized by the owner.`（确认卡的 target 是路由键，授权钩子按它匹配待答卡片）。
  - 主人点「我已完成」但实际没授权成功时，结果是 `failed`，并带 `not_authorized`；点「取消」时结果是 `rejected`。

## Non-goals

- runner：保持现状。runner 的出站本来就拒绝 `/mcp/`（`internal/orbs/egress.go:567`），而且它运行在主人自己的机器上，Core 自带的 OAuth 可以直接用。
- box 部署、stdio 服务器、仓库自带的 `.omp/mcp.json` 与 `.mcp.json`：这些不经 Oryn 下发，继续由 Core 自己处理。
- 把普通 orb 里静态头服务器的头也改成走代理：这是另一个凭据收口议题，不在本轮。
- Client ID Metadata Document（MCP 2025-11-25 推荐的注册方式）：见 D4，本轮建议不做。
- 移动端原生界面：移动端用 Web 设置页。
- M38 不可信线程的 `/mcp/` 白名单本身：本计划只约定接口，见 A6。

## Assumptions

- **A1** Oryn 是单主人实例，凭据按「实例 × 服务器规范 URL」只存一份，全局层与各项目层共用。如果不成立（要按项目隔离）：Step 0、1、5 的主键和路由键要带 project id。
- **A2** 已配置 `public_url`，并且主人的浏览器能打开它；回调地址固定为 `<public_url>/api/v1/public/mcp/oauth/callback`。如果不成立：`authorize` 回 409 `public_url_required`，影响 Step 1、6。
- **A3** 锁定版本的 Core 在 RPC 模式下不会因 401 自动发起 OAuth（见 Context）。如果以后的 Core 装了 auth handler：代理仍然会去掉 `WWW-Authenticate`，Core 拿不到发现入口，最坏情况只是连接失败。影响 Step 4。
- **A4** orb 内看到的服务器 URL 是代理地址，与上游 URL 不同，所以 Core 不会命中 agent.db 里按上游 URL 存的旧凭据（`oauth-flow.ts:32`）。影响 Step 5。
- **A5** 上游 MCP 服务器接受 `Authorization: Bearer`（MCP 授权规范的要求）。影响 Step 4。
- **A6** M38（不可信 orb）尚未合入。M38 合入后，它的 `/mcp/` 白名单（`kind = mcp`，按服务器名）必须同样覆盖本计划的 OAuth 路由：不可信 orb 在白名单之外拿不到 `MCPOrbOpen`。影响 Step 5；合入顺序冲突时由后落地的一方处理。
- **A7** 上游已用到 `0095`（M40/M41），本计划用 `0096`。M38、M39 计划里预留的迁移号已被占用，它们落地时同样要顺延；谁先合入谁用 `0096`，后合入的一方改号。影响 Step 0.2。

## 待定决策（建议即默认）

- **D1 凭据作用域**：建议**实例级，每个规范化的服务器 URL 一份**（A1）。备选：按项目分开存，代价是同一个服务器在每个项目里都要授权一次，路由键和表都要带 project id。
- **D2 哪些服务器走 Oryn 的 OAuth**：建议**显式标记**。条目里有 `"oauth": {…}`（可以是空对象），或有 `"auth": {"type": "oauth"}`（Core 的写法），就算 OAuth 服务器。
  - `mcp.json` 里只认 `oauth.clientId`（按字面值，不展开 `${VAR}`）和 `oauth.scope`。
  - `oauth.clientSecret` **一律忽略**，列表里标 `clientSecretIgnored`，提示主人改到设置页登记。原因：在 `mcp.json` 里，它要么是明文，要么是 `${VAR}` 引用；而 env 密钥会被 `planSetup` 原样注入普通 orb（`internal/orbs/setup.go:434-454`），改写 `mcp.json` 时删掉这个字段也挡不住环境变量里那份。
  - `auth.credentialId/clientId/clientSecret/tokenUrl/resource` 一律忽略：它们指向某台 orb 的 agent.db，或是绑定回环回调的 DCR 客户端，对 Oryn 的回调无效。
  - 备选：对所有 HTTP 服务器先做匿名探测，遇到 401 Bearer 挑战就自动当作 OAuth。代价是每次 Plan 都要打网络请求，而且会误判。
- **D3 普通 orb 里 OAuth 服务器的流量**：建议**一律经控制面代理**（方案 A 的必然结果），每次 MCP 请求多走一段 orbd→orynd 的链路。备选是方案 C（已否决，理由见上表）。
- **D4 客户端注册顺序**：建议的顺序如下。
  1. 主人在设置页登记的客户端（`putMcpOAuthClient`，可以带 client secret）；
  2. `mcp.json` 里的 `oauth.clientId`，当作公开客户端，不带 secret；
  3. 库里已存、且 `redirect_uri` 相同的 DCR 注册；
  4. 新做一次 DCR（RFC 7591）。
  四种都没有时回 `oauth_client_required`，提示主人到设置页登记客户端。
  备选：本轮加做 CIMD，在 `<public_url>/api/v1/public/mcp/oauth/client.json` 托管客户端元数据，覆盖只支持 CIMD 的服务器，但多一个公开端点和一套校验。
- **D5 PKCE 能力判定**：建议只有在 AS 元数据带了 `code_challenge_methods_supported` 却不含 `S256` 时才拒绝；没带这个字段时照常用 S256。备选：严格按 MCP 规范，没声明就拒绝。这样更合规，但会挡住一批不写这个字段的现网服务器。

## 设计要点（各 Step 引用的固定值）

- **规范 URL**：scheme 与 host 转小写，去掉默认端口、fragment 和末尾的 `/`，保留 path 与 query。
- **路由键**：`o` + `hex(sha256(规范 URL))[:16]`，是纯函数，生成 Plan 时不写库。
- **令牌加密**：AAD 为 `mcp-oauth:<credential id>:access`、`…:refresh`、`…:client_secret`、`…:verifier`。
- **时间窗口**：提前刷新 120 秒；state 有效期 10 分钟，一次性消费。
- **请求限制**：发现、注册、换令牌与刷新的 HTTP 客户端整体超时 20 秒；响应体上限 1 MiB；不跟随跨主机重定向。目标主机与配置的服务器主机不同时，必须是 https，并经公网拨号守卫（R9）。
- **代理注入**：经 MCP 路由转发前，代理先删入站 `Authorization`，再设 `Bearer <access>`；`<access>` 加进脱敏清单。
- **上游回 401**：如果请求体不超过 1 MiB（已缓冲），或请求是 GET，就强制刷新一次并重放；否则，或重放后仍是 401，回给 orb 401。回给 orb 的 401 都去掉 `WWW-Authenticate`，正文为 `oryn: MCP 服务器 <规范 URL> 需要在 Oryn 里重新授权：<public_url>/settings/mcp`。
- **凭据缺失或待重新授权**：直接回上面的 401，不转发。

## Steps

### Step 0.1 — 冻结 HTTP 契约（OpenAPI）
Depends on: 无。它本身就是后续并行步骤的契约。
Files: modify `schema/openapi.yaml`，生成 `internal/apigen/apigen.gen.go`、`web/src/api/schema.d.ts`
Produces:
- `GET /api/v1/mcp/oauth` → `listMcpOAuthServers` → `McpOAuthServerList{servers: McpOAuthServer[]}`。
  - `McpOAuthServer{key, serverUrl, refs: McpServerRef[], status: unauthorized|ok|reauth, scope?, expiresAt?, issuer?, connectedAt?, lastError?, client?: McpOAuthClient, clientSecretIgnored: boolean}`
  - `McpOAuthClient{source: owner|config|dcr, clientId, hasSecret: boolean}`：任何接口都不回传 secret 的值。
  - `McpServerRef{layer: global|project, projectId?, name}`
- `POST /api/v1/mcp/oauth/{key}/authorize` → `authorizeMcpOAuthServer` → `{authorizeUrl}`。错误码：`not_found`、`public_url_required`（409）、`oauth_client_required`（409）、`discovery_failed`（502）。
- `DELETE /api/v1/mcp/oauth/{key}` → `disconnectMcpOAuthServer` → 204。
- `PUT /api/v1/mcp/oauth/{key}/client` → `putMcpOAuthClient`，请求体 `McpOAuthClientInput{clientId: string, clientSecret?: string}`，响应 `McpOAuthServer`。
  - 只接受主人的网页会话或设备主体；助手策略为 deny。
  - `clientId` 为空串：清除主人登记的客户端，回落到 D4 的后续来源。
  - `clientSecret` 省略且 `clientId` 没变：保留原密文。
  - `clientId` 变了：清空令牌，状态回到 `pending`（令牌绑定在发它的客户端上）。
- `GET /api/v1/public/mcp/oauth/callback` → `finishMcpOAuth`，参数与回应形式照 `finishGitHubOAuth`：302 到 `/settings/mcp?authorized=<key>` 或 `?error=<code>`。
- `AssistantMcpServer.reason` 的枚举删掉 `oauth`；新增 `auth: none|oauth` 与 `authStatus?: unauthorized|ok|reauth`。
- `PUT /api/v1/mcp/servers/{name}` → `putMcpServer`，请求体 `McpServerInput{layer: global|project, projectId?, url, transport?: http|sse, oauth?: boolean, clientId?, scope?}`，响应 `McpServerWriteResult{layer, projectId?, name, key?}`（`oauth` 为真时给出 key）。错误码：`invalid_request`（400）、`not_found`（项目不存在，404）、`already_exists`（409）。
Do: 先写规格，再 `make gen`。
Accept: `make gen && make lint-spec && go build ./...` → 全部退出码 0。

### Step 0.2 — 冻结存储契约（迁移与查询）
Depends on: 无，与 0.1 可以并行：一边只改 `schema/openapi.yaml`，一边只改 `internal/store`，没有共享文件。
Files: create `internal/store/migrations/0097_mcp_oauth.sql`，modify `internal/store/queries/*.sql`（新文件 `mcp_oauth.sql`），生成 `internal/store/db`
Produces:
- 表 `mcp_oauth_credentials`：
  - `id TEXT PK`（`ids.New("mcc")`）、`server_url TEXT NOT NULL UNIQUE`、`route_key TEXT NOT NULL UNIQUE`；
  - `resource`、`issuer`、`authorization_endpoint`、`token_endpoint`、`revocation_endpoint`；
  - `client_id TEXT NOT NULL`、`client_secret_enc BLOB`（只由 `putMcpOAuthClient` 写入，AAD 为 `mcp-oauth:<id>:client_secret`）、`client_source TEXT CHECK IN ('owner','config','dcr')`、`redirect_uri TEXT NOT NULL`；
  - `scope TEXT NOT NULL DEFAULT ''`、`access_enc BLOB`、`refresh_enc BLOB`、`expires_at INTEGER`；
  - `status TEXT NOT NULL CHECK IN ('pending','ok','reauth')`、`connected_at INTEGER`（授权代际，严格递增）、`last_error TEXT`、`created_at`、`updated_at`。
- 表 `mcp_oauth_states`：`state TEXT PK`、`credential_id TEXT REFERENCES mcp_oauth_credentials(id) ON DELETE CASCADE`、`verifier_enc BLOB NOT NULL`、`created_at`、`expires_at`。
- 查询：`GetMcpOAuthCredentialByKey`、`GetMcpOAuthCredentialByURL`、`UpsertMcpOAuthCredentialPending`、`SetMcpOAuthOwnerClient`、`ClearMcpOAuthOwnerClient`、`SetMcpOAuthTokens`（以旧密文为条件更新）、`MarkMcpOAuthReauth`（以旧密文为条件更新）、`DeleteMcpOAuthTokens`、`ListMcpOAuthCredentials`、`InsertMcpOAuthState`、`ConsumeMcpOAuthState`（DELETE … RETURNING）、`DeleteExpiredMcpOAuthStates`。
Accept: `make gen-sqlc && go test ./internal/store/...` → ok。

### Step 0.3 — 冻结服务器标识（规范 URL 与路由键）
Depends on: 无。只新增 `agentcfg` 里的两个纯函数，与 0.1、0.2 文件不相交。
Files: modify `internal/agentcfg/mcp.go`、`mcp_test.go`
Produces:
- `func MCPCanonical(raw string) (string, error)`：规则见「设计要点」。不是带主机的 http(s) 地址时报错。
- `func MCPRouteKey(canonical string) string`：`o` + `hex(sha256(canonical))[:16]`。
Accept: `go test ./internal/agentcfg/ -run 'TestMCPCanonical|TestMCPRouteKey'` → ok。用例：大小写不同、默认端口有无、末尾 `/` 有无、带 fragment 的同一地址，得到同一个规范 URL 和同一个键；query 不同则键不同。

### Step 1 — `internal/mcpauth`：发现、注册与授权
Depends on: 0.2（表与查询）、0.3（`MCPCanonical`、`MCPRouteKey`）。
Files: create `internal/mcpauth/{discover.go,register.go,flow.go,service.go}` 及对应 `_test.go`
Consumes: `db.Queries` 的 Step 0.2 查询；`agentcfg.MCPCanonical`、`agentcfg.MCPRouteKey`；`secrets.Box.Seal/Open`；`egress.PublicAddr`。
Produces:
- `type Config struct{ Store *store.Store; Box *secrets.Box; PublicURL string; HTTP *http.Client; Now func() time.Time }`
- `func New(cfg Config) *Service`
- `func (s *Service) BeginAuthorize(ctx, server ServerSpec) (authorizeURL string, err error)`
  - `type ServerSpec struct{ URL, ClientID, Scope string }`：URL 是规范 URL；ClientID 是 `mcp.json` 里 `oauth.clientId` 的字面值。结构里没有 secret 字段。
- `func (s *Service) SetOwnerClient(ctx context.Context, url, clientID string, clientSecret *string) error`：`clientID == ""` 时清除；`clientSecret == nil` 且 clientID 没变时保留原密文；clientID 变化时清空令牌、状态置 `pending`。
- `func (s *Service) FinishAuthorize(ctx, code, state string) (key string, err error)`
- `type Error struct{ Status int; Code, Message string }`
Do:
1. 匿名 POST `initialize` 探测。从 401 的 `WWW-Authenticate` 取 `resource_metadata` 与 `scope`。
2. 取 RFC 9728 元数据：优先头里给的地址，其次插入路径形式的 `/.well-known/oauth-protected-resource{path}`，最后根路径。
3. 对 `authorization_servers[0]` 依次尝试 RFC 8414 的插入路径形式、根路径，以及 OIDC 的 `/.well-known/openid-configuration`。
4. 客户端按 D4 的顺序取。DCR 请求体为 `{client_name: "Oryn", redirect_uris: [回调], grant_types: [authorization_code, refresh_token], token_endpoint_auth_method: none}`。主人登记的客户端带 secret 时，按 AS 的 `token_endpoint_auth_methods_supported` 选 `client_secret_basic`（缺省）或 `client_secret_post`。
5. PKCE 按 D5；`resource` 取元数据里的 `resource`，没有就用规范 URL；scope 依次取 `oauth.scope`、挑战里的 scope、`scopes_supported`。
6. `FinishAuthorize` 消费 state，换取令牌，加密落库，`connected_at` 严格递增。
Accept: `go test ./internal/mcpauth/ -run 'TestDiscover|TestRegister|TestAuthorize'` → ok。用例由 `httptest` 假 AS 与 MCP 服务器覆盖：
- 三种元数据路径；
- DCR 成功、DCR 缺失时报 `oauth_client_required`；
- 主人登记的客户端优先于 `oauth.clientId`，它的 secret 出现在 token 请求里；
- `SetOwnerClient` 改了 clientId 后，令牌被清空。
- state 过期和重复使用都报 `state_invalid`；
- 跨主机的 http 端点被拒（R9）；
- 授权地址带 `code_challenge_method=S256` 与 `resource`。

### Step 2 — `internal/mcpauth`：令牌生命周期
Depends on: Step 1（同一个包，接着往下写，不能并行）。
Files: create `internal/mcpauth/token.go`、`token_test.go`
Produces:
- `func (s *Service) AccessToken(ctx, key string) (tok string, err error)`：未授权或待重新授权时返回 `*Error{Code: "mcp_oauth_required"}`。
- `func (s *Service) TokenRejected(ctx, key, tok string) (newTok string, ok bool)`：强制刷新；只在同一代际时返回新令牌。
- `func (s *Service) Disconnect(ctx, key string) error`
- `func (s *Service) List(ctx) ([]Credential, error)`
- `func (s *Service) OnAuthorized(fn func(key string))`：给 Step 7 挂钩子。
Do: 照 `internal/github/identity.go` 的代际与单飞语义重写：
- 按 key 加代际（`connected_at`）做单飞；
- 领跑协程用 `context.WithoutCancel`；
- `invalid_grant` 或 `invalid_client` 时以旧密文为条件置 reauth；网络错误保留令牌，并写 `last_error`；
- 断开时如果有 `revocation_endpoint`，先尽力吊销 refresh token。
Accept: `go test ./internal/mcpauth/ -run 'TestAccessToken|TestRefresh|TestRejected|TestDisconnect' -race` → ok。用例：
- 50 个并发 `AccessToken` 只调一次 token 端点（R5）；
- 刷新进行中重新授权，旧代际拿不到新令牌；
- `invalid_grant` 后状态是 reauth（R6）；
- 断开时调了吊销端点（R7）。

### Step 3 — `agentcfg`：识别 OAuth 服务器并改写 `mcp.json`
Depends on: 0.3（`MCPCanonical`、`MCPRouteKey`）。
Files: modify `internal/agentcfg/mcp.go`、`mcp_test.go`
Produces:
- `MCPServer` 增加字段 `OAuth bool; ServerURL string; RouteKey string; ClientID, Scope string; ClientSecretIgnored bool`。不读取 `oauth.clientSecret` 的值，只记录它是否存在。
- `ParseMCP` 对 OAuth 服务器（按 D2 判定）设 `Usable = true, OAuth = true`；删除 `MCPReasonOAuth`。
- `func RewriteMCP(content []byte, env map[string]string, base string) (out []byte, routes []MCPServer, err error)`：
  - 只改写 OAuth 服务器：`url` 改成 `<base>/mcp/<RouteKey>`，删掉 `auth`、`oauth`、`headers`；被删的非鉴权头放进返回的 `MCPServer.Headers`，交给代理注入。
  - 其它条目逐字节保留：用 `json.RawMessage` 逐条透传，不重新编码。
  - 没有 OAuth 服务器时 `out` 与输入逐字节相同（R10）。
Accept: `go test ./internal/agentcfg/ -run 'TestParseMCP|TestRewriteMCP'` → ok。用例：
- 两种 D2 写法都识别；
- `auth.credentialId` 被忽略；
- `oauth.clientSecret` 写成明文或 `${VAR}` 时，`ClientSecretIgnored` 都为真，返回的 `MCPServer` 和改写后的文件里都没有它的值；
- 静态头服务器不受影响；
- 没有 OAuth 服务器时字节相同。

### Step 4 — `egress`：OAuth 路由注入、401 重放与普通 orb 放行
Depends on: 无。`egress` 不导入 `mcpauth`，接口在本步定义；Step 5 负责实现它。可以与 1–3 并行。
Files: modify `internal/egress/egress.go`、`web.go`，test `internal/egress/mcp_oauth_test.go`
Produces:
- `MCPRoute` 增加 `OAuthKey string`（非空即 OAuth 路由）和 `Names []string`（引用这条路由的服务器名，Step 7 用）。
- `Policy` 增加 `MCPOrbOpen bool`：为真时 `/mcp/` 不要求 `X-Oryn-MCP-Token`。只有可信的普通 orb 设为真，协调宿主仍为假。
- `Resolver` 嵌入 `MCPAuthLookup`：
  ```go
  type MCPAuthLookup interface {
      MCPAccessToken(key string) (tok string, ok bool, reason string)
      MCPTokenRejected(key, tok string) (newTok string, ok bool)
  }
  ```
- `NoMCPAuth{}` 空实现。
Do: 在 `resolve` 的 `case "mcp"` 中：
- 凭据核对增加 `MCPOrbOpen` 分支；
- OAuth 路由取令牌，失败时按「设计要点」回 401；
- 设置 `Authorization` 并加入脱敏清单；
- 响应路径上处理 401：按「设计要点」决定是否重放，并去掉 `WWW-Authenticate`。
Accept: `go test ./internal/egress/ -run 'TestMCPOAuth|TestMCP'` → ok，且已有的 MCP 用例不改断言照样通过。新增用例：
- 注入的头正确；
- 上游回显令牌时被脱敏（R4）；
- 401 后重放成功；
- 重放后仍 401 时不带 `WWW-Authenticate`，正文含 `/settings/mcp`（R6）；
- 未授权时上游收不到请求；
- `MCPOrbOpen` 为假且没有令牌头时仍回 403。

### Step 5 — `orbs`：下发改写与出站策略
Depends on: Step 2（`mcpauth.Service`）、Step 3（`RewriteMCP`、`ParseMCP`）、Step 4（`MCPRoute.OAuthKey`、`MCPAuthLookup`）。
Files: modify `internal/orbs/setup.go`、`internal/orbs/egress.go`，test `internal/orbs/setup_mcp_oauth_test.go`
Consumes: 上面三步的签名；`DefaultSetup` 增加字段 `MCPAuth *mcpauth.Service`。
Do:
- 普通 orb（`plan`，不含 runner）：对全局 omp-home 的 `mcp.json` 和项目层的 `mcp.json`，都以 `base = "http://" + agentcfg.EgressAddr` 调 `RewriteMCP`，env 用 `EnvSecrets` 与 `ProjectEnv` 合并后的表。
  - 改写后的内容替换下发清单里的对应文件。
  - 返回的服务器写进 `plan.Egress.MCP[RouteKey] = {URL, Headers, OAuthKey: RouteKey, Names}`；同一个键被全局和项目同时引用时，合并 `Names`。
  - 有 OAuth 路由时设 `MCPOrbOpen = true`。
- 协调宿主（`coordinatorMCP`）：OAuth 服务器用 `RouteKey` 作路由键，其余保持 `m<i>`；`ResearchTools` 规则不变。
- `egressResolver` 实现 `MCPAuthLookup`，转调 `MCPAuth.AccessToken` / `TokenRejected`，超时分别为 15 秒和 20 秒。
- `planRunner` 不动。
Accept: `go test ./internal/orbs/ -run 'TestPlanMCPOAuth|TestCoordinatorMCP|TestPlan'` → ok。用例：
- R4：给主人登记的客户端设一个哨兵 secret，同时让全局和项目各有一个 env 密钥；生成 Plan 后断言：
  - 下发的 omp-home 文件、项目层文件和 `plan.Params.Env` 的所有值里，都不含哨兵 secret、access token 或 refresh token；
  - `Vault.EnvSecrets`、`Vault.Lookup`、`Vault.All` 都取不到哨兵 secret。
- 没有 OAuth 服务器时下发清单与策略和改动前相同（R10）；
- 全局与项目同 URL 合并成一条路由；
- runner 的 Plan 不变。

### Step 6 — REST、协调层与服务器装配
Depends on: 0.1（生成的处理器接口）、Step 2、Step 3。
Files: create `internal/api/mcpoauth.go`；modify `internal/api/router.go`（公开回调走 `/api/v1/public/` 前缀，已免鉴权）、`internal/coord/settings.go`、`internal/coord/apipolicy.go`、`internal/coord/apipolicy_test.go`、`internal/server/server.go`；test `internal/api/mcpoauth_test.go`
Do:
- `listMcpOAuthServers`：解析全局与全部项目的 `mcp.json`，取其中的 OAuth 服务器，按 `RouteKey` 与凭据行合并。
- `authorizeMcpOAuthServer`：按 key 找到 `ServerSpec`（字面值，不展开 env），调 `BeginAuthorize`。
- `putMcpOAuthClient`：处理器只放行 `KindWeb` 与 `KindDevice`，其余主体回 403；调 `SetOwnerClient`；响应里只有 `hasSecret`。
- `finishMcpOAuth`：调 `FinishAuthorize` 后 302。
- `disconnectMcpOAuthServer`：调 `Disconnect`。
- `coord.MCPServers`：填 `auth` 与 `authStatus`。
- `coord.MCPServerTools`：对 OAuth 服务器用 `AccessToken` 拼 `Authorization` 头后调 `mcpprobe.ListTools`。
- 助手策略：
  - `listMcpOAuthServers`：read；
  - `disconnectMcpOAuthServer`：confirm；
  - `authorizeMcpOAuthServer`、`finishMcpOAuth`：deny（理由 `"only the owner authorizes MCP servers"`）；
  - `putMcpOAuthClient`：deny（理由 `"MCP OAuth client secrets are set by the owner only"`）。
  - 同步更新 `apipolicy_test.go` 的计数。
- `server.go`：构造 `mcpauth.New`，注入 `orbs.DefaultSetup.MCPAuth` 与 API。
Accept: `go test ./internal/api/ ./internal/coord/ -run 'TestMcpOAuth|TestAPIPolicyComplete|TestInternalNoUnauthorized|TestMCPServer'` → ok。

### Step 6b — 全局助手：新增 MCP 与授权卡片
Depends on: Step 6（`mcpauth` 已装配，`listMcpOAuthServers` 的合并逻辑可以复用）、0.1（`putMcpServer` 规格）。
Files:
- create `internal/coord/mcpauth.go`、`internal/coord/skilldocs/mcp.md`；
- modify `internal/coord/skill.go`（`skillNativeDomain` 增加 `request_mcp_authorization: "settings"`（MCP 的 REST 操作都在 `settings` 域，补充文档 `mcp.md` 挂在该域下），`skillNativeDefs` 并入它的定义）、`internal/coord/apipolicy.go`（`putMcpServer` 为 opConfirm）、`internal/api/mcpoauth.go`（`putMcpServer` 处理器）；
- modify `web/src/components/thread/UiRequestCard.tsx` 与 i18n；
- test `internal/coord/mcpauth_test.go`、`web/src/components/thread/UiRequestCard.test.tsx`。
Do:
- `putMcpServer`：`PUT /api/v1/mcp/servers/{name}`，请求体 `McpServerInput{layer: global|project, projectId?, url, transport?: http|sse, oauth?: boolean, clientId?, scope?}`。
  - 读出对应层的 `mcp.json`，加入新条目后整文件写回，用全局配置或项目配置现有的写入路径，以便触发同样的热下发。
  - `url` 必须通过 `agentcfg.MCPCanonical`；名字为 1–64 个 `[A-Za-z0-9_-]`。
- `request_mcp_authorization`：
  - 按名或 URL 在全局层与项目层的 OAuth 服务器里找到 key：找不到回 `not_found`；找到的不是 OAuth 服务器回 `not_oauth`。
  - 已是 `ok`：直接返回 `authorized`。
  - 否则 `requestConfirm`：`Action = "request_mcp_authorization"`，`Target = key`，`TargetLabel = 名字`；卡片帧的 `oryn` 里另带 `{mcpKey, serverUrl}`。执行函数在凭据为 `ok` 时成功，否则回 `not_authorized`。
  - 它走确认卡，所以与其它确认一样，靠 `assistant_confirmations` 的 CAS 保证至多执行一次，不进 M40 的 `toolIntentClass`。
  - `mcpauth.OnAuthorized(key)` 挂一个钩子：把所有 `pending`、action 为它、target 为该 key 的确认，按 CAS 置 `approved`，撤回卡片，并投递结果。
- Web：确认卡帧的 `oryn.action === "request_mcp_authorization"` 时，渲染「去授权 / 我已完成 / 取消」；「去授权」调 `authorizeMcpOAuthServer` 并打开地址，不作答。
Accept: `go test ./internal/coord/ -run 'TestMcpAuthorizationCard|TestPutMcpServer|TestAPIPolicyComplete|TestSkill'` → ok；`cd web && bun run check && bun run test` → 0 失败。

### Step 7 — 授权后自动重连
Depends on: Step 4（`MCPRoute.Names`）、Step 5、Step 6（`OnAuthorized` 已装配）。
Files: modify `internal/orbs/egress.go`（新增 `func (s *Service) MCPRouteUsers(key string) map[string][]string`，返回 orbID → 服务器名）、`internal/threads/agent.go`（新增 `func (s *Service) ReconnectMCP(ctx context.Context, key string)`），test `internal/threads/mcp_reconnect_test.go`
Do: 对 agent 正在运行、且 orb 在 `MCPRouteUsers(key)` 里的线程，逐个服务器名发 `{"type":"mcp_action","name":<名>,"action":"reconnect"}`，走与 `get_mcp_servers` 相同的 `s.call`；失败只记日志。在 `server.go` 里把它接到 `mcpauth.OnAuthorized`。
Accept: `go test ./internal/threads/ -run TestReconnectMCP` → ok。用 fakeomp 断言 10 秒内收到 `mcp_action` 帧，且只发给引用该键的线程（R8）。

### Step 8 — Web
Depends on: 0.1（`schema.d.ts`）。只依赖 mock，可以与 1–7 并行。
Files:
- create `web/src/pages/settings/McpOAuthSettings.tsx`、`web/src/api/mcp-oauth-queries.ts`；
- modify `web/src/pages/settings/registry.ts`（新分区 `mcp`，归在 `agent` 组）、`web/src/pages/SettingsPage.tsx`、`web/src/pages/settings/AssistantSettings.tsx`（去掉「不可用 · oauth」，改为授权状态徽标，链到 `/settings/mcp`）、`web/src/mock/server.ts`、`web/src/i18n/locales/{zh-CN,en}.json`；
- test `web/src/pages/settings/McpOAuthSettings.test.tsx`。
Do:
- 列表每行显示：服务器 URL、引用来源（全局 / 项目名 · 服务器名）、状态、scope、过期时间、客户端来源，以及「授权 / 重新授权 / 断开 / 登记客户端」。
- 「登记客户端」是一个对话框：Client ID 加一个密码型 Client Secret 输入框。已有 secret 时只显示「已设置」，留空表示保留原值；保存时调 `putMcpOAuthClient`。
- `clientSecretIgnored` 为真的行，显示提示「`mcp.json` 里的 clientSecret 不会生效，请在这里登记」。
- 「授权」用 `window.open(authorizeUrl)` 打开；桌面端走 Tauri 的外部浏览器打开。
- 读取 `?authorized=` 与 `?error=` 显示结果。
Accept: `cd web && bun run check && bun run test` → 0 失败。新用例覆盖：点击授权调 POST 并打开返回的地址；`reauth` 行显示「需要重新授权」；断开前弹确认；登记客户端时 secret 留空，PUT 体里不带 `clientSecret`。

### Step 9 — 文档
Depends on: Step 1–8 的行为都已确定。
Files:
- `docs/protocol.md`：REST、出站代理 `/mcp/` 的新规则、`omphome` 下发改写；把 1945 行的现状描述补一句 OAuth 服务器的例外。
- `docs/features.md`、`docs/deploy.md`：协调宿主 MCP 一节，去掉「OAuth 不下发」。
- `internal/coord/userdocs/` 由文档站仓库生成，本仓库不手改（M40 起的约定），留待文档站同步：`extensions-mcp.md`、`assistant-network.md`、`sandbox-untrusted.md`、`reference/ui/settings.md` 的改动点写进本计划的收尾说明。
- `README.md`：在凭据说明处加一行。
- `docs/plan-m26.md:28`：补注「M43 取代」。
- `docs/features.md` 的 MCP 一节写明：`oauth.clientSecret` 写在 `mcp.json` 里不会生效，需要 secret 的客户端要在「设置 → MCP 授权」里登记，不要放进 env 密钥。
- 升级说明：普通 orb 里原先靠 Core 在本地授权的 OAuth 服务器，升级后要在 Oryn 里授权一次。
Accept: `rg -n '不做 MCP 的 OAuth|Reason="oauth"|reason.*oauth' docs/protocol.md docs/features.md docs/deploy.md README.md` → 无输出。历史计划 `docs/plan-m19.md`、`docs/plan-m26.md` 保留原文，只在 `plan-m26.md:28` 补注「M43 取代」。

### Step 10 — 端到端验收
Depends on: Step 7、Step 8。
Files: create `internal/api/mcpoauth_e2e_test.go`
Do: 起一个 `httptest` 假 AS 与 MCP 服务器，走完整条链路：
1. 全局 `mcp.json` 写 `"oauth": {"clientSecret": "${MCP_CS}"}`，并建一个同名的 env 密钥；然后经 `putMcpOAuthClient` 登记客户端，secret 用哨兵值；
2. `authorize`，模拟浏览器跟随 302 到回调；
3. 以普通 orb 的策略经 `egress.Handler` 发 `tools/list`，断言上游收到 Bearer，orb 收到的响应里没有令牌；断言 token 请求用的是哨兵 secret，而不是 `MCP_CS` 的值；断言这台 orb 的 `Plan` 下发文件和 `Env` 里都没有哨兵 secret 与令牌；
4. 把时钟拨到过期前 60 秒，再发一次，断言只刷新一次；
5. 让 AS 对刷新回 `invalid_grant`，断言状态为 reauth，代理回 401 且没有 `WWW-Authenticate`；
6. 断开后回 401。
Accept: `go test ./internal/api/ -run TestMcpOAuthE2E -race` → ok；之后跑一次 `make test` 全绿。合入前的整体回归只在这里跑这一次。

## 并行性

- 0.1、0.2、0.3 三者文件不相交，可以并行。
- 0.2、0.3 完成后：Step 1→2 是同一个包，只能串行；Step 3、Step 4、Step 8 可以与之并行：
  - Step 3 只改 `agentcfg`；它和 Step 1 共用的标识函数已在 0.3 冻结，两边没有共享文件；
  - Step 4 只改 `egress`，它的接口在本计划里已逐字给出；
  - Step 8 只依赖 0.1 生成的类型和 mock。
- Step 5 依赖 2、3、4；Step 6 依赖 0.1、2、3。5 与 6 都改 `internal/server/server.go`，只能串行，先 5 后 6。
- Step 6b 依赖 6；Step 7 依赖 4、5、6；Step 9 在 1–8 与 6b 之后；Step 10 依赖 6b、7、8。

## 回滚点

- 完成 Step 0–4 时：表已建，但没有代码读写；新代码路径也没接入，行为不变。迁移只增不改，回滚就是回退代码，空表留着无害。
- 行为从 Step 5 起改变：OAuth 服务器在 orb 里改走代理。回退 Step 5 及之后的代码后，下一次 `omphome.apply` 或 resume 会重新原样下发 `mcp.json`，orb 回到由 Core 本地处理 OAuth；控制面里的令牌留在库中，等以后再启用。
- Step 5 之后中途停下：设置页 Step 8 还没上线时，主人只能用 API 授权，`curl` 写法写进 Step 9 的文档。

## 风险

- **流量变长**：普通 orb 的 OAuth MCP 流量多走一段 orbd→orynd。SSE 长连接复用现有的 MCP 路由转发，不新增端口。
- **第三方 AS 的兼容性**：Step 1 的发现与注册在细节上可能和 Core 的行为有差异，比如 Core 对 resource indicator 的同源过滤（`oauth-flow.ts:281-308`）。Step 1 的测试按 Core 的规则补一条同源过滤用例；遇到具体服务器不兼容时，按 Core 的处理对齐。
- **配置存量**：已经被 Core 写回 `auth.credentialId` 等字段的全局 `mcp.json`，按 D2 会被识别为 OAuth 服务器，而那些字段会被忽略。这是预期行为，写进升级说明。

## 修订记录

- **2026-12-04 · R4 与 D2 冲突**：初稿的 D2 建议把 `oauth.clientSecret` 写成 `${VAR}`，引用 env 密钥。但 env 密钥会被 `planSetup` 注入每台普通 orb（`internal/orbs/setup.go:434-454`），即使改写 `mcp.json` 时删掉这个字段，secret 仍然在 orb 的环境变量里，与 R4 正面冲突。修订如下：
  - D2：`mcp.json` 的 `oauth.clientSecret` 一律忽略，只标 `clientSecretIgnored`。
  - D4：最高优先级改为主人在设置页登记的客户端。
  - 新增主人专用接口 `putMcpOAuthClient`（Step 0.1、6、8）：secret 只存在 `mcp_oauth_credentials.client_secret_enc`（Step 0.2），由 `secrets.Box` 加密，从不进入 `secrets` 表、env 注入，也不参与占位符或 `agentcfg.Resolver` 解析。
  - `ServerSpec`、`agentcfg.MCPServer` 去掉 secret 字段（Step 1、3）。
  - R4 的验收同时检查下发文件和 `plan.Params.Env`，并确认 `Vault` 的三个读取入口都取不到 secret（Step 5、10）。
- **2026-12-04 · 改号与新增 R11、R12、Step 6b**：
  - 上游合入了 M40（助手可靠性）与 M41（主 Bot），本计划由 M40 改号为 M42；迁移仍用 `0096`（A7）。
  - 主人要求全局助手能挂卡片，协助对已有的或由它新增的 MCP 服务器授权，新增条目可以写入全局层或指定的项目层：新增 R11（`putMcpServer`，confirm 级）、R12（`request_mcp_authorization` 授权卡片）和 Step 6b，Step 9、10 的依赖相应顺延。
  - 按 M40 的约定，`internal/coord/userdocs/` 不在本仓库手改，Step 9 改为只动 `docs/` 与 `README.md`。
- **2026-12-04 · 改号 M43**：上游以 M42 占用守门人计划（尚未实施），本计划改号为 M43，计划文件移到 `docs/plan-m43.md`。上游又以 `0096_slash_command_cache.sql` 用掉了 `0096`，本计划的迁移顺延为 `0097_mcp_oauth.sql`（A7「后合入的一方改号」）。

## 收尾说明

- 落地顺序：Step 0（契约）→ 1+2（`internal/mcpauth`）、3（`agentcfg`）、4（`egress`）、8（Web）并行 → 5（`orbs` 下发）→ 7（`threads.ReconnectMCP`）→ 6 / 6b（REST、协调层、装配）→ 9（文档）→ 10（端到端）。
- 与计划的出入：
  - `threads.ReconnectMCP` 的参数是 `orbs.MCPRouteUsers(key)` 的结果（orbID → 服务器名），由 `server.go` 的 `OnAuthorized` 钩子组装，`threads` 不因此依赖 `orbs` 的新接口。
  - `orbs.DefaultSetup` 不需要 `MCPAuth` 字段：下发改写不取令牌；令牌由 `orbs.Service.SetMCPAuth` 交给出站解析器。
  - `mcpauth` 多一个错误码 `refresh_failed`（502）：刷新临时失败且旧令牌已过期。
- `internal/coord/userdocs/` 待文档站同步的改动点：
  - `guide/agent/extensions-mcp.md`「配置 MCP 服务器」：写明 `"oauth": {}` 的用法、在「设置 → MCP 授权」授权、`oauth.clientSecret` 不生效（改在设置页登记客户端），不要把 secret 放进 env 密钥。
  - `admin/components/assistant-network.md`：助手的 MCP 不再把 OAuth 服务器标为不可用；OAuth 服务器的路由键与凭据和普通 orb 共用；助手可新增服务器（确认卡）并挂授权卡片。
  - `security/sandbox-untrusted.md`：MCP OAuth 令牌与 client secret 只在控制面，普通 orb 经出站代理使用；runner 不改写、不放行 `/mcp/`。
  - `reference/ui/settings.md`：新增分区「MCP 授权」（`/settings/mcp`，Agent 组）。
