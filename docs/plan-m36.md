# M36 — orb 浏览器出口代理与 Profile 管理增强：实施计划

> 状态：已完成（S1–S8 全部合入，2026-12-04）。行号只作提示，动手前按符号重读；标「[待核]」的引用没有逐行复核。
> 调研底稿：`agent://BrowserProfileScout`（Profile、Chromium 启动与策略、orb 出站、密钥库、浏览器中继）、`agent://ThreadApiScout`（认证、助手 API 策略、设置页）。
> 本文自包含；工作区由多个会话共用，提交时只带本步骤改的行。

## Context

现状（已核对源码，除标「[待核]」者）：

- **Chromium 受管策略写死直连。** `images/orb/Dockerfile:103-110` 在构建时写 `/etc/chromium/policies/managed/oryn.json`，内容是 `ExtensionInstallBlocklist: ["*"]` 和 `ProxySettings: {ProxyMode: "direct"}`。文件归 root，`:103-104` 的注释说明这是 M8 安全审查 F2：防止被注入的 agent 把扩展或代理设置写进独占的 Profile，再经保存长期驻留。
  - orbd 以 `user` 运行（`:286`），`user` 有免密 sudo（`:262`）。所以这条策略挡不住 orb 内正在运行的 agent，它防的是「经 Profile 归档持久化」。
  - 受管策略会覆盖命令行的 `--proxy-server`，只加启动参数不起作用。
- **Chromium 启动。** `internal/orbdrt/desktop.go:626-636` 的 `browserArgs()` 不带任何代理参数。`launchBrowser`（`:639`）用 `d.r.baseEnv()` 加 `DISPLAY` 起进程（`:677-678`）。
  - Profile 导出时会对浏览器进程组发 SIGSTOP（`internal/orbdrt/desktopapi.go:286`，`syscall.Kill(-pid, …)`），说明桌面 Chromium 的所有子进程都在同一个进程组里，组号等于浏览器 pid。
- **设计预览另有一个 Chromium。** `internal/orbdrt/design.go:1278-1310` 跑一次性的 headless Chromium，用临时 `--user-data-dir`，页面来自 `127.0.0.1`。Linux 上受管策略按系统目录读取、不分实例，所以它和发行版 `chromium` 的其它实例都会读同一份策略。[推断，S1 验证]
- **orbd 已占用的本机端口。**
  - egress `127.0.0.1:7811`：`internal/orbdrt/runtime.go:35`；
  - CDP 前门 `127.0.0.1:7822`：`desktop.go:32`；
  - SSH 网关 `127.0.0.1:7823`：`runtime.go:36`。
  - `reservedPort`（`runtime.go:1342-1361`）覆盖 egress、CDP 前门、Chromium 的 DevTools 端口和浏览器中继，**不含** SSH 网关端口。这是现有缺口，本计划不改。
  - 全仓库没有用到 7824。
- **「每条本机连接开一条 link 流」已有现成模式。**
  - orbd 的 `pipeToLink`（`internal/orbdrt/egress.go:41-80`）把本机连接接到控制面新开的一条流上；link 不在时最多等 `egressWait` 30s（`:15`）。
  - SSH 网关是同一模式：`ssh.go:56-72` 每条连接开一条 `ssh` 流，控制面在 `internal/server/server.go:327` 用 `HandleStream(link.StreamSSH, s.SSH.ServeStream)` 注册。处理器自己检查 orb 类型，例如协调宿主直接拒绝（`internal/sshgw/gateway.go:37-48`）。
  - `orbs/link.go:361-382` 把除 `egress` 和 `ctl` 之外的流类型交给注册的处理器，**不按 runner 做拦截**。
  - 流类型常量在 `internal/link/header.go:12-28`，`StreamHeader` 的字段在 `:33-50`。新增字段可以显式列出，旧字段保留在 `Raw` 里。
- **带回应行的流也有先例**：`orbs/desktop.go:239` 的 `DialDesk` 先读 orbd 的一行应答，之后才是原始字节。
- **控制面已有正向代理的零件，但都是给协调宿主用的。**
  - 公网判定 `publicAddr`、只拨公网地址的 `dialWeb`：`internal/egress/web.go:309-368`；
  - CONNECT 隧道的额度与空闲回收：`internal/egress/tunnel.go:17-22`，每个代理 32 条、全局 512 条、空闲 10 分钟。
  - 普通 orb 的 egress 流上，CONNECT 一律 403。
- **没有 SOCKS 实现。** `go.mod:25` 已依赖 `golang.org/x/net v0.62.0`。同一个模块里有 `proxy`（SOCKS5 客户端，支持 RFC 1929 用户名密码，目标可以用域名）和 `publicsuffix`，引入它们不新增模块，只是 `go.sum` 可能多几行。仓库现在没有用到 `publicsuffix`。
- **Profile 数据模型。**
  - `internal/store/migrations/0014_desktop_profiles.sql:7-21` 的 `browser_profiles` 没有头像、站点数、Agent 选用、代理字段；之后的 `0026`、`0051` 只改了 `orb_desktops`。
  - 「不建外键（便于回滚），由代码清空」是现有约定（`0014:59-60`）。
- **Profile API。**
  - schema：`BrowserProfile` 在 `schema/openapi.yaml:13961-13986`；`BrowserProfilePatch` 在 `:14003-14010`，`name` 必填，只能改名；`OrbDesktop` 在 `:14077-14102`。
  - 处理器：`internal/api/desktop.go:47-97`。
  - 服务：`internal/desktop/profiles.go:108` 的 `Create`、`:135` 的 `Rename`。
- **保存流程。** `internal/desktop/sync.go:387` 的 `checkinLocked`：
  - 校验响应头 `X-Oryn-Profile-Id`（`:434`）；
  - 内容摘要不变时不产生新修订，直接返回；
  - 否则调用 `SaveBrowserProfileRevision`（SQL 在 `internal/store/queries/desktop.sql:55-60`，带 `holder_orb_id` 与 `fence` 条件）。
- **Cookie 列表只在活体保存时有。**
  - `liveCookies`（`internal/orbdrt/desktopcdp.go:117`）经 CDP `Storage.getCookies` 取 Cookie，只保留持久 Cookie（跳过 `session=true`）。
  - 它只在 live 导出时调用（`desktopapi.go:276-285`）。closed 导出先 `stopBrowserLocked`，没有 CDP 列表可用。
  - 导出响应头在 `desktopapi.go:294` 写出，此时 body 还没开始输出。
- **切换 Profile。**
  - `SetOrbProfile`（`sync.go:791`）：唤醒 orb，原持有的 Profile 先关闭式保存，再在一个事务里换租约和绑定，然后 `syncLocked` 重新装载。
  - 浏览器会被关闭，不会自动重启；`SetBrowser`（`sync.go:920`）负责启停。
  - 时限：`transferTimeout` 120s、`hookTimeout` 150s、`wakeWait` 25s（`internal/desktop/service.go:37-43`）。
- **ctl 的先例。**
  - 控制面向 orbd 发 `profile.mode`：`internal/orbs/desktop.go:222-236`，orbd 侧在 `runtime.go:1119-1127`。
  - orb 内 CLI 经 `orbd.sock` 转 ctl：映射表在 `internal/orbdrt/threadsock.go:28-44`，默认上限 `ctlForwardTimeout` 30s（`:22`）。
  - 控制面注册 orbd→orynd 请求：`server.go:329-331` 的 `HandleRequest`。
- **hello 之后、setup 之前有下发点。** `onHello`（`internal/orbs/link.go:448-457`）在 `close(l.prepared)` 之前调用 `portalConfigure`（`internal/orbs/services.go:295-312`）。Profile 在进入 ready 之前由 `BeforeReady` 定好（`link.go:704-707`）。
- **hello 特性。** orbd 在 `runtime.go:961-993` 组装特性表，桌面上报 `desktop`、`desktop-apps`。
- **桌面状态 CLI。**
  - `oryn orb desktop status`：`cmd/oryn/orb_desktop.go:30-38,74-97`，打印 display / browser / cdp / profile / control 五行。
  - 结果结构 `orbsock.DesktopResult`：`internal/orbsock/orbsock.go:267-274`。
  - orb 内 agent 提示词的桌面段：`internal/orbdrt/assets/oryn-orb.ts:66-70`。
- **桌面面板。**
  - `ProfileMenu`（`web/src/components/desktop/ProfileMenu.tsx:112-220`）挂在 `DesktopPanel.tsx:779`。
  - `Menu` 组件有 `footer` 但没有 `header`（`web/src/components/ui/primitives.tsx:309-327`）。
  - 线程色板 `THREAD_COLORS` 和 `threadHue` / `hueVar` 在 `web/src/components/thread/ThreadHeader.tsx:43-73`，`.avatar` 读 `--h`。
  - 设置页是 `web/src/pages/settings/BrowserProfilesSettings.tsx`（新建对话框约在 `:50-125`）；mock 在 `web/src/mock/desktop.ts`。
- **全局助手策略。**
  - 桌面相关操作：`internal/coord/apipolicy.go:181-187`。`listBrowserProfiles` 是 read；`createBrowserProfile`、`updateBrowserProfile` 是 write；`deleteBrowserProfile` 是 confirm。
  - `apipolicy_test.go:87` 断言当前的分级数量：read 143、write 89、confirm 65、deny 136。
  - 凭据类操作用 `deny(denyCredential)`（`apipolicy.go:60`）。
- **全自动 orb 有先例可循。** `orbs.automation`（`0042_ssh.sql:62`）配合 SSH 主机的 `allow_automation`（`:27`）：全自动线程的 orb 只能用明确放行的主机。
- **主密钥加密。** `Box.Seal(name, plaintext)` 把 name 作为附加数据绑定（`internal/secrets/secrets.go:71`，`Open` 在 `:80`）；GitHub webhook 密钥就是这样存的（`internal/github/hooks.go:159`）。
- **浏览器中继与本功能互不相干**（`docs/features.md:624-630`）。中继用主人本机的 Chrome 和出口，需要 agent 显式 `app: "relay"`。本功能让 orb 内的 Chromium 自动走主人配置的出口，不需要主人在线。

核心问题有两个：

1. 让桌面 Chromium 的出口可以选成「主人配置的上游代理」。凭据始终留在控制面；F2 的「策略静态、root 所有」不变；出错时失败关闭。
2. 把 Profile 菜单补齐到 Amp 的水平：头像、站点数、Manage、新建、Agent 选用。

## 已定决策

1. **可以配置多个代理。**
   - 控制面保存代理列表，每条有名称和上游 URL。协议支持 `http`、`https`、`socks5h`，可以带用户名密码。
   - 凭据用主密钥加密存在控制面，**永远不进 orb**。
   - 设置页可以增、删、改，可以测试连通性并显示出口 IP。
2. **数据路径：orb 内 Chromium 永远经 orbd 的本地转发器。**
   - 转发器监听新的保留端口 `127.0.0.1:7824`，只绑 127.0.0.1。
   - 镜像受管策略仍是 root 所有的静态文件，改为 `ProxyMode: fixed_servers` 指向该端口，`ProxyBypassList` 覆盖 `<local>`、`localhost`、`127.0.0.1`。保持 F2 防护，运行时不改写策略。
   - **直连模式**：转发器自己拨目标。
   - **代理模式**：转发器在 link 上开一条新流交给 orynd，由 orynd 带认证拨上游代理，再连到目标。
3. **范围**：只代理桌面 Chromium；不设置 orb 全局的 `HTTP_PROXY`；设计预览的一次性 Chromium 不管。
4. **选择规则**：代理绑定在 Profile 上（Profile 可以选一个代理，也可以不选）；线程的桌面菜单里可以临时覆盖成「直连」或「某个代理」。
   - 优先级：线程临时覆盖 > Profile 绑定 > 直连。
   - 切换在转发器侧完成，不重启 Chromium。
5. **Profile 界面增强**（对标 Amp）：
   - 菜单头部卡片：头像（首字母 + 颜色，颜色可选）、名称、「已登录 N 个站点」、Manage。
   - 「已登录 N 个站点」：orbd 保存 Profile 时，用 CDP 取到的 Cookie 列表统计持久 Cookie 的可注册域（eTLD+1）个数，随保存回报，控制面入库。界面标注为近似值。
   - Manage 弹层：改名、头像颜色、删除（需确认）、绑定代理、「允许 Agent 选用」开关。
   - 菜单里加「新建 Profile…」。
   - orb 内 CLI：`oryn profile ls`、`oryn profile use <名称>`、`oryn profile none`。
     - 只对开了「允许 Agent 选用」的 Profile 生效，经 orbd ctl 由控制面校验。
     - 命令在 Chromium 以该 Profile 重启完成之后才返回。
     - agent 不能接管别的 orb 的独占租约。
   - orb 内 agent 能看到当前出口：`oryn orb desktop status` 多一行 `proxy`。
6. **不做**：多台 orb 并发写同一个 Profile 的实时合并（保持现有的独占租约加只读/接管）、经蓝牙的 passkey、多人共享驱动、orb 全局代理、项目级代理覆盖。
7. **浏览器中继（Chrome 扩展）保持不变**，文档里写清两者的区别。

由上面的决策推出、本文直接定下的细则：

- **端口**：常量 `DefaultBrowserProxyAddr = "127.0.0.1:7824"`，环境变量 `ORYN_BROWSER_PROXY_ADDR` 可覆盖（测试用 `127.0.0.1:0`）。这个端口进 `reservedPort`。
- **新策略文件**改为独立的 `images/orb/chromium-policy.json`，由 Dockerfile `COPY` 进镜像，权限 0644、属主 root。内容：
  ```json
  {
    "ExtensionInstallBlocklist": ["*"],
    "ProxySettings": {
      "ProxyMode": "fixed_servers",
      "ProxyServer": "http://127.0.0.1:7824",
      "ProxyBypassList": "<local>;localhost;127.0.0.1;[::1]"
    },
    "QuicAllowed": false,
    "WebRtcIPHandling": "disable_non_proxied_udp",
    "MaxConnectionsPerProxy": 99
  }
  ```
  - `MaxConnectionsPerProxy` 的理由：所有连接都经同一个「代理服务器」，Chromium 默认每个代理只开 32 条连接。
  - `WebRtcIPHandling` 必须静态写死，所以**直连模式下 WebRTC 同样不走 UDP**（见「风险」）。
- **失败关闭的含义**：
  - orbd 收到第一次下发之前，转发器处于 `unconfigured`，桌面 Chromium 的连接一律回 503。
  - 代理模式下，link 不在、上游拨不通、认证失败时，回 502 或 504，**从不改走直连**。
- **代理凭据的形态**：
  - 输入是一个 URL，可以内嵌 `user:pass@`。服务端解析后把凭据另存为密文。
  - 响应只返回去掉凭据的 URL，加一个 `hasCredentials`。
  - 日志和事件中绝不出现带凭据的 URL。
- **删除仍被引用的代理**：只要还有 Profile 绑定它，或者还有未删除的 orb 用它做临时覆盖，就回 409 `proxy_in_use` 并列出引用方。不做级联改直连，这也是失败关闭。
- **临时覆盖存在哪里**：存在 `orb_desktops` 上（桌面和 Profile 绑定都按 orb 存，同一台 orb 上的线程共用）。
  - 列 `proxy_override`：NULL 表示跟随 Profile，空串表示直连，`bpx_…` 表示指定代理。
  - 主人改回「跟随 Profile」，或 orb 删除时才清掉；切换 Profile 不清。
- **agent 的权限边界**：
  - agent 只能经 `oryn profile use` 间接改变出口：新 Profile 绑定的代理生效，前提是没有临时覆盖。
  - agent 不能直接改代理，也不能改临时覆盖。
- **站点数的口径**：
  - 持久 Cookie，去掉分区 Cookie：带 `partitionKey` 的，以及出现 `partitionKeyOpaque` 字段的（不论真假；Chromium 对分区键不可序列化的 Cookie 只给这个字段，nonce 分区时它可能是 `false`）。不分区的 Cookie 两个字段都没有（Chromium 158 实测）。
  - 域名去掉开头的点之后取 `publicsuffix.EffectiveTLDPlusOne`；取不到的（IP 字面量、本身就是公共后缀）按原样算一个。
  - 统计去重后的个数。NULL 表示未知。

## 决策记录（2026-12-04 主人确认：以下各条全部按建议执行）

> D5 的前提由 S1 验证：若 S1 证实不了按进程归属，备选 A / B 需要主人重新拍板，不能自行选用。

- **D1 所选代理不可达时怎么办。** 建议失败关闭：不退回直连，Chromium 显示连接失败。
  - 原因记在 orbd 的转发器状态里，经 `desktop.state` 上报：错误码（`proxy_unreachable` / `proxy_auth_failed` / `proxy_refused` / `tunnel_limit` / `link_down`）、说明、时间。
  - 桌面面板的出口项显示红点和原因，`oryn orb desktop status` 的 `proxy` 行带上同一个错误。
  - 下一条隧道成功后清除错误。
- **D2 全局助手对代理的权限。** 建议：
  - `listBrowserProxies` 为 read（响应里本来就没有凭据）；
  - `testBrowserProxy` 为 write（只回出口 IP 与延迟）；
  - `createBrowserProxy`、`updateBrowserProxy`、`deleteBrowserProxy` 为 deny(`denyCredential`)；
  - `setOrbDesktopProxy` 为 write 加 `guardOrb`；
  - `updateBrowserProfile` 加 `ConfirmWhen`：请求体带 `proxyId` 或 `agentSelectable` 时改走确认卡。理由是这两项分别会改变主人登录态的出口，以及给 agent 授予权限。
- **D3 全自动 orb 能否让 agent 选用 Profile。** 建议沿用 SSH 的先例。
  - `orbs.automation = 1` 的 orb 上，`oryn profile use <名称>` 回 `automation_orb`，只允许 `oryn profile none`。
  - 这类 orb 来自 GitHub 触发、项目级定时、webhook，入口可能是不可信输入。
  - 主人仍然可以在界面上给这类 orb 手动选 Profile。
  - 备选：给 Profile 另加一个「允许全自动线程」开关（需要迁移和界面）。
- **D4 代理模式下目标地址的限制。** 建议 orynd 在拨上游之前拒绝下面这些目标，回 `target_denied`：
  - 非公网的 IP 字面量（复用 `publicAddr` 的判定）；
  - `localhost` 和 `*.localhost`；
  - 单标签主机名；
  - 后缀为 `.local`、`.internal`、`.lan`、`.home.arpa` 的主机名。

  理由：避免 agent 借主人的家宽代理访问代理所在的内网（路由器、NAS）。残余风险是公网域名解析到内网 IP 时挡不住（解析发生在上游代理那里）。备选：不限制。
- **D5 非桌面 Chromium 的流量归属。** 受管策略对 orb 内所有读 `/etc/chromium/policies` 的 Chromium 都生效：设计预览，可能还有 agent 自己起的 Chromium 或 Playwright（S1 实测）。要做到「只代理桌面 Chromium」，转发器得认出连接是谁发的。
  - 建议：按连接来源归属。转发器用 `/proc/net/tcp` 找到对端端口对应的 socket inode，再只在桌面浏览器的进程组（组号等于浏览器 pid）里找持有这个 inode 的进程。
    - 找到 → 按当前模式处理；
    - 确定是别的进程 → 一律直连；
    - 查不出来 → 按桌面模式处理，宁可走代理也不漏到直连。
  - 前提是 S1 证实 Chromium 网络服务进程的 `/proc/<pid>/fd` 对 `user` 可读，并且单次查找 p99 < 2ms。
  - 如果 S1 不能证实：备选 A，orb 内所有走策略的 Chromium 跟随同一模式，并写进文档；备选 B，改用 `ProxyMode: system`，只给桌面 Chromium 的环境加 `https_proxy`。B 改变了已定决策 2，需要主人重新拍板。

## 方案

### 1. 数据与迁移

**`0090_browser_profile_meta.sql`（S2）**（原计划 0089，因上游 `0089_thread_work_states.sql` 顺延）：

```sql
-- M36：Profile 头像色、站点数（近似）、是否允许 orb 内 agent 选用
ALTER TABLE browser_profiles ADD COLUMN avatar_color     TEXT;                       -- red|orange|yellow|green|teal|blue|purple|pink；NULL = 按 id 自动
ALTER TABLE browser_profiles ADD COLUMN site_count       INTEGER;                    -- 最近一次独占保存时持久 Cookie 的 eTLD+1 数；NULL = 未知
ALTER TABLE browser_profiles ADD COLUMN agent_selectable INTEGER NOT NULL DEFAULT 0; -- 1 = orb 内 `oryn profile use` 可选
```

Down 依次 `DROP COLUMN`。

**`0091_browser_proxies.sql`（S4）**（原计划 0090，顺延）：

```sql
-- M36：浏览器出口代理。凭据 auth_enc = Box.Seal("browser-proxy/<id>", JSON{username,password})，永远不进 orb。
CREATE TABLE browser_proxies (
    id               TEXT    PRIMARY KEY,                 -- bpx_<ULID>
    name             TEXT    NOT NULL UNIQUE,             -- 1–40 字符，规则同 Profile 名
    scheme           TEXT    NOT NULL CHECK (scheme IN ('http', 'https', 'socks5h')),
    host             TEXT    NOT NULL,
    port             INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
    auth_enc         BLOB,                                -- NULL = 无凭据
    last_test_at     INTEGER,
    last_test_ip     TEXT,
    last_test_error  TEXT,                                -- 错误码
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
-- 不建外键（便于回滚，同 0014 的约定）；删除代理前由代码检查引用
ALTER TABLE browser_profiles ADD COLUMN proxy_id TEXT;     -- NULL = 直连
ALTER TABLE orb_desktops     ADD COLUMN proxy_override TEXT; -- NULL = 跟随 Profile；'' = 直连；bpx_… = 该代理
ALTER TABLE orb_desktops     ADD COLUMN proxy_state TEXT;    -- orbd 上报的转发器状态（OrbDesktopProxyState 的 JSON）；NULL = 未上报
```

**sqlc 查询**（`internal/store/queries/desktop.sql`，新增 `internal/store/queries/browser_proxies.sql`）：

- `SaveBrowserProfileRevision` 增加参数 `site_count sqlc.narg`，写 `site_count = COALESCE(sqlc.narg(site_count), site_count)`。
- 新增 `SetBrowserProfileSiteCount`，条件 `WHERE id AND holder_orb_id = @orb_id AND fence = @fence`。内容摘要不变、不产生新修订时用它。
- 新增 `UpdateBrowserProfileMeta`：`name`、`avatar_color`、`agent_selectable`、`proxy_id` 四个字段都用 narg，各自独立更新。
- 新增 `ListOrbDesktopsByProfile`：`profile_id = ?`，只取未删除的 orb。
- 新增 `ListOrbDesktopsUsingProxy`：`proxy_override = ?`，或者 `proxy_override IS NULL` 且所绑 Profile 的 `proxy_id = ?`。
- 新增 `SetOrbDesktopProxyOverride` 和 `SetOrbDesktopProxyState`。
- 代理 CRUD：`Create`、`Get`、`List`、`Count`、`Update`、`Delete`、`SetBrowserProxyTest`。
- 引用计数：`CountProfilesByProxy`、`CountOrbOverridesByProxy`，后者只计 orb 未删除的。

### 2. 控制面

**新包 `internal/browserproxy`**。只依赖 `store`、`secrets`、`orbs`，被 `server` 装配；`desktop` 经回调通知它，不直接 import 它。

- 构造：`New(cfg Config, st *store.Store, o *orbs.Service) (*Service, error)`。`Config{Box *secrets.Box; Settings config.BrowserProxy; Dial func(ctx, network, addr string) (net.Conn, error)}`，其中 `Dial` 是测试钩子。
- CRUD：
  - `List(ctx) ([]apigen.BrowserProxy, error)`
  - `Create(ctx, apigen.BrowserProxyCreate) (apigen.BrowserProxy, error)`
  - `Update(ctx, id string, apigen.BrowserProxyPatch) (apigen.BrowserProxy, error)`
  - `Delete(ctx, id string) error`
  - `Test(ctx, id string) (apigen.BrowserProxyTestResult, error)`
- URL 解析：`parseProxyURL(s string) (scheme, host string, port int, user, pass string, err error)`。
  - 只接受 `http`、`https`、`socks5h`。写成 `socks5` 时回 400，提示改用 `socks5h`（目标域名一律交给代理解析）。
  - 端口必须显式给出。不允许 path、query、fragment。
  - 用户名和密码各不超过 255 字节（RFC 1929 的上限）。
  - 上游地址可以是内网地址：它由主人配置，控制面要拨得到。
  - 上限 50 条代理，超出回 409 `proxy_limit`。
- `Update` 的语义：
  - `url` 带 userinfo → 替换凭据；
  - 不带 userinfo → 保留原凭据，除非 `clearCredentials: true`；
  - 任何改动都会对 `ListOrbDesktopsUsingProxy` 列出的 orb 执行 `Apply`。
- `Delete`：先检查引用计数，有引用就回 409 `proxy_in_use`，响应带 `profiles[]` 与 `orbs[]`（id 和名称）。
- **上游拨号**：`dialUpstream(ctx, p db.BrowserProxy, target string) (net.Conn, error)`，超时取 `browser_proxy.dial_timeout`。
  - `http`：TCP 连接后发 `CONNECT target HTTP/1.1`，有凭据时带 `Proxy-Authorization: Basic`。
  - `https`：先 TLS 连接代理（系统根证书，SNI 用代理主机名），再发同样的 CONNECT。
  - 回应映射：200 建立隧道；407 → `proxy_auth_failed`；其它状态 → `proxy_refused`，附状态码；拨号或 TLS 失败、超时 → `proxy_unreachable`。
  - `socks5h`：`golang.org/x/net/proxy.SOCKS5("tcp", hostport, &proxy.Auth{…}, forward)`，目标按域名发送。认证失败 → `proxy_auth_failed`；SOCKS 回复码非 0 → `proxy_refused`。
  - 一律不读环境变量里的代理配置。
- **测试连通** `Test`：经 `dialUpstream` 连到 `browser_proxy.ip_echo_url` 的 `host:443`，做 TLS 加 HTTP GET。
  - 正文里有 `ip=` 行就取它，否则把去掉首尾空白的整个正文当 IP 解析。
  - 返回 `{ok, exitIp?, latencyMs, error?{code,message}}`，同时写 `last_test_*`。
  - 整体上限 20s。
- **有效配置**：`Effective(ctx, orbID) (apigen.LinkCtlDesktopProxyParams, *db.BrowserProxy, error)`。
  - `proxy_override` 非 NULL：空串表示直连，`bpx_…` 表示该代理，来源记 `override`；
  - 否则看 `orb_desktops.profile_id` 所绑 Profile 的 `proxy_id`：有值就用它，来源记 `profile`；
  - 否则直连，来源记 `default`。
  - 覆盖或绑定指向的代理已经不存在时（理论上会被 409 挡住）：按 `proxy` 模式下发，但不给代理名；orynd 拒绝时回 `proxy_missing`，失败关闭。
- **下发**：`Apply(ctx, orbID) error` 计算有效配置后：
  - 经 `orbs.SendDesktopProxy` 发 ctl `desktop.proxy`；
  - 同时 `closeOrbTunnels(orbID)`，关掉控制面这边该 orb 的全部隧道。
  - orb 不在线时只记日志，下次 hello 会再下发。
  - `ApplyProfile(ctx, profileID)` 对 `ListOrbDesktopsByProfile` 列出的 orb 逐台调用 `Apply`。
- **流服务**：`ServeStream(ctx, orbID string, h link.StreamHeader, st *link.Stream)`，注册在 `link.StreamBrowserProxy = "browser_proxy"`。
  1. 读出 orb。拒绝的情形（回 `not_allowed`）：`Kind != "orb"`、`Coordinator`、`Box`、hello 不含 `browser-proxy`。
  2. 解析 `h.Target`（`host:port`，端口 1–65535，主机名小写）。
  3. 取有效配置。直连 → 回 `proxy_off`。
  4. 按 D4 检查目标。
  5. 预留隧道额度：每台 orb `max_tunnels_per_orb`，全局 `max_tunnels`。不足 → `tunnel_limit`。
  6. `dialUpstream`。
  7. 回一行 JSON：成功 `{"ok":true}`，失败 `{"ok":false,"code":"…","message":"…"}`。
  8. 双向转发，空闲 `tunnel_idle` 后回收。
- **隧道额度与空闲回收**：把 `internal/egress/tunnel.go` 的 `tunnelBudget`、`tunnelSet`、`tunnel` 抽成导出的 `internal/nettunnel`，egress 与 browserproxy 共用，不另写一套。按 orb 维护 `map[orbID]*nettunnel.Set`，`closeOrbTunnels` 调 `Set.Close` 后再换一个新的 Set。
- **`orbs` 包**：
  - 新增 `FeatureBrowserProxy = "browser-proxy"`。
  - 新增 `SendDesktopProxy(ctx, orbID string, p apigen.LinkCtlDesktopProxyParams) error`，10s，写法同 `SendProfileMode`；hello 不含该特性时回 `ErrOrbdOutdated`。
  - 新增 `SetDesktopProxyResolver(func(ctx, orbID string) (apigen.LinkCtlDesktopProxyParams, error))`。
  - `onHello` 在 `portalConfigure` 之后、`close(l.prepared)` 之前，对含 `browser-proxy` 的普通 orb 同步下发一次。resolver 为 nil 时下发直连；resolver 出错时不下发，转发器保持 `unconfigured`（失败关闭）并记 warn。这样 setup 脚本运行之前出口就已经定好。
  - `DesktopView`（`orbs/desktop.go:319`）给 `OrbDesktop` 加 `proxy` 字段：从 `orb_desktops` 读覆盖与 `proxy_state`，再结合有效配置。
  - `applyDesktop` 把 `desktop.state` 里的 `proxy` 写进 `proxy_state`。
- **`desktop` 包**：
  - `Config` 增加 `BindingChanged func(ctx context.Context, orbID string)`。`SetOrbProfile` 成功后、`DeleteBrowserProfile` 改动了只读使用者的绑定之后调用它，由 server 接到 `browserproxy.Apply`。
  - `Rename` 换成 `Update(ctx, id string, patch apigen.BrowserProfilePatch) (apigen.BrowserProfile, error)`，所有字段都是可选的。`proxyId` 变化时调用 `Config.ProfileProxyChanged(ctx, profileID)`，接到 `ApplyProfile`。
  - `checkinLocked` 读响应头 `X-Oryn-Profile-Sites`：非负整数才采用，没有或非法时视为未知。
    - 有新修订时，随 `SaveBrowserProfileRevision` 一起写入；
    - 内容摘要不变时，只要计数与库里不同，就调 `SetBrowserProfileSiteCount`。
  - `view` 输出 `avatarColor?`、`siteCount?`、`agentSelectable`、`proxyId?`、`proxyName?`。
  - 新增 ctl 请求处理器，在 server 里用 `HandleRequest` 注册：
    - `OnProfileList(ctx, orbID string, params json.RawMessage) (any, error)`
    - `OnProfileUse(ctx, orbID string, params json.RawMessage) (any, error)`
- **`OnProfileUse` 的规则**（参数 `LinkCtlProfileUseParams{threadId, name, readonly}`，`name` 为空串 = `none`）：
  1. `threadId` 必须是本 orb 上未归档的线程。
  2. 桌面控制状态为 `user` 或 `ask` → `control_user`（不在主人操作时把浏览器关掉）。
  3. `name` 非空时，按名字找 Profile：找不到，或 `agent_selectable = 0` → `profile_not_allowed`，两种情况措辞相同，不泄露是否存在。
  4. 按 D3：automation orb → `automation_orb`。
  5. 不带 `readonly`，而目标被另一台 orb 独占 → `profile_in_use`。消息里不带对方线程的标题和 id（与标记文件「不记接管方」的原则一致），提示改用 `--readonly`，或请主人在界面上接管。**这条路径永远不会以 `takeover` 调用。**
  6. 调 `SetOrbProfile(ctx, orbID, id, exclusive|readonly)`，再调 `SetBrowser(ctx, orbID, true)`，等到 DevTools 就绪才返回。
  7. 写事件 `profile.agent_selected`，detail 为 `{threadId, mode}`；`none` 时 `profile_id` 记原 Profile。
  8. 返回 `LinkCtlProfileUseResult{profile?{name, mode}, browser, proxy}`。
- **`OnProfileList`**：返回 `agent_selectable = 1` 的 Profile，加上本 orb 当前的 Profile（即使它不允许 agent 选用）。每项给 `name`、`current`、`mode?`、`inUse`（被别的 orb 独占）、`siteCount?`、`proxyName?`。不带持有方信息。
- **审计**：`BrowserProfileEvent` 枚举增加 `profile.agent_selected`。代理的增、删、改、测试只写 slog，不新建表。

### 3. orbd

**新文件 `internal/orbdrt/browserproxy.go`**：

- 监听：`listenBrowserProxy() net.Listener`。失败只记 warn，不上报特性。此时策略指向一个死端口，桌面 Chromium 断网，属于失败关闭。
- 服务：`serveBrowserProxy(ctx, ln)`，用 `http.Server` 承接。
  - `CONNECT host:port` → hijack → `dial` → 回 `200 Connection established` → 双向转发（读取已预读的缓冲，方法同 `egress/web.go` 的 `startTunnel`）。
  - absolute-form（`http://…`）→ `httputil.ReverseProxy`，Transport 的 `DialContext` 用同一个 `dial`，`Proxy: nil`，去掉 `Proxy-Connection` 与 hop-by-hop 头。
  - origin-form 请求 → 400。
- 状态：`proxyState{mode: unconfigured|direct|proxy; name, source string; gen uint64; lastErr *apigen.OrbDesktopProxyError}`。
- `dial(ctx, target string, origin connOrigin) (net.Conn, error)`：
  - `originOther`（确认是桌面以外的进程，D5）→ 直连；
  - `originDesktop` 与 `originUnknown` → 按当前模式处理。也就是代理开启时，查不出来源的连接**一律走代理，绝不直连**；直连模式下三态结果相同。
  - `unconfigured` → `errProxyUnconfigured`，CONNECT 回 503 并带头 `X-Oryn-Proxy-Error: proxy_unconfigured`。
  - `direct` → `net.Dialer{Timeout: 15s}`，DNS 由 orb 的解析器负责。
  - `proxy` → `openProxyStream`：`waitConn` 最多 10s，否则 `link_down`；`sess.Open` 流头 `{t: "browser_proxy", target}`；读应答行，期限 25s；`ok=false` 时记 `lastErr`。
  - 错误映射到 CONNECT 回应：502，超时 504，额度不足 503，并带 `X-Oryn-Proxy-Error`。
- `lastErr` 只在从无到有、从有到无、错误码变化时触发一次 `desktop.state`，避免刷屏。
- **切换时已有连接的处理**（回答决策 4 的要求）：
  - 每条隧道和每条 ReverseProxy 上游连接都按 `gen` 登记。
  - 收到 `desktop.proxy` 且 `(mode, name)` 有变化时，`gen++`，关闭旧 `gen` 的全部连接，包括直连的和经 link 的；控制面侧同时由 `closeOrbTunnels` 兜底。
  - 对 Chromium 来说：
    - 空闲的 keep-alive 连接和 HTTP/2 会话下次请求时经新出口重建；
    - 正在进行的请求失败（`ERR_CONNECTION_CLOSED` / `ERR_EMPTY_RESPONSE`）；
    - WebSocket 断开，由页面自行重连；
    - 下载中断，Chromium 可以从中断处续传，前提是服务端支持 Range。
  - 浏览器不重启，Cookie 与标签页都不变。
  - 界面在切换后提示「进行中的连接已断开，必要时刷新页面」。
- **来源归属**（D5 的建议方案）：`type connOrigin uint8`，取值 `originDesktop`、`originOther`、`originUnknown`；`attributeConn(remote *net.TCPAddr) connOrigin`。
  - 用 `NETLINK_SOCK_DIAG`（`SOCK_DIAG_BY_FAMILY`，按 `127.0.0.1:<对端端口> → 127.0.0.1:7824` 四元组精确查询）拿到客户端 socket 的 inode；复用一个 netlink 套接字、互斥锁下串行查询（S3 实测：每次新建套接字时并发查找会等 Go 运行时加开线程）；sock_diag 不可用时退回读 `/proc/net/tcp{,6}`（每次读全表，慢）。再找持有 `socket:[inode]` 的进程：持有者在桌面浏览器进程组里 → `originDesktop`；**找到持有者且确认它不在该进程组** → `originOther`。
  - 接受连接时就开始判定（与读请求头并行），同一连接上的请求共用结果。
  - 下面这些一律是 `originUnknown`，不能当成 `originOther`：读 `/proc/net/tcp*` 或 `/proc/<pid>/fd` 失败（权限、`ENOENT`、进程已退出）；inode 没找到；持有者没找到（连接建立与扫描之间的竞态）；桌面浏览器正在启动、重启或刚退出（`launchBrowser` 到 DevTools 就绪之间、以及退出后 5s 内）。
  - 桌面进程组持有的 socket inode 建成共享索引：先查索引；未命中时在互斥锁下重扫进程组成员的 fd 重建索引（并发查找排队等同一次重扫，扫完大多直接命中），仍未命中再刷新成员列表重建一次，还不中才全量扫描确认是不是别的进程，判不出落到 `originUnknown`。
  - 成员列表只取网络服务进程（命令行含 `--utility-sub-type=network.mojom.NetworkService`，Chromium 的连接都由它发起），找不到时取全部成员；列表缓存 2s。
  - 每次 `originUnknown` 计数并随 `desktop.state.proxy` 上报（`unknownConns`），便于发现归属长期失效。
  - 测试用 `Config.ProcRoot`（默认 `/proc`）注入假的 procfs 目录。
- **ctl**：`runtime.go` 增加 `case string(apigen.MethodDesktopProxy)`，解析 `LinkCtlDesktopProxyParams{mode: direct|proxy, proxyName?, source}`，应用后返回 `LinkCtlOkResult`。桌面未启用时同样接受：转发器不依赖桌面，归属规则对所有非桌面来源都是直连。
- **特性检测**：`browserPolicyOK(path, port) bool` 读 `browserPolicyPath`（默认 `/etc/chromium/policies/managed/oryn.json`，`Config.BrowserPolicyPath` 可覆盖，供测试）。下面几项全都满足才在 hello 上报 `browser-proxy`：
  - `ProxyMode == "fixed_servers"`；
  - `ProxyServer` 的端口等于实际监听端口；
  - `QuicAllowed == false`；
  - `WebRtcIPHandling == "disable_non_proxied_udp"`。

  旧镜像、process provider 宿主机上的 orbd 不会上报，控制面据此显示 `unsupported`。
- `reservedPort` 加入转发器端口。
- `desktop.state` 增加 `proxy` 字段（`OrbDesktopProxyState`）。`desktop.status` 的结果通过 `State.Proxy` 带出。
- **站点数**：
  - `siteCount(cookies []byte) (int, error)` 放在 `desktopcdp.go`，口径见「已定决策」的细则。
  - 标记里的 `profileMarker` 增加 `Sites *int` 字段（`json:"sites,omitempty"`），存最近一次在浏览器运行时算出的值。
  - `refreshSites(ctx)`：浏览器在运行时，用 `liveCookies` 算一次并写入标记，上限 5s，失败只记日志。live 导出算完 Cookie 之后调用；`stopBrowserLocked` 在发 SIGTERM 之前、浏览器仍在运行时调用。所以 closed 导出、切换 Profile、手动停浏览器都会先刷新计数。
  - `handleProfileExport` 在 `WriteHeader` 之前写 `X-Oryn-Profile-Sites`；标记里没有值时不写这个头。

### 4. API（`schema/openapi.yaml`，然后 `make gen`）

**新增操作，共 6 个**：

| 方法与路径 | operationId | 请求 | 响应 |
|---|---|---|---|
| `GET /api/v1/browser-proxies` | `listBrowserProxies` | — | `BrowserProxyList` |
| `POST /api/v1/browser-proxies` | `createBrowserProxy` | `BrowserProxyCreate{name, url}` | `201 BrowserProxy` |
| `PATCH /api/v1/browser-proxies/{id}` | `updateBrowserProxy` | `BrowserProxyPatch{name?, url?, clearCredentials?}` | `BrowserProxy` |
| `DELETE /api/v1/browser-proxies/{id}` | `deleteBrowserProxy` | — | `204`；`409 ProxyInUseConflict` |
| `POST /api/v1/browser-proxies/{id}/test` | `testBrowserProxy` | — | `BrowserProxyTestResult` |
| `PUT /api/v1/orbs/{id}/desktop/proxy` | `setOrbDesktopProxy` | `OrbDesktopProxyPut{choice: follow\|direct\|proxy, proxyId?}` | `Orb` |

- `BrowserProxy` 的字段：`id`、`name`、`url`（不含凭据）、`scheme`、`hasCredentials`、`lastTest?{at, exitIp?, error?}`、`createdAt`、`updatedAt`。**没有任何返回凭据的字段。**
- `setOrbDesktopProxy`：
  - 先唤醒 orb，写库，再 `Apply` 并等 orbd 确认。
  - orbd 不支持 → 409 `orbd_outdated`，库不改。
  - 下发失败 → 502 `orbd_unreachable`，库保留新值，orbd 在下次 hello 时补上。
- **对现有结构的修改**：
  - `BrowserProfilePatch`：去掉 `required: [name]`，改成 `minProperties: 1`；字段为 `name?`、`avatarColor?`（8 色枚举或空串，空串表示自动）、`agentSelectable?`、`proxyId?`（空串表示解除绑定）。
  - `BrowserProfileCreate`：增加 `avatarColor?`。
  - `BrowserProfile`：增加 `avatarColor?`、`siteCount?`（int64，未知时省略，描述里写明是近似值）、`agentSelectable`（必填）、`proxyId?`、`proxyName?`。
  - `OrbDesktop`：增加 `proxy?: OrbDesktopProxy`，字段为：
    - `choice`：`follow | direct | proxy`；
    - `proxyId?`；
    - `effective{mode, proxyId?, proxyName?, source}`；
    - `applied`：orbd 上报的 `(mode, name)` 是否等于有效配置；
    - `supported`：hello 是否含 `browser-proxy`；
    - `error?{code, message, at}`。
- **link 协议**：
  - 新增 ctl 方法：`desktop.proxy`（orynd→orbd 请求）、`desktop.profile.list` 与 `desktop.profile.use`（orbd→orynd 请求，runner 的 link 拒绝）。
  - 新增结构：`LinkCtlDesktopProxyParams`、`LinkCtlProfileListParams` / `Result`、`LinkCtlProfileUseParams` / `Result`、`OrbDesktopProxyState`。
  - `LinkCtlDesktopStateParams` 增加 `proxy?`。
  - 新增流头 `LinkStreamBrowserProxy{t: browser_proxy, target}`。
  - hello 特性描述加上 `browser-proxy`（M36 起）。
  - `BrowserProfileEvent` 枚举增加 `profile.agent_selected`。
- **`internal/link/header.go`**：增加 `StreamBrowserProxy` 常量和 `StreamHeader.Target string`（`json:"target,omitempty"`）。
- **`internal/orbsock/orbsock.go`**：增加 `MethodProfileList = "profile.list"`、`MethodProfileUse = "profile.use"`。`threadsock.go` 的 `sockToCtl` 加两项，`profile.use` 的上限是 `profileUseTimeout = 4 * time.Minute`（`hookTimeout` 150s，加 `browserStartWait` 30s，再加余量）。
- **`internal/coord/apipolicy.go`**：按 D2 分级。`apipolicy_test.go:87` 的计数变为 read 144、write 91、confirm 65、deny 139。如果别的计划先合入、基数已经变了，就在当时的基数上 +1、+2、+0、+3。

### 5. 前端

- **`primitives.tsx` 的 `Menu`**：增加 `header?: ReactNode`，渲染在顶层菜单项之上，只出现在顶层，与 `footer` 对称。
- **新组件 `web/src/components/desktop/ProfileAvatar.tsx`**：
  - 显示名字的第一个字形（转大写）；
  - 颜色取 `avatarColor`，没有时用 `id` 的哈希在 `THREAD_COLORS` 里选；
  - 用 `.avatar` 加 `hueVar(threadHue(c))`。
- **`ProfileMenu.tsx`**：
  - 触发器里用 `ProfileAvatar` 代替浏览器图标。
  - 头部卡片：
    - 有 Profile 时：头像、名称、「已登录 N 个站点（约）」（`siteCount` 未知时不显示这一行，为 0 时显示「未登录任何站点」）、Manage 按钮；
    - 没有 Profile 时：「不使用 Profile」加一句说明。
  - 菜单项依次为：各个 Profile（带小头像）、「不使用 Profile」、「新建 Profile…」、「出口」子菜单、「立即保存」、「管理 Profile…」。
    - 「出口」子菜单是单选：「跟随 Profile（当前：X）」、「直连」、各个代理、「管理代理…」。
    - 出口有错误时，子菜单标签带红点，提示里写错误原因。
    - 选中后调用 `useSetOrbDesktopProxy`，成功后 toast 提示「进行中的连接已断开」。
    - `supported = false` 时整组置灰，标题提示「此 orb 镜像不支持出口代理」。
- **新组件 `ProfileManageDialog.tsx`**：
  - 改名；
  - 头像颜色（8 色加「自动」）；
  - 绑定代理（下拉：直连加各代理）；
  - 「允许 Agent 选用」开关，旁边写一句风险说明；
  - 删除：经 `confirmAction` 确认；409 时显示持有方。
  - 菜单头部的 Manage 和设置页每一行的「管理」共用这一个弹层，取代设置页原来的行内重命名，不保留两套做法。
- **新组件 `ProfileCreateDialog.tsx`**：从 `BrowserProfilesSettings.tsx` 的新建对话框抽出来，设置页和菜单共用。在菜单里新建成功后，会对本 orb 发起切换（照常走切换确认和冲突对话框）。
- **设置页**：
  - Profile 行增加头像、站点数、代理名、「Agent 可选」徽标。
  - 新增分组 `BrowserProxiesGroup.tsx`，放在同一页，不新增设置分区：列表、新增与编辑（`ProxyEditDialog.tsx`，URL 输入框里的密码用掩码显示，编辑时凭据留空表示保留，另有「清除凭据」）、删除（409 时列出引用方）、「测试」按钮（显示出口 IP 与延迟，或错误）。保存之后自动测试一次。
- **queries**（`web/src/api/queries.ts`）：
  - 新增 `useBrowserProxies`、`useCreateBrowserProxy`、`useUpdateBrowserProxy`、`useDeleteBrowserProxy`、`useTestBrowserProxy`、`useSetOrbDesktopProxy`；
  - 改名的 mutation 泛化为 `useUpdateBrowserProfile`。
- **mock**：`web/src/mock/desktop.ts` 补上述接口。
- **i18n**：`web/src/i18n/locales/{zh-CN,en}.json` 的 `deskPanel`、`browserProfiles` 两个命名空间补文案，加入设置搜索关键词「代理」「proxy」。

### 6. CLI

- **新文件 `cmd/oryn/profile.go`**：`oryn profile ls [--json]`、`oryn profile use <名称> [--readonly]`、`oryn profile none`。
  - 只能在 orb 内使用（`inOrb()`），在 orb 外打印「只能在 orb 内使用」，退出码 2。
  - 退出码：0 成功；1 被控制面拒绝（`profile_not_allowed`、`profile_in_use`、`control_user`、`automation_orb`、启动失败）；2 调用错误。
  - `profile_in_use` 的提示文字：`profile "<名>" is in use by another orb; run "oryn profile use <名> --readonly" for a read-only copy (changes are not saved), or ask the owner to take it over in Oryn`。
  - `use` 成功时打印三行：`profile <名> <exclusive|readonly>`、`browser running`、`proxy <…>`。
- **`cmd/oryn/orb_desktop.go`**：`desktopStatus` 多打印一行 `proxy`：
  - `proxy direct`
  - `proxy <名> (via profile|override)`
  - `proxy unconfigured`
  - `proxy unsupported`
  - 有错误时在后面追加 `error <code>: <message> (<RFC3339 时间>)`。
- **`internal/orbdrt/assets/oryn-orb.ts:66-70`**：桌面段加两条：
  - `oryn profile ls|use|none` 的用途与限制：只有主人允许的 Profile，占用时只能只读，命令在浏览器重启后返回；
  - `oryn orb desktop status` 的 `proxy` 行显示当前出口；出口出错时请主人检查代理，不要尝试绕过。

### 7. 配置

`orynd.yaml` 新增顶层段（`internal/config/config.go` 的 `Orynd` 加 `BrowserProxy BrowserProxy \`yaml:"browser_proxy"\``），默认值：

```yaml
browser_proxy:
  ip_echo_url: "https://www.cloudflare.com/cdn-cgi/trace"  # 测试连通用；必须是 https；正文取 ip= 行，否则整段当 IP
  dial_timeout: "15s"        # 拨上游代理与建隧道；1s–60s
  max_tunnels_per_orb: 128   # 16–512；须 ≥ 策略 MaxConnectionsPerProxy（99）
  max_tunnels: 1024          # ≥ max_tunnels_per_orb，≤ 8192
  tunnel_idle: "10m"         # ≥ 1m
```

校验写进 `config.go`，同步更新 `internal/coord/userdocs/reference/config/orynd-yaml.md`。

### 8. 文档

- `docs/protocol.md`：
  - M8 节：API 表、Profile 字段、新事件；
  - 端口表：`127.0.0.1:7824`；
  - ctl 方法与 `browser_proxy` 流；
  - hello 特性；
  - 限额：每台 orb 的隧道数、代理条数 50。
- `docs/features.md`：
  - 浏览器 Profile 一节：头像、站点数、Agent 选用；
  - 新增「浏览器出口代理」一节；
  - 中继一节（`:624-630`）补上与出口代理的对比：中继依赖主人在线的本机 Chrome，且要 agent 显式选用；出口代理全自动、凭据只在控制面、流量经控制面绕行；
  - 「出站代理凭据隔离」一段加入代理凭据。
- `docs/deploy.md` 第 7 节：F2 的新形态（策略仍然静态，内容改为固定的本地转发器）；上游代理必须能从控制面主机访问到；流量会经控制面绕一次。
- `internal/coord/userdocs/guide/workbench/browser-profiles.md`、`desktop.md`。
- 新增 `internal/coord/userdocs/reference/cli/profile.md`，并更新 `index.md`；`orb.md` 补上 `proxy` 行。
- `internal/coord/userdocs/security/credentials.md`：加入代理凭据一行。

## 步骤（每步单独提交，带测试）

1. **S1 Chromium 行为验证（探针）**
   - 新增 `images/orb/chromium-policy.json`（内容见「已定决策」的细则；本步还不接入 Dockerfile）。
   - 新增 `internal/orbdrt/browserproxy_probe_test.go`：
     - 只有设置了 `ORYN_M36_CHROMIUM=1`，并且 `/etc/chromium/policies/managed/oryn.json` 与该文件逐字节相同时才运行，否则 `t.Skip`；
     - 测试内用一个最小的记录型代理（CONNECT 加 absolute-form）监听 `127.0.0.1:7824`，起 headless Chromium，加上 `--log-net-log`。NetLog 只有浏览器正常退出才会写完整：经 DevTools `Browser.close` 关闭（SIGTERM 下 headless Chromium 会退出但不收尾 NetLog）。
   - 断言并记录以下各项：
     1. `https://m36.test/` 让代理收到 `CONNECT m36.test:443`，收到的是主机名而不是 IP。`.test` 本身不可解析，页面能加载就说明 Chromium 没有在本地做 DNS 解析；NetLog 里也没有针对 `m36.test` 及其子域的 `HOST_RESOLVER_MANAGER_JOB`（只有要查网络时才会建 Job）。阳性对照：不带点、命中 `<local>` 旁路而直连的 `m36probe`，在同样采集的 NetLog 里必须有解析 Job。经代理的目标出现在 `HOST_RESOLVER_MANAGER_REQUEST` 里是允许的：这类请求只查缓存和 hosts 文件（任务序列 `[4,9]`），不会发 DNS（见实施记录）。
     2. `http://m36.test/` 走 absolute-form。
     3. `ws://` 与 `wss://` 走 CONNECT。
     4. 用 `--origin-to-force-quic-on=127.0.0.1:<udp>` 让 Chromium 直接对回环源站发 QUIC（源站写 IP，`localhost` 会解析到 `::1`），该 UDP 端口收不到任何包（`QuicAllowed` 生效）。
     5. 用 `RTCPeerConnection` 配一个指向测试 UDP 监听（orb 的 eth0 地址）的 STUN 服务器：`createOffer` / `setLocalDescription` 正常完成（页面报告 `ice: started`，排除抛错后空跑），收集到的候选里没有 `srflx`，也没有带 eth0 IP 的 `host` 候选，UDP 监听收到 0 个包。
     6. `http://127.0.0.1:<p>/` 与 `http://localhost:<p>/` 不经过代理。
     7. 并发打开 60 条到不同主机的长轮询，代理上同时在线的连接数大于 32（`MaxConnectionsPerProxy` 生效）。
     8. 设计预览用的 headless Chromium 同样读取这份策略。
     9. D5 归属：在桌面浏览器进程组里找到持有代理对端 socket 的 pid，打印 `/proc/<pid>/fd` 是否可读和单次查找的 p99。另测两种情形并记录归属结果：(a) 浏览器重启：一边持续发请求一边 `kill` 桌面 Chromium 并立即重新拉起，重启窗口内所有连接的归属都是 `originDesktop` 或 `originUnknown`，没有一条是 `originOther`；(b) `/proc` 不可读：把 `ProcRoot` 指向一个权限 000 的目录，归属全部为 `originUnknown`。
     10. 如果 orb 里有 Playwright 自带的 Chromium，检查它是否读这份策略。
   - 验收：`sudo install -m0644 images/orb/chromium-policy.json /etc/chromium/policies/managed/oryn.json && ORYN_M36_CHROMIUM=1 go test ./internal/orbdrt/ -run TestBrowserProxyChromiumProbe -count=1 -v` 通过，验完恢复原策略文件。第 1–8 项必须全部通过，否则先调整策略再进 S3；第 9、10 项的结果用来定 D5。不带环境变量时 `go test ./internal/orbdrt/ -run TestBrowserProxyChromiumProbe` 显示 skip。
   - 第 4、5 项的阳性对照：装一份只把 `QuicAllowed` 改成 `true`、`WebRtcIPHandling` 改成 `default` 的策略（`jq '.QuicAllowed=true | .WebRtcIPHandling="default"' images/orb/chromium-policy.json`），以 `ORYN_M36_CONTROL=1` 再跑一次，必须通过：ICE 正常启动且有候选、STUN 端口与 QUIC 端口都收到 UDP 包。测试在对照模式下校验系统策略与正式策略只差这两个键，否则 skip。没有对照通过，第 4、5 项的「0 个包」不算证据。
2. **S2 Profile 元数据与站点数**
   - 迁移 `0090_browser_profile_meta.sql` 与对应 sqlc 查询。
   - orbd：`siteCount`、`refreshSites`、标记的 `Sites` 字段、`X-Oryn-Profile-Sites` 响应头。
   - 控制面：`checkinLocked` 入库；`Update` 取代 `Rename`，处理 `avatarColor` 和 `agentSelectable`，本步暂不处理 `proxyId`；`view` 输出新字段。
   - openapi：`BrowserProfile`、`BrowserProfileCreate`、`BrowserProfilePatch` 加字段，事件枚举加 `profile.agent_selected`；`apipolicy.go` 给 `updateBrowserProfile` 加 `ConfirmWhen`（判断 `agentSelectable`）。
   - 验收：
     - `go test ./internal/orbdrt/ -run 'TestSiteCount|TestProfileExportSites' -count=1`。用例覆盖：`a.example.co.uk` 与 `.b.example.co.uk` 计为 1；`x.github.io` 与 `y.github.io` 计为 2；分区 Cookie 不计；closed 导出在浏览器运行时先刷新计数；浏览器没运行时用标记里的值；标记里没有值时不写响应头。
     - `go test ./internal/desktop/ -run 'TestCheckinSiteCount|TestProfileUpdate' -count=1`。用例覆盖：没有响应头时保留旧值；内容不变但计数变了时更新；围栏不符时不写；颜色非法回 400；`agentSelectable` 往返。
     - `go test ./internal/coord/ -run TestAPIPolicy -count=1`、`make gen`、`make check-gen`、`make lint-spec` 都通过。
3. **S3 本地转发器（直连）与策略切换**
   - 新增 `internal/orbdrt/browserproxy.go`：监听、CONNECT 与 absolute-form、`unconfigured` 与 `direct` 两种模式、`gen` 切换时关闭旧连接、`reservedPort`、特性检测、`desktop.proxy` ctl、`desktop.state.proxy`；D5 按 S1 的结论实现。
   - 控制面：`orbs.FeatureBrowserProxy`、`SendDesktopProxy`、`SetDesktopProxyResolver`；`onHello` 在 resolver 为 nil 时下发直连。
   - Dockerfile 改为 `COPY` `images/orb/chromium-policy.json`（保留 `jq -e` 校验与 0644 权限）。
   - S1 的探针改为驱动真实的转发器。
   - openapi：`desktop.proxy`、`LinkCtlDesktopProxyParams`、`OrbDesktopProxyState`、hello 特性。
   - 验收：
     - `go test ./internal/orbdrt/ -run 'TestBrowserProxy' -count=1`。用例覆盖：`unconfigured` 回 503；直连 CONNECT 与 absolute-form 能通；切换模式后旧连接在 1s 内关闭；端口在 `reservedPort` 里，portal 拒绝它；策略不符时 hello 不带 `browser-proxy`；归属三态（用假 procfs）：持有者在进程组内 → `originDesktop`，确认在组外 → `originOther`，`/proc` 读失败、inode 缺失、持有者缺失、浏览器重启窗口 → `originUnknown`。
     - S5 补对应的代理模式断言：代理开启时 `originUnknown` 的连接经 link 走代理、**从不直连**（fake 直连拨号器记录调用次数为 0），`originOther` 才直连。
     - `go test ./internal/orbs/ -run 'TestHelloDesktopProxy' -count=1`：`desktop.proxy` 在 `prepared` 关闭之前发出，orbd 不支持时不发。
     - `go vet ./...`、`make check-gen` 通过。
     - 换上新镜像的 orb 里，桌面 Chromium 能正常打开 https 站点。
4. **S4 代理的增删改与测试连通**
   - 迁移 `0091_browser_proxies.sql` 与 sqlc 查询。
   - 新包 `internal/browserproxy` 的 CRUD、`parseProxyURL`、`dialUpstream`、`Test`。
   - `internal/nettunnel` 抽取，egress 改用它。
   - 配置段 `browser_proxy`。
   - openapi 的五个 `browser-proxies` 操作；`apipolicy.go` 加分级并改计数。
   - 验收：
     - `go test ./internal/browserproxy/ -count=1`。用例覆盖：URL 解析的合法与非法输入（`socks5` 被拒，没有端口被拒）；库里的 `auth_enc` 读出原始字节后不含明文用户名和密码；响应里没有凭据；`http`、`https`、`socks5h` 三种 fake 上游的认证成功与失败（407 以及 SOCKS 认证失败）都映射到正确的错误码；`Test` 能解析 `ip=` 与纯文本两种正文；被引用时删除回 409。
     - `go test ./internal/egress/ ./internal/nettunnel/ ./internal/config/ -count=1`。
     - `go test ./internal/coord/ -run TestAPIPolicy -count=1`、`make gen`、`make check-gen`、`make lint-spec` 通过。
5. **S5 代理模式：link 流与有效配置**
   - `link.StreamBrowserProxy` 与 `StreamHeader.Target`。
   - orbd 的 `openProxyStream` 与错误上报。
   - `browserproxy.ServeStream`、`Effective`、`Apply`、`ApplyProfile`、D4 目标检查。
   - `desktop` 的 `BindingChanged` / `ProfileProxyChanged` 回调，`proxyId` 的处理。
   - `setOrbDesktopProxy` 接口、`OrbDesktop.proxy` 视图。
   - `server.go` 的装配：`HandleStream`、resolver、两个回调。
   - 验收：
     - `go test ./internal/browserproxy/ -run 'TestServeStream|TestEffective|TestApply' -count=1`。用例覆盖：覆盖 > Profile 绑定 > 直连的优先级；直连时回 `proxy_off`；runner、协调宿主、box 被拒；D4 的各类目标；超出隧道额度；改代理或改绑定后旧隧道被关闭。
     - `go test ./internal/orbdrt/ -run 'TestBrowserProxyLink' -count=1`：用 harness 的 fake link 跑通转发器→流→fake 上游的整条链路；上游不可达时回 502 并带 `X-Oryn-Proxy-Error`，`desktop.state.proxy.error` 被置上，下一次成功后清除；link 断开时 10s 后回 `link_down`，不改走直连。
     - `go test ./internal/desktop/ ./internal/orbs/ ./internal/api/ -count=1`、`make check-gen`、`make lint-spec`、`go vet ./...` 通过。
6. **S6 orb 内 CLI 与 agent 可见性**
   - `desktop.profile.list` / `desktop.profile.use` 的 ctl 与 `OnProfileList` / `OnProfileUse`。
   - orbsock 的 `profile.list` / `profile.use` 与 `sockToCtl`（`profileUseTimeout`）。
   - `cmd/oryn/profile.go`；`orb_desktop.go` 的 `proxy` 行；`oryn-orb.ts` 的提示词。
   - 验收：
     - `go test ./internal/desktop/ -run 'TestProfileUse|TestProfileList' -count=1`。用例覆盖：不允许 agent 选用和不存在回同一个错误；被别的 orb 独占时回 `profile_in_use`，且绝不发生接管；`--readonly` 成功；automation orb 被拒（D3）；`control=user` 被拒；成功时浏览器在运行，并记下事件；列表不含持有方信息。
     - `go test ./cmd/oryn/ -run 'TestProfileCmd|TestDesktopStatusProxy' -count=1`：输出格式与退出码。
     - `go test ./internal/orbdrt/ -run TestSockProfile -count=1`。
7. **S7 前端**
   - `Menu.header`、`ProfileAvatar`、`ProfileMenu` 的头部卡片、「新建 Profile…」与「出口」子菜单、`ProfileManageDialog`、`ProfileCreateDialog`。
   - 设置页的 Profile 行和 `BrowserProxiesGroup` / `ProxyEditDialog`。
   - queries、mock、i18n。
   - 验收：在 `web` 下运行 `bun run check` 和 `bun run test` 都通过。
     - 新增 `ProfileMenu.test.tsx`：有站点数和站点数未知时的头部卡片；Manage 打开弹层；新建后发起切换；「出口」子菜单的单选和错误红点；`supported=false` 时置灰。
     - 扩展 `BrowserProfilesSettings.test.tsx`：代理的新增、编辑时留空保留凭据、测试结果展示、删除时 409 列出引用方。
8. **S8 文档**：按第 8 节更新各文档，并补 `features.md` 中继与出口代理的对比。
   - 验收：`go test ./internal/coord/ -count=1` 通过（userdocs 有嵌入与链接检查的话由它覆盖）；`make check-gen` 干净。

全部完成后跑一次 `go test ./internal/orbdrt/ ./internal/orbs/ ./internal/desktop/ ./internal/browserproxy/ ./internal/egress/ ./internal/api/ ./internal/coord/ ./cmd/oryn/`、`go vet ./...`，以及 web 下的 `bun run check` 和 `bun run test`。

## 风险

- **旧镜像与 process provider。** 策略文件在镜像里，hello 里没有 `browser-proxy` 的 orb 实际仍是直连。
  - 界面在这种情况下显示「此 orb 镜像不支持出口代理，浏览器直连」，`setOrbDesktopProxy` 回 409。
  - Profile 绑定的代理在这些 orb 上不生效，状态显示 `unsupported`。控制面无法替旧 orbd 失败关闭。
- **切换存在窗口期。** 从写库到 orbd 确认之间，新建的连接仍走旧出口。
  - 从代理切到直连：orynd 立即拒绝新流（`proxy_off`），所以是失败关闭。
  - 从直连切到代理：orbd 确认之前仍会直连，这是唯一会失败开放的窗口。缓解办法：接口等 orbd 确认后才返回；界面在 `applied=false` 时显示「生效中」。
- **WebRTC。** `disable_non_proxied_udp` 是静态的，直连模式下 WebRTC 也不走 UDP，音视频通话只能走 TURN/TCP，或者失败。这是为代理模式不泄露真实 IP 付出的固定代价，S1 会实测。
- **只允许 CONNECT 到 443 的上游。** 一律用 CONNECT 隧道，部分 HTTP 代理（例如 Squid 的默认配置）不允许 CONNECT 到 80 端口，此时普通 `http://` 站点会失败（`proxy_refused 403`）。文档会写明这一点。
- **延迟与流量。** 代理模式下流量先经 link 到控制面，再到上游代理。上游代理必须能从控制面主机访问到，所以「家里的代理」需要控制面在同一网络，或者通过可达的地址访问。
- **IP 变化引起的风控。** 切换出口后，同一组 Cookie 换了 IP，站点可能要求重新登录或二次验证。文档会提示。
- **转发器端口不是隔离边界。** orb 内任何进程都能连 `127.0.0.1:7824`。D5 的归属规则只决定由谁出口，挡不住拥有 root 的 agent 伪装来源。这与 F2「只防持久化」的定位一致。
- **站点数是近似值。** 第三方追踪 Cookie 会让数字偏高；登录态放在 localStorage 的站点不会被计入；只读副本显示的是最近一次独占保存时的值。
- **删除 Profile。** 只读使用者的绑定会被清空，有效出口退回直连（主人主动删除，接受）。删除确认框写明这一点。
- **D5 不可行时的退路**见 D5。退路 A 会让 Playwright 等其它 Chromium 跟随出口模式，可能与主人「只代理桌面 Chromium」的意图不符。
- **与 orb 热换计划的交叉。** 线程换 orb 时，`orb_desktops.proxy_override` 要和 Profile 绑定一起迁到新 orb，否则临时覆盖会丢失。这一点由热换计划负责处理，本计划只提供列和 `SetOrbDesktopProxyOverride`。

## 非目标

- 多台 orb 并发写同一个 Profile 的实时合并（保持独占租约加只读/接管）。
- 经蓝牙或 USB 的 passkey，多人共享驱动浏览器。
- orb 全局代理（`HTTP_PROXY` 等环境变量），以及非 Chromium 进程走代理。
- 项目级代理覆盖、按站点分流、PAC。
- 设计预览 Chromium 的出口选择（按 D5 它走直连）。
- agent 直接选代理、改临时覆盖、新建 Profile，或接管别的 orb 的独占租约。
- UDP 代理（SOCKS5 UDP ASSOCIATE），以及经代理的 QUIC / HTTP/3。
- 修补 `reservedPort` 不含 SSH 网关端口 7823 的现有缺口。
- 浏览器中继（Chrome 扩展）的任何改动。

## 实施记录

### S1 Chromium 行为验证（2026-12-04）

- 产物：`images/orb/chromium-policy.json`（内容与「已定决策」细则一致，未改动）、`internal/orbdrt/browserproxy_probe_test.go`（`TestBrowserProxyChromiumProbe`）。
- 运行环境：本 orb（Chromium 158.0.8127.88，Arch），桌面 Chromium 当时处于停止状态；没有可用的沙箱 provider，所以在本机临时替换策略文件，跑完立即恢复（恢复后核对文件仍是 `ProxyMode: direct`）。
- 运行方式（与原验收命令的出入）：包内测试的 TestMain 把假的 `chromium` 放在 `PATH` 最前面，探针改为固定用 `/usr/bin/chromium`（`ORYN_M36_CHROMIUM_BIN` 可覆盖）；先 `go test -c` 再在包目录下执行测试二进制：
  `sudo install -m0644 images/orb/chromium-policy.json /etc/chromium/policies/managed/oryn.json && (cd internal/orbdrt && ORYN_M36_CHROMIUM=1 /tmp/orbdrt.test -test.run TestBrowserProxyChromiumProbe -test.v)`，跑完 `sudo install` 回原文件。
- 结果：正式模式 `--- PASS: TestBrowserProxyChromiumProbe (15.08s)`；第 4、5 项的阳性对照（`ORYN_M36_CONTROL=1`）`--- PASS (7.84s)`。
  1. https 经 `CONNECT m36.test:443` 取到响应，代理收到的是主机名。NetLog（经 `Browser.close` 正常关闭后的完整文件）里没有任何解析 Job；阳性对照中直连的 `m36probe` 有 1 个解析 Job。
     - 计划原文是「没有任何 `HOST_RESOLVER` 事件」，按这个字面判据不通过：经代理的每个目标（`m36.test`、60 个 `h*.m36.test`、Chromium 自己的 `www.google.com` 等，共 64 种主机）都有一次 `HOST_RESOLVER_MANAGER_REQUEST`。这些请求的任务序列只有 `[4,9]`（只查缓存和 hosts 文件），会发 DNS 的解析是 `[4,9,0]` 并另建 Job。
     - strace 全程（`connect` / `sendto` / `sendmmsg`）没有任何发往 `127.0.0.11:53` 的调用；唯一的 `8.8.8.8:53` 是用于选择源地址的 UDP `connect`，没有发包。可解析的 `www.google.com` 也在这类请求里立即得到 `ERR_NAME_NOT_RESOLVED`。
     - 结论：这些请求不产生 DNS 流量，所以判据改为「没有解析 Job」，并用会真正发 DNS 的直连主机做阳性对照。
  2. http 走 absolute-form。
  3. `ws://` 与 `wss://` 都打开，走 `CONNECT m36.test:80` / `:443`。
  4. 强制 QUIC 的回环源站：正式策略下收到 0 个 UDP 包；对照策略（仅 `QuicAllowed=true`）下收到 6 个。最初的版本用 Alt-Svc 宣告加 `localhost` 源站，对照策略下也是 0 个包（`localhost` 先解析到 `::1`），那一版的「0 个包」不构成证据，已改为现在的写法。
  5. WebRTC：两种模式下 ICE 都正常启动（`ice: started`）。正式策略下候选为空，STUN 监听（eth0 地址）收到 0 个 UDP 包；对照策略（仅 `WebRtcIPHandling=default`）下有 1 个 `host` 候选（mDNS 名），STUN 端口收到 4 个 UDP 包。
  6. `127.0.0.1` 与 `localhost` 直连源站，没有经过代理。Chromium 自身的后台请求（`www.google.com`、`accounts.google.com`、`clients2.google.com` 时间同步）照常经代理，属预期。
  7. 60 个长轮询全部完成，代理上同时在线连接峰值 65（`MaxConnectionsPerProxy` 生效）。
  8. 设计预览同款 headless 参数的 Chromium 同样读取策略、经代理。
  9. 归属：桌面连接 70 条全部判为 `desktop`，0 条 `other`、0 条 `unknown`；桌面连接单次查找 p99 **0.99–1.48ms**（< 2ms，多次运行）；测试进程自己的连接判为 `other`；浏览器重启（杀掉后立即重新拉起）期间 114 条连接全部 `desktop`；`/proc` 不可读时判为 `unknown`。
  10. 本机没有 Playwright 自带的 Chromium。
- 过程中修正的归属实现（已写回第 3 节）：最初每次查找都读 `/proc/net/tcp` 全表并扫描所有进程的 fd，并发 60 条时桌面连接 p99 为 18–36ms，且有 2 条因竞态判成 `unknown`；改用 sock_diag 精确查询 inode、只扫网络服务进程、共享 inode 索引后降到 1.02ms，`unknown` 消失。
- 结论：第 1–8 项全部通过，第 4、5 项有阳性对照，可以进入 S3；D5 的前提（`/proc/<pid>/fd` 对 `user` 可读、p99 < 2ms）成立，按建议方案实现「只有桌面 Chromium 跟随所选出口」。

### S2 Profile 元数据与站点数（2026-12-04）

- 迁移 `0089_browser_profile_meta.sql`；sqlc：`CreateBrowserProfile` 带 `avatar_color`，`RenameBrowserProfile` 换成 `UpdateBrowserProfileMeta`（`avatar_color` 传空串清回 NULL），`SaveBrowserProfileRevision` 带 `site_count`，新增 `SetBrowserProfileSiteCount`。
- orbd：`siteCount`、`recordCookieSites`、`refreshSites`（`desktopcdp.go`），标记 `sites`，导出头 `X-Oryn-Profile-Sites`；只对独占绑定计数。
- 控制面：`desktop.Service.Create` 改收 `apigen.BrowserProfileCreate`，`Update` 取代 `Rename`；`checkinLocked` 读头入库。
- openapi：新增枚举 `BrowserProfileAvatarColor`（`x-enum-varnames` 为 `BrowserProfileAvatarColorRed` 等，避免生成 `Red`、`Blue` 这类裸常量名）；`BrowserProfilePatch` 本步只加 `avatarColor`、`agentSelectable`，`proxyId` 与 `BrowserProfile.proxyId/proxyName` 留到 S4/S5 和代理一起加（没有处理逻辑的字段不提前暴露），`apipolicy` 的 `ConfirmWhen` 届时再加 `proxyId`。
- 前端只补了生成类型要求的 `agentSelectable` 字段（mock 与测试数据），界面改动在 S7。
- 验收：`go test ./internal/orbdrt/ -run 'TestSiteCount|TestProfileExportSites'`、`go test ./internal/desktop/`（含 `TestCheckinSiteCount|TestProfileUpdate`）、`go test ./internal/coord/`、`go test ./internal/api/ -run 'Profile|Desktop'`、`go test ./internal/store/`、`make lint-spec`、`make check-gen`、`cd web && bun run check` 通过。

### S3 本地转发器（直连）与策略切换（2026-12-04）

- orbd：新文件 `internal/orbdrt/browserproxy.go`。
  - 监听 `DefaultBrowserProxyAddr`（`ORYN_BROWSER_PROXY_ADDR` 覆盖；`Config.BrowserProxyAddr`），只在普通 orb 上运行（协调宿主、runner、沙箱没有），不依赖桌面；监听失败只 warn。
  - `http.Server` 承接 CONNECT（hijack 后先把预读字节写给上游，再双向转发）与 http absolute-form（`httputil.ReverseProxy`，`Proxy: nil`、`DisableCompression`，不加 `X-Forwarded-*`）；origin-form 与 https absolute-form 回 400。
  - 状态 `unconfigured|direct`，`gen` 切换：(mode, name) 变化时 `gen++`、清 `lastErr`、关闭旧 gen 的跟随出口连接；只换 `source` 只上报不断开。拨号与登记之间换了出口的连接作废（`proxy_switched`）。
  - `lastErr` 机制（`noteResult`）：带 `report` 的 `proxyError` 记入，跟随出口的拨号成功即清除，只在出现、消失、换码时触发 `desktop.state`；S3 里没有会记入的错误码，S5 的上游错误直接用它。
  - ctl `desktop.proxy`（runner 回 `not_supported`）；`reservedPort` 含转发器端口；`browserPolicyOK` 决定 hello 是否带 `browser-proxy`；`desktop.state.proxy` 经 `desktop.snapshotLocked` 带出（`desktop.status` 随之带出），`desktop.proxyBrowser()` 给出进程组号与不稳定窗口（`starting` 期间、`exitedAt` 后 5s）。
  - D5 归属：`connAttributor.attributeConn`，`Config.ProcRoot` 注入假 procfs（此时不走 sock_diag，只读其中的 `net/tcp{,6}`）。
- 控制面：`internal/orbs/desktopproxy.go` 的 `FeatureBrowserProxy`、`SendDesktopProxy`、`SetDesktopProxyResolver`（类型 `DesktopProxyResolver`）；`onHello` 在 `portalConfigure` 之后、`close(l.prepared)` 之前对普通 orb 同步下发。
- 镜像：Dockerfile 改为 `COPY --chmod=0644 chromium-policy.json /etc/chromium/policies/managed/oryn.json`，随后 `jq -e` 并校验属主 `root:root`、权限 644；构建上下文是 `scripts/build-orb-image.sh` 组装的扁平目录，脚本同步把 `images/orb/chromium-policy.json` 复制进去。
- 探针 `TestBrowserProxyChromiumProbe` 改为驱动真实转发器（直连拨号经测试路由指到本地源站，归属用生产的 `attributeConn` 计时），源站、UDP、NetLog 的断言与阳性对照不变；同时在线连接数改用 `ConnState` 计，只计 http 连接（被劫持的隧道不计）。
- openapi（只动 link 部分）：`desktop.proxy` 方法、`LinkCtlDesktopProxyMode`、`LinkCtlDesktopProxyParams`、`OrbDesktopProxyMode`、`OrbDesktopProxySource`、`OrbDesktopProxyError`、`OrbDesktopProxyState`、`LinkCtlDesktopStateParams.proxy`、hello 特性 `browser-proxy`。三个新枚举都写了 `x-enum-varnames`：新增值 `proxy` 与 `SecretMode` 撞名时生成器会把已有的 `apigen.Proxy`、`apigen.Env` 改名，`cmd/oryn` 编译不过。之后再加含 `proxy`、`direct`、`default` 等值的枚举（如 S5 的 `choice`）同样要写。
- 与计划的出入：
  - `mode=proxy`：本步回 `invalid_params`，同时把转发器转为 `unconfigured`（失败关闭），不留在旧出口上；S5 实现后去掉。
  - 切换只关闭跟随出口的连接（桌面与判不出来源的）；确认是别的进程的连接一律直连、与出口无关，不随切换断开。http 上游按来源分两个 `Transport`，避免别的进程留下的直连 keep-alive 被桌面请求复用。
  - 直连拨号失败回 502/504，不带 `X-Oryn-Proxy-Error`（不是出口配置的问题）；该头只用于 `proxy_unconfigured`、`proxy_switched` 与 S5 的上游错误码。
  - 真机探针发现两处延迟，实现与 S1 版不同：(1) sock_diag 每次新建套接字时，一批连接同时到达会让各自阻塞在系统调用里的查找等 Go 运行时加开线程，这一轮查找约 9ms；改为复用一个套接字、互斥锁下串行查询（应答超时 1s，出错重建，退回 `/proc/net/tcp`）。(2) 在第一个请求到达时才判来源会让一批请求同时排队（p99 5–16ms）；改为接受连接时（`ConnContext`）就在单独的协程里判，与读请求头并行，处理请求时等结果。
  - `docs/deploy.md` 第 7 节仍写着「代理固定直连」，按计划留给 S8。
- 验收：
  - `go test ./internal/orbdrt/ -run 'TestBrowserProxy' -count=1` 通过（`-race -count=5` 也通过）：`TestBrowserProxyUnconfigured`、`TestBrowserProxyDirect`、`TestBrowserProxySwitchClosesConns`、`TestBrowserProxyOtherDirect`、`TestBrowserProxyReservedPort`、`TestBrowserProxyPolicyFeature`、`TestBrowserProxyLastErr`、`TestBrowserProxyAttribution`（假 procfs 三态）、`TestBrowserProxyAttributionRealProc`、`TestBrowserProxyDesktopState`。
  - `go test ./internal/orbs/ -run 'TestHelloDesktopProxy' -count=1` 通过（含 `TestHelloDesktopProxyEligible`）。
  - `go test ./internal/orbdrt/ ./internal/orbs/ -count=1`：`orbs` 通过；`orbdrt` 只有本 orb 上原本就失败的 `TestComputerStartReturnsDefs`、`TestSetupGhConfig`（orb 环境的 `GH_CONFIG_DIR` 等变量）与 `TestRunnerWhoamiRejected`（本机 orbd 占着 7811）。
  - `go vet ./...`、`make lint-spec`（3 条既有 warning，均在 `LinkCtlSetupRunParams`）、`make check-gen` 通过。
  - 真机探针（桌面 Chromium 停止时，临时装上新策略，跑完恢复，恢复后核对为 `ProxyMode: direct`）：连续 4 次 `--- PASS`，桌面连接 70 条全部 `desktop`，单次查找 p99 1.12–1.22ms，同时在线 http 连接峰值 62，重启期间 114 条全部 `desktop`。同一环境下 S1 原版探针 p99 1.03–1.24ms。
  - 「换上新镜像的 orb 里桌面 Chromium 能正常打开 https 站点」需要构建镜像（本 orb 没有 Docker），未做。

### S4 代理的增删改与测试连通（2026-12-04）

- 迁移 `0090_browser_proxies.sql`（内容同第 1 节）；sqlc：新增 `internal/store/queries/browser_proxies.sql`（`Create/Get/List/Count/Update/DeleteBrowserProxy`、`SetBrowserProxyTest`、`CountProfilesByProxy`、`CountOrbOverridesByProxy`，以及组 409 体用的 `ListProfilesByProxy`、`ListOrbOverridesByProxy`），`desktop.sql` 新增 `ListOrbDesktopsByProfile`、`ListOrbDesktopsUsingProxy`、`SetOrbDesktopProxyOverride`、`SetOrbDesktopProxyState`（后两个是 upsert：orb 可能还没有 `orb_desktops` 行）。`UpdateBrowserProfileMeta` 未加 `proxy_id`，留给 S5。
  - sqlc 的 sqlite 解析在查询块的注释里遇到多字节字符（如 `…`）会把参数位置算错，查询文件的注释只用 ASCII。
- `internal/nettunnel`：`Budget`（共享额度，`NewBudget`/`InUse`/`Max`/`SetMax`）、`Set`（字段 `Max`、`Idle`、`Budget` 在首次 `Reserve` 前赋值；`Reserve`/`Count`/`Close`）、`Tunnel`（`Release`/`Run`）。egress 改用它：每个代理 `newTunnelSet()`（32 条、10 分钟、计入进程全局 512），`Handler.tunnels`、`PublicProxy.tunnels` 改为 `*nettunnel.Set`，行为不变；egress 的隧道测试只改了访问方式。
- `internal/browserproxy`：`New`、`List/Create/Update/Delete/Test`、`parseProxyURL`、`dialUpstream`、`orbTunnels`/`closeOrbTunnels`（每台 orb 一个 `nettunnel.Set`，共用 `max_tunnels` 的 `Budget`）。错误类型 `*Error`（`proxy_in_use` 带 `ProxyInUseConflict`）与 `*UpstreamError`（`Code` 为 `proxy_unreachable|proxy_auth_failed|proxy_refused`，测试连通另有 `ip_echo_failed`）。`Config` 比计划多一个测试钩子 `RootCAs`。
  - SOCKS5：先自己拨 TCP（拨不通即 `proxy_unreachable`），再把连接交给 `proxy.SOCKS5`；x/net 的错误没有类型，按其固定文案区分认证失败与回复码（`unknown error …`），有测试覆盖。
  - `Update` 的「对引用它的 orb 执行 Apply」未实现，函数注释写明在 S5 接入（不做空的下发）。
- 配置 `browser_proxy`（默认值同第 7 节）；`max_tunnels_per_orb` 的下限取 16 与 99 中的较大者，即实际范围 `99`–`512`；`ip_echo_url` 还拒绝 userinfo 与 fragment。文档 `orynd-yaml.md` 新增一节。
- openapi：5 个 `browser-proxies` 操作（tag `desktop`）与 `BrowserProxyId`、`BrowserProxyIdPath`、`BrowserProxyScheme`、`BrowserProxyLastTest`、`BrowserProxy`、`BrowserProxyList`、`BrowserProxyCreate`、`BrowserProxyPatch`、`BrowserProxyTestError`、`BrowserProxyTestResult`、`ProxyInUseProfile`、`ProxyInUseOrb`、`ProxyInUseConflict`。
  - 与计划的出入：`ProxyInUseConflict.orbs[]` 的「名称」——orb 没有名字，项为 `{id, threadId?, threadTitle?}`（代表线程，同 `BrowserProfileHolder` 的取法）。`url` 带 userinfo 又给 `clearCredentials: true` 时回 400。地址或凭据变了会清空 `lastTest`。
- `apipolicy.go` 按 D2 分级：read 144、write 90、confirm 65、deny 139（write 只 +1：`setOrbDesktopProxy` 属 S5）；`apispec_test.go` 的操作数 433 → 438，`skill_test.go` 允许的操作 297 → 299。
- 装配：`server.go` 构造 `browserproxy.New(Config{Box, Settings: cfg.BrowserProxy}, Store, Orbs)`，`api.BrowserProxiesDeps`；`ServeStream`、resolver、`HandleStream` 留给 S5。
- 验收：`go test ./internal/browserproxy/ ./internal/egress/ ./internal/nettunnel/ ./internal/config/ ./internal/coord/ ./internal/api/ ./internal/store/ ./internal/ids/ -count=1`、`go test -race ./internal/browserproxy/ ./internal/nettunnel/ ./internal/egress/`、`go vet ./...`、`make lint-spec`（3 条警告与 main 相同）、`make check-gen` 通过。

### S5 代理模式：link 流与有效配置（2026-12-04）

- link：`link.StreamBrowserProxy = "browser_proxy"`、`StreamHeader.Target`；openapi `LinkStreamBrowserProxy{t, target}` 与应答行 `LinkBrowserProxyReply{ok, code?, message?}`（同 portal / desk 的应答行写法）。
- orbd（`internal/orbdrt/browserproxy.go`）：去掉 S3 对 `mode=proxy` 的 `invalid_params` + 转 `unconfigured`，`configure` 直接切到 `proxy`（`proxyName` 缺省为空串）。`Runtime.openProxyStream`：`waitConn` 至多 `proxyLinkWait`（10s）否则 `link_down`；开流至多 10s；读应答行至多 `proxyReplyTimeout`（25s），超时 504 `proxy_unreachable`；`ok=false` 按码回 `proxyError`（`tunnel_limit` 503，其余 502），`target_denied` / `invalid_target` / `proxy_off` 不记 `lastErr`（单个目标或配置过时，不是出口故障），其余 `report:true`。经 link 的连接包成 `proxyStream`：`Close` 整条关闭（`link.Stream.Close` 只半关闭，切换出口时要让本端读立即返回），`CloseWrite` 半关闭；`serveConnect` 改按 `CloseWrite()` 接口半关闭上游（TCP 与流都适用）。`dial` 在锁内取 `dialDirect` / `openProxy` 快照（测试替换拨号器时不竞态）。`originOther` 之外一律不直连。
- 控制面 `internal/browserproxy`：
  - `Orbs` 接口（`Get`、`LiveFeatures`、`EnsureUsable`、`SendDesktopProxy`、`RefreshDesktop`）代替 `*orbs.Service` 参数，测试用替身。
  - `apply.go`：`Effective`（委托 `orbs.ResolveDesktopProxy`，见下）、`Resolver`（接 `orbs.SetDesktopProxyResolver`）、`Apply`（先 `closeOrbTunnels` 再 `SendDesktopProxy`；不在线 / 旧 orbd 只记日志；助手的电脑与 box 跳过；随后 `RefreshDesktop`）、`ApplyProfile`、`applyProxyUsers`（`Update` 成功后对 `ListOrbDesktopsUsingProxy` 逐台 Apply；删除代理有引用即 409，没有可下发的 orb，所以删除路径不需要 Apply）、`SetOrbOverride`（`setOrbDesktopProxy`）。
  - `stream.go`：`ServeStream` 按第 2 节 1–8 步。拒绝：`DesktopProxyKind` 为假（runner、协调宿主、沙箱、助手的电脑、box）或 live hello 不含 `browser-proxy` → `not_allowed`；目标解析失败 → `invalid_target`；直连 → `proxy_off`；代理已删 → `proxy_missing`；D4 → `target_denied`（非公网 IP 字面量用 `egress.PublicAddr`，由 `publicAddr` 改名导出；`localhost` / `*.localhost`、单标签、`.local/.internal/.lan/.home.arpa`，另加「最后一段全是数字或 0x 开头」，挡住 `127.1`、`0x7f.1` 这类会被上游解析器当成 IP 的写法）；额度 → `tunnel_limit`；拨上游失败回 `UpstreamError` 的码。`proxy_unreachable` 的说明换成只提代理名的英文句子（原始错误里有代理地址，地址不进 orb）。
- `orbs`：
  - `ResolveDesktopProxy(ctx, q, orbID)` 放在 `orbs`（`DesktopView` 同样要算有效出口，`orbs` 不能 import `browserproxy`），`browserproxy.Effective` 委托它，只有一处实现。
  - `DesktopView` 给 `OrbDesktop.proxy`：`choice`、`proxyId?`、`effective{mode, proxyId?, proxyName?, source}`、`applied`（`proxy_state` 的 `(mode, proxyName)` 等于有效出口）、`supported`、`error?`。
  - `supported` 的来源（与计划的出入）：`DesktopView` 只读库，拿不到 live hello。改为 `applyDesktop`（只在 `desktop.state` 通知路径，同 apps / windows）只在当前 link 的 hello 含 `browser-proxy` 时把 `desktop.state.proxy` 写进 `proxy_state`，否则写 NULL；`proxy_state` 非 NULL 即 `supported`（冻结后仍保留）。`View` 对助手的电脑与 box 另把 `supported` 置假。
  - 与 S3 的出入（修正）：助手的电脑与 box 的 orbd 也跑转发器、也上报 `browser-proxy`，S3 的 `desktopProxyEligible` 却不给它们下发，桌面 Chromium 会一直停在 `unconfigured`。现在 hello 时对它们固定下发直连（不问 resolver），`TestHelloDesktopProxy` / `TestHelloDesktopProxyEligible` 同步改了断言；`DesktopProxyKind` 导出供 `browserproxy` 判定「能否选出口」。
- `desktop`：`Config.BindingChanged`（`SetOrbProfile` 写了新绑定后、装载之前调；`Delete` 对删除前 `ListOrbDesktopsByProfile` 列出的全部 orb 调——只读使用者与没持有租约的独占绑定都会被清掉，不只是只读使用者）、`Config.ProfileProxyChanged`（`Update` 的 `proxyId` 真的变了才调）；`Update` 改在事务里校验代理存在（与删除代理的引用检查同一把写锁），不存在 → 404 `proxy_not_found`；`view` 输出 `proxyId?`、`proxyName?`。新 orb 的 Profile 绑定在建 orb 的事务里写（`bindProfileIn`），hello 时的 resolver 已覆盖；带 Profile 的 orb 不认领预热池，没有「已 hello 后才绑定」的路径。
- sqlc：`UpdateBrowserProfileMeta` 加 `proxy_id`（narg；空串清回 NULL）。
- API：`PUT /api/v1/orbs/{id}/desktop/proxy`（`setOrbDesktopProxy`，`OrbDesktopProxyPut{choice: follow|direct|proxy, proxyId?}`，返回 `Orb`）。新枚举 `OrbDesktopProxyChoice` 带 `x-enum-varnames`。错误：`choice=proxy` 缺 `proxyId` 400、代理不存在 404 `proxy_not_found`、助手的电脑 / box 409 `not_supported`、orbd 不支持 409 `orbd_outdated`（不改库）、唤醒失败 503 `orb_unavailable`、下发失败 502 `orbd_unreachable`（新值已入库）。`BrowserProfilePatch.proxyId`、`BrowserProfile.proxyId/proxyName`、`OrbDesktop.proxy`。
- 助手策略：`setOrbDesktopProxy` write + `guardOrb`；`updateBrowserProfile` 的 `ConfirmWhen` 加 `proxyId`。计数 write 90 → 91；`apispec_test.go` 438 → 439，`skill_test.go` 299 → 300。
- 装配（`server.go`）：`browserproxy.New` 提到 `desktop.New` 之前；`HandleStream(link.StreamBrowserProxy, ServeStream)`、`SetDesktopProxyResolver(Resolver)`；`desktop.Config.BindingChanged` → `Apply`，`ProfileProxyChanged` → `ApplyProfile`。
- CLI：`oryn orb desktop status` 第六行 `proxy …`（`direct` / `<名> (via profile|override)` / `unconfigured` / `unsupported`，有错误时追加 `error <code>: <message> (<RFC3339 UTC>)`）；代理已删时名字显示为 `(deleted proxy)`。`unsupported` 的判据是 `desktop.status` 里没有 `state.proxy`（orbd 没有转发器）；转发器在、但镜像策略不指向它（新 orbd + 旧镜像，实际上不会出现）时显示 `unconfigured`。`oryn-orb.ts` 桌面段最后一条加上 `proxy` 行的说明与「出口出错请主人检查代理，不要绕过」。
- 状态迁移（共享契约第 8 条，属 M37 / M39）：线程出口的临时覆盖在 `orb_desktops.proxy_override`，Profile 绑定在 `orb_desktops.profile_id`；热换 / 恢复建新 orb 时须把这两列原样拷到新 orb，本步不做。
- 验收：
  - `go test ./internal/browserproxy/ -run 'TestServeStream|TestEffective|TestApply' -count=1` 通过；`go test -race ./internal/browserproxy/ -count=2` 通过。
  - `go test ./internal/orbdrt/ -run 'TestBrowserProxyLink' -count=1` 通过（`TestBrowserProxyLink`、`TestBrowserProxyLinkDown`、`TestBrowserProxyLinkOtherDirect`）；`go test -race ./internal/orbdrt/ -run TestBrowserProxy -count=2` 通过。link 断开的用例把 `proxyLinkWait` 缩到 1s（生产 10s），断言等满之后才回 `link_down`、直连拨号器调用 0 次。
  - `go test ./cmd/oryn/ -run 'TestDesktopStatusProxy' -count=1` 通过。
  - `go test ./internal/desktop/ ./internal/orbs/ ./internal/api/ ./internal/browserproxy/ ./internal/coord/ ./internal/server/ ./cmd/oryn/ ./internal/egress/ ./internal/link/ -count=1` 通过；`go test ./internal/orbdrt/ -count=1` 只有既有的 `TestSetupGhConfig`、`TestRunnerWhoamiRejected` 失败。
  - `go vet ./...`、`make lint-spec`（3 条既有警告）、`make check-gen`、`cd web && bun run check` 通过（新字段都是可选，前端 mock 不用补）。
- 合入 S6 之后补接（S6 留下的两个可选字段）：`proxy` 行的格式抽成 `orbsock.ProxyLine`，CLI 与控制面共用；`OnProfileUse` 的结果 `proxy` 取 orbd 浏览器启动回包里转发器的实际状态（换绑定时 `BindingChanged` 已下发并等到确认），格式同 `proxy` 行去掉前缀，orbd 没有转发器时为 `unsupported`；`OnProfileList` 每项带所绑代理的 `proxyName`。S6 测试里「本步不填 proxy」的断言改成实际值。验收：`env -u ORYN_THREAD_ID go test ./internal/desktop/ ./cmd/oryn/ ./internal/orbsock/ -count=1` 通过。

### S6 orb 内 CLI 与 agent 可见性（2026-12-04）

- openapi：ctl 方法 `desktop.profile.list` / `desktop.profile.use`（`MethodDesktopProfileList` / `MethodDesktopProfileUse`，orbd→orynd 请求；不在 `orbs.runnerRequests` 里，runner 的 link 回 `runner_unsupported`），结构 `LinkCtlProfileListParams{threadId}`、`LinkCtlProfileListItem{name, current, mode?, inUse, siteCount?, proxyName?}`、`LinkCtlProfileListResult{profiles}`、`LinkCtlProfileUseParams{threadId, name, readonly?}`、`LinkCtlProfileUseProfile{name, mode}`、`LinkCtlProfileUseResult{profile?, browser, proxy?}`。
- orbd：`orbsock.MethodProfileList` / `MethodProfileUse`；`threadsock.go` 的 `sockToCtl` 加两项，`profileUseTimeout = 4 * time.Minute`。CLI 侧用 `cmd.Context()`，`orbsock.Call` 与控制口服务端都不设上限，不会先于它超时。`orbsock` 另加拒绝码常量（`profile_not_allowed`、`profile_in_use`、`automation_orb`、`browser_failed`、`forbidden`）。runner.sock 不提供这两个方法。
- 控制面：新文件 `internal/desktop/agent.go`，`OnProfileList` / `OnProfileUse` 在 `server.go` 用 `HandleRequest` 注册。`SetBrowser` 拆出返回桌面状态的 `browser`，`OnProfileUse` 用它确认浏览器进入 `running`。
  - 规则按第 2 节 1–8 条的顺序：调用方线程（`forbidden`）→ 控制面桌面镜像里的控制状态 `user` / `ask`（`control_user`）→ 按名字找、`agent_selectable`（`profile_not_allowed`，两种情况是同一个错误值）→ `orbs.automation`（`automation_orb`，`none` 不受限）→ 不带 `readonly` 且被别的 orb 独占（`profile_in_use`）→ `SetOrbProfile(exclusive|readonly)`（从不传 `takeover`）→ 启动浏览器 → 事件 `profile.agent_selected`（detail `{threadId, mode}`，`mode` 为 `exclusive|readonly|none`；`none` 记原 Profile，原本就没有 Profile 时不记）。
  - 切换期间被别的 orb 抢先取得时，`SetOrbProfile` 的 `profile_in_use`（消息带持有线程标题）换成同一条不带持有方的消息。
- CLI：`cmd/oryn/profile.go`（`oryn profile ls [--json]`、`use <名称> [--readonly]`、`none`）。`ls` 的表格列为 `NAME`、`CURRENT`、`IN USE`、`SITES`、`PROXY`；`use` / `none` 打印 `profile <名> <mode>`（`none` 为 `profile none`）、`browser <状态>`，结果带 `proxy` 时再打印 `proxy <…>`。`profile_in_use` 的提示文字与第 6 节一致，由 CLI 拼出（名字含空白或 shell 元字符时，提示里的命令给名字加单引号）。
- `oryn-orb.ts` 的桌面段加一条 `oryn profile ls|use|none` 的用途与限制。用户文档新增 `reference/cli/profile.md`，`index.md` 的退出码表与命令索引、`toc.md` 各加一行。
- 与计划的出入：
  - `LinkCtlProfileUseResult.proxy` 定为可选字符串（`oryn orb desktop status` 的 `proxy` 行去掉前缀），列表项 `proxyName` 可选；本步控制面都不填，CLI 只在有 `proxy` 时打印。由 S5 在有效配置就绪后填写。
  - `orb_desktop.go` 的 `proxy` 行、`oryn-orb.ts` 里关于 `proxy` 行的说明、`TestDesktopStatusProxy` 留给 S5。
  - 计划没写的错误码：浏览器没能进入 `running` 回 `browser_failed`；调用方线程不对回 `forbidden`；`EnsureUsable` 的 `ErrOrbdOutdated` / `ErrOrbNotReady` 回 `not_supported` / `orb_unavailable`。CLI 把 `forbidden`、`invalid_params`、`method_not_found` 与本地错误（控制口不存在等）算调用错误（2），其余控制面错误算拒绝（1）。
  - `OnProfileList` 对全自动 orb 不设限（计划没有要求；能看到的只是允许选用的 Profile 名字）。
- 验收：`go test ./internal/desktop/ -count=1`（含 `TestProfileUse*`、`TestProfileList`）、`go test ./cmd/oryn/ -count=1`（含 `TestProfileCmd*`）、`go test ./internal/orbdrt/ -run 'Sock|Ctl|Thread' -count=1`（含 `TestSockProfileForward`、`TestSockProfileUseTimeout`）、`go test ./internal/server/ ./internal/orbsock/ ./internal/coord/ ./internal/orbs/ ./internal/link/ ./internal/api/ -count=1`、`go vet ./...`、`make lint-spec`（3 条警告与 main 相同）、`make check-gen` 通过。
  - `cmd/oryn` 的 `TestOrbServiceStartOutcomes` 在设置了 `ORYN_THREAD_ID` 的 orb 里会失败（期望的请求参数里没有 `threadId`，与本步无关）；`cmd/oryn` 整包在 `env -u ORYN_THREAD_ID` 下通过。

### S8 文档（2026-12-04）

- `docs/protocol.md`：
  - M8 节就地更新：`desktop.state` 加 `proxy?`；`OrbDesktop.proxy`；`BrowserProfile` 的 `avatarColor`、`siteCount`（口径）、`agentSelectable`、`proxyId`、`proxyName`；事件 `profile.agent_selected`；REST 表的 `BrowserProfileCreate` / `BrowserProfilePatch` 与删除时只读使用者的出口；限额表加「桌面 Chromium 出口转发器 `127.0.0.1:7824`」一行（协议里没有独立的端口表，CDP 前门也在这张表里）。
  - 新增「M36：桌面浏览器出口代理与 Profile 管理」节，放在 M25 之后（与 M8、M25 同属桌面）：镜像策略、转发器（模式、来源归属、切换、错误上报）、link（hello `browser-proxy`、`desktop.proxy`、`desktop.state.proxy`、`browser_proxy` 流、`desktop.profile.list` / `use`）、有效出口与下发、流的校验与拨上游、REST（6 个操作）、全局助手策略、orb 内换用 Profile、限额（代理 50 条、每台 orb 的隧道数等）、错误码、存储。
- `docs/features.md`：原来没有「浏览器 Profile」一节，在「工作台」的「远程桌面与人机控制」之后新增「浏览器 Profile」与「浏览器出口代理」两节；工程面板表的「桌面」行、本机浏览器中继（加与出口代理的对比）、「出站代理凭据隔离」（加代理凭据）、「公开的自动化入口」（全自动线程的 Agent 不能换 Profile）各补一句。目录只列二级标题，不用改。
- `docs/deploy.md` 第 7 节：「桌面浏览器沙箱（M8）」的 F2 一条改为新形态；新增「桌面浏览器出口代理（M36）」（镜像、上游须从控制面可达、流量绕行、凭据与 `master.key` 备份、`browser_proxy` 配置段、残余风险）。
- 用户文档：`guide/workbench/browser-profiles.md`（管理弹层、站点数、菜单、「让 Agent 自己换 Profile」、「让浏览器经代理上网」、限制与相关链接）、`desktop.md`（「浏览器的登录态与出口」）、`reference/cli/orb.md`（`oryn orb desktop status` 的逐行输出与 `proxy` 行）、`security/credentials.md`（出口代理凭据）。核对 `reference/cli/profile.md`：补 `use` 结果带出口时的 `proxy` 行；`reference/config/orynd-yaml.md`：设置入口改为「出口代理」分组（S7 的分组名），键与约束与代码一致。
  - `internal/coord/docskill.go` 注明 `userdocs/` 由文档站仓库 OrynDocSite 导出生成；这里的改动要同步回文档站，否则下次导出会被覆盖。
- `README.md`：工作台的桌面段落补一句出口代理。
- S5、S7 未合入，相关内容按计划写（接口名取第 4 节，界面文案取第 5 节，已有的 S7 中文文案取其工作区）：`setOrbDesktopProxy` 及其错误码、`OrbDesktopProxy`、`browser_proxy` 流与拒绝码、`Effective` / `Apply` 的触发时机、D4、`proxy` 行的格式、「出口」子菜单与红点 / 置灰、Manage 弹层、`updateBrowserProfile` 带 `proxyId` 时的确认卡。S5、S7 合入后逐条核对。
- S5 核对完成（S5 合入后，按代码与「S5 实施记录」）：助手的电脑与 box 也跑转发器、hello 时固定下发直连、`setOrbDesktopProxy` 回 409 `not_supported`；`supported` 取自 `proxy_state` 是否非空，`proxy unsupported` 只在 orbd 没有转发器时出现；有效出口在 `orbs.ResolveDesktopProxy`；D4 多「最后一段全数字或 `0x` 开头」；拒绝码补 `invalid_target`、`internal`，`not_allowed` 覆盖沙箱与助手的电脑；`proxy_unreachable` 的说明只提代理名；`target_denied` / `invalid_target` / `proxy_off` 不进 `desktop.state.proxy.error`；删除 Profile 对删除前全部绑定它的 orb 重新下发；`setOrbDesktopProxy` 的完整错误码；`oryn profile use` 的 `proxy` 行取 orbd 回包（`orbsock.ProxyLine`），`profile ls` 每项带 `proxyName`。界面文案（「出口」子菜单、红点、置灰）仍等 S7 第二部分。
- S7 文案核对完成，M36 全部完成（S7 第二部分合入后，按 `ProfileMenu.tsx`、`ProfileManageDialog.tsx`、`BrowserProfilesSettings.tsx` 与 `zh-CN.json` 的 `deskPanel.egress.*`、`browserProfiles.*`）：「出口」子菜单项「跟随 Profile（当前：X）」「直连」、各代理、「管理代理…」；卡片下的出口行（「出口：X（本线程临时指定 / 随 Profile）」、「· 生效中」、「出口出错：<原因>」）；工具条按钮与子菜单标签的红点；切换成功与 `orbd_unreachable` 的提示；不支持时整项置灰、标「不支持」并写「此 orb 镜像不支持出口代理，浏览器直连」；管理弹层的「出口代理」下拉；设置页 Profile 行的代理名（已删除时「代理已不存在」）；「立即保存」只在独占使用时出现。改了 `features.md` 与用户文档 `browser-profiles.md`、`desktop.md`。
- 验收：`go test ./internal/coord/ -count=1` 通过；`make check-gen` 无改动。
### S7（第一部分）Profile 菜单、管理弹层与代理设置（2026-12-04）

- `Menu` 增加 `header`（只在顶层、渲染在菜单项之上）：其中的按钮或链接被点击时先执行它自己的 onClick，再关菜单、把焦点还给触发钮（同选中菜单项；否则随后打开的对话框记不到打开者，且菜单在捕获阶段拦 Escape 会吞掉对话框的 Esc）。
- 新组件（`web/src/components/desktop/`）：
  - `ProfileAvatar`：`firstGrapheme`（`Intl.Segmenter` 字素、转大写）+ `.avatar` + `hueVar(threadHue(c))`，圆形；`profileColor` 在没有 `avatarColor` 时用 `id` 的 FNV-1a 哈希在 `THREAD_COLORS` 里选。新建对话框里还没有 id 又选「自动」时用中性底色。同文件的 `ProfileColorPicker`：原生 radio 组，「自动」加 8 色（色点用 `.thread-mark`，「自动」显示按 id 实际会取到的颜色）。
  - `ProfileCreateDialog`：从设置页的旧 `NameDialog` 抽出，加颜色；`validProfileName` 随之移到这里（出口代理的名字同一规则）。颜色为「自动」时请求体不带 `avatarColor`。
  - `ProfileManageDialog`：改名、颜色、「允许 Agent 选用」开关与风险说明、删除；保存只发改动过的字段（颜色改回自动发空串），什么都没改直接关闭。删除：被独占持有时禁用并写明持有方；列表过期撞上 409 `profile_in_use` 时用 `profileConflictOf` 显示持有方。
- `ProfileMenu`：触发钮换成头像（没有 Profile 时仍是浏览器图标）；头部卡片（`ProfileCard`，`data-testid=profile-card`）；菜单项为各 Profile（`leading` 小头像）、不使用、新建 Profile…、立即保存、管理 Profile…。新建成功后经 `switchTo`（浏览器在跑或已有 Profile 时先确认）再 `choice.apply(newId)`。
- 设置页：旧的「⋯ → 重命名 / 删除」整体换成行尾「管理」按钮（删除进了管理弹层，行内不再有 ⋯）；行首用头像（`GroupRow` 新增 `leading`，与 `icon` 二选一），标题旁「Agent 可选」徽标，meta 加站点数。同页新增 `BrowserProxiesGroup` 与 `ProxyEditDialog`（`web/src/pages/settings/`）：
  - URL 输入框的密码掩码：显示串里密码段逐个 UTF-16 单元换成「•」，长度不变；`applyMaskedEdit` 以编辑后的光标为界把对显示串的改动映射回实际值（一串相同的掩码只比前后缀分不清删的是哪一个），光标在重新掩码后恢复。密码在输入 `@` 之前还认不出是密码，这一段会明文显示（粘贴整条 URL 时不出现）。
  - 编辑：URL 没改不发 `url`；「清除凭据」在 URL 带 userinfo 时禁用（服务端对两者同时出现回 400）。
  - 测试连通：`useTestBrowserProxy` 带 `mutationKey`，行内用 `useBrowserProxyTestState(id)`（`useMutationState`）按代理 id 读最近一次结果，所以保存后由分组发起的自动测试与行内「测试」显示在同一处；本次结果带延迟，否则显示服务端的 `lastTest`。错误码 `proxy_unreachable|proxy_auth_failed|proxy_refused|ip_echo_failed` 有文案，其余退回服务端消息。
  - 删除 409 `proxy_in_use`：行下列出绑定它的 Profile 与临时覆盖它的 orb（代表线程标题，有线程时链接过去）。
- queries：`useCreateBrowserProfile` 改收 `BrowserProfileCreate`；`useRenameBrowserProfile` 泛化为 `useUpdateBrowserProfile({id, patch})`；新增 `useBrowserProxies`、`useCreateBrowserProxy`、`useUpdateBrowserProxy`、`useDeleteBrowserProxy`、`useTestBrowserProxy`、`useBrowserProxyTestState`。`describeError` 的友好错误码加 `proxy_not_found|proxy_name_taken|proxy_limit|proxy_in_use`。
- mock：Profile POST / PATCH 接受新字段（PATCH 各字段独立、可只发一项）；`browser-proxies` 增删改、测试（约 0.8s，主机名含 `unreachable` / `badauth` / `refused` / `noecho` 时回对应错误码）与 409。Profile 上还没有 `proxyId`，引用关系暂存在 mock 内部（fixtures 的 `browserProxyBindings`、`browserProxyOverrides`：「工作账号」绑定、Docker 线程的 orb 覆盖「家里宽带」）。fixtures 里「工作账号」蓝色、14 个站点、允许 Agent 选用；「GitHub 测试号」0 个站点；「淘宝采购」橙色、站点数未知。
- i18n：`deskPanel.menu.new`、`deskPanel.card.*`（站点数用 `_one/_other`）、`browserProfiles.*`（管理、颜色、Agent 选用、`proxy.*`）；删掉不再使用的 `browserProfiles.rename/renameTitle`；设置搜索关键词加「代理 出口 proxy egress」。
- 留给第二部分的挂载点（代码里有注释标明）：`ProfileMenu` 菜单项「新建 Profile…」之后插「出口」子菜单；`ProfileManageDialog` 颜色之后插绑定代理下拉（`BrowserProfilePatch.proxyId`）；设置页 Profile 行标题里 Agent 徽标之前放代理名（`proxyName`）。届时 mock 的 `browserProxyBindings` 换成 Profile 上的 `proxyId`。
- 验收：`cd web && bun run check` 通过；`bun run test` 410 个文件、4219 个用例全部通过（新增 `ProfileMenu.test.tsx` 5 个，`BrowserProfilesSettings.test.tsx` 扩到 16 个）。mock 模式实际界面（亮 / 暗）截图：设置页的 Profile 行与代理分组、新增代理（密码掩码）、新增后自动测试、删除 409 引用方、管理弹层、桌面 Profile 菜单头部卡片与从菜单打开的管理弹层。

### S7（第二部分）出口子菜单与代理绑定（2026-12-04）

- 基线：S5 分支的 `e98c4eba`（含 `setOrbDesktopProxy`、`OrbDesktopProxy`、`OrbDesktopProxyPut`、`BrowserProfilePatch.proxyId`、`BrowserProfile.proxyId/proxyName`；`web/src/api/schema.d.ts` 已是最新，未重新生成）。只改 `web/src/**` 与本文。
- queries：新增 `useSetOrbDesktopProxy(orbId)`（PUT `/api/v1/orbs/{id}/desktop/proxy`，同其它 orb 变更经 `mutateOrb` 写回索引）。
- `ProfileMenu`：新增 `proxy` 属性（`DesktopPanel` 传 `desktop.proxy`；缺省时不显示出口相关内容）。
  - 菜单项「出口」放在「新建 Profile…」之后，行尾提示当前有效出口名。子菜单为单选：「跟随 Profile（当前：X）」（X 取列表里当前 Profile 的 `proxyName`，没有绑定或没有 Profile 时为「直连」）、「直连」、各代理，另有「管理代理…」（设置页）。选中已选中的项不发请求；PUT 体分别为 `{choice:"follow"}`、`{choice:"direct"}`、`{choice:"proxy", proxyId}`。
  - 成功后 toast「出口已切换，进行中的连接已断开」；失败 toast 走 `describeError`（409 `orbd_outdated`、404 `proxy_not_found` 等友好错误码）；502 `orbd_unreachable` 单独说明「已保存，orb 下次连上时生效」（这个错误码在别处含义更泛，所以没有加进全局友好错误码）。
  - `supported=false`：「出口」整项置灰，行尾「不支持」，悬停与头部卡片下的出口行都写「此 orb 镜像不支持出口代理，浏览器直连」。
  - 头部卡片下加出口行（`EgressLine`）：「出口：X（随 Profile / 本线程临时指定）」，`applied=false` 时加「· 生效中」；`error` 时红点加原因（`proxy_unreachable|proxy_auth_failed|proxy_refused|proxy_missing|tunnel_limit|link_down` 有文案，其余用 orbd 的 message）。出错时「出口」标签与触发钮也带红点，悬停给原因。
- `ProfileManageDialog`：颜色之后加「出口代理」下拉（直连 + 各代理；代理列表未到时先放上当前绑定）。保存时只在改动时带 `proxyId`，解除绑定发空串（按 schema：`BrowserProfilePatch.proxyId` 空串 = 解除）。
- 设置页 Profile 行：有 `proxyId` 时在名字后显示代理名徽标（`proxyName` 缺省时显示「代理已不存在」）。
- mock：去掉 `browserProxyBindings`，引用关系改用 Profile 的 `proxyId`（fixtures「工作账号」绑定家里宽带），`proxyName` 按代理当前名字给出（代理改名后跟着变）；Profile PATCH 接受 `proxyId`（不存在 → 404 `proxy_not_found`）。`OrbDesktop.proxy` 按「临时覆盖 > Profile 绑定 > 直连」计算，`applied` 恒为真；不上报任务栏的旧 orbd（Profile 被占用场景）为 `supported=false`，PUT 回 409 `orbd_outdated`；fixtures 的 `desktopProxyErrors` 让 Docker 线程的 orb 带 `proxy_auth_failed`，下一次切换清除。绑定变化、代理改名、选用 / 解除 Profile 时重算并推送 orb。
- i18n：`deskPanel.egress.*`、`browserProfiles.proxyBinding/proxyBindingHint/proxyNone`（中英）。
- 对 schema 的依赖假设：`OrbDesktopProxy` 的 `choice/proxyId/effective{mode,proxyId?,proxyName?,source}/applied/supported/error?{code,message,at}` 与 S5 当前 openapi 一致；`effective.mode` 只有 `direct|proxy`；`BrowserProfilePatch.proxyId` 用空串解除。S5 若改这些字段，`ProfileMenu.tsx` 的 `EgressLine`/出口菜单项与 mock 的 `withEgress` 需同步。
- 验收：`cd web && bun run check` 通过；`bun run test` 410 个文件、4230 个用例全部通过（`ProfileMenu.test.tsx` 新增 6 个出口用例；`BrowserProfilesSettings.test.tsx` 加绑定下拉与代理名；`mock/desktop.test.ts` 新增 4 个：出口计算与 PUT、不支持时 409、删除代理的 409 引用方来自 `proxyId`、代理改名与绑定 404）。mock 模式截图：出口子菜单（亮 / 暗）、出错态、不支持态、切换后的提示、设置页代理名、管理弹层的绑定下拉。
