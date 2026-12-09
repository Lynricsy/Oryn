# 调研报告：Antigravity ACP 的各家接法与 Oryn 的落点

> 调研日期：2026-12-07。来源标注：**[官方]** = https://antigravity.google/docs/ide/extensions/acp/ 、https://antigravity.google/terms/ 、https://antigravity.google/docs/faq/ ；**[论坛]** = discuss.ai.google.dev 上 Google 员工的答复；**[dsh]** = `lili-luo/dsh-plugin-bundle@main` 的 `dsh-llm-antigravity-acp/src/`；**[Core]** = `Lynricsy/oryn-core@oryn-v19.4.3-8` 的 `packages/ai/src/providers/antigravity-cli*`（即 omp 19.4.3 内置实现）；**[omp 上游]** = `can1357/oh-my-pi` 的 issue / PR；**[Magpie]** = https://github.com/magpie-community/plugins/tree/main/packages/agy-cli ；**[实测]** = 本次在 orb 里用钉住的 omp 19.4.3 对桩端点抓到的请求；**[Oryn]** = 本仓库；**[推断]** = 本报告的判断。四份只读调研（dsh 源码、Core 与上游 issue、其它实现、Oryn 落点）各追问一到两轮。**没有一条结论来自真实的 `agy` 运行**：orb 里没有 `agy`，也没有账号，凡涉及 agy 行为的都是别人的源码、注释或 issue 里的说法，实施前要过真机探针（见 [`plan-m50.md`](../plan-m50.md) 的 S0）。

## 1. 结论先行

- **`agy acp` 是有状态的 agent 回合协议，不是模型 API**。一次 `session/prompt` 跑完整个回合，工具在回合内经 MCP 调用，历史存在 agy 自己的会话里。要让它在别的 harness 里「像模型供应商」，所有 bridge 实现都在做同一件事：把 agy 的原生工具关掉，把宿主的工具经 MCP 暴露给它，**在 MCP `tools/call` 处把回合挂起**，等宿主跑完工具再放行。各家的差别在挂起怎么续、会话怎么对账、超限怎么办。
- **各家最值得借鉴的各一条**：dsh 的「每会话路径 + Bearer + 会话 id 三重校验的 HTTP MCP 桥」与「工具集中途变化用分发工具 + 增量通知」；Core 的「账本对账 → resume / restore / 重放三级」「迟到结果另起一轮」「图片先 steer 再放行 MCP」；Magpie 的「系统提示词放首条用户消息」「斜杠命令消解」「`alwaysLoad`」「不用自定义 agent（4 倍额度）」「分块重放」；Hermes 插件的「`disabledTools` 关原生工具 + 原生工具绊线」；patlux 的「空闲回收避免陈旧令牌」。
- **不该照搬的**：把 OAuth 授权导出到自己的库里并用 agy 的 client secret 自行刷新（Core）；冒充 `clientInfo`、手写 `<identity>`、改二进制、直连 Cloud Code（dsh）；多账号轮换（dsh、Magpie）；`--dangerously-skip-permissions`（Core、Magpie 可选）。
- **Oryn 不能直接用 Core 内置的 `antigravity-cli`**：它的凭据在 orb 内的 `agent.db` 里（Oryn 的凭据一律不进 orb，`oryn config push` 也排除 `*.db`）；上游 2026-11-27 宣布退役这条集成；19.4.3 里的假 429（#19388）与空闲进程泄漏（#21757）都没修；每个 orb 镜像要多装 221 MB 的 `agy` 和 `nc`；Runner、协调宿主、artifact `sample`、记忆判断都用不上。
- **Oryn 的落点 [推断]**：在控制面做一个进程内网关，把 `agy acp` 包成 OpenAI Chat Completions 端点，挂在既有的 `/llm/<路由>` 出站路径下。orb 里的 omp 把它当普通自定义 provider，模型目录、角色、思考档位、回退链、AI 数据同意都走现成的管线；凭据和 `agy` 进程只在控制面。
- **合规是真实风险，不是技术问题**：现行条款第 6 条 (b) 禁止把 harness 当作「外部 agent loop 的 raw model proxy」，bridge 模式正落在这句话上；Google 员工两次对同类实现答复「不允许」，改版后没有新表态。主人已知情并决定继续（见第 7 节）。

## 2. 协议与条款的事实

### 2.1 `agy acp` [官方]

- ACP v1，stdio JSON-RPC。flags：`--add-dir`、`--agent`、`--sandbox`、`--dangerously-skip-permissions`、`--process-per-session`（每会话一个 worker，「Required for HTTP MCP servers that your editor configures」）、`--ide-mcp-port`、`--login`（终端粘贴授权码后退出，「Works over SSH」）、`--log-file`、`--disable-telemetry`。
- 认证方法 id：`oauth-personal`、`oauth-business`、`gemini-api-key`、`agent-platform`、`terminal-login`。没有凭据时报 `Authentication required`，code `-32000`。
- 会话：load / resume / list / close。「Resuming a session reopens the conversation without replaying its history.」回合进行中再发 `session/prompt` 是 steering。会话选项两项：`model`、`thought_level`。
- 第三方模型（Claude、GPT-OSS）只下发给 `clientInfo.name` 在白名单里的客户端（JetBrains、Android Studio、Zed、Xcode）；其余客户端只有 Gemini（`google-antigravity/antigravity-cli#1318`；员工答复「Third-party ACP clients only get the Gemini models」）。

### 2.2 非官方但多方印证的扩展 [dsh] [Core] [Magpie] [Hermes 插件]

| 项 | 内容 | 证据强度 |
|---|---|---|
| `_meta.antigravity.systemPrompt.append` | `session/new` / `session/load` 追加系统提示词 | dsh、Core 都在用 |
| `_meta.antigravity.disabledTools` | `session/new` 关掉全部原生工具 | 只有 Hermes 插件（agy 1.5.2 实测的注释） |
| MCP 工具 `_meta: {"antigravity/alwaysLoad": true}` | 不带时较大的工具被改成按需加载，模型用不到 | 只有 Magpie README |
| 自定义 agent（`tools: []`、`excludeDefaultComponents: true`、`mainAgent: true`） | 关原生工具的另一条路；agy 1.5.17 起按约 4 倍计额度 | dsh、Core 在用；4 倍来自 Magpie（agy 仓库 #1890） |
| 单次 MCP 调用上限 180 s；HTTP MCP 60 s 内要见到响应头 | 挂起要有超时与保活 | dsh、Core 的常量一致 |
| MCP 结果约 10,240 字节处截中段；结果里的图片被转存成 `.webp` 文件引用 | 大结果与图片要另走通道 | dsh（字节数）、omp 上游 #19358（图片，已合并） |
| 单条 prompt 约 128 KiB 截断 | 长重放要分块 | Magpie（128 KiB）与 dsh（192,000 字节）数字不一致 |
| 提示词里空白分隔的 `/plan`、`/goal`、`/learn` 等被当作命令 | 要消解 | 只有 Magpie |
| 用量：`session/prompt` 结果的 `usage`、`usage_update.used`；逐步用量在会话库的 `gen_metadata`（protobuf） | 逐步用量没有协议级来源 | Core 用前者，dsh 读后者 |
| 额度：`agy usage`（≥ 1.5.22）或 `agy -p /usage --output-format json` | 输出 `groups[].buckets[]{remaining_fraction, reset_time}` | dsh 源码、Magpie README |
| Linux 无头凭据落文件 | 三种写法：`SSH_TTY`（Core）、`AGY_ACP_FORCE_FILE_STORAGE=1`（acpx）、`HOME` + 不存在的 `DBUS_SESSION_BUS_ADDRESS`（dsh） | 互不相同，都没有官方说明 |

### 2.3 条款 [官方] [论坛]

现行附加条款第 6 条（2026-11-30 改版）：

> Do not abuse, harm, interfere with, or disrupt the Service. This includes, but is not limited to: (a) using entitlements or credentials (such as OAuth tokens) provided by the Antigravity service directly within third-party software, tools, or services outside the official Antigravity runtime; (b) modifying or bypassing the Antigravity runtime, or repurposing the Antigravity harness to act as a raw model proxy for an external agent loop or inference backend; or (c) sharing, pooling, or reselling individual entitlements across multiple users. However, running the unmodified Antigravity harness through its supported interfaces—such as wrapping it with a third-party user interface (e.g., via agent client protocol), calling it as a tool or subagent from another harness, using the Antigravity CLI in headless mode, or configuring it through supported customization mechanisms (such as custom agents, MCP servers, skills, rules, hooks, plugins, or supported prompt extensions) is permitted. Violations may result in suspension of your Antigravity access with an appeal path for re-enablement. This will have no impact on your broader Google account.

- **员工答复都早于改版**：2026-11-12 对 omp provider（帖 199753）：「wrapping `antigravity-acp` as a model provider inside a third-party coding agent harness like Oh My Pi (OMP) is not permitted on consumer `oauth-personal` plans」，中继 OAuth 回调与 `--dangerously-skip-permissions` 同样不合规，建议改用 Gemini API key。2026-11-20 对 opencode 插件（帖 202970）：只允许「Antigravity is the agent」的 thin client，注入系统指令、序列化工具定义、重放跨模型上下文都不允许。改版后有人追问，截至调研时无官方回复。
- **封禁信号**：`403 PERMISSION_DENIED, reason: TOS_VIOLATION`（2026-11-14/15，集中在直接复用 OAuth 打网关的扩展）；系统提示词里出现某些 coding agent 的句子时回 `429 RESOURCE_EXHAUSTED`，与额度无关（见第 5 节）。申诉只有一次机会的说法来自单个 issue。「活动号集中被封」只有用户转述，没有官方依据。
- **三条红线各家的位置 [推断]**：(a) Core 越线（导出并自行刷新令牌），其余都让 agy 自己持有凭据；(b) 所有 bridge 实现都在线上，thin client（patlux、opencode 原生 PR）在线内；(c) dsh、Magpie 的多账号轮换越线。

## 3. 各实现对照

| | dsh-llm-antigravity-acp | Core `antigravity-cli`（omp 19.4.3） | Magpie agy-cli | Hermes 插件（rhgo1749） | patlux thin client |
|---|---|---|---|---|---|
| 模式 | bridge（另有 native） | bridge | bridge | bridge（Parked-MCP） | native |
| 工具通道 | HTTP MCP，`--process-per-session` | `--ide-mcp-port` + `nc`，NDJSON 单连接 | `--ide-mcp-port` + 私有 `nc` | 每会话 HTTP MCP | 不传工具 |
| 关原生工具 | 插件 agent `tools: []` + 手写 `<identity>` | 自定义 agent `bridge.md` | 默认 agent + PreToolUse 钩子白名单 | `_meta.antigravity.disabledTools` + 绊线 | 不关 |
| 权限请求 | 按会话、toolCallId、服务名逐项核对后 `allow_once` | `--dangerously-skip-permissions`，请求一律 `cancelled` | 钩子拦截 | 只放行本会话 MCP 工具 | 交给用户 |
| 系统提示词 | `systemPrompt.append` + 句子改写 + 零宽空格 | `systemPrompt.append`，不改写 | 首条用户消息的 `<external_system_instructions>` + 句子改写 | 未读到 | 不发 |
| 并行工具 | 250 ms 归并成一步 | 一步只挂一个 | 称 agy 串行发出，归并不了 | 未读到 | — |
| 长时工具 | 85 s 回占位，模型调 `await_result` 取结果 | 165 s 取消本轮，结果到了另起一轮 | 150 s 回占位 | 挂起到回填 | — |
| 结果体积 | 收敛到 9,600 字节；`read` 给翻页提示 | 未见处理 | 未读到 | 未读到 | — |
| 结果里的图片 | 文本占位 | 先 steer 进本轮，再放行 MCP（#19358） | 未读到 | 未读到 | — |
| 会话续接 | 索引文件 + `session/load`；前缀不全才重放 | 账本逐条比摘要：resume → 按检查点截断会话库再 load → 重放 | 状态文件 + `session/resume`；接不上分块重放 | 一轮一续，只发增量 | 只 `session/resume` |
| 工具集中途变化 | 分发工具 `call_tool` + `<harness_tool_update>` 通知 | 每进程固定一次 | 未读到 | 未读到 | — |
| 逐步用量 | 读会话库 `gen_metadata` | 只有回合末的 `usage` | 未读到 | 只报本地估算 | — |
| 额度 | `agy -p /usage` | 无 | `agy usage` | 无 | — |
| 凭据 | agy 自己持有；另可从宿主 `~/.gemini` 同步令牌文件 | 导出进 `agent.db`，自己刷新 | agy 自己持有；多账号 | agy 自己持有 | agy 自己持有 |
| `clientInfo` | 冒充 `antigravity` | `bridge` | 自己的包名 | 自己的名字 | 自己的名字 |
| 其它越线做法 | 改二进制、Cloud Code 直连、多账号、降智指纹重答 | — | 多账号轮换 | 可选多账号 | — |

另有：SenCha930511 的 omp 插件 https://github.com/SenCha930511/omp-antigravity-acp-provider （工具 schema 总预算 18,000 token，只裁 description；它就是被员工点名的对象）、opencode 原生 PR `anomalyco/opencode#68406`（整轮交给 agy，恢复失败带 32 KB 前文）、https://github.com/openclaw/acpx/blob/main/agents/Antigravity.md （`GEMINI_HOME`、强制文件存储）、https://github.com/rhgo1749/hermes-antigravity-acp 、https://github.com/patlux/pi-antigravity-thin-client 。

## 4. 各自的优点与可借鉴之处

### 4.1 dsh-llm-antigravity-acp [dsh]

**优点**

- **MCP 桥的隔离做得最细**：全进程一个 `127.0.0.1:0` 监听，路径 `/mcp/<tenantKey>`，`Authorization: Bearer <secret>`，再核对 `_meta["antigravity.google/conversation_id"]` 等于 ACP 会话 id；每次 `session/new` / `session/load` 重新生成 key 与 secret。一个端口服务多会话而不串线。
- **`tools/call` 立刻回 SSE 头并持续保活**：解决 agy 的 HTTP 客户端 60 s 见不到响应头就放弃。
- **权限请求逐项核对**（`answerPermission`）：会话、是否有进行中的回合、toolCallId、agy 报告的身份与请求里声明的身份是否一致、工具是否在本会话公布的集合里，全过才 `allow_once`，否则 `reject_once`。不依赖 `--dangerously-skip-permissions`。
- **工具集中途变化不重建会话**：新增的工具经固定的分发工具 `call_tool {name, arguments}` 调用，并在下一条输入前插一段工具增量通知；移除的工具通知后拒绝调用。
- **工具 schema 压到 1,350 字节以内**（先裁嵌套 description，再裁工具 description），完整说明另放进系统块的 `<harness_tool_contracts>`。
- **结果收敛有方法**：按字节头 70% 尾 30% 留，`read` 按行装并给出下一页的参数；不切断 UTF-8 码点。
- **无人值守预置齐全**：`settings.json`（`toolPermission: "request-review"`）、默认项目、`onboarding.json`，免得 agy 卡在首次引导。
- **登录不要回环回调**：`agy acp --login`，从 stdout 抓 `https://accounts.google.com/…`，授权码写回 stdin。
- **重试通知的流式分类**（`classifyAgentNotice`）：`⚠ API error (attempt N)` 丢弃，`RESOURCE_EXHAUSTED`、网络、高流量各归各类，前缀没收齐时扣住不发。

**缺点**

- 自述属条款第 6 条禁止的 raw model proxy，且已出现封号；同时叠了冒充 `clientInfo`、`--override_user_agent_name`、手写 `<identity>`、可选的原地改二进制（解除 64K token 输入上限）、内置 OAuth client secret 直连 Cloud Code、多账号轮换。
- 零宽空格混淆（`cloakProse`，每个 5 字母以上的英文词第 3 个字母后插 U+200B）按 Magpie 的记录自 2026-11-14 起已经无效。
- 长时工具靠模型每 85 s 调一次 `await_result`，等人回答几小时的工具会一直烧额度。
- 结果 9,600 字节硬截，超出的部分要模型自己缩小查询再取。

### 4.2 Core 内置 `antigravity-cli` [Core]

**优点**

- **会话对账最严谨**（`reconcile.ts` 的 `planTurn`）：每条消息一个结构摘要，账本是请求消息的前缀就只补新输入；被裁剪过的工具结果只比 `toolCallId`；对不上就按检查点恢复，再不行整段重放。重放的标签格式（`<user>` / `<assistant>` / `<tool_call>` / `<tool_result>`）与收尾文案现成。
- **长时工具不烧额度**：挂到 165 s 取消本轮，工具结果到了用 `late-tool-result.md` 的文案另起一轮（「That execution has now finished. This is its actual result; do not repeat the completed call.」）。
- **工具结果里的图片有解**（#19358）：先把图片作为 steering 的 `session/prompt` 送进进行中的回合，等旧的 prompt 落定，再放行挂起的 MCP 调用。同一招可以送大文本。
- **`agy` 按官方 manifest 下载并校验 SHA-512**（`antigravity-cli/binary.ts`），关自动更新，版本自己管。
- **模型取值的兼容**（`agyModelValue`）：agy 只广播带档位后缀的 id 时用 `<id>-<effort>`，否则另发 `thought_level`。
- **目录元数据现成**：各模型的上下文窗口、思考档位、默认档（`antigravity-cli.kdl`）。

**缺点**

- 凭据导出进 omp 的 `agent.db`，刷新用 agy 的公开 OAuth client 自己做（条款 (a)）；登出不清暂存令牌（#19326）。
- `--dangerously-skip-permissions`；需要 PATH 上有 `nc`；并行工具被串行化；没有额度查询（#19397）。
- 非空 `systemPrompt.append` 配自定义 agent，在部分账号上稳定触发假 429（#19388、#19688），修复 PR #19796 未合并。
- 空闲 `agy acp` 子进程累积，每个 250 到 400 MB（#21757，修复晚于 19.4.3）。
- 封禁通知被当成正常回答（#19526）；agy 自己约 256K 就压缩，而目录声明的窗口约 1M。
- **上游态度**：2026-11-27「We're retiring the Antigravity integrations rather than fixing them further」，issue 批量按 not planned 关闭。

### 4.3 Magpie agy-cli [Magpie]

- **系统提示词不用 `systemPrompt.append`**，放进首条 prompt 的 `<external_system_instructions>`。README 的说法：同一段提示词附在系统提示后被拒，改写后放在首条用户消息里能答。
- **句子级改写表**（`cloak.mjs`）：只改被拒的那几句，系统提示里全量应用，用户轮次与历史里只应用 3 条。比 dsh 的全词混淆精确。
- **斜杠命令消解**：在 `/` 后插 U+2060，模型写出的工具参数里再还原。
- **不用自定义 agent**（4 倍额度），不冒充 `clientInfo`，额度只经 agy 自己查。
- **分块重放**：单条 112 KiB，除最后一条外每条在模型回答前取消。
- **读 agy 日志提前收场**：agy 1.5.13 起静默重试约两分半，第一次被拒就结束本轮。
- 缺点：`--ide-mcp-port` 路线依赖 agy 内部调 `nc` 的方式；多账号轮换；我们只读了 README 与 `cloak.mjs` 前 300 行。

### 4.4 其它

- **Hermes 插件**：`disabledTools` + 「任何原生工具进入运行就取消并断连」的绊线；回环 MCP 校验 Host / Origin、请求体 16 MiB 上限；每个对话一个空的 `0700` 目录当 cwd；模型名单实时发现不留静态回退。
- **patlux thin client**：空闲 30 分钟关 agy 进程（长驻进程会握着过期的内存令牌）；拒绝标题、压缩、摘要这类没有用户 prompt 的辅助请求。后者说明 native 路线做不到「全功能」。
- **SenCha930511 omp 插件**：工具 schema 总预算 18,000 token（agy 约 20k，超出丢整个工具），只裁 description 不丢工具。
- **opencode 原生 PR**：native 路线下权限请求要核对操作、目标与 diff，未知或被改动的一律拒绝。

## 5. 假 429：哪些句子会被拒 [omp 上游] [Magpie]

现象：请求被回 `429 RESOURCE_EXHAUSTED`，额度并没有用完；同一账号换一段提示词立刻恢复。匹配不是字节精确（换行、大小写不影响），但改一个词常常就过。

| 句子或片段 | 来源 | 已知的通过写法 |
|---|---|---|
| `You are omp's trusted coding assistant.`（omp 系统提示词首行） | #19319、#20378 | 去掉 `trusted`（#19319 评论，同时关了内联工具描述） |
| 系统提示词尾部的 `## functions` / `namespace functions { … }` 内联工具描述块 | #19319 | 关掉 `inlineToolDescriptors` |
| `RFC 2119 keywords: MUST, REQUIRED, SHOULD, RECOMMENDED, MAY, OPTIONAL.` | #18706、Magpie | `RFC 2119 key words: …`（Magpie：11-14 十次全过） |
| `Read xd://<tool> for full docs + JSON schema before first use.` | #19333 | `Before using a device, read its full documentation and JSON schema at its xd:// address.` |
| hashline 编辑工具的 `- Touch displayed changed lines only; …` | #20378 | 未读到 |
| Claude Code、Codex、Hermes、opencode、pi、DeepSeek Harness 的身份句等 14 条 | Magpie `TURNED_AWAY` | `You are …` 改 `You're …` 等（`SAID_AS`） |
| 非空 `systemPrompt.append` 本身（一句 `Reply with exactly: ok` 也拒），配自定义 agent | #19388、#19688 | 同一句放进首条用户消息就过；去掉 `--agent bridge` 就过 |

[实测] 钉住的 omp 19.4.3 对模型 id `gemini-4-carbon` 的自定义 provider 发出的系统提示词：33,683 字符，首行就是 `You are omp's trusted coding assistant.`，含 `## functions` 内联块；不含 `RFC 2119` 行。也就是表里前两条在 Oryn 上必然出现。

## 6. Oryn 侧的约束与落点 [Oryn]

- **凭据不进 orb**：模型 Key 存在控制面密钥库，orb 里只有占位符，请求经 `127.0.0.1:7811` 回到控制面的 `egress.Handler` 再注入（`internal/egress/egress.go`、`internal/agentcfg/agentcfg.go`）。`oryn config push` 排除 `*.db` 与 `auth.json`，omp 的 OAuth 登录从不进入 Oryn。
- **所有模型出站都过 AI 数据同意**（`aiconsent.ModelRecipient`，`egress.go` 的 `case "llm"`）。agy 自己直连 Google，放在 orb 里就绕过了这个卡点。
- **模型目录在控制面生成**：临时 HOME 里跑钉住的 Core 的 `omp models --json --kind all`（`internal/modelcat/modelcat.go`），读的是渲染后的 `models.yml`。
- **进程内上游有先例**：`/memory/` 前缀在 `Handler.ServeHTTP` 开头分流到 `Resolver.Memory()` 返回的 `http.Handler`，并把调用方身份放进 ctx（`egress.go:326-331`、`:541-577`）。`/llm/` 目前只有反向代理一条路。
- **子进程沙箱有先例**：`orynd render-exec`（`internal/artifacts/render/exec_linux.go`）先降权到独立账号、设 rlimit 与 `no_new_privs`，再用 Landlock 把 TCP connect 限到一个代理端口，最后 `execve`。协调宿主另有一套完整沙箱（`internal/sandbox`、`internal/coordhost`），但它的 seccomp 禁了 UDP 与 AF_UNIX，`agy` 未必跑得起来。
- **控制面发起授权有先例**：M43 的 MCP OAuth（`internal/mcpauth`、`internal/api/mcpoauth.go`、`web/src/pages/settings/McpOAuthSettings.tsx`）。

**为什么放控制面而不是 orb [推断]**

| | 网关在控制面（采用） | 用 Core 内置 provider，agy 在 orb 里 |
|---|---|---|
| 凭据 | 只在控制面 `data_dir` | 在每台 orb 的 `agent.db` 与 agy 令牌文件里，orb 回收即丢，要每台重新登录或另做下发 |
| AI 数据同意 | 走既有卡点 | agy 直连，管不到 |
| 可用范围 | orb、Runner、协调宿主、`sample`、记忆判断 | 只有装了 agy 的 orb |
| 上游依赖 | 不依赖 Core 的 provider | 依赖一个已宣布退役的集成 |
| 镜像 | 不变 | 多 221 MB，还要 `nc` |
| 代价 | 要自己写协议适配（约等于重写 Core 那 3,000 行）；agy 进程吃控制面内存；对话内容在控制面磁盘上多一份 | 少写代码 |

## 7. 主人已拍板的三项（2026-12-07）

| 问题 | 选择 | 含义 |
|---|---|---|
| 网关放哪 | 控制面 | 见上表 |
| 上游拒绝提示词怎么办 | 改写（cloak） | 系统提示词放首条用户消息，加句子级改写表；知情承担条款风险 |
| 账号 | 单账号 | 不做账号池与轮换 |

追加要求：「需要的是能像原生 API provider 一样的全功能实现」。即 bridge 模式，工具由 Oryn 执行，模型在 Oryn 里与 API provider 走同一套管线。

## 8. 本次实测：omp 对自定义 provider 的线上形状 [实测]

在 orb 里用临时 HOME 与一个只记录请求的桩端点，`models.yml` 写一个 `api: openai-completions`、`auth: none` 的 provider `antigravity`：

- `omp models --json --kind all` 接受这个 provider，条目带 `thinking: ["low","medium","high"]`、`thinkingDefault`，`cost` 全 0 时 `pricingStatus` 是 `unknown`。
- 发补全之前先发 6 个探测 GET：`/v1/models`、`/version`、`/live`、`/.well-known/serviceinfo`、`/v1/cluster/auth`、`/v1/system/info`。
- 请求体键：`model`、`messages`、`stream: true`、`stream_options: {include_usage: true}`、`reasoning_effort`、`max_completion_tokens`、`tools`。没有 `Authorization` 头。
- `compat.sessionHeader: x-oryn-agy-session` 生效：每次请求带会话 id（UUIDv7），同一会话的各步相同；通用的 `x-session-id` 不再发。
- **工具描述内联在系统提示词里**：`tools[]` 11 个共 4,286 字节，`description` 全是空串，参数没有说明；完整说明在系统提示词的 `## functions` 块里。这是模型 id 像 Gemini 时的默认行为，Claude 系模型应当相反，没有测。
- 首条用户消息是两个文本块：`<system-reminder>` 的日期与工作目录，然后才是用户输入。
- 历史回放：assistant 消息的 `content` 原样（尾部空白保留），`reasoning_content` 回放，`tool_calls` 的 id 保留、`arguments` **被重新序列化**（空白归一、键序保留）；并行的两个工具各回一条 `role: "tool"`，按调用顺序排。

## 9. 没能确认的

- 第 2.2 节整张表在当前 agy 版本上是否仍然成立，尤其是 `disabledTools`、`alwaysLoad`、10,240 字节、128 KiB、HTTP MCP 下并行调用是否真的并发到达。
- `agy` 是否遵守 `HTTPS_PROXY`，以及它要连哪些主机。
- 进程被杀掉的会话能否 `session/resume`；resume 后迟到的工具结果能否接上。
- 系统提示词放首条用户消息后，Oryn 实际的提示词（含 `## functions` 块）是否仍被拒。
- `agy usage` 的输出结构；`gen_metadata` 的真实建表语句（只见过测试替身里的）。
- 诚实的 `clientInfo` 下模型名单是什么；agy 的 `contextWindow` 设置有哪些取值。
- 子代理、标题、压缩各分支的会话 id 形态（读到的：侧请求带 `:side:` 后缀，投机压缩带 `:spec:` 后缀，压缩与交接沿用主会话 id 且带完整工具、`toolChoice: "none"`）。
- Magpie 只读了 README 的前 275 行与 `cloak.mjs` 的前 300 行；重试、封禁、验证这几类通知的正则没有读到。

## 10. 融入路线 [判断]

一个里程碑做完，见 [`plan-m50.md`](../plan-m50.md)。先做真机探针（S0），因为上表每一项都决定一个默认值；探针与用测试替身的开发并行。
