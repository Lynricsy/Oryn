# 审查问题去重与筛选（0.4.0 之后的修复依据）

基线：`origin/main` = `b34a0d4d81bc1ffe1923f24177975576d1737c11`，2026-12-25 整理。只读代码与提交历史，没有复现。仓库是公开的，未修的安全类条目只写编号。

- 原始 **509** 条：审查报告 299 条，未关的项目待办 210 条
- 按根因去重后 **465** 条（`R-` 编号，见「根因清单」）；为便于分批，又归成 **197** 个展示分组
- 已修：37 个根因，32 个分组（原始 42 条）
- 要修：223 个根因，126 个分组（原始 242 条）
- 先不做：5 个根因，3 个分组（原始 6 条）
- 不修：200 个根因，36 个分组（原始 219 条）

同一处改动能一起修好的算同一个根因；依据是报告和待办的描述，没有逐条读代码确认。一条原始记录里写了几件小事的，仍算一条。

编号来源：`B1` 请求路径，`B2` 线程后端，`B3`／`B3b` 环境，`CA` Core 适配，`CO` 协调者互通（报告没编号，这里补的），`U1` 公共组件，`F1`／`F1b` 对话，`F2` 首页与输入框，`F3` 设置，`J1` 首次使用，`J2` 故障恢复；六位字母数字是项目待办编号的末六位，末尾有完整编号对照。

「核对」一栏：**看过当前代码**＝在基线上看过相关代码；**文件自审查后没改过**＝相关文件没有变动，问题应仍在；**按 PR 对照**＝依据合并的 PR 说明；**未核**＝按报告归类。动手前请先核对「未核」的条目。

## 要修

每批一个线程、一个 PR。1、2 两批都改 `web/src/components/ui/primitives.tsx`，要按顺序做；3 要等 #475 合入；4 与 10 都碰工具卡，6 与 3 都碰 `HomePage.tsx`，前一批合入后再开后一批。去掉的上限要同时改前端、服务端和接口定义。

### 1 公共外观

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 1-01 | 点了按钮只是变灰，看不出是在处理还是不能点；发送较慢时也一样 | 高 | U1-10 F2-10 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/composer/Composer.tsx` |  |
| 1-02 | 浅色主题下，徽标、提示条、计数和行号的字太淡，看不清 | 中 | U1-01 U1-09 F3-23 F1-24 N85N3M | `web/src/components/ui/data.tsx`<br>`web/src/styles/tokens.css`<br>`web/src/pages/InboxPage.tsx`<br>`web/src/tool-render/tool-render.css` |  |
| 1-03 | 开关、复选框没选中时几乎看不见边框；键盘走到哪一项也看不出来 | 中 | U1-02 U1-03 U1-04 | `web/src/index.css`<br>`web/src/styles/tokens.css`<br>`web/src/components/ui/primitives.tsx` |  |
| 1-04 | 同一行的按钮、输入框圆角和高度不一样，看着不齐 | 中 | U1-05 U1-11 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/ui/workbench.tsx`<br>`web/src/components/artifacts/canvas/PropsPanel.tsx`<br>`web/src/pages/ArtifactsPage.tsx` |  |
| 1-05 | 手机上按钮和小图标太小，难点中、容易误触 | 中 | U1-12 F2-23 | `web/src/components/ui/CopyButton.tsx`<br>`web/src/components/ui/PickerPopover.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/components/thread/QueueBar.tsx` |  |
| 1-06 | 按钮灰着却看不到为什么不能点 | 中 | U1-17 | `web/src/components/ui/primitives.tsx` |  |
| 1-07 | 设置里的字段说明被截断，手机上没有办法看全 | 中 | F3-24 | `web/src/components/ui/workbench.tsx` |  |
| 1-08 | 字号有太多相近的档；调大文字后，有些列表的行高不跟着变 | 低 | U1-06 6KSAWT | `web/src/components/artifacts/ArtifactViewer.tsx`<br>`web/src/components/files/FileTree.tsx`<br>`web/src/components/transcript/RecapCard.tsx`<br>`web/src/components/ui/data.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/components/ui/workbench.tsx`<br>`web/src/components/view/blocks.tsx`<br>`web/src/components/view/outline-blocks.tsx` 等 |  |
| 1-09 | 下拉菜单、标签页、弹层不能用方向键，选中标记的样式也不统一 | 低 | U1-13 U1-14 U1-15 F2-17 | `web/src/components/ui/primitives.tsx`<br>`web/src/pages/settings/AppearanceSettings.tsx`<br>`web/src/components/ui/ContextMenu.tsx`<br>`web/src/components/ui/PickerPopover.tsx`<br>`web/src/pages/HomePage.tsx` |  |
| 1-10 | 表单填错时，错误没有固定的显示位置，有时只是不让保存 | 低 | U1-18 F3-29 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/ui/workbench.tsx`<br>`web/src/pages/settings/BudgetSettings.tsx` |  |
| 1-11 | 只填几位数字的输入框也很宽，手机上把每行挤成两行 | 低 | F3-32 | `web/src/components/ui/primitives.tsx` |  |
| 1-12 | 分组面板和状态小标签各页有各页的样子 | 低 | U1-19 U1-20 | `web/src/components/settings/agent-config-ui.tsx`<br>`web/src/components/ui/workbench.tsx`<br>`web/src/pages/settings/AgentConfigSettings.tsx`<br>`web/src/pages/settings/AntigravitySettings.tsx`<br>`web/src/pages/settings/BotImport.tsx`<br>`web/src/pages/settings/BotReachCard.tsx`<br>`web/src/pages/settings/BotsSettings.tsx`<br>`web/src/pages/settings/GateSettings.tsx` 等 |  |

### 2 错误、加载与确认

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 2-01 | 出错时直接显示英文或数据库原文，旧错误还会盖住新错误；磁盘写满也只说「内部错误」 | 高 | U1-22 B1-09 F3-17 F2-08 J2-13 | `web/src/components/ui/ActionError.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/lib/action-error.ts`<br>`cmd/oryn/stats.go`<br>`internal/api/orbfs_offline.go`<br>`internal/api/orbproxy.go`<br>`internal/api/server_auth.go`<br>`internal/api/server_orbs.go` 等 |  |
| 2-02 | 页面加载失败后没有重试按钮；自动化页还会同时说「还没有定时任务」 | 中 | U1-23 F3-18 | `web/src/pages/settings/AutomationsSettings.tsx` |  |
| 2-03 | 加载时只有一个小圆圈，内容出来时整页往下跳 | 中 | U1-24 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/view/ChartView.tsx`<br>`web/src/components/view/HtmlView.tsx`<br>`web/src/pages/ArtifactsPage.tsx` |  |
| 2-04 | 删除线上应用的密钥没有确认，点一下就没了，也找不回 | 中 | U1-34 | `web/src/components/boxes/BoxDialogs.tsx` |  |
| 2-05 | 复制失败时没有提示，用普通 http 打开时常见 | 中 | U1-16 | `web/src/components/files/FileBrowser.tsx`<br>`web/src/components/thread/BtwDialog.tsx`<br>`web/src/components/ui/CopyButton.tsx`<br>`web/src/launcher/Launcher.tsx` |  |
| 2-06 | 没有内容时的空白页写法各不相同 | 低 | U1-25 | `web/src/components/settings/agent-config-ui.tsx`<br>`web/src/components/ui/primitives.tsx` |  |
| 2-07 | 归档这类随时能恢复的操作、从 Box 开线程都要多确认一次 | 低 | U1-32 U1-33 F3-39 | `web/src/pages/BoxPage.tsx`<br>`web/src/components/layout/ThreadsPane.tsx`<br>`web/src/components/room/RoomHeader.tsx`<br>`web/src/pages/settings/BotsSettings.tsx` |  |
| 2-08 | 确认框的样子和措辞不统一，有的不写要删的是什么 | 低 | U1-35 | `web/src/components/files/FileBrowser.tsx`<br>`web/src/components/settings/agent-config-ui.tsx`<br>`web/src/components/thread/JobDialog.tsx`<br>`web/src/components/thread/reports/JobsReport.tsx`<br>`web/src/components/thread/reports/UsageReport.tsx`<br>`web/src/components/ui/ConfirmHost.tsx`<br>`web/src/lib/confirm.ts`<br>`web/src/pages/AssistantComputerPage.tsx` 等 |  |
| 2-09 | 同一个图标表示不同意思，同一个意思又用不同图标，大小也不一 | 低 | U1-27 U1-29 U1-30 U1-31 F3-33 | `web/src/components/assistant/FollowUpsDialog.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/pages/SpacePage.tsx`<br>`web/src/pages/SubagentPage.tsx`<br>`web/src/components/artifacts/ArtifactMenu.tsx`<br>`web/src/components/artifacts/ArtifactViewer.tsx`<br>`web/src/components/artifacts/canvas/Prototype.tsx`<br>`web/src/components/assistant/NotesHistory.tsx` 等 |  |
| 2-10 | 手机上通知横幅盖住页头 6 秒；关掉它时，开着的菜单会一起关 | 低 | F2-19 702EWF | `web/src/components/notify/NotificationToasts.tsx` |  |

### 3 输入框

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 3-01 | 有排队消息时，在空输入框多按一次回车，会直接打断正在做的事 | 高 | F2-02 | `web/src/components/composer/Composer.tsx` |  |
| 3-02 | 断线时发送「!命令」，输入框先清空，命令没送到，原文也丢了 | 高 | F2-03 | `web/src/components/composer/Composer.tsx` |  |
| 3-03 | 附件没传完就切线程或刷新、上传失败、删掉又撤销时，占位还在、文件没了，仍能照常发出去 | 高 | F2-06 J1-22 J1-27 YV44PF V9D4RT | `web/src/components/composer/AttachmentStrip.tsx`<br>`web/src/components/composer/attachments-core.tsx`<br>`web/src/components/composer/useComposerTokens.tsx`<br>`web/src/components/composer/Composer.tsx`<br>`web/src/pages/HomePage.tsx`<br>`web/src/lib/composer-sync-state.ts` |  |
| 3-04 | 断线时点中断、删除或清空排队消息，没有反应也没有提示，重连后也没生效 | 高 | F2-09 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/QueueBar.tsx` |  |
| 3-05 | 点「中断」只停当前这一步，排着的消息马上接着执行，页面没有说明 | 中 | F2-01 JHVHNX VXE94H | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/QueueBar.tsx`<br>`web/src/components/transcript/MessageView.tsx` |  |
| 3-06 | 首页、房间和子 agent 页：发送途中接着打字，前一条会留在框里，再按就重发一次；带正文的斜杠命令也一样 | 中 | 0DRSW0 1QMHYA | `web/src/state/composer-sync.ts`<br>`web/src/components/room/RoomComposer.tsx`<br>`web/src/pages/SubagentPage.tsx`<br>`web/src/state/composer-drafts.ts`<br>`web/src/components/composer/Composer.tsx` | 等 #475 合入，照用同一套 |
| 3-07 | 一条消息最多 20 个附件，多出来的不说是哪几个；上传失败只写「HTTP 500」，不能重试 | 中 | F2-07 F2-24 B2-22 | `web/src/components/composer/AttachmentStrip.tsx`<br>`web/src/components/composer/attachments-core.tsx`<br>`internal/attachments/attachments.go`<br>`internal/threads/agent.go`<br>`schema/openapi.yaml`<br>`web/src/lib/attachments.ts`<br>`docs/desktop.md`<br>`docs/mobile.md` | 去掉没有依据的个数上限 |
| 3-08 | 加附件、粘贴长文、补全之后，撤销没有反应，重做又把旧文字插一遍 | 中 | F2-11 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/composer/useComposerTokens.tsx` |  |
| 3-09 | 断网时发的消息要逐条手动重发；断线很久后再点一次，还可能执行两遍 | 中 | J2-06 PRJRTB AH1FCK | `web/src/components/composer/Composer.tsx`<br>`web/src/pages/HomePage.tsx`<br>`web/src/realtime/socket.ts`<br>`cmd/oryn/ws.go`<br>`internal/notify/text.go` |  |
| 3-10 | 回到旧消息重新编辑时，图片编号多出一套，和图对不上 | 中 | XYWPX8 | `web/src/components/thread/rewind.ts` |  |
| 3-11 | 删除按钮盖住附件名；内容变短后输入框不缩回去 | 低 | F2-20 F2-21 | `web/src/components/composer/AttachmentStrip.tsx`<br>`web/src/components/composer/useComposerTokens.tsx`<br>`web/src/components/composer/Composer.tsx` |  |
| 3-12 | 常用语限 120 字、50 条，只能看到前 4 条；选区动作最多 12 个 | 低 | F2-25 F2-26 | `internal/composer/composer.go`<br>`internal/composer/text.go`<br>`web/src/components/composer/SuggestionStrip.tsx`<br>`web/src/lib/composer-suggestions.ts`<br>`internal/api/selection_actions.go`<br>`web/src/components/settings/SelectionActionsSettings.tsx` | 去掉没有依据的上限 |

### 4 对话正文

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 4-01 | 后台任务一结束，前面写好的整篇报告被收起，看起来像丢了 | 高 | F1-01 | `web/src/components/transcript/Transcript.tsx`<br>`web/src/components/transcript/turn-fold.ts` |  |
| 4-02 | 回答里的 <T>、<div>、<路径> 这类文字直接消失；「$5 和 $10」有时变成公式 | 高 | F1-02 F1-18 | `web/src/components/markdown/Markdown.tsx`<br>`web/src/components/transcript/MessageView.tsx`<br>`web/src/components/markdown/schema.ts` |  |
| 4-03 | 一轮结束后，生成的图、截图和录屏被收起，要点一两次才看得到；大小也不一 | 高 | F1-03 F1-21 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/components/transcript/turn-fold.ts`<br>`web/src/tool-render/tool-render.css` |  |
| 4-04 | 自动重试成功后，之前的几个红色报错仍一直留着，只有英文原文，看着像失败了 | 高 | F1-08 J2-09 J1-24 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/components/transcript/turn-fold.ts`<br>`web/src/state/thread-reducer.ts` |  |
| 4-05 | 命令失败时只看到开头 12 行，真正的错误在最后；展开后又长得找不到收起按钮 | 中 | F1-09 F1-10 | `web/src/tool-render/parts.tsx`<br>`web/src/tool-render/tools/bash.tsx`<br>`web/src/tool-render/tool-render.css` |  |
| 4-06 | Bot 发的图、网页和 GitHub 评论里的图只显示成链接，流程图显示成代码 | 中 | F1-04 F1-05 | `web/src/components/room/RoomBoard.tsx`<br>`web/src/components/room/RoomTimeline.tsx`<br>`web/src/components/transcript/MessageView.tsx`<br>`web/src/components/view/blocks.tsx`<br>`web/src/pages/settings/BotSkillsCard.tsx`<br>`web/src/components/github/PullDetailDialog.tsx`<br>`web/src/components/transcript/ConfirmationLine.tsx`<br>`web/src/tool-render/tools/fetch.tsx` 等 | 属过度防御。建议直接显示并不带来源地址，不做图片代取服务 |
| 4-07 | SVG 图显示「不支持」；图片打不开时只剩一个破图标 | 中 | F1-06 F1-07 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/lib/image-src.ts`<br>`web/src/components/markdown/Markdown.tsx` |  |
| 4-08 | 长代码写完的瞬间突然折叠，正在读的位置跳走 | 中 | F1-11 | `web/src/components/markdown/CodeFrame.tsx` |  |
| 4-09 | 引用的文件和发给助手的附件点不开 | 中 | F1-19 | `web/src/components/transcript/MessageView.tsx` |  |
| 4-10 | 长对话退回到很早的位置再打开，正文空白，点「加载更早」没有反应 | 中 | F1b-10 | `web/src/pages/ThreadPage.tsx`<br>`web/src/state/stores.ts` |  |
| 4-11 | 往上翻时加载失败，没有任何提示 | 低 | F1-12 | `web/src/components/transcript/Transcript.tsx` |  |
| 4-12 | 自己运行的多行命令只显示第一行，也不能复制 | 低 | F1-16 | `web/src/components/transcript/MessageView.tsx` |  |
| 4-13 | 「上下文已压缩」只给一句摘要，看不到实际留下了什么 | 低 | F1-20 | `web/src/components/transcript/MessageView.tsx` |  |

### 5 线程与环境状态

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 5-01 | 服务器重启或环境崩溃后，页面仍写「就绪」；发消息要等约 3 分钟才动，准备途中断掉还要手动重试 | 高 | B3-05 J2-15 | `internal/orbs/service.go`<br>`internal/orbs/unlinked.go`<br>`web/src/components/thread/EnvBanner.tsx` |  |
| 5-02 | 分叉线程（默认方式）后，整段对话显示两遍，中间夹一段内部路径 | 高 | J1-12 B2-13 | `internal/threads/threads.go` | 根因在 Core，钉住的版本还没改 |
| 5-03 | 环境突然没了之后，没做完的任务显示「已完成」，或者一直显示「运行中」 | 中 | B2-04 B2-05 | `internal/threads/service.go`<br>`internal/threads/crashresume.go`<br>`internal/orbdrt/agent.go`<br>`internal/threads/agent.go` |  |
| 5-04 | 用过一次 /context 这类命令后，环境不再自动休眠，一直占资源 | 中 | B2-02 | `internal/threads/agent.go` |  |
| 5-05 | 环境准备超过 2 分钟时，带附件的消息会失败，纯文字却能等到 | 中 | B2-07 | `internal/threads/agent.go` |  |
| 5-06 | 换环境后想退回旧环境，没发过新消息也会被拒 | 中 | HMPGE1 | `docs/protocol.md`<br>`internal/orbdrt/swapprobe.go`<br>`internal/threads/swap.go` |  |
| 5-07 | 助手、Bot、Space 对话启动失败时，提示「点重试」，但页面上没有重试按钮 | 中 | EXBAXD | `web/src/components/thread/EnvBanner.tsx`<br>`web/src/pages/ThreadPage.tsx`<br>`web/src/i18n/locales/zh-CN.json` |  |
| 5-08 | 命令输出多时，手机上打开线程很慢、很费流量，长的子 agent 对话会反复断线 | 中 | B2-14 B2-15 F1b-06 | `internal/realtime/hub.go`<br>`web/src/realtime/socket.ts`<br>`internal/orbdrt/agent.go`<br>`internal/threads/agent.go`<br>`internal/threads/entries.go` | 一部分要改 Core |
| 5-09 | 模型限流或没有回应时，页面长时间只有三个点，重试次数也不对 | 低 | J2-10 J2-12 F811GQ | `web/src/state/thread-reducer.ts`<br>`web/src/components/transcript/WorkingFooter.tsx` | 改 Core |
| 5-10 | 工作线程加载工具组后，下一步仍可能用不了新工具 | 低 | EFBXGD | 见原报告 | 建议照全局助手的做法改 |
| 5-11 | 记忆写入碰上限流，几分钟后就永久放弃，也没有重试按钮；旧版留下的几批也扣着没写 | 低 | EMS89C 2CDXCN DB1TVK | 见原报告 | 等 #476 合入 |
| 5-12 | 控制面重启时恰好读不到登录账号，用托管登录的模型会消失，打开设置页才回来 | 中 | B1-19 | `internal/providerlogin/service.go` | 原 X-30，主人定为要修 |

### 6 首页与线程页

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 6-01 | 设成「Ctrl+回车发送」后，在首页按回车仍会直接发出，半句话就建了线程 | 高 | F2-04 | `web/src/lib/composer.ts`<br>`web/src/pages/HomePage.tsx` |  |
| 6-02 | 首页选好的项目、机器和模型，离开一下就悄悄变回默认，容易发错地方 | 高 | F2-05 | `web/src/pages/HomePage.tsx`<br>`web/src/state/composer-drafts.ts` |  |
| 6-03 | 首页输入框固定 4 行，写长了看不到开头，也不能放大 | 中 | F2-12 | `web/src/components/composer/Composer.tsx`<br>`web/src/pages/HomePage.tsx` |  |
| 6-04 | 手机首页看不到用的是哪个模型、在哪台机器上跑 | 中 | F2-18 | `web/src/components/composer/PillButton.tsx`<br>`web/src/pages/HomePage.tsx` |  |
| 6-05 | 线程标题被挤没，连带点不到改名 | 中 | 44PK8S | 见原报告 |  |
| 6-06 | 右栏关掉后，刷新又自动打开；小窗口里对话只剩很窄一列 | 中 | F2-14 | `web/src/lib/viewport.ts`<br>`web/src/state/ui.ts` |  |
| 6-07 | 线程「更多」菜单有 20 项，只露出前 10 项；「分享」「归档」各有两个，分不清 | 中 | F2-15 J1-26 | `web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/ui/Floating.tsx`<br>`web/src/components/attention/Waited.tsx`<br>`web/src/components/thread/InfoPanel.tsx`<br>`web/src/components/thread/thread-row-menu.tsx`<br>`web/src/lib/format.ts`<br>`web/src/tool-render/tools/bash.tsx` |  |
| 6-08 | 没有看得见的「排到后面再发」按钮，容易误用插话打断工作 | 中 | J1-19 | `web/src/components/composer/Composer.tsx` |  |
| 6-09 | 「改动」面板常常看不到真正的改动，新建的文件也不显示内容 | 中 | J1-16 | `web/src/components/changes/RunReview.tsx`<br>`web/src/i18n/locales/zh-CN.json` |  |
| 6-10 | 手机上在「文件」「对比」里按返回，会直接离开线程 | 中 | 3F6R8T | 见原报告 |  |

### 7 线程列表与提问

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 7-01 | 提问卡上的「取消」会结束整轮；在输入框直接打字回答，又被标成红色失败 | 高 | J1-15 F2-13 | `web/src/components/thread/AskFormView.tsx`<br>`web/src/components/thread/UiRequestCard.tsx`<br>`web/src/components/composer/Composer.tsx` |  |
| 7-02 | 别的线程派来消息时，会取消 agent 正要问你的问题，卡片只写英文的「已取消」 | 高 | TYDS4E 5HS381 | `internal/threads/coordinator.go` |  |
| 7-03 | 点「归档」后没有提示，也不能撤销，正在跑的线程直接从侧栏消失 | 中 | J1-18 | `web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/thread/thread-row-menu.tsx` |  |
| 7-04 | 标题没生成时，所有线程都叫「未命名线程」，分不清 | 中 | J1-17 | `web/src/components/layout/ThreadsPane.tsx`<br>`web/src/components/layout/hover-card/cards.tsx`<br>`web/src/components/palette/CommandPalette.tsx`<br>`web/src/pages/InboxPage.tsx` |  |
| 7-05 | 同一侧栏有四个不同的待办数字；出错的线程不写原因 | 中 | J1-20 | `web/src/components/layout/ThreadsPane.tsx`<br>`web/src/pages/InboxPage.tsx` |  |
| 7-06 | 在已归档的线程里接着聊，它仍留在归档里，离开后就找不到 | 中 | J1-23 | `internal/threads/agent.go`<br>`web/src/components/layout/ThreadsPane.tsx` |  |
| 7-07 | 删除、分叉或新建还没完成就切走，完成后会被带到别的页面，没保存的内容会丢 | 中 | 473Z6P | `web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/space/SpaceDialog.tsx`<br>`web/src/components/thread/Dialogs.tsx`<br>`web/src/components/thread/thread-row-menu.tsx` |  |
| 7-08 | 误点中断后没有「继续」；重新生成后看不出旧回答在哪 | 低 | J1-25 J1-21 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/components/thread/Dialogs.tsx` |  |

### 8 供应端与磁盘

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 8-01 | Docker 抖动几秒，新线程就直接报错；删除失败的环境会一直留在服务器上占地方 | 中 | B3-07 B3-09 | `internal/orbs/service.go`<br>`internal/threads/durable.go`<br>`internal/threads/swap.go`<br>`internal/threads/threads.go`<br>`internal/threads/workspace.go`<br>`internal/jobs/jobs.go` |  |
| 8-02 | 只要有旧环境在用，镜像每天更新会让磁盘每天多约 10 GB | 中 | B3b-10 | `.github/workflows/orb-image.yml`<br>`internal/providerrt/docker_pull.go`<br>`scripts/build-orb-image.sh` |  |
| 8-03 | 环境停着时看文件，整个工作目录显示「不存在」，像是代码丢了 | 中 | B3b-05 | `internal/providerrt/offlinefs.go`<br>`internal/providerrt/offlinefs_docker.go` |  |
| 8-04 | 同时分叉或拍几个快照，新建线程就要排队等它们做完（同时只做 4 件） | 中 | B3-11 | `internal/providerrt/runner.go`<br>`internal/store/queries/lifecycle_core.sql` | 上限没有依据，改成可配置并让新建优先 |
| 8-05 | 用 Firecracker 时，一天开过 8 个线程，第 9 个就报「创建失败」 | 中 | B3-13 | `internal/providerrt/firecracker.go` |  |
| 8-06 | 在终端里跑长任务，人离开 20 分钟后环境休眠，任务停住；再过一天就没了 | 中 | B3-22 | `internal/threads/agent.go`<br>`internal/threads/service.go` | 见「需要主人决定」 |
| 8-07 | 算力页不显示环境占了多少磁盘；环境没能释放时，不写是哪台、怎么处理 | 低 | B3b-04 B3b-07 | `internal/wsarchive/reclaim.go`<br>`web/src/components/providers/ProviderCard.tsx`<br>`web/src/pages/settings/ServerSettings.tsx`<br>`internal/providerrt/orb_disk.go`<br>`internal/providerrt/runner.go` |  |
| 8-08 | 每次升级控制面都多断开约 10 秒 | 低 | J2-07 | `internal/jobs/jobs.go`<br>`internal/server/listen.go` |  |
| 8-09 | Box 发布包限 512 MB，大一点的应用发不上去 | 低 | B3b-13 | `docs/plan-m23.md`<br>`internal/orbdrt/boxapps.go` | 去掉没有依据的上限 |
| 8-10 | 升级步骤、隐私说明等几处文档和实际不符 | 低 | F2-28 ZZDYZV DAHHSW ZT9AZM DZRNA5 B3b-11 | `docs/features.md`<br>`docs/deploy.md`<br>`internal/coord/userdocs/guide/automation/webhooks.md`<br>`docs/research/research-ProactiveMessaging.md`<br>`internal/coord/restricted.go`<br>`internal/store/store.go` |  |

### 9 设置

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 9-01 | 在设置弹窗里填到一半，按 Esc 或返回就全丢（SSH、代理、密钥等） | 高 | F3-15 4V0VQQ NF1YKV | `web/src/pages/settings/AccessTokensSettings.tsx`<br>`web/src/pages/settings/BudgetSettings.tsx`<br>`web/src/pages/settings/GitHubSettings.tsx`<br>`web/src/pages/settings/McpOAuthSettings.tsx`<br>`web/src/pages/settings/ProxyEditDialog.tsx`<br>`web/src/pages/settings/agent/ssh/HostDialog.tsx`<br>`web/src/pages/settings/SecretsSettings.tsx`<br>`web/src/components/schedule/ScheduleDialog.tsx` 等 |  |
| 9-02 | 预算的「上限」其实不会拦住花费，默认连提醒也没有 | 高 | F3-02 AYY2XP | `web/src/pages/settings/BudgetSettings.tsx`<br>`internal/stats/budget.go` | 先把文案写清并默认提醒 |
| 9-03 | 改「全局助手」的提示词或模型，会影响所有 Bot，页面没有说 | 中 | F3-03 | `internal/coord/profile.go`<br>`internal/coord/settings.go`<br>`web/src/pages/settings/AssistantSettings.tsx` |  |
| 9-04 | 只改名字也会把别处刚改的设置写回旧值 | 中 | 659GH6 | `web/src/components/settings/SelectionActionsSettings.tsx`<br>`web/src/pages/settings/agent/memory/OwnerSettingsCard.tsx`<br>`web/src/pages/settings/keep-writing.test.tsx` | 分支 tern/settings-partial-save 已写好 |
| 9-05 | 有些输入框没点到别处就返回，改动没存也不提示；手机上点通知也会直接离开 | 中 | EV38VN EJ54VS AKD3G3 | `web/src/pages/settings/IdentitySettings.tsx`<br>`web/src/components/layout/AppShell.tsx` |  |
| 9-06 | 设置搜索常搜不到东西，Ctrl+K 也搜不到具体设置 | 中 | F3-10 F3-11 | `web/src/lib/settings-index.ts`<br>`web/src/pages/settings/SettingsNav.tsx`<br>`web/src/components/palette/CommandPalette.tsx` |  |
| 9-07 | GitHub 操作记录挤成一列几个字，几乎没法读 | 中 | F3-13 | `web/src/pages/settings/GitHubSettings.tsx` |  |
| 9-08 | 「控制面」页的 0 有好几种意思，看不出是不限还是用默认值 | 中 | F3-25 | `web/src/pages/settings/ServerSettings.tsx` |  |
| 9-09 | 打开靠后的设置页，左侧看不到当前是哪一项；换页后标题不变 | 低 | F3-09 F3-37 | `web/src/pages/SettingsPage.tsx`<br>`web/src/pages/settings/SettingsNav.tsx` |  |
| 9-10 | 手机上几处设置超出屏幕或被截断 | 低 | F3-14 F3-31 | `web/src/pages/settings/agent/memory/ModelsCard.tsx`<br>`web/src/pages/SettingsPage.tsx`<br>`web/src/pages/settings/CoordinatorAbout.tsx`<br>`web/src/pages/settings/agent/ssh/HostsCard.tsx` |  |
| 9-11 | 同一个动作叫法不一，「供应商」和「Provider」分不清，有的名称已经过时 | 低 | F3-30 F3-34 F3-35 F3-36 | `docs/design/web-guidelines.md`<br>`web/src/pages/settings/AgentConfigSettings.tsx`<br>`web/src/components/layout/more-entries.ts`<br>`web/src/pages/settings/ComputeSettings.tsx` |  |
| 9-12 | 没做改动也一直挂着黄色警告 | 低 | F3-40 | `web/src/pages/settings/OnePasswordSettings.tsx`<br>`web/src/pages/settings/agent/ExtensionsPage.tsx`<br>`web/src/pages/settings/agent/PromptsPage.tsx` |  |

### 10 子 agent 与工具卡

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 10-01 | 派出很多子 agent 时全叫「task」，分不清谁是谁，还每个列两遍 | 中 | F1b-01 F1b-12 | `web/src/components/thread/Dialogs.tsx`<br>`web/src/components/thread/InfoPanel.tsx`<br>`web/src/pages/SubagentPage.tsx`<br>`web/src/tool-render/tools/task.tsx` |  |
| 10-02 | 16 个子 agent 在跑，却写「后台 1 个在跑」；失败数也不对 | 中 | F1b-02 | `web/src/state/jobs.ts`<br>`web/src/tool-render/facts.ts` |  |
| 10-03 | 有子 agent 失败，主对话的卡片却打绿勾，内容也是别人的 | 中 | F1b-03 | `web/src/state/transcript.ts` |  |
| 10-04 | 子 agent 的记录读取失败时，写「还没有消息」 | 中 | F1-22 | `web/src/pages/SubagentPage.tsx` |  |
| 10-05 | 表格超过 200 行这类内容整个不显示，也不说原因 | 中 | F1b-07 | `schema/view-tools.json`<br>`web/src/tool-render/tools/render-view.tsx` | 去掉没有依据的数量上限 |
| 10-06 | 自己按了中断，正在跑的命令被记成「失败」 | 低 | F1b-04 | `web/src/tool-render/ToolView.tsx`<br>`web/src/tool-render/facts.ts` |  |
| 10-07 | 同一轮的耗时，上下两处差很多 | 低 | F1b-05 | `web/src/components/transcript/MessageView.tsx` |  |
| 10-08 | 图表画不出来时让人反复刷新；超过 8 类时颜色重复 | 低 | F1b-08 F1b-09 | `web/src/components/view/ChartView.tsx`<br>`web/src/components/view/chart-config.ts` |  |
| 10-09 | 手机上工具卡的标签被压成竖排，长网址看不全；「exit」还是英文 | 低 | F1b-11 F1-25 4JTQF2 | `web/src/tool-render/tool-render.css`<br>`web/src/tool-render/tools/browser.tsx`<br>`web/src/tool-render/tools/terminal.test.tsx` |  |

### 11 首次使用与登录

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| 11-01 | 没配模型就发消息，线程一直「运行中」，停不下来，刷新后变空白 | 高 | J1-06 B2-03 | `internal/threads/agent.go`<br>`internal/threads/live.go`<br>`internal/artifacts/live.go` |  |
| 11-02 | 第一次进首页，没有提示要先接机器、再接模型 | 高 | J1-07 | `internal/api/server_orbs.go`<br>`internal/orbs/service.go`<br>`web/src/components/model-picker/ModelPicker.tsx`<br>`web/src/pages/HomePage.tsx` |  |
| 11-03 | 密码、验证码或恢复码填错，都显示「登录已失效」；取消 Passkey 后是一段英文 | 高 | J1-01 J1-04 | `internal/auth/password.go`<br>`internal/auth/recovery.go`<br>`internal/auth/webauthn.go`<br>`internal/coord/recovery.go`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/pages/AuthPages.tsx` |  |
| 11-04 | 「允许助手联网？」选了「暂不」，每次打开页面仍会再问 | 中 | J1-10 B1-18 | `web/src/components/consent/AiDataConsentGate.tsx`<br>`docs/app-store.md`<br>`docs/deploy.md`<br>`internal/aiconsent/aiconsent.go`<br>`internal/coord/settings.go`<br>`internal/egress/web.go`<br>`internal/orbs/setup.go`<br>`internal/research/web.go` | 过度防御，合成一个开关 |
| 11-05 | 恢复码页一刷新就再也看不到，还跳到「重新注册」 | 中 | J1-03 | `web/src/pages/AuthPages.tsx` |  |
| 11-06 | 正在打字时登录过期，直接跳到登录页，不说内容还在 | 中 | J2-08 | `web/src/components/layout/AppShell.tsx` |  |
| 11-07 | 还没初始化时，网页不说该去哪里；接机器时只给一串令牌，不说怎么启动 | 中 | J1-02 J1-09 | `web/src/i18n/locales/zh-CN.json`<br>`web/src/pages/AuthPages.tsx`<br>`web/src/pages/settings/ComputeSettings.tsx` |  |
| 11-08 | 1Password 填错一个字，三十多位的密钥要全部重填 | 低 | F3-38 | `web/src/pages/settings/OnePasswordSettings.tsx` |  |
| 11-09 | 第一次配模型就提示「2 个会话需重启」，其实还没用过 | 低 | F3-19 | `internal/threads/apply.go`<br>`web/src/components/settings/ApplyStatusBanner.tsx` |  |
| 11-10 | 用英文的人登录后整站变中文，记忆也固定写中文 | 低 | J1-05 F3-28 | `internal/store/migrations/0063_owner_language.sql`<br>`web/src/api/language-queries.ts`<br>`internal/memory/envfile.go`<br>`internal/memory/hindsight.go` |  |

### 收尾：已有草稿

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| W-01 | 环境没了之后，没推送的代码和对话里引用的文件找不回来 | 高 | CA-05 CA-06 6AVTA0 XMZ9JJ | `internal/orbdrt/turnstore.go`<br>`internal/orbdrt/tailer.go`<br>`internal/share/files.go` | 草稿 #452、#460，差并入最新 main 和真实环境验证；合 #452 前先修 XMZ9JJ |
| W-02 | 几个协调者先后派活给同一条线程，先派的收不到结果；协调者之间也不能直接说话 | 中 | K22W39 CO-01 CO-02 CO-03 CO-04 CO-05 CO-06 CO-07 CO-08 CO-09 CO-10 CO-11 CO-12 CO-13 | `internal/threads/outbox.go`<br>`internal/coord（分支 tern/space-messages）` | 草稿 #420、#425；CO 各条在分支里已改，差第三轮复核 |
| W-03 | 控制面重启时，GitHub 事件、子线程结果这类自动消息可能丢失或执行两遍 | 中 | PW80JJ KRCM6N TAFWH9 321H5A 7JYK14 ZY0YWD B1-17 | `internal/threads/waiting.go`<br>`internal/threads/service.go`<br>`internal/threads/swaphold.go`<br>`internal/github/listen.go`<br>`internal/coord/item_mail.go`<br>`internal/coord/reports.go` | 草稿 #473，建议按已定的小范围做，不再扩大 |

### 单独立项（主人已定：做）

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| N-02 | 设置页重新分类：同一个助手有两个设置页、一组 14 项混着四类东西、保存方式有四种 | 中 | F3-05 F3-06 F3-07 F3-12 F3-16 F3-20 F3-26 F3-27 | `web/src/pages/settings/AssistantSettings.tsx`<br>`web/src/lib/context-menu/registry.ts`<br>`web/src/pages/settings/registry.ts`<br>`web/src/tool-render/registry.ts`<br>`web/src/pages/settings/BrowserProfilesSettings.tsx`<br>`web/src/pages/settings/OnePasswordSettings.tsx`<br>`web/src/pages/projects/settings/SecretsTab.tsx`<br>`web/src/pages/settings/SecretsSettings.tsx` 等 | 审查线程已有目标结构 |
| N-04 | 输入框下的 7 个无文字图标重新整理 | 中 | F2-16 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/ModeBar.tsx` |  |
| N-05 | 在线程里查找文字 | 低 | F1-13 | `web/src/components/palette/CommandPalette.tsx`<br>`web/src/components/transcript/Transcript.tsx` |  |
| N-06 | 每个 Bot 单独选模型 | 低 | F3-04 | `schema/openapi.yaml`<br>`web/src/pages/settings/BotsSettings.tsx` |  |
| N-08 | 回答提问时也能插入密钥 | 低 | 69ETQ1 | `web/src/components/thread/UiRequestCard.tsx`<br>`web/src/components/thread/AskBody.tsx`<br>`web/src/components/thread/AskFormView.tsx`<br>`internal/threads/agent.go`<br>`docs/protocol.md` | 主人提出过 |

## 先不做

主人定的：确实是问题或需求，但这一轮不做。

| 序号 | 用户看到的问题 | 程度 | 来源 | 涉及文件 | 说明 |
|---|---|---|---|---|---|
| N-01 | 在界面里接模型和 MCP，不用手写配置文件 | 高 | F3-01 F3-08 F3-22 | `web/src/pages/settings/AgentConfigSettings.tsx`<br>`web/src/pages/settings/ProviderLoginsSettings.tsx`<br>`web/src/pages/settings/McpServersSettings.tsx`<br>`internal/config/config.go`<br>`web/src/lib/omp-config.ts` |  |
| N-03 | 退回、重新生成时把文件也还原到那一刻 | 中 | J1-14 B2-23 | `web/src/components/thread/RewindMode.tsx`<br>`web/src/components/transcript/MessageView.tsx`<br>`internal/orbdrt/assets/oryn-orb.ts`<br>`internal/orbdrt/turnsnap.go`<br>`internal/orbdrt/turnstore.go`<br>`schema/openapi.yaml`<br>`web/src/components/changes/turn-snapshot.ts` | 页面说明也不加 |
| N-07 | 通知免打扰时段；手机和浏览器推送可选类型 | 低 | F3-21 | `web/src/pages/settings/NotificationsSettings.tsx` |  |

## 不修

| 序号 | 问题 | 原因 | 类别 | 来源 |
|---|---|---|---|---|
| X-01 | 读库、读盘恰好失败一次时的连锁误报（误报不存在、后台停住、通知丢失等） | 同类里后果最重的几条已修；一个月内几乎碰不到 | 极端情况 | B1-04 B1-05 B1-06 B1-07 B1-10 B1-11 B1-12 B1-20 B2-16 B2-24 B3-18 J2-14 |
| X-02 | 写盘变慢时，读取和页面一起变慢；内部重复查询偏多 | 最重的一处已由 #359 修掉；平时感觉不到 | 极端情况 | B1-13 B1-14 B1-15 B1-16 B1-21 B2-18 B2-19 B3-20 |
| X-03 | 回合交接、断线、重启、停止恰好撞在几毫秒到几秒内的问题 | 窗口极短，多数不丢内容 | 极端情况 | B2-01 B2-06 B2-10 B2-12 B2-17 B2-21 ZSC1KV V335B6 J47861 H00PZN SAT8WX 5E3XYW GMM8GW NAFBC6 0DJCT8 |
| X-04 | agent 崩溃后，还没轮到的排队消息要逐条手动处理 | 只在 agent 崩溃时出现，内容不丢 | 极端情况 | J2-11 |
| X-05 | 开很多页面时查询占满消息队列；失败的环境断网后连不回来；保存登录态很慢时拖住巡检 | 少见，点重试能恢复 | 极端情况 | B2-08 B3-06 B3-15 |
| X-06 | 供应端断开超过 45 秒会重建预热环境；没填仓库的项目用不上快照 | 只是第一次慢一点 | 极端情况 | B3-19 B3-23 |
| X-07 | 大于约 30 GB 的 Firecracker 环境在部分磁盘上无法分叉 | 很少有这么大的环境 | 极端情况 | B3-21 |
| X-08 | 控制面很久不重启时内部证书过期；Box 状态文件损坏；Box 回滚后再部署删掉稳定版 | 都要连续几个少见条件 | 极端情况 | B3b-06 B3b-08 B3b-09 |
| X-09 | 磁盘停顿几分钟时 agent 启动重试用尽，或首次启动时互相锁住 | 只在极高负载下见到；消息不丢，再发一条就恢复 | 极端情况 | AFGTZ6 ACVVZ9 ZD5TV7 1YH54K N5ZNKH 1N8K80 MNPV2Y |
| X-10 | 提交恰好没收到应答时可能多一条评论或提示不准 | 要正好断线或几秒内连续操作 | 极端情况 | ZC7VC6 8ZK8XX WEMTCM 550BAC 5EHN5D |
| X-11 | 弹窗在保存途中又改、数据恰好被别处删掉时会丢字 | 多数只是读代码推断 | 极端情况 | B57H08 D9B01T NJ3BK0 1KWBVA |
| X-12 | 换配置、换环境时的几处次序问题 | 不丢内容；其中一条只影响旧环境 | 极端情况 | HRT7W9 Q5F8KX JB7XJ2 XJARD9 6WHGZ2 CXZRS0 |
| X-13 | 自动消息与定时的少见残留 | 要恰好重启、归档或离线很久 | 极端情况 | CF90R3 NY6ZKV PTQZRZ DS2ZR1 G4BAZF |
| X-14 | 删除记忆的那一刻后台正在处理，内容可能再写回一次；JSON 数组记忆反复重抽 | 触发条件很窄，并有避开办法 | 极端情况 | XVM3G1 TV9MFH CF4JZW RD633C |
| X-15 | 多屏同开浏览器、测试代理、快捷键冲突、超大草稿数等零散问题 | 各自条件都很少见 | 极端情况 | P3PAXN PWMG2M XQ02GB M84YX8 G6N2M9 QYPZ68 4JY29T C8M74R CSXCQA 6S2276 VPP3Z9 QSD4DD N4J0ZF DKMSB5 |
| X-16 | 安全加固类，细节见来源线程或项目待办 | 按主人定的标准不做过严加固 | 过严的安全加固 | CA-08 |
| X-17 | 安全加固类，细节见来源线程或项目待办 | 按主人定的标准不做过严加固 | 过严的安全加固 | 6390YB 8JRPMQ Z9RKDM |
| X-18 | 安全加固类，细节见来源线程或项目待办 | 按主人定的标准不做过严加固 | 过严的安全加固 | F9YR79 84QN33 CDTZPA MD9YAH |
| X-19 | 安全加固类，细节见来源线程或项目待办 | 按主人定的标准不做过严加固 | 过严的安全加固 | 4NND9S SHFDH7 CED9T7 D8DC4W YJNP8Q |
| X-20 | 进程型供应端上分叉、恢复不了 | 只用于开发测试 | 只影响开发或测试 | J1-13 B3-14 J2-16 |
| X-21 | 缺测试、代码结构分散、颜色和层级没有统一变量、公共组件覆盖不全、设计文档过时、没有自动检查 | 用户看不到 | 代码整洁 | B2-25 B2-26 B3-24 U1-07 U1-08 U1-21 U1-28 U1-36 U1-37 CA-14 B3-02 B2-20 |
| X-22 | 读屏朗读工具结果、新消息和图表数据 | 目前没人用读屏 | 需求小或没人用到 | F1-14 F1-23 |
| X-23 | 减少动效时转圈不动；几千字草稿在慢设备上发涩；前缀没有提示 | 影响小 | 需求小或没人用到 | U1-26 F2-22 F2-27 |
| X-24 | 调试和逆向工具的列表只显示一部分；不认识的新消息类型不显示 | 很少用到 | 需求小或没人用到 | F1-15 F1-17 |
| X-25 | 报告视图里不能直接放自己生成的图 | 图片可以直接发在对话里 | 需求小或没人用到 | F1b-13 |
| X-26 | 旁问（aside）、预约提示词、658 项设置全做成界面、命令行拦截终端命令 | 属于新功能，需求小 | 需求小或没人用到 | CA-09 CA-10 CA-11 CA-12 CA-13 |
| X-27 | 命令行和 Telegram 的提示不够清楚，取回后不更正 | 内容都在网页里，不丢 | 需求小或没人用到 | ADMADQ X46099 HR45WT Q4PEM6 B4AFJ0 X5JM09 G66FZG 5771YC 9ATFZ5 B72SSG |
| X-28 | 零散小功能：文件树搜未展开目录、托盘菜单、触屏终端搜索、排队区单条撤回、部分成功的编辑卡片等 | 有替代办法 | 需求小或没人用到 | N0RG3W DA0E1V 0A1ZRY P7NH6V 5VWK7T PCY9XN 00893G |
| X-29 | 用 Google 模型时界面工具参数过大；记忆模型刷新超时；归档项目不停记忆 | 少见，或已在页面写明 | 需求小或没人用到 | RCXKNS 9C92RM 2SSFNF |
| X-31 | 两轮交接的一瞬间停止按钮挪位 | 不会停错，窗口极短 | 极端情况 | NYA4CP CZJQFR |
| X-32 | 两台设备同时回答同一提问；线程在别处被删后这边还能写 | 一个人用很少遇到 | 极端情况 | J2-04 J2-05 |
| X-33 | 安全加固类，细节见来源线程或项目待办 | 按主人定的标准不做过严加固 | 过严的安全加固 | B3b-12 |
| X-34 | 只勾选没写字也问是否离开；提问倒计时重新计时；跳到助手旧消息被拉回底部；可能漏一次推送 | 不丢内容 | 需求小或没人用到 | SMY128 E7GX0S TAVA65 C81D1Z 9JXP0Q |
| X-35 | 主对话里几条排队消息文字相同时，撤回可能动到另一条的图 | 要文字完全相同且带图 | 极端情况 | ENWZV6 |
| X-36 | iPhone 刚打开 App 时页头位置短暂不对；查模型目录时多写一次盘 | 会自己恢复，影响小 | 需求小或没人用到 | MTDH90 8HB438 |
| X-37 | 测试与 CI 偶发失败、测试夹具和发布流程的小修 | 不影响使用；挡住合并时再修 | 只影响开发或测试 | FYQBNC HQTQJN 31K23C 3PNZ0C W5V1KB 2P0SJ0 J82SS1 MKR0K8 8QYF2T W036H6 67HF6W Z7J3V3 XKDNEB 5CRYEX 2WA05J 2YE851 J5TTD0 PDXF8S RDZ4FK XBX87E 02K1W4 6ZR6BS 87H9D4 1YCAKW NBPP70 GPH97F X7HV11 EYCBD8 NR6WSX DR1W24 W2VP6J 9S7SF1 X4EGCF VVG513 XGQ5PA RH66ET DG2X3H 9KQFQ2 VKVH6A 07SST0 MDV9RA VFND7A D9QQJD QMQFC5 MR1C9P ZGEHBG QR9ADQ 1MAZJK 9W52RJ N07GTD PX1T73 S09TFV 365PFV B334PS JV0S0V |

## 已修

| 序号 | 问题 | PR | 来源 | 说明 |
|---|---|---|---|---|
| D-01 | 读库失败被当成「未登录」，设备掉配对 | #388 | B1-01 |  |
| D-02 | 环境状态写库失败后永远停在中间状态 | #391 | B1-02 |  |
| D-03 | 跑完的线程一直显示「运行中」 | #392 | B1-03 |  |
| D-04 | 读库失败时模型请求报「不允许」 | #419 | B1-08 |  |
| D-05 | 重启后续投多条消息，第二条起被拒 | #380 | B2-09 |  |
| D-06 | 会话重写时对话前半段缺失 | #396、#401 | B2-11 |  |
| D-07 | 供应端中途退出，任务要等 6 分钟 | #423、#421 | B3-01 |  |
| D-08 | 闲置回收后环境恢复不了 | #393 | B3-03 |  |
| D-09 | 回收期间保存的内容丢失 | #394 | B3-04 |  |
| D-10 | 换环境期间保存的内容丢失 | #395、#403 | B3-08 |  |
| D-11 | 环境创建或启动失败时只给一段命令或英文 | #431、#443 | B3-10 F2-29 |  |
| D-12 | 供应端离线时一直「准备中」不说原因 | #443 | B3-12 |  |
| D-13 | 被 Git 忽略的文件和主仓库以外的内容随环境删除 | #405 | B3-16 B3b-01 |  |
| D-14 | 换配置与压力提醒 | #383 | B3-17 K3AAWZ |  |
| D-15 | 备份期间服务仍在写 | #400 | B3b-02 |  |
| D-16 | 恢复后模型看不到以前的图片 | #414 | B3b-03 |  |
| D-17 | 模型配置少写字段也显示保存成功 | #439 | J1-08 |  |
| D-18 | 准备期间或多端连发消息被拒 | #415 | J1-11 J2-03 7ZTSRM FQSA0S |  |
| D-19 | 流式输出停住不动 | #413 | J2-01 |  |
| D-20 | 环境死掉后提交的回答被吞掉 | #408 | J2-02 |  |
| D-21 | 环境没了静默换成空环境（含三种误判） | #443 | CA-01 CA-02 CA-03 CA-15 |  |
| D-22 | 环境丢失后模型不记得对话 | #448 | CA-04 |  |
| D-23 | 环境里改的全局设置被覆盖且不提示 | #442 | CA-07 |  |
| D-24 | 富块语法不显示 | #124 | MXAQZR |  |
| D-25 | omp 输出过大时整个退出 | #381、#390 | NKRDDQ | Core 那一半按钉住版本推断，未核 |
| D-26 | 受限主线停掉后不再启动 | #409 | 08R630 | 未核 |
| D-27 | 服务端用例贴近 10 分钟上限 | #454 | R9TS7W |  |
| D-28 | 换环境后旧的换配置卡片仍能批准 | #456 | YZX6P0 |  |
| D-29 | 关掉单个项目的记忆后仍外发 | #461 | X46G3M |  |
| D-30 | 发送后紧接着打的字丢失 | #475（修复中） | 74EN9V |  |
| D-31 | 同一个人连发几条乱序执行 | 连发乱序（修复中） | KNKEDS B1CJAF | 小办法在修；#463 草稿不再继续 |
| D-32 | 「上下文显示问题」 | 未查 PR | 6A71NQ | 主人说已经做过；待办已勾选 |

## 根因清单

| 根因 | 归类 | 展示分组 | 问题与根因（取自第一条来源） | 原始编号 |
|---|---|---|---|---|
| R-001 | 已修 | D-01 | 鉴权时读库失败被当成「令牌无效」回 401，客户端随即删除配对、停掉 agent | B1-01 |
| R-002 | 已修 | D-02 | 执行环境状态推进写库失败被丢弃，环境永久停在中间状态 | B1-02 |
| R-003 | 已修 | D-03 | 线程状态写库失败后不再补写，已跑完却一直显示「运行中」 | B1-03 |
| R-004 | 不修 | X-01 | 环境就绪事件遇到读库失败就整件丢弃，agent 不再启动 | B1-04 |
| R-005 | 不修 | X-01 | 线程已建成并开始执行，接口却回 500 | B1-05 |
| R-006 | 不修 | X-01 | 结算时读一次库失败，定时运行就永远「运行中」，后续运行全部被跳过 | B1-06 |
| R-007 | 不修 | X-01 | 助手侧把读库失败当成「线程或 Bot 不在」，永久丢弃回报和通知 | B1-07 |
| R-008 | 已修 | D-04 | 重建出口策略时读库慢或失败，模型请求得到 404「未知或不允许的路由」，agent 不会重试 | B1-08 |
| R-009 | 要修 | 2-01 | 数据库内部错误原文直接给用户看，还被标成「请求有误」 | B1-09 |
| R-010 | 不修 | X-01 | 桌面、SSH 终端、浏览器扩展连接时读库失败一次，就提示「登录已被吊销」 | B1-10 |
| R-011 | 不修 | X-01 | 读库失败时，存在的东西被说成「不存在」，部分后果不可恢复 | B1-11 |
| R-012 | 不修 | X-01 | 后台推进遇到一次读写库失败就停住，要等控制面重启 | B1-12 |
| R-013 | 不修 | X-02 | 绝大多数读查询排在唯一的写连接上，写一慢，所有读都跟着卡 | B1-13 |
| R-014 | 不修 | X-02 | 只读请求为了记「最近活跃」而等写锁 | B1-14 |
| R-015 | 不修 | X-02 | 资源采样同步写库，写慢时堵住这台环境的所有消息 | B1-15 |
| R-016 | 不修 | X-02 | 每次线程小变化都重查整份线程摘要，且持有线程锁 | B1-16 |
| R-017 | 要修 | W-03 | 回报和事项通知约 15 分钟投不出去就永久放弃 | B1-17 |
| R-018 | 要修 | 11-04 | 初始化后第一眼是「允许助手联网？」，选「暂不允许」后每次打开页面都再问 | J1-10 B1-18 |
| R-019 | 要修 | 5-12 | 控制面启动时读托管登录账号失败一次，这些供应商就整体消失，要打开设置页才恢复 | B1-19 |
| R-020 | 不修 | X-01 | 读盘失败被当成「文件或记录不存在」 | B1-20 |
| R-021 | 不修 | X-02 | 环境重连一次查库约 75 次，同一行读了 13 遍 | B1-21 |
| R-022 | 不修 | X-03 | 回合还在跑时另一条消息被拒，线程误报「空闲」并标未读 | B2-01 |
| R-023 | 要修 | 5-04 | 执行本地斜杠命令后，环境永远不会自动冻结 | B2-02 |
| R-024 | 要修 | 11-01 | 没配模型就发消息，线程一直“运行中”，停不下来，刷新后变空白 | J1-06 B2-03 |
| R-025 | 要修 | 5-03 | 环境停机、失败或删除后，没收到退出上报的线程不结算 | B2-04 |
| R-026 | 要修 | 5-03 | 环境被强杀后，半途中断的回合显示成「已完成」 | B2-05 |
| R-027 | 不修 | X-03 | 订阅线程时，旧快照会盖掉更新的状态 | B2-06 |
| R-028 | 要修 | 5-05 | 环境准备超过 2 分钟，带附件的消息就失败，纯文字却会继续等 | B2-07 |
| R-029 | 不修 | X-05 | 页面自动发的查询会占满队列，用户消息被拒 | B2-08 |
| R-030 | 已修 | D-05 | #380：重启后续投多条排队的普通消息，第二条起会被拒 | B2-09 |
| R-031 | 不修 | X-03 | 连接切换的瞬间发消息，得到英文「agent stream busy」 | B2-10 ZSC1KV |
| R-032 | 已修 | D-06 | 会话文件重写时读写库失败一次，对话前半段永久缺失 | B2-11 |
| R-033 | 不修 | X-03 | 断线期间完成的宿主工具结果被丢弃，助手要干等约 10 分钟 | B2-12 |
| R-034 | 要修 | 5-02 | 「共用当前 orb」分叉后，整段对话出现两遍，中间夹一段内部路径 | J1-12 B2-13 |
| R-035 | 要修 | 5-08 | 收到大应答后，后面一条小消息就会把连接断开，并再次请求 | B2-14 |
| R-036 | 要修 | 5-08 | 命令输出的执行轨迹被反复全量推送，占去大部分流量 | B2-15 F1b-06 |
| R-037 | 不修 | X-01 | 清未读时写库失败一次，未读标记就清不掉 | B2-16 |
| R-038 | 不修 | X-03 | 首次加载线程时并发请求会各建一份，输掉的那份丢掉已排入的工作 | B2-17 |
| R-039 | 不修 | X-02 | 一个线程卡住，会拖住所有环境的状态更新，或同一连接的其他操作 | B2-18 |
| R-040 | 不修 | X-02 | 核对回合结局时，每次读取整条对话 | B2-19 |
| R-041 | 不修 | X-21 | 回合结束帧若不带消息，失败会被记成「完成」 | B2-20 |
| R-042 | 不修 | X-03 | 崩溃后的「出错」和待续跑只记在内存，控制面一重启就变成空闲 | B2-21 5E3XYW |
| R-043 | 要修 | 3-07 | 每条消息最多 20 个附件，超出的直接不收 | F2-24 B2-22 |
| R-044 | 先不做 | N-03 | 回退、编辑重发、重新生成都不还原文件，界面也不说 | J1-14 B2-23 |
| R-045 | 不修 | X-01 | 换模型后写库失败一次，重启又回到旧模型 | B2-24 |
| R-046 | 不修 | X-21 | 关键路径缺测试，上面的问题因此没被发现 | B2-25 |
| R-047 | 不修 | X-21 | 回合状态散在多个字段和文件，每加一条路径就容易漏改 | B2-26 |
| R-048 | 已修 | D-07 | 供应端中途退出后，任务要等满 6 分钟才重派 | B3-01 |
| R-049 | 不修 | X-21 | 供应端每 15 秒续租，都记一条「provider 上线」 | B3-02 |
| R-050 | 已修 | D-08 | 环境被闲置回收后无法恢复，线程打不开；更换到其他供应端也必定失败 | B3-03 |
| R-051 | 已修 | D-09 | 环境闲置回收期间保存文件会返回成功，随后改动随环境一起删除 | B3-04 |
| R-052 | 要修 | 5-01 | 宿主重启或容器退出后，发消息要等约 3 分钟才执行，界面却显示「就绪」「空闲」 | B3-05 |
| R-053 | 不修 | X-05 | 环境标为失败后容器还在跑，停不掉，也不会自动冻结 | B3-06 |
| R-054 | 要修 | 8-01 | 删除失败后，环境和快照永久留在宿主机上，没人再清理 | B3-07 |
| R-055 | 已修 | D-10 | 更换环境期间保存文件会返回成功，切换后新环境里没有这些改动 | B3-08 |
| R-056 | 要修 | 8-01 | 供应端任务失败后立即连试三次，Docker 抖动几秒就让新线程直接报错 | B3-09 |
| R-057 | 已修 | D-11 | 环境创建失败时，线程顶部直接显示整条 Docker 命令，已有的中文原因没用上 | B3-10 F2-29 |
| R-058 | 要修 | 8-04 | 供应端同时只做 4 件事，几个分叉或快照就能把新建线程堵住 | B3-11 |
| R-059 | 已修 | D-12 | 供应端离线时新建线程，一直显示「准备中」，不说原因 | B3-12 |
| R-060 | 要修 | 8-05 | Firecracker 上，冻结的线程占满名额后，新线程和唤醒一律失败 | B3-13 |
| R-061 | 不修 | X-20 | 「连环境一起分叉」后 agent 起不来，点重试也没用 | J1-13 B3-14 |
| R-062 | 不修 | X-05 | 某台环境保存浏览器登录态很慢时，会拖住全部环境的巡检 | B3-15 |
| R-063 | 已修 | D-13 | 闲置回收会永久丢掉 `.env`、本地数据库等被 Git 忽略的文件；常用但没发消息的环境也照样回收 | B3-16 |
| R-064 | 已修 | D-14 | PR #383：换配置成功但记录写库失败时，环境一直用大规格，且不再自动恢复 | B3-17 |
| R-065 | 不修 | X-01 | 分叉续作时读库失败，会多建一台环境并丢掉「全自动」标记 | B3-18 |
| R-066 | 不修 | X-06 | 供应端重启超过 45 秒，已准备好的预热环境会被全部删掉重建 | B3-19 |
| R-067 | 不修 | X-02 | B1 的慢盘数字主要由测试方法造成；真正可改的是新建一台环境要写约 380 次盘 | B3-20 |
| R-068 | 不修 | X-07 | 不支持写时复制的磁盘上，较大的 Firecracker 环境无法分叉或更换 | B3-21 |
| R-069 | 要修 | 8-06 | 终端里的长任务会被冻结打断，冻结 24 小时后随停机丢失，没有提示 | B3-22 |
| R-070 | 不修 | X-06 | 项目没填仓库时，已开启的快照不起作用，每个新线程都重跑准备脚本 | B3-23 |
| R-071 | 不修 | X-21 | 真实供应端测试不在 CI 里跑，关键失败路径缺少测试 | B3-24 |
| R-072 | 已修 | D-13 | 闲置回收只备份主仓库，工作区其余内容和主目录随环境永久删除 | B3b-01 |
| R-073 | 已修 | D-15 | 备份期间受管服务仍在写，之后的内容丢失，验收照样通过 | B3b-02 |
| R-074 | 已修 | D-16 | 恢复后模型看不到之前发过的图片，没有提示 | B3b-03 |
| R-075 | 要修 | 8-07 | 环境没能释放时，用户不知道是哪台、为什么、怎么处理 | B3b-04 |
| R-076 | 要修 | 8-03 | 停机后看文件，工作区会整个「不存在」 | B3b-05 |
| R-077 | 不修 | X-08 | 开启 `orb_tls` 后，控制面久不重启，证书会过期，环境连不上 | B3b-06 |
| R-078 | 要修 | 8-07 | Docker 29 新装的机器上，环境磁盘占用一直是空的，算力页显示得像几乎没占用 | B3b-07 |
| R-079 | 不修 | X-08 | Box 回滚后再部署，会删掉刚才稳定运行的版本，留下坏版本 | B3b-08 |
| R-080 | 不修 | X-08 | Box 状态文件损坏后，应用全部「消失」，再部署一次会覆盖掉原记录 | B3b-09 |
| R-081 | 要修 | 8-02 | 镜像每天整体重建，保留的旧环境会让磁盘每天多一份约 10 GB 的旧镜像 | B3b-10 |
| R-082 | 要修 | 8-10 | 退回旧版时，旧程序会直接打开新版数据库；升级文档没有通用的备份和回退步骤 | B3b-11 |
| R-083 | 不修 | X-33 | 安全加固类，细节见来源线程或项目待办 | B3b-12 |
| R-084 | 要修 | 8-09 | Box 发布包限 512 MiB、解包 4 GiB，没有找到依据 | B3b-13 |
| R-085 | 要修 | 1-02 | 浅色主题下，徽标和提示条的彩色文字对比度不足 | U1-01 F3-23 |
| R-086 | 要修 | 1-03 | 浅色主题的键盘焦点环太淡 | U1-02 |
| R-087 | 要修 | 1-03 | 下拉框键盘聚焦时几乎看不出来 | U1-03 |
| R-088 | 要修 | 1-03 | 开关关闭态、复选框和单选框的边框几乎看不见 | U1-04 |
| R-089 | 要修 | 1-04 | 圆角漂移的源头是公共组件自己 | U1-05 |
| R-090 | 要修 | 1-08 | 界面字号档位过密，差半个像素的有 5 档 | U1-06 |
| R-091 | 不修 | X-21 | 看图、视频这类固定深色界面没有令牌 | U1-07 |
| R-092 | 不修 | X-21 | 层级和动效时长没有令牌 | U1-08 |
| R-093 | 要修 | 1-02 | 用透明度把文字压淡，绕过了对比度保证 | U1-09 |
| R-094 | 要修 | 1-01 | 按钮没有加载状态，多数操作点下去只是变灰 | U1-10 |
| R-095 | 要修 | 1-04 | 同一行的输入框和按钮差 2px | U1-11 |
| R-096 | 要修 | 1-05 | 触屏上按钮没有放大点击区 | U1-12 |
| R-097 | 要修 | 1-09 | 下拉菜单不支持方向键 | U1-13 |
| R-098 | 要修 | 1-09 | 标签页和分段选择各写各的，多数不能用方向键 | U1-14 |
| R-099 | 要修 | 1-09 | 三种菜单的选中勾、分组标题、危险项图标各不相同 | U1-15 |
| R-100 | 要修 | 2-05 | 复制失败时没有任何提示 | U1-16 |
| R-101 | 要修 | 1-06 | 禁用按钮的原因提示显示不出来 | U1-17 |
| R-102 | 要修 | 1-10 | 两套表单字段组件都没有「错误」的位置 | U1-18 |
| R-103 | 要修 | 1-12 | 分组面板和行组件被各页抄写 | U1-19 |
| R-104 | 要修 | 1-12 | 状态小标签至少有 5 套外观 | U1-20 |
| R-105 | 不修 | X-21 | 滑条、颜色选择没有公共组件 | U1-21 |
| R-106 | 要修 | 2-01 | 绝大多数失败提示只是一行原始报错 | U1-22 F3-17 |
| R-107 | 要修 | 2-02 | 页面加载失败后多数没有重试入口 | U1-23 |
| R-108 | 要修 | 2-03 | 加载状态没有统一写法，也没有骨架屏 | U1-24 |
| R-109 | 要修 | 2-06 | 空状态有近 70 种写法 | U1-25 |
| R-110 | 不修 | X-23 | 开启减少动效后，转圈静止成一段圆弧 | U1-26 |
| R-111 | 要修 | 2-09 | 61 个纯图标按钮没用 `IconButton` | U1-27 |
| R-112 | 不修 | X-21 | 7 处文本输入没用公共输入框 | U1-28 |
| R-113 | 要修 | 2-09 | 同一个意思用了不同图标 | U1-29 |
| R-114 | 要修 | 2-09 | 同一个图标表示不同意思 | U1-30 F3-33 |
| R-115 | 要修 | 2-09 | 图标尺寸有 12 档，相邻只差 1px | U1-31 |
| R-116 | 要修 | 2-07 | 在 Box 上开线程前多一次没有必要的确认 | U1-32 |
| R-117 | 要修 | 2-07 | 可以随时恢复的归档也弹确认，恢复动作本身还要确认 | U1-33 F3-39 |
| R-118 | 要修 | 2-04 | 删除 Box 应用的密钥没有确认，别处删密钥都有 | U1-34 |
| R-119 | 要修 | 2-08 | 确认有 4 种写法，标题措辞也不一 | U1-35 |
| R-120 | 不修 | X-21 | 两份设计文档有过时和互相矛盾的条文 | U1-36 |
| R-121 | 不修 | X-21 | 规范没有自动检查，靠人记 | U1-37 |
| R-122 | 要修 | 4-01 | 后台任务完成后，上一条完整答复会从对话里消失 | F1-01 |
| R-123 | 要修 | 4-02 | 助手正文里的 `<T>`、`<div>`、`<path>` 会被整个吞掉 | F1-02 |
| R-124 | 要修 | 4-03 | 回合一结束，生成的图片、录屏和截图就看不到了 | F1-03 |
| R-125 | 要修 | 4-06 | 自己的 Bot 和模型发的图片、流程图被降级成链接和代码 | F1-04 |
| R-126 | 要修 | 4-06 | 网页、搜索结果、GitHub 评论里的图片只给链接，要跳出去才能看 | F1-05 |
| R-127 | 要修 | 4-07 | SVG 图片一律显示“不支持的图片类型” | F1-06 |
| R-128 | 要修 | 4-07 | 图片加载失败只剩一个破图标，内联图片必定失败 | F1-07 |
| R-129 | 要修 | 4-04 | 重试成功后，前面每次失败的红框仍永久留在对话里 | F1-08 J2-09 J1-24 |
| R-130 | 要修 | 4-05 | 命令失败时，展开只看到开头 12 行，真正的错误在最后 | F1-09 |
| R-131 | 要修 | 4-05 | 展开大输出后卡片高达 9 万像素，收起按钮在最底下 | F1-10 |
| R-132 | 要修 | 4-08 | 长代码块写完的瞬间突然缩到 24 行，正在读的内容跳走 | F1-11 |
| R-133 | 要修 | 4-11 | 往上翻时更早的消息加载失败，没有任何提示 | F1-12 |
| R-134 | 要修 | N-05 | 线程里不能查找文字，浏览器的 Ctrl+F 也只能找到屏幕附近的内容 | F1-13 |
| R-135 | 不修 | X-22 | 读屏用户分不清工具成功还是失败，也听不到新消息 | F1-14 |
| R-136 | 不修 | X-24 | `debug`、`ida` 列表写着“还有 N 项”，却没有办法看 | F1-15 |
| R-137 | 要修 | 4-12 | 自己运行的命令（`!` 开头）只显示一行，多行命令看不全也不能复制 | F1-16 |
| R-138 | 不修 | X-24 | 不认识的消息和内容块直接消失，不留痕迹 | F1-17 |
| R-139 | 要修 | 4-02 | 一段话里既有公式又有价格时，“$5 和 $10”变成公式 | F1-18 |
| R-140 | 要修 | 4-09 | 引用的文件和发给助手的图片点不开，也看不到图 | F1-19 |
| R-141 | 要修 | 4-13 | “上下文已压缩”只给短摘要，看不到真正留下的内容 | F1-20 |
| R-142 | 要修 | 4-03 | 同样是图片，不同工具里大小差很多，长图缩成一条 | F1-21 |
| R-143 | 要修 | 10-04 | 子 agent 的记录读取失败时，整页写“还没有消息” | F1-22 |
| R-144 | 不修 | X-22 | `render_ui` 图表的数据读屏读不到 | F1-23 |
| R-145 | 要修 | 1-02 | 工具卡里有些正文用了装饰色，淡得看不清 | F1-24 |
| R-146 | 要修 | 10-09 | 手机上卡片里的网址和路径被截断，没有办法看全 | F1-25 |
| R-147 | 要修 | 10-01 | 右栏和子 agent 页的标题都写「task」，分不清谁是谁 | F1b-01 |
| R-148 | 要修 | 10-02 | 16 个子 agent 在跑，折叠行却写「后台 1 个在跑」 | F1b-02 |
| R-149 | 要修 | 10-03 | 子 agent 和主对话的调用编号相同时，主对话的卡片显示成子 agent 的结果 | F1b-03 |
| R-150 | 要修 | 10-06 | 用户自己按「中断」，正在跑的命令被记成「失败」 | F1b-04 |
| R-151 | 要修 | 10-07 | 回合下方写「耗时 56ms」，上方却写「已工作 7 秒」 | F1b-05 |
| R-152 | 要修 | 10-05 | 视图被拒绝时，用户看不到内容也看不到原因，agent 收到的提示还是错的 | F1b-07 |
| R-153 | 要修 | 10-08 | 图表画不出来时让用户刷新，数据也看不到 | F1b-08 |
| R-154 | 要修 | 10-08 | 图表超过 8 类时颜色重复，图例分不清 | F1b-09 |
| R-155 | 要修 | 4-10 | 长线程回退到很早的位置再继续，重新打开后上文是空的，点「加载更早」没反应 | F1b-10 |
| R-156 | 要修 | 10-09 | 手机上终端卡片的两字标签被压成竖排 | F1b-11 |
| R-157 | 要修 | 10-01 | 派出很多子 agent 时，每个都列两遍，卡片高 4600px | F1b-12 |
| R-158 | 不修 | X-25 | 视图里不能放自己生成的图片，图片打不开时也没有说明 | F1b-13 |
| R-159 | 要修 | 3-05 | 点「中断」后，排队的消息既不执行也不退回，一直挂着「排队中」 | F2-01 JHVHNX |
| R-160 | 要修 | 3-01 | 有排队消息时，在空输入框按一下回车，会直接打断正在进行的工作 | F2-02 |
| R-161 | 要修 | 3-02 | `!命令` 和 `$ 代码` 一发送就清空输入框，发送失败时原文丢失；带着的附件也被静默移除 | F2-03 |
| R-162 | 要修 | 6-01 | 设置了「Ctrl/⌘+Enter 发送」，首页按回车仍会直接新建线程 | F2-04 |
| R-163 | 要修 | 6-02 | 首页的执行位置、项目、模型选择，离开一下就全部重置，写好的文字却还在 | F2-05 |
| R-164 | 要修 | 3-03 | 附件上传途中切到别的线程，文件就丢了，「#1」占位还留着，发出去也没有提示 | F2-06 YV44PF |
| R-165 | 要修 | 3-07 | 附件上传失败只写「HTTP 500」，不能重试；多选超出上限时不说漏了哪几个 | F2-07 |
| R-166 | 要修 | 2-01 | 输入框下的红字：旧错误不消失，还会盖住新错误；首页断网时是英文 | F2-08 |
| R-167 | 要修 | 3-04 | 断线时点「中断」、删除或清空排队消息，点了没反应，重连后也没生效 | F2-09 |
| R-168 | 要修 | 1-01 | 发送较慢时，输入框和按钮毫无变化，看不出已经在发 | F2-10 |
| R-169 | 要修 | 3-03 3-08 | 误删附件后按撤销，「#1」占位回来了，文件却没回来，照样能发出去 | J1-22 F2-11 |
| R-170 | 要修 | 6-03 | 首页输入框固定 4 行，写长一点就看不到开头，也没有「放大编辑」和图片标注 | F2-12 |
| R-171 | 要修 | 7-01 | agent 提问时直接在输入框打字回答，提问会被标成红色「1 步失败／已取消」 | F2-13 |
| R-172 | 要修 | 6-06 | 右栏关掉后，刷新又自动打开；1200 宽的窗口里对话只剩 460px | F2-14 |
| R-173 | 要修 | 6-07 | 线程「更多操作」有 20 项平铺，只露出前 10 项，分叉、导出、删除要滚动才看得到 | F2-15 |
| R-174 | 要修 | N-04 | 输入框下排着 7 个没有文字的图标，有的连提示都是英文内部叫法 | F2-16 |
| R-175 | 要修 | 1-09 | 首页的执行位置、项目弹层不能用方向键，读屏听不出选中了哪项，位置也离按钮很远 | F2-17 |
| R-176 | 要修 | 6-04 | 手机首页看不到用的是哪个模型、跑在哪台机器，只有两个圆形图标 | F2-18 |
| R-177 | 要修 | 2-10 | 手机上通知横幅盖住线程页头 6 秒，标题和视图按钮点不到 | F2-19 |
| R-178 | 要修 | 3-11 | 附件卡的删除按钮盖住文件名，粘贴占位的图标压住前一个字 | F2-20 |
| R-179 | 要修 | 3-11 | 把多行内容换成更长的单段后，输入框不缩回去 | F2-21 |
| R-180 | 不修 | X-23 | 草稿到几千字时，低性能设备上打字开始发涩 | F2-22 |
| R-181 | 要修 | 1-05 | 排队条在手机上难点，拖动排序没有键盘和读屏的替代方式 | F2-23 |
| R-182 | 要修 | 3-12 | 常用语限 120 字、50 条，而且只有前 4 条能在输入框看到 | F2-25 |
| R-183 | 要修 | 3-12 | 选区快捷动作最多 12 个 | F2-26 |
| R-184 | 不修 | X-23 | 输入以 `!`、`$`、`?`、`->` 开头时不提示会怎样处理；首页又完全不认这些前缀 | F2-27 |
| R-185 | 要修 | 8-10 | 文档写着“首页新建输入框不同步”，实际早已同步 | F2-28 |
| R-186 | 先不做 | N-01 | 用 API Key 或兼容接口接模型，只能手写 `models.yml` | F3-01 |
| R-187 | 要修 | 9-02 | 「日上限」「月上限」不限制任何东西，设了以后默认连提醒也没有 | F3-02 AYY2XP |
| R-188 | 要修 | 9-03 | 「全局助手」页的设置对所有 Bot 生效，页面没有说 | F3-03 |
| R-189 | 要修 | N-06 | 专职 Bot 不能单独选模型 | F3-04 |
| R-190 | 要修 | N-02 | 同一个全局助手有两个设置页 | F3-05 |
| R-191 | 要修 | N-02 | 「助手与 Agent」一组 14 项，混了四类东西 | F3-06 |
| R-192 | 要修 | N-02 | 让 Bot 登录网站：入口分在三处，建完登录态没有下一步 | F3-07 |
| R-193 | 先不做 | N-01 | MCP 页不能添加服务器，只能手写 `mcp.json` | F3-08 |
| R-194 | 要修 | 9-09 | 进入靠后的分区时，左侧导航不会滚到当前项 | F3-09 |
| R-195 | 要修 | 9-06 | 设置搜索漏掉大量内容，也不支持键盘直达 | F3-10 |
| R-196 | 要修 | 9-06 | 命令面板搜不到具体设置，两处搜索都搜不到项目设置 | F3-11 |
| R-197 | 要修 | N-02 | 全局密钥和项目密钥互不指引，名称和操作方式也不同 | F3-12 |
| R-198 | 要修 | 9-07 | GitHub 审计表的「操作」列只有 20–30px 宽，页面被撑到 12832px 高 | F3-13 |
| R-199 | 要修 | 9-10 | 手机上记忆页的模型选择框超出屏幕 | F3-14 |
| R-200 | 要修 | 9-01 | 6 个多字段弹窗按 Esc 会直接丢掉已填内容 | F3-15 4V0VQQ NF1YKV |
| R-201 | 要修 | N-02 | 保存方式有四种，同一页里也混着用，而且多数没有「已保存」反馈 | F3-16 |
| R-202 | 要修 | 2-02 | 读取失败时，自动化页同时说「还没有定时任务」「还没有操作记录」 | F3-18 |
| R-203 | 要修 | 11-09 | 新实例第一次配模型就提示「2 个会话需重启」，说明还对不上 | F3-19 |
| R-204 | 要修 | N-02 | 设置、运行记录和数据管理堆在同一页，单页最长近 6000px | F3-20 |
| R-205 | 先不做 | N-07 | 没有免打扰时段；浏览器和手机推送不能选「什么事才通知我」 | F3-21 |
| R-206 | 先不做 | N-01 | 几项界面已经提到的配置，只能改文件 | F3-22 |
| R-207 | 要修 | 1-07 | 字段说明被截断，触屏上没有办法看全 | F3-24 |
| R-208 | 要修 | 9-08 | 「控制面」页把 0 用成七种意思 | F3-25 |
| R-209 | 要修 | N-02 | 项目设置和全局设置是两套界面语言 | F3-26 |
| R-210 | 要修 | N-02 | 记忆没配置时，整页 3120px 几乎都是用不了的内容 | F3-27 |
| R-211 | 要修 | 11-10 | 记忆的输出语言写死为简体中文 | F3-28 |
| R-212 | 要修 | 1-10 | 预算弹窗里预警线填错，保存变灰但不说原因 | F3-29 |
| R-213 | 要修 | 9-11 | 文案里还在用旧的设置名称 | F3-30 |
| R-214 | 要修 | 9-10 | 手机和窄屏上的三处小裁切与返回问题 | F3-31 |
| R-215 | 要修 | 1-11 | 输入框的固定宽度不起作用 | F3-32 |
| R-216 | 要修 | 9-11 | 「新增」这个动作有五种叫法 | F3-34 |
| R-217 | 要修 | 9-11 | 「配置文件」页的生效范围写错 | F3-35 |
| R-218 | 要修 | 9-11 | 「供应商」和「Provider」指两种东西 | F3-36 |
| R-219 | 要修 | 9-09 | 切换分区后标签页标题不变，后退会丢失滚动位置 | F3-37 |
| R-220 | 要修 | 11-08 | 1Password 登录失败后，Secret Key 和主密码要全部重填 | F3-38 |
| R-221 | 要修 | 9-12 | 同一条警告重复或常驻 | F3-40 |
| R-222 | 要修 | 11-03 | 密码、验证码、恢复码、初始化链接被拒，都显示「登录已失效，请重新登录」 | J1-01 |
| R-223 | 要修 | 11-07 | 还没初始化时，网页不说明该去哪里 | J1-02 |
| R-224 | 要修 | 11-05 | 恢复码页一刷新就永久看不到，还掉进“重新注册”页 | J1-03 |
| R-225 | 要修 | 11-03 | 取消 Passkey 后显示一段英文技术说明 | J1-04 |
| R-226 | 要修 | 11-10 | 英文用户登录前是英文，登录后整站变中文 | J1-05 |
| R-227 | 要修 | 11-02 | 首次进入首页，没有任何“先接算力、再接模型”的引导 | J1-07 |
| R-228 | 已修 | D-17 | `models.yml` 少写一个字段也显示保存成功，模型却不出现，不说原因 | J1-08 |
| R-229 | 要修 | 11-07 | 新建 provider 后只给一串令牌，不说怎么启动 | J1-09 |
| R-230 | 已修 | D-18 | 环境还在准备时再发消息，第一轮一开始就全部报错退回 | J1-11 J2-03 7ZTSRM FQSA0S |
| R-231 | 要修 | 7-01 | 提问卡上的「取消」会结束整轮，界面没有说明 | J1-15 |
| R-232 | 要修 | 6-09 | 「改动」面板常常看不到真正的改动 | J1-16 |
| R-233 | 要修 | 7-04 | 标题没生成时，所有线程都叫「未命名线程」，侧栏、收件箱、通知里分不清 | J1-17 |
| R-234 | 要修 | 7-03 | 归档后没有任何反馈，也没有撤销，正在跑的线程会直接从侧栏消失 | J1-18 |
| R-235 | 要修 | 6-08 | “排队到这轮结束后再发”没有可见入口 | J1-19 |
| R-236 | 要修 | 7-05 | 同一侧栏有四个不同的待办数字；出错的线程不写原因 | J1-20 |
| R-237 | 要修 | 7-08 | 重新生成后看不出有旧回答，只能去「会话树」里找 | J1-21 |
| R-238 | 要修 | 7-06 | 在已归档的线程里继续发消息，线程仍留在归档里 | J1-23 |
| R-239 | 要修 | 7-08 | 误点中断后没有「继续」 | J1-25 |
| R-240 | 要修 | 6-07 | 几处小文案和显示问题 | J1-26 |
| R-241 | 要修 | 3-03 | 附件加入失败后仍能直接发送，消息会悄悄丢下这个文件 | J1-27 |
| R-242 | 已修 | D-19 | 流式输出时正文停住不动，直到这段输出结束才一次补全 | J2-01 |
| R-243 | 已修 | D-20 | 环境突然死掉后提交的回答被吞掉，页面却显示已受理 | J2-02 |
| R-244 | 不修 | X-32 | 两端同时回答提问，没被采用的一方得不到任何说明 | J2-04 |
| R-245 | 不修 | X-32 | 线程在别处被删除后，这一端仍像能用，还写「agent 已退出，等待重启…」 | J2-05 |
| R-246 | 要修 | 3-09 | 断网时发的消息和回答，恢复后要逐个手动重发 | J2-06 |
| R-247 | 要修 | 8-08 | 控制面每次正常停止都要等 10 秒，每次升级都多断一段时间 | J2-07 |
| R-248 | 要修 | 11-06 | 登录过期时正在打字会被直接踢到登录页，没有说明；其他标签页也不会自动回来 | J2-08 |
| R-249 | 要修 | 5-09 | 界面写「重试 1/10」，实际已请求十几次；最多会发 66 次，前 25 秒没有任何提示 | J2-10 |
| R-250 | 不修 | X-04 | 排队消息明明还没轮到，却被说成「无法确认有没有送达」，要逐条手动处理 | J2-11 |
| R-251 | 要修 | 5-09 | 模型一直不回应时，15 分钟内页面没有任何说明，之后还会再等一轮 | J2-12 |
| R-252 | 要修 | 2-01 | 控制面磁盘写满时，只说「内部错误」或英文原文，事先也没有预警 | J2-13 |
| R-253 | 不修 | X-01 | 写库失败一次，「已完成」通知就永久丢失 | J2-14 |
| R-254 | 要修 | 5-01 | 环境在准备途中死掉，要等满 2 分钟，再看英文原因并手动重试 | J2-15 |
| R-255 | 不修 | X-20 | 进程型供应端上，真实 Core 无法恢复已回收的环境，这条路径因此没有端到端验证 | J2-16 |
| R-256 | 已修 | D-21 | 环境没了，静默换成空环境（实测） | CA-01 |
| R-257 | 已修 | D-21 | `dead` 容器里还能取的文件被删（Docker 实测，Firecracker 代码） | CA-02 |
| R-258 | 已修 | D-21 | Docker 数据目录不对，也当成丢失（实测） | CA-03 |
| R-259 | 已修 | D-22 | 丢失后不写回对话，不重新克隆，不跑 setup（实测） | CA-04 |
| R-260 | 要修 | W-01 | 没推送的代码没有副本（实测） | CA-05 |
| R-261 | 要修 | W-01 | `local://`、大输出、旁问记录没有副本（前两项实测，旁问代码） | CA-06 6AVTA0 |
| R-262 | 已修 | D-23 | 环境里改的全局设置被覆盖，新建的技能到不了别的环境（实测） | CA-07 |
| R-263 | 不修 | X-16 | 安全加固类，细节见来源线程或项目待办 | CA-08 |
| R-264 | 不修 | X-26 | aside 没适配（实测） | CA-09 |
| R-265 | 不修 | X-26 | 命令行把终端专用命令当普通文字（2 条实测，其余代码） | CA-10 |
| R-266 | 不修 | X-26 | 预约提示词没适配，冻结时不触发（触发实测，冻结代码） | CA-11 |
| R-267 | 不修 | X-26 | /todo 改完，页面清单不马上刷新 | CA-12 |
| R-268 | 不修 | X-26 | 658 项设置大多只能手写配置 | CA-13 |
| R-269 | 不修 | X-21 | Core 新增能力没有信号 | CA-14 |
| R-270 | 已修 | D-21 | Docker 停着时约 0.1 秒就标失败 | CA-15 |
| R-271 | 要修 | W-02 | #420 首轮 1：技能开启的新回合被当成旧回合 | CO-01 |
| R-272 | 要修 | W-02 | #420 首轮 2：没执行的同文消息占用后一次的记录 | CO-02 |
| R-273 | 要修 | W-02 | #420 首轮 3：读库失败被当成回合中断 | CO-03 |
| R-274 | 要修 | W-02 | #425 首轮 1：停机超过 12 小时漏投 | CO-04 |
| R-275 | 要修 | W-02 | #425 首轮 2：结算失败堵住后续消息 | CO-05 |
| R-276 | 要修 | W-02 | #425 首轮 3：删除发件方后已受理的答复消失 | CO-06 CO-13 |
| R-277 | 要修 | W-02 | #425 首轮 4：归档与投递同时发生 | CO-07 |
| R-278 | 要修 | W-02 | #420 复核 1：清空一个队列时误标另一个队列没执行 | CO-08 |
| R-279 | 要修 | W-02 | #420 复核 2：回报刚入队就销登记，重启会漏 | CO-09 |
| R-280 | 要修 | W-02 | #420 复核 3：无法确认的投递被当成没送达 | CO-10 |
| R-281 | 要修 | W-02 | #425 复核 1：续投被拒后去重键没清，后续卡住 | CO-11 |
| R-282 | 要修 | W-02 | #425 复核 2：重启后「没执行」不再重试 | CO-12 |
| R-283 | 已修 | D-14 | 压力提醒、Agent申请换配置 | K3AAWZ |
| R-284 | 不修 | X-15 | 桌面多屏同时启动 Chromium 时 devtoolsPortArg 释放后的临时端口可能被另一块屏选中，导致其中一块启动失败（cubic… | P3PAXN |
| R-285 | 不修 | X-15 | 出口代理「测试」得到新出口 IP 后 resendProxyUsers 逐个同步下发，某个 orb 不可达时可拖慢测试请求最多 10 秒；比… | PWMG2M |
| R-286 | 不修 | X-37 | PR#16 小尾巴：features.md 的「不出警告条」限定为有 user namespace 的 orb（无沙箱仍会传 --no-sa… | FYQBNC |
| R-287 | 不修 | X-37 | CI ios-sim (push) 推送探针不稳定：新建模拟器上系统通知授权框偶尔不出现，P1 钩子/challenge 判失败（PR #2… | HQTQJN 31K23C |
| R-288 | 不修 | X-17 | 安全加固类，细节见来源线程或项目待办 | 6390YB 8JRPMQ |
| R-289 | 不修 | X-37 | iOS 模拟器端到端（ios-sim e2e）偶发失败：2026-12-15 在 PR #83（HeaderE2ETests h-menu「… | 3PNZ0C |
| R-290 | 不修 | X-15 | 排查 orbd 桌面浏览器正常关闭路径：internal/orbdrt 的 stopBrowserLocked 经 Browser.clos… | DKMSB5 |
| R-291 | 不修 | X-37 | internal/threads TestSwapRollback/ok 偶发失败（swap_test.go:591 期望 done 实际 … | W5V1KB |
| R-292 | 不修 | X-37 | internal/orbs TestPoolSetupFailureBackoff 偶发失败（pool_test.go:412 期望 1 项… | 2P0SJ0 |
| R-293 | 不修 | X-37 | internal/orbdrt TestPortalStream 偶发空指针（CI run 49559957981，services_tes… | J82SS1 |
| R-294 | 不修 | X-37 | internal/threads TestBlobRefetchesFromReferencingWorkerOrb 偶发失败（blob_t… | MKR0K8 |
| R-295 | 不修 | X-37 | 截图脚本 shots:all 在 main（e043a168）上有 7 组界面稳定失败：home-executor-boxes、deskto… | 8QYF2T |
| R-296 | 已修 | D-24 | Core 在 rpc-ui 模式下向模型宣传 :::note/:::tabs/:::steps 等块语法（oryn-core system-… | MXAQZR |
| R-297 | 不修 | X-29 | MOSAIC 项目的 project-decisions 心智模型刷新在 mental_model_retraction_ops 阶段单次调… | 9C92RM |
| R-298 | 要修 | 8-10 | 文档漂移：stay_silent 已在 M41 删除，docs/deploy.md:650、internal/coord/userdocs/… | ZZDYZV |
| R-299 | 不修 | X-37 | web/src-tauri/ci/x86sim.sh 的 X86SIM_DEVICE 缺省值 iphone18pm 截图会报 fb2png:… | W036H6 |
| R-300 | 不修 | X-34 | 全局助手主线消息 internal/coord/tell.go:221 仍按原始 Focused 标已看并抑制推送，窗口挂着但人已离开时可能… | 9JXP0Q |
| R-301 | 不修 | X-37 | cmd/oryn/orb_service_test.go 的 TestOrbServiceStartOutcomes 未隔离 ORYN_TH… | 67HF6W |
| R-302 | 不修 | X-28 | 文件树过滤框（T14）目前只在已加载（展开过）的目录里按文件名匹配；可考虑接 orb 端的文件名搜索，过滤时也能找到未展开目录里的文件 | N0RG3W |
| R-303 | 不修 | X-28 | T10 托盘菜单接入「下一个等我的线程」：web/src/lib/host.ts 目前没有网页可用的托盘菜单接口（只有 iOS 原生页头菜单… | DA0E1V |
| R-304 | 不修 | X-37 | 核对 TestDesktopDevtoolsPortTakenNoCookieRestore 的隔离环境兼容性：main 3a4069e2 … | Z7J3V3 |
| R-305 | 要修 | 10-09 | toolRender.meta.exit 的 zh-CN 文案仍是「exit {{code}}」（bash、terminal 等卡片共用），… | 4JTQF2 |
| R-306 | 不修 | X-37 | PR #194 首轮 go-test (core) 的 internal/orbs/prebuild_test.go:423 TestPre… | XKDNEB |
| R-307 | 不修 | X-28 | T02 本轮改动回看：子代理页（SubagentPage）的转录没挂 runChangesSlot，子代理回合没有改动芯片；回合脚注的完整「… | P7NH6V |
| R-308 | 不修 | X-15 | T03 引用边界：web/src/lib/run-changes.ts 的 toolPatchModel 用 rows.some(NUMBE… | 4JY29T |
| R-309 | 不修 | X-28 | 终端回滚搜索（T25，PR #206）只能用快捷键 Mod+F 呼出：纯触屏设备没有入口（触屏长按留给 xterm、命令面板打开时终端失焦，… | 0A1ZRY |
| R-310 | 不修 | X-28 | 编辑卡片（web/src/tool-render/tools/edit.tsx 的 Result / FileSection）：Core 的… | 5VWK7T |
| R-311 | 不修 | X-37 | internal/orbdrt/gh_test.go TestSetupGhConfig 在已有 GH_CONFIG_DIR 的 orb 中… | 5CRYEX J5TTD0 |
| R-312 | 不修 | X-34 | UiRequestCard 的提问倒计时（useCountdown）从卡片挂载时起算：切走线程再回来会重新从满时长倒数，可能比 Core 实… | TAVA65 |
| R-313 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | F9YR79 |
| R-314 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | 84QN33 |
| R-315 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | CDTZPA |
| R-316 | 不修 | X-37 | 偶发测试失败：internal/orbs/projsnap_test.go:451 TestProjectSnapshotImageMiss… | 2WA05J |
| R-317 | 要修 | 1-08 | ArchivePreview.tsx 与 GlyphPicker.tsx 的虚拟列表行高是写死的像素（ROW_PX / ROW），没有乘 t… | 6KSAWT |
| R-318 | 不修 | X-37 | 偶发 CI 失败：android-smoke 第 3 步 host_share_sheet 后「15 秒内前台不是 Oryn（最后是 Cho… | 2YE851 |
| R-319 | 要修 | 8-10 | 文档站 OrynDocSite 的 Space 页（guide/automation/spaces）需更新并重新生成 internal/co… | DAHHSW |
| R-320 | 要修 | 5-10 | 工作线程（orb / runner）的 load_tools 同样受 Core 19.7 起推迟声明工具的影响：提示缓存仍热时加载 arti… | EFBXGD |
| R-321 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | MD9YAH |
| R-322 | 不修 | X-29 | 全局助手选用 Google 系模型并加载 views 组后，render_ui 参数仍会被 Core 展开到 500 KB 以上且每个请求都… | RCXKNS |
| R-323 | 要修 | 5-09 | Core 的一次性小请求（title / task-label）在提供商持续返回 503 时没有冷却：每生成一个标签都先对同一模型试满 3 … | F811GQ |
| R-324 | 不修 | X-37 | CI 的 go-windows-test 偶发卡住：2026-12-22 PR #292 的 run 51032916679 停在 go t… | PDXF8S |
| R-325 | 不修 | X-37 | web 的 tsc --noEmit 内存占用已接近 Node 默认约 4GB 堆上限：main 15f17fe3 实测 3.6~3.8GB… | RDZ4FK |
| R-326 | 要修 | 7-07 | 迟到的结果把人带走（ptd_01MAEH2Q2W9EC4QG3C9KJC87FT 的补充位置，2026-12-22 终审在 dev:mock… | 473Z6P |
| R-327 | 要修 | 6-05 | 线程页头标题被挤没：1440 宽、文字大小选「大」、右栏开在「文件」时标题只剩约 10px；1280 宽默认字号下为 0px（2026-12… | 44PK8S |
| R-328 | 要修 | 1-02 | 无障碍小问题（2026-12-22 终审脚本实测）：文字提问卡 UiRequestCard 的输入框没有占位文字时没有可读名称；文件预览的「… | N85N3M |
| R-329 | 要修 | 9-05 | 手机 App（移动壳）里点通知或深链接时直接换页（AppShell.tsx 的 useHostOpen 对 host.mobile 跳过确认… | AKD3G3 |
| R-330 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | D8DC4W |
| R-331 | 不修 | X-37 | internal/server 的真实 omp 用例夹具 newStopRig（e2e_stopturn_real_test.go）在高负载… | XBX87E |
| R-332 | 要修 | 9-05 | 设置里失焦才保存的输入框（如后台研究每日上限 ResearchCard、关联仓库行 LinkedTab、Bot 回顾时间 BotRecapC… | EV38VN |
| R-333 | 不修 | X-37 | artifact-probe（probe:web-csp）偶发失败，main 也中：「触屏 文件预览：图片解码、Office…」在 main… | 02K1W4 |
| R-334 | 不修 | X-15 | 快捷键：把 Ctrl+F 给别的动作后，终端聚焦时两个动作都不执行（跨作用域也让位，web/src/lib/actions.ts:361）。… | XQ02GB |
| R-335 | 要修 | 6-10 | 手机导航与触控（2026-12-23 发版前复审，真实控制面实测）：在「完整对比」或「文件」面板按浏览器后退会离开线程而不是关面板；经侧栏换… | 3F6R8T |
| R-336 | 不修 | X-15 | 完整载入的文件跳到超过末行的行号时，静默选中末行、没有提示（CodeEditor.tsx 跳行处的 Math.min）。2026-12-23… | C8M74R |
| R-337 | 要修 | 9-05 | Bot 名字失焦即存，离开确认却说「离开后会丢失」，选离开后其实已保存；点链接离开后保存失败又没有提示（IdentitySettings.t… | EJ54VS |
| R-338 | 要修 | 2-10 | 手机上「视图」等菜单开着时关掉通知横幅，菜单会一起关（横幅的点击算作点菜单外面，NotificationToasts.tsx）。2026-1… | 702EWF |
| R-339 | 不修 | X-35 | 主会话排队消息的撤回改用稳定 id：现在按正文与图片数配对 get_queue 里的条目（internal/threads/withheld… | ENWZV6 |
| R-340 | 不修 | X-37 | artifact-probe（probe:web-csp）偶发失败：「打码：确认框开着时另一台又遮了一处，旧确认与重放都不生效」报「草稿没有… | 6ZR6BS |
| R-341 | 不修 | X-15 | macOS runner：orbd 被强杀或崩溃后，旧 omp 可能与新 omp 短时间同时写同一个会话文件。触发条件：旧 omp 收尾完之… | CSXCQA |
| R-342 | 不修 | X-37 | web 用例满载时偶发失败：web/src/pages/SettingsPage.test.tsx「设置 → agent 配置 > 用同一个… | 87H9D4 |
| R-343 | 要修 | 3-10 | 「回到这里编辑」放回带图的消息时，正文里原来的 [Image #1] 这类占位原样留成普通文字，末尾又另加一套新的图片占位，发出去的编号和图… | XYWPX8 |
| R-344 | 不修 | X-37 | TestSwapTransferStoppedSource 偶发失败，可能是真实竞态：停着的来源 orb 搬迁时，维护唤醒本不该在来源上拉起… | 1YCAKW |
| R-345 | 不修 | X-37 | internal/orbdrt TestDockerdReadyShutdown 偶发失败：断言都过，收尾报 TempDir RemoveA… | NBPP70 |
| R-346 | 不修 | X-09 | 同一个全新 HOME 里几个 omp 同时首次启动，可能互相锁住 agent.db 而退出。实测 2026-12-23，真实 omp 19.… | AFGTZ6 ACVVZ9 1YH54K N5ZNKH |
| R-347 | 不修 | X-15 | Core（上游问题，oryn-core packages/coding-agent/src/exec/direnv.ts 的 loadSta… | 6S2276 |
| R-348 | 要修 | 3-05 | 停止后的界面说明：消息已经进了主对话、模型还没开口就点停止时，界面只在消息下面显示「已中断」，没有说明这条会在下一轮被模型读到。/btw 旁… | VXE94H |
| R-349 | 已修 | D-32 | 上下文显示问题 | 6A71NQ |
| R-350 | 不修 | X-34 | 项目设置里只勾选、不写字（不可信凭据那张卡）时，刷新也会问「有没保存的内容」，与「只勾选不问」的约定不符（UntrustedCredenti… | SMY128 |
| R-351 | 不修 | X-34 | 已停在某条 Space 聊天 / 助手对话页时，从命令面板的对话内容结果点同一对话里较近（已加载）的消息：先定位到，随后又被拉回最底部（疑似… | C81D1Z |
| R-352 | 不修 | X-10 | artifact 评论：新评论已写进服务端但应答丢失时，评论框仍当作没发出，重发会多出一条相同的评论。步骤：写评论 → 提交时让服务端收下、… | ZC7VC6 |
| R-353 | 不修 | X-10 | 房间发言、artifact 评论回复、添加待办、Space 笔记：提交在途时离开（换页、关面板），成功后留在组件外的草稿不清，回来看到已经发… | 8ZK8XX |
| R-354 | 要修 | 3-03 | Bot、Space 输入框：加图后刷新，附件条显示「只在另一台设备上」，图发不出去，只能移除重加。步骤：Bot 或 Space 对话里加一张… | V9D4RT |
| R-355 | 不修 | X-10 | 提问的回答已被服务端收下、但应答丢失时，刷新后卡片仍说「没有提交」。步骤：提交回答，让服务端收下但应答不回来 → 刷新，看 AskSendS… | WEMTCM |
| R-356 | 不修 | X-11 | 几个弹窗在等保存应答时又改了内容，成功后仍会直接关掉、丢掉后改的：McpAccessDialog.tsx、BoxDialogs.tsx（改名… | B57H08 |
| R-357 | 不修 | X-11 | 弹窗仍渲染在列表项 / 面板里，数据变化或换面板标签时写到一半会丢：FollowUpsDialog 的 TopicEditor（话题在别处被… | D9B01T |
| R-358 | 不修 | X-11 | 编辑项目待办时保存失败（断网、502），刚改的文字随乐观更新一起回滚，编辑框已经关掉，找不回来。步骤：项目待办 → 编辑一条 → 改文字 →… | NJ3BK0 |
| R-359 | 已修 | D-26 | 受限主线停掉后可能不再启动（未查实），以及迟到收件的完整处理，都留到下一版。 一、现象：PR #373 的 CI 上 TestRestric… | 08R630 |
| R-360 | 不修 | X-37 | desktop 工作流 macos-x64 打包 dmg 偶发失败：hdiutil: create failed - Resource bu… | GPH97F |
| R-361 | 不修 | X-37 | oryn-core 测试 packages/coding-agent/test/tools/browser-upload-contents.… | X7HV11 |
| R-362 | 不修 | X-13 | runner 离线很久后才接上时，离线期间排着的消息会照常执行：时限（1 小时，超过就还给主人）目前只在控制面重启时判断（internal/… | DS2ZR1 |
| R-363 | 不修 | X-28 | 排队区：消息还在控制面里等 orb 启动、没交给 agent 时，界面上没有单条撤回按钮（queue_remove 只认 agent 排队区… | PCY9XN |
| R-364 | 已修 | D-25 | omp 的 RPC 输出未送达超过 128 MiB 时主动退出（退出码 1），回合与全部子 agent 中断；线上线程 T-01a29e02… | NKRDDQ |
| R-365 | 不修 | X-10 | 删除定时后约 7 秒内在同一弹窗续写再保存，会返回 409 并提示「被另一台设备或 agent 改过」，没有新建；等删除按钮消失后再存正常。… | 5EHN5D |
| R-366 | 不修 | X-10 | Space 提问应答丢失后原样再交：只收下一份，但返回 409 并提示没能确认有没有收下；提交没带幂等键（web/src/api/owner… | 550BAC |
| R-367 | 不修 | X-15 | 一个输入框的冲突副本超过 20 份时，会删掉最旧的一份，界面上没有任何提示。2026-12-23 真实控制面，桌面、触屏各 1 次。 | M84YX8 |
| R-368 | 不修 | X-15 | artifact / 画布选择模式：页面不经父页、自己整页刷新时，从画出来到 load 之间的点击仍会触发页面自己的按钮。父页发起的刷新（新… | G6N2M9 |
| R-369 | 要修 | 8-10 | 文档站 OrynDocSite 的隐私政策（docs/privacy 中英文）与 admin/components/hindsight、gu… | ZT9AZM |
| R-370 | 要修 | 9-04 | 两处设置会把别处刚改的值写回旧的（留到下一版，已修好在远端分支 tern/settings-partial-save，未开 PR）：设置 →… | 659GH6 |
| R-371 | 不修 | X-11 | artifact 直接编辑：没存上的改动点「填到当前元素」，会盖掉该元素已存的字，没有提示；版本历史能找回。复审两端各 3/3。位置：web… | 1KWBVA |
| R-372 | 要修 | N-08 | 提问回答框支持像输入坞一样插入密钥（下一版；主人提出的方向）。要点：1）三种回答框都不是输入坞组件：单条用 TextInput / Text… | 69ETQ1 |
| R-373 | 不修 | X-37 | 偶发测试失败：internal/realtime TestOversizedSnapshotDelivered「websocket clos… | EYCBD8 |
| R-374 | 不修 | X-28 | 子 agent 页「已发出，还没读到」的插话只写「N 个附件」，没有文件名和缩略图（web 的 subagent-steers 列表）。连发… | 00893G |
| R-375 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | YJNP8Q |
| R-376 | 不修 | X-03 | 主线收件在「agent 已接受、应答还没落库」时重启控制面，同一批会再投一次（internal/coord/main.go 的 inboxA… | GMM8GW |
| R-377 | 不修 | X-37 | internal/coord TestCoordinatorPipeline 偶发失败（coord_test.go:880「回报只投递一次」… | NR6WSX |
| R-378 | 不修 | X-34 | 提问卡只勾了选项、没写字时，刷新页面仍会弹出离开确认；PR #387 的说明写的是不问。web/src/state/ask-drafts.t… | E7GX0S |
| R-379 | 不修 | X-15 | 手机上草稿一直保存失败时，底部提示条「草稿还没送到服务端…」盖住「账户与设备」页最下面的「退出登录」按钮，脚本试过关提示仍点不到（390×8… | QYPZ68 |
| R-380 | 不修 | X-37 | internal/coord TestRecapDeliveredAsRestrictedTurn 机器忙时偶发失败（recap_test.… | DR1W24 |
| R-381 | 不修 | X-31 | 两个回合交接时（循环、目标续跑，或普通短回合紧接下一条），上一条结束到下一条开始之间，输入框的停止按钮会消失一小会儿再在原位出现。这一瞬右侧… | NYA4CP |
| R-382 | 不修 | X-37 | TestSwapTransferFailures/old_format（internal/threads/transfer_test.go，… | W2VP6J VVG513 RH66ET 07SST0 |
| R-383 | 不修 | X-03 | 协调者中止不了自己开的回合（窗口几毫秒）：主人或来源不明的上一段活动刚结束，Core 的 get_state 已报静止、session_se… | V335B6 |
| R-384 | 不修 | X-37 | 偶发测试失败：internal/orbs TestForkSnapshotRotatesSourceToken（m11_review_tes… | 9S7SF1 |
| R-385 | 不修 | X-03 | 停止恰好落在 agent 准备图片时：消息正确还回，但线程一直显示正在运行（侧栏转圈、停止按钮都在），等 90 秒或刷新都不恢复，点停止只提… | J47861 |
| R-386 | 不修 | X-37 | internal/orbs 的 TestRunPhaseLinkedPendingBeforeReady（linked_test.go:39… | X4EGCF |
| R-387 | 不修 | X-03 | 控制面重启后用同一个幂等键重发，服务端一直不应答，输入框里的原文和图片一直留着、没有提示。消息其实已送达并只执行一次，thread_send… | NAFBC6 |
| R-388 | 不修 | X-37 | CI 的 go-windows-test 在 PR #422（运行 51506185020，作业 159176425822）失败 1 次：g… | XGQ5PA |
| R-389 | 不修 | X-09 | 偶发测试失败：newSteerRig 起步时 omp 已启动、但首条 prompt 90 秒没有应答（「子 agent Scout 没有开始… | MNPV2Y 1N8K80 |
| R-390 | 不修 | X-09 | agent 启动遇到长停顿时重试会用尽，停顿结束后不自愈（下一版做）。根因：internal/orbdrt/agent.go 监督循环把「6… | ZD5TV7 |
| R-391 | 不修 | X-37 | provider 正常退出后租约可能又被拿回：退出时还有 claim 请求在控制面处理，它的 renewLease（internal/job… | DG2X3H |
| R-392 | 不修 | X-31 | 手机上短回合交接时（第一条马上报错、下一条接着跑，且下一条是从别处排进来的）点停止，有时没有点中：六格触屏测试里各有 14 次作废，其中点到… | CZJQFR |
| R-393 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | SHFDH7 |
| R-394 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | CED9T7 |
| R-395 | 不修 | X-36 | internal/modelcat 每次查模型目录都新建临时 HOME，ompEnv 没设 PI_NATIVES_DIR，omp 会解压约 … | 8HB438 |
| R-396 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | 4NND9S |
| R-397 | 不修 | X-37 | artifact-probe 偶发失败：「桌面 文档：正在改时另一台存了新版本，字还在」等 artifact-frame 里的「已经有了更新… | 9KQFQ2 |
| R-398 | 不修 | X-37 | 偶发测试失败：internal/orbdrt TestRunnerEgressAddrRewritesModels（runner_test.… | VKVH6A |
| R-399 | 要修 | 5-07 | 助手、Bot 主线、Space 对话的 agent 几次都启动失败时，页面写着『1 条消息已保留，点「重试」后按顺序继续发送』，但这几种页面… | EXBAXD |
| R-400 | 要修 | 5-06 | 换环境后再『回滚』到旧环境，没有发过新消息也会被拒（probe_failed / cursor_mid_line）。实测 2026-12-2… | HMPGE1 |
| R-401 | 不修 | X-12 | 回滚换环境失败后，旧环境没有立刻重新冻结。实测 2026-12-24，main d3f42575，失败 8 次里 8 次日志为『重新冻结回滚… | XJARD9 |
| R-402 | 不修 | X-17 | 安全加固类，细节见来源线程或项目待办 | Z9RKDM |
| R-403 | 已修 | D-27 | CI 的 go-test (server) 已贴近 go test 默认的 10 分钟上限：main 最近三次 internal/serve… | R9TS7W |
| R-404 | 要修 | W-01 | 合并 PR #452（会话附属文件留存）之前必须修：internal/keep/files.go 里，fetch 用 FindKeptFil… | XMZ9JJ |
| R-405 | 已修 | D-28 | 换环境完成后，旧的换配置卡片仍能批准到旧环境；反向次序（批准已提交、调整没有结果时换环境）没有互斥；转为换环境的申请，两台设备一批一拒时会记… | YZX6P0 |
| R-406 | 不修 | X-12 | 批准换配置时，执行方式可能和卡片写的不一样。单测实测 2026-12-24（main 2f56c124）：卡片显示『就地生效，不打断正在运行… | HRT7W9 |
| R-407 | 不修 | X-12 | 临时扩容期间又有一条待批准的申请时，环境恢复后不会回到最初的配置。单测实测 2026-12-24（main 2f56c124）：medium… | Q5F8KX |
| R-408 | 不修 | X-12 | 换配置的两处小缺口。1）agent 也能申请更小的配置，但卡片和信息面板的说明只按扩容写（『恢复之后内存再涨过原来的上限…』『已临时扩容』）… | JB7XJ2 |
| R-409 | 不修 | X-37 | 偶发测试失败：internal/threads TestWithheldCopyFollowsDisk/换到别的provider/搬之前没删… | MDV9RA |
| R-410 | 不修 | X-37 | web 用例 ask-drafts.test.tsx「分步：逐字写、提交途中…」偶发失败：断言存储里不含 4829，而随机生成的提交编号是十… | VFND7A |
| R-411 | 要修 | 5-11 | 记忆中转把模型供应商的 429 转给 Hindsight 时丢了 Retry-After（GatewayReply 只有状态、类型与正文）：… | EMS89C |
| R-412 | 已修 | D-29 | 记忆的单个项目开关只影响新启动的 agent：已写入的内容仍会在 Hindsight 后台整理并外发（已脱敏）。中转只看得到 bank，看不… | X46G3M |
| R-413 | 不修 | X-37 | internal/server 的慢用例里有固定等待，可以缩短（2026-12-24 在 #454 的 CI 上量得）：TestE2EWak… | D9QQJD |
| R-414 | 不修 | X-03 | 页面连着很快发两条消息（第二条发出时还没收到上一条推来的新草稿版本号）后立刻关掉再开，已经执行的那条会在输入框上方多出一份「这台设备有一份没… | 0DJCT8 |
| R-415 | 不修 | X-37 | TestFullStackDesktopProfiles 偶发失败：e2e_m8_test.go:130 调 /desktop/browse… | QMQFC5 |
| R-416 | 不修 | X-29 | 归档的项目是否应当停下记忆的后台整理与外发，留给主人定。现状：归档不改变记忆开关，开着的项目归档后已存内容仍会整理并发给模型；已在页面写明。… | 2SSFNF |
| R-417 | 不修 | X-37 | 给 onAgentStream 里「等旧流停下后再核对一次归属」补用例（#459）：旧流停下的那段不持 t.mu，期间线程换到新环境时，旧环… | MR1C9P |
| R-418 | 不修 | X-37 | TestHandshakeStepB 偶发失败（约 0.35%）：internal/portal/portal_test.go:231 用 … | ZGEHBG |
| R-419 | 不修 | X-12 | 旧环境（v0.3.4 的 orbd + omp 19.8.6）里新线程第一条被「仍然停止」退回后，线程一直显示「运行中」，实际没有回合在跑。… | CXZRS0 |
| R-420 | 要修 | 5-11 | 记忆写入的任务 id 由内容算出，Hindsight 见到相同 id 会返回旧任务，不管它是否已失败：同一份内容原样重发时接口报成功但不会再… | 2CDXCN |
| R-421 | 要修 | 5-11 | 旧版留下的多条写入任务（一个 Hindsight 任务里有多份内容）这一版扣住不执行，下一版逐份重新提交：内容在 Hindsight 库 a… | DB1TVK |
| R-422 | 不修 | X-37 | 手动发布工作流与发布脚本（放 0.4.0 之后）：tag 已打、iOS 作业失败且短期修不好时，用同一 tag 与草稿 Release 里已… | QR9ADQ |
| R-423 | 不修 | X-15 | iPhone 上 App 停顿超过约 2 秒时，点开的侧栏会自己关上：createSinkScroll 等两个 SINK_REQUEST_M… | N4J0ZF |
| R-424 | 不修 | X-37 | ios-sim (duo) 有 5 次失败没查清，现场都只有一次、缺关键记录：mobile 运行 51311693747（展开后页面没收到新… | 1MAZJK |
| R-425 | 不修 | X-14 | 0.4.0 改为不暂停记忆（#476 整体还原 #467，并修了忘掉后写回、副本、旧批次挡住全局记忆、拆半后继续外发）。留给 0.4.1 的… | XVM3G1 |
| R-426 | 不修 | X-36 X-37 | iPhone 刚打开 App 时，原生页头和底栏会短暂画错位置：安全区晚到时页头先画在 y=8/9（应在 62 以下）、底栏低 26pt，#… | MTDH90 9W52RJ |
| R-427 | 不修 | X-03 | internal/threads/catchup.go：等状态补齐的 5 秒时限到时，若环境已是 frozen，消息会写进冻住的流（disp… | H00PZN |
| R-428 | 已修 | D-31 | 连发乱序的小办法：写给 agent 时，前面还有系统排到后面（cmdType=prompt 被写成 followUp）、agent 还没真正… | KNKEDS B1CJAF |
| R-429 | 要修 | 7-02 | 派来的消息会取消 agent 正要向主人提的问题。没断线也会：线程在运行时，协调者或别的线程派来一条（缺省是插入当前回合），agent 紧接… | TYDS4E |
| R-430 | 不修 | X-37 | PR #469（草稿，分支 tern/typesafe-round-count，只改 internal/server/e2e_typesaf… | N07GTD |
| R-431 | 要修 | 7-02 | 提问被另一条消息取消后，页面要用中文写清原因，并让主人能重新作答。现在提问卡只写「已取消」，点开是一句英文「Ask interrupted … | 5HS381 |
| R-432 | 不修 | X-37 | ios-duo-check.sh 的 tool_fail 等崩溃报告时少查最后一次：在第 0、2、4、6、8 秒查，最后一次 sleep 2… | PX1T73 |
| R-433 | 要修 | 8-10 | docs/deploy.md 的升级次序自相矛盾：「环境丢失与损坏」写先升全部供应端、再升 orynd；「升级 orb 镜像（orbd）」写… | DZRNA5 |
| R-434 | 不修 | X-27 | thread attach 里回答提问：作答带 id 和幂等键，断线重连后用同一个键核对是否送达（CheckUIResponse 已有）。0… | ADMADQ X46099 HR45WT |
| R-435 | 不修 | X-13 | 别的线程用 oryn thread new 派出的新线程，首条提示没送到、退回输入框上方时算成主人写的，带「插入」「替换」按钮，点了就以主人… | G4BAZF |
| R-436 | 不修 | X-12 | 更换环境期间暂持的、不带投递标签的自动消息（例如别的线程派来的），控制面重启后内存里当成主人的：放出之前会出现在主人可取回的列表里，没送到时… | 6WHGZ2 |
| R-437 | 要修 | W-03 | 重启后自动再送没读到的消息。 **范围六类**：助手收件、线程回报、提问结果、事项通知、GitHub 事件、Telegram。 1. **没… | KRCM6N |
| R-438 | 不修 | X-03 | 重启后控制面正向 agent 核对一条消息收没收到（查询已发、应答没回）时，恰好有停止命令写出，而应答说没收到过：这条会按「因停止没送到」退… | SAT8WX |
| R-439 | 不修 | X-37 | 下次改「控制面补键」（internal/threads/keyed.go 的 stripKey、commandKeyed）时补两格用例：① … | S09TFV |
| R-440 | 要修 | 3-09 | 四处「没确认送达」的提示没说清「对话里暂时看不到，不等于没送到」，主人照做可能重发、执行两遍。0.4.0 只改了输入框的两句（PR #472… | AH1FCK |
| R-441 | 要修 | 3-09 | 长断线后让页面自己查清那条消息收没收到：重连后用原来的键再查一次，查询途中拦住原样重发，查不出就放开并保留现有提示（否则一直连不上，或 0.… | PRJRTB |
| R-442 | 不修 | X-13 | 0.4.1：一条每次都在应答前弄崩 agent 的自动消息，照发起方的退避反复重投，可能先用光环境的重启名额（3 次），线程停在出错；和 0… | CF90R3 |
| R-443 | 要修 | W-03 | 0.4.1：GitHub 的 CI 失败回流，agent 收下后、控制面写 github_seen（internal/github/list… | ZY0YWD |
| R-444 | 不修 | X-13 | 0.4.1：事项通知所属的 Bot 已归档时，internal/coord/item_mail.go sendItemMail 只写日志就丢… | NY6ZKV |
| R-445 | 要修 | W-03 | 自动消息写给 agent 后重启不再悄悄丢（乙一，草稿 PR #473，看的是 720c9def268eb206ce483782fd116d… | PW80JJ |
| R-446 | 不修 | X-13 | 每日回顾被主线收下后、写好前重启控制面，那次停在「排队」，25 小时后才记为丢失（internal/recap/service.go Los… | PTQZRZ |
| R-447 | 要修 | W-02 | 几次派活共用一条线程会漏回报（丙）：thread_reports 一条线程只有一行，后一次派活顶掉前一次的登记，先派的收不到结果，也没有提示… | K22W39 |
| R-448 | 不修 | X-27 | 换环境途中主人取回 GitHub 事件后：① 提示写「助手派来的 N 条已取消，它会得知没有送达」，对 GitHub 事件不准确（web i… | B72SSG |
| R-449 | 要修 | W-03 | GitHub 事件送达后写库失败，仍会移出「正在发」，下一轮又当成没送过再投：internal/github/listen.go 的 set… | 321H5A |
| R-450 | 不修 | X-27 | oryn rpc 发的「停止并发送」（abort_and_prompt）没送到、退回到输入框上方时，卡片没有说明它原来还要先停止当时的回合；… | Q4PEM6 B4AFJ0 |
| R-451 | 不修 | X-37 | orb-image.yml「推送单架构镜像」偶发失败：docker push 到 ghcr 报 unknown blob（运行 490029… | 365PFV |
| R-452 | 不修 | X-37 | TestConfigKeepBeforeArchive 偶发失败（PR #474 的 CI，运行 51698028341，go-test (… | B334PS |
| R-453 | 已修 | D-30 | 发送时丢掉紧接着打的字（0.3.4 同样写法；是否挡 0.4.0 待协调者定）：web/src/components/composer/Co… | 74EN9V |
| R-454 | 要修 | 3-06 | 发送途中接着打字，首页新建线程（web/src/state/composer-sync.ts createFromHomeDraft）、房间… | 0DRSW0 |
| R-455 | 不修 | X-27 | oryn thread send / rpc 等应答途中 agent 没了时，命令行报错只有英文（the agent stopped bef… | X5JM09 G66FZG |
| R-456 | 不修 | X-27 | Telegram 发的消息，主人在网页连按两次 Esc（或在排队区单条删除、清空）取回后，Telegram 里只有先前的「已发送」，没有后续… | 5771YC 9ATFZ5 |
| R-457 | 不修 | X-37 | TestHeldEventTakenBack/控制面先重启过再取回 偶发失败：internal/github/heldreturn_test… | JV0S0V |
| R-458 | 不修 | X-14 | 有项目关着（或删除项目还没清完）时，JSON 数组形式的内容可能一直抽取不完、反复重抽。触发条件：开着的项目或全局记忆里，主动记下的内容本身… | TV9MFH |
| R-459 | 不修 | X-14 | 同一线程同时「删除会话记录」和「从记忆里忘掉」时，忘掉的标记可能出错。触发条件：DeleteDocument 先记下 forgotten 标… | CF4JZW |
| R-460 | 不修 | X-15 | 环境没就绪时发不认识的斜杠命令：要等 agent 应答才离开输入框，这期间接着写的一直被拦（PR #475）。提示里要看得出在等什么（例如「… | VPP3Z9 |
| R-461 | 要修 | 3-06 | 带正文的斜杠命令（实测 /queue；/btw、技能和模式命令走同一段，读代码）发出后、应答回来前接着打字：等待中再按会被拦下（PR #47… | 1QMHYA |
| R-462 | 不修 | X-15 | 输入框：组字还没结束时按发送被「上一条还在确认」拦下，submit 开头已把组字状态清掉；若输入法其实没断（苹果上点按钮可能不结束组字，未在… | QSD4DD |
| R-463 | 要修 | W-03 | 助手读到线程回话后立刻被强杀，重启后没有接着答，那句留在会话里（第四轮 KILL touch，5 遍里见到；运行 51707983718）。… | 7JYK14 |
| R-464 | 要修 | W-03 | 换环境途中暂持的 GitHub 事件，换完之前 Oryn 重启（正常重启也算），放出后执行 2 次：startup_frames 恢复一份，… | TAFWH9 |
| R-465 | 不修 | X-14 | 有项目关着、有删除没做完或还有旧的多条任务时，批准「背景说明里含已知密钥」的全局记忆候选会一直失败。触发条件：候选来自 0.3.4（当时入库… | RD633C |

## 完整对照表

| 原始编号 | 根因 | 归类 | 展示分组 | 原报告写的问题与根因 | 涉及文件 | 核对 |
|---|---|---|---|---|---|---|
| B1-01 | R-001 | 已修 | D-01 | 鉴权时读库失败被当成「令牌无效」回 401，客户端随即删除配对、停掉 agent | `internal/api/auth.go`<br>`internal/api/gitserve.go`<br>`internal/auth/accesstokens.go`<br>`internal/auth/auth.go`<br>`internal/jobs/http.go` 等 | 按 PR 对照 |
| B1-02 | R-002 | 已修 | D-02 | 执行环境状态推进写库失败被丢弃，环境永久停在中间状态 | `cmd/oryn/sandbox.go`<br>`internal/jobs/jobs.go`<br>`internal/link/link.go`<br>`internal/orbs/link.go`<br>`internal/orbs/sandbox.go` 等 | 按 PR 对照 |
| B1-03 | R-003 | 已修 | D-03 | 线程状态写库失败后不再补写，已跑完却一直显示「运行中」 | `internal/threads/service.go` | 按 PR 对照 |
| B1-04 | R-004 | 不修 | X-01 | 环境就绪事件遇到读库失败就整件丢弃，agent 不再启动 | `internal/threads/service.go` | 未核 |
| B1-05 | R-005 | 不修 | X-01 | 线程已建成并开始执行，接口却回 500 | `internal/threads/threads.go` | 看过当前代码 |
| B1-06 | R-006 | 不修 | X-01 | 结算时读一次库失败，定时运行就永远「运行中」，后续运行全部被跳过 | `internal/schedule/loop.go` | 看过当前代码 |
| B1-07 | R-007 | 不修 | X-01 | 助手侧把读库失败当成「线程或 Bot 不在」，永久丢弃回报和通知 | `internal/coord/item_mail.go`<br>`internal/coord/main.go`<br>`internal/coord/reports.go` | 看过当前代码 |
| B1-08 | R-008 | 已修 | D-04 | 重建出口策略时读库慢或失败，模型请求得到 404「未知或不允许的路由」，agent 不会重试 | `internal/egress/egress.go`<br>`internal/orbs/egress.go`<br>`internal/orbs/setup.go` | 按 PR 对照 |
| B1-09 | R-009 | 要修 | 2-01 | 数据库内部错误原文直接给用户看，还被标成「请求有误」 | `cmd/oryn/stats.go`<br>`internal/api/orbfs_offline.go`<br>`internal/api/orbproxy.go`<br>`internal/api/server_auth.go`<br>`internal/api/server_orbs.go` 等 | 未核 |
| B1-10 | R-010 | 不修 | X-01 | 桌面、SSH 终端、浏览器扩展连接时读库失败一次，就提示「登录已被吊销」 | `internal/browserrelay/ws.go`<br>`internal/desktop/ws.go`<br>`internal/realtime/hub.go`<br>`internal/sshgw/terminal.go` | 看过当前代码 |
| B1-11 | R-011 | 不修 | X-01 | 读库失败时，存在的东西被说成「不存在」，部分后果不可恢复 | `internal/api/orbs.go`<br>`internal/artifacts/card.go`<br>`internal/artifacts/public.go`<br>`internal/attachments/attachments.go`<br>`internal/coord/memory.go` 等 | 未核 |
| B1-12 | R-012 | 不修 | X-01 | 后台推进遇到一次读写库失败就停住，要等控制面重启 | `internal/schedule/loop.go`<br>`internal/threads/agent.go`<br>`internal/threads/durable.go` | 未核 |
| B1-13 | R-013 | 不修 | X-02 | 绝大多数读查询排在唯一的写连接上，写一慢，所有读都跟着卡 | `internal/store/store.go` | 未核 |
| B1-14 | R-014 | 不修 | X-02 | 只读请求为了记「最近活跃」而等写锁 | `internal/api/auth.go`<br>`internal/auth/auth.go` | 未核 |
| B1-15 | R-015 | 不修 | X-02 | 资源采样同步写库，写慢时堵住这台环境的所有消息 | `internal/link/ctl.go`<br>`internal/orbdrt/runtime.go`<br>`internal/orbs/link.go` | 未核 |
| B1-16 | R-016 | 不修 | X-02 | 每次线程小变化都重查整份线程摘要，且持有线程锁 | `internal/threads/convert.go`<br>`internal/threads/service.go` | 未核 |
| B1-17 | R-017 | 要修 | W-03 | 回报和事项通知约 15 分钟投不出去就永久放弃 | `internal/coord/item_mail.go`<br>`internal/coord/reports.go` | 文件自审查后没改过 |
| B1-18 | R-018 | 要修 | 11-04 | 助手联网有两道开关，拒绝不会被记住，关掉后仍可能联网 | `docs/app-store.md`<br>`docs/deploy.md`<br>`internal/aiconsent/aiconsent.go`<br>`internal/coord/settings.go`<br>`internal/egress/web.go` 等 | 未核 |
| B1-19 | R-019 | 要修 | 5-12 | 控制面启动时读托管登录账号失败一次，这些供应商就整体消失，要打开设置页才恢复 | `internal/providerlogin/service.go` | 看过当前代码 |
| B1-20 | R-020 | 不修 | X-01 | 读盘失败被当成「文件或记录不存在」 | `internal/api/blobs.go`<br>`internal/attachments/attachments.go`<br>`internal/share/public.go`<br>`internal/api/artifacts.go`<br>`internal/repos/hosted.go` 等 | 未核 |
| B1-21 | R-021 | 不修 | X-02 | 环境重连一次查库约 75 次，同一行读了 13 遍 | `internal/orbs/link.go`<br>`internal/orbs/service.go` | 未核 |
| B2-01 | R-022 | 不修 | X-03 | 回合还在跑时另一条消息被拒，线程误报「空闲」并标未读 | `internal/threads/agent.go` | 未核 |
| B2-02 | R-023 | 要修 | 5-04 | 执行本地斜杠命令后，环境永远不会自动冻结 | `internal/threads/agent.go` | 看过当前代码 |
| B2-03 | R-024 | 要修 | 11-01 | J1-06 的结构原因：Core 已说静止，线程仍不采用 | `internal/artifacts/live.go`<br>`internal/threads/live.go` | 文件自审查后没改过 |
| B2-04 | R-025 | 要修 | 5-03 | 环境停机、失败或删除后，没收到退出上报的线程不结算 | `internal/threads/service.go` | 未核 |
| B2-05 | R-026 | 要修 | 5-03 | 环境被强杀后，半途中断的回合显示成「已完成」 | `internal/threads/crashresume.go`<br>`internal/orbdrt/agent.go`<br>`internal/threads/agent.go` | 未核 |
| B2-06 | R-027 | 不修 | X-03 | 订阅线程时，旧快照会盖掉更新的状态 | `internal/threads/threads.go`<br>`web/src/realtime/socket.ts` | 未核 |
| B2-07 | R-028 | 要修 | 5-05 | 环境准备超过 2 分钟，带附件的消息就失败，纯文字却会继续等 | `internal/threads/agent.go` | 看过当前代码 |
| B2-08 | R-029 | 不修 | X-05 | 页面自动发的查询会占满队列，用户消息被拒 | `internal/threads/swaphold.go` | 未核 |
| B2-09 | R-030 | 已修 | D-05 | #380：重启后续投多条排队的普通消息，第二条起会被拒 | `internal/threads/outbox.go` | 按 PR 对照 |
| B2-10 | R-031 | 不修 | X-03 | 连接切换的瞬间发消息，得到英文「agent stream busy」 | `internal/api/chatsecrets.go`<br>`internal/threads/chatsecrets.go` | 文件自审查后没改过 |
| B2-11 | R-032 | 已修 | D-06 | 会话文件重写时读写库失败一次，对话前半段永久缺失 | `internal/orbdrt/tailer.go`<br>`internal/threads/entries.go` | 按 PR 对照 |
| B2-12 | R-033 | 不修 | X-03 | 断线期间完成的宿主工具结果被丢弃，助手要干等约 10 分钟 | `internal/threads/coordinator.go` | 未核 |
| B2-13 | R-034 | 要修 | 5-02 | J1-12 的根因：Core 写完分叉文件后没有释放占用 | `internal/threads/threads.go` | 看过当前代码 |
| B2-14 | R-035 | 要修 | 5-08 | 收到大应答后，后面一条小消息就会把连接断开，并再次请求 | `internal/realtime/hub.go`<br>`web/src/realtime/socket.ts` | 看过当前代码 |
| B2-15 | R-036 | 要修 | 5-08 | 命令输出的执行轨迹被反复全量推送，占去大部分流量 | `internal/orbdrt/agent.go`<br>`internal/threads/agent.go` | 未核 |
| B2-16 | R-037 | 不修 | X-01 | 清未读时写库失败一次，未读标记就清不掉 | `internal/threads/agent.go` | 看过当前代码 |
| B2-17 | R-038 | 不修 | X-03 | 首次加载线程时并发请求会各建一份，输掉的那份丢掉已排入的工作 | `internal/threads/service.go` | 未核 |
| B2-18 | R-039 | 不修 | X-02 | 一个线程卡住，会拖住所有环境的状态更新，或同一连接的其他操作 | `internal/realtime/hub.go`<br>`internal/threads/service.go` | 未核 |
| B2-19 | R-040 | 不修 | X-02 | 核对回合结局时，每次读取整条对话 | `internal/coord/reports.go`<br>`internal/schedule/loop.go`<br>`internal/threads/turns.go` | 未核 |
| B2-20 | R-041 | 不修 | X-21 | 回合结束帧若不带消息，失败会被记成「完成」 | `internal/threads/turns.go` | 文件自审查后没改过 |
| B2-21 | R-042 | 不修 | X-03 | 崩溃后的「出错」和待续跑只记在内存，控制面一重启就变成空闲 | `internal/threads/crashresume.go`<br>`internal/threads/service.go` | 未核 |
| B2-22 | R-043 | 要修 | 3-07 | 每条消息最多 20 个附件，找不到依据 | `docs/desktop.md`<br>`docs/mobile.md`<br>`internal/attachments/attachments.go`<br>`internal/threads/agent.go`<br>`web/src/lib/attachments.ts` | 未核 |
| B2-23 | R-044 | 先不做 | N-03 | J1-14 可行性：能做「逐文件还原」，但现有快照分不清是谁改的 | `internal/orbdrt/assets/oryn-orb.ts`<br>`internal/orbdrt/turnsnap.go`<br>`internal/orbdrt/turnstore.go`<br>`schema/openapi.yaml`<br>`web/src/components/changes/turn-snapshot.ts` 等 | 未核 |
| B2-24 | R-045 | 不修 | X-01 | 换模型后写库失败一次，重启又回到旧模型 | `internal/threads/agent.go` | 看过当前代码 |
| B2-25 | R-046 | 不修 | X-21 | 关键路径缺测试，上面的问题因此没被发现 | 见原报告 | 未核 |
| B2-26 | R-047 | 不修 | X-21 | 回合状态散在多个字段和文件，每加一条路径就容易漏改 | `internal/artifacts/live.go`<br>`internal/threads/live.go`<br>`internal/threads/turns.go`<br>`internal/threads/agent.go` | 未核 |
| B3-01 | R-048 | 已修 | D-07 | 供应端中途退出后，任务要等满 6 分钟才重派 | `internal/jobs/http.go`<br>`internal/jobs/jobs.go`<br>`internal/providerrt/runner.go` | 按 PR 对照 |
| B3-02 | R-049 | 不修 | X-21 | 供应端每 15 秒续租，都记一条「provider 上线」 | `internal/jobs/http.go` | 未核 |
| B3-03 | R-050 | 已修 | D-08 | 环境被闲置回收后无法恢复，线程打不开；更换到其他供应端也必定失败 | `internal/orbs/service.go`<br>`internal/threads/swap.go`<br>`internal/threads/workspace.go` | 按 PR 对照 |
| B3-04 | R-051 | 已修 | D-09 | 环境闲置回收期间保存文件会返回成功，随后改动随环境一起删除 | `internal/desktop/ws.go`<br>`internal/orbs/orbhttp.go`<br>`internal/wsarchive/reclaim.go` | 按 PR 对照 |
| B3-05 | R-052 | 要修 | 5-01 | 宿主重启或容器退出后，发消息要等约 3 分钟才执行，界面却显示「就绪」「空闲」 | `internal/orbs/service.go`<br>`internal/orbs/unlinked.go` | 看过当前代码 |
| B3-06 | R-053 | 不修 | X-05 | 环境标为失败后容器还在跑，停不掉，也不会自动冻结 | `internal/link/link.go`<br>`internal/orbs/link.go`<br>`internal/orbs/service.go` | 看过当前代码 |
| B3-07 | R-054 | 要修 | 8-01 | 删除失败后，环境和快照永久留在宿主机上，没人再清理 | `internal/orbs/service.go`<br>`internal/threads/durable.go`<br>`internal/threads/swap.go`<br>`internal/threads/threads.go`<br>`internal/threads/workspace.go` | 未核 |
| B3-08 | R-055 | 已修 | D-10 | 更换环境期间保存文件会返回成功，切换后新环境里没有这些改动 | `internal/orbs/orbhttp.go`<br>`internal/threads/swap.go` | 按 PR 对照 |
| B3-09 | R-056 | 要修 | 8-01 | 供应端任务失败后立即连试三次，Docker 抖动几秒就让新线程直接报错 | `internal/jobs/jobs.go` | 未核 |
| B3-10 | R-057 | 已修 | D-11 | 环境创建失败时，线程顶部直接显示整条 Docker 命令，已有的中文原因没用上 | `web/src/components/thread/EnvBanner.tsx`<br>`web/src/lib/env-banner.ts`<br>`web/src/pages/InboxPage.tsx` | 看过当前代码 |
| B3-11 | R-058 | 要修 | 8-04 | 供应端同时只做 4 件事，几个分叉或快照就能把新建线程堵住 | `internal/providerrt/runner.go`<br>`internal/store/queries/lifecycle_core.sql` | 看过当前代码 |
| B3-12 | R-059 | 已修 | D-12 | 供应端离线时新建线程，一直显示「准备中」，不说原因 | `internal/orbs/service.go`<br>`web/src/components/transcript/WorkingFooter.tsx` | 看过当前代码 |
| B3-13 | R-060 | 要修 | 8-05 | Firecracker 上，冻结的线程占满名额后，新线程和唤醒一律失败 | `internal/providerrt/firecracker.go` | 未核 |
| B3-14 | R-061 | 不修 | X-20 | 进程型供应端上，连环境分叉后 agent 起不来（J1-13 的根因） | `internal/orbdrt/agent.go`<br>`internal/providerrt/process.go` | 未核 |
| B3-15 | R-062 | 不修 | X-05 | 某台环境保存浏览器登录态很慢时，会拖住全部环境的巡检 | `internal/desktop/service.go`<br>`internal/orbs/service.go` | 未核 |
| B3-16 | R-063 | 已修 | D-13 | 闲置回收会永久丢掉 `.env`、本地数据库等被 Git 忽略的文件；常用但没发消息的环境也照样回收 | `internal/orbdrt/wsarchive.go`<br>`internal/store/queries/workspace_archives.sql` | 按 PR 对照 |
| B3-17 | R-064 | 已修 | D-14 | PR #383：换配置成功但记录写库失败时，环境一直用大规格，且不再自动恢复 | `internal/orbs/resize.go`<br>`internal/threads/resize.go` | 按 PR 对照 |
| B3-18 | R-065 | 不修 | X-01 | 分叉续作时读库失败，会多建一台环境并丢掉「全自动」标记 | `internal/threads/durable.go`<br>`internal/threads/swap.go` | 未核 |
| B3-19 | R-066 | 不修 | X-06 | 供应端重启超过 45 秒，已准备好的预热环境会被全部删掉重建 | `internal/orbs/pool.go` | 未核 |
| B3-20 | R-067 | 不修 | X-02 | B1 的慢盘数字主要由测试方法造成；真正可改的是新建一台环境要写约 380 次盘 | `internal/orbs/service.go`<br>`internal/orbs/setuprun.go`<br>`internal/store/store.go`<br>`internal/threads/threads.go` | 未核 |
| B3-21 | R-068 | 不修 | X-07 | 不支持写时复制的磁盘上，较大的 Firecracker 环境无法分叉或更换 | `internal/providerrt/firecracker.go`<br>`internal/providerrt/runner.go` | 未核 |
| B3-22 | R-069 | 要修 | 8-06 | 终端里的长任务会被冻结打断，冻结 24 小时后随停机丢失，没有提示 | `internal/threads/agent.go`<br>`internal/threads/service.go` | 未核 |
| B3-23 | R-070 | 不修 | X-06 | 项目没填仓库时，已开启的快照不起作用，每个新线程都重跑准备脚本 | `internal/orbs/prebuild.go`<br>`internal/orbs/projsnap.go` | 文件自审查后没改过 |
| B3-24 | R-071 | 不修 | X-21 | 真实供应端测试不在 CI 里跑，关键失败路径缺少测试 | `.github/workflows/ci.yml` | 未核 |
| B3b-01 | R-072 | 已修 | D-13 | 闲置回收只备份主仓库，工作区其余内容和主目录随环境永久删除 | `internal/orbdrt/wsarchive.go` | 按 PR 对照 |
| B3b-02 | R-073 | 已修 | D-15 | 备份期间受管服务仍在写，之后的内容丢失，验收照样通过 | `internal/orbdrt/wsarchive.go`<br>`internal/orbs/wsarchive.go`<br>`internal/wsarchive/reclaim.go`<br>`internal/wsarchive/wsarchive.go` | 按 PR 对照 |
| B3b-03 | R-074 | 已修 | D-16 | 恢复后模型看不到之前发过的图片，没有提示 | `internal/orbdrt/wsarchive.go` | 按 PR 对照 |
| B3b-04 | R-075 | 要修 | 8-07 | 环境没能释放时，用户不知道是哪台、为什么、怎么处理 | `internal/wsarchive/reclaim.go`<br>`web/src/components/providers/ProviderCard.tsx`<br>`web/src/pages/settings/ServerSettings.tsx` | 未核 |
| B3b-05 | R-076 | 要修 | 8-03 | 停机后看文件，工作区会整个「不存在」 | `internal/providerrt/offlinefs.go`<br>`internal/providerrt/offlinefs_docker.go` | 文件自审查后没改过 |
| B3b-06 | R-077 | 不修 | X-08 | 开启 `orb_tls` 后，控制面久不重启，证书会过期，环境连不上 | `internal/orbtls/orbtls.go`<br>`internal/server/server.go` | 未核 |
| B3b-07 | R-078 | 要修 | 8-07 | Docker 29 新装的机器上，环境磁盘占用一直是空的，算力页显示得像几乎没占用 | `internal/providerrt/orb_disk.go`<br>`internal/providerrt/runner.go` | 未核 |
| B3b-08 | R-079 | 不修 | X-08 | Box 回滚后再部署，会删掉刚才稳定运行的版本，留下坏版本 | `internal/orbdrt/boxapps.go` | 文件自审查后没改过 |
| B3b-09 | R-080 | 不修 | X-08 | Box 状态文件损坏后，应用全部「消失」，再部署一次会覆盖掉原记录 | `internal/orbdrt/boxapps.go` | 文件自审查后没改过 |
| B3b-10 | R-081 | 要修 | 8-02 | 镜像每天整体重建，保留的旧环境会让磁盘每天多一份约 10 GB 的旧镜像 | `.github/workflows/orb-image.yml`<br>`internal/providerrt/docker_pull.go`<br>`scripts/build-orb-image.sh` | 文件自审查后没改过 |
| B3b-11 | R-082 | 要修 | 8-10 | 退回旧版时，旧程序会直接打开新版数据库；升级文档没有通用的备份和回退步骤 | `docs/deploy.md`<br>`internal/store/store.go` | 看过当前代码 |
| B3b-12 | R-083 | 不修 | X-33 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| B3b-13 | R-084 | 要修 | 8-09 | Box 发布包限 512 MiB、解包 4 GiB，没有找到依据 | `docs/plan-m23.md`<br>`internal/orbdrt/boxapps.go` | 文件自审查后没改过 |
| U1-01 | R-085 | 要修 | 1-02 | 浅色主题下，徽标和提示条的彩色文字对比度不足 | `web/src/components/ui/data.tsx`<br>`web/src/styles/tokens.css` | 文件自审查后没改过 |
| U1-02 | R-086 | 要修 | 1-03 | 浅色主题的键盘焦点环太淡 | `web/src/index.css`<br>`web/src/styles/tokens.css` | 文件自审查后没改过 |
| U1-03 | R-087 | 要修 | 1-03 | 下拉框键盘聚焦时几乎看不出来 | `web/src/components/ui/primitives.tsx` | 未核 |
| U1-04 | R-088 | 要修 | 1-03 | 开关关闭态、复选框和单选框的边框几乎看不见 | `web/src/components/ui/primitives.tsx` | 未核 |
| U1-05 | R-089 | 要修 | 1-04 | 圆角漂移的源头是公共组件自己 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/ui/workbench.tsx` | 未核 |
| U1-06 | R-090 | 要修 | 1-08 | 界面字号档位过密，差半个像素的有 5 档 | `web/src/components/artifacts/ArtifactViewer.tsx`<br>`web/src/components/files/FileTree.tsx`<br>`web/src/components/transcript/RecapCard.tsx`<br>`web/src/components/ui/data.tsx`<br>`web/src/components/ui/primitives.tsx` 等 | 未核 |
| U1-07 | R-091 | 不修 | X-21 | 看图、视频这类固定深色界面没有令牌 | `web/src/components/files/preview/MediaPreview.tsx`<br>`web/src/components/ui/ImageLightbox.tsx`<br>`web/src/index.css` | 文件自审查后没改过 |
| U1-08 | R-092 | 不修 | X-21 | 层级和动效时长没有令牌 | `web/src/index.css` | 文件自审查后没改过 |
| U1-09 | R-093 | 要修 | 1-02 | 用透明度把文字压淡，绕过了对比度保证 | `web/src/pages/InboxPage.tsx`<br>`web/src/tool-render/tool-render.css` | 文件自审查后没改过 |
| U1-10 | R-094 | 要修 | 1-01 | 按钮没有加载状态，多数操作点下去只是变灰 | `web/src/components/ui/primitives.tsx` | 看过当前代码 |
| U1-11 | R-095 | 要修 | 1-04 | 同一行的输入框和按钮差 2px | `web/src/components/artifacts/canvas/PropsPanel.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/pages/ArtifactsPage.tsx` | 未核 |
| U1-12 | R-096 | 要修 | 1-05 | 触屏上按钮没有放大点击区 | `web/src/components/ui/CopyButton.tsx`<br>`web/src/components/ui/PickerPopover.tsx`<br>`web/src/components/ui/primitives.tsx` | 未核 |
| U1-13 | R-097 | 要修 | 1-09 | 下拉菜单不支持方向键 | `web/src/components/ui/primitives.tsx` | 未核 |
| U1-14 | R-098 | 要修 | 1-09 | 标签页和分段选择各写各的，多数不能用方向键 | `web/src/pages/settings/AppearanceSettings.tsx` | 文件自审查后没改过 |
| U1-15 | R-099 | 要修 | 1-09 | 三种菜单的选中勾、分组标题、危险项图标各不相同 | `web/src/components/ui/ContextMenu.tsx`<br>`web/src/components/ui/PickerPopover.tsx`<br>`web/src/components/ui/primitives.tsx` | 未核 |
| U1-16 | R-100 | 要修 | 2-05 | 复制失败时没有任何提示 | `web/src/components/files/FileBrowser.tsx`<br>`web/src/components/thread/BtwDialog.tsx`<br>`web/src/components/ui/CopyButton.tsx`<br>`web/src/launcher/Launcher.tsx` | 文件自审查后没改过 |
| U1-17 | R-101 | 要修 | 1-06 | 禁用按钮的原因提示显示不出来 | `web/src/components/ui/primitives.tsx` | 未核 |
| U1-18 | R-102 | 要修 | 1-10 | 两套表单字段组件都没有「错误」的位置 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/ui/workbench.tsx` | 未核 |
| U1-19 | R-103 | 要修 | 1-12 | 分组面板和行组件被各页抄写 | `web/src/components/settings/agent-config-ui.tsx`<br>`web/src/components/ui/workbench.tsx`<br>`web/src/pages/settings/AgentConfigSettings.tsx`<br>`web/src/pages/settings/AntigravitySettings.tsx`<br>`web/src/pages/settings/BotImport.tsx` 等 | 文件自审查后没改过 |
| U1-20 | R-104 | 要修 | 1-12 | 状态小标签至少有 5 套外观 | `web/src/components/assistant/bot-options.tsx`<br>`web/src/components/thread/info-parts.tsx`<br>`web/src/components/thread/job-widget.tsx`<br>`web/src/components/ui/data.tsx`<br>`web/src/components/view/blocks.tsx` 等 | 文件自审查后没改过 |
| U1-21 | R-105 | 不修 | X-21 | 滑条、颜色选择没有公共组件 | `web/src/components/artifacts/EditPanel.tsx`<br>`web/src/components/artifacts/MockupDialog.tsx`<br>`web/src/components/artifacts/canvas/TweaksPanel.tsx`<br>`web/src/components/settings/AvatarCropDialog.tsx`<br>`web/src/components/ui/primitives.tsx` 等 | 未核 |
| U1-22 | R-106 | 要修 | 2-01 | 绝大多数失败提示只是一行原始报错 | `web/src/components/ui/ActionError.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/lib/action-error.ts` | 看过当前代码 |
| U1-23 | R-107 | 要修 | 2-02 | 页面加载失败后多数没有重试入口 | 见原报告 | 未核 |
| U1-24 | R-108 | 要修 | 2-03 | 加载状态没有统一写法，也没有骨架屏 | `web/src/components/ui/primitives.tsx`<br>`web/src/components/view/ChartView.tsx`<br>`web/src/components/view/HtmlView.tsx`<br>`web/src/pages/ArtifactsPage.tsx` | 看过当前代码 |
| U1-25 | R-109 | 要修 | 2-06 | 空状态有近 70 种写法 | `web/src/components/settings/agent-config-ui.tsx`<br>`web/src/components/ui/primitives.tsx` | 未核 |
| U1-26 | R-110 | 不修 | X-23 | 开启减少动效后，转圈静止成一段圆弧 | `web/src/index.css` | 文件自审查后没改过 |
| U1-27 | R-111 | 要修 | 2-09 | 61 个纯图标按钮没用 `IconButton` | `web/src/components/assistant/FollowUpsDialog.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/pages/SpacePage.tsx`<br>`web/src/pages/SubagentPage.tsx` | 未核 |
| U1-28 | R-112 | 不修 | X-21 | 7 处文本输入没用公共输入框 | `web/src/components/artifacts/SharePopover.tsx`<br>`web/src/components/artifacts/canvas/PropsPanel.tsx`<br>`web/src/components/composer/SecretPasteDialog.tsx`<br>`web/src/components/runner/RunnerPicker.tsx`<br>`web/src/components/terminal/PasteConfirm.tsx` 等 | 未核 |
| U1-29 | R-113 | 要修 | 2-09 | 同一个意思用了不同图标 | `web/src/components/artifacts/ArtifactMenu.tsx`<br>`web/src/components/artifacts/ArtifactViewer.tsx`<br>`web/src/components/artifacts/canvas/Prototype.tsx`<br>`web/src/components/assistant/NotesHistory.tsx`<br>`web/src/components/room/RoomBoard.tsx` 等 | 未核 |
| U1-30 | R-114 | 要修 | 2-09 | 同一个图标表示不同意思 | `web/src/components/desktop/ProfileConflictDialog.tsx`<br>`web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/ui/icons.tsx`<br>`web/src/lib/context-menu/registry.ts`<br>`web/src/pages/settings/registry.ts` 等 | 未核 |
| U1-31 | R-115 | 要修 | 2-09 | 图标尺寸有 12 档，相邻只差 1px | `web/src/components/ui/icons.tsx`<br>`web/src/components/ui/primitives.tsx` | 未核 |
| U1-32 | R-116 | 要修 | 2-07 | 在 Box 上开线程前多一次没有必要的确认 | `web/src/pages/BoxPage.tsx` | 文件自审查后没改过 |
| U1-33 | R-117 | 要修 | 2-07 | 可以随时恢复的归档也弹确认，恢复动作本身还要确认 | `web/src/components/layout/ThreadsPane.tsx`<br>`web/src/components/room/RoomHeader.tsx`<br>`web/src/pages/settings/BotsSettings.tsx` | 文件自审查后没改过 |
| U1-34 | R-118 | 要修 | 2-04 | 删除 Box 应用的密钥没有确认，别处删密钥都有 | `web/src/components/boxes/BoxDialogs.tsx` | 文件自审查后没改过 |
| U1-35 | R-119 | 要修 | 2-08 | 确认有 4 种写法，标题措辞也不一 | `web/src/components/files/FileBrowser.tsx`<br>`web/src/components/settings/agent-config-ui.tsx`<br>`web/src/components/thread/JobDialog.tsx`<br>`web/src/components/thread/reports/JobsReport.tsx`<br>`web/src/components/thread/reports/UsageReport.tsx` 等 | 未核 |
| U1-36 | R-120 | 不修 | X-21 | 两份设计文档有过时和互相矛盾的条文 | `core/source.json`<br>`docs/design/ui-redesign.md` | 未核 |
| U1-37 | R-121 | 不修 | X-21 | 规范没有自动检查，靠人记 | `internal/designengine/engine/package.json`<br>`web/biome.json`<br>`web/package.json` | 文件自审查后没改过 |
| F1-01 | R-122 | 要修 | 4-01 | 后台任务完成后，上一条完整答复会从对话里消失 | `web/src/components/transcript/Transcript.tsx`<br>`web/src/components/transcript/turn-fold.ts` | 看过当前代码 |
| F1-02 | R-123 | 要修 | 4-02 | 助手正文里的 `<T>`、`<div>`、`<path>` 会被整个吞掉 | `web/src/components/markdown/Markdown.tsx`<br>`web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| F1-03 | R-124 | 要修 | 4-03 | 回合一结束，生成的图片、录屏和截图就看不到了 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/components/transcript/turn-fold.ts` | 文件自审查后没改过 |
| F1-04 | R-125 | 要修 | 4-06 | 自己的 Bot 和模型发的图片、流程图被降级成链接和代码 | `web/src/components/room/RoomBoard.tsx`<br>`web/src/components/room/RoomTimeline.tsx`<br>`web/src/components/transcript/MessageView.tsx`<br>`web/src/components/view/blocks.tsx`<br>`web/src/pages/settings/BotSkillsCard.tsx` | 文件自审查后没改过 |
| F1-05 | R-126 | 要修 | 4-06 | 网页、搜索结果、GitHub 评论里的图片只给链接，要跳出去才能看 | `web/src/components/github/PullDetailDialog.tsx`<br>`web/src/components/transcript/ConfirmationLine.tsx`<br>`web/src/components/transcript/MessageView.tsx`<br>`web/src/tool-render/tools/fetch.tsx`<br>`web/src/tool-render/tools/web-search.tsx` | 文件自审查后没改过 |
| F1-06 | R-127 | 要修 | 4-07 | SVG 图片一律显示“不支持的图片类型” | `web/src/components/transcript/MessageView.tsx`<br>`web/src/lib/image-src.ts` | 文件自审查后没改过 |
| F1-07 | R-128 | 要修 | 4-07 | 图片加载失败只剩一个破图标，内联图片必定失败 | `web/src/components/markdown/Markdown.tsx` | 文件自审查后没改过 |
| F1-08 | R-129 | 要修 | 4-04 | 重试成功后，前面每次失败的红框仍永久留在对话里 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/components/transcript/turn-fold.ts` | 文件自审查后没改过 |
| F1-09 | R-130 | 要修 | 4-05 | 命令失败时，展开只看到开头 12 行，真正的错误在最后 | `web/src/tool-render/parts.tsx`<br>`web/src/tool-render/tools/bash.tsx` | 文件自审查后没改过 |
| F1-10 | R-131 | 要修 | 4-05 | 展开大输出后卡片高达 9 万像素，收起按钮在最底下 | `web/src/tool-render/tool-render.css` | 文件自审查后没改过 |
| F1-11 | R-132 | 要修 | 4-08 | 长代码块写完的瞬间突然缩到 24 行，正在读的内容跳走 | `web/src/components/markdown/CodeFrame.tsx` | 文件自审查后没改过 |
| F1-12 | R-133 | 要修 | 4-11 | 往上翻时更早的消息加载失败，没有任何提示 | `web/src/components/transcript/Transcript.tsx` | 看过当前代码 |
| F1-13 | R-134 | 要修 | N-05 | 线程里不能查找文字，浏览器的 Ctrl+F 也只能找到屏幕附近的内容 | `web/src/components/palette/CommandPalette.tsx`<br>`web/src/components/transcript/Transcript.tsx` | 未核 |
| F1-14 | R-135 | 不修 | X-22 | 读屏用户分不清工具成功还是失败，也听不到新消息 | `web/src/components/transcript/Transcript.tsx`<br>`web/src/tool-render/ToolView.tsx` | 未核 |
| F1-15 | R-136 | 不修 | X-24 | `debug`、`ida` 列表写着“还有 N 项”，却没有办法看 | `web/src/tool-render/tools/debug.tsx`<br>`web/src/tool-render/tools/ida.tsx` | 看过当前代码 |
| F1-16 | R-137 | 要修 | 4-12 | 自己运行的命令（`!` 开头）只显示一行，多行命令看不全也不能复制 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| F1-17 | R-138 | 不修 | X-24 | 不认识的消息和内容块直接消失，不留痕迹 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| F1-18 | R-139 | 要修 | 4-02 | 一段话里既有公式又有价格时，“$5 和 $10”变成公式 | `web/src/components/markdown/Markdown.tsx`<br>`web/src/components/markdown/schema.ts` | 文件自审查后没改过 |
| F1-19 | R-140 | 要修 | 4-09 | 引用的文件和发给助手的图片点不开，也看不到图 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| F1-20 | R-141 | 要修 | 4-13 | “上下文已压缩”只给短摘要，看不到真正留下的内容 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| F1-21 | R-142 | 要修 | 4-03 | 同样是图片，不同工具里大小差很多，长图缩成一条 | `web/src/tool-render/tool-render.css` | 文件自审查后没改过 |
| F1-22 | R-143 | 要修 | 10-04 | 子 agent 的记录读取失败时，整页写“还没有消息” | `web/src/pages/SubagentPage.tsx` | 看过当前代码 |
| F1-23 | R-144 | 不修 | X-22 | `render_ui` 图表的数据读屏读不到 | `web/src/components/view/ChartView.tsx` | 文件自审查后没改过 |
| F1-24 | R-145 | 要修 | 1-02 | 工具卡里有些正文用了装饰色，淡得看不清 | `web/src/tool-render/tool-render.css` | 文件自审查后没改过 |
| F1-25 | R-146 | 要修 | 10-09 | 手机上卡片里的网址和路径被截断，没有办法看全 | `web/src/tool-render/tool-render.css`<br>`web/src/tool-render/tools/browser.tsx` | 未核 |
| F1b-01 | R-147 | 要修 | 10-01 | 右栏和子 agent 页的标题都写「task」，分不清谁是谁 | `web/src/components/thread/Dialogs.tsx`<br>`web/src/components/thread/InfoPanel.tsx`<br>`web/src/pages/SubagentPage.tsx` | 看过当前代码 |
| F1b-02 | R-148 | 要修 | 10-02 | 16 个子 agent 在跑，折叠行却写「后台 1 个在跑」 | `web/src/state/jobs.ts`<br>`web/src/tool-render/facts.ts` | 文件自审查后没改过 |
| F1b-03 | R-149 | 要修 | 10-03 | 子 agent 和主对话的调用编号相同时，主对话的卡片显示成子 agent 的结果 | `web/src/state/transcript.ts` | 文件自审查后没改过 |
| F1b-04 | R-150 | 要修 | 10-06 | 用户自己按「中断」，正在跑的命令被记成「失败」 | `web/src/tool-render/ToolView.tsx`<br>`web/src/tool-render/facts.ts` | 文件自审查后没改过 |
| F1b-05 | R-151 | 要修 | 10-07 | 回合下方写「耗时 56ms」，上方却写「已工作 7 秒」 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| F1b-06 | R-036 | 要修 | 5-08 | 打开线程时把界面从不使用的命令轨迹整份下载 | `internal/realtime/hub.go`<br>`internal/threads/entries.go` | 未核 |
| F1b-07 | R-152 | 要修 | 10-05 | 视图被拒绝时，用户看不到内容也看不到原因，agent 收到的提示还是错的 | `schema/view-tools.json`<br>`web/src/tool-render/tools/render-view.tsx` | 文件自审查后没改过 |
| F1b-08 | R-153 | 要修 | 10-08 | 图表画不出来时让用户刷新，数据也看不到 | `web/src/components/view/ChartView.tsx`<br>`web/src/components/view/chart-config.ts` | 文件自审查后没改过 |
| F1b-09 | R-154 | 要修 | 10-08 | 图表超过 8 类时颜色重复，图例分不清 | `web/src/components/view/ChartView.tsx`<br>`web/src/components/view/chart-config.ts` | 文件自审查后没改过 |
| F1b-10 | R-155 | 要修 | 4-10 | 长线程回退到很早的位置再继续，重新打开后上文是空的，点「加载更早」没反应 | `web/src/pages/ThreadPage.tsx`<br>`web/src/state/stores.ts` | 未核 |
| F1b-11 | R-156 | 要修 | 10-09 | 手机上终端卡片的两字标签被压成竖排 | `web/src/tool-render/tool-render.css` | 文件自审查后没改过 |
| F1b-12 | R-157 | 要修 | 10-01 | 派出很多子 agent 时，每个都列两遍，卡片高 4600px | `web/src/tool-render/tools/task.tsx` | 文件自审查后没改过 |
| F1b-13 | R-158 | 不修 | X-25 | 视图里不能放自己生成的图片，图片打不开时也没有说明 | `schema/view-tools.json`<br>`web/src/components/view/blocks.tsx` | 文件自审查后没改过 |
| F2-01 | R-159 | 要修 | 3-05 | 点「中断」后，排队的消息既不执行也不退回，一直挂着「排队中」 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/QueueBar.tsx` | 看过当前代码 |
| F2-02 | R-160 | 要修 | 3-01 | 有排队消息时，在空输入框按一下回车，会直接打断正在进行的工作 | `web/src/components/composer/Composer.tsx` | 看过当前代码 |
| F2-03 | R-161 | 要修 | 3-02 | `!命令` 和 `$ 代码` 一发送就清空输入框，发送失败时原文丢失；带着的附件也被静默移除 | `web/src/components/composer/Composer.tsx` | 看过当前代码 |
| F2-04 | R-162 | 要修 | 6-01 | 设置了「Ctrl/⌘+Enter 发送」，首页按回车仍会直接新建线程 | `web/src/lib/composer.ts`<br>`web/src/pages/HomePage.tsx` | 看过当前代码 |
| F2-05 | R-163 | 要修 | 6-02 | 首页的执行位置、项目、模型选择，离开一下就全部重置，写好的文字却还在 | `web/src/pages/HomePage.tsx`<br>`web/src/state/composer-drafts.ts` | 看过当前代码 |
| F2-06 | R-164 | 要修 | 3-03 | 附件上传途中切到别的线程，文件就丢了，「#1」占位还留着，发出去也没有提示 | `web/src/components/composer/AttachmentStrip.tsx`<br>`web/src/components/composer/attachments-core.tsx` | 看过当前代码 |
| F2-07 | R-165 | 要修 | 3-07 | 附件上传失败只写「HTTP 500」，不能重试；多选超出上限时不说漏了哪几个 | `web/src/components/composer/AttachmentStrip.tsx`<br>`web/src/components/composer/attachments-core.tsx` | 未核 |
| F2-08 | R-166 | 要修 | 2-01 | 输入框下的红字：旧错误不消失，还会盖住新错误；首页断网时是英文 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/ui/primitives.tsx`<br>`web/src/pages/HomePage.tsx` | 未核 |
| F2-09 | R-167 | 要修 | 3-04 | 断线时点「中断」、删除或清空排队消息，点了没反应，重连后也没生效 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/QueueBar.tsx` | 未核 |
| F2-10 | R-168 | 要修 | 1-01 | 发送较慢时，输入框和按钮毫无变化，看不出已经在发 | `web/src/components/composer/Composer.tsx` | 未核 |
| F2-11 | R-169 | 要修 | 3-08 | 加附件、粘贴长文、补全命令之后，撤销没有反应，重做会把旧文字再插一遍 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/composer/useComposerTokens.tsx` | 未核 |
| F2-12 | R-170 | 要修 | 6-03 | 首页输入框固定 4 行，写长一点就看不到开头，也没有「放大编辑」和图片标注 | `web/src/components/composer/Composer.tsx`<br>`web/src/pages/HomePage.tsx` | 看过当前代码 |
| F2-13 | R-171 | 要修 | 7-01 | agent 提问时直接在输入框打字回答，提问会被标成红色「1 步失败／已取消」 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/UiRequestCard.tsx` | 未核 |
| F2-14 | R-172 | 要修 | 6-06 | 右栏关掉后，刷新又自动打开；1200 宽的窗口里对话只剩 460px | `web/src/lib/viewport.ts`<br>`web/src/state/ui.ts` | 未核 |
| F2-15 | R-173 | 要修 | 6-07 | 线程「更多操作」有 20 项平铺，只露出前 10 项，分叉、导出、删除要滚动才看得到 | `web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/ui/Floating.tsx` | 未核 |
| F2-16 | R-174 | 要修 | N-04 | 输入框下排着 7 个没有文字的图标，有的连提示都是英文内部叫法 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/thread/ModeBar.tsx` | 未核 |
| F2-17 | R-175 | 要修 | 1-09 | 首页的执行位置、项目弹层不能用方向键，读屏听不出选中了哪项，位置也离按钮很远 | `web/src/components/ui/PickerPopover.tsx`<br>`web/src/pages/HomePage.tsx` | 未核 |
| F2-18 | R-176 | 要修 | 6-04 | 手机首页看不到用的是哪个模型、跑在哪台机器，只有两个圆形图标 | `web/src/components/composer/PillButton.tsx`<br>`web/src/pages/HomePage.tsx` | 未核 |
| F2-19 | R-177 | 要修 | 2-10 | 手机上通知横幅盖住线程页头 6 秒，标题和视图按钮点不到 | `web/src/components/notify/NotificationToasts.tsx` | 文件自审查后没改过 |
| F2-20 | R-178 | 要修 | 3-11 | 附件卡的删除按钮盖住文件名，粘贴占位的图标压住前一个字 | `web/src/components/composer/AttachmentStrip.tsx`<br>`web/src/components/composer/useComposerTokens.tsx` | 文件自审查后没改过 |
| F2-21 | R-179 | 要修 | 3-11 | 把多行内容换成更长的单段后，输入框不缩回去 | `web/src/components/composer/Composer.tsx` | 未核 |
| F2-22 | R-180 | 不修 | X-23 | 草稿到几千字时，低性能设备上打字开始发涩 | `web/src/components/composer/TokenHighlight.tsx` | 文件自审查后没改过 |
| F2-23 | R-181 | 要修 | 1-05 | 排队条在手机上难点，拖动排序没有键盘和读屏的替代方式 | `web/src/components/thread/QueueBar.tsx` | 未核 |
| F2-24 | R-043 | 要修 | 3-07 | 每条消息最多 20 个附件，超出的直接不收 | `internal/attachments/attachments.go`<br>`internal/threads/agent.go`<br>`schema/openapi.yaml`<br>`web/src/lib/attachments.ts` | 未核 |
| F2-25 | R-182 | 要修 | 3-12 | 常用语限 120 字、50 条，而且只有前 4 条能在输入框看到 | `internal/composer/composer.go`<br>`internal/composer/text.go`<br>`web/src/components/composer/SuggestionStrip.tsx`<br>`web/src/lib/composer-suggestions.ts` | 文件自审查后没改过 |
| F2-26 | R-183 | 要修 | 3-12 | 选区快捷动作最多 12 个 | `internal/api/selection_actions.go`<br>`web/src/components/settings/SelectionActionsSettings.tsx` | 文件自审查后没改过 |
| F2-27 | R-184 | 不修 | X-23 | 输入以 `!`、`$`、`?`、`->` 开头时不提示会怎样处理；首页又完全不认这些前缀 | `web/src/components/composer/Composer.tsx`<br>`web/src/lib/composer.ts` | 未核 |
| F2-28 | R-185 | 要修 | 8-10 | 文档写着“首页新建输入框不同步”，实际早已同步 | `docs/features.md` | 未核 |
| F2-29 | R-057 | 已修 | D-11 | 环境或 agent 启动失败时，只给一段英文原文和「重试」 | `web/src/components/thread/EnvBanner.tsx` | 看过当前代码 |
| F3-01 | R-186 | 先不做 | N-01 | 用 API Key 或兼容接口接模型，只能手写 `models.yml` | `web/src/pages/settings/AgentConfigSettings.tsx`<br>`web/src/pages/settings/ProviderLoginsSettings.tsx` | 文件自审查后没改过 |
| F3-02 | R-187 | 要修 | 9-02 | 「日上限」「月上限」不限制任何东西，设了以后默认连提醒也没有 | `web/src/pages/settings/BudgetSettings.tsx` | 文件自审查后没改过 |
| F3-03 | R-188 | 要修 | 9-03 | 「全局助手」页的设置对所有 Bot 生效，页面没有说 | `internal/coord/profile.go`<br>`internal/coord/settings.go`<br>`web/src/pages/settings/AssistantSettings.tsx` | 未核 |
| F3-04 | R-189 | 要修 | N-06 | 专职 Bot 不能单独选模型 | `schema/openapi.yaml`<br>`web/src/pages/settings/BotsSettings.tsx` | 未核 |
| F3-05 | R-190 | 要修 | N-02 | 同一个全局助手有两个设置页 | `web/src/pages/settings/AssistantSettings.tsx` | 文件自审查后没改过 |
| F3-06 | R-191 | 要修 | N-02 | 「助手与 Agent」一组 14 项，混了四类东西 | `web/src/lib/context-menu/registry.ts`<br>`web/src/pages/settings/registry.ts`<br>`web/src/tool-render/registry.ts` | 文件自审查后没改过 |
| F3-07 | R-192 | 要修 | N-02 | 让 Bot 登录网站：入口分在三处，建完登录态没有下一步 | `web/src/pages/settings/BrowserProfilesSettings.tsx`<br>`web/src/pages/settings/OnePasswordSettings.tsx` | 文件自审查后没改过 |
| F3-08 | R-193 | 先不做 | N-01 | MCP 页不能添加服务器，只能手写 `mcp.json` | `web/src/pages/settings/McpServersSettings.tsx` | 文件自审查后没改过 |
| F3-09 | R-194 | 要修 | 9-09 | 进入靠后的分区时，左侧导航不会滚到当前项 | `web/src/pages/SettingsPage.tsx`<br>`web/src/pages/settings/SettingsNav.tsx` | 文件自审查后没改过 |
| F3-10 | R-195 | 要修 | 9-06 | 设置搜索漏掉大量内容，也不支持键盘直达 | `web/src/lib/settings-index.ts`<br>`web/src/pages/settings/SettingsNav.tsx` | 文件自审查后没改过 |
| F3-11 | R-196 | 要修 | 9-06 | 命令面板搜不到具体设置，两处搜索都搜不到项目设置 | `web/src/components/palette/CommandPalette.tsx` | 文件自审查后没改过 |
| F3-12 | R-197 | 要修 | N-02 | 全局密钥和项目密钥互不指引，名称和操作方式也不同 | `web/src/pages/projects/settings/SecretsTab.tsx`<br>`web/src/pages/settings/SecretsSettings.tsx` | 未核 |
| F3-13 | R-198 | 要修 | 9-07 | GitHub 审计表的「操作」列只有 20–30px 宽，页面被撑到 12832px 高 | `web/src/pages/settings/GitHubSettings.tsx` | 文件自审查后没改过 |
| F3-14 | R-199 | 要修 | 9-10 | 手机上记忆页的模型选择框超出屏幕 | `web/src/pages/settings/agent/memory/ModelsCard.tsx` | 文件自审查后没改过 |
| F3-15 | R-200 | 要修 | 9-01 | 6 个多字段弹窗按 Esc 会直接丢掉已填内容 | `web/src/pages/settings/AccessTokensSettings.tsx`<br>`web/src/pages/settings/BudgetSettings.tsx`<br>`web/src/pages/settings/GitHubSettings.tsx`<br>`web/src/pages/settings/McpOAuthSettings.tsx`<br>`web/src/pages/settings/ProxyEditDialog.tsx` 等 | 文件自审查后没改过 |
| F3-16 | R-201 | 要修 | N-02 | 保存方式有四种，同一页里也混着用，而且多数没有「已保存」反馈 | `web/src/pages/settings/BudgetSettings.tsx`<br>`web/src/pages/settings/ResearchCard.tsx`<br>`web/src/pages/settings/ServerSettings.tsx`<br>`web/src/pages/settings/agent/RolesPage.tsx` | 未核 |
| F3-17 | R-106 | 要修 | 2-01 | 读取失败时显示英文原文，绝大多数分区没有重试 | `web/src/components/ui/primitives.tsx` | 看过当前代码 |
| F3-18 | R-202 | 要修 | 2-02 | 读取失败时，自动化页同时说「还没有定时任务」「还没有操作记录」 | `web/src/pages/settings/AutomationsSettings.tsx` | 文件自审查后没改过 |
| F3-19 | R-203 | 要修 | 11-09 | 新实例第一次配模型就提示「2 个会话需重启」，说明还对不上 | `internal/threads/apply.go`<br>`web/src/components/settings/ApplyStatusBanner.tsx` | 文件自审查后没改过 |
| F3-20 | R-204 | 要修 | N-02 | 设置、运行记录和数据管理堆在同一页，单页最长近 6000px | `web/src/pages/settings/AssistantSettings.tsx`<br>`web/src/pages/settings/BotsSettings.tsx`<br>`web/src/pages/settings/GateSettings.tsx`<br>`web/src/pages/settings/InputSettings.tsx`<br>`web/src/pages/settings/agent/MemoryPage.tsx` | 文件自审查后没改过 |
| F3-21 | R-205 | 先不做 | N-07 | 没有免打扰时段；浏览器和手机推送不能选「什么事才通知我」 | `web/src/pages/settings/NotificationsSettings.tsx` | 文件自审查后没改过 |
| F3-22 | R-206 | 先不做 | N-01 | 几项界面已经提到的配置，只能改文件 | `internal/config/config.go`<br>`web/src/lib/omp-config.ts` | 文件自审查后没改过 |
| F3-23 | R-085 | 要修 | 1-02 | 浅色主题下，警告、成功等标签和提示文字对比度不足 | `web/src/components/ui/data.tsx` | 文件自审查后没改过 |
| F3-24 | R-207 | 要修 | 1-07 | 字段说明被截断，触屏上没有办法看全 | `web/src/components/ui/workbench.tsx` | 文件自审查后没改过 |
| F3-25 | R-208 | 要修 | 9-08 | 「控制面」页把 0 用成七种意思 | `web/src/pages/settings/ServerSettings.tsx` | 未核 |
| F3-26 | R-209 | 要修 | N-02 | 项目设置和全局设置是两套界面语言 | `web/src/pages/projects/settings/AgentTab.tsx`<br>`web/src/pages/projects/settings/EnvironmentTab.tsx`<br>`web/src/pages/projects/settings/GitHubTab.tsx`<br>`web/src/pages/projects/settings/LinkedTab.tsx`<br>`web/src/pages/projects/settings/OverviewTab.tsx` 等 | 文件自审查后没改过 |
| F3-27 | R-210 | 要修 | N-02 | 记忆没配置时，整页 3120px 几乎都是用不了的内容 | `web/src/pages/settings/agent/MemoryPage.tsx` | 文件自审查后没改过 |
| F3-28 | R-211 | 要修 | 11-10 | 记忆的输出语言写死为简体中文 | `internal/memory/envfile.go`<br>`internal/memory/hindsight.go` | 未核 |
| F3-29 | R-212 | 要修 | 1-10 | 预算弹窗里预警线填错，保存变灰但不说原因 | `web/src/pages/settings/BudgetSettings.tsx` | 文件自审查后没改过 |
| F3-30 | R-213 | 要修 | 9-11 | 文案里还在用旧的设置名称 | 见原报告 | 未核 |
| F3-31 | R-214 | 要修 | 9-10 | 手机和窄屏上的三处小裁切与返回问题 | `web/src/pages/SettingsPage.tsx`<br>`web/src/pages/settings/CoordinatorAbout.tsx`<br>`web/src/pages/settings/agent/ssh/HostsCard.tsx` | 文件自审查后没改过 |
| F3-32 | R-215 | 要修 | 1-11 | 输入框的固定宽度不起作用 | `web/src/components/ui/primitives.tsx` | 未核 |
| F3-33 | R-114 | 要修 | 2-09 | 图标重复，难以靠图标分辨 | `web/src/lib/context-menu/registry.ts`<br>`web/src/pages/settings/registry.ts`<br>`web/src/tool-render/registry.ts` | 文件自审查后没改过 |
| F3-34 | R-216 | 要修 | 9-11 | 「新增」这个动作有五种叫法 | `docs/design/web-guidelines.md` | 未核 |
| F3-35 | R-217 | 要修 | 9-11 | 「配置文件」页的生效范围写错 | `web/src/pages/settings/AgentConfigSettings.tsx` | 文件自审查后没改过 |
| F3-36 | R-218 | 要修 | 9-11 | 「供应商」和「Provider」指两种东西 | `web/src/components/layout/more-entries.ts`<br>`web/src/pages/settings/ComputeSettings.tsx` | 文件自审查后没改过 |
| F3-37 | R-219 | 要修 | 9-09 | 切换分区后标签页标题不变，后退会丢失滚动位置 | `web/src/pages/SettingsPage.tsx` | 文件自审查后没改过 |
| F3-38 | R-220 | 要修 | 11-08 | 1Password 登录失败后，Secret Key 和主密码要全部重填 | `web/src/pages/settings/OnePasswordSettings.tsx` | 文件自审查后没改过 |
| F3-39 | R-117 | 要修 | 2-07 | 归档 Bot 可以随时恢复，仍要弹窗确认 | `web/src/pages/settings/BotsSettings.tsx` | 文件自审查后没改过 |
| F3-40 | R-221 | 要修 | 9-12 | 同一条警告重复或常驻 | `web/src/pages/settings/OnePasswordSettings.tsx`<br>`web/src/pages/settings/agent/ExtensionsPage.tsx`<br>`web/src/pages/settings/agent/PromptsPage.tsx` | 文件自审查后没改过 |
| J1-01 | R-222 | 要修 | 11-03 | 密码、验证码、恢复码、初始化链接被拒，都显示「登录已失效，请重新登录」 | `internal/auth/password.go`<br>`internal/auth/recovery.go`<br>`internal/auth/webauthn.go`<br>`internal/coord/recovery.go`<br>`web/src/components/ui/primitives.tsx` | 看过当前代码 |
| J1-02 | R-223 | 要修 | 11-07 | 还没初始化时，网页不说明该去哪里 | `web/src/i18n/locales/zh-CN.json`<br>`web/src/pages/AuthPages.tsx` | 未核 |
| J1-03 | R-224 | 要修 | 11-05 | 恢复码页一刷新就永久看不到，还掉进“重新注册”页 | `web/src/pages/AuthPages.tsx` | 文件自审查后没改过 |
| J1-04 | R-225 | 要修 | 11-03 | 取消 Passkey 后显示一段英文技术说明 | `web/src/pages/AuthPages.tsx` | 文件自审查后没改过 |
| J1-05 | R-226 | 要修 | 11-10 | 英文用户登录前是英文，登录后整站变中文 | `internal/store/migrations/0063_owner_language.sql`<br>`web/src/api/language-queries.ts` | 文件自审查后没改过 |
| J1-06 | R-024 | 要修 | 11-01 | 没配模型就发消息，线程一直“运行中”，停不下来，刷新后变空白 | `internal/threads/agent.go`<br>`internal/threads/live.go` | 未核 |
| J1-07 | R-227 | 要修 | 11-02 | 首次进入首页，没有任何“先接算力、再接模型”的引导 | `internal/api/server_orbs.go`<br>`internal/orbs/service.go`<br>`web/src/components/model-picker/ModelPicker.tsx`<br>`web/src/pages/HomePage.tsx` | 未核 |
| J1-08 | R-228 | 已修 | D-17 | `models.yml` 少写一个字段也显示保存成功，模型却不出现，不说原因 | `internal/agentcfg/agentcfg.go`<br>`web/src/components/model-picker/ModelPicker.tsx`<br>`web/src/pages/settings/AgentConfigSettings.tsx` | 按 PR 对照 |
| J1-09 | R-229 | 要修 | 11-07 | 新建 provider 后只给一串令牌，不说怎么启动 | `web/src/i18n/locales/zh-CN.json`<br>`web/src/pages/settings/ComputeSettings.tsx` | 未核 |
| J1-10 | R-018 | 要修 | 11-04 | 初始化后第一眼是「允许助手联网？」，选「暂不允许」后每次打开页面都再问 | `web/src/components/consent/AiDataConsentGate.tsx` | 文件自审查后没改过 |
| J1-11 | R-230 | 已修 | D-18 | 环境还在准备时再发消息，第一轮一开始就全部报错退回 | `internal/threads/agent.go`<br>`web/src/components/composer/Composer.tsx` | 按 PR 对照 |
| J1-12 | R-034 | 要修 | 5-02 | 「共用当前 orb」分叉后，整段对话出现两遍，中间夹一段内部路径 | `internal/threads/threads.go` | 看过当前代码 |
| J1-13 | R-061 | 不修 | X-20 | 「连环境一起分叉」后 agent 起不来，点重试也没用 | `internal/threads/agent.go` | 未核 |
| J1-14 | R-044 | 先不做 | N-03 | 回退、编辑重发、重新生成都不还原文件，界面也不说 | `web/src/components/thread/RewindMode.tsx`<br>`web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| J1-15 | R-231 | 要修 | 7-01 | 提问卡上的「取消」会结束整轮，界面没有说明 | `web/src/components/thread/AskFormView.tsx`<br>`web/src/components/thread/UiRequestCard.tsx` | 未核 |
| J1-16 | R-232 | 要修 | 6-09 | 「改动」面板常常看不到真正的改动 | `web/src/components/changes/RunReview.tsx`<br>`web/src/i18n/locales/zh-CN.json` | 未核 |
| J1-17 | R-233 | 要修 | 7-04 | 标题没生成时，所有线程都叫「未命名线程」，侧栏、收件箱、通知里分不清 | `web/src/components/layout/ThreadsPane.tsx`<br>`web/src/components/layout/hover-card/cards.tsx`<br>`web/src/components/palette/CommandPalette.tsx`<br>`web/src/pages/InboxPage.tsx` | 文件自审查后没改过 |
| J1-18 | R-234 | 要修 | 7-03 | 归档后没有任何反馈，也没有撤销，正在跑的线程会直接从侧栏消失 | `web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/thread/thread-row-menu.tsx` | 看过当前代码 |
| J1-19 | R-235 | 要修 | 6-08 | “排队到这轮结束后再发”没有可见入口 | `web/src/components/composer/Composer.tsx` | 未核 |
| J1-20 | R-236 | 要修 | 7-05 | 同一侧栏有四个不同的待办数字；出错的线程不写原因 | `web/src/components/layout/ThreadsPane.tsx`<br>`web/src/pages/InboxPage.tsx` | 文件自审查后没改过 |
| J1-21 | R-237 | 要修 | 7-08 | 重新生成后看不出有旧回答，只能去「会话树」里找 | `web/src/components/thread/Dialogs.tsx`<br>`web/src/components/transcript/MessageView.tsx` | 未核 |
| J1-22 | R-169 | 要修 | 3-03 | 误删附件后按撤销，「#1」占位回来了，文件却没回来，照样能发出去 | `web/src/components/composer/useComposerTokens.tsx` | 文件自审查后没改过 |
| J1-23 | R-238 | 要修 | 7-06 | 在已归档的线程里继续发消息，线程仍留在归档里 | `internal/threads/agent.go`<br>`web/src/components/layout/ThreadsPane.tsx` | 未核 |
| J1-24 | R-129 | 要修 | 4-04 | 模型报错只有状态码和原文；自动重试时同一错误反复堆叠 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| J1-25 | R-239 | 要修 | 7-08 | 误点中断后没有「继续」 | `web/src/components/transcript/MessageView.tsx` | 文件自审查后没改过 |
| J1-26 | R-240 | 要修 | 6-07 | 几处小文案和显示问题 | `web/src/components/attention/Waited.tsx`<br>`web/src/components/thread/InfoPanel.tsx`<br>`web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/thread/thread-row-menu.tsx`<br>`web/src/lib/format.ts` 等 | 未核 |
| J1-27 | R-241 | 要修 | 3-03 | 附件加入失败后仍能直接发送，消息会悄悄丢下这个文件 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/composer/attachments-core.tsx`<br>`web/src/pages/HomePage.tsx` | 未核 |
| J2-01 | R-242 | 已修 | D-19 | 流式输出时正文停住不动，直到这段输出结束才一次补全 | `web/src/components/transcript/smooth-text.ts` | 按 PR 对照 |
| J2-02 | R-243 | 已修 | D-20 | 环境突然死掉后提交的回答被吞掉，页面却显示已受理 | `internal/orbs/unlinked.go`<br>`internal/threads/agent.go`<br>`web/src/realtime/socket.ts` | 按 PR 对照 |
| J2-03 | R-230 | 已修 | D-18 | 多人或多设备同时发消息，其中一条被英文报错退回 | `internal/threads/agent.go`<br>`web/src/components/composer/Composer.tsx`<br>`web/src/state/actions.ts` | 按 PR 对照 |
| J2-04 | R-244 | 不修 | X-32 | 两端同时回答提问，没被采用的一方得不到任何说明 | `internal/threads/agent.go`<br>`web/src/realtime/socket.ts` | 未核 |
| J2-05 | R-245 | 不修 | X-32 | 线程在别处被删除后，这一端仍像能用，还写「agent 已退出，等待重启…」 | `web/src/components/composer/Composer.tsx`<br>`web/src/components/transcript/WorkingFooter.tsx` | 看过当前代码 |
| J2-06 | R-246 | 要修 | 3-09 | 断网时发的消息和回答，恢复后要逐个手动重发 | `web/src/components/composer/Composer.tsx`<br>`web/src/pages/HomePage.tsx`<br>`web/src/realtime/socket.ts` | 未核 |
| J2-07 | R-247 | 要修 | 8-08 | 控制面每次正常停止都要等 10 秒，每次升级都多断一段时间 | `internal/jobs/jobs.go`<br>`internal/server/listen.go` | 看过当前代码 |
| J2-08 | R-248 | 要修 | 11-06 | 登录过期时正在打字会被直接踢到登录页，没有说明；其他标签页也不会自动回来 | `web/src/components/layout/AppShell.tsx` | 文件自审查后没改过 |
| J2-09 | R-129 | 要修 | 4-04 | 输出中途断开后已自动接着写完，对话里却永久留下红色英文报错 | `web/src/components/transcript/MessageView.tsx`<br>`web/src/state/thread-reducer.ts` | 未核 |
| J2-10 | R-249 | 要修 | 5-09 | 界面写「重试 1/10」，实际已请求十几次；最多会发 66 次，前 25 秒没有任何提示 | `web/src/state/thread-reducer.ts` | 未核 |
| J2-11 | R-250 | 不修 | X-04 | 排队消息明明还没轮到，却被说成「无法确认有没有送达」，要逐条手动处理 | `internal/threads/outbox.go` | 未核 |
| J2-12 | R-251 | 要修 | 5-09 | 模型一直不回应时，15 分钟内页面没有任何说明，之后还会再等一轮 | `web/src/components/transcript/WorkingFooter.tsx` | 未核 |
| J2-13 | R-252 | 要修 | 2-01 | 控制面磁盘写满时，只说「内部错误」或英文原文，事先也没有预警 | `internal/health/health.go` | 文件自审查后没改过 |
| J2-14 | R-253 | 不修 | X-01 | 写库失败一次，「已完成」通知就永久丢失 | `internal/notify/notify.go` | 未核 |
| J2-15 | R-254 | 要修 | 5-01 | 环境在准备途中死掉，要等满 2 分钟，再看英文原因并手动重试 | `web/src/components/thread/EnvBanner.tsx` | 看过当前代码 |
| J2-16 | R-255 | 不修 | X-20 | 进程型供应端上，真实 Core 无法恢复已回收的环境，这条路径因此没有端到端验证 | `internal/orbdrt/swapprobe.go`<br>`internal/providerrt/process.go` | 未核 |
| CA-01 | R-256 | 已修 | D-21 | 环境没了，静默换成空环境（实测） | `internal/orbs/service.go`<br>`internal/providerrt/docker.go`<br>`internal/orbs/unlinked.go` | 按 PR 对照 |
| CA-02 | R-257 | 已修 | D-21 | `dead` 容器里还能取的文件被删（Docker 实测，Firecracker 代码） | `internal/providerrt/docker.go`<br>`internal/providerrt/firecracker.go` | 按 PR 对照 |
| CA-03 | R-258 | 已修 | D-21 | Docker 数据目录不对，也当成丢失（实测） | `internal/providerrt/docker.go` | 按 PR 对照 |
| CA-04 | R-259 | 已修 | D-22 | 丢失后不写回对话，不重新克隆，不跑 setup（实测） | `internal/orbs/link.go`<br>`internal/orbdrt/setup.go`<br>`internal/threads/workspace.go` | 按 PR 对照 |
| CA-05 | R-260 | 要修 | W-01 | 没推送的代码没有副本（实测） | `internal/orbdrt/turnstore.go` | 未核 |
| CA-06 | R-261 | 要修 | W-01 | `local://`、大输出、旁问记录没有副本（前两项实测，旁问代码） | `internal/orbdrt/tailer.go` | 未核 |
| CA-07 | R-262 | 已修 | D-23 | 环境里改的全局设置被覆盖，新建的技能到不了别的环境（实测） | `docs/protocol.md` | 按 PR 对照 |
| CA-08 | R-263 | 不修 | X-16 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| CA-09 | R-264 | 不修 | X-26 | aside 没适配（实测） | `web/src/state/thread-reducer.ts` | 未核 |
| CA-10 | R-265 | 不修 | X-26 | 命令行把终端专用命令当普通文字（2 条实测，其余代码） | `cmd/oryn/attach.go`<br>`web/src/lib/slash.ts` | 未核 |
| CA-11 | R-266 | 不修 | X-26 | 预约提示词没适配，冻结时不触发（触发实测，冻结代码） | `internal/threads/service.go` | 未核 |
| CA-12 | R-267 | 不修 | X-26 | /todo 改完，页面清单不马上刷新 | 见原报告 | 未核 |
| CA-13 | R-268 | 不修 | X-26 | 658 项设置大多只能手写配置 | 见原报告 | 未核 |
| CA-14 | R-269 | 不修 | X-21 | Core 新增能力没有信号 | 见原报告 | 未核 |
| CA-15 | R-270 | 已修 | D-21 | Docker 停着时约 0.1 秒就标失败 | 见原报告 | 按 PR 对照 |
| CO-01 | R-271 | 要修 | W-02 | #420 首轮 1：技能开启的新回合被当成旧回合 | `internal/threads/outbox.go` | 未核 |
| CO-02 | R-272 | 要修 | W-02 | #420 首轮 2：没执行的同文消息占用后一次的记录 | `internal/threads/outbox.go` | 未核 |
| CO-03 | R-273 | 要修 | W-02 | #420 首轮 3：读库失败被当成回合中断 | `internal/threads/outbox.go` | 未核 |
| CO-04 | R-274 | 要修 | W-02 | #425 首轮 1：停机超过 12 小时漏投 | `internal/coord（分支 tern/space-messages）` | 未核 |
| CO-05 | R-275 | 要修 | W-02 | #425 首轮 2：结算失败堵住后续消息 | `internal/coord（分支 tern/space-messages）` | 未核 |
| CO-06 | R-276 | 要修 | W-02 | #425 首轮 3：删除发件方后已受理的答复消失 | `internal/coord（分支 tern/space-messages）` | 未核 |
| CO-07 | R-277 | 要修 | W-02 | #425 首轮 4：归档与投递同时发生 | `internal/coord（分支 tern/space-messages）` | 未核 |
| CO-08 | R-278 | 要修 | W-02 | #420 复核 1：清空一个队列时误标另一个队列没执行 | `internal/threads/outbox.go` | 未核 |
| CO-09 | R-279 | 要修 | W-02 | #420 复核 2：回报刚入队就销登记，重启会漏 | `internal/threads/outbox.go` | 未核 |
| CO-10 | R-280 | 要修 | W-02 | #420 复核 3：无法确认的投递被当成没送达 | `internal/threads/outbox.go` | 未核 |
| CO-11 | R-281 | 要修 | W-02 | #425 复核 1：续投被拒后去重键没清，后续卡住 | `internal/coord（分支 tern/space-messages）` | 未核 |
| CO-12 | R-282 | 要修 | W-02 | #425 复核 2：重启后「没执行」不再重试 | `internal/coord（分支 tern/space-messages）` | 未核 |
| CO-13 | R-276 | 要修 | W-02 | #425 复核 3：兼有答复和新请求的消息被删 | `internal/coord（分支 tern/space-messages）` | 未核 |
| K3AAWZ | R-283 | 已修 | D-14 | 压力提醒、Agent申请换配置 | 见原报告 | 按 PR 对照 |
| P3PAXN | R-284 | 不修 | X-15 | 桌面多屏同时启动 Chromium 时 devtoolsPortArg 释放后的临时端口可能被另一块屏选中，导致其中一块启动失败（cubic… | `internal/orbdrt/desktop.go` | 未核 |
| PWMG2M | R-285 | 不修 | X-15 | 出口代理「测试」得到新出口 IP 后 resendProxyUsers 逐个同步下发，某个 orb 不可达时可拖慢测试请求最多 10 秒；比… | `internal/browserproxy/apply.go` | 未核 |
| FYQBNC | R-286 | 不修 | X-37 | PR#16 小尾巴：features.md 的「不出警告条」限定为有 user namespace 的 orb（无沙箱仍会传 --no-sa… | `docs/features.md`<br>`docs/tern-parity/features.md`<br>`dev/orynd.yaml` | 未核 |
| HQTQJN | R-287 | 不修 | X-37 | CI ios-sim (push) 推送探针不稳定：新建模拟器上系统通知授权框偶尔不出现，P1 钩子/challenge 判失败（PR #2… | 见原报告 | 未核 |
| 31K23C | R-287 | 不修 | X-37 | CI ios-sim (push) 第 1 轮偶发「新建模拟器上系统通知授权框没出现」，按 web/src-tauri/ci/ios-pus… | `web/src-tauri/ci/ios-push-check.sh` | 未核 |
| 6390YB | R-288 | 不修 | X-17 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| 3PNZ0C | R-289 | 不修 | X-37 | iOS 模拟器端到端（ios-sim e2e）偶发失败：2026-12-15 在 PR #83（HeaderE2ETests h-menu「… | 见原报告 | 未核 |
| DKMSB5 | R-290 | 不修 | X-15 | 排查 orbd 桌面浏览器正常关闭路径：internal/orbdrt 的 stopBrowserLocked 经 Browser.clos… | 见原报告 | 未核 |
| W5V1KB | R-291 | 不修 | X-37 | internal/threads TestSwapRollback/ok 偶发失败（swap_test.go:591 期望 done 实际 … | `internal/orbs/swap_test.go`<br>`internal/threads/swap_test.go` | 未核 |
| 2P0SJ0 | R-292 | 不修 | X-37 | internal/orbs TestPoolSetupFailureBackoff 偶发失败（pool_test.go:412 期望 1 项… | `internal/orbs/pool_test.go`<br>`internal/threads/pool_test.go` | 未核 |
| J82SS1 | R-293 | 不修 | X-37 | internal/orbdrt TestPortalStream 偶发空指针（CI run 49559957981，services_tes… | `internal/orbdrt/services_test.go`<br>`internal/orbs/services_test.go` | 未核 |
| MKR0K8 | R-294 | 不修 | X-37 | internal/threads TestBlobRefetchesFromReferencingWorkerOrb 偶发失败（blob_t… | `internal/threads/blob_test.go` | 未核 |
| 8QYF2T | R-295 | 不修 | X-37 | 截图脚本 shots:all 在 main（e043a168）上有 7 组界面稳定失败：home-executor-boxes、deskto… | 见原报告 | 未核 |
| MXAQZR | R-296 | 已修 | D-24 | Core 在 rpc-ui 模式下向模型宣传 :::note/:::tabs/:::steps 等块语法（oryn-core system-… | `web/src/components/markdown/Markdown.tsx` | 看过当前代码 |
| 9C92RM | R-297 | 不修 | X-29 | MOSAIC 项目的 project-decisions 心智模型刷新在 mental_model_retraction_ops 阶段单次调… | 见原报告 | 未核 |
| ZZDYZV | R-298 | 要修 | 8-10 | 文档漂移：stay_silent 已在 M41 删除，docs/deploy.md:650、internal/coord/userdocs/… | `docs/deploy.md`<br>`internal/coord/userdocs/guide/automation/webhooks.md`<br>`docs/research/research-ProactiveMessaging.md`<br>`internal/coord/restricted.go` | 未核 |
| W036H6 | R-299 | 不修 | X-37 | web/src-tauri/ci/x86sim.sh 的 X86SIM_DEVICE 缺省值 iphone18pm 截图会报 fb2png:… | `web/src-tauri/ci/x86sim.sh` | 未核 |
| 9JXP0Q | R-300 | 不修 | X-34 | 全局助手主线消息 internal/coord/tell.go:221 仍按原始 Focused 标已看并抑制推送，窗口挂着但人已离开时可能… | `internal/coord/tell.go` | 未核 |
| 67HF6W | R-301 | 不修 | X-37 | cmd/oryn/orb_service_test.go 的 TestOrbServiceStartOutcomes 未隔离 ORYN_TH… | `cmd/oryn/orb_service_test.go` | 未核 |
| N0RG3W | R-302 | 不修 | X-28 | 文件树过滤框（T14）目前只在已加载（展开过）的目录里按文件名匹配；可考虑接 orb 端的文件名搜索，过滤时也能找到未展开目录里的文件 | 见原报告 | 未核 |
| DA0E1V | R-303 | 不修 | X-28 | T10 托盘菜单接入「下一个等我的线程」：web/src/lib/host.ts 目前没有网页可用的托盘菜单接口（只有 iOS 原生页头菜单… | `web/src/lib/host.ts` | 未核 |
| Z7J3V3 | R-304 | 不修 | X-37 | 核对 TestDesktopDevtoolsPortTakenNoCookieRestore 的隔离环境兼容性：main 3a4069e2 … | `internal/orbdrt/desktop_m8fix_test.go` | 未核 |
| 4JTQF2 | R-305 | 要修 | 10-09 | toolRender.meta.exit 的 zh-CN 文案仍是「exit {{code}}」（bash、terminal 等卡片共用），… | `web/src/tool-render/tools/terminal.test.tsx` | 未核 |
| XKDNEB | R-306 | 不修 | X-37 | PR #194 首轮 go-test (core) 的 internal/orbs/prebuild_test.go:423 TestPre… | `internal/orbs/prebuild_test.go` | 未核 |
| P7NH6V | R-307 | 不修 | X-28 | T02 本轮改动回看：子代理页（SubagentPage）的转录没挂 runChangesSlot，子代理回合没有改动芯片；回合脚注的完整「… | `web/src/components/transcript/Transcript.tsx` | 未核 |
| 4JY29T | R-308 | 不修 | X-15 | T03 引用边界：web/src/lib/run-changes.ts 的 toolPatchModel 用 rows.some(NUMBE… | `web/src/lib/run-changes.ts` | 未核 |
| 0A1ZRY | R-309 | 不修 | X-28 | 终端回滚搜索（T25，PR #206）只能用快捷键 Mod+F 呼出：纯触屏设备没有入口（触屏长按留给 xterm、命令面板打开时终端失焦，… | 见原报告 | 未核 |
| 5VWK7T | R-310 | 不修 | X-28 | 编辑卡片（web/src/tool-render/tools/edit.tsx 的 Result / FileSection）：Core 的… | `web/src/tool-render/tools/edit.tsx` | 未核 |
| 5CRYEX | R-311 | 不修 | X-37 | internal/orbdrt/gh_test.go TestSetupGhConfig 在已有 GH_CONFIG_DIR 的 orb 中… | `internal/orbdrt/gh_test.go` | 未核 |
| TAVA65 | R-312 | 不修 | X-34 | UiRequestCard 的提问倒计时（useCountdown）从卡片挂载时起算：切走线程再回来会重新从满时长倒数，可能比 Core 实… | 见原报告 | 未核 |
| F9YR79 | R-313 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| 84QN33 | R-314 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| CDTZPA | R-315 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| 2WA05J | R-316 | 不修 | X-37 | 偶发测试失败：internal/orbs/projsnap_test.go:451 TestProjectSnapshotImageMiss… | `internal/orbs/projsnap_test.go` | 未核 |
| 6KSAWT | R-317 | 要修 | 1-08 | ArchivePreview.tsx 与 GlyphPicker.tsx 的虚拟列表行高是写死的像素（ROW_PX / ROW），没有乘 t… | `web/src/components/files/preview/ArchivePreview.tsx`<br>`web/src/components/settings/GlyphPicker.tsx`<br>`web/src/components/files/preview/DataGrid.tsx` | 未核 |
| 2YE851 | R-318 | 不修 | X-37 | 偶发 CI 失败：android-smoke 第 3 步 host_share_sheet 后「15 秒内前台不是 Oryn（最后是 Cho… | 见原报告 | 未核 |
| J5TTD0 | R-311 | 不修 | X-37 | internal/orbdrt 的部分测试在 orb 里仍受宿主影响：TestRunnerWhoamiRejected 要用固定端口 781… | `docs/plan-m36-m39.md` | 未核 |
| DAHHSW | R-319 | 要修 | 8-10 | 文档站 OrynDocSite 的 Space 页（guide/automation/spaces）需更新并重新生成 internal/co… | 见原报告 | 未核 |
| EFBXGD | R-320 | 要修 | 5-10 | 工作线程（orb / runner）的 load_tools 同样受 Core 19.7 起推迟声明工具的影响：提示缓存仍热时加载 arti… | 见原报告 | 未核 |
| MD9YAH | R-321 | 不修 | X-18 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| RCXKNS | R-322 | 不修 | X-29 | 全局助手选用 Google 系模型并加载 views 组后，render_ui 参数仍会被 Core 展开到 500 KB 以上且每个请求都… | `internal/orbdrt/assets/oryn-orb.ts` | 未核 |
| F811GQ | R-323 | 要修 | 5-09 | Core 的一次性小请求（title / task-label）在提供商持续返回 503 时没有冷却：每生成一个标签都先对同一模型试满 3 … | 见原报告 | 未核 |
| PDXF8S | R-324 | 不修 | X-37 | CI 的 go-windows-test 偶发卡住：2026-12-22 PR #292 的 run 51032916679 停在 go t… | 见原报告 | 未核 |
| RDZ4FK | R-325 | 不修 | X-37 | web 的 tsc --noEmit 内存占用已接近 Node 默认约 4GB 堆上限：main 15f17fe3 实测 3.6~3.8GB… | `.github/workflows/ci.yml` | 未核 |
| 473Z6P | R-326 | 要修 | 7-07 | 迟到的结果把人带走（ptd_01MAEH2Q2W9EC4QG3C9KJC87FT 的补充位置，2026-12-22 终审在 dev:mock… | `web/src/components/thread/ThreadHeader.tsx`<br>`web/src/components/space/SpaceDialog.tsx`<br>`web/src/components/thread/Dialogs.tsx`<br>`web/src/components/thread/thread-row-menu.tsx` | 未核 |
| 44PK8S | R-327 | 要修 | 6-05 | 线程页头标题被挤没：1440 宽、文字大小选「大」、右栏开在「文件」时标题只剩约 10px；1280 宽默认字号下为 0px（2026-12… | 见原报告 | 未核 |
| N85N3M | R-328 | 要修 | 1-02 | 无障碍小问题（2026-12-22 终审脚本实测）：文字提问卡 UiRequestCard 的输入框没有占位文字时没有可读名称；文件预览的「… | 见原报告 | 未核 |
| AKD3G3 | R-329 | 要修 | 9-05 | 手机 App（移动壳）里点通知或深链接时直接换页（AppShell.tsx 的 useHostOpen 对 host.mobile 跳过确认… | `web/src/components/layout/AppShell.tsx` | 未核 |
| D8DC4W | R-330 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| XBX87E | R-331 | 不修 | X-37 | internal/server 的真实 omp 用例夹具 newStopRig（e2e_stopturn_real_test.go）在高负载… | `internal/server/e2e_stopturn_real_test.go` | 未核 |
| EV38VN | R-332 | 要修 | 9-05 | 设置里失焦才保存的输入框（如后台研究每日上限 ResearchCard、关联仓库行 LinkedTab、Bot 回顾时间 BotRecapC… | 见原报告 | 未核 |
| 02K1W4 | R-333 | 不修 | X-37 | artifact-probe（probe:web-csp）偶发失败，main 也中：「触屏 文件预览：图片解码、Office…」在 main… | 见原报告 | 未核 |
| XQ02GB | R-334 | 不修 | X-15 | 快捷键：把 Ctrl+F 给别的动作后，终端聚焦时两个动作都不执行（跨作用域也让位，web/src/lib/actions.ts:361）。… | `web/src/lib/actions.ts` | 未核 |
| 3F6R8T | R-335 | 要修 | 6-10 | 手机导航与触控（2026-12-23 发版前复审，真实控制面实测）：在「完整对比」或「文件」面板按浏览器后退会离开线程而不是关面板；经侧栏换… | 见原报告 | 未核 |
| C8M74R | R-336 | 不修 | X-15 | 完整载入的文件跳到超过末行的行号时，静默选中末行、没有提示（CodeEditor.tsx 跳行处的 Math.min）。2026-12-23… | `web/src/components/editor/CodeEditor.tsx` | 未核 |
| EJ54VS | R-337 | 要修 | 9-05 | Bot 名字失焦即存，离开确认却说「离开后会丢失」，选离开后其实已保存；点链接离开后保存失败又没有提示（IdentitySettings.t… | `web/src/pages/settings/IdentitySettings.tsx` | 未核 |
| 702EWF | R-338 | 要修 | 2-10 | 手机上「视图」等菜单开着时关掉通知横幅，菜单会一起关（横幅的点击算作点菜单外面，NotificationToasts.tsx）。2026-1… | `web/src/components/notify/NotificationToasts.tsx` | 未核 |
| ENWZV6 | R-339 | 不修 | X-35 | 主会话排队消息的撤回改用稳定 id：现在按正文与图片数配对 get_queue 里的条目（internal/threads/withheld… | `internal/threads/withheld_delivery.go` | 未核 |
| 6ZR6BS | R-340 | 不修 | X-37 | artifact-probe（probe:web-csp）偶发失败：「打码：确认框开着时另一台又遮了一处，旧确认与重放都不生效」报「草稿没有… | `web/scripts/web-csp/redaction.ts` | 未核 |
| CSXCQA | R-341 | 不修 | X-15 | macOS runner：orbd 被强杀或崩溃后，旧 omp 可能与新 omp 短时间同时写同一个会话文件。触发条件：旧 omp 收尾完之… | 见原报告 | 未核 |
| 87H9D4 | R-342 | 不修 | X-37 | web 用例满载时偶发失败：web/src/pages/SettingsPage.test.tsx「设置 → agent 配置 > 用同一个… | `web/src/pages/SettingsPage.test.tsx` | 未核 |
| XYWPX8 | R-343 | 要修 | 3-10 | 「回到这里编辑」放回带图的消息时，正文里原来的 [Image #1] 这类占位原样留成普通文字，末尾又另加一套新的图片占位，发出去的编号和图… | `web/src/components/thread/rewind.ts` | 未核 |
| 1YCAKW | R-344 | 不修 | X-37 | TestSwapTransferStoppedSource 偶发失败，可能是真实竞态：停着的来源 orb 搬迁时，维护唤醒本不该在来源上拉起… | `internal/threads/transfer_test.go` | 未核 |
| NBPP70 | R-345 | 不修 | X-37 | internal/orbdrt TestDockerdReadyShutdown 偶发失败：断言都过，收尾报 TempDir RemoveA… | `internal/orbdrt/m11afix_test.go` | 未核 |
| AFGTZ6 | R-346 | 不修 | X-09 | 同一个全新 HOME 里几个 omp 同时首次启动，可能互相锁住 agent.db 而退出。实测 2026-12-23，真实 omp 19.… | 见原报告 | 未核 |
| 6S2276 | R-347 | 不修 | X-15 | Core（上游问题，oryn-core packages/coding-agent/src/exec/direnv.ts 的 loadSta… | 见原报告 | 未核 |
| VXE94H | R-348 | 要修 | 3-05 | 停止后的界面说明：消息已经进了主对话、模型还没开口就点停止时，界面只在消息下面显示「已中断」，没有说明这条会在下一轮被模型读到。/btw 旁… | `web/src/components/transcript/MessageView.tsx` | 未核 |
| 6A71NQ | R-349 | 已修 | D-32 | 上下文显示问题 | 见原报告 | 未核 |
| SMY128 | R-350 | 不修 | X-34 | 项目设置里只勾选、不写字（不可信凭据那张卡）时，刷新也会问「有没保存的内容」，与「只勾选不问」的约定不符（UntrustedCredenti… | `web/src/pages/projects/settings/UntrustedCredentialsCard.tsx` | 未核 |
| C81D1Z | R-351 | 不修 | X-34 | 已停在某条 Space 聊天 / 助手对话页时，从命令面板的对话内容结果点同一对话里较近（已加载）的消息：先定位到，随后又被拉回最底部（疑似… | 见原报告 | 未核 |
| ZC7VC6 | R-352 | 不修 | X-10 | artifact 评论：新评论已写进服务端但应答丢失时，评论框仍当作没发出，重发会多出一条相同的评论。步骤：写评论 → 提交时让服务端收下、… | `web/src/components/artifacts/ArtifactViewer.tsx`<br>`web/src/components/artifacts/CommentsPanel.tsx` | 未核 |
| 8ZK8XX | R-353 | 不修 | X-10 | 房间发言、artifact 评论回复、添加待办、Space 笔记：提交在途时离开（换页、关面板），成功后留在组件外的草稿不清，回来看到已经发… | `web/src/state/kept-drafts.ts` | 未核 |
| V9D4RT | R-354 | 要修 | 3-03 | Bot、Space 输入框：加图后刷新，附件条显示「只在另一台设备上」，图发不出去，只能移除重加。步骤：Bot 或 Space 对话里加一张… | `web/src/lib/composer-sync-state.ts` | 未核 |
| WEMTCM | R-355 | 不修 | X-10 | 提问的回答已被服务端收下、但应答丢失时，刷新后卡片仍说「没有提交」。步骤：提交回答，让服务端收下但应答不回来 → 刷新，看 AskSendS… | `web/src/components/thread/AskSendStatus.tsx`<br>`web/src/state/ask-send.ts` | 未核 |
| 4V0VQQ | R-200 | 要修 | 9-01 | SSH 主机、MCP 客户端、预算、OAuth 几个弹窗里写了内容后按浏览器后退 / 手机返回，不问就关掉、内容丢失（点取消与遮罩会问）。位… | `web/src/pages/settings/SecretsSettings.tsx` | 未核 |
| B57H08 | R-356 | 不修 | X-11 | 几个弹窗在等保存应答时又改了内容，成功后仍会直接关掉、丢掉后改的：McpAccessDialog.tsx、BoxDialogs.tsx（改名… | `web/src/components/assistant/McpAccessDialog.tsx`<br>`web/src/components/boxes/BoxDialogs.tsx`<br>`web/src/components/desktop/ProfileManageDialog.tsx`<br>`web/src/components/room/RoomDialogs.tsx`<br>`web/src/pages/projects/settings/LinkedTab.tsx` 等 | 未核 |
| NF1YKV | R-200 | 要修 | 9-01 | 写到一半时没有保护的弹窗小项：定时与新建空间的「取消」按钮不确认就丢掉长内容；只改了 Webhook 签名密钥时后退、Esc 不问；新建房间… | `web/src/components/schedule/ScheduleDialog.tsx`<br>`web/src/components/schedule/ScheduleWebhook.tsx`<br>`web/src/components/space/SpaceDialog.tsx`<br>`web/src/components/room/RoomDialogs.tsx`<br>`web/src/components/workitems/WorkItemDialog.tsx` | 未核 |
| D9B01T | R-357 | 不修 | X-11 | 弹窗仍渲染在列表项 / 面板里，数据变化或换面板标签时写到一半会丢：FollowUpsDialog 的 TopicEditor（话题在别处被… | `web/src/components/layout/ShellDialogs.tsx` | 未核 |
| NJ3BK0 | R-358 | 不修 | X-11 | 编辑项目待办时保存失败（断网、502），刚改的文字随乐观更新一起回滚，编辑框已经关掉，找不回来。步骤：项目待办 → 编辑一条 → 改文字 →… | `web/src/components/project-todos/ProjectTodoList.tsx`<br>`web/src/api/project-todos-queries.ts` | 未核 |
| 08R630 | R-359 | 已修 | D-26 | 受限主线停掉后可能不再启动（未查实），以及迟到收件的完整处理，都留到下一版。 一、现象：PR #373 的 CI 上 TestRestric… | `internal/coord/restricted_test.go` | 按 PR 对照 |
| GPH97F | R-360 | 不修 | X-37 | desktop 工作流 macos-x64 打包 dmg 偶发失败：hdiutil: create failed - Resource bu… | `.github/workflows/desktop.yml` | 未核 |
| X7HV11 | R-361 | 不修 | X-37 | oryn-core 测试 packages/coding-agent/test/tools/browser-upload-contents.… | 见原报告 | 未核 |
| DS2ZR1 | R-362 | 不修 | X-13 | runner 离线很久后才接上时，离线期间排着的消息会照常执行：时限（1 小时，超过就还给主人）目前只在控制面重启时判断（internal/… | `internal/threads/outbox.go` | 未核 |
| AYY2XP | R-187 | 要修 | 9-02 | 设置 → 通知与预算、用量页的预算没有写明「超出后只提醒，不会停止」，主人可能以为超额会自动停。依据：internal/stats/budg… | `internal/stats/budget.go` | 未核 |
| PCY9XN | R-363 | 不修 | X-28 | 排队区：消息还在控制面里等 orb 启动、没交给 agent 时，界面上没有单条撤回按钮（queue_remove 只认 agent 排队区… | `web/src/components/thread/QueueBar.tsx`<br>`internal/threads/outbox.go` | 未核 |
| NKRDDQ | R-364 | 已修 | D-25 | omp 的 RPC 输出未送达超过 128 MiB 时主动退出（退出码 1），回合与全部子 agent 中断；线上线程 T-01a29e02… | `core/source.json` | 按 PR 对照 |
| 5EHN5D | R-365 | 不修 | X-10 | 删除定时后约 7 秒内在同一弹窗续写再保存，会返回 409 并提示「被另一台设备或 agent 改过」，没有新建；等删除按钮消失后再存正常。… | `web/src/api/schedule-queries.ts` | 未核 |
| 550BAC | R-366 | 不修 | X-10 | Space 提问应答丢失后原样再交：只收下一份，但返回 409 并提示没能确认有没有收下；提交没带幂等键（web/src/api/owner… | `web/src/api/owner-question-queries.ts` | 未核 |
| M84YX8 | R-367 | 不修 | X-15 | 一个输入框的冲突副本超过 20 份时，会删掉最旧的一份，界面上没有任何提示。2026-12-23 真实控制面，桌面、触屏各 1 次。 | 见原报告 | 未核 |
| G6N2M9 | R-368 | 不修 | X-15 | artifact / 画布选择模式：页面不经父页、自己整页刷新时，从画出来到 load 之间的点击仍会触发页面自己的按钮。父页发起的刷新（新… | 见原报告 | 未核 |
| ZT9AZM | R-369 | 要修 | 8-10 | 文档站 OrynDocSite 的隐私政策（docs/privacy 中英文）与 admin/components/hindsight、gu… | 见原报告 | 未核 |
| 659GH6 | R-370 | 要修 | 9-04 | 两处设置会把别处刚改的值写回旧的（留到下一版，已修好在远端分支 tern/settings-partial-save，未开 PR）：设置 →… | `web/src/components/settings/SelectionActionsSettings.tsx`<br>`web/src/pages/settings/agent/memory/OwnerSettingsCard.tsx`<br>`web/src/pages/settings/keep-writing.test.tsx` | 未核 |
| 1KWBVA | R-371 | 不修 | X-11 | artifact 直接编辑：没存上的改动点「填到当前元素」，会盖掉该元素已存的字，没有提示；版本历史能找回。复审两端各 3/3。位置：web… | `web/src/components/artifacts/EditPanel.tsx`<br>`web/src/components/artifacts/element-edits.ts` | 未核 |
| 69ETQ1 | R-372 | 要修 | N-08 | 提问回答框支持像输入坞一样插入密钥（下一版；主人提出的方向）。要点：1）三种回答框都不是输入坞组件：单条用 TextInput / Text… | `web/src/components/thread/UiRequestCard.tsx`<br>`web/src/components/thread/AskBody.tsx`<br>`web/src/components/thread/AskFormView.tsx`<br>`internal/threads/agent.go`<br>`docs/protocol.md` | 未核 |
| EYCBD8 | R-373 | 不修 | X-37 | 偶发测试失败：internal/realtime TestOversizedSnapshotDelivered「websocket clos… | 见原报告 | 未核 |
| 00893G | R-374 | 不修 | X-28 | 子 agent 页「已发出，还没读到」的插话只写「N 个附件」，没有文件名和缩略图（web 的 subagent-steers 列表）。连发… | 见原报告 | 未核 |
| YJNP8Q | R-375 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| GMM8GW | R-376 | 不修 | X-03 | 主线收件在「agent 已接受、应答还没落库」时重启控制面，同一批会再投一次（internal/coord/main.go 的 inboxA… | `internal/coord/main.go` | 未核 |
| NR6WSX | R-377 | 不修 | X-37 | internal/coord TestCoordinatorPipeline 偶发失败（coord_test.go:880「回报只投递一次」… | `internal/api/coord_test.go`<br>`internal/coord/coord_test.go`<br>`internal/coord/tools.go` | 未核 |
| 7ZTSRM | R-230 | 已修 | D-18 | 冷启动期间连发几条不带 streamingBehavior 的 prompt 会被 Core 拒收（Agent is already pro… | `internal/threads/agent.go` | 按 PR 对照 |
| E7GX0S | R-378 | 不修 | X-34 | 提问卡只勾了选项、没写字时，刷新页面仍会弹出离开确认；PR #387 的说明写的是不问。web/src/state/ask-drafts.t… | `web/src/state/ask-drafts.ts` | 未核 |
| QYPZ68 | R-379 | 不修 | X-15 | 手机上草稿一直保存失败时，底部提示条「草稿还没送到服务端…」盖住「账户与设备」页最下面的「退出登录」按钮，脚本试过关提示仍点不到（390×8… | 见原报告 | 未核 |
| ACVVZ9 | R-346 | 不修 | X-09 | 在 orbd 里错开同一个 HOME 的首次启动：agent.db 还不存在时，一个 omp 就绪或退出后再起下一个，避免互相锁库（现象见 … | 见原报告 | 未核 |
| DR1W24 | R-380 | 不修 | X-37 | internal/coord TestRecapDeliveredAsRestrictedTurn 机器忙时偶发失败（recap_test.… | `internal/coord/recap_test.go`<br>`internal/recap/recap_test.go` | 未核 |
| NYA4CP | R-381 | 不修 | X-31 | 两个回合交接时（循环、目标续跑，或普通短回合紧接下一条），上一条结束到下一条开始之间，输入框的停止按钮会消失一小会儿再在原位出现。这一瞬右侧… | 见原报告 | 未核 |
| W2VP6J | R-382 | 不修 | X-37 | TestSwapTransferFailures/old_format（internal/threads/transfer_test.go，… | `internal/threads/transfer_test.go` | 未核 |
| V335B6 | R-383 | 不修 | X-03 | 协调者中止不了自己开的回合（窗口几毫秒）：主人或来源不明的上一段活动刚结束，Core 的 get_state 已报静止、session_se… | `internal/threads/segsource.go` | 未核 |
| 9S7SF1 | R-384 | 不修 | X-37 | 偶发测试失败：internal/orbs TestForkSnapshotRotatesSourceToken（m11_review_tes… | `internal/orbs/m11_review_test.go`<br>`internal/agy/lifecycle_test.go`<br>`internal/orbs/lifecycle_test.go` | 未核 |
| J47861 | R-385 | 不修 | X-03 | 停止恰好落在 agent 准备图片时：消息正确还回，但线程一直显示正在运行（侧栏转圈、停止按钮都在），等 90 秒或刷新都不恢复，点停止只提… | 见原报告 | 未核 |
| FQSA0S | R-230 | 已修 | D-18 | agent 启动或唤醒途中先后发两条：输入框上方写「2 条消息还没送出，会继续发送」，但第二条每次都被 omp 拒绝（Agent is al… | 见原报告 | 按 PR 对照 |
| X4EGCF | R-386 | 不修 | X-37 | internal/orbs 的 TestRunPhaseLinkedPendingBeforeReady（linked_test.go:39… | 见原报告 | 未核 |
| NAFBC6 | R-387 | 不修 | X-03 | 控制面重启后用同一个幂等键重发，服务端一直不应答，输入框里的原文和图片一直留着、没有提示。消息其实已送达并只执行一次，thread_send… | `internal/threads/outbox.go` | 未核 |
| VVG513 | R-382 | 不修 | X-37 | 偶发测试失败补充：internal/threads TestSwapTransferFailures/export（transfer_tes… | `internal/threads/transfer_test.go`<br>`internal/orbs/swap_test.go`<br>`internal/threads/swap_test.go` | 未核 |
| XGQ5PA | R-388 | 不修 | X-37 | CI 的 go-windows-test 在 PR #422（运行 51506185020，作业 159176425822）失败 1 次：g… | 见原报告 | 未核 |
| RH66ET | R-382 | 不修 | X-37 | 补充 ptd_01MAJZHV88SR340WNZGCW2VP6J / ptd_01MAK5MF5E3GSS4VPHZ6VVG513：Tes… | `internal/threads/transfer_test.go` | 未核 |
| MNPV2Y | R-389 | 不修 | X-09 | 偶发测试失败：newSteerRig 起步时 omp 已启动、但首条 prompt 90 秒没有应答（「子 agent Scout 没有开始… | 见原报告 | 未核 |
| ZD5TV7 | R-390 | 不修 | X-09 | agent 启动遇到长停顿时重试会用尽，停顿结束后不自愈（下一版做）。根因：internal/orbdrt/agent.go 监督循环把「6… | `internal/orbdrt/agent.go` | 未核 |
| 1YH54K | R-346 | 不修 | X-09 | 磁盘停顿时，同一台协调宿主上的 agent 会因 agent.db 争锁成批退出，这种退出很快，也占用自动重启的 3 次。实测 2026-1… | 见原报告 | 未核 |
| DG2X3H | R-391 | 不修 | X-37 | provider 正常退出后租约可能又被拿回：退出时还有 claim 请求在控制面处理，它的 renewLease（internal/job… | `internal/jobs/http.go` | 未核 |
| CZJQFR | R-392 | 不修 | X-31 | 手机上短回合交接时（第一条马上报错、下一条接着跑，且下一条是从别处排进来的）点停止，有时没有点中：六格触屏测试里各有 14 次作废，其中点到… | 见原报告 | 未核 |
| SHFDH7 | R-393 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| CED9T7 | R-394 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| 8HB438 | R-395 | 不修 | X-36 | internal/modelcat 每次查模型目录都新建临时 HOME，ompEnv 没设 PI_NATIVES_DIR，omp 会解压约 … | 见原报告 | 未核 |
| 4NND9S | R-396 | 不修 | X-19 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| 9KQFQ2 | R-397 | 不修 | X-37 | artifact-probe 偶发失败：「桌面 文档：正在改时另一台存了新版本，字还在」等 artifact-frame 里的「已经有了更新… | 见原报告 | 未核 |
| VKVH6A | R-398 | 不修 | X-37 | 偶发测试失败：internal/orbdrt TestRunnerEgressAddrRewritesModels（runner_test.… | 见原报告 | 未核 |
| 1N8K80 | R-389 | 不修 | X-09 | omp 空闲但首条 prompt 90 秒不应答：根因没查清，2026-12-24 只读代码的结论如下。已排除：① Oryn 扩展的钩子（o… | `internal/orbdrt/assets/oryn-orb.ts` | 未核 |
| 07SST0 | R-382 | 不修 | X-37 | TestSwapTransferFailures/old_format 偶发一次停在 working 超过 10 秒（2026-12-24，… | 见原报告 | 未核 |
| N5ZNKH | R-346 | 不修 | X-09 | agent.db 互锁会把自动重启次数用尽：2026-12-24 11:47–11:48 UTC（main d3f42575，omp 19.… | 见原报告 | 未核 |
| EXBAXD | R-399 | 要修 | 5-07 | 助手、Bot 主线、Space 对话的 agent 几次都启动失败时，页面写着『1 条消息已保留，点「重试」后按顺序继续发送』，但这几种页面… | `web/src/components/thread/EnvBanner.tsx`<br>`web/src/pages/ThreadPage.tsx`<br>`web/src/i18n/locales/zh-CN.json` | 未核 |
| HMPGE1 | R-400 | 要修 | 5-06 | 换环境后再『回滚』到旧环境，没有发过新消息也会被拒（probe_failed / cursor_mid_line）。实测 2026-12-2… | `docs/protocol.md`<br>`internal/orbdrt/swapprobe.go`<br>`internal/threads/swap.go` | 未核 |
| XJARD9 | R-401 | 不修 | X-12 | 回滚换环境失败后，旧环境没有立刻重新冻结。实测 2026-12-24，main d3f42575，失败 8 次里 8 次日志为『重新冻结回滚… | `internal/orbdrt/setup.go`<br>`internal/threads/swap.go` | 未核 |
| 8JRPMQ | R-288 | 不修 | X-17 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| Z9RKDM | R-402 | 不修 | X-17 | 安全加固类，细节见来源线程或项目待办 | 见来源 | 未核 |
| YV44PF | R-164 | 要修 | 3-03 | 普通线程里附件还没上传完就刷新，附件会悄悄丢掉。实测 2026-12-24，main 6aab3aca，真实网页（桌面、触屏视口各 1 遍，… | `web/src/components/composer/attachments-core.tsx` | 未核 |
| 6AVTA0 | R-261 | 要修 | W-01 | 「在新环境继续」后，「改动」面板里旧回合的逐文件记录看不到：Core 的 changes.jsonl 只存在环境里，控制面没有副本（#448… | 见原报告 | 未核 |
| R9TS7W | R-403 | 已修 | D-27 | CI 的 go-test (server) 已贴近 go test 默认的 10 分钟上限：main 最近三次 internal/serve… | 见原报告 | 按 PR 对照 |
| XMZ9JJ | R-404 | 要修 | W-01 | 合并 PR #452（会话附属文件留存）之前必须修：internal/keep/files.go 里，fetch 用 FindKeptFil… | `internal/share/files.go` | 未核 |
| YZX6P0 | R-405 | 已修 | D-28 | 换环境完成后，旧的换配置卡片仍能批准到旧环境；反向次序（批准已提交、调整没有结果时换环境）没有互斥；转为换环境的申请，两台设备一批一拒时会记… | 见原报告 | 按 PR 对照 |
| HRT7W9 | R-406 | 不修 | X-12 | 批准换配置时，执行方式可能和卡片写的不一样。单测实测 2026-12-24（main 2f56c124）：卡片显示『就地生效，不打断正在运行… | `internal/threads/resize.go` | 未核 |
| Q5F8KX | R-407 | 不修 | X-12 | 临时扩容期间又有一条待批准的申请时，环境恢复后不会回到最初的配置。单测实测 2026-12-24（main 2f56c124）：medium… | `internal/threads/resize.go` | 未核 |
| JB7XJ2 | R-408 | 不修 | X-12 | 换配置的两处小缺口。1）agent 也能申请更小的配置，但卡片和信息面板的说明只按扩容写（『恢复之后内存再涨过原来的上限…』『已临时扩容』）… | `internal/providerrt/docker.go` | 未核 |
| MDV9RA | R-409 | 不修 | X-37 | 偶发测试失败：internal/threads TestWithheldCopyFollowsDisk/换到别的provider/搬之前没删… | 见原报告 | 未核 |
| VFND7A | R-410 | 不修 | X-37 | web 用例 ask-drafts.test.tsx「分步：逐字写、提交途中…」偶发失败：断言存储里不含 4829，而随机生成的提交编号是十… | `web/src/components/thread/ask-drafts.test.tsx` | 未核 |
| EMS89C | R-411 | 要修 | 5-11 | 记忆中转把模型供应商的 429 转给 Hindsight 时丢了 Retry-After（GatewayReply 只有状态、类型与正文）：… | 见原报告 | 未核 |
| X46G3M | R-412 | 已修 | D-29 | 记忆的单个项目开关只影响新启动的 agent：已写入的内容仍会在 Hindsight 后台整理并外发（已脱敏）。中转只看得到 bank，看不… | 见原报告 | 按 PR 对照 |
| D9QQJD | R-413 | 不修 | X-37 | internal/server 的慢用例里有固定等待，可以缩短（2026-12-24 在 #454 的 CI 上量得）：TestE2EWak… | 见原报告 | 未核 |
| 0DJCT8 | R-414 | 不修 | X-03 | 页面连着很快发两条消息（第二条发出时还没收到上一条推来的新草稿版本号）后立刻关掉再开，已经执行的那条会在输入框上方多出一份「这台设备有一份没… | `web/src/state/composer-sync.ts` | 未核 |
| QMQFC5 | R-415 | 不修 | X-37 | TestFullStackDesktopProfiles 偶发失败：e2e_m8_test.go:130 调 /desktop/browse… | `internal/server/e2e_m8_test.go`<br>`internal/api/desktop.go` | 未核 |
| 2SSFNF | R-416 | 不修 | X-29 | 归档的项目是否应当停下记忆的后台整理与外发，留给主人定。现状：归档不改变记忆开关，开着的项目归档后已存内容仍会整理并发给模型；已在页面写明。… | 见原报告 | 未核 |
| MR1C9P | R-417 | 不修 | X-37 | 给 onAgentStream 里「等旧流停下后再核对一次归属」补用例（#459）：旧流停下的那段不持 t.mu，期间线程换到新环境时，旧环… | `internal/threads/agent.go` | 未核 |
| ZGEHBG | R-418 | 不修 | X-37 | TestHandshakeStepB 偶发失败（约 0.35%）：internal/portal/portal_test.go:231 用 … | `internal/portal/portal_test.go` | 未核 |
| CXZRS0 | R-419 | 不修 | X-12 | 旧环境（v0.3.4 的 orbd + omp 19.8.6）里新线程第一条被「仍然停止」退回后，线程一直显示「运行中」，实际没有回合在跑。… | 见原报告 | 未核 |
| 2CDXCN | R-420 | 要修 | 5-11 | 记忆写入的任务 id 由内容算出，Hindsight 见到相同 id 会返回旧任务，不管它是否已失败：同一份内容原样重发时接口报成功但不会再… | 见原报告 | 未核 |
| DB1TVK | R-421 | 要修 | 5-11 | 旧版留下的多条写入任务（一个 Hindsight 任务里有多份内容）这一版扣住不执行，下一版逐份重新提交：内容在 Hindsight 库 a… | 见原报告 | 未核 |
| QR9ADQ | R-422 | 不修 | X-37 | 手动发布工作流与发布脚本（放 0.4.0 之后）：tag 已打、iOS 作业失败且短期修不好时，用同一 tag 与草稿 Release 里已… | 见原报告 | 未核 |
| N4J0ZF | R-423 | 不修 | X-15 | iPhone 上 App 停顿超过约 2 秒时，点开的侧栏会自己关上：createSinkScroll 等两个 SINK_REQUEST_M… | `web/src/lib/native-sink.ts` | 未核 |
| 1MAZJK | R-424 | 不修 | X-37 | ios-sim (duo) 有 5 次失败没查清，现场都只有一次、缺关键记录：mobile 运行 51311693747（展开后页面没收到新… | 见原报告 | 未核 |
| ZSC1KV | R-031 | 不修 | X-03 | 连接刚断开、控制面还没处理完的几毫秒里写给 agent 的消息会被当场拒收（agent stream busy）并退回，后面几条照常执行，等… | `internal/server/e2e_linkdown_test.go` | 未核 |
| XVM3G1 | R-425 | 不修 | X-14 | 0.4.0 改为不暂停记忆（#476 整体还原 #467，并修了忘掉后写回、副本、旧批次挡住全局记忆、拆半后继续外发）。留给 0.4.1 的… | 见原报告 | 未核 |
| 9W52RJ | R-426 | 不修 | X-37 | 查清 iOS 的 WKWebView 为什么有时首次排版时 env(safe-area-inset-*) 为 0、稍后才变成正确值（壳此时已… | 见原报告 | 未核 |
| H00PZN | R-427 | 不修 | X-03 | internal/threads/catchup.go：等状态补齐的 5 秒时限到时，若环境已是 frozen，消息会写进冻住的流（disp… | 见原报告 | 未核 |
| B1CJAF | R-428 | 已修 | D-31 | 同一个人连发几条可能乱序执行（PR #463 已移出 0.4.0，草稿，分支 tern/backlog-order）。先做设计复核再写代码。… | 见原报告 | 按 PR 对照 |
| TYDS4E | R-429 | 要修 | 7-02 | 派来的消息会取消 agent 正要向主人提的问题。没断线也会：线程在运行时，协调者或别的线程派来一条（缺省是插入当前回合），agent 紧接… | `internal/threads/coordinator.go` | 未核 |
| N07GTD | R-430 | 不修 | X-37 | PR #469（草稿，分支 tern/typesafe-round-count，只改 internal/server/e2e_typesaf… | `internal/server/e2e_typesafe_real_test.go` | 未核 |
| 5HS381 | R-431 | 要修 | 7-02 | 提问被另一条消息取消后，页面要用中文写清原因，并让主人能重新作答。现在提问卡只写「已取消」，点开是一句英文「Ask interrupted … | 见原报告 | 未核 |
| PX1T73 | R-432 | 不修 | X-37 | ios-duo-check.sh 的 tool_fail 等崩溃报告时少查最后一次：在第 0、2、4、6、8 秒查，最后一次 sleep 2… | `web/src-tauri/ci/ios-duo-check.sh` | 未核 |
| DZRNA5 | R-433 | 要修 | 8-10 | docs/deploy.md 的升级次序自相矛盾：「环境丢失与损坏」写先升全部供应端、再升 orynd；「升级 orb 镜像（orbd）」写… | `docs/deploy.md` | 未核 |
| 5E3XYW | R-042 | 不修 | X-03 | agent 崩溃后的自动续跑提示不带键，只在控制面内存里：续跑提示还没写给 agent 时控制面重启，就不会再续跑，也没有提示。0.3.4 … | 见原报告 | 未核 |
| ADMADQ | R-434 | 不修 | X-27 | thread attach 里回答提问：作答带 id 和幂等键，断线重连后用同一个键核对是否送达（CheckUIResponse 已有）。0… | 见原报告 | 未核 |
| X46099 | R-434 | 不修 | X-27 | oryn thread attach 里回答提问不带 id 和键：断线后只能按提问还在不在判断有没有送到。给 ui.response 带上 … | 见原报告 | 未核 |
| G4BAZF | R-435 | 不修 | X-13 | 别的线程用 oryn thread new 派出的新线程，首条提示没送到、退回输入框上方时算成主人写的，带「插入」「替换」按钮，点了就以主人… | `internal/coord/orbmethods.go`<br>`internal/github/release.go` | 未核 |
| 6WHGZ2 | R-436 | 不修 | X-12 | 更换环境期间暂持的、不带投递标签的自动消息（例如别的线程派来的），控制面重启后内存里当成主人的：放出之前会出现在主人可取回的列表里，没送到时… | `internal/threads/swaphold.go` | 未核 |
| HR45WT | R-434 | 不修 | X-27 | oryn thread attach 等提问回答的结果时，服务端发来的其他不带编号的错误（例如订阅出错）会被当成这次回答失败，attach … | `cmd/oryn/attach.go` | 未核 |
| KRCM6N | R-437 | 要修 | W-03 | 重启后自动再送没读到的消息。 **范围六类**：助手收件、线程回报、提问结果、事项通知、GitHub 事件、Telegram。 1. **没… | 见原报告 | 未核 |
| SAT8WX | R-438 | 不修 | X-03 | 重启后控制面正向 agent 核对一条消息收没收到（查询已发、应答没回）时，恰好有停止命令写出，而应答说没收到过：这条会按「因停止没送到」退… | `internal/threads/outbox.go` | 未核 |
| S09TFV | R-439 | 不修 | X-37 | 下次改「控制面补键」（internal/threads/keyed.go 的 stripKey、commandKeyed）时补两格用例：① … | `internal/threads/keyed.go` | 未核 |
| AH1FCK | R-440 | 要修 | 3-09 | 四处「没确认送达」的提示没说清「对话里暂时看不到，不等于没送到」，主人照做可能重发、执行两遍。0.4.0 只改了输入框的两句（PR #472… | `cmd/oryn/ws.go`<br>`internal/notify/text.go` | 未核 |
| PRJRTB | R-441 | 要修 | 3-09 | 长断线后让页面自己查清那条消息收没收到：重连后用原来的键再查一次，查询途中拦住原样重发，查不出就放开并保留现有提示（否则一直连不上，或 0.… | `web/src/realtime/socket.ts` | 未核 |
| CF90R3 | R-442 | 不修 | X-13 | 0.4.1：一条每次都在应答前弄崩 agent 的自动消息，照发起方的退避反复重投，可能先用光环境的重启名额（3 次），线程停在出错；和 0… | 见原报告 | 未核 |
| ZY0YWD | R-443 | 要修 | W-03 | 0.4.1：GitHub 的 CI 失败回流，agent 收下后、控制面写 github_seen（internal/github/list… | `internal/github/listen.go` | 未核 |
| NY6ZKV | R-444 | 不修 | X-13 | 0.4.1：事项通知所属的 Bot 已归档时，internal/coord/item_mail.go sendItemMail 只写日志就丢… | `internal/coord/item_mail.go` | 未核 |
| PW80JJ | R-445 | 要修 | W-03 | 自动消息写给 agent 后重启不再悄悄丢（乙一，草稿 PR #473，看的是 720c9def268eb206ce483782fd116d… | `internal/threads/waiting.go` | 未核 |
| PTQZRZ | R-446 | 不修 | X-13 | 每日回顾被主线收下后、写好前重启控制面，那次停在「排队」，25 小时后才记为丢失（internal/recap/service.go Los… | `internal/recap/service.go` | 未核 |
| K22W39 | R-447 | 要修 | W-02 | 几次派活共用一条线程会漏回报（丙）：thread_reports 一条线程只有一行，后一次派活顶掉前一次的登记，先派的收不到结果，也没有提示… | 见原报告 | 未核 |
| B72SSG | R-448 | 不修 | X-27 | 换环境途中主人取回 GitHub 事件后：① 提示写「助手派来的 N 条已取消，它会得知没有送达」，对 GitHub 事件不准确（web i… | 见原报告 | 未核 |
| 321H5A | R-449 | 要修 | W-03 | GitHub 事件送达后写库失败，仍会移出「正在发」，下一轮又当成没送过再投：internal/github/listen.go 的 set… | `internal/github/listen.go` | 未核 |
| Q4PEM6 | R-450 | 不修 | X-27 | oryn rpc 发的「停止并发送」（abort_and_prompt）没送到、退回到输入框上方时，卡片没有说明它原来还要先停止当时的回合；… | `internal/threads/outbox.go` | 未核 |
| B4AFJ0 | R-450 | 不修 | X-27 | 用 oryn rpc 发「停止并发送」（abort_and_prompt），还没写给 agent 控制面就重启时，正文会退回，但退回卡只写「… | 见原报告 | 未核 |
| 365PFV | R-451 | 不修 | X-37 | orb-image.yml「推送单架构镜像」偶发失败：docker push 到 ghcr 报 unknown blob（运行 490029… | `.github/workflows/orb-image.yml` | 未核 |
| B334PS | R-452 | 不修 | X-37 | TestConfigKeepBeforeArchive 偶发失败（PR #474 的 CI，运行 51698028341，go-test (… | `internal/artifacts/paths.go`<br>`internal/orbdrt/paths.go` | 未核 |
| 74EN9V | R-453 | 已修 | D-30 | 发送时丢掉紧接着打的字（0.3.4 同样写法；是否挡 0.4.0 待协调者定）：web/src/components/composer/Co… | `web/src/components/composer/Composer.tsx` | 按 PR 对照 |
| MTDH90 | R-426 | 不修 | X-36 | iPhone 刚打开 App 时，原生页头和底栏会短暂画错位置：安全区晚到时页头先画在 y=8/9（应在 62 以下）、底栏低 26pt，#… | 见原报告 | 未核 |
| 0DRSW0 | R-454 | 要修 | 3-06 | 发送途中接着打字，首页新建线程（web/src/state/composer-sync.ts createFromHomeDraft）、房间… | `web/src/state/composer-sync.ts`<br>`web/src/components/room/RoomComposer.tsx`<br>`web/src/pages/SubagentPage.tsx`<br>`web/src/state/composer-drafts.ts` | 未核 |
| X5JM09 | R-455 | 不修 | X-27 | oryn thread send / rpc 等应答途中 agent 没了时，命令行报错只有英文（the agent stopped bef… | `internal/threads/outbox.go` | 未核 |
| G66FZG | R-455 | 不修 | X-27 | oryn thread send / rpc / attach 发出后主人停止、agent 随后退出，而命令还在等应答时，显示的原话固定是英… | 见原报告 | 未核 |
| JHVHNX | R-159 | 要修 | 3-05 | agent 运行时有消息在排队，点「中断」只停当前回合，排着的那条约 25 毫秒后接着执行；点完没有提示，排队区直接消失，主人看不出它会继续… | 见原报告 | 未核 |
| KNKEDS | R-428 | 已修 | D-31 | 连发乱序的小办法：写给 agent 时，前面还有系统排到后面（cmdType=prompt 被写成 followUp）、agent 还没真正… | 见原报告 | 按 PR 对照 |
| 5771YC | R-456 | 不修 | X-27 | Telegram 发的消息，主人在网页连按两次 Esc（或在排队区单条删除、清空）取回后，Telegram 里只有先前的「已发送」，没有后续… | 见原报告 | 未核 |
| 9ATFZ5 | R-456 | 不修 | X-27 | Telegram 里发给线程的消息还在排队时，主人在网页上连按两次 Esc 取回，Telegram 不会另行说明，之前那句「已发送」也不更正… | 见原报告 | 未核 |
| JV0S0V | R-457 | 不修 | X-37 | TestHeldEventTakenBack/控制面先重启过再取回 偶发失败：internal/github/heldreturn_test… | `internal/github/heldreturn_test.go` | 未核 |
| TV9MFH | R-458 | 不修 | X-14 | 有项目关着（或删除项目还没清完）时，JSON 数组形式的内容可能一直抽取不完、反复重抽。触发条件：开着的项目或全局记忆里，主动记下的内容本身… | `internal/memory/batch.go` | 未核 |
| CF4JZW | R-459 | 不修 | X-14 | 同一线程同时「删除会话记录」和「从记忆里忘掉」时，忘掉的标记可能出错。触发条件：DeleteDocument 先记下 forgotten 标… | `internal/memory/admin.go` | 未核 |
| VPP3Z9 | R-460 | 不修 | X-15 | 环境没就绪时发不认识的斜杠命令：要等 agent 应答才离开输入框，这期间接着写的一直被拦（PR #475）。提示里要看得出在等什么（例如「… | 见原报告 | 未核 |
| 1QMHYA | R-461 | 要修 | 3-06 | 带正文的斜杠命令（实测 /queue；/btw、技能和模式命令走同一段，读代码）发出后、应答回来前接着打字：等待中再按会被拦下（PR #47… | `web/src/components/composer/Composer.tsx` | 未核 |
| QSD4DD | R-462 | 不修 | X-15 | 输入框：组字还没结束时按发送被「上一条还在确认」拦下，submit 开头已把组字状态清掉；若输入法其实没断（苹果上点按钮可能不结束组字，未在… | 见原报告 | 未核 |
| 7JYK14 | R-463 | 要修 | W-03 | 助手读到线程回话后立刻被强杀，重启后没有接着答，那句留在会话里（第四轮 KILL touch，5 遍里见到；运行 51707983718）。… | 见原报告 | 未核 |
| TAFWH9 | R-464 | 要修 | W-03 | 换环境途中暂持的 GitHub 事件，换完之前 Oryn 重启（正常重启也算），放出后执行 2 次：startup_frames 恢复一份，… | `internal/threads/service.go`<br>`internal/threads/swaphold.go` | 未核 |
| RD633C | R-465 | 不修 | X-14 | 有项目关着、有删除没做完或还有旧的多条任务时，批准「背景说明里含已知密钥」的全局记忆候选会一直失败。触发条件：候选来自 0.3.4（当时入库… | `internal/memory/admin.go` | 未核 |

## 待办编号对照

| 末六位 | 完整编号 |
|---|---|
| K3AAWZ | ptd_01M959T84071QQPXY8ENK3AAWZ |
| P3PAXN | ptd_01M97V2ZDK98M3VBSP04P3PAXN |
| PWMG2M | ptd_01M97V2ZEA8WBG1P7Y6CPWMG2M |
| FYQBNC | ptd_01M97V2ZF1RR23KNJQY8FYQBNC |
| HQTQJN | ptd_01M98NQWPY8KVQMNV3ZEHQTQJN |
| 31K23C | ptd_01M98NS5Q895G3Y7YFDW31K23C |
| 6390YB | ptd_01M9SAR3FFGQ4SBX7RVF6390YB |
| 3PNZ0C | ptd_01M9WSHER9EX0N0XWN7F3PNZ0C |
| DKMSB5 | ptd_01M9X1AKD6XGB5JBWQ8HDKMSB5 |
| W5V1KB | ptd_01M9X2S2C3P55VNVH1K2W5V1KB |
| 2P0SJ0 | ptd_01M9X2S2CJM4F7GD0E7D2P0SJ0 |
| J82SS1 | ptd_01M9X2TQJE17ZD25RAMCJ82SS1 |
| MKR0K8 | ptd_01M9X39AVF9E45C557RYMKR0K8 |
| 8QYF2T | ptd_01M9ZRE948FGPQJGE8DN8QYF2T |
| MXAQZR | ptd_01MA38SHE0JE15DAATKCMXAQZR |
| 9C92RM | ptd_01MA3QQYRWC1EHA47A6W9C92RM |
| ZZDYZV | ptd_01MA56CMR91FGA78H03QZZDYZV |
| W036H6 | ptd_01MA70VWRW1Q5A2SE4BXW036H6 |
| 9JXP0Q | ptd_01MACVYAG5R2T23Q7G1S9JXP0Q |
| 67HF6W | ptd_01MACVYAH24VCN62W1RY67HF6W |
| N0RG3W | ptd_01MACXATV27TXM1B4XTKN0RG3W |
| DA0E1V | ptd_01MACZ2YYPBERNGMN7DEDA0E1V |
| Z7J3V3 | ptd_01MAD6W9JTWD3GK45WM6Z7J3V3 |
| 4JTQF2 | ptd_01MAD8VT5N8M0K1HRR9Z4JTQF2 |
| XKDNEB | ptd_01MAD9YPAP2PQSV6NKK0XKDNEB |
| P7NH6V | ptd_01MADA902NJCDNRBKZ0JP7NH6V |
| 4JY29T | ptd_01MADCAB99DAX2NEC6EE4JY29T |
| 0A1ZRY | ptd_01MADDNQNZHCH1TF6SWB0A1ZRY |
| 5VWK7T | ptd_01MADFV6K841ZSM2JBZ55VWK7T |
| 5CRYEX | ptd_01MADFXQMKYTKK8QZFDC5CRYEX |
| TAVA65 | ptd_01MADNM3W1QA2MV4AW0QTAVA65 |
| F9YR79 | ptd_01MADR75YTSB09EFGN6PF9YR79 |
| 84QN33 | ptd_01MADRWPTTHTY2GQYTKE84QN33 |
| CDTZPA | ptd_01MADSJ72HSP20N8TXRTCDTZPA |
| 2WA05J | ptd_01MADSJTJQTN9KWKPFSV2WA05J |
| 6KSAWT | ptd_01MADSKXF6K0C1Z0BWR06KSAWT |
| 2YE851 | ptd_01MADV7AJZV4XEMG5GB12YE851 |
| J5TTD0 | ptd_01MADWF3E80SM24C864MJ5TTD0 |
| DAHHSW | ptd_01MADY7FSJPCWPCYCT3WDAHHSW |
| EFBXGD | ptd_01MAEBB8X21RQ0T5Q8DWEFBXGD |
| MD9YAH | ptd_01MAEF9D0MCC4YSBW1MNMD9YAH |
| RCXKNS | ptd_01MAEMM55C5NJ3MEAJGARCXKNS |
| F811GQ | ptd_01MAEMM58WCTZRE5T10PF811GQ |
| PDXF8S | ptd_01MAER15Q7Y7DVK0A0K5PDXF8S |
| RDZ4FK | ptd_01MAETXCJ6JVQM63CN2YRDZ4FK |
| 473Z6P | ptd_01MAEXR4JPF2JB4M8912473Z6P |
| 44PK8S | ptd_01MAEXR4MG8E57Z85T1644PK8S |
| N85N3M | ptd_01MAEXR4N61DF5DEMV3XN85N3M |
| AKD3G3 | ptd_01MAF3N44KWHS4M9JYR6AKD3G3 |
| D8DC4W | ptd_01MAFCA01QVCDX7D1JZYD8DC4W |
| XBX87E | ptd_01MAFH3EY40MW4P6PTXXXBX87E |
| EV38VN | ptd_01MAFKKTPKN5HJMFJK3AEV38VN |
| 02K1W4 | ptd_01MAG3E1MHRHZJP2VH8802K1W4 |
| XQ02GB | ptd_01MAG54BWV98C3V7YGW4XQ02GB |
| 3F6R8T | ptd_01MAG54C08AQG14N7R523F6R8T |
| C8M74R | ptd_01MAG54C3301RKPC2YFTC8M74R |
| EJ54VS | ptd_01MAG54C41NE4ZVD7JHEEJ54VS |
| 702EWF | ptd_01MAG54C50AB3EAA2NVA702EWF |
| ENWZV6 | ptd_01MAGG9Z22ZGRDNTAG7CENWZV6 |
| 6ZR6BS | ptd_01MAGK9JAF0M71DTTZJ66ZR6BS |
| CSXCQA | ptd_01MAGS0WF3N57XJSF9RWCSXCQA |
| 87H9D4 | ptd_01MAGSHT3NG10909886787H9D4 |
| XYWPX8 | ptd_01MAGV5ANAW284868SK8XYWPX8 |
| 1YCAKW | ptd_01MAGX69TB6G29EBKSVT1YCAKW |
| NBPP70 | ptd_01MAGZYT6Z2CVQ1QFFMZNBPP70 |
| AFGTZ6 | ptd_01MAH0N5NWFCC70CWB49AFGTZ6 |
| 6S2276 | ptd_01MAH2DFEA3F88KSS76H6S2276 |
| VXE94H | ptd_01MAH2FJ92EYQQRVNYNMVXE94H |
| 6A71NQ | ptd_01MAH35GZYCZ3873SZFK6A71NQ |
| SMY128 | ptd_01MAH4SFC68C77J950HWSMY128 |
| C81D1Z | ptd_01MAH73Z4YQ6T6W2TB0KC81D1Z |
| ZC7VC6 | ptd_01MAH74KBZXG10K0H1JAZC7VC6 |
| 8ZK8XX | ptd_01MAH74KFXFDG1XZXH478ZK8XX |
| V9D4RT | ptd_01MAH74KJSBSE7XS2GMKV9D4RT |
| WEMTCM | ptd_01MAH74KNQ21S67X1VYTWEMTCM |
| 4V0VQQ | ptd_01MAH74KRXMTJC32TGHK4V0VQQ |
| B57H08 | ptd_01MAH7WHRTKHXA724H1VB57H08 |
| NF1YKV | ptd_01MAH7WHV7QCGXTPBGT4NF1YKV |
| D9B01T | ptd_01MAH7WHXR69H4WY8JK1D9B01T |
| NJ3BK0 | ptd_01MAHBWP16Z722ETECEPNJ3BK0 |
| 08R630 | ptd_01MAHBWP3CAYXBQJH4AE08R630 |
| GPH97F | ptd_01MAHCTCFJNPVJ9P8TFPGPH97F |
| X7HV11 | ptd_01MAHPD8E6Z1V8YGV2MVX7HV11 |
| DS2ZR1 | ptd_01MAHPX59NRE6Y8EJBVTDS2ZR1 |
| AYY2XP | ptd_01MAHQ61GVPGW51896YMAYY2XP |
| PCY9XN | ptd_01MAHQ61JJ7103CW5F91PCY9XN |
| NKRDDQ | ptd_01MAHS7MM26950A6S6R7NKRDDQ |
| 5EHN5D | ptd_01MAHTVQY0E2DR7ERNAG5EHN5D |
| 550BAC | ptd_01MAHTVQZREQZQTS0YAD550BAC |
| M84YX8 | ptd_01MAHTVR1BPRVM4T246KM84YX8 |
| G6N2M9 | ptd_01MAHVZ54MW680XAC40ZG6N2M9 |
| ZT9AZM | ptd_01MAHWYQX4GDTF3XC3VVZT9AZM |
| 659GH6 | ptd_01MAHY5R1X4ZVCQZHRTG659GH6 |
| 1KWBVA | ptd_01MAHY5R3JYTBT0HF3FQ1KWBVA |
| 69ETQ1 | ptd_01MAHYD2SG4V68MMVTX669ETQ1 |
| EYCBD8 | ptd_01MAHZ95YVGHMM9VAXRAEYCBD8 |
| 00893G | ptd_01MAJ0MESWGK2YBMZPQH00893G |
| YJNP8Q | ptd_01MAJ0MEVCN2XGE3ZTBAYJNP8Q |
| GMM8GW | ptd_01MAJ0MT0RWNFCVMDD25GMM8GW |
| NR6WSX | ptd_01MAJ3FC8ER9WMCN6SC6NR6WSX |
| 7ZTSRM | ptd_01MAJ484PYR0WRZV5QBX7ZTSRM |
| E7GX0S | ptd_01MAJ60NBPXK2X0ZW8H9E7GX0S |
| QYPZ68 | ptd_01MAJ60NCH1AR3PWSHN5QYPZ68 |
| ACVVZ9 | ptd_01MAJ69CPYHHZHZAGZR4ACVVZ9 |
| DR1W24 | ptd_01MAJAY48JC5YS2E0VYNDR1W24 |
| NYA4CP | ptd_01MAJBGR5WH42XG89CJ0NYA4CP |
| W2VP6J | ptd_01MAJZHV88SR340WNZGCW2VP6J |
| V335B6 | ptd_01MAK1EY4CWTPT3CZKKBV335B6 |
| 9S7SF1 | ptd_01MAK26246M7ETB8DYPW9S7SF1 |
| J47861 | ptd_01MAK2F87P6ACVQDZTD6J47861 |
| FQSA0S | ptd_01MAK2F88M8CKRXFV9EZFQSA0S |
| X4EGCF | ptd_01MAK2HE61GWXTXJ3B62X4EGCF |
| NAFBC6 | ptd_01MAK2KA8JHHMDBSGDTENAFBC6 |
| VVG513 | ptd_01MAK5MF5E3GSS4VPHZ6VVG513 |
| XGQ5PA | ptd_01MAK5Q2NX34V2QV5CJMXGQ5PA |
| RH66ET | ptd_01MAK8P9FMMNJTJM249RRH66ET |
| MNPV2Y | ptd_01MAK914B356R6FEGDNRMNPV2Y |
| ZD5TV7 | ptd_01MAK9C7W2PYBPCN0BFJZD5TV7 |
| 1YH54K | ptd_01MAKBJE5MW05MFP3YMY1YH54K |
| DG2X3H | ptd_01MAKCV6G6WBDHG86G9RDG2X3H |
| CZJQFR | ptd_01MAKDZK08CXJ0QAZZ92CZJQFR |
| SHFDH7 | ptd_01MAKE0M39XENR6T18K3SHFDH7 |
| CED9T7 | ptd_01MAKE0M4AQKJ9ABXJD2CED9T7 |
| 8HB438 | ptd_01MAKG76M5F23J0X0FY88HB438 |
| 4NND9S | ptd_01MAKN2FY5DB9C8TD3DE4NND9S |
| 9KQFQ2 | ptd_01MAKNMQ17E5WC8MPSVJ9KQFQ2 |
| VKVH6A | ptd_01MAKNW7G08S4H7VSTW4VKVH6A |
| 1N8K80 | ptd_01MAKTMDHCAC8QKJQ97D1N8K80 |
| 07SST0 | ptd_01MAKZ6DKPN01RWZANJB07SST0 |
| N5ZNKH | ptd_01MAKZKCZ5PQSK46KKDMN5ZNKH |
| EXBAXD | ptd_01MAM080B98ZNM4PF353EXBAXD |
| HMPGE1 | ptd_01MAM365ZZMKCPFR2V07HMPGE1 |
| XJARD9 | ptd_01MAM36619PR7J4XMDKEXJARD9 |
| 8JRPMQ | ptd_01MAM5CT3Y11N6EF2Z2M8JRPMQ |
| Z9RKDM | ptd_01MAM5CT79JYNZK9DQ4WZ9RKDM |
| YV44PF | ptd_01MAM6011V4W5CXXVZV3YV44PF |
| 6AVTA0 | ptd_01MAM7PTTXP7FEZK7NFM6AVTA0 |
| R9TS7W | ptd_01MAM80TXKBVVE11HQT6R9TS7W |
| XMZ9JJ | ptd_01MAMA3HQ3AKXBXJACVMXMZ9JJ |
| YZX6P0 | ptd_01MAMA7AWHZYMN7X20VKYZX6P0 |
| HRT7W9 | ptd_01MAMA7AYFZMMNJM3RSRHRT7W9 |
| Q5F8KX | ptd_01MAMA7B0CEW6C77F4RJQ5F8KX |
| JB7XJ2 | ptd_01MAMA7B3HAHV3ZHRMNXJB7XJ2 |
| MDV9RA | ptd_01MAMA7B630JYW3CGZYKMDV9RA |
| VFND7A | ptd_01MAMATK3M8SZZZ63ZF5VFND7A |
| EMS89C | ptd_01MAMC3MM3RR78T0QNEJEMS89C |
| X46G3M | ptd_01MAMC3MMMAHVY336GF5X46G3M |
| D9QQJD | ptd_01MAMDMRRCGNA3AWX7DKD9QQJD |
| 0DJCT8 | ptd_01MAMDZXFFTH1WE8AT1G0DJCT8 |
| QMQFC5 | ptd_01MAMEBBV550TZ6D96E8QMQFC5 |
| 2SSFNF | ptd_01MAMGA43TF6T6527R0N2SSFNF |
| MR1C9P | ptd_01MAMGDBWE5R6VHKX5M0MR1C9P |
| ZGEHBG | ptd_01MAMHT60RVD0SH3RDZFZGEHBG |
| CXZRS0 | ptd_01MAMKW4213V2KNTQEQ9CXZRS0 |
| 2CDXCN | ptd_01MAMM7X6QA8XABEBHEK2CDXCN |
| DB1TVK | ptd_01MAMM7X8NXQ8YCFJZ12DB1TVK |
| QR9ADQ | ptd_01MAMPDBY12RWD93XPAFQR9ADQ |
| N4J0ZF | ptd_01MAMPDC0JDB2FKGRBM8N4J0ZF |
| 1MAZJK | ptd_01MAMPEQXYVXSV5DYR941MAZJK |
| ZSC1KV | ptd_01MAMQM2AHBS2MGZV02JZSC1KV |
| XVM3G1 | ptd_01MAMR2YRYBHH4JEPRNBXVM3G1 |
| 9W52RJ | ptd_01MAMRKN5QQNA1ABMX5V9W52RJ |
| H00PZN | ptd_01MAMX1NDPEPF2FHVDDCH00PZN |
| B1CJAF | ptd_01MAMXDA70F7N2C0C6TPB1CJAF |
| TYDS4E | ptd_01MAMXDAAPM017Y3P5WQTYDS4E |
| N07GTD | ptd_01MAMXECTAMQB5JR2JANN07GTD |
| 5HS381 | ptd_01MAMYD3BWJGKHD6R15S5HS381 |
| PX1T73 | ptd_01MAMYP92VVC9V0EZQ16PX1T73 |
| DZRNA5 | ptd_01MAN1BRVVFJKFC6ZA57DZRNA5 |
| 5E3XYW | ptd_01MAN2VKJN85Y0E73M005E3XYW |
| ADMADQ | ptd_01MAN2Z9MTTHGS6WB1BEADMADQ |
| X46099 | ptd_01MAN4M4J2GZFQCGF83MX46099 |
| G4BAZF | ptd_01MAN521616DMJWZ4SSQG4BAZF |
| 6WHGZ2 | ptd_01MAN5217HA899B4XTFM6WHGZ2 |
| HR45WT | ptd_01MAN521AYVVN42E11HKHR45WT |
| KRCM6N | ptd_01MAN7MYRZQ7T9B4762PKRCM6N |
| SAT8WX | ptd_01MAN7VNW3F1VYQYRKK9SAT8WX |
| S09TFV | ptd_01MAN8W760JKHF5XXRF7S09TFV |
| AH1FCK | ptd_01MAN95ZPCKYPS0R649GAH1FCK |
| PRJRTB | ptd_01MAN96HGB01GZ96MZYRPRJRTB |
| CF90R3 | ptd_01MANA13GKYS23GCK40JCF90R3 |
| ZY0YWD | ptd_01MANA13JEZXDQGBV29TZY0YWD |
| NY6ZKV | ptd_01MANA13M8SGNDC6W9DANY6ZKV |
| PW80JJ | ptd_01MANA5HR9DND0028557PW80JJ |
| PTQZRZ | ptd_01MANAN79RXRHW50XV9WPTQZRZ |
| K22W39 | ptd_01MANAN7DJ7M98TE79SDK22W39 |
| B72SSG | ptd_01MANB1QRHRKK6SPHXX7B72SSG |
| 321H5A | ptd_01MANB7CPH53W6TME7T3321H5A |
| Q4PEM6 | ptd_01MANBWJ33A9SJBP8510Q4PEM6 |
| B4AFJ0 | ptd_01MANBXC5EAFFNJGB3GGB4AFJ0 |
| 365PFV | ptd_01MANBY85R3V7C5GVCA7365PFV |
| B334PS | ptd_01MANC638REA3FTKRYTJB334PS |
| 74EN9V | ptd_01MANCABBB1SM9T45FYD74EN9V |
| MTDH90 | ptd_01MANDZY5CZJ45NV89G0MTDH90 |
| 0DRSW0 | ptd_01MANE7J73WTH2QH9SQ20DRSW0 |
| X5JM09 | ptd_01MANE7J991A8MGWPD3HX5JM09 |
| G66FZG | ptd_01MANEAMXEJC67HS1XZSG66FZG |
| JHVHNX | ptd_01MANFVKJQGK9J6CW2F9JHVHNX |
| KNKEDS | ptd_01MANFX8RGBCHXXF3NJ5KNKEDS |
| 5771YC | ptd_01MANGAXXPS19R7JT4Z85771YC |
| 9ATFZ5 | ptd_01MANGBVCQYTS5JHSXV89ATFZ5 |
| JV0S0V | ptd_01MANGD8SM165FTHFSYFJV0S0V |
| TV9MFH | ptd_01MANGFAGFSJT7F7VRF7TV9MFH |
| CF4JZW | ptd_01MANGFAHM1NE0RX7WPYCF4JZW |
| VPP3Z9 | ptd_01MANGNCX63N7SJYDHTAVPP3Z9 |
| 1QMHYA | ptd_01MANGW905Z4SKPNJXCZ1QMHYA |
| QSD4DD | ptd_01MANGW91XK47RTDTE5XQSD4DD |
| 7JYK14 | ptd_01MANH3QKM74JRK9YA077JYK14 |
| TAFWH9 | ptd_01MANJ81ZKWX2T9SPQN4TAFWH9 |
| RD633C | ptd_01MANJA71YNA6T69N7FQRD633C |

## 来源线程

- B1：T-01a2a3db-fce5-7842-8c3d-653c64f0ad1d
- B2：T-01a2a424-06c1-71b3-8f24-f112b621d5ca
- B3、B3b：T-01a2a42e-0600-7d8c-9cc5-f0b9a9a1ff47
- CA：T-01a2a723-1d1c-7089-9ffc-77db68df174b
- CO：T-01a2a710-c6a2-7cd5-b809-36febcd9c38a
- U1：T-01a2a3f8-96ba-7293-961d-3960bd8e8792
- F1、F1b：T-01a2a41b-bb24-70e8-9e9b-ae4bdcc7e2df
- F2：T-01a2a430-347e-7925-9383-3d4500abedd3
- F3：T-01a2a3db-fced-7df4-bf2c-f1969ec27558
- J1：T-01a2a3fe-f5b1-75a4-a655-abd8a34f8eb7
- J2：T-01a2a46b-5b75-7369-ad70-dfba5825a519
