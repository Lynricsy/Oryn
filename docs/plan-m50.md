# M50：Antigravity 订阅模型供应商（实施计划）

> 状态：已落地（2026-12-07）。协议见 [`protocol.md`](protocol.md#m50antigravity-订阅模型供应商)「M50：Antigravity 订阅模型供应商」，部署见 [`deploy.md`](deploy.md#16-antigravity-订阅模型供应商m50)「16. Antigravity 订阅模型供应商（M50）」。调研见 [`research/research-AntigravityAcp.md`](research/research-AntigravityAcp.md)。主人 2026-12-07 拍板：网关放控制面；上游拒绝提示词用改写应对；单账号；「要能像原生 API provider 一样的全功能实现」。**本计划里凡是关于 `agy` 行为的前提，都只有别人的源码与 issue 作证，没有在真机上跑过**；S0 逐条验证，每条都写了验不过时的退路。

## Context

主人有 Antigravity 订阅，想把里面的模型当成 Oryn 的普通模型用：在角色里选、调思考档位、带工具跑、进用量统计、进回退链。Oryn 现在只有 API Key 型 provider 一条路，没有订阅型的。

**没说出口的核心问题：`agy acp` 不是模型 API，是一个有状态的 agent。**

| | 原生 API provider | `agy acp` |
|---|---|---|
| 状态 | 无。每次请求带全量历史与工具 | 有。历史存在 agy 的会话里 |
| 一次调用 | 到模型发出工具调用为止 | 跑完整个回合，工具在回合内执行 |
| 谁执行工具 | 调用方 | agy 自己（或它的 MCP 服务器） |

「像原生 provider 一样」因此等于：在两者之间放一个适配器，让 omp 看到的仍是无状态的请求序列。适配器要做成四件事，这四件事就是本里程碑的全部难点：

1. **挂起**。把 Oryn 的工具经 MCP 暴露给 agy。agy 调工具时不执行，把这次 MCP 调用挂住，把它翻译成一条 `tool_calls` 响应还给 omp。omp 跑完工具发来下一次请求，再放行挂住的 MCP 调用。一个 agy 回合由此被切成若干次 HTTP 请求。
2. **对账**。每次请求带全量历史，要判断它是不是「上一次的历史 + 新东西」。是，就只把新东西送进 agy 的会话；不是（压缩了、改了、分叉了、重启了），这个会话作废。
3. **重放**。会话作废后，在新会话里把历史当文字讲一遍再继续。**重放是正确性的底座，其余续接方式都只是为了省额度；任何一步对不上，都退回重放。**
4. **隔离**。`agy` 是带 shell 和文件工具的 agent，凭据是主人的 Google 登录。进程和凭据都放在控制面，orb 里什么都没有；进程关进沙箱，原生工具关掉。

**第二个问题是合规**。现行条款第 6 条 (b) 禁止把 Antigravity harness 当作「外部 agent loop 的 raw model proxy」，本里程碑做的正是这件事；Google 员工两次对同类实现答复不允许。主人已知情并决定做。计划因此加两样东西：启用前要主人在设置页确认一次风险；账号被停用时立即熔断并告知。

**数据流**

```
orb 内 omp ──openai-completions──▶ 127.0.0.1:7811/llm/antigravity/v1
   ──link──▶ 控制面 egress.Handler（AI 数据同意、调用方身份）
   ──▶ agy 网关（进程内 http.Handler：对账、挂起、重放、改写）
   ──ACP / stdio──▶ agy acp（沙箱子进程，凭据在它自己的目录里）──CONNECT 代理──▶ Google
                         │
                         └─ HTTP MCP tools/call ──▶ 网关的 MCP 桥（挂起，等 omp 的下一次请求）
```

**为什么不用 Core 内置的 `antigravity-cli`**：凭据会落在 orb 的 `agent.db` 里；上游已宣布退役；19.4.3 里的假 429 与进程泄漏没修；Runner、协调宿主、`sample`、记忆判断用不上。详见调研第 6 节。

## 现状锚点（已核对代码）

- **出站代理**（`internal/egress/egress.go`）：`Route{Origin, Provider, SecretIDs, HostBoundIDs}`（`:54-66`）；`Resolver` 接口（`:174-205`）内嵌 `MemoryLookup`（定义在 `:213`，零实现 `NoMemory` 在 `:221`）；`Handler.ServeHTTP`（`:325`）开头把 `/memory/` 分流给 `serveMemory`（`:541-577`），后者校验调用方、把身份放进 ctx、删掉 `Authorization`，再交给 `Resolver.Memory()` 返回的 `http.Handler`。这是进程内上游的唯一先例。`resolve` 的 `case "llm"`（`:601` 起）取 `pol.Routes[parts[1]]`，用 `aiconsent.ModelRecipient(cmp.Or(rt.Provider, parts[1]), 主机)` 查同意，再走 `httputil.ReverseProxy`。`/llm/` 上没有请求体上限。不可信 orb 上 provider 自己的模型不受 `UntrustedAllow` 限制（它只管 host-bound 密钥、git、MCP、记忆）。
- **每台 orb 一个 Handler**（`internal/orbs/egress.go`）：`serveEgress` 惰性建 `egress.NewHandler(orbID, egressResolver{…})`；`runnerEgressHandler` 只放行 `/llm/` 与 `/memory/`；流额度每 orb 256、全局 4096。协调宿主是库里的一台 orb，走同一条路。另有三处独立使用 `egress.NewHandler`：`internal/modelcat/egress.go`（目录）、`internal/artifacts/sample/sample.go`（`sample`）、`internal/memory/relayroute/relayroute.go`（记忆中转），各自实现 `Resolver` 并嵌入 `egress.NoMemory` 一类的零实现。
- **`models.yml` 渲染**（`internal/agentcfg/agentcfg.go`）：`RenderWith(files, r, RenderOptions)`（`:322-339`）只在 `files` 里有 `models.yml` 时才调 `renderModels`（`:350-479`），后者改写 `baseUrl` 到 `http://<EgressAddr>/llm/<路由键>/…` 并产出 `Rendered.Routes`。调用点六处，分在四个包里：`orbs/setup.go:168`（协调宿主）、`:685`（`renderHome`）、`modelcat/modelcat.go:304`、`:362`、`artifacts/sample/sample.go:169`、`memory/relayroute/relayroute.go:178`。
- **模型目录**（`internal/modelcat/modelcat.go`）：临时 HOME 里跑 `omp models --json --kind all`，缓存键含渲染后的 `models.yml`。
- **同意接收方**（`internal/api/ai_consent.go`）：`providerLabels`（`:40-65`）、`deriveAIRecipients`（`:107-190`）；Web 侧同一张表在 `web/src/lib/model-picker.ts:32-60`。
- **配置下发**（`internal/orbs/apply.go`）：`ScheduleOmpApply(projectID)`（`:157`）防抖后把 omp-home 发给就绪的 orb，并用同一份 Plan 刷新它的出站路由；`models.yml` 变了属于「需要重启 agent」（`internal/threads/apply.go:69` 的 `restartFiles`）。
- **子进程沙箱**：`orynd render-exec`（`internal/artifacts/render/exec_linux.go:30-75`，`cmd/orynd/main.go:25` 分派）：降权（`sandbox.DropPrivileges`）→ rlimit → 重设 `PR_SET_PDEATHSIG` → `no_new_privs` → `sandbox.RestrictConnect(port)`（Landlock 只放行连一个 TCP 端口，ABI < 4 时不生效并如实返回）→ `execve`。专用系统账号的生成规则在 `internal/coordhost/uid.go`（`oryn-coord-<fnv32a>`）。完整沙箱 `sandbox.Apply` 的 seccomp 禁了 UDP 与 AF_UNIX，不拿来套 `agy`。
- **正向代理**：`internal/egress/web.go` 有只连公网地址的拨号器（`publicOnly`，`:459`）与 CONNECT 处理。
- **下载并校验二进制**：orb 内的 `internal/orbdrt/corefetch.go`（下载到临时文件、校验、rename 成 0755）。控制面目前不下载任何东西。
- **控制面授权的先例**：M43 MCP OAuth：`internal/mcpauth`、`internal/api/mcpoauth.go`、`schema/openapi.yaml:5009` 起、`web/src/pages/settings/McpOAuthSettings.tsx`、`web/src/api/mcp-oauth-queries.ts`、`web/src/mock/mcp-oauth.ts`。
- **设置页**：分区表 `web/src/pages/settings/registry.ts:16-45`，视图映射 `web/src/pages/SettingsPage.tsx:60-80`。
- **助手策略表**：`internal/coord/apipolicy.go` 的 `buildAPIPolicy`（`:100`）；`apipolicy_test.go:99` 的计数断言 `opRead: 163, opWrite: 93, opConfirm: 73, opDeny: 208` 要同步改。
- **单行设置表的写法**：`assistant_settings`（`0041_assistant_m19.sql`，`id INTEGER PRIMARY KEY CHECK (id = 1)`）。迁移最新是 `0115_perf_indexes.sql`。
- **测试替身的构建方式**：`cmd/fakeomp` 在 `internal/orbdrt/harness_test.go:40-52` 的 `TestMain` 里现编译。
- **omp 的线上形状（本次在 orb 里用钉住的 omp 19.4.3 实测）**：
  - `models.yml` 里 `api: openai-completions`、`auth: none` 的自定义 provider `antigravity` 被 `omp models --json` 接受，`thinking.efforts` 与 `defaultLevel` 原样出现在目录里；`cost` 全 0 时 `pricingStatus` 是 `unknown`。
  - `compat.sessionHeader: x-oryn-agy-session` 生效：每次请求带会话 id，同一会话各步相同。没有 `Authorization` 头。
  - 请求体键：`model`、`messages`、`stream`、`stream_options.include_usage`、`reasoning_effort`、`max_completion_tokens`、`tools`。补全之前先对 6 个路径发探测 GET（`/v1/models`、`/version`、`/live`、`/.well-known/serviceinfo`、`/v1/cluster/auth`、`/v1/system/info`）。
  - 模型 id 是 `gemini-4-carbon` 时，工具说明**内联在系统提示词的 `## functions` 块里**，`tools[]` 的 `description` 是空串（11 个工具共 4,286 字节）。系统提示词 33,683 字符，首行 `You are omp's trusted coding assistant.`。
  - 历史回放：assistant 的 `content` 原样，`reasoning_content` 回放，`tool_calls` 的 id 保留、`arguments` 被重新序列化（空白归一、键序保留）；并行工具各回一条 `role: "tool"`。
- **Core 侧读到的规则**（`oryn-core@oryn-v19.4.3-8`）：流空闲看门狗 15 分钟，只有带内容、思考、工具调用或 usage 的 chunk 才算活动；`finish_reason` 之后再等 2.5 s 收 usage；错误按 HTTP 状态与正文分类（429 / 402 是用量上限，裸 `RESOURCE_EXHAUSTED` 算瞬时容量不足，`context_length_exceeded` 触发压缩重试，401 / 403 是认证失败），`Retry-After` 被采用；压缩与交接沿用主会话 id、带完整工具、`toolChoice: "none"`；侧请求的会话 id 带 `:side:` 后缀，投机压缩带 `:spec:` 后缀，标题用独立的 UUID。

## 计划作者定的默认（随实现可调，改动记入执行记录）

**形状**

1. **provider 键 `antigravity`**，`api: openai-completions`，`auth: none`，`baseUrl` 是 `http://<出站地址>/llm/antigravity/v1`。它由控制面在渲染时注入，不写进主人的 `models.yml`。主人自己在 `models.yml` 里写了同名 provider 时以主人的为准，内置的不注入，并给一条 Warning。
2. **一个长驻的 `agy acp --process-per-session` 父进程**，会话是它的 worker。网关与它之间一条 stdio，按 `sessionId` 分发通知。不为每个对话各起一个 `agy`。
3. **工具通道用 HTTP MCP**（`session/new.mcpServers`，官方文档里 `--process-per-session` 的用途），不用 `--ide-mcp-port` + `nc`。MCP 服务器名 `oryn`，模型看到的工具名是 `mcp_oryn_<原名>`。
4. **关原生工具用 `_meta.antigravity.disabledTools`**，不用自定义 agent（agy 1.5.17 起约 4 倍计额度）。任何情况下不加 `--dangerously-skip-permissions`；预置 `toolPermission: "request-review"`。权限请求只放行本会话、本轮、工具名在已公布集合里的 MCP 调用，其余 `reject_once`。**绊线**：看到任何非 `mcp_oryn_*` 的工具进入运行，立即取消本轮、关会话，本次请求报错。
5. **`clientInfo` 如实填** `{name: "oryn", title: "Oryn", version: <版本>}`。不冒充编辑器，不传 `--override_user_agent_name`。后果是模型名单以 agy 发给这个身份的为准，很可能只有 Gemini。

**挂起与续接**

6. **并行归并窗口 250 ms**：第一个工具调用挂起后再等 250 ms，其间到达的并入同一条响应。响应结束后才到的，留到下一次请求的响应里发。
7. **挂起上限 150 s，超时取消本轮**（Core 的做法），不让模型轮询（dsh 的做法）。取消后会话标成「脱钩」，工具结果到了用迟到结果的文案另起一轮。理由：等人回答、长构建、子代理都可能挂几分钟到几小时，轮询每 85 s 烧一次生成。
8. **对账规则**：账本每条消息一项。system 与 user 比归一后内容的 SHA-256（图片比字节摘要）。网关自己产出的 assistant 比正文原样、工具调用的 `(id, name, 规范化 JSON 参数)`，不比思考。`tool` 只比 `tool_call_id`（omp 会裁剪旧的工具结果，内容变了不算分叉）。工具集变化不算分叉（见 12）。
9. **取消即作废**：omp 断开连接时发 `session/cancel`，这个会话直接关掉，下一次请求重放。不去猜 omp 把半截回答存成了什么样。
10. **续接顺序**：会话活着且账本是前缀 → 只送新内容；会话已回收但账本在 → `session/resume` 后同上；其余 → 新会话重放。`session/resume` 失败不重试，直接重放。
11. **重放预算**：单条 prompt 112 KiB；更长的分块发，除最后一块外每块在 agy 接受后立即取消（Magpie 的做法）；总量不超过声明的上下文窗口，放不下的最早历史丢弃并明确告诉模型。重放不带思考。
12. **工具集中途变化不重建会话**：新会话公布当时的工具集，外加一个分发工具 `call_tool {name, arguments}`；之后新增的工具在下一条输入前插一段增量通知，经 `call_tool` 调用；移除的工具通知后拒绝。

**提示词**

13. **系统提示词放首条用户消息**，包在 `<external_system_instructions>` 里，`systemPrompt.append` 留空。设置项 `system_placement` 可改成 `append`。
14. **改写表默认开**。内置规则只收有出处的句子（调研第 5 节的表），系统块全量应用，用户轮次与历史只应用标了 `all` 的；主人可以在设置页追加规则。不做零宽字符混淆（已知无效）。
15. **斜杠命令消解默认开**：提示词里空白分隔的 `/<命令名>` 在 `/` 后插 U+2060，模型写出的工具参数里还原。命令名取 agy 的 `available_commands_update` 加内置默认表。

**体积、用量、并发**

16. **工具结果**：9,600 字节以内直接作为 MCP 结果；更大的（到 100 KiB）先作为 steering 的 `session/prompt` 送进本轮，再用一句引用放行 MCP 调用（Core 送图片的同一招）；再大的按头 70% 尾 30% 截并注明省略了多少。工具结果里的图片同样走 steering。
17. **工具 schema**：每个工具带 `_meta: {"antigravity/alwaysLoad": true}`；单个超过 1,350 字节时先裁嵌套说明、再裁工具说明，完整说明放进系统块的 `<tool_contracts>`；总量预算 18,000 token，放不下的排在后面的工具只经 `call_tool` 可达。实测 Gemini 系模型的工具说明本来就内联在系统提示词里，这条主要服务 Claude 系模型。
18. **用量逐步报**：优先读 agy 会话库的 `gen_metadata`（只读、解析任何一处不合预期就在本进程内永久关掉这条路），退路是 `usage_update.used` 当作本步的输入、回合末用 `session/prompt` 的 `usage` 补齐。费用一律 0。
19. **上下文窗口**：往 agy 的设置里写 `contextWindow: "512K"`，目录里声明 440,000，让 omp 的压缩先于 agy 自己的压缩触发。S0 确认可取值后调整。
20. **并发**：活着的会话上限 6（`antigravity.max_sessions`），空闲 5 分钟回收（关 worker，留账本）；满了先回收最久没用的空闲会话，全忙就排队 60 s，仍不行回 429 带 `Retry-After: 5`。父进程空闲 30 分钟重启一次（长驻进程会握着过期的内存令牌）。每台 orb 同时最多 4 个进行中的回合。
21. **响应头延迟到首个事件**：在 agy 给出第一个文本、思考、工具调用或错误之前不写任何字节。这样上游的 429、401、403 能以真正的 HTTP 状态码返回，omp 的重试与回退链按原样工作。已经开始流式之后的错误用 SSE 的 `{"error": …}` 块。

**凭据、沙箱、留存**

22. **凭据只在 agy 自己的目录里**（`<dir>/gemini/`）。Oryn 不读、不解析、不刷新令牌，不进密钥库，不进 orb。登录用 `agy acp --login`：网关起进程，从 stdout 取授权地址给设置页，主人在自己的浏览器里授权后把授权码贴回，网关写进 stdin。
23. **`agy` 的网络只有一个出口**：网关在回环上开一个监听，既是 MCP 桥（`/mcp/<租户>`），又是只放行名单主机的 CONNECT 代理；`agy` 的环境里 `HTTPS_PROXY` 指向它，Landlock 把 `agy` 的 TCP connect 限到这一个端口。隧道里是 agy 与 Google 的端到端 TLS，Oryn 只看得到主机名。
24. **`agy` 以专用系统账号运行**（`oryn-agy-<fnv32a>`，生成规则同协调宿主），`<dir>` 归它、`0700`，它读不到 `master.key` 与 `oryn.db`。orynd 不是 root 时换不了账号，此时必须能用 Landlock 限住文件访问，否则拒绝启用并说明原因。每个会话的 cwd 是 `<dir>/work/<键>/`，空目录。
25. **留存**：agy 的会话库与网关的账本都在 `<dir>` 下，明文。会话空闲 14 天清掉（`antigravity.session_ttl`）；orb 删除时立即清它名下的。登出时全清。
26. **`agy` 二进制**：设置页点「安装」时按 Google 的 manifest 下载到 `<dir>/bin/<版本>/agy` 并校验 SHA-512（做法照 Core 的 `antigravity-cli/binary.ts`）；`antigravity.agy_path` 可指向自备的。不自动更新（`AGY_CLI_DISABLE_AUTO_UPDATE=1`），不跑它的安装脚本。代码里记一个「验证过的版本区间」，区间外照常可用，设置页标「未验证」。最低 1.5.22。
27. **启用门槛**：设置页上主人勾选风险说明（引条款第 6 条原文）后才能启用；记录确认时间。没启用或没登录时 provider 不注入，目录里看不到它。
28. **不可信 orb、Runner、协调宿主**与其它模型一视同仁：能用，过同意。

## 方案

新代码都在 `internal/agy/` 下，分五个包；网关对外只有一个 `http.Handler` 和一个 `Service`。

### 1. `agy` 宿主：二进制、沙箱、账号、额度（S1）

`internal/agy/host`。

- **配置**（`internal/config/config.go`）：新增顶层块 `antigravity`：`dir`（空 = `<data_dir>/antigravity`）、`agy_path`、`user`、`max_sessions`（6）、`idle_timeout`（5m）、`hold_limit`（150s，校验 30s 到 170s）、`session_ttl`（336h）、`allow_hosts`（默认 `*.googleapis.com`、`*.google.com`、`antigravity.google`、`*.antigravity.google`）。照 `Sandbox` 块的写法加类型、`validate()`、`DefaultOrynd()` 里的默认、`Validate()` 里的汇总、`LoadOrynd` 里的绝对路径。不进 `opsconf`。
- **`orynd agy-exec`**（`cmd/orynd/main.go` 加分派，`host/exec_linux.go` 实现，照 `render.ExecMain`）：降权 → `RLIMIT_FSIZE` 1 GiB → 重设 `PDEATHSIG` → `no_new_privs` → 文件访问限制 → `sandbox.RestrictConnect(port)` → `execve(agy, …)`。文件访问限制是新加的 `sandbox.RestrictPaths(readWrite, readOnly, exec []string)`：只下 Landlock 文件规则，不装 seccomp；读写 `<dir>/gemini` 与 `<dir>/work`，只读 `agy` 所在目录、`/etc/ssl`、`/etc/resolv.conf`、`/etc/hosts`、`/etc/passwd`、`/usr/share/zoneinfo`、`/proc/self`。非 Linux 平台回 `sandbox.ErrUnsupported`，功能不可用。
- **环境变量从零构造**：`PATH=/usr/bin:/bin`、`LANG=C.UTF-8`、`HOME=<dir>/gemini/home`、`HTTPS_PROXY` / `HTTP_PROXY` = `http://127.0.0.1:<端口>`、`NO_PROXY=127.0.0.1`、`AGY_CLI_DISABLE_AUTO_UPDATE=1`，以及强制凭据落文件的三样（`SSH_TTY=oryn`、`AGY_ACP_FORCE_FILE_STORAGE=1`、`DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent`）。argv：`agy acp --process-per-session --disable-telemetry --gemini-dir <dir>/gemini --log-file <dir>/acp.log`。
- **预置**（`host/preflight.go`，照 dsh 的 `prepareHome`）：`settings.json`（`toolPermission: "request-review"`、`contextWindow`）、`config/projects/default-cli-project.json`、`cache/onboarding.json`，已有的字段保留。
- **出口**（`host/proxy.go`）：一个 `127.0.0.1:0` 监听。`CONNECT host:443` 只放行 `allow_hosts`，拨号复用 `egress` 的只连公网规则；被拒的主机名记日志并计数，供设置页的诊断显示。origin-form 或指向自身的 absolute-form `POST /mcp/…` 交给 MCP 桥。其余 404。
- **监督**（`host/supervisor.go`）：按需启动父进程，`initialize` 握手 60 s 超时；退出后指数退避重启（1 s 到 60 s）；空闲 30 分钟主动回收；用 `internal/childproc.Start` 启动（父进程死亡即被杀）。stderr 与 `acp.log` 的尾部留给诊断接口。
- **登录**（`host/login.go`）：同一沙箱里起 `agy acp --login --gemini-dir …`，从 stdout 匹配 `https://accounts\.google\.com/\S+`，10 分钟内等授权码；授权码写 stdin 加换行，等进程退出，随后用 `session/new` 探一次确认登录成功并取模型名单。同一时刻只允许一次登录。
- **额度**（`host/quota.go`）：`agy usage`，失败退 `agy -p /usage --output-format json`，45 s 超时，结果缓存 5 分钟；遇到额度类错误后异步刷新。解析成 `[{group, buckets: [{id, name, window, remainingFraction, resetTime, disabled}]}]`。
- **安装**（`host/binary.go`）：manifest 地址、平台键与校验方式照 Core 的 `binary.ts`；下载走 orynd 进程环境里的代理变量；120 s 无数据视为卡住。

### 2. ACP 客户端与 MCP 桥（S2）

- `internal/agy/acp`：换行分隔的 JSON-RPC 2.0（请求、响应、通知、对端发来的请求），单帧上限 32 MiB。方法：`initialize`、`session/new`、`session/resume`、`session/load`、`session/prompt`、`session/cancel`（通知）、`session/close`、`session/set_config_option`；处理对端的 `session/request_permission`，其余对端请求回 `-32601`。`session/update` 的类型只认 `agent_message_chunk`、`agent_thought_chunk`、`tool_call`、`tool_call_update`、`usage_update`、`config_option_update`、`available_commands_update`，其它忽略。
- `internal/agy/mcpbridge`：Streamable HTTP 的子集。路径 `/mcp/<tenantKey>`，`Authorization: Bearer <secret>`（常量时间比较），`tools/call` 的 `_meta["antigravity.google/conversation_id"]` 必须等于该租户绑定的 ACP 会话 id；Host 必须是回环；请求体上限 16 MiB。方法：`initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`，其余 `-32601`。`tools/call` 立刻回 SSE 响应头，每 10 s 发一条保活，挂到会话层给结果或取消。每次 `session/new` / `session/resume` 换一组 key 与 secret，会话关闭即作废。
- `cmd/fakeagy`：测试替身，按脚本文件扮演 `agy acp`（握手、建会话、流式文本与思考、经 HTTP MCP 调工具、并行调用、迟到取消、各类 `⚠` 通知、`--login` 的地址与授权码、`usage` 的 JSON、写一个带 `gen_metadata` 的会话库）。在各包的 `TestMain` 里现编译。

### 3. 会话：对账、挂起、重放（S3、S4）

`internal/agy/conv`，纯逻辑与状态机分开。

- **键**：`sha256(orbID ␟ x-oryn-agy-session)`；没有这个头的请求（非 omp 客户端）按 `sha256(orbID ␟ system ␟ 首条 user)` 取键。同一个键上的请求串行。
- **状态**：`idle`（没有进行中的回合）、`running`（正在向某次 HTTP 响应输出）、`parked`（有挂起的工具调用）、`detached`（挂起超时已取消本轮，等迟到结果）、`closed`（worker 已回收，账本在盘上）。
- **`planTurn`**（纯函数，照 Core 的 `reconcile.ts`）输入账本与请求消息，输出：
  - `continue`：账本是前缀。尾部是纯输入 → `session/prompt`；状态是 `parked` 且尾部以覆盖全部挂起调用的工具结果开头 → 先 steer（图片、大文本、结果之后的用户消息），等旧的 prompt 落定（5 s），再逐个放行 MCP 调用，同一个回合继续输出；状态是 `detached` → 迟到结果文案 + 结果 + 尾部输入，另起一轮。
  - `rebuild`：其余全部，包括只覆盖了一部分挂起调用的情况。取消并关闭旧会话、删它的会话库，新建会话重放。
- **一次响应何时结束**：归并窗口到期（发 `tool_calls`，`finish_reason: "tool_calls"`，回合保持挂起）；`session/prompt` 返回（`end_turn` → `stop`，`max_tokens` → `length`，`refusal` → `content_filter`）；出错。
- **`tool_choice`**：`"none"` 时模型若仍调工具，MCP 桥直接回一条错误结果（「本次请求不允许调用工具，直接回答」），回合继续；`"required"` 与指定函数只能在输入末尾加一句要求，尽力而为。
- **模型与档位**：`reasoning_effort` 映射到 `thought_level`；agy 只广播带档位后缀的模型值时用 `<id>-<档位>`（Core 的 `agyModelValue`）。同一会话里换模型不重建，发 `session/set_config_option`。
- **重放的文本格式**照 Core 的 `transcript.md` 与标签（`<user>`、`<assistant>`、`<tool_call id name>`、`<tool_result id name error>`，收尾 `</conversation-checkpoint>`）；迟到结果、图片引用两段文案照 Core 的 `late-tool-result.md`、`tool-result-image-reference.md`。
- **首条 prompt 的布局**：`<external_system_instructions>`（桥接前言 + 改写后的系统提示词 + `<tool_contracts>`）→ 历史重放 → 本次输入。桥接前言三句：宿主拥有对话与工具；说明里叫 `X` 的工具就是 `mcp_oryn_X`，不在直接声明里的经 `mcp_oryn_call_tool` 调用；看到历史重放块就从最新输入接着做，不重复已完成的调用。
- **账本落盘**：`<dir>/ledgers/<键>.jsonl`，每条消息追加一行，重建时重写；头一行记 orb id、ACP 会话 id、模型、挂起中的调用。orynd 重启后进行中的回合丢失，状态按 `detached` 或 `closed` 恢复。
- **一次性请求**：没有工具、消息不超过两条的请求（标题之类）答完立即关会话、删会话库、不留账本。
- **`internal/agy/conv/cloak.go`**：规则 `{id, pattern, replacement, scope}`，Go 正则，忽略大小写，词间空白宽松。内置规则与出处逐条写在代码注释里。`slash.go`：消解与还原，空白集合照 Go 的 `unicode.IsSpace`。
- **`internal/agy/conv/bound.go`**：结果收敛与 schema 压缩（算法照 dsh 的 `boundHeadTail`、`compactBridgeTool`），不切断 UTF-8 码点。

### 4. OpenAI 兼容端点（S4）

`internal/agy/gateway.go`，一个 `http.Handler`，由 egress 在去掉 `/llm/antigravity` 前缀、放好调用方身份后调用。

- `POST /v1/chat/completions`：只支持 `stream: true`；请求体上限 32 MiB；忽略 `max_completion_tokens`、采样参数、`stop`。SSE 块：思考走 `delta.reasoning_content`，文本走 `delta.content`，工具调用每个一块（`index`、`id` 形如 `call_<ULID>`、`function.name`、完整的 `arguments`），然后 `finish_reason`，然后只含 `usage` 的块，最后 `[DONE]`。`usage`：`prompt_tokens` = 未缓存输入 + 缓存读 + 缓存写，`prompt_tokens_details.cached_tokens`、`cache_write_tokens`，`completion_tokens`，`completion_tokens_details.reasoning_tokens`。
- `GET /v1/models`：当前名单。其余 GET 回 404 JSON（omp 的另外 5 个探测路径）。
- **agy 的通知行不进正文**（照 dsh 的 `classifyAgentNotice` 与 Core 的正则）：`⚠ API error (attempt N)` 丢弃；行尾可能是通知的前缀先扣住；回合只以一行 `⚠ …` 结束时按下表转成错误。
- **错误映射**（正文都是 `{"error": {"message", "type", "code"}}`，文案指向「设置 → Antigravity」）：

| 情形 | 判据 | HTTP | `code` | omp 的反应 |
|---|---|---|---|---|
| 没启用、没登录、登录过期 | 账号状态不是 `ok`；ACP `-32000`；`UNAUTHENTICATED`、`Authentication expired` | 401 | `antigravity_login_required` | 认证失败，不重试，走回退链 |
| 要求验证 | `VALIDATION_REQUIRED`、`Verification Required` | 403 | `antigravity_verification_required` | 同上；账号状态置 `verification`，链接存下来给设置页 |
| 账号被停用 | `TOS_VIOLATION`、`disabled in this account for violation of Terms of Service` | 403 | `antigravity_suspended` | 同上；账号状态置 `suspended`，**之后不再起任何会话**，直到主人重新登录 |
| 额度用完 | `quota reached` + `Resets in …` | 429，`Retry-After` 取重置时间 | `insufficient_quota` | 用量上限，走回退链 |
| 裸 `RESOURCE_EXHAUSTED` | 没有额度细节 | 429，不带 `Retry-After` | `rate_limit_exceeded` | 瞬时，短等重试 |
| 提示词被拒 | 同一会话的首次生成连续两次裸 `RESOURCE_EXHAUSTED`，且刚刷新的额度有余量 | 400 | `antigravity_prompt_rejected` | 不重试，走回退链；设置页诊断记一条 |
| 上游忙 | `high traffic` | 503，`Retry-After: 60` | `overloaded` | 瞬时 |
| 网络、进程崩溃、ACP 断开 | — | 502 | `upstream_unavailable` | 瞬时 |
| 并发满 | 排队超时 | 429，`Retry-After: 5` | `concurrent_limit` | 短等重试 |
| 放不下 | 本次输入超过重放预算；agy 报输入过大 | 400 | `context_length_exceeded` | 压缩后重试 |

### 5. 接入：出站、渲染、目录、同意（S5）

- **`internal/egress/egress.go`**：`Route` 加 `Builtin string`（非空时没有 `Origin`，不转发）；常量 `BuiltinAntigravity = "antigravity"`。`Resolver` 加 `AntigravityLookup { Antigravity() http.Handler }` 与零实现 `NoAntigravity`。`resolve` 的 `case "llm"` 遇到 `rt.Builtin` 时用 `aiconsent.ModelRecipient("antigravity", agy.RecipientHost)`（`RecipientHost = "antigravity.google"`）查同意，返回带 `builtin` 标记的 target；`ServeHTTP` 见到它就照 `serveMemory` 的样子去前缀、删 `Authorization` 与 `Cookie`、把 `agy.Caller{OrbID, Runner, Untrusted}` 放进 ctx、交给 `h.R.Antigravity()`；后者为 nil 回 404。占位符替换与响应脱敏不适用于这条路由（没有密钥）。
- **`internal/agentcfg/agentcfg.go`**：`RenderOptions` 加 `Builtins []BuiltinProvider{Key string; Node map[string]any; Route egress.Route}`。`RenderWith` 在 `Builtins` 非空而 `files` 里没有 `models.yml` 时先放一个空文档进去；`renderModels` 处理完主人的 provider 后追加内置的（同名跳过并 Warning），`baseUrl` 写成 `http://<egressAddr>/llm/<Key>/v1`，`out.Routes[Key] = Route`。
- **六处调用点**都改成传 `Builtins`：`orbs.DefaultSetup`、`modelcat.Config`、`sample.Config` 各加一个 `Builtins func() []agentcfg.BuiltinProvider` 字段，`relayroute.New` 加同样的参数，`internal/server/server.go` 里统一接到 `s.Antigravity.Builtins`（没启用或没登录时返回 nil）。`orbs` 的 `egressResolver`、`sample` 与 `relayroute` 的 resolver 实现 `Antigravity()` 返回网关；`modelcat` 的嵌入 `NoAntigravity`（目录是静态名单，探测 GET 得到 404 即可）。
- **注入的 provider**：

  ```yaml
  antigravity:
    baseUrl: http://127.0.0.1:7811/llm/antigravity/v1
    api: openai-completions
    auth: none
    compat:
      sessionHeader: x-oryn-agy-session
      thinkingFormat: openai
      supportsUsageInStreaming: true
      supportsStore: false
      supportsDeveloperRole: false
      supportsToolChoice: true
    models:            # 来自登录后探到的名单，逐个查元数据表
      - id: gemini-4-carbon
        name: Gemini 4 Carbon
        reasoning: true
        thinking: { mode: effort, efforts: [low, medium, high], defaultLevel: medium }
        input: [text, image]
        contextWindow: 440000
        maxTokens: 65536
        cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }
  ```

  名单取 `session/new` 返回的 `configOptions` 里 `model` 的可选值与 `thought_level` 的可选值；元数据表（显示名、档位、默认档、输出上限）照 Core 的 `antigravity-cli.kdl`，表外的模型给保守默认（档位取 agy 报的，窗口 200,000）。名单存库，登录成功、父进程每次重启后的第一次 `session/new`、设置页点刷新时更新；变了就触发下发。
- **状态变化的传播**：启用、停用、登录、登出、名单变化时调 `s.Orbs.ScheduleOmpApply("")`（全局层），既有流程会把新的 `models.yml` 发到就绪的 orb、刷新它们的出站路由，并按「需要重启 agent」提示。
- **同意**：`deriveAIRecipients` 在 Antigravity 启用时加一项 `model:antigravity@antigravity.google`，用途 chat；`providerLabels` 与 `web/src/lib/model-picker.ts` 的 `PROVIDER_LABELS` 各加 `antigravity: "Antigravity"`。没同意时 egress 既有的 403 生效。
- **`internal/server/server.go`**：`s.Antigravity = agy.New(…)` 在 `s.Orbs` 之后构造（它要调 `ScheduleOmpApply`）；`setup`（`:269`）、`relayroute.New`（`:583`）、`sample.New`（`:492`）、`modelcat.New`（`:846`）里的 `Builtins` 都用闭包晚绑定，写法同 `setup.BotSkills`（`:279`）；`s.Orbs.SetAntigravity(…)`；`s.API.Antigravity = &api.AntigravityDeps{…}`；关停时先停网关再关库。`orbs.Service.closeEgress`（`internal/orbs/egress.go:661`，orb 删除与 Runner 断开时调用）的三个调用点里，只在 orb 删除的那两处（`service.go:1678`、`:1994`）通知网关清掉该 orb 名下的会话，实现时先确认这两处的语义。

### 6. 存储与 API（S6）

- **迁移 `0116_antigravity.sql`** 与 `internal/store/queries/antigravity.sql`：

  ```sql
  CREATE TABLE antigravity_settings (
      id               INTEGER PRIMARY KEY CHECK (id = 1),
      enabled          INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0,1)),
      risk_ack_at      INTEGER,                       -- 主人确认条款风险的时刻
      cloak            INTEGER NOT NULL DEFAULT 1 CHECK (cloak IN (0,1)),
      system_placement TEXT NOT NULL DEFAULT 'user' CHECK (system_placement IN ('user','append')),
      cloak_rules      TEXT NOT NULL DEFAULT '[]',    -- 主人追加的改写规则（JSON 数组）
      account_state    TEXT NOT NULL DEFAULT 'signed_out'
                       CHECK (account_state IN ('signed_out','ok','reauth','verification','suspended')),
      account_email    TEXT,
      account_detail   TEXT,                          -- 验证链接或停用原文
      roster           TEXT NOT NULL DEFAULT '[]',    -- 模型名单（JSON）
      roster_at        INTEGER,
      agy_version      TEXT,
      updated_at       INTEGER NOT NULL
  );
  ```

  额度只放内存。`store_test` 的表清单补上新表。
- **OpenAPI**（`schema/openapi.yaml`，tag `settings`）与 `internal/api/antigravity.go`，依赖 `AntigravityDeps`（`internal/api/area.go`），为 nil 时回 501：

  | 方法与路径 | operationId | 说明 | 助手策略 |
  |---|---|---|---|
  | `GET /api/v1/antigravity` | `getAntigravity` | 状态：是否可用及原因、二进制（版本、是否验证过）、账号状态、名单、额度、设置、活着的会话数、沙箱报告、最近的诊断 | read |
  | `PUT /api/v1/antigravity/settings` | `putAntigravitySettings` | 启用、风险确认、改写开关、放置方式、追加规则。没确认风险时启用回 409 `risk_ack_required` | deny（要主人本人） |
  | `POST /api/v1/antigravity/binary` | `installAntigravityBinary` | 安装或更新，返回作业；进度经状态接口 | confirm |
  | `POST /api/v1/antigravity/login` | `beginAntigravityLogin` | 返回 `{loginId, url, expiresAt}`；已有进行中的回 409 `login_busy` | deny（凭据） |
  | `POST /api/v1/antigravity/login/{id}/code` | `finishAntigravityLogin` | 提交授权码；成功后返回最新状态 | deny（凭据） |
  | `DELETE /api/v1/antigravity/login/{id}` | `cancelAntigravityLogin` | 取消 | deny |
  | `DELETE /api/v1/antigravity/account` | `signOutAntigravity` | 登出：关全部会话，删凭据、会话库、账本 | confirm |
  | `POST /api/v1/antigravity/quota/refresh` | `refreshAntigravityQuota` | 立即查一次额度 | write |

  `internal/coord/apipolicy.go` 逐个登记，`apipolicy_test.go:99` 的计数改成 `opRead: 164, opWrite: 94, opConfirm: 75, opDeny: 212`。授权码不进日志，不进任何响应。

### 7. Web（S7）

- 新分区 `antigravity`，放在 `agent` 组 `agent-models` 之后（`registry.ts`、`SettingsPage.tsx` 的 `VIEWS`），页面 `web/src/pages/settings/AntigravitySettings.tsx`，查询 `web/src/api/antigravity-queries.ts`，mock `web/src/mock/antigravity.ts`，文案进 `zh-CN.json` 与 `en.json` 的 `settings.antigravity`。写法照 `McpOAuthSettings.tsx`。
- 页面自上而下：风险说明与确认（引条款原文，说明可能被停用 Antigravity 访问）→ 运行环境（`agy` 版本、安装或更新、沙箱状态、不可用原因）→ 账号（状态、登录、登出；登录对话框显示授权地址并收授权码）→ 额度（每个桶一条进度与重置时间）→ 模型名单 → 选项（改写开关、放置方式、追加规则）→ 诊断（被拒的出站主机、最近一次被拒的提示词时间、日志尾部）。
- 账号状态是 `reauth`、`verification`、`suspended` 时，页面顶部用警示条说明该做什么；`verification` 给出 Google 的验证链接。
- 登录、启用、登出、名单变化后失效模型目录查询与同意查询。模型选择器里它是一个普通的 provider 组，不另做样式。

### 8. 文档（S9）

`docs/protocol.md` 加「M50：Antigravity 订阅模型供应商」一章（端点、状态机、错误映射、存储布局）；`docs/features.md`、`README.md` 各加一段；`docs/deploy.md` 加 `antigravity` 配置块、`<data_dir>/antigravity/` 的内容与备份注意（里面有登录凭据和对话内容）、沙箱要求。`internal/coord/userdocs/` 由文档站仓库生成，不在这里手改，另开文档站的活。

## 全功能对照表（验收口径）

| 原生 API provider 有的 | 这里怎么做到 | 怎么验 |
|---|---|---|
| 出现在模型目录，任意角色可选 | 渲染时注入 provider | `modelcat` 测试；设置页模型选择器 |
| 思考档位 | `reasoning_effort` → `thought_level` | 网关测试断言 `set_config_option` |
| 流式文本与思考 | `agent_message_chunk` / `agent_thought_chunk` → SSE | 网关测试；真机 |
| 工具调用，含并行 | MCP 挂起 + 250 ms 归并 | 替身脚本：单个、并行、响应结束后迟到的 |
| 图片输入；工具结果里的图片 | prompt 的 image 块；steering | 替身断言块顺序；真机 P5 |
| 大的工具结果 | 分三档（直接、steering、截断） | `bound` 单测；真机 P5 |
| 长时工具、等人回答 | 150 s 脱钩，结果到了另起一轮 | 替身用缩短的上限 |
| 子代理、标题、摘要等辅助请求 | 各自的会话键；一次性请求即用即关 | 替身并发；真机 |
| 压缩 | 压缩请求续在主会话上答；之后历史变了走重放 | `planTurn` 单测；真机 |
| 用户打断 | `session/cancel`，会话作废 | 替身：断开连接后下一次请求走重放 |
| 用量进统计 | 每步 `usage` 块 | 网关测试；统计页 |
| 失败回退、限流退避 | HTTP 状态与 `Retry-After` 按 Core 的分类规则给 | 错误映射表逐行测试 |
| AI 数据同意 | egress 既有卡点 | `egress` 测试：没同意 403 |
| Runner、协调宿主、不可信 orb、`sample`、记忆判断 | 同一个 Handler | `orbs`、`sample`、`relayroute` 测试 |
| 凭据不进 orb | 凭据只在控制面 `<dir>/gemini` | `TestE2EM50` 断言下发的文件与环境里没有 |
| 控制面重启后接着聊 | 账本落盘 + `session/resume`，不行就重放 | 替身：重启网关后续接 |

做不到的三样写在非目标里：单次输出上限、采样参数、Google 侧的原生搜索。

## 步骤

| 步 | 内容 | 依赖 | 验收 |
|---|---|---|---|
| S0 | 真机探针（见下）与文档入库 | 主人登录 | 探针报告写进执行记录；据此改默认 |
| S1 | `agy` 宿主：配置、`agy-exec`、`RestrictPaths`、出口、监督、登录、额度、安装 | — | `go test ./internal/agy/host/ ./internal/sandbox/ ./internal/config/` |
| S2 | ACP 客户端、MCP 桥、`cmd/fakeagy` | — | `go test ./internal/agy/acp/ ./internal/agy/mcpbridge/` |
| S3 | `conv` 的纯逻辑：`planTurn`、重放、改写、消解、收敛、schema 压缩 | — | `go test ./internal/agy/conv/` |
| S4 | 会话状态机与 OpenAI 端点 | S2、S3 | `go test ./internal/agy/`（对替身跑全功能对照表） |
| S5 | 接入：egress、agentcfg、六处调用点、同意、`server.go` | S4 的接口 | `go test ./internal/egress/ ./internal/agentcfg/ ./internal/orbs/ ./internal/modelcat/ ./internal/artifacts/sample/ ./internal/memory/relayroute/ ./internal/api/ -run 'Builtin\|Antigravity\|Consent'` |
| S6 | 迁移、OpenAPI、API、助手策略 | S1 | `make gen && make check-gen && make lint-spec`；`go test ./internal/api/ ./internal/coord/ ./internal/store/ -run 'Antigravity\|APIPolicy\|APISpec'` |
| S7 | Web 设置页 | S6 | `cd web && bun run check && bun run test`；1280 与 390 两个宽度截图 |
| S8 | `TestE2EM50`：orynd + 替身 `agy` + 按抓到的线上形状发请求的客户端 | S4、S5、S6 | `go test ./internal/server/ -run TestE2EM50` |
| S9 | 文档 | 全部 | 链接核对；`go test ./internal/coord -run TestDocsSkillFiles` |
| S10 | 真机验收：真 orb、真 omp、真账号，照对照表走一遍 | 全部、主人登录 | 逐行结果写进执行记录 |

S1、S2、S3 互不依赖，并行开工；S6 与 S4 并行；S5 在 S4 的接口定下后开工。同时在跑的子代理不超过 5 个。推送前跑完整校验：`make check-gen && go vet ./... && go test ./... && (cd web && bun run check && bun run test && bun run build)`。

**S0 真机探针**。写成 `internal/agy/live` 下带构建标签的测试，`ORYN_AGY_LIVE=1 go test -tags agylive ./internal/agy/live -v` 运行，输出一份报告。每条验不过时的退路：

| 探针 | 要确认的 | 验不过时 |
|---|---|---|
| P1 | 三个环境变量下 `agy acp --login` 把凭据写成文件；授权码走 stdin 可行 | 逐个试；都不行就在沙箱里给一个私有的 `XDG_RUNTIME_DIR` 与文件型 keyring |
| P2 | `agy` 与它的 worker 遵守 `HTTPS_PROXY`；实际连哪些主机 | `RestrictConnect` 扩成放行 443 与桥端口两个，放弃主机名单 |
| P3 | `_meta.antigravity.disabledTools` 的取值形状；关掉后模型确实只看得到 MCP 工具 | 改用自定义 agent（`tools: []`），设置页写明约 4 倍额度，要主人再确认 |
| P4 | HTTP MCP：`mcpServers` 的形状、60 s 响应头、180 s 上限、`alwaysLoad`、并行调用是否并发到达 | 并发不到达就把归并窗口设 0；`alwaysLoad` 无效就只靠 1,350 字节压缩 |
| P5 | MCP 结果的截断字节数；大文本与图片经 steering 送达后模型看得到 | 大文本改成分页工具 `mcp_oryn_more {id}`，由网关自己应答 |
| P6 | 单条 prompt 的上限；「发出后立即取消」的分块在历史里留得住 | 只发一条，按最新优先装到上限，丢弃的明确告知 |
| P7 | 用 Oryn 真实的系统提示词（含 `## functions` 块）分别按 `user` 与 `append` 放置，记下被拒的句子，补进改写表 | `## functions` 块在 `user` 放置下仍被拒：在 Core fork 里加一个按 provider 关内联工具描述的 compat 键（另开 Core 的活） |
| P8 | `session/resume` 能接上被回收的会话、被杀掉的进程留下的会话 | 只对正常回收的会话 resume，其余重放 |
| P9 | 取消后用迟到结果另起一轮，模型接得上 | 脱钩后的结果走重放 |
| P10 | `session/prompt` 的 `usage` 字段、`usage_update`；`gen_metadata` 的表结构与字段号 | 只用协议里的两样 |
| P11 | `agy usage` 的输出 JSON | 用 `agy -p /usage --output-format json` |
| P12 | 如实的 `clientInfo` 拿到的模型名单与档位；`contextWindow` 设置的可取值；agy 自己在多少 token 压缩 | 按实际调整声明的窗口 |
| P13 | `agy` 在专用账号 + `RestrictPaths` + 单端口下跑得起来，要补哪些只读路径 | 补路径；实在不行去掉 `RestrictPaths`，只在 root（能换账号）下允许启用 |

S0 不阻塞 S1 到 S8：它们对替身开发。S0 的结果只改默认值与替身脚本，不改结构。

## 非目标

- 多账号、账号池、轮换；多用户共享额度。
- 冒充 `clientInfo`、改 `agy` 二进制、直连 Cloud Code、读取或自行刷新 OAuth 令牌、`--dangerously-skip-permissions`、零宽字符混淆。
- native 模式（让 agy 用自己的工具跑整轮）。
- 单次输出上限（`max_tokens`）、采样参数、`stop`、非流式响应：ACP 没有对应的开关。
- Antigravity 的原生能力：联网搜索、它自己的子代理与技能。
- 把凭据做成可跨控制面迁移的密钥库条目；`<dir>` 下文件的静态加密（`master.key` 就在同一块盘上）。
- 自动二分定位被拒的句子：会用被拒的请求反复打上游。
- 文档站用户文档（另开）。

## 风险

- **账号被停用**。条款第 6 条 (b) 与两次员工答复都指向不允许；改写提示词以避开拒绝，在被认定违规时只会更不利。后果按条款是停用 Antigravity 访问、可申诉一次，不波及 Google 账号。计划能做的只有：启用前让主人确认、停用时立即熔断并告知、不叠加别的越线做法。**建议不要用承受不起损失的账号。**
- **上游行为没有契约**。`_meta` 扩展、截断字节数、通知文案、会话库格式都可能随 `agy` 升级静默变化。对策：不自动更新；记验证过的版本区间；每条优化都有退回重放的路；`gen_metadata` 解析一有异常就关掉。
- **假 429 是移动靶**。Google 的过滤规则在变，改写表会过时。对策：表可在设置页追加；「提示词被拒」单独成一类错误并走回退链，不让它无限重试。
- **内存**。每个活着的会话是一个 `agy` worker，上游报告每个 250 到 400 MB。默认 6 个就是 1.5 到 2.4 GB。对策：上限、空闲回收、一次性请求即用即关；部署文档写明。
- **额度消耗**。每次重放都把历史重读一遍；压缩、打断、重启之后各有一次。频繁打断的用法会明显更费。
- **控制面磁盘上多了一份对话内容与一份登录凭据**，明文，在专用账号的 `0700` 目录里。备份 `data_dir` 的人要知道。
- **`agy` 是 agent**。原生工具万一没关住，它会在控制面主机上读写文件、发请求。对策是四层：`disabledTools`、权限请求一律拒、绊线、沙箱（专用账号 + 文件白名单 + 单端口出口）。任何一层在本机不满足都如实显示在设置页。
- **上游 Core 可能删掉 `antigravity-acp`**：不影响，本方案只用 `openai-completions`。
- **omp 的线上形状变化**（会话头、`arguments` 重新序列化的方式）会让对账更常失败，表现为更多重放，不会出错。`TestE2EM50` 的请求夹具来自钉住的 Core，升级 Core 时重抓。

## 需要主人协助或再拍板的

1. **S0 与 S10 要主人用自己的 Antigravity 账号在控制面上登录一次**。在这之前只能对替身开发。
2. **第三方模型**：如实的 `clientInfo` 很可能只有 Gemini。要 Claude 与 GPT-OSS 就得把 `clientInfo.name` 报成白名单里的编辑器名，这是冒充，默认不做。
3. **P3 验不过时是否接受自定义 agent 的 4 倍额度**。
4. **`max_sessions` 默认 6 是否合适**，取决于控制面主机的内存。

## 执行记录

2026-12-07，同日落地（S0 的真机部分与 S10 待主人登录后进行）。

**已做**

| 步 | 结果 |
|---|---|
| S0 | 调研与计划入库；真机探针 `internal/agy/live`（`agylive` 标签，P1–P13，报告写到 `<dir>/probe-report.md`），只用 `cmd/fakeagy` 自检跑通过，**没有对真 agy 跑过** |
| S1 | `internal/agy/host`、`config.Antigravity`、`sandbox.RestrictPaths`、`orynd agy-exec`、`egress.DialPublic` |
| S2 | `internal/agy/acp`、`internal/agy/mcpbridge`、`cmd/fakeagy` |
| S3 | `internal/agy/conv` |
| S4 | `internal/agy`（Service、引擎、会话、OpenAI 端点）；之后按一轮代码审查（20 条，并发、熔断、配额、清理）修订 |
| S5 | egress 内置路由、agentcfg 注入、六处渲染调用点、同意推导、`server.go` 接线 |
| S6、S7 | 迁移 `0117`（计划写的 0116 已被同期合入的 `0116_github_seen` 占用）、8 个接口、助手策略、设置 → Antigravity |
| S8 | `TestE2EM50`：真 orynd + 沙箱里的替身 agy + 一台工作 orb，经 orb 出站代理走完启用、登录、注入、同意、文本与工具往返、登出 |
| S9 | protocol / deploy / features / README |

**与计划不同的地方**

- `egress.AntigravityLookup` 是可选接口（同 `MCPGate`），没有并进 `Resolver`；调用方身份是 `egress.LLMCaller`（放在 egress，避免 egress → agy → host → egress 成环）。
- `agentcfg.BuiltinProvider` 只有 `Key` 与 `Node`，路由由渲染生成；记忆中转用 `Router.SetAntigravity`，没有改 `relayroute.New` 的签名。
- 网关支持 `stream: false`（缓冲成一个 `chat.completion`），供记忆中转等非 omp 客户端；计划原列为非目标。
- 回合出错、客户端断开、绊线都作废会话（删会话库与账本，下次重放）；排队超时除外。
- root 部署时额外检查 `antigravity.dir` 的各级父目录对专用账号可进入，不可达时设置页报不可用。
- 停用（关掉「启用」）只撤掉注入，不删会话与账本；登出与账号被停用才全删。
- 账号状态只由结构化上游错误或「整步只有一行 ⚠ 通知」改写；停用另需独立确认（额度查询与一次 `session/new` 探测都指向停用），确认不了只让本次请求失败。账号状态带代次，登出或确认停用会作废进行中的登录（409 `login_superseded`）。
- 每台 orb 4 个的上限按回合计，挂起等工具结果的回合也占名额。

**校验**：`go vet ./...`、`make check-gen`、`go test ./...`（失败的只有 `internal/orbdrt`、`internal/providerrt`、`internal/syncclient` 里与本里程碑无关、在 `350a7ad7` 上同样失败的用例）、`cd web && bun run check && bun run test && bun run build`；设置页在 1280 与 390 宽度下截图检查。

**待办**：主人在控制面安装 agy 并登录后跑 S0 探针，按报告调整默认值（`disabledTools` 形状、MCP 工具调用的命名与绊线判据、截断字节数、`contextWindow`、验证过的版本区间、沙箱只读路径），再做 S10 真机验收。
