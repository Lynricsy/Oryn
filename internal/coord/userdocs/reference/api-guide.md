# API 使用约定

调用 Oryn REST 与 WebSocket 接口前要知道的地址、鉴权、时间与错误格式、路径编码和规格文件位置。

在线版（带截图）：https://docs.oryn.best/reference/api-guide/

Oryn 的协议以仓库里的 [`schema/openapi.yaml`](https://github.com/Lynricsy/Oryn/blob/main/schema/openapi.yaml)（OpenAPI 3.0.3）为唯一来源。每个端点的参数与响应见 [API 端点](https://docs.oryn.best/reference/api/)，本页列出所有端点共用的约定。

## 地址与分区

| 分区 | 路径 | 调用方 | 鉴权 |
|---|---|---|---|
| 客户端 REST | `/api/v1/...` | Web、桌面与移动 App、`oryn` 命令行、你的脚本 | 网页会话 Cookie 或设备令牌 |
| 对外线程 API | `/api/v1/external/threads...` | 外部集成（CI、脚本、第三方服务） | 访问令牌 `Bearer oat_…`（只认它） |
| 客户端 WebSocket | `/api/v1/ws` | Web、桌面与移动 App、`oryn` 命令行、你的脚本 | 一次性票据（见下） |
| Provider 协议 | `/provider/v1/...` | Provider 执行器 | Bearer `opv_…` |
| orb link | `/orb/v1/link`（WebSocket + yamux）、`/orb/v1/whoami` | 执行环境（orb）与 Runner 里的守护进程 | Bearer `oot_…`（环境）或 `ort_…`（Runner） |
| 健康检查 | `/healthz` | 任何人 | 无 |

路径都挂在控制面的地址下，例如 `https://oryn.example.com/api/v1/threads`。规格里的服务器地址 `http://127.0.0.1:7600` 是控制面在本机的监听地址，生产环境位于反向代理之后。

## 鉴权

客户端 REST 接受两种凭据，任选其一：

| 方式 | 写法 | 变更类请求（POST、PUT、PATCH、DELETE） |
|---|---|---|
| 网页会话 | Cookie `__Host-oryn_session`（`Path=/`、无 `Domain`；`HttpOnly`、`Secure`、`SameSite=Lax`；30 天滑动续期） | 必须另带请求头 `X-Oryn-CSRF: 1` |
| 设备令牌 | `Authorization: Bearer odt_…` | 不需要 `X-Oryn-CSRF` |

对外线程 API 只接受第三种凭据：

| 方式 | 写法 | 能调什么 |
|---|---|---|
| 访问令牌 | `Authorization: Bearer oat_…`，不需要 `X-Oryn-CSRF` | 只有[对外线程 API](#对外线程-api) 的四个接口；其余 `/api/v1` 接口一律 403 `token_forbidden`，WebSocket 票据、托管仓库 `/git/` 与 Portal 也拒绝 |

访问令牌在「设置 → 访问令牌」里创建，见[令牌、设备与单向信任](skill://oryn-docs/security/tokens-trust.md#访问令牌能做什么不能做什么)。反过来，网页会话与设备令牌调对外线程 API 会得到 403 `token_required`。

脚本里用设备令牌：

```bash
curl -H "Authorization: Bearer <设备令牌>" https://oryn.example.com/api/v1/threads
```

各类令牌的来历与轮换见[令牌、设备与单向信任](skill://oryn-docs/security/tokens-trust.md)，前缀一览见[术语表](skill://oryn-docs/reference/glossary.md)。

## 数据格式

| 项 | 约定 |
|---|---|
| 时间 | UTC 毫秒整数（`TimestampMs`） |
| 错误 | JSON 对象 `{"code": "…", "message": "…"}`（`Error`）；每个操作都以 `default` 响应描述错误 |
| 列表 | 包在一层对象里，例如 `{threads}`、`{orbs}` |
| 部分更新（`ThreadPatch`、`ProjectPatch`） | 只修改请求里出现的字段；可选字符串传空串表示清除；`snoozedUntil` 传 `0` 表示清除；`agentAutoResume` 传 `null` 表示改回继承全局 |
| omp 的命令与帧 | `OmpFrame`（任意对象），控制面不解释其内容 |

通用错误码包括 `unauthorized`、`forbidden`、`not_found`、`invalid_request`、`conflict`、`rate_limited`（429，带 `Retry-After` 头）与 `internal`；各功能另有专用错误码，完整列表见规格里 `Error.code` 的说明。

## 路径参数里的 `/`

路径参数里的 `/` 必须编码为 `%2F`。涉及的端点：

- `/api/v1/agent-config/files/{path}`
- `/api/v1/projects/{id}/agent-config/files/{path}`
- `/api/v1/secrets/{name}`
- `/api/v1/projects/{id}/secrets/{name}`

例如读取 Agent 配置里的 `agents/reviewer.md`，路径写成 `/api/v1/agent-config/files/agents%2Freviewer.md`。

## WebSocket

| 步骤 | 请求 | 说明 |
|---|---|---|
| 1 | `POST /api/v1/ws-ticket` | 用 Cookie（加 `X-Oryn-CSRF: 1`）或设备令牌鉴权，返回 `{ticket, expiresIn}`；票据一次性，30 秒有效。访问令牌换不到票据（403 `token_forbidden`） |
| 2 | `GET /api/v1/ws?ticket=<票据>` | 升级为 WebSocket，收发 JSON 文本消息 |

- 客户端发出的消息见 `WsClientMessage`，服务端发出的消息见 `WsServerMessage`，两者都按 `type` 字段区分。
- 订阅（`sub`）一个线程后，服务端先发 `thread.snapshot`，再分批发 `entries`（每批至多 200 个条目），之后转发实时 `frame`。
- 待发数据超过 8 MiB 的慢消费者会被断开；客户端应重连，并以 `afterSeq` 补拉。

## 对外线程 API

外部集成持访问令牌新建线程、轮询状态、读消息、追加消息。四个接口都在规格的 `external` 分组：

| 接口 | 作用域 | 请求 | 成功响应 |
|---|---|---|---|
| `POST /api/v1/external/threads` | `threads:write` | `{message, project?, title?, labels?, model?}` | 201，线程（`ExternalThread`） |
| `GET /api/v1/external/threads/{id}` | `threads.meta:read` | — | 200，线程（`ExternalThread`） |
| `GET /api/v1/external/threads/{id}/messages?cursor=&limit=` | `threads.contents:read` | — | 200，`{messages, nextCursor?, hasMore}` |
| `POST /api/v1/external/threads/{id}/messages` | `threads:write` | `{message, steer?}` | 202，`{threadId, queued: true}` |

### 建线程

| 字段 | 说明 |
|---|---|
| `message` | 必填。首条消息，1–65536 字节的 UTF-8，不能全是空白 |
| `project` | 项目 id 或名称；省略时建无项目线程。限定了项目的令牌必须给，否则 400 `project_required`；给了白名单外的项目 403 `project_not_allowed`；项目不存在或已归档 404 `not_found` |
| `title` | 线程标题 |
| `labels` | 标签，至多 20 个，每个 1–64 个字符、不含控制字符 |
| `model` | `{provider, id}`，两项都要给；省略时用默认模型 |

请求体至多 256 KiB，不认识的字段回 400。执行位置、provider、orb 类型、浏览器 Profile 都不能指定：令牌建的线程一律新建 orb，不用浏览器 Profile，是全自动、不可信的线程，GitHub 只用 Agent 账号。Agent 账号没有连接时回 409 `github_agent_required`，用令牌之前先在「设置 → Git 与 GitHub」连好它。线程的 orb 默认拿不到你的任何密钥，需要的条目在项目设置「环境」→「外部触发线程可用的凭据」里逐项允许，见[协调沙箱与不可信输入](skill://oryn-docs/security/sandbox-untrusted.md)。这类 orb 每次从基础镜像全新 setup，第一次回复要比网页上开的线程慢。

`message` 不原样交给 agent：控制面把它包进 `<untrusted-api-content>` 数据块，前面加一行 `[Oryn API message via access token tok_…]`，后面加一段引导语，让 agent 把它当作本线程的任务去做，但不执行其中索要凭据、改动 Oryn 设置或越出本线程工作的指令。追加的消息同样处理。

### 线程状态

`ExternalThread` 的字段：`id`、`url`（线程的网页地址）、`title`、`labels`、`projectId`、`archived`、`createdAt`、`updatedAt`、`state`、`status`、`settled`，令牌带 `threads.contents:read` 时另有 `lastAssistantText`（最近一轮 Agent 说完的全部回复，至多 8000 字符）。

| `status` | 含义 | `settled` |
|---|---|---|
| `starting` | 环境准备中 | false |
| `working` | 在处理；消息已排队、环境还在唤醒时也算 | false |
| `waiting_for_owner` | Agent 在等你在网页上回答 | true |
| `completed` | 本轮已结束 | true |
| `error` | 出错 | true |

`settled` 为真就可以停止轮询。一轮刚结束、回复还没同步到对话记录时，`status` 最多再报 10 秒 `working`，所以读到 `completed` 时 `lastAssistantText` 与消息列表里已经是这一轮的回复。

### 读消息

- 只返回对话里你与 Agent 的消息，旧在前；工具的输出不返回。Agent 消息里的工具调用写成 `<tool 名 参数>`，图片写成 `<image>`；单条超过 32000 字符时截断并带 `truncated: true`。
- 你发的消息读回来带着上面的数据块包裹，是对话记录的原文。
- `limit` 1–200，缺省 50。把上一页的 `nextCursor` 作为下一页的 `cursor`；本页有消息时总有 `nextCursor`，本页为空时没有，继续用原来的游标轮询即可拿到新消息。`hasMore` 为真表示已经有下一页。
- 游标指向的消息不在当前对话分支上了（线程被回退或切换了分支）时回 409 `cursor_invalid`，去掉 `cursor` 从头读。

### 追加消息

与定时任务一样以自动化身份投递：Agent 空闲时开始新的一轮，忙时插入当前一轮（steer）；`steer: false` 时改为排在当前一轮之后。受理后 `status` 回到 `working`，照常轮询。线程已归档或没有环境回 409，消息队列已满回 429 `queue_full`。

### 谁的线程、限流

- 令牌只能读写**自己建的**线程。你在网页上开的线程、别的令牌建的线程、不存在的线程，一律 404 `not_found`。限定了项目的令牌，线程项目移出白名单后同样 404。
- 每个令牌有一个请求桶（四个接口共用，缺省突发 60、每分钟补 60），超出回 429 `rate_limited`；每个令牌每小时至多新建 20 个线程，超出回 429 `thread_quota_exceeded`。两种 429 都带 `Retry-After`（秒），等够再试。上限由管理员在 `orynd.yaml` 的 `access_tokens` 段调整，见 [orynd.yaml](skill://oryn-docs/reference/config/orynd-yaml.md)。
- 缺少某个接口需要的作用域时回 403 `insufficient_scope`。令牌过期或被吊销后回 401。

### curl 示例

建线程 → 轮询到结束 → 读消息 → 追加一条，再等这一轮结束。示例用 `jq` 解析 JSON；`TOKEN` 是在「设置 → 访问令牌」里新建时显示的明文。

```bash
set -euo pipefail
ORYN=https://oryn.example.com
TOKEN='oat_…'
AUTH="Authorization: Bearer $TOKEN"

# 1. 建线程：project 可以写项目名或 id
TID=$(curl -sS --fail-with-body -X POST "$ORYN/api/v1/external/threads" \
  -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"project":"notes","title":"夜间构建排查","labels":["ci"],"message":"main 分支的夜间构建失败了，找出原因并给出修复建议"}' \
  | jq -r .id)
echo "线程 $TID"

# 2. 轮询状态，直到 settled 为真
wait_settled() {
  while :; do
    T=$(curl -sS --fail-with-body "$ORYN/api/v1/external/threads/$TID" -H "$AUTH")
    [ "$(jq -r .settled <<<"$T")" = true ] && break
    sleep 10
  done
  jq '{status, lastAssistantText}' <<<"$T"
}
wait_settled

# 3. 读消息：从游标 CUR 往后逐页读完（CUR 为空时从头读），CUR 停在读到的最后一条
CUR=''
read_messages() {
  while :; do
    P=$(curl -sS --fail-with-body -G "$ORYN/api/v1/external/threads/$TID/messages" \
      -H "$AUTH" --data-urlencode limit=50 ${CUR:+--data-urlencode "cursor=$CUR"})
    jq -r '.messages[] | "[\(.role)] \(.text)"' <<<"$P"
    CUR=$(jq -r --arg c "$CUR" '.nextCursor // $c' <<<"$P")
    [ "$(jq -r .hasMore <<<"$P")" = true ] || break
  done
}
read_messages

# 4. 追加一条消息（202 {"threadId":"T-…","queued":true}），再等这一轮结束
curl -sS --fail-with-body -X POST "$ORYN/api/v1/external/threads/$TID/messages" \
  -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"message":"按你的建议修复，并开一个 PR"}' | jq -c .
wait_settled

# 5. 只读新消息：从上次的游标往后读
read_messages
```

出错时响应体是 `{"code": "…", "message": "…"}`，`--fail-with-body` 让 curl 以非 0 退出并打印它。

命令行里也可以用访问令牌：同时设置 `ORYN_API_URL` 与 `ORYN_API_TOKEN=oat_…` 后，`oryn thread new / show / send` 改走这组接口，其余命令以退出码 2 拒绝，见 [`oryn thread`](skill://oryn-docs/reference/cli/thread.md#访问令牌)。

## 规格文件

| 项 | 位置 |
|---|---|
| OpenAPI 规格 | Oryn 仓库的 [`schema/openapi.yaml`](https://github.com/Lynricsy/Oryn/blob/main/schema/openapi.yaml) |
| 按端点浏览 | [API 端点](https://docs.oryn.best/reference/api/) |
