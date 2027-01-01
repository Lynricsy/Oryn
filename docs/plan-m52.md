# M52：系统分享深度接入（实施计划）

> 状态：已审批，实施中（2026-12-11）。协议见 [`protocol.md`](protocol.md)「M52：系统分享」。主人 2026-12-11 分三轮拍板：
>
> - **iOS 分享扩展在扩展内完成**：扩展里用原生界面选落点；写了一句话就直接发出，不离开当前 App；没写就存下来，下次打开 Oryn 时预填到所选落点。
> - **落点**：新线程（可选项目）、最近的工作线程、全局助手与 Bot 的主线、Space 的协调对话。不做「只存进文件库」。
> - **Space 协调对话开通文件**：服务端与输入框都放开，走助手文件库那一池。
> - **桌面端分享进来做标准档**：「打开方式 → Oryn」、拖到 Dock 或任务栏图标、macOS「服务」菜单、Windows「发送到 → Oryn」、Linux「打开方式」。不做 macOS Share Extension 与 Windows sparse package 分享目标。
> - **跨设备接力**：苹果 Handoff 加二维码；不做服务端接力。
> - **分享出去的入口**：链接类分栏（「给自己的设备」「给别人看」「带走副本」），文件类直达系统分享面板。
> - **公开分享页的预览卡片**：按线程生成图片，用控制面已有的无头 Chromium 渲染器；渲染不了时退回固定品牌图。
> - **二维码**：码里是普通网址，网页与登录页给「在 App 中打开」按钮。不做 App 内扫一扫。
> - **iOS 扩展里的新线程直接开**：按首页缺省执行环境，扩展里可选项目。
> - **顺序先出后进**：① 分享出去（全平台）② 落点选择页，加 Android 直达与选中文字菜单 ③ 服务端投递接口，加 iOS 扩展 ④ 桌面分享进来，加 PWA ⑤ 预览卡片、二维码、Handoff。
> - **开发期的 iOS 自测用 ZenithServerUS 上的 x86Sim**，不进 CI。

## Context

Oryn 现在与系统分享的接触面只有一处：Android 能收 `ACTION_SEND`，内容只能进首页的新建线程框。iOS 没有分享入口，任何平台都不能把 Oryn 里的东西交给系统分享面板，链接贴到聊天软件里没有预览。

本里程碑做三条线：

1. **分享进来**：从别的 App 把文本、图片、文件交给 Oryn，并能选落点。
2. **分享出去**：把线程链接、artifact 导出物、图片、表格、写作块、文件交给系统分享面板。
3. **跨设备接力**：Handoff 与二维码。

三个贯穿全文的取舍：

- **分享进来的是材料，不是指令。** 把消息发给线程等于让 agent 开工，有费用和副作用。所以除 iOS 扩展里主人亲手写了话的情况外，分享只做预填，由主人在正常输入框里补话并发送。
- **分享出去的是访问权还是副本。** `/t/<id>` 只有主人登录后能看；`/s/<slug>` 是经过密钥扫描的公开链接；导出文件是脱离管控的副本。入口按这三类分栏。
- **自托管决定了链接形态。** Universal Links 与 App Links 要把域名打包进应用，每个用户的服务器域名不同，所以不做；继续用 `oryn://`，网页上给「在 App 中打开」。

### 命名约定

`share` 在代码里已经指「公开分享」（`share.*` 文案、`ShareDialog`、`/s/<slug>`、`thread_shares`），本里程碑不改这些名字，新代码用另外两个词：

| 概念 | 代码里的名字 |
|---|---|
| 公开分享（既有） | `share.*`、`ShareDialog`、`ThreadShare` |
| 分享进来 | `intake`：`IntakePicker`、`/api/v1/intake/targets`、文案 `intake.*`；既有的 `ShareIntake` 类型与壳事件 `share` 保留原名 |
| 分享出去 | `shareSheet`：`Host.shareSheet`、`host_share_sheet`、文案 `shareSheet.*`、菜单项 key `systemShare` |

## 现状锚点与调研

### 总体现状（已核对代码）

- Android 已有分享接收：`web/src-tauri/gen/android/app/src/main/AndroidManifest.xml:39-48` 声明 `ACTION_SEND` / `ACTION_SEND_MULTIPLE`，`mimeType="*/*"`。
- 分享内容的数据结构 `ShareIntake`（`web/src/lib/host.ts:175-180`）只有 `id`、`text`、`attachments`、`failed`，没有落点字段。
- 唯一消费方：`web/src/components/layout/AppShell.tsx:107`（`host.onShare`）→ `web/src/state/share-intake.ts` → `web/src/pages/HomePage.tsx:471`（`pendingShare`），即只能进首页新建线程框。
- iOS：`docs/mobile.md:287`「尚未完成」列有 Share Extension（App Group 容器 + 同一条上传预填流程）与 Universal Links。`web/src-tauri/Info.ios.plist:11-14` 已声明 `NSUserActivityTypes = [INSendMessageIntent]`。
- PWA：`web/public/manifest.webmanifest` 无 `share_target`；`web/public/sw.js` 存在。
- 分享出去：`web/src` 内没有任何 `navigator.share` / `canShare` 调用；只有 `navigator.clipboard`（例如 `web/src/components/thread/ThreadHeader.tsx:446` 复制 `${location.origin}/t/${threadId}`）。
- 链接：三端只有 `oryn://`（`docs/mobile.md:93,108`、`docs/desktop.md:39`）；明确不启用 App Links。
- 全仓库（`internal`、`web/src`、`web/index.html`）没有 `og:title` / `og:image` / `twitter:card`。
- 自托管约束：App Links / Universal Links 需把域名打包进应用，Oryn 每个用户的服务器域名不同，因此不适用（除官方托管域名）。

### 壳的命令与权限模型（三端共用，已核对）

- 页面是远程服务器 origin，不是 `tauri://`。JS→Rust 走 `window.__TAURI__.core.invoke`（`web/src/lib/host.ts` 的 `findInvoke`）；Rust→JS 走 `WebviewWindow::eval` 派发 `CustomEvent('oryn:host',{detail})`（`host::emit`）。
- 新增一个页面可调的 `host_xxx` 命令必须同步改五处，漏一处就在运行期被 ACL 静默拒绝：
  1. `web/src-tauri/src/host.rs`（桌面）或 `mobile.rs`（移动）里的 `#[tauri::command]`；
  2. `web/src-tauri/src/lib.rs` 的 `tauri::generate_handler![…]`；
  3. `web/src-tauri/build.rs` 的 `AppManifest::commands(&[…])`（生成 `allow-host-xxx`）；
  4. `web/src-tauri/src/webview.rs` 的 `DESKTOP_HOST_PERMISSIONS`（现 12 项）/ `MOBILE_HOST_PERMISSIONS`（现 24 项），连同同文件测试里的数量断言；
  5. `BRIDGE` 加一：`web/src-tauri/src/host.rs:37` 与 `web/src/lib/host.ts:481`（现为 13），`webview.rs` 的 `scripts` 测试断言 `"bridge":13` 同步改。页面用 `__ORYN_HOST__.bridge >= N` 判断新旧壳。
- 安全基线（`host.rs:3-4` 头注释）：`host_*` 可能被 portal iframe 里的任意页面调用，所以不得返回令牌、读写任意文件、执行命令。插件 `oryn-mobile` 自己的命令表必须为空（`plugins/oryn-mobile/build.rs`：`tauri_plugin::Builder::new(&[])`）。
- 事件日志 `eventlog::log("事件名", json!{…})`（`ORYN_DESKTOP_EVENT_LOG`）是桌面 `web/scripts/m6-accept.ts` 与 iOS 模拟器 `ci/ios-sim.sh` 的验收观察面。

### Android 现状（已核对）

- 接收链路：`OrynMobilePlugin.handleIntent`（冷启动 `bind()` 末尾 / 热启动 `onNewIntent`）→ `ShareIntake.intake`（落盘 `cacheDir/share/<id>/`，`MAX_FILES=20`、`MAX_BYTES=100MiB`，拒收本应用 provider）→ `ShareHandoff<JSObject>`（解决事件早于监听）→ Rust `Event::Share` → `MobileCore::share_received` → `process_share`（Rust 用设备令牌 `POST /api/v1/attachments?name=` 流式上传）→ `ShareOut{id,text,attachments,failed}` → 页面 `host.onShare`。
- `Shares` 槽只在内存、只保留最新一次；未配对时留在 `incoming`，进程被杀即丢。
- `AppShell.tsx:107-111` 收到后立即 `shareIntakeStore.set` + 跳 `/` + `shareAck`；`HomePage.tsx` 用 `take()` 预填。
- 通知已用 `Person` + `MessagingStyle` + `ShortcutManagerCompat.pushDynamicShortcut`（`Notifier.kt` 的 `pushConversationShortcut`，`setLongLived(true)`，id = 线程 id 末 12 位或 `oryn-assistant`）。缺：`setCategories`、`shortcuts.xml` 的 `<share-target>`、`LocusId`、清理路径。
- 头像：`NotificationAvatarRenderer.render(context, avatar)` 现画 128px 圆形位图（八色调色板 + Emoji / Nerd 字形）。
- FileProvider `${applicationId}.fileprovider` 只开放 `Pictures/`（`res/xml/file_paths.xml`）；全仓库没有对外授予 URI 的代码。
- 文本无长度上限；没有 `ACTION_PROCESS_TEXT`。
- JVM 单测无 Robolectric，只能测纯函数：`cd web/src-tauri/gen/android && ./gradlew --no-daemon :tauri-plugin-oryn-mobile:testDebugUnitTest`。

### iOS 现状（已核对）

- Xcode 工程不入库，CI 每次 `tauri ios init --ci` 生成，扩展 target 经 XcodeGen 模板 `web/src-tauri/ios/project.yml` 加入（现有唯一扩展 `NotificationService`）。target 名不得含 `_iOS`。
- 没有 App Group；NSE 与主 App 只靠共享 Keychain 访问组 `$(AppIdentifierPrefix)com.lynricsy.oryn.push`（`Shared/PushKeyStore.swift`）。设备令牌存在第一个组 `…com.lynricsy.oryn`（`secrets.rs:111-150`，未指定 access group）。
- 新扩展需要：Apple 门户新 App ID + 描述文件 + 新 secret（仿 `IOS_NSE_MOBILE_PROVISION`）+ 签名脚本（仿 `ci/ios-nse.sh`）+ `mobile.yml` 的产物断言与 IPA 校验；加 App Group 需重新导出主包描述文件。
- `INSendMessageIntent` 已在 `Shared/PushContent.swift` 的 `makeCommunicationContent` 里构造并 `donate`，但只有 incoming 方向。
- iOS 的 `listen` 没有 `Event::Share` 分支；`IosNative::share_ack` / `toast` 是空函数。没有 `UIActivityViewController`、`NSUserActivity`、Associated Domains。
- 最低 iOS 16.4（2027-01 由 15.0 调高，更旧的不再支持；App 的 `minimumSystemVersion` 随下次发 App 改）；CI 用 Xcode 27 / SDK 27.1。CI 的模拟器作业不驱动系统分享面板，只能断言扩展在包里；扩展被调起、App Group 与钥匙串组在开发期用 x86Sim 验（见下文「x86Sim」），Handoff 与真实签名只能 TestFlight 真机。

### 桌面现状（已核对）

- 已装插件：opener、deep-link、notification、single-instance（带 `deep-link` feature）、global-shortcut、window-state、updater、autostart。没有 dialog / fs / clipboard-manager / shell。
- macOS 原生调用走 `objc2` 栈（`chrome.rs` 的 `mod mac`），`objc2-app-kit` 没开 `NSSharingService*` / `NSPasteboard` feature。Windows 没有直接依赖 `windows` crate。Linux 只用 `gtk 0.18` 读设置。
- 窗口建时调了 `.disable_drag_drop_handler()`（`webview.rs` 的 `create_main`），所以拖文件走 HTML5（`web/src/components/composer/FileDrop.tsx` 的 `useFileDrop`），拿到的是浏览器 `File`。
- argv 入口 `Args::parse` / `on_second_instance`（`lib.rs`）不认文件路径；带 `oryn:` 链接时忽略其它参数。`on_run_event` 未处理 `RunEvent::Opened`。没有 `bundle.fileAssociations`。
- 桌面只授权一个服务器 origin，换 origin 整进程重启。
- 检查命令：`cd web && bun run build:launcher`，然后 `cd src-tauri && cargo fmt --check && cargo clippy --locked -- -D warnings && cargo test --locked`。

### Web / 服务端现状（已核对）

- **公开分享页**：`/s/<slug>` 由 `internal/share/pages.go:63` 的 `PageHandler` 处理：校验 slug → `.md` 后缀走 `serveMarkdown` → 其余改写路径为 `/` 交给 `spa.ServeHTTP`（纯 `http.FileServerFS`，`internal/webui/webui.go`）。没有服务端模板或注入机制；这里是注入 Open Graph 的唯一位置。可用字段：`publicTitle(sc.title)`、`PublicIdentity(ctx, slug)`（`PublicRoleIdentity{key,role,name?,avatarIcon,avatarImage}`）、`PublicEntries`（受 `share/readbudget.go` 读取预算约束）。标题里的图标前缀用 `internal/glyph.ParseTitleCard` 剥离。没有现成的 og:image 接口。
- 线程分享没有过期时间，只能撤销（`thread_shares` 表无 `expires_at`）。
- **可分享对象与现有入口**：
  - 线程链接：`ThreadHeader.tsx:442-449`（复制 `${location.origin}/t/${threadId}`，无失败提示）；公开分享 `components/share/ShareDialog.tsx`（`share.url` = `<PublicURL>/s/<slug>`）。
  - artifact：导出走 `api/artifact-queries.ts:588` 的 `fetchArtifactExport(id, format, version?)` 返回 `{blob, disposition}`，格式 `html|zip|md|pdf|project|mockup-png|mockup-pdf|original`；发布地址 `ArtifactPublication.url`；入口 `components/artifacts/ArtifactMenu.tsx`、`SharePopover.tsx`。
  - 下载统一入口：`web/src/lib/artifacts/download.ts` 的 `downloadBlob(blob, name)` / `downloadUrl(url, name)` / `dispositionName(header)`。
  - 图片：`lib/context-menu/image-actions.ts`（复制、下载、引用到输入框；没有分享）。表格 PNG：`components/markdown/Table.tsx`。
  - 写作块：`components/transcript/WritingBlock.tsx`（`DraftAttrs{to,subject,title}`、`openInMail` 用 `mailto:`、`downloadDocx`）。
  - 文件面板 `FileBrowser.tsx:376-385`、助手文件库 `LibraryPanel.tsx`。
- **二维码已有**：依赖 `uqr`，`web/src/lib/pair-qr.ts`（`pairUri(origin)`、`qrModules(text)`），通用组件 `web/src/components/ui/QrCode.tsx`（props `{text,label,testId?,className}`），现用于 `pages/settings/DevicesSettings.tsx` 的 `PairQr`。
- **接收落点的接口**：
  - 附件：`POST /api/v1/attachments?name=&threadId=`（octet-stream，cookie+CSRF 或设备 Bearer，上限 `attachments.max_mb` 默认 1024 MiB，未绑定 24 小时清理）。前端 `lib/attachments.ts` 的 `uploadAttachment`。
  - 新建线程：`POST /api/v1/threads`（`CreateThreadRequest`：`prompt`、`executor` 必填，可带 `projectId`、`spaceId`、`attachments`≤20）。
  - 已有线程发消息：没有 REST，只有 realtime WS 帧 `{type:"prompt",message,orynAttachments?,orynFiles?}`（`state/actions.ts:60-90`）。
  - 全局助手：`POST /api/v1/assistant/conversations`（`files` 为文件库 id）；主线 `GET /api/v1/assistant/main`。助手用 `orynFiles`（文件库，单文件 100 MiB，`POST /api/v1/assistant/files`），工作线程用 `orynAttachments`，两个池子不通。
  - 线程 composer 预填：`state/composer-drafts.ts` 的 `insertIntoComposer(threadId, text)`、`enqueueComposerFiles(threadId, File[])`、`patchComposerDraft`。缺口：没有「把已上传的 `Attachment` 放进任意线程 composer」的入口（只有 rewind 用的 `enqueueComposerRestore`）。
- **最近线程**：`GET /api/v1/threads`（按 `updatedAt` 降序）；`Thread` 有 `color` 字段，图标编码在 `title` 前缀里（前端 `lib/title.ts` 的 `parseTitleCard`）。前端 `indexStore`（`state/stores.ts:84`）。
- **PWA**：`sw.js` 只处理 `push` / `notificationclick`，没有 fetch 处理器；`registerServiceWorker`（`lib/push.ts:80`）在 Tauri 壳里跳过；manifest 无 `share_target`。
- **深链接是封闭集合**（`deeplink.rs` 的 `parse`）：只有 `thread/<id>`、`open`、`stats`、`automations`、`pair?server=`。
- 检查命令：`cd web && bun run check && bun run test`；改 `schema/openapi.yaml` 后 `bun run gen:api` 且 Go 侧重新生成 `internal/apigen/apigen.gen.go`；`i18n/locales.test.ts` 要求 zh-CN 与 en 的 key 完全一致；mock 模式需同步 `web/src/mock/`。

### 同类产品做法（外部调研；【读】= 读到原文，【摘】= 仅搜索摘要）

- **AI 助手类都不在分享面板里选落点**：Claude iOS 走 App Intent「Ask Claude」直接发起新对话【读】；Gemini Android 分享后直接进完整 App 的新对话【读】；ChatGPT / Perplexity 未查到官方分享入口。
- **IM 类把会话发布给系统**：Telegram / Slack / Discord 在分享面板顶部列出最近会话（Android Sharing Shortcuts、iOS `INSendMessageIntent` 建议行），点应用图标才进自己的选择页【摘】。
- **笔记 / 任务类在扩展内完成**：Notion（扩展内选 workspace 与目标页后 Save）、Todoist（扩展内填任务；Android 拆成「Task」「Comment」两个入口）、Obsidian（预设 Location：新建笔记 / 追加到日记 / 选已有笔记）、Things（只收纯文本，其它类型让系统隐藏入口）【读】。
- **五种模式**：扩展内完成；扩展只落盘、主 App 处理；会话行直达；预设落点；窄接收。
- **自托管产品的链接**：Mattermost 用自定义 scheme 带 host；Home Assistant 用官方中转域（实例 URL 只存客户端）；Bitwarden 只给网页链接。

### 平台约束（外部调研）

- **iOS Share Extension**：官方不允许扩展打开宿主 App（仅 Today widget 例外），社区用 responder chain 调 `openURL` 属于不受支持的做法【读】。与主 App 通信只有 App Group 共享容器。`loadFileRepresentation` 的临时文件必须在回调内拷出。苹果建议扩展内上传用后台 `URLSession`（独立 identifier + `sharedContainerIdentifier`，`uploadTask(with:fromFile:)`），因为扩展界面关闭后进程随时会被结束；本计划改为界面不关、前台上传，理由见「计划作者定的默认」第 3 条。内存上限无官方数字。
- **iOS 会话建议行**：扩展 `Info.plist` 的 `NSExtensionAttributes.IntentsSupported = [INSendMessageIntent]`，主 App 与扩展都要 donate；扩展里读 `extensionContext?.intent as? INSendMessageIntent` 的 `conversationIdentifier`；头像至少 360px；系统不保证展示【读】。
- **Android Sharing Shortcuts**：`res/xml/shortcuts.xml` 的 `<share-target>` + `ShortcutInfoCompat.setCategories` + `setLongLived(true)`；点击后 Intent 带 `Intent.EXTRA_SHORTCUT_ID`；官方要求点击后直达会话、内容预填、不出消歧页；图标用 `IconCompat.createWithAdaptiveBitmap`；数量与启动器长按快捷方式共用上限【读】。分享出去：`EXTRA_TITLE` + `ClipData` 缩略图（`content://` + `FLAG_GRANT_READ_URI_PERMISSION`），`EXTRA_EXCLUDE_COMPONENTS` 排除自己【读】。
- **Web Share**：Android System WebView 不支持 `navigator.share` / `canShare`【读】；WKWebView 在 Tauri 里的表现有相互矛盾的报告，需实机确认。`share_target` 只对已安装的 PWA 生效（Chrome Android 76+、桌面 Chrome 89+），POST 需 `multipart/form-data`，由 Service Worker 的 `fetch` 处理并 303 重定向；Android 上 URL 常落在 `text` 字段【读】。
- **桌面**：macOS `NSSharingServicePicker` 需要 `NSView` + 锚点矩形（页面把按钮的视口矩形传给原生层）【摘】。Windows 分享出去用 `IDataTransferManagerInterop::GetForWindow` + `ShowShareUIForWindow`，不需要 MSIX；链接用 `SetWebLink`，`Properties.Title` 必填【读】。Windows 接收分享必须有 package identity（MSIX 或 sparse package）【读】。Linux 没有标准分享面板（无 `org.freedesktop.portal.Share`）【摘】。
- **Tauri**：`RunEvent::Opened { urls }` 在 macOS / iOS / Android 可用，冷启动时早于前端就绪，需暂存后由页面拉取【读】。`bundle.fileAssociations` 支持 `ext` / `mimeType` / `role` / `rank`【读】。社区分享插件都很新或个人维护（`sharekit` 0.3.1、`vnidrop-share` 0.2.2、`sharehub` 0.1.3）。
- **Handoff**：App 间接力只要求同 Team ID + 接收端 `NSUserActivityTypes` 声明同一 `activityType`，不需要 Associated Domains【读】。仓库锁定的 tao 0.37.2：macOS 的应用代理 `TaoAppDelegateParent` 只接受 `NSUserActivityTypeBrowsingWeb`，其它类型直接丢弃；iOS 的 `scene:continueUserActivity:` 不看类型，只取 `webpageURL` 转成 `RunEvent::Opened`，`userInfo` 丢失【读】。
- **链接预览**：Discord 只发一次 GET、不执行 JS、标题 70 字节 / 描述 350 字节、缓存约 30 分钟【读】；Slack 用 Range 只抓页面开头，meta 要靠前【读】；微信粘贴链接不按 `og:image` 渲染【摘】。

### Space 协调对话与文件（已核对）

- Space 协调对话（`kind = space`）现在两种池都拒收：`internal/threads/agent.go:1778-1784` 对 `kind != work` 的线程拒收 `orynAttachments`；`internal/threads/library.go:47` 的 `withLibraryFiles` 只认 `KindAssistant`；`internal/api/library.go:91` 的上传接口要求 `threadId` 是助手对话。
- Space 协调者与全局助手跑在同一台协调宿主上，文件库同步到宿主的 `~/library/{shared,threads/<线程 id>}`（`internal/orbdrt/library.go`）；同步清单不看线程类型（`internal/library/sync.go:118`）。Space 协调者已有 `read` / `write` 工具（`internal/orbdrt/coordinator.go:61`）。
- 绑定规则在 SQL 里，不看线程类型：`thread_id IS NULL OR thread_id = 本线程 OR scope = 'shared'`（`internal/store/queries/assistant_files.sql:22`）。线程删除后文件留在库里（`0025_assistant_files.sql`）。
- Space 协调者的 `create_thread` 没有 `files` 参数（`internal/coord/profile.go:421` 的 `if !inSpace`）；`internal/coord/library.go:234` 的 `threadAttachments` 只放行助手。
- 页面：`web/src/components/composer/Composer.tsx:213-217`，`canAttach = !coordinator || assistant`，`useAttachments({ library: assistant })`。
- `Space.threadId` 就是协调对话的线程 id（`schema/openapi.yaml:20164`）。

### 服务端投递（已核对）

- 没有「主人向已有线程发消息」的 REST；只有 WS `cmd` 帧。`threads.Service.CommandKeyed(ctx, threadID, key, frame, reply)`（`internal/threads/keyed.go:91`）是主人身份、带幂等键的入口：同一 key 重发不再下发，下发帧带 `orynKey`，Core 据此去重。key 的记录在内存里，每线程 256 条。
- `Command` 不检查线程是否归档（`Deliver` 才检查）。
- `prompt` 帧正文以 `/` 开头会被当作斜杠命令（`internal/threads/route.go`，`docs/protocol.md`「prompt 正文的判定」）。
- `POST /api/v1/threads` 没有幂等键。
- 设备令牌（`Bearer odt_…`）默认能调所有没有显式守卫的接口，不需要 CSRF（`internal/auth/auth.go`）。
- 新增接口必须在 `internal/coord/apipolicy.go` 登记；`internal/coord/apipolicy_test.go:99` 写死各类数量，现为 `opRead: 168, opWrite: 94, opConfirm: 76, opDeny: 217`。
- 通知头像的结构 `NotificationAvatar{kind, icon?, color?, hash?}`（`schema/openapi.yaml:22033`）由 `internal/notify/avatar.go` 解析，Android 与 iOS 的原生头像绘制都吃这个结构。
- 无头 Chromium 渲染器 `internal/artifacts/render` 的作业 `render.Job{ArtifactID, Version, Path, Query, Width, Height, Scale, PDF, DumpDOM}` 只会渲染 artifact 的页面，没有「渲染一段 HTML」的入口。
- `host_ready(bridge, lang, path)` 已经把页面的 bridge 版本带给壳（`web/src-tauri/src/host.rs:778`）。

### x86Sim（2026-12-11 在 ZenithServerUS 上读到）

- ZenithServerUS（Oryn 已登记的 SSH 主机）上的 `x86sim` 用户装有 x86Sim 0.10.2，在 Linux 上运行苹果的 iOS 27.2 模拟器运行时。入口是 `~/bin/x86sim-app x86sim <子命令>`，要带 `XDG_RUNTIME_DIR=/run/user/1000`。
- 设备两台：`iphone18pm`（iPhone 18 Pro Max，缺省）与 `iphoneduo`。`x86sim-serve` 监听 `127.0.0.1:7380`。
- 当天实测：`device list`、`dev status`、`serve status` 正常；`snapshot` 报 `iphone18pm: no app answers`，`listapps` 40 秒没有输出。用之前要先把设备重启到主屏。
- 读到的能力（其 README 与 `docs/PARITY.md`）：`install` 接受装着 `.app` 的归档（CI 产物可直接装），也接受设备包（转换时重签并保留 entitlements）；`snapshot` / `tap` / `type` 按无障碍元素驱动界面；`get_app_container <包名> groups` 给出 App Group 容器在 Linux 上的路径；另有 `documents add`、`addmedia`、`openurl`、`launch --env`、`push`。
- 文档没有写明的：第三方 Share Extension 是否出现在系统分享面板里、App Group 容器在主 App 与扩展之间是否互通、钥匙串访问组是否生效。这三项在 S3.1 用探针确认。
- 测不了的：Handoff、APNs、真实签名。
- 服务器上没有装 Rust 的 `aarch64-apple-ios-sim` 目标、XcodeGen 与 Swift Build，所以不在服务器上构建，沿用 CI 产物：`mobile.yml` 的 `ios-build` 用 `--target aarch64-sim --no-sign` 构建并上传 `ios-sim-build`。`readme-ios-shots.yml:80` 已有「本机 x86Sim 直接装它测」的先例。
- 连接页接受 `http://127.0.0.1:<端口>`（`web/src-tauri/src/config.rs` 的 `normalize_server_url`），模拟器用宿主的网络，所以手机能连到同一台服务器上监听回环地址的桩服务。

## 计划作者定的默认（主人可否决，改动记入执行记录）

1. **线程的分享对话框只有两栏**（「给自己的设备」「给别人看」）。线程没有私有导出接口，本里程碑不新增；artifact 的对话框三栏齐全。
2. **新投递接口拒收以 `/` 开头的消息**，回 400。斜杠命令只在 Oryn 的输入框里执行。
3. **iOS 扩展内上传用前台会话加进度条**，上传完才投递消息。合计超过 50 MiB 或上传失败时转成「待处理」，由主 App 下次打开时上传并预填。不用后台 `URLSession`：它的完成回调要唤醒主 App，而 tao 的应用代理不转发这个回调。
4. **待处理的分享保留 7 天**，过期在主 App 启动时清掉。
5. **落点列表**：全局助手主线在前，其后是最近 8 条工作线程（按主人最后一次发话时间），再是 Bot、Space。Android 向系统发布其中前 4 个作为直达目标。
6. **分享出去的文件暂存上限** 10 个、合计 64 MiB；超限的入口只给「保存」。
7. **旧壳保持现状**：页面遇到 bridge < 15 的壳，分享进来仍直接进首页新建线程框；壳遇到 bridge < 15 的页面，仍先上传再发旧形状。壳与服务器独立升级，两个方向都要兼容。
8. **Windows 不注册「打开方式」**（Tauri 的文件关联会抢走默认程序），只做「发送到」与把文件拖到图标；MSI 安装包没有「发送到」。
9. **Mac 接收 Handoff 依赖替换 tao 应用代理的两个方法**；真机验收不通过就降级为 Mac 只发不收。
10. **新增深链接 `oryn://go?path=<路径>`**，供「在 App 中打开」与 Handoff 承载任意站内路径，路径用既有的 `valid_app_path` 校验。
11. **Space 协调者的 `create_thread` 开放 `files` 参数**。否则协调者读得到分享进来的文件，却没法交给它派出去的工作线程。
12. **不引入第三方分享插件**，Android 也不加 `androidx.sharetarget`（最低 API 33，用不到它的向下兼容）。

## 契约（S0 冻结）

### 1. 宿主桥（BRIDGE 13 → 16）

| 版本 | 新增 | 平台 | 步骤 |
|---|---|---|---|
| 14 | 命令 `host_share_stage`、`host_share_sheet` | 全平台；Linux 返回 `unsupported` | S1 |
| 15 | 事件 `share` 的新形状；命令 `host_share_import`、`host_intake_targets_set`；`host_share_ack` 的调用时机改变 | 移动端 S2，桌面 S4 | S2 |
| 16 | 命令 `host_activity_set` | iOS、macOS | S5 |

壳按 `host_ready` 收到的页面版本决定发新形状还是旧形状。

```ts
// 事件（壳 → 页面），页面 bridge ≥ 15 时
{ type: "share", share: {
    id: string,                  // 壳生成，^[A-Za-z0-9_-]{8,64}$，同时用作投递的幂等键
    source: "share" | "text" | "open" | "service" | "extension",
    text: string | null,
    files: { name: string, mime: string, size: number }[],   // 尚未上传，至多 20 个
    rejected: { name: string, reason: string }[],
    target?: { threadId: string },   // Android 直达、iOS 建议行、扩展里已选好的落点
    note?: string,                   // 仅 extension：扩展里已选落点但没发出时写下的话
} }

// 命令（页面 → 壳）
host_share_import({ id, pool: "attachments" | "library" })
  -> { attachments?: Attachment[], files?: AssistantFile[], failed: { name, reason }[] }
host_share_ack({ id })                                   // 既有命令
host_intake_targets_set({ targets: IntakeTarget[] })
host_share_stage(<原始字节>, 头 x-oryn-name / x-oryn-mime) -> { token: string }
host_share_sheet({ title?, text?, url?, files?: string[], anchor?: { x, y, w, h } })
  -> "shared" | "dismissed"                              // 不支持的平台报错 "unsupported"
host_activity_set({ path: string, title: string } | null)
```

- `source`：`share` = 系统分享面板；`text` = Android 选中文字菜单；`open` = 打开方式、拖到图标、「发送到」；`service` = macOS 服务菜单；`extension` = iOS 扩展存下的待处理分享。
- `host_share_import` 按池上传且不带 `threadId`（未绑定，24 小时内没随消息发出就被回收），绑定发生在主人按下发送时，与现在的行为一致。`attachments` 池走 `POST /api/v1/attachments`，`library` 池走 `POST /api/v1/assistant/files`。
- `host_share_ack` 在预填成功或主人放弃之后才调用，壳此时才删暂存。现在是「页面一收到就 ack」，新流程里文件那时还没上传。
- `host_share_import` 只接受壳自己发出的 `id`，文件来自系统交给壳的那一批，页面不能给路径。`id` 只经顶层页面的事件下发，portal 的 iframe 拿不到。
- `host_share_stage` 把页面给的字节写进壳的私有缓存目录 `share-out/<token>/<净化后的文件名>`，下一批暂存开始时与启动时清空。`host_share_sheet` 用单独的限流桶，不与 `host_open_external` 共用。
- `anchor` 是触发按钮的视口矩形（CSS 像素），供 macOS 的 picker 与 iPad 的浮层定位。

页面侧的封装：

```ts
// web/src/lib/host.ts
shareSheet(p: { title?: string; text?: string; url?: string;
                files?: { name: string; blob: Blob }[]; anchor?: DOMRect }):
  Promise<"shared" | "dismissed" | "unsupported">
```

`web/src/lib/share-sheet.ts` 的 `openShareSheet(p)` 是所有入口唯一调用的函数：壳里走 `host.shareSheet`；普通浏览器里 `navigator.canShare(p)` 为真时走 `navigator.share`；其余情况与 `unsupported` 打开自绘菜单（复制、保存、邮件、二维码）。壳里不调用 `navigator.share`。

### 2. REST

**`GET /api/v1/intake/targets`（`listIntakeTargets`，S2）**

落点列表的唯一来源，页面的选择页、Android 的直达目标与 iOS 扩展都用它，排序规则只在服务端一处。

```yaml
IntakeTargets:
  required: [targets, projects, limits]
  properties:
    targets:  { type: array, items: IntakeTarget }     # 已按展示顺序
    projects: { type: array, items: { id, name } }     # 未归档的项目，供「新线程」选择
    limits:   { attachmentBytes: int64, libraryBytes: int64, maxFiles: 20 }
IntakeTarget:
  required: [kind, title, avatar, pool]
  properties:
    kind:     { enum: [thread, assistant, bot, space] }
    threadId: ThreadId        # assistant / bot 的主线还没创建时省略
    botId:    BotId           # kind = bot
    spaceId:  SpaceId         # kind = space
    title:    string          # 已去掉标题卡前缀
    avatar:   NotificationAvatar
    pool:     { enum: [attachments, library] }
```

- 顺序：全局助手 → 最近 8 条工作线程（未归档，`last_prompt_at` 降序，空值按 `updated_at`）→ 未归档的 Bot → 未归档的 Space。
- 不创建主线。客户端选中没有 `threadId` 的助手或 Bot 时，再调既有的 `GET /api/v1/assistant/main` 或 `GET /api/v1/bots/{id}/main`。
- `pool`：工作线程是 `attachments`，助手、Bot、Space 是 `library`。「新线程」不在列表里，客户端固定放在第一项，池是 `attachments`。
- 鉴权沿用缺省（Cookie 或设备令牌）。助手的 `oryn` 工具不开放：`apipolicy` 记 `opDeny`，原因用 `denyClient`。

**`POST /api/v1/threads/{id}/messages`（`postThreadMessage`，S3）**

主人身份向已有线程发一条消息，agent 忙时排队。

```yaml
PostThreadMessageRequest:
  required: [message, key]
  properties:
    message:     { type: string, minLength: 1 }        # 上限同 WS prompt 帧
    key:         { type: string, pattern: '^[A-Za-z0-9_-]{8,64}$' }
    attachments: { type: array, maxItems: 20, items: AttachmentId }      # 工作线程
    files:       { type: array, maxItems: 20, items: AssistantFileId }   # 助手、Bot、Space
responses:
  '202': { threadId, queued: true }
```

- 实现：`CommandKeyed(ctx, id, key, {"type":"prompt","message":…,"streamingBehavior":"followUp","orynAttachments"|"orynFiles":…}, nil)`，受理即回 202。未读、唤醒、排队、暂持都由 `command` 内部处理。
- 处理器自己加的检查：线程已归档 → 409 `archived`；`message` 以 `/` 开头 → 400 `invalid_request`。
- 其余错误走既有的 `writeThreadErr`：线程不存在 404、队列满 429 `queue_full`、池与线程类型不符 400。
- 同一个 `key` 重发只投递一次。客户端结果未知时用同一个 `key` 重试。
- `security` 照抄 `createThread`（Cookie 加 CSRF，或设备令牌）。不打 `external` 标签。`apipolicy` 记 `opDeny`，原因写「use send_message」。

**Space 开通文件（S2）**

- `orynFiles` 在 Space 协调对话里生效；`orynAttachments` 仍拒收。
- `POST /api/v1/assistant/files?threadId=` 接受 `kind = space` 的线程。
- Space 协调者的 `create_thread` 增加 `files` 参数，可见范围与助手相同（本对话的文件与 `shared`）。

**公开分享页的预览（S5，不进 OpenAPI，写进 `protocol.md`）**

- `GET /s/<slug>` 的 HTML 在 `<head>` 里注入 `og:title`、`og:description`、`og:image`、`og:url`、`og:site_name`、`twitter:card = summary_large_image`。标题是 `publicTitle`，描述是固定文案加身份名，不含对话正文。
- `GET /s/<slug>/card.png`：1200×630。分享已撤销 → 404。响应带 `ETag`（标题、图标、颜色、身份的摘要）与 `Cache-Control: public, max-age=1800`。
- 渲染：每个（slug，摘要）只渲染一次，结果落盘到 `<data_dir>/share-cards/`；全局同时只跑一个渲染；渲染器不可用、超时或正忙时回固定品牌图（内嵌在二进制里）并标 `Cache-Control: no-store`。未登录的人能触发的渲染次数因此有上限：活跃分享数 × 标题变更次数。
- `X-Robots-Tag: noindex` 保持不变。

**PWA 兜底（S4）**

- `POST /intake` 没被 Service Worker 接住时（刚安装、SW 被回收），服务端回 303 到 `/intake?lost=1`，页面提示重试。

### 3. 深链接与 Handoff

- `oryn://go?path=<百分号编码的站内路径>`：路径经 `session::valid_app_path` 校验后走 `host::open_path`。既有的 `oryn://thread/<id>` 等不变。
- Handoff 的活动类型是 `com.lynricsy.oryn.view`，`webpageURL = <已配对服务器的 origin><路径>`，`title` 是页面标题。`userInfo` 不放东西：iOS 上 tao 只把 `webpageURL` 转成 `RunEvent::Opened`。
- 接收规则（两端相同）：`webpageURL` 的 origin 必须等于本机已配对的服务器，路径过 `valid_app_path`，然后 `open_path`；不满足就忽略并记事件日志 `handoff.rejected`。
- 接收端没装 Oryn 时，系统会用浏览器打开 `webpageURL`，落在登录页，登录页有「在 App 中打开」。

### 4. iOS 扩展与 App Group

| 项 | 值 |
|---|---|
| App Group | `group.com.lynricsy.oryn` |
| 扩展包名 / target 名 / 显示名 | `com.lynricsy.oryn.share` / `ShareExtension` / `Oryn` |
| 激活规则 | 文本；网址 1 个；图片、视频、文件各至多 20 个（字典写法，不用 `TRUEPREDICATE`） |
| 令牌 | 扩展从主 App 的钥匙串组 `$(AppIdentifierPrefix)com.lynricsy.oryn` 读，不另存副本 |
| 组内偏好（`UserDefaults(suiteName:)`） | `server`（origin）、`lang`、`targets`（`IntakeTargets` 的 JSON 与取回时间） |
| 待处理分享 | `<组容器>/intake/<id>/manifest.json` 与同目录下的文件 |

`manifest.json`：`{ id, createdAt, text, note, target?: { threadId }, files: [{ name, mime, size, file }] }`，字段含义同 `share` 事件。

扩展里的三条出路：

| 情况 | 行为 |
|---|---|
| 选了已有落点，写了话 | 上传到落点的池 → `postThreadMessage`（`key` = 分享 id）→ 提示已发送并关闭 |
| 选了「新线程」，写了话 | 上传到附件池 → `POST /api/v1/threads`（`executor: { kind: "new_orb" }`，可带 `projectId`）→ 关闭 |
| 没写话，或上传失败、超过 50 MiB、结果未知 | 文件拷进组容器并写 `manifest.json` → 提示「已存入，打开 Oryn 继续」→ 关闭 |

- 消息正文 = 主人写的话；分享里带文字或网址时另起一段附在后面。
- 新线程的结果未知（超时、断网）时不自动重发，转成待处理。发给已有线程的结果未知时用同一个 `key` 重试一次，仍失败才转成待处理。
- 没配对或令牌被吊销（401）：只显示「请先打开 Oryn 完成连接」。

### 5. Android

- `res/xml/shortcuts.xml` 声明 `<share-target>`，类别 `com.lynricsy.oryn.category.INTAKE`，`mimeType="*/*"`。
- 快捷方式 id 沿用通知的规则（`Notifier.pushConversationShortcut`），完整线程 id 存在快捷方式的 `extras` 里；分享到达时按 `Intent.EXTRA_SHORTCUT_ID` 查回，放进事件的 `target`。
- 选中文字菜单的标签是「问 Oryn」/「Ask Oryn」，事件 `source = "text"`。

## 步骤

每一步是一个可单独合并的 PR，按顺序做；步骤内按小节原子提交。每步的检查命令：

- Go：`make check-gen && go vet ./... && go test ./...`
- Web：`cd web && bun run check && bun run test`
- 壳：`cd web && bun run build:launcher && cd src-tauri && cargo fmt --check && cargo clippy --locked -- -D warnings && cargo test --locked`
- Android 插件：`cd web/src-tauri/gen/android && ./gradlew --no-daemon :tauri-plugin-oryn-mobile:testDebugUnitTest`

### S0 契约与环境（先做）

1. 本计划存为 `docs/plan-m52.md`；把上面的契约写进 `docs/protocol.md` 新章节「M52：系统分享」。OpenAPI 的改动随实现它的那一步落地，不提前加空壳接口。
2. x86Sim 就绪：把 `iphone18pm` 重启到主屏，`snapshot` 有应答；从 CI 取当前 `main` 的 `ios-sim-build`，经 SSH 传到服务器，`x86sim install` 后能启动到连接页。把这套命令写成 `web/src-tauri/ci/x86sim.sh`（只在开发机手动跑），并在 `docs/development.md` 记一节。
3. 验收：`protocol.md` 章节合入；x86Sim 上 Oryn 的连接页截图进执行记录。

### S1 分享出去（全平台，bridge 14）

**1.1 页面基础**

- `web/src/lib/host.ts`：`Host.shareSheet`（三个实现：`webHost` 返回 `unsupported`，壳的两个实现先 `host_share_stage` 再 `host_share_sheet`）；`BRIDGE` 改 14 并补版本注释。
- 新文件 `web/src/lib/share-sheet.ts`（`openShareSheet`）与 `web/src/components/share-sheet/ShareSheetFallback.tsx`（`Dialog` 里的自绘菜单：复制用 `copyToClipboard`，保存用 `downloadBlob`，邮件照 `WritingBlock.openInMail`，二维码用 `ui/QrCode`）。全局只挂一个，照 `ConfirmHost` 的挂法放进 `AppShell`。
- 图标在 `icons.tsx` 的 `ICONS` 表登记新名字，不复用已表示「公开」的 `share`。
- 文案 `shareSheet.*`，zh-CN 与 en 成对。

**1.2 壳（Rust）**

- 新文件 `web/src-tauri/src/share_sheet.rs`（无 `cfg`，Linux 上可单测）：文件名净化、数量与字节配额、`url` 只收 `http(s)`、暂存目录的创建与清理。
- `host.rs`：`host_share_stage`（原始请求体）、`host_share_sheet`，独立限流桶。按「新增宿主命令五处同步」改 `lib.rs`、`build.rs`、`webview.rs`（两个权限表与数量断言 12 → 14、24 → 26）、`BRIDGE` 与 `"bridge":13` 的断言，并提交 `permissions/autogenerated/host_share_*.toml`。
- 平台实现：
  - Android：`OrynMobilePlugin.kt` 加 `share` 命令，`Intent.createChooser`，文件经 `FileProvider`；`res/xml/file_paths.xml` 加 `<cache-path name="share-out" path="share-out/"/>` 并更新文件头注释；带 `EXTRA_TITLE` 与 `ClipData`，用 `EXTRA_EXCLUDE_COMPONENTS` 排除自己。
  - iOS：`OrynMobilePlugin.swift` 加 `share`，`UIActivityViewController`，iPad 用 `anchor` 定位，完成回调里 `resolve`。
  - macOS：新文件 `share_mac.rs`，`NSSharingServicePicker`，视图取自 `with_webview` 的 `inner()`；`Cargo.toml` 的 `objc2-app-kit` 加 `NSSharingService`，`objc2-foundation` 加 `NSArray`、`NSURL`，按编译报错补齐，提交 `Cargo.lock`。
  - Windows：新文件 `share_win.rs`，`IDataTransferManagerInterop::GetForWindow` 与 `ShowShareUIForWindow`，放在 `run_on_main_thread` 里；`Cargo.toml` 新增 `windows = "0.62"`（与锁里的 0.62.2 对齐）。
  - Linux：返回 `unsupported`。

**1.3 入口**

| 入口 | 文件 | 改动 |
|---|---|---|
| 线程私有链接 | `thread/ThreadHeader.tsx`、`CompactThreadHeader.tsx` 的 `pick` 白名单、`thread-row-menu.tsx`、`lib/native-header.ts` 的 `SF_ICON` | 加 `systemShare` 项，分享 `${origin}/t/${id}` |
| 线程分享对话框 | `share/ShareDialog.tsx` | 分成「给自己的设备」（系统分享、复制、二维码）与「给别人看」（既有的公开链接，每行加分享钮）；协调对话只显示第一栏 |
| artifact | `artifacts/SharePopover.tsx`、`ArtifactMenu.tsx`、`MockupDialog.tsx` | 三栏；导出函数拆成「取 blob」与「保存 / 分享」两步 |
| 图片 | `lib/context-menu/image-actions.ts` | `imageGroup` 加「分享…」 |
| 表格 | `markdown/Table.tsx` | 分享 `tableToPng` 的结果 |
| 写作块 | `transcript/WritingBlock.tsx` | 分享 Markdown 文本或 `.docx` |
| 文件 | `files/FileTree.tsx`（`FileAction`、`actionsFor`、`ACTION_ICON`）、`FileBrowser.tsx` 的 `onAction` | 加 `share` 动作 |
| 助手文件库 | `assistant/LibraryPanel.tsx` 的 `FileRow` | 加分享钮，用新图标 |

**1.4 测试与文档**

- 更新会被打破的断言：`host.test.ts`（`BRIDGE`）、`AppShell.test.tsx` 里手写的 `MobileHost` 字面量、`ThreadHeader.test.tsx`、`CompactThreadHeader.test.tsx`、`image-actions.test.ts`、`ArtifactMenu.test.tsx`、`SharePopover.test.tsx`、`MockupDialog.test.tsx`、`ShareDialog.test.tsx`、`LibraryPanel.test.tsx`、`native-header.test.ts`。
- 新测试：`openShareSheet` 的三条分支（壳、`navigator.share`、自绘菜单）；`share_sheet.rs` 的净化与配额；`webview.rs` 的权限表。
- 文档：`docs/features.md`、`docs/mobile.md`、`docs/desktop.md`、`README.md` 的功能表。

**1.5 验收**

- 上面三组检查命令通过。
- 浏览器（`VITE_MOCK=1`）里实际点一遍：线程页头、图片右键、表格、写作块、artifact 菜单，自绘菜单的四项都能用，二维码能扫出正确网址。录屏给主人。
- Linux 壳：`accept:m6` 加一条，`host_share_sheet` 返回 `unsupported` 后页面出现自绘菜单。
- Android：CI 的 `android-smoke` 触发一次分享，事件日志出现 `share_sheet.shown`，前台 Activity 是系统选择器。
- iOS：x86Sim 上从线程页头分享，`snapshot` 里出现系统分享面板的「拷贝」项，截图留档。
- macOS、Windows：`desktop.yml` 编译通过；运行期由主人真机验收（见「需要主人协助」）。

### S2 落点选择页、Android 直达与选中文字（bridge 15）

**2.1 服务端**

- Space 开通文件：`internal/threads/library.go:47` 放行 `KindSpace`；`internal/api/library.go:91` 放行 `kind = space`；`internal/coord/profile.go:421` 给 Space 的 `create_thread` 加 `files`；`internal/coord/library.go:234` 放行 Space。更新 `internal/threads/library_test.go`、`internal/coord/library_test.go`、`internal/api` 里断言「必须是全局助手对话」的用例，以及 OpenAPI 里这两处的描述。
- `listIntakeTargets`：`schema/openapi.yaml` 加 path 与 schema，`make gen`；新文件 `internal/api/intake.go`；排序查询放 `internal/store/queries/threads.sql`（`kind = 'work' AND archived_at IS NULL ORDER BY COALESCE(last_prompt_at, updated_at) DESC LIMIT 8`），头像复用 `internal/notify/avatar.go` 的解析（把它提成两处都能调的函数）；`apipolicy.go` 加一行，`apipolicy_test.go:99` 的 `opDeny` 改 218；`web/src/mock/server.ts` 补分支。
- 测试：设备令牌可调；顺序；归档的线程、Bot、Space 不出现；助手主线没创建时不带 `threadId` 且调用后仍没创建；Space 协调对话带 `orynFiles` 的 `prompt` 成功且消息末尾有附件块；工作线程带 `orynFiles` 仍是 `invalid`；Space 带 `orynAttachments` 仍是 `coordinator_restricted`。

**2.2 页面**

- `lib/host.ts`：`ShareIntake` 改成新形状，`parseShare` 同时认旧形状；`Host.shareImport`、`Host.intakeTargetsSet`；`BRIDGE` 改 15。
- 新抽象 `IntakeSource`（`web/src/lib/intake.ts`）：`{ id, source, text, files, target?, note?, import(pool), discard() }`。两个实现：壳的（`host.shareImport` / `host.shareAck`）与浏览器的（S4 的 PWA，直接用 `uploadAttachment` / `uploadAssistantFile`）。
- 新组件 `web/src/components/intake/IntakePicker.tsx`，挂在 `AppShell`，读 `shareIntakeStore.pending`：顶部是分享内容的摘要，下面是「新线程」（可选项目）与 `listIntakeTargets` 的结果；带 `target` 且该线程仍在列表里时跳过选择页。
- 选定后的流程：`import(pool)` 带进度 → 预填 → 导航 → `discard()`（即 ack）。取消也调 `discard()`。上传失败的文件逐个列出，其余照常预填。
- 预填：
  - 新线程：`uiStore.seedHome` 的 `HomeSeed` 加 `attachments` 与 `projectId`，`HomePage.tsx` 的消费段随之扩展；删掉首页直接读 `pendingShare` 的那段。
  - 工作线程：`insertIntoComposer` 加 `enqueueComposerRestore({ kind: "add" })`。
  - 助手、Bot、Space：`RestoredAttachment` 加 `libraryFile`，`attachments-core.tsx` 的 `applyRestore` 与 `addUploaded` 支持库模式。
- Space 输入框：`Composer.tsx` 里 `canAttach` 对 Space 为真，`library` 对 `assistant` 与 `space` 为真。
- 旧壳（收到旧形状）：行为与现在完全一样。
- 启动后与回到前台时取一次 `listIntakeTargets` 并 `host.intakeTargetsSet`。
- 文案 `intake.*`；更新 `host.test.ts`、`AppShell.test.tsx`、`HomePage.test.tsx`、`attachments.test.tsx`、`Composer.test.tsx`。

**2.3 壳（Rust，移动端）**

- `mobile_logic.rs`：`process_share` 拆成「发元数据事件」与「按池上传」；`Shares` 的 `ready` 槽能表示「元数据已发、等待落点」，代次语义不变；页面 bridge < 15 时走原流程。
- `api.rs`：`Api` 加按池上传的方法，同步改 `HttpApi` 与两个 `FakeApi`（`mobile_logic.rs`、`session.rs`）。
- `mobile.rs`：`host_share_import`、`host_intake_targets_set`；Android 的 `on_event` 没有通配臂，新增的事件变体要补齐。
- 五处同步，`MOBILE_HOST_PERMISSIONS` 的数量断言再加 2。
- 更新 `share_waits_uploads_delivers_and_acks`、`newer_share_replaces_older` 等用例，新增「旧页面走旧流程」「导入后才 ack」「取消即删暂存」。

**2.4 Android**

- `res/xml/shortcuts.xml` 与 `AndroidManifest.xml` 的 `<meta-data android:name="android.app.shortcuts">`（写在 `DEEP LINK PLUGIN` 标记块之外）。
- `Notifier.pushConversationShortcut` 加 `setCategories` 与存线程 id 的 `extras`；新命令 `intakeTargetsSet` 按列表前 4 项发布快捷方式（头像用 `NotificationAvatarRenderer`，`IconCompat.createWithAdaptiveBitmap`），并移除不在列表里的旧目标。
- `handleIntent` 与 `ShareIntake.intake` 两处的 action 白名单同步加 `ACTION_PROCESS_TEXT`（文本在 `EXTRA_PROCESS_TEXT`）；读 `EXTRA_SHORTCUT_ID` 填 `target`。
- `AndroidManifest.xml` 加 `PROCESS_TEXT` 的 `intent-filter`，标签进 `res/values/strings.xml` 与 `values-zh/`。
- JVM 单测：快捷方式 id 与线程 id 的映射、action 判断、`source` 取值（都写成纯函数）。

**2.5 验收**

- 检查命令通过。
- Android（CI 的 `android-smoke`，脚本逻辑同步进 `web/scripts/m7-accept.ts`）：
  - `am start -a android.intent.action.SEND` 带文本 → 事件日志依次出现元数据事件、页面的选择页就绪标记；
  - 带 `android.intent.extra.shortcut.ID` → 不出现选择页，直接进该线程并预填；
  - `-a android.intent.action.PROCESS_TEXT` → `source = text`；
  - `dumpsys shortcut` 里有带 `INTAKE` 类别的动态快捷方式。
- 浏览器（mock）里把单测覆盖不到的部分人工过一遍：四类落点各预填一次，Space 输入框出现回形针并能发出带文件的消息。
- 文档：`docs/features.md`（Space 能收文件、分享进来的落点）、`docs/mobile.md`、`docs/protocol.md`。

### S3 投递接口与 iOS 分享扩展

**3.1 空壳扩展与签名链路（先合入，再做探针）**

- `web/src-tauri/ios/project.yml` 照 `NotificationService` 段加 `ShareExtension` target；新目录 `web/src-tauri/ios/ShareExtension/`（入口、`PrivacyInfo.xcprivacy` 声明 `CA92.1`、`Signing.xcconfig`）；主 target 与扩展的 entitlements 加 App Group，扩展另列钥匙串组；`Info` 里带 `OrynAppIdentifierPrefix`。
- CI：新脚本 `ci/ios-share.sh`（照 `ios-nse.sh`，各用各的 `Signing.xcconfig`）；`ci/ios-entitlements.sh` 的期望值加 App Group；`mobile.yml` 的 `ios-build` 断言 `PlugIns/ShareExtension.appex` 的存在、包名、显示名、隐私清单，`ios-release` 的签名检查与 IPA 校验加同一组断言与新 secret `IOS_SHARE_MOBILE_PROVISION`；确认 `readme-ios-shots.yml` 的无签名构建仍能编过。
- x86Sim 探针，结果写进执行记录：
  1. 照片、Safari、文件三个 App 的分享面板里出现 Oryn；
  2. 主 App 写进组容器的文件，扩展读得到；
  3. 主 App 存的设备令牌，扩展按访问组读得到。
- 探针 2、3 在无签名的模拟器包上不成立时，改装 `ios-release` 的设备包（x86Sim 转换时保留 entitlements）再测一次；仍不成立的项只能留给 TestFlight 真机，并在执行记录里写明 x86Sim 覆盖不到它。

**3.2 服务端**

- `postThreadMessage`：OpenAPI、`make gen`、新文件 `internal/api/thread_messages.go`、`apipolicy.go`（`opDeny` 改 219）、`docs/protocol.md`、mock。
- 测试（`newExternalEnv` 风格起栈，`auth.CreateDevice` 发设备令牌）：同一 `key` 发两次只投递一次；归档 409；`/` 开头 400；队列满 429；工作线程带 `attachments`、助手与 Space 带 `files` 成功；池与类型不符 400；访问令牌被 `tokenGate` 拒绝。

**3.3 主 App**

- 配对成功、语言变化时把 `server`、`lang` 写进组内偏好；注销、吊销、换服务器时清空组内偏好与 `intake/`。
- `intakeTargetsSet` 的 iOS 实现：写 `targets` 快照；为每个带 `threadId` 的落点 donate 一条发出方向的 `INSendMessageIntent`（`conversationIdentifier` = 线程 id，头像至少 360 px，复用 `Shared/` 里的头像绘制）。
- 新插件命令 `intakePending`：启动与回到前台时扫描 `intake/`，删掉超过 7 天的，其余逐个发 `share` 事件（`source = extension`）；iOS 的 `listen` 补上 `Event::Share` 分支；`IosNative::share_ack` 删对应目录。上传仍由 Rust 走既有的流式上传，读组容器里的文件。

**3.4 扩展**

- 界面用 SwiftUI：内容摘要（缩略图降采样，不整图解码）、落点列表（先显示快照，再用设备令牌刷新 `listIntakeTargets`）、「新线程」与项目选择、一行输入框、主按钮（有字时是「发送」，没字时是「存入 Oryn」）、进度与取消。
- `extensionContext.intent` 是 `INSendMessageIntent` 时按 `conversationIdentifier` 预选落点。
- `loadFileRepresentation` 的临时文件在回调里拷进组容器；上传用 `URLSession.upload(for:fromFile:)` 流式发送。
- 三条出路与错误处理按契约第 4 节。
- 纯逻辑放 `plugins/oryn-mobile/ios/Sources/Shared/`（清单编解码、消息合成、请求构造、落点预选），不引 Tauri 与 `UIApplication.shared`，这样 `ci/ios-push-unit.sh` 会自动带上它们并跑单测。
- 本地化 zh-Hans 与 en。

**3.5 验收**

- 检查命令通过；`ios-sim (push-unit)` 含新单测；`ios-build` 的新断言通过。
- x86Sim 端到端（脚本 `web/src-tauri/ci/x86sim-share-check.sh`，开发机手动跑，不进 CI）：
  - 桩服务 `web/src-tauri/ci/ios-share-stub.mjs` 在预览服务器上实现真实的 HTTP：配对（立即批准）、App 会话、`intake/targets`、两个上传接口、`threads`、`threads/{id}/messages`，把每个请求的方法、路径、令牌是否正确、请求体大小与 sha256 写成 JSONL。主 App 走真实的配对流程连到它，所以钥匙串里的令牌是主 App 自己写的。
  - 场景：照片里分享一张图给已有线程并写一句话 → 桩收到一次上传与一次带同一附件 id 的投递；不写话 → 没有网络请求，组容器里出现 `manifest.json`，再打开 Oryn → 页面进入该线程并预填，目录被删；分享给「新线程」→ 桩收到 `POST threads`；Safari 分享网址 → 正文里带网址；桩对投递回 500 → 转成待处理；桩回 401 → 提示重新连接。
- TestFlight 真机（主人）：见「需要主人协助」。
- 文档：`docs/mobile.md`（能力清单、附录 A 的签名步骤、「尚未完成」段）、`docs/features.md`、用户文档 `internal/coord/userdocs/guide/clients/ios.md`。

### S4 桌面分享进来与 PWA

**4.1 壳（桌面）**

- 把 `mobile_logic.rs` 里与平台无关的分享逻辑（`Shares`、元数据事件、按池上传）移到新模块 `intake.rs`，桌面与移动共用；去掉因此不再需要的 `allow(dead_code)`（`mobile_logic.rs:6`、`session.rs:174,996`、`api.rs` 的上传方法）。
- 桌面的待处理分享只记路径，不拷贝：至多 20 个，必须是可读的普通文件；附件池的上限取 `GET /api/v1/attachments/limits`，文件库池 100 MiB。
- 来源：
  - `lib.rs` 的 `Args` 加 `files`；`Args::parse` 里含 `oryn:` 链接时仍忽略其它一切参数；`on_second_instance` 把文件转给主实例。
  - macOS：`on_run_event` 加 `#[cfg(target_os = "macos")] RunEvent::Opened { urls }`，只取 `file://`；`deeplink` 的 `on_open_url` 忽略 `file://`，避免两处重复消费。
  - macOS 服务菜单：新文件 `services_mac.rs`，`define_class!` 写 provider，读剪贴板里的文本或文件 URL；`objc2-app-kit` 加 `NSPasteboard`。
- 冷启动时分享早于页面就绪：照 `Nav.pending` 的做法暂存，`host_ready` 之后下发。
- `host_share_import`、`host_share_ack`、`host_intake_targets_set`（桌面上后者是空操作）进 `DESKTOP_HOST_PERMISSIONS`。
- 页面：`host.ts` 里 `onShare` 去掉只在移动端触发的前置条件，更新 `host.test.ts` 里「桌面壳忽略 share 事件」的断言。

**4.2 打包**

- 新文件 `web/src-tauri/tauri.macos.conf.json`：`fileAssociations` 为 `{ "ext": [], "contentTypes": ["public.data"], "role": "Viewer", "rank": "Alternate" }`，`bundle.macOS.infoPlist` 指向新文件 `Info.macos.plist`（`NSServices`：文本与文件各一项；S5 的 `NSUserActivityTypes` 也放这里）。这些键不能进 `tauri.conf.json` 与 `Info.plist`，那两处会带进 iOS 与 Android。
- 新文件 `tauri.windows.conf.json`：`bundle.windows.nsis.installerHooks` 指向 `windows/hooks.nsh`，安装时在 `$SENDTO` 建快捷方式，卸载时删除。
- 新文件 `tauri.linux.conf.json`：`deb` 与 `rpm` 的 `desktopTemplate`，`Exec` 带 `%F`，`MimeType` 列常见类型（纯文本、Markdown、PDF、PNG、JPEG、GIF、WebP、ZIP、JSON、CSV、MP4、`application/octet-stream`）。

**4.3 PWA**

- `web/public/manifest.webmanifest` 加 `share_target`：`action: "/intake"`，`method: "POST"`，`enctype: "multipart/form-data"`，参数 `title`、`text`、`url`、`files`。
- `web/public/sw.js` 加 `fetch` 监听，只接 `POST /intake`：把表单内容存进 Cache Storage，303 到 `/intake?pwa=<id>`；其它请求一律不调用 `respondWith`。文件里不能用 `import` / `export`（`sw.test.ts` 用 `new Function` 加载）。
- 新路由 `/intake`（在 `AppShell` 之内）：按 `pwa` 参数向 SW 取回内容，构造浏览器版的 `IntakeSource`，交给同一个选择页；`lost=1` 时提示重试。
- 登录回跳保留查询串：`AppShell.tsx:320,373` 改成带 `search`，核对 `AuthPages.tsx` 的 `goAfterLogin` 与两处测试里的 `?next=` 断言。
- 服务端：`POST /intake` 的 303 兜底，挂在 `internal/server/server.go` 的路由表里，`internal/webui/webui_test.go` 加用例。

**4.4 验收**

- 检查命令通过。新增 Rust 单测：`Args::parse` 的文件参数与「深链接优先」；`intake.rs` 在桌面配置下的路径校验与上限。`sw.test.ts` 加 `fetch` 用例。
- Linux 壳（`accept:m6`，本机可跑）：带文件路径冷启动 → 页面出现选择页；已运行时再次带路径启动 → 同一个窗口收到；选工作线程 → 文件上传并预填。
- PWA：orb 的 Chromium 里用 Playwright 直接向 `/intake` 发表单（已安装 PWA 的系统分享面板没法自动化），断言 SW 接住、选择页出现、内容正确；安装后的真实分享由主人在 Android Chrome 上点一次。
- macOS、Windows：`desktop.yml` 打包通过，并断言产物里的 `Info.plist` 含 `CFBundleDocumentTypes` 与 `NSServices`、NSIS 脚本含钩子；运行期由主人真机验收。
- 文档：`docs/desktop.md`、`docs/features.md`、用户文档的桌面与 PWA 两页。

### S5 预览卡片、二维码、Handoff（bridge 16）

**5.1 预览卡片**

- `internal/artifacts/render`：给渲染器加「渲染一段自带的 HTML」的作业（卡片模板内嵌在二进制里，不加载任何外部资源，沿用现有的沙箱与代理限制）。
- `internal/share/pages.go`：`PageHandler` 里处理 `card.png`；对 `/s/<slug>` 的 HTML 注入 meta（读内嵌的 `index.html`，在 `</head>` 前插入，转义标题）。卡片内容：标题、标题卡图标、线程色、身份名与头像、Oryn 标。
- 测试：meta 的存在与转义；撤销后 404；`ETag` 与 304；渲染器不可用时回品牌图且 `no-store`；并发请求只渲染一次。更新 `internal/share/share_test.go:571-607` 与 `internal/server/e2e_m5_share_test.go:204-209` 里对 `/s/<slug>` 响应的断言。

**5.2 二维码与「在 App 中打开」**

- `ShareSheetFallback` 与对话框「给自己的设备」一栏的二维码在 S1 已有；这一步加网页侧的按钮：登录页（`AuthPages.tsx`）与未在壳里打开的线程页，在移动端浏览器与桌面浏览器上显示「在 App 中打开」，指向 `oryn://go?path=…`。
- 壳：`deeplink.rs` 的 `parse` 加 `go` 分支，补正反例测试；Android 的 `PushPayload.deepLink` 不动。

**5.3 Handoff**

- 页面：`AppShell` 在路由变化时调 `host.setActivity({ path, title })`，离开可接力的页面时传 `null`；`BRIDGE` 改 16。
- iOS：`OrynMobilePlugin.swift` 的 `setActivity` 创建并 `becomeCurrent`；`Info.ios.plist` 的 `NSUserActivityTypes` 在保留 `INSendMessageIntent` 的前提下追加 `com.lynricsy.oryn.view`。接收走 tao 已有的 `RunEvent::Opened`，在 Rust 里按契约校验。
- macOS：新文件 `handoff_mac.rs`。发送用 `NSUserActivity` 挂到主窗口；接收替换 `TaoAppDelegateParent` 的 `application:willContinueUserActivityWithType:` 与 `application:continueUserActivity:restorationHandler:`，对 `com.lynricsy.oryn.view` 自己处理，其余转回原实现；启动时类或方法不存在就记事件日志并跳过，不崩溃。`Info.macos.plist` 加 `NSUserActivityTypes`。
- 接收校验写成无 `cfg` 的纯函数并单测：origin 不符、路径非法、非 `http(s)`。

**5.4 验收**

- 检查命令通过。
- 预览卡片：本机起 orynd，`curl` 取 `/s/<slug>` 断言 meta，取 `card.png` 看图（给主人截图）；合并部署后由主人把一个公开链接贴进 Telegram 与 Discord 各看一次。
- 二维码：手机浏览器扫码 → 登录页 → 「在 App 中打开」→ App 进入该线程。Android 在 CI 模拟器上用 `am start -d "oryn://go?path=…"` 断言导航；iOS 在 x86Sim 上用 `openurl`。
- Handoff：只能真机验收（主人）。
- 文档：`docs/features.md`、`docs/mobile.md`、`docs/desktop.md`、`docs/protocol.md`、`docs/deploy.md`（预览卡片依赖渲染器）。

## 验证环境

| 环境 | 能验什么 | 不能验什么 |
|---|---|---|
| 本 orb | Go、Web、壳的 Linux 构建与单测；浏览器里的 mock 界面；Linux 壳的 `accept:m6` | 没有 `/dev/kvm`，跑不了 Android 模拟器 |
| CI `android-smoke`（x86_64 模拟器） | 分享进来的各条 intent、直达、选中文字、分享出去调起选择器 | 真机厂商 ROM 的分享面板排序 |
| CI `ios-build` / `ios-sim` | 扩展在包里、清单与 entitlements 正确、`Shared/` 单测 | 扩展被系统调起 |
| x86Sim（ZenithServerUS，开发期手动） | 扩展的界面与三条出路、待处理分享回放、App 里调起系统分享面板、`oryn://go` | Handoff、APNs、真实签名；探针失败的项 |
| `desktop.yml` | macOS、Windows 的编译与打包产物断言 | 任何运行期行为 |
| 主人的真机 | 见下节 | |

## 非目标

- Universal Links 与 App Links。
- macOS Share Extension、Windows sparse package 分享目标。
- 服务端接力（「在另一台设备上继续」）。
- App 内扫一扫。
- 「只存进文件库」这个落点。
- 线程的私有导出接口。
- 微信的链接卡片（它不按 `og:image` 渲染）。
- 分享扩展里执行斜杠命令、选择执行环境或模型。

## 风险

| 风险 | 影响 | 应对 |
|---|---|---|
| macOS 与 Windows 的原生代码在本机编不了、跑不了 | 运行期问题只有打包后才看得到 | 纯逻辑放无 `cfg` 模块单测；原生调用失败一律回 `unsupported` 让页面退到自绘菜单；`unsafe` 照 `chrome.rs` 的 `SAFETY` 写法；文档标「未真机验收」直到主人确认 |
| x86Sim 上扩展、App Group 或钥匙串组不工作 | iOS 扩展的端到端只能靠 TestFlight | S3.1 先做探针再写扩展；纯逻辑进 `Shared/` 单测；桩服务照样能测主 App 的回放路径 |
| 扩展读不到主 App 的钥匙串条目（访问组、可访问性属性） | 扩展不可用 | S3.1 探针 3 最先做；不行就改为主 App 在共享组里另存一份令牌，注销时同步删除 |
| 扩展被系统因内存杀掉 | 分享丢失 | 流式上传、缩略图降采样；先落盘 `manifest.json` 再上传，下次打开 Oryn 能接着处理 |
| tao 升级后 `TaoAppDelegateParent` 的类名或方法变了 | Mac 收不到 Handoff | 启动时检查并记日志；升级 tao 的检查清单里加一条；降级为只发不收 |
| `card.png` 被未登录的人用来消耗渲染器 | 控制面负载 | 只为活跃分享渲染、结果落盘、全局并发 1、超限回品牌图 |
| 改了 `host_share_ack` 的时机 | 旧页面配新壳时暂存文件不被清理 | 壳按页面的 bridge 走旧流程；另在启动时清掉超过 7 天的暂存 |
| Space 能收文件后，协调者把文件交给工作线程 | 文件扩散到更多 orb | 可见范围与助手相同（本对话与 `shared`）；`create_thread` 的文件复制成附件，走既有的附件权限 |
| Windows 的「发送到」与任务栏拖放行为没有读到一手资料 | 入口可能不如预期 | 列入主人的 Windows 验收；任务栏拖放不行就在文档里只写「发送到」与拖到快捷方式 |

## 需要主人协助

1. **苹果开发者后台**（S3.1 之前）：新建 App Group `group.com.lynricsy.oryn`；给 App ID `com.lynricsy.oryn` 开 App Groups；新建 App ID `com.lynricsy.oryn.share`（App Groups、Keychain Sharing）；重新导出主包描述文件更新 `IOS_MOBILE_PROVISION`；导出扩展的描述文件存为新 secret `IOS_SHARE_MOBILE_PROVISION`。
2. **x86Sim**：允许我以 `x86sim` 用户重启 `iphone18pm`、安装与卸载 Oryn 的测试包、在回环地址上起桩服务。
3. **真机验收**（每步合入后给主人一张清单）：
   - S1：Mac 与 Windows 上从线程页头、图片、artifact 分享；iPhone 上同样三处。
   - S3（TestFlight）：分享面板出现 Oryn 与最近线程的建议行；发给已有线程、新线程、不写话三条出路；锁屏后与大文件。
   - S4：Mac 的「打开方式」、拖到 Dock、服务菜单；Windows 的「发送到」与拖到图标；Android Chrome 安装 PWA 后分享一次。
   - S5：iPhone ↔ iPad ↔ Mac 的 Handoff；把公开链接贴进 Telegram 与 Discord。
4. 主人手头没有 Windows 或 Mac 真机时请告诉我，对应平台的入口会在文档里标「未真机验收」。

## 执行记录

### S0（2026-12-11）

- 计划与 `protocol.md`「M52：系统分享」章节合入分支 `feat/m52-system-share`（PR #34）。
- x86Sim：`iphone18pm` 原本关机，`start` 后约 1 分钟到主屏、`snapshot` 有应答。`gh workflow run mobile.yml --ref main`（运行 48787013139）产出 `ios-sim-build`，`web/src-tauri/ci/x86sim.sh install` 装上后启动到连接页（截图留在 orb 的 `~/orb-backup/m52/x86sim-launcher.png`：「Connect to a server」、服务器地址框、Scan、Connect，版本 0.2.3）。x86Sim 装包时只保留 arm64 切片并 ad-hoc 签名，`entitlements kept for 0 binaries`：无签名的模拟器包不带 entitlements，S3.1 的探针 2、3 要改装设备包。
- 同一次运行里 `android (gms)` 与 `ios-sim (duo)` 在 main 上失败，与本里程碑无关。

### S1（2026-12-11）

- 偏离计划：
  - 线程菜单里的系统分享项叫「分享链接…」，artifact 菜单里叫「分享副本…」：两处都已有叫「分享…」的公开分享项，同名会让人分不清。
  - 自绘菜单挂在 `App.tsx`（与 `ConfirmHost` 同处），分享页之外的路由也能用。
  - 线程对话框的「给别人看」在协调对话里隐藏：服务端本来就拒绝协调对话的公开分享（`internal/api/shares.go`）。
  - Android 的 `host_share_stage` 收到的是 JSON 数字数组（Tauri 在 Android 上只有 postMessage），壳两种形态都接。
  - Android 与 Windows 不回报取消：调起即算 `shared`。
- 验收：
  - Linux 桌面壳（`bun run accept:m6 -- --only D17`）：线程页「更多操作」→「分享链接…」，`share_sheet.result = unsupported`，退到自绘菜单（复制链接、用邮件发送、显示二维码）。D17 不等 orb 就绪，先关全局助手联网，免得 AI 数据同意框挡住页头；在 Oryn orb 里跑时要先 unset 宿主注入的 `ORYN_*`（嵌套的 orbd 出站端口 7811 与宿主冲突）。
  - 浏览器（mock）：线程页头、行菜单、artifact「分享副本…」三种格式、表格「分享为图片」、写作块「分享文字」、图片右键、文件树「分享…」都走到自绘菜单；保存得到对应文件，邮件链接带标题与正文。
  - Android：`android-smoke` 调起系统选择器（`host_share_sheet`），PR #34 的 CI 移动端全部通过。
  - CI 里遇到的与本里程碑无关的失败：`go` 的 `internal/browserproxy` `TestServeStream`（连开三条隧道时前面的关闭异步释放，CI 上第三条撞上每 orb 2 条的额度，偶发）；`android (foss)` 安装 NDK 时压缩包损坏；`ios-sim (push)` 新模拟器上没弹系统授权框。后两项重跑通过。

### S2（2026-12-11）

- 分支 `feat/m52-s2`（PR #35，叠在 #34 上）。
- 偏离计划：桌面壳的分享进来在 S4，S2 期间页面的 `host.intake` 只给移动壳（桌面的权限表里还没有 `host_share_import` 等命令）。
- 验收中发现并修复：
  - 分享选了已有线程后跳到线程页，输入区挂载时插入文字已在草稿里，StrictMode 或同一线程的另一个输入区会再接一遍：改为只认 store 里还没被取走的那份 `insert`（`Composer.test.tsx` 有回归用例）。
  - 壳下发分享前一律先要连接，调试构建的端到端打开（不配对）收不到分享：新形状只发元数据，不再需要连接；旧形状没有连接时在取出之前返回，分享留在待下发里（`mobile_logic.rs` 单测）。
  - CI 的 Android 模拟器是 WebView 113，没有 `URL.canParse`（Chrome 120+）；mock 拦下每张图片都调它，带图片的线程页直接进错误边界。冒烟 4d 第一次进到线程页才暴露（main 上 11 月起就有）；mock 改成 `try new URL`。用 Chrome 113 复现并验证。生产代码 `NotificationsSettings.tsx` 也用 `URL.canParse`，真机 WebView 会自动更新，未改。
- 验收：
  - Android：`android-smoke` 4a–4d 全过（INTAKE 动态快捷方式、SEND 文本出选择页、PROCESS_TEXT `source = text`、直达快捷方式不出选择页并预填）；`m7-accept.ts` 同步为 A26。
  - 浏览器（mock，假移动壳）：四类落点各预填一次。新线程（首页输入框）、工作线程（附件池、文件卡片、导入失败的逐个列出）、全局助手（主线、文件库池）、Space（协调对话、文件库池）；Space 输入框经回形针上传文件并发出，消息带附件。
  - iOS：S2 不含 iOS 入口（扩展在 S3）。x86Sim 上装 S2 与 S1 的 `ios-sim-build`，带 `ORYN_E2E_URL` 打开 mock 首页，截图正常（`~/orb-backup/m52/x86sim-s2-mock-home.png`）；空闲时 WebContent 的 CPU 各采样三次（转译运行），S2 为 30–57%、S1 为 33–47%，区间重叠。CI 上 #35 的 `ios-sim` 截图超时（e2e、header、push 轮流出现）重跑后通过，根因未证实；同日 main 上另有 `ios-sim (duo)` 折叠往返与 `ios-sim (push)` 推送探针失败，症状不同。

### S3–S5（2026-12-11）

- 分支 `feat/m52-s3-s5`（PR #39，叠在 #35 上）。四个切片并行：服务端、壳 Rust、iOS Swift、页面；接口由主 agent 先定（插件命令 `intakePrefsSet`、`intakeTargetsSet`、`intakePending`、`shareAck`、`setActivity`，插件事件 `share`，宿主桥 16 的 `host_activity_set`）。
- 偏离计划：
  - 桌面壳的分享进来要求壳 bridge ≥ 16（bridge 15 的桌面权限表里没有导入命令）；桌面不向壳同步落点列表（没有直达目标）。
  - PWA 页面直接读 Cache Storage 取回表单，不经 SW 消息；被 SW 接住却没被取走的分享最长保留一天。
  - Linux 的 `Exec` 用 `%U` 而非 `%F`：深链接 `x-scheme-handler/oryn` 靠它，argv 里的 `file:` URI 转成路径；改用自带的 `linux/oryn.desktop` 模板。macOS 服务菜单项名为 “Send to Oryn”。
  - 预览卡片的 meta 多了 `og:type`、`og:image:width/height`，`og:image` 带 `?v=<摘要>`；代理的 CSP 加 `img-src data:`（头像内联，仍不加载外部资源）；卡片不画 Nerd 字形图标（渲染机通常没有这种字体）。
  - iOS 扩展读主 App 默认钥匙串组里的令牌（account = 服务器 origin），`intakePrefsSet` 的 `server` 与 Rust 写令牌用的 `config.server_url` 必须完全一致；主 target 的 `dependencies` 加 `ShareExtension` 才会嵌进 `PlugIns/`。
  - 用户文档（`internal/coord/userdocs`）直接在仓库里改了 web、iOS、桌面三页；它们由文档站 OrynDocSite 导出生成，文档站需要同步，否则下次导出会被覆盖。
- 验收：
  - 服务端：`postThreadMessage` 按计划 3.2 的列表逐条有测试；apipolicy `opDeny` 计数 219、接口清单 557；被拒的请求不记幂等键，受理不随客户端断开中途放弃。预览卡片在 KVM 沙箱里起 orynd 实测：`/s/<slug>` 的 meta 齐全且转义正确，`card.png` 1200×630、`ETag` 与 304、落盘复用、撤销后 404；`POST /intake` 303 到 `lost=1`（卡片图 `~/orb-backup/m52/share-card.png`）。本 orb 的 Chromium 受管代理策略（`/etc/chromium/policies/managed/oryn.json`）与渲染器的 Landlock 冲突，渲染器的 Chromium 测试在 orb 上必然失败，要在 KVM 沙箱或真实主机上跑；同机部署 orynd 与这份策略时同样会出问题。
  - 桌面（Linux，`accept:m6 -- --only D18`）：带文件冷启动出选择页（页面就绪后才下发）；运行中再带文件启动由同一进程收到；选工作线程按附件池导入（大小与 sha256 一致）并预填。本地 `tauri build --bundles deb` 解开核对过 desktop 文件。
  - PWA（orb 的 Chromium + mock，手动注册 SW）：向 `/intake` 提交 multipart（标题、文字、网址、两个文件）→ SW 303 → 选择页摘要正确 → 选工作线程后预填并挂上文件；`lost=1` 显示提示（截图 `~/orb-backup/m52/pwa-intake-*.png`）。
  - `oryn://go`：iOS 在 x86Sim 上 `openurl "oryn://go?path=%2Fstats%2Fusage"` 从首页进入「统计 / 用量」，`path=//evil.example/x` 不导航（`~/orb-backup/m52/x86sim-oryn-go.png`）；Android 由 `android-smoke` 第 5 段断言。
  - iOS 扩展（x86Sim）：`Shared/` 纯逻辑在 ZenithServerUS 的 Linux Swift 6.4.2 上 `swift test` 17 项通过；插件、扩展、NSE 用 iPhoneSimulator SDK 做过类型检查；CI 的 `ios-build` 断言 appex、包名、显示名、隐私清单与激活规则通过。探针 1（照片的分享面板出现 Oryn）通过过一次，之后面板报「Unable to Share」，不稳定；探针 2 只验证了主 App 一侧（组偏好写入读回，需先用 rcodesign 签入 entitlements）；探针 3 与扩展的三条出路在 x86Sim 上进不了扩展，未验证，留给 TestFlight。`ci/x86sim-share-check.sh` 与 `ci/ios-share-stub.mjs` 已入库。
  - 只能真机：macOS 的「打开方式」、拖到 Dock、服务菜单与 Handoff（接收靠替换 tao 0.37.2 应用代理的两个方法，升级 tao 要核对，缺失时记 `handoff.unavailable` 并降级为只发不收）；Windows 的「发送到」；iOS 扩展的端到端；Android Chrome 安装 PWA 后的真实分享；链接贴进 Telegram 与 Discord 的预览。
- 评审发现并修复：`CommandKeyed` 在首个请求还在同步受理时，同 key 的重发直接回成功（`postThreadMessage` 回 202）；首个随后被拒（如 `queue_full`）时这次 202 是假的，iOS 扩展据此会删掉唯一的暂存。现在受理中的重发等首个的同步结果，受理了才回成功，被拒则按新命令下发并如实返回（WS 的带 key 命令同此规则）。回归测试在 `internal/threads/keyed_test.go`（用可控的 dispatch 让首个停在受理中）与 `TestPostThreadMessageQueueFull`（队列满时并发同 key 两次都是 429）；把修复退回后前者变红。
- CI：PR #39 上 `ios-sim (push)` 五轮挂四轮，同日 main 上的手动运行（48787013139）同样失败。一次诊断显示 App 在 20:55:37 发起通知授权，SpringBoard 到 21:03:39 才处理、21:03:40 才弹出授权框，脚本已先判定「没出现」；同一轮开头 `simctl terminate` 也卡了 66 秒。另一次（a6753ae）前 187 秒里对 SpringBoard 与 App 的弹框查询每次都在 0.1–0.5 秒内返回（App 主线程在响应），之后才出现「process main thread busy for 30.0s」。卡在模拟器的系统服务一侧；包里多了分享扩展是否让它更容易出现，没有证据也未排除。主人 2026-12-12 决定放宽：第 1 轮等授权框从 120 × 4 秒改为 240 × 4 秒，取快照时「main thread busy」记为预期内的失败、接着等，脚本等 `p-launched` 改为 360 × 4 秒，作业时限 60 → 90 分钟。其余失败（Maven 429、`hdiutil` 占用、Playwright 源 403、`internal/orbdrt` 的 `TestCDPFrontDoorHold`、`internal/agy` 的 `TestErrorMapping/quota`）与本里程碑的改动无关，重跑通过。
