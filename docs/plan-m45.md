# M45 — 共享电脑上每个 Bot 一块屏幕：实施计划

> 状态：已落地（2026-12-04）。来源：[`research/research-GrokBotFamily.md`](research/research-GrokBotFamily.md) 4.1 与第 7 节 E3；M44 执行记录（[`plan-m44.md`](plan-m44.md)）拆出的 D1。调研：本仓库的 orbd 桌面层、助手电脑工具链路、Web 远程桌面面板，以及 RokBot / 原版 Grok Bot 的多屏实现（`/tmp/rokbot`、`/tmp/grokbot-src`、`/tmp/sandhost`）。

## Context

### 核心问题

M44 让多个 Bot 共用一台「助手的电脑」，但电脑上只有一块屏。为了不互相踩踏，M44 给整台共享电脑加了一把跨 Bot 租约：一个 Bot 在用，其它 Bot 最多等 60 秒后报 `computer_busy`。结果是：

- Bot 之间串行用电脑，一个长任务会把别的 Bot 挡在外面；
- 同一块屏上的浏览器、窗口、登录态是大家共用的，A 打开的页面 B 也会动到；
- 主人在远程桌面面板上只能看到「那块屏」，分不清是谁在用。

M45 要回答的是：**怎样在一台共享电脑上给每个 Bot 一块自己的屏（X 显示、窗口、浏览器、录屏、人机控制都按屏），同时不改变线程 orb、独立电脑和旧 orbd 的行为**。分屏只防互相干扰，不是隔离：文件系统、进程、网络和 `$HOME` 仍然共享，需要隔离就绑定独立电脑。

### 现状锚点（已核对代码）

**orbd 显示栈是单例**（`internal/orbdrt`）：
- `desktop.go:35-36` 写死 `desktopDisplay = ":1"`、`desktopGeometry = "1280x800"`；`sockPath()` 只有一个 `~/.oryn/vnc.sock`（`desktop.go:203`）；`cleanStale` 按 `:1` 推出锁与 socket（`desktop.go:433-445`）；`runDisplayOnce`（`desktop.go:458` 起）按顺序起 Xvnc → dbus → openbox → WM 探针 → `xsetroot`，Xvnc 或 openbox 任一退出就整栈重启。
- `runtime.go:1391-1394` 的 `baseEnv` 给所有子进程注入 `DISPLAY=:1` 与单例的 `DBUS_SESSION_BUS_ADDRESS`、`XDG_RUNTIME_DIR`。
- `desktop` 结构体里 `ctl`、`browser`、`proc`、`devPort`、`marker`（Profile 标记）、`wm`、`wins`、`apps`、`rec` 都是单份。
- Chromium 由 `startBrowser` 按需启动，`--user-data-dir=~/.oryn/desktop/profile`，DevTools 端口经 `DevToolsActivePort` 读出；CDP 前门 `127.0.0.1:7822`（`cdpfront.go`）在每个连接上确保浏览器在运行再对接，靠 Host 头透传让 Chromium 拼出前门地址；用户持有控制时挂起命令至多 45 秒。
- `deskcontrol.go`：控制状态 `idle / agent / user / ask` 按整台 orb，`viewers` 按 orb 计数（全断开 60 秒自动交还），`working` 来自 orb 上线程 omp 的 `agent_start / agent_end`。
- `deskrecord.go`：`ffmpeg -f x11grab -i :1`，每台 orb 同时一个录制，`~/recordings/` 保留 20 个；进入 user / ask 前先停录（`needRecordStop`）。
- `deskstream.go` 与 `link.StreamHeader{T: "desk"}`（`internal/link/header.go:19,38`）：流头不带显示参数，orbd 直接对接那一个 vnc.sock。
- `browserproxy.go:107`：出口转发器按「一个桌面浏览器进程组」归属来源（`desktopBrowser() (pgid, unsettled)`）。

**助手电脑的执行器是一台 orb 一个 omp 进程**（`internal/orbdrt/computer.go`）：
- `computer` 结构只有一个 `proc`（`:117-127`），`ensure` 惰性拉起 `omp --mode rpc … --config computer.yml [--config desktop.yml]`（`:213-224`），env 取 `baseEnv()`，因此 `DISPLAY=:1`、`browser.cdpUrl = http://127.0.0.1:7822` 在启动时定死。
- `computer.call{callId, tool, args, timeoutSec}` 没有屏幕字段（`LinkCtlComputerCallParams`）。
- 执行器提供 `bash, read, write, edit, grep, glob, find, ast_grep, ast_edit, eval, lsp, wait`（`computer.go:56`）；助手经 `computer_bash`（xdotool 等）与 `computer_eval` 的浏览器 prelude（经 CDP 前门）操作屏幕。

**控制面**：
- `internal/coord/computer.go`：`computerTool`（`:561`）按 `threadBot` 取 Bot、`targetOf(bot)` 得 `compTarget{bot, key}`；`computerProxy`（`:614`）先 `takeLease`（`:589`，只对共享电脑）再 `Machines.ComputerCall`。`computer_record`（`:830`）开始前也取租约。
- `internal/coord/computer_lease.go`：`leaseBook{leases map[key]*computerLease}`，持有者是 Bot，同 Bot 直接续期；别的 Bot 最多等 60 秒，空闲 2 分钟或持有者回合结束（`reports.go:74` → `computerTurnEnded`）释放。
- `internal/desktop/ws.go`：`GET /api/v1/orbs/{id}/desktop/ws?ticket=`，每台 orb 至多 8 个观看者；`internal/orbs/desktop.go` 的 `DialDesk` 开 `desk` 流。
- `internal/desktop/sync.go`：浏览器 Profile 的独占租约、装载（`PUT /desktop/profile` tar.gz）、冻结前 / 停机前写回（`BeforeFreeze` / `BeforeShutdown`）、`HandOver`、`SetOrbProfile` 全部以 `orbID` 为键；`orb_desktops` 以 `orb_id` 为主键；`browser_profiles_holder` 是 `holder_orb_id` 上的部分唯一索引（`0014_desktop_profiles.sql:21`）。
- 特性位：`internal/orbs/desktop.go:24,26` 的 `FeatureDesktop`、`FeatureDesktopApps`；`orbs.Service.LiveFeatures` 判断在线 orbd 支持什么。
- 助手电脑本身没有 Profile 绑定入口；M36 出口转发对助手电脑固定直连（`desktopproxy.go:61`）。

**Web**：
- `web/src/components/desktop/session.ts:36-79`：`desktopSocketUrl(orbId, ticket)` 与 `openDesktopSession` 不带屏幕；noVNC 1.7.0。
- `DesktopPanel.tsx:979-1013` 的 `OrbDesktop` 以 orb 为参数，`key={orb.id}`；`DesktopDock.tsx` 的应用 / 窗口操作、`useOrbDesktopControl` 等都按 orb。
- `AssistantComputerPage.tsx`：`/assistant/b/:botId/computer` 用 `useBotComputer(botId)` 取 `orbId`，「桌面」页签直接渲染那台 orb 的 `OrbDesktop`；共享电脑上所有 Bot 拿到同一个 `orbId`、同一块屏。
- 桌面端与移动端壳直接加载 Web，不需要改（`docs/desktop.md:3`；`web/src-tauri` 里没有 VNC 代码）。

**参考实现**（RokBot / 原版 Grok Bot）：
- 每个 Bot 一块 fork 显示，`:1` 之外从 `:2` 起分配；一块显示一整套 dbus + X + VNC + WM + 执行 daemon，端口按显示号偏移（`box-contract.generated.mjs:110-112`）。
- 每块屏独立 Chromium user-data-dir（`box-chrome:107-125`），原因是同一目录第二个 Chromium 会把命令交给已运行实例后退出。
- 空闲屏分 park（停进程、留 Profile）与 stop（删 Profile）两档；空闲判定综合忙标记、最近使用、在途调用与是否有人在看（`computer-box-windows.mjs:136-155`）。
- 客户端按屏选择连接，目标屏没就绪时返回 pending，绝不退回显示另一块屏（`box-desktop-display.mjs:390-430`）。
- 不借：共享 websockify + token 目录、shell 版座位表 CAS、每 1.5 秒 CDP 轮询合并 cookie、只靠提示词约束同屏并发。

## 已定决策（2026-12-04 主人确认）

- **D1 屏幕按需创建，空闲就 park，不设活跃上限**：
  - 某个 Bot 第一次用共享电脑（`computer_*`、录屏、主人打开它的屏）时创建；
  - 空闲 15 分钟（没有在途调用、没有观看者、没有用户持有、没在录屏）就 park：先把租用的 Profile 写回，再停掉这块屏的进程，保留 Profile 目录；下次再用重新拉起；
  - 不设同时活跃的屏幕数上限，由 orb 规格兜底；文档写明内存开销与「需要时调大电脑规格」。
- **D2 浏览器 Profile 沿用独占租约**：每块屏可以借用一个 Oryn 浏览器 Profile（`exclusive` 或 `readonly`，语义与线程 orb 相同），冻结、停机、park 前写回；同一个 Profile 同一时间只能被一块屏独占。租约的持有者从「orb」改为「orb 上的一块屏」。
- **D3 每块屏一把锁，持有者是对话**：同一 Bot 的第二个对话在自己的屏上排队，最多等 60 秒，超时报 `screen_busy`；空闲 2 分钟或持有对话回合结束就释放。新 orbd 上取消 M44 共享电脑的跨 Bot 整机租约。
- **D4 远程桌面按屏切换**：每个 Bot 的电脑页默认显示它自己的屏；共享电脑的「桌面」页签加屏幕切换器，主人可以看、可以接管任意一块屏。不做缩略图总览。

## 计划作者定的默认（随实现可调，改动记入执行记录）

- **屏幕标识**：
  - orbd 只认不透明的屏幕 id（`^[a-z0-9]{1,16}$`），不知道 Bot。`main` 保留给原有的 `:1`。
  - 共享电脑上：主 Bot 用 `main`（主人原来看到的那块屏、原来的 Profile 目录与录屏都不动），专职 Bot 用它的 `short_id`。
  - 独立电脑与线程 orb 只有 `main`。
- **显示号与端口**：新屏从 `:2` 起取第一个空闲号（跳过已存在的 `/tmp/.X<N>-lock` 与 socket）；每块屏的 vnc socket 为 `~/.oryn/desktop/screens/<id>/vnc.sock`；每块屏一个 CDP 前门监听 `127.0.0.1:0`（`main` 仍是 7822），地址写进这块屏的执行器覆盖层。
- **每屏一套**：Xvnc、openbox、session dbus（AT-SPI 窗口树按 bus 区分，共用会串）、窗口监视、Chromium（`~/.oryn/desktop/screens/<id>/profile`，`main` 保留 `~/.oryn/desktop/profile`）、CDP 前门、控制状态、观看者计数、录制器（文件落 `~/recordings/<id>/`，`main` 仍在 `~/recordings/`，各保留 20 个）。
- **一块屏崩溃不牵连别的屏**：监督与退避按屏。
- **执行器每屏一个**：`computer.call` 加 `screen`（缺省 `main`），orbd 按屏维护执行器进程，env 里的 `DISPLAY`、`DBUS_SESSION_BUS_ADDRESS` 与覆盖层的 `browser.cdpUrl` 按屏写；工具定义与屏无关，仍按电脑缓存。park 时一并停掉这块屏的执行器。
- **出口转发器**：来源归属接受所有屏的浏览器进程组。
- **控制面驱动 park**：orbd 在 `desktop.state` 里按屏上报 `lastActiveAt`、观看者数、在途调用、录制状态；控制面的 park 循环（1 分钟一轮）对空闲满 15 分钟的屏先写回 Profile 再让 orbd park。整台电脑冻结仍按现有规则，与 park 无关。
- **人机控制**：控制状态、接管与交还、CDP 挂起、接管时停录都按屏；用户接管 A 屏不影响 B 屏。助手仍然收不到接管的 steer（现状如此，见非目标）。
- **锁（D3）的范围**：所有经执行器的 `computer_<name>` 调用与录屏开始都取这块屏的锁；`computer_status`、`computer_upload`、`computer_download` 不取锁（与 M44 一致）。错误码 `screen_busy`，消息写明持有的对话标题。
- **REST 与协议**：
  - 现有 `/orbs/{id}/desktop/*` 与桌面 WS 加可选 `screen` 查询参数，缺省 `main`；线程 orb 的客户端零改动。
  - `Orb.desktop` 保持为 `main` 屏；新增 `Orb.screens?: OrbScreen[]`，只在支持多屏的电脑 orb 上有值。
  - `AssistantComputer` 加 `screen`（这个 Bot 的屏幕 id）与 `shared`。
  - 新增 `PUT /api/v1/bots/{id}/computer/profile {profileId, mode} | DELETE`：给这个 Bot 的屏借用 Profile；独立电脑上作用于它的 `main`。助手经 `oryn` 调用为 `opDeny`（只有主人能做）。
- **特性位与降级**：orbd 在 hello 里声明 `desktop-screens`。控制面看到旧 orbd 时，共享电脑回到 M44 的行为（单屏 + 跨 Bot 整机租约），`AssistantComputer.screen` 返回 `main`，Web 不显示切换器。
- **归档与删除**：Bot 归档时 park 它的屏（Profile 写回、目录保留）；取消归档后按需再起。删除屏（连同目录）只在电脑重置时发生。

## 方案

### 1. orbd：屏幕管理器与每屏显示栈

- 把 `desktop` 拆成共享部分（受管策略、Profile 归档工具、应用清单、出口转发器归属）与 `screen` 子结构；`main` 屏就是原来的那套。
- 显示号、socket、`cleanStale`、`xSocket`、`baseEnv` 的 `DISPLAY`、`xdpyinfo` / `ffmpeg -i`、`desktopapi` 的 `Display` 字段全部参数化到屏。
- `screens` 管理：`ensure(id)`（创建或从 park 恢复，单飞）、`park(id)`、`list()`；park 时停 Chromium → 执行器 → openbox → dbus → Xvnc，保留目录。
- 每屏一个 CDP 前门；`waitUserRelease` 按屏。
- `desk` 流头加 `screen`（缺省 `main`）；目标屏不存在时 orbd 先 `ensure` 再对接，ensure 失败回错误行，不退回别的屏。
- 本机 API：`/desktop/*` 加 `?screen=`；新增 `POST /desktop/screens/{id}/ensure|park`、`GET /desktop/screens`。
- `desktop.state` 增加 `screens[]`（每块屏的 `id, display, state ∈ starting|ready|parked|failed, displayReady, browser, control, windows, apps, profileId?, profileMode?, dirty, recording, viewers, inflight, lastActiveAt`）；顶层字段保持为 `main` 屏，旧控制面照旧可读。
- hello 声明 `desktop-screens`。

### 2. orbd：每屏的执行器

- `computer` 改为 `map[screen]*computerProc`；`computer.call|cancel` 带 `screen`；`computer.start`（取工具定义）用 `main` 的执行器。
- 每屏执行器的 env 与覆盖层按屏写（`DISPLAY`、`DBUS_SESSION_BUS_ADDRESS`、`browser.cdpUrl`）。
- 空闲计时按屏；park 停这块屏的执行器。

### 3. 存储（`0107_desktop_screens.sql`）

- `orb_desktops` 重建为主键 `(orb_id, screen)`，现有行 `screen = 'main'`；新增列 `state`、`last_active_at`。
- `browser_profiles` 加 `holder_screen TEXT`；部分唯一索引改为 `(holder_orb_id, holder_screen)`；现有持有者回填 `main`。
- Down 对称：只保留 `main` 行，其余屏的租约释放。

### 4. 控制面：桌面服务与 orbs 按屏

- `internal/desktop`：所有以 `orbID` 为键的函数改用 `deskKey{orbID, screen}`（装载、写回、接管、`HandOver`、`SetOrbProfile`、`Save`、`SetBrowser`、`SetControl`、`holds`）；`BeforeFreeze` / `BeforeShutdown` / `BeforeReady` 遍历这台 orb 的屏。
- 桌面 WS 加 `?screen=`，观看者上限按屏（每屏 8 个）；`DialDesk(orbID, screen)`。
- park 循环：读 `orb_desktops` 镜像，空闲满 15 分钟的非 `main` 屏 → 有租约先 `checkin(close)` 写回 → orbd `park`；`main` 屏不 park（保持现状）。
- `orbs.View` 组装 `Orb.screens`；`EventDesktop` 带屏。

### 5. 控制面：助手电脑（coord）

- `compTarget` 加 `screen`：共享电脑且 orbd 支持多屏时，主 Bot → `main`，专职 Bot → 它的 `short_id`；其余情况 `main`。
- `computerProxy` 与录屏带 `screen`；屏未就绪时先 `ensure`。
- 锁（D3）：`leaseBook` 的键改为 `<电脑键>/<屏幕>`，持有者改为对话；同对话直接续期，别的对话排队 60 秒，超时 `screen_busy`；回合结束与 2 分钟空闲释放。旧 orbd 降级时保留 M44 的整机 Bot 租约。
- `computer_status` 结果加 `screen`。
- REST：`AssistantComputer.screen`、`shared`；`PUT|DELETE /bots/{id}/computer/profile`；Bot 归档时 park 它的屏。
- apiPolicy：新操作登记，计数测试同步。

### 6. Web

- `session.ts`、`OrbDesktop`、`DesktopView`、`DesktopDock`、控制 / 浏览器 / Profile / 应用 / 窗口相关的 query 与 mutation 都加 `screen` 参数；缓存键带屏；`key={orb.id + screen}`。
- 助手电脑页：「桌面」页签默认这个 Bot 的屏；共享电脑上页签顶部加屏幕切换器（每块屏显示 Bot 头像、名字与状态：运行中 / 已休眠 / 有人接管），切到 park 的屏时连接会先唤醒它，没就绪显示「正在启动这块屏」，不显示别的屏。
- Bot 详情页的电脑卡加「浏览器 Profile」选择（不借用 / 某个 Profile + 独占或只读），说明同一 Profile 只能被一块屏独占。
- mock：共享电脑两块屏、park 状态与 Profile 选择。

### 7. 文档

- `docs/protocol.md` 新章节「M45：每 Bot 一块屏幕」，并在 M8 / M19 / M25 / M44 的单屏表述处指向它。
- `docs/features.md` 助手的电脑与专职 Bot 段；README；调研报告 B3 行改为已落地。
- 写明：分屏不是隔离，`computer_bash` 能看到也能操作别的屏；每块屏的内存开销与调大电脑规格的建议。

## 步骤（每步单独提交，带测试）

1. **S1 orbd 屏幕管理器与显示栈**：方案 1。验收：`go test ./internal/orbdrt/ -run 'Desk|Screen|CDP|Record' -count=1`；在本机（有 Xvnc / openbox / Chromium）起两块屏，各自的 vnc socket、CDP 前门、录屏文件互不相干；park 后再 ensure 仍能连上，Profile 目录还在。
2. **S2 orbd 每屏执行器**：方案 2。验收：`go test ./internal/orbdrt/ -run 'Computer' -count=1`；两块屏的执行器 env 中 `DISPLAY` 不同，`computer.call{screen}` 到达对应进程。
3. **S3 存储**：`0107_desktop_screens.sql`、sqlc、`make gen`、迁移重放测试。验收：`go test ./internal/store/ -count=1`；`make check-gen` 干净。
4. **S4 桌面服务与 orbs 按屏**：方案 4。验收：`go test ./internal/desktop/ ./internal/orbs/ -count=1`；两块屏各借一个 Profile、各自写回；同一 Profile 独占时第二块屏触发接管；park 前写回；WS 按屏连接与观看者上限。
5. **S5 coord**：方案 5。验收：`go test ./internal/coord/ ./internal/api/ -count=1`；两个 Bot 同时调用共享电脑互不等待；同一 Bot 两个对话第二个排队、超时 `screen_busy`；旧 orbd 降级回 M44 行为。
6. **S6 Web**：方案 6。验收：`bun run check`；相关 vitest；mock 下 1280 与 390 宽截图（屏幕切换器、Bot 详情页 Profile 选择）。
7. **S7 端到端**：`internal/server/e2e_m45_test.go`：两个 Bot 用共享电脑 → 分到不同屏 → 各自调用互不阻塞 → 同 Bot 第二对话排队 → 给一块屏借 Profile 并写回 → 空闲 park 后再用恢复 → Bot 归档时 park。
8. **S8 文档**：方案 7。

全部完成后跑：
- `go test ./internal/orbdrt/ ./internal/desktop/ ./internal/orbs/ ./internal/coord/ ./internal/api/ ./internal/store/ ./internal/server/ -count=1`
- `go vet ./...`
- `make check-gen`
- Web `bun run check`

## 非目标

- 独立电脑与线程 orb 的多屏（只有 `main`）。
- 助手的 `desktop_ask_user`、用户接管时给助手发 steer（助手在协调宿主里，没有现成通道；另立里程碑）。
- 所有屏幕的缩略图总览（D4）。
- 输入法、音频。
- 屏与屏之间的隔离（文件系统、进程、网络共享）。
- 活跃屏幕数上限与按内存压力 park（D1）。

## 风险

- **内存**：每块屏是 Xvnc + openbox + dbus + Chromium + 一个 omp 执行器；仓库里没有实测，助手电脑默认机型可能只有 4 GB。S1 在本机测一块屏的常驻开销并记入执行记录与文档；没有上限时，靠 park 与主人调大规格。
- **执行器粒度**：每屏一个 omp 进程是最大的新增开销；如果 S2 发现 omp 支持按调用设置 env，再改回单进程。
- **Profile 租约模型改键**：`internal/desktop/sync.go` 有 1100 行以 `orbID` 为键的逻辑，接管、围栏、只读降级都要按屏重新验证；S4 先把现有测试全部改成 `main` 屏跑通，再加多屏用例。
- **旧 orbd**：没有 `desktop-screens` 时必须完整回到 M44 行为；S5 有专门测试。
- **process provider 的显示号冲突**：在宿主上跑 orbd 时 `:2` 等可能已被占用，分配时跳过已存在的锁与 socket（`ORYN_DESKTOP_X11_TMPDIR` 仍用于测试）。
- **录屏与控制的耦合**：`needRecordStop` 与 `changeControl` 按屏拆分时容易出竞态，S1 加并发测试。
- **分屏不是隔离**：`computer_bash` 可以 `DISPLAY=:2 xdotool` 操作别的屏；文档与 UI 文案不得暗示隔离。

## 执行记录

- **S3（2026-12-04，`bfe02447`）**：`0107_desktop_screens.sql`：`orb_desktops` 主键 `(orb_id, screen)`，加 `state`、`last_active_at`；`browser_profiles.holder_screen` 与按屏的部分唯一索引；屏幕 id 以 CHECK 约束校验（漏传 `Screen` 会直接报错，不会写进空 id）；新增触发器在 `holder_orb_id` 清空时一并清 `holder_screen`。偏离：`state` 与 `last_active_at` 由单独的 `SetOrbDesktopActivity` 写（sqlc 不能在 upsert 的冲突分支里做「未给就保留」），S4 在同一事务里接着调。
- **S1+S2（2026-12-04，`9f36668e`）**：`internal/orbdrt/deskscreens.go` 屏幕管理器；每屏显示栈、dbus、CDP 前门（非 main 监听 `127.0.0.1:0`，park 后端口保留）、控制状态、录制器、执行器；desk 流按 `StreamHeader.Screen` 选屏，未知或启动失败回 `screen_unavailable`，绝不退回 main。偏离与补充：
  - `screens[]` 只在这台 orb 出现过非 main 屏后才上报（线程 orb 与独立电脑的上报不变）；
  - 额外的 schema：`LinkCtlProfileModeParams.screen`（跨屏接管 Profile 用）、`LinkDesktopScreen.readonlyReason`；
  - 新屏缺省「不用 Profile」，浏览器不等控制面；`PUT|DELETE /desktop/profile?screen=` 会建出 park 状态的屏，便于首次使用前装载；
  - 非 main 屏不跑工作区恢复脚本；
  - omp 的 `oryn_tool_call` 不能按调用设 env（bash 继承进程 env，computer worker 取进程的 `DISPLAY`，`cdpUrl` 启动时读设置），所以必须每屏一个执行器；
  - **实测**（本机 `:7`，Chromium 打开 `about:blank` 约 15 秒后）：显示栈 PSS 约 229 MiB（Chromium 9 个进程 205 MiB、Xvnc 16 MiB、openbox 7 MiB、dbus 1 MiB），空闲 omp 执行器 PSS 约 168 MiB；**每多一块屏约 400 MiB**。4 GB 的电脑同时活跃 4–5 块屏就会吃紧，文档要写明调大规格。
- **S4（2026-12-04，`9f36668e`）**：`internal/desktop` 改用 `deskKey{OrbID, Screen}`；非 main 屏的 orbd 调用只在 orbd 声明 `desktop-screens` 时发出（旧 orbd 会忽略 `screen` 把请求落到 main），否则 `orbd_outdated`；上报里消失的屏标 `parked` 而不删行（行上挂着 Profile 绑定、本地修订与围栏）；park 循环先用镜像与控制面自己的 WS 观看者数筛选，再向 orbd 复核，写回失败只记日志继续 park（目录保留）；park 后租约仍留在这块屏上。偏离：`/desktop/proxy` 不分屏（出口转发器整台一个，助手电脑固定直连）；`HandOver` 只作用于 main（热换只发生在线程 orb）；`internal/server/adapters.go` 的 `orbs.Event` 转换改为逐字段拷贝。
- **S5（2026-12-04，`9f36668e`）**：`compTarget.withScreen` 选屏；屏幕锁键 `<绑定键>/<屏幕>`、持有者为对话，错误码 `screen_busy`（409）；`screen_unavailable` 映射 503。偏离：先解析电脑再取锁（用屏幕锁还是 M44 整机租约取决于 orbd 是否支持多屏）；独立电脑在新 orbd 上也加屏幕锁（同一 Bot 的多个对话同样会踩踏）；电脑离线时 REST 的 `screen` 按是否上报过 `Orb.screens` 推断。复核时补了一处：旧 orbd 上给专职 Bot 借 Profile 原本会落到主 Bot 的 main 屏，改为回 `orbd_outdated`（`TestComputerProfileOldOrbd`）。
- **S6（2026-12-04，`d79be5ff`）**：按屏的远程桌面与屏幕切换器（tablist 语义）；所选屏写进 `?screen=`；非 main 屏未就绪只显示「正在启动这块屏」，4409 提示不支持分屏；Bot 详情页电脑卡的浏览器 Profile（409 时说明持有者并可改只读）。偏离：`BrowserProfileHolder` 没有屏字段，Profile 菜单的「使用中」只能按 orb 判断，同一电脑另一块屏的占用要等 PUT 回 409；顺手改了 M44 的电脑卡说明（原文说「同一时间只有一个 Bot 在用」）。
- **S7（2026-12-04，`3200a58a`）**：`TestE2EM45` 七环全过（真实 orbd + fakedesk，真实空闲判定与 park 循环，测试钩子 `deskParkConfig` 拨快时钟）。发现并修复一个缺陷（`7816f433`）：非 main 屏的 `vnc.sock` 与 `run/bus` 放在 `HOME/.oryn/desktop/screens/<id>/` 下，process provider 的 HOME 较长时超过 unix socket 107 字节上限，Xvnc 绑不上、屏永远起不来；改放 `<TMPDIR>/oryn-scr-<HOME 摘要>/<id>/`，目录须为本用户独占（拒绝预建目录与符号链接），e2e 改回长根目录兼作回归。「缩短等待后 `screen_busy`」只在 coord 包测（等待时长是包内字段）。
- **S8（2026-12-04，`63f87fb2`）**：`docs/protocol.md`「M45：每 Bot 一块屏幕」，M8 / M19 / M25 / M44 加指向；features、README、调研报告。复核时删掉了桌面服务里没有调用方的 `EnsureScreen`（屏幕由 orbd 在 `computer.call`、desk 流与录屏前的 ensure 时拉起），并修正 `OrbScreenQuery` 的说明（`95b9bd53`）。
- **自动 park 的竞态（2026-12-04）**：原来控制面先 `GET /desktop/screens` 复核空闲，再关闭式写回，再 `POST …/park`。复核之后 orbd 仍可能登记新的 `computer.call`、观看者、CDP 连接、应用启动、录屏或接管，park 随后会把刚开始的工作一起杀掉。改法：
  - orbd 新增 `POST /desktop/screens/{id}/reserve?idleMs=`。它在保护活动计数的 `desktop.mu` 里复核空闲，登记一个 5 分钟过期的随机令牌。
  - 所有活动登记点统一经 `activeLocked` 作废令牌：执行器调用开始、观看者加入、CDP 前门新连接、应用启动与窗口操作、`browser/start`、显式 ensure、录屏开始、接管与交还；控制状态的任何变化也作废令牌。导出、`keep=1` 与 `profile.mode` 不经过这里。
  - `park?token=` 在同一把锁里确认令牌有效、屏不在用，并在这一步置 `parked`，否则回 409 `screen_busy`、什么都不停。不带令牌仍是强停（归档）。
  - 登记在途调用 / 观看者与检查 `parked` 合成一步（`beginCall`、`viewerJoin`、`touch`）。`computer.call`、desk 流与显式 ensure 撞上正在 park 的屏时，经 `ensureActive` 等 park 拆完重新拉起。desk 流改为在对接 Xvnc 之前登记观看者，没对接上用 `viewerUndo` 撤销。CDP 前门回 503，应用、窗口、`browser/start` 与录屏开始回 409 `not_ready`。
  - 控制面 `park` 改为 reserve → 带令牌 park → park 成功后才写回；两处 409 都放弃、不报错，镜像不标 `parked`。删掉了旧的复核 `orbdScreen`。
  - 复核时补了一个漏洞：最初的顺序是 reserve → 关闭式写回 → 带令牌 park，而 `mode=closed` 导出会无条件关浏览器。预留之后如果来了新活动，park 虽然回 409，Chromium 已经被关掉了。改为 park（优雅关 Chromium、Cookie 落盘）成功后，再从磁盘做 `GET /desktop/profile/export?mode=stopped`：
    - `stopped` 同 `closed`（成功后 `dirty=false`），但绝不关浏览器。park 之后屏若已被新活动重新拉起、浏览器又在跑，回 409 `browser_running`；控制面这次不写回，`dirty` 保留，交给之后的冻结、停机或手动保存。
    - 导出全程持 `opMu`，`launchBrowser` 也要取 `opMu`，所以导出期间重新拉起的屏要等导出结束才起 Chromium。
    - 已 park 的屏照样能导出（标记与 `profile/` 都保留），租约与围栏语义不变。
    - 归档强停也统一成这个顺序：一条代码路径，强停只少了预留与令牌。
  - 偏离：空闲门槛改由 orbd 按自己的时钟复核，e2e 不能再靠拨快控制面时钟骗过复核。`TestE2EM45` 改为空闲门槛 1 秒，平时把桌面服务时钟拨慢 1 小时，第 6 步拨回真实时钟。
  - 没有新增 hello 特性：reserve 与 M45 同批发布，不存在只认 `desktop-screens`、却没有 reserve 的 orbd。
  - 测试：
    - `TestScreenReserveBarrier`：覆盖调用、观看者、录屏、接管、CDP 与预留过期；
    - `TestScreenCallDuringPark`：覆盖 park 拆进程期间到达的调用；
    - `TestScreenIdleParkKeepsBrowser`：独占且 dirty 的 Profile、浏览器在跑、开着一条 CDP 连接，预留后插入 CDP 新连接或 `computer.call` 再走空闲 park → 原 Chromium 存活、CDP 连接还通、dirty 仍为 true、没有导出；正常路径归档有效、dirty 清掉；`stopped` 遇到运行中的浏览器回 `browser_running`；导出持 `opMu` 时重新拉起的屏起不了浏览器；
    - 控制面的 `TestParkIdleScreen` 已重写，校验 park 被拒不导出、先 park 后导出，以及 `browser_running` 时跳过写回。
