<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/hero-dark.png">
  <img alt="Oryn：一个线程，一台专属机器。自托管的跨平台 Coding Agent 工作台。" src="docs/assets/hero-light.png" width="100%">
</picture>

<br>

**Oryn 是自托管的 Coding Agent 工作台。** 新工作线程默认有自己的隔离环境（orb）。<br>
你可以让 Agent 同时修改几个仓库，在浏览器里检查差异，再从手机上回复问题、接手桌面。

[快速开始](#快速开始) · [让 Agent 部署](#让-agent-替你部署) · [生产部署](docs/deploy.md) · [使用手册](https://docs.oryn.best) · [全平台客户端](#全平台客户端) · [CLI 速查](#cli-速查) · [iOS 测试版](https://testflight.apple.com/join/8QRYdUua)

</div>

### 让 Agent 替你部署

准备一台 Linux 服务器和一个域名，把下面这句话交给能在服务器上执行命令的 Coding Agent。它会按[代部署手册](docs/deploy-agent.md)检查环境、安装单机 Docker 版并验证服务。管理员登录和模型密钥由你自己在浏览器里设置。

```text
请阅读下面的部署手册，按步骤在这台服务器上部署 Oryn，并验证服务：
https://raw.githubusercontent.com/Lynricsy/Oryn/main/docs/deploy-agent.md
```

| 你想做什么 | 从哪里开始 |
|---|---|
| 改一个功能，先看计划再决定怎么做 | [工作台](#工作台) · [开场模式](#选择开场方式) · [多仓库联调](#在一个线程里改多个仓库) |
| 分头推进任务，集中处理需要你决定的事 | [收件箱与项目](#收件箱与项目) · [全局助手与 Space](#全局助手与-space) · [群聊与白板](#群聊与白板) |
| 看运行效果、改稿或交付成品 | [远程桌面](#接手远程桌面) · [写作块与分享](#改稿与分享) · [设计画布与 Office](#artifacts设计画布与视图) |
| 跑一次隔离实验，或让应用长期在线 | [执行环境与沙箱](#执行环境) · [Boxes](#boxes) |
| 接入模型、仓库和自己的机器 | [Agent 配置、记忆与集成](#agent-配置记忆与集成) · [架构与安全](#架构与安全) |

## 工作台

左边按项目列出线程，中间是对话，右边是这条线程的环境。下图里，Agent 正把并发唤醒测试从 1 台虚拟机加到 8 台。你可以看右侧的资源曲线和待办，或在底部输入框补一句要求，直接引导正在进行的回合。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/workbench-dark.png">
  <img alt="工作台：项目线程树、运行中的并发唤醒测试，以及 CPU、内存、上下文和待办。" src="docs/assets/workbench-light.png" width="100%">
</picture>

<sub>截图使用演示数据，耗时、费用和测试结果不代表实测。桌面布局由[截图脚本](web/scripts/readme-shots.ts)在 Chromium 中渲染；iOS 配图来自模拟器里的 App，桌面任务栏实拍来自 orb。配有两套主题的图片会随明暗模式切换。</sub>

### 选择开场方式

新建工作线程时，在首页输入 `/` 选择模式。比如要调整长上下文计费，先让 Agent 列出分档规则、边界用例和验收标准，再决定是否执行。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/start-plan-dark.png">
  <img alt="左侧是首页的斜杠命令菜单，右侧是长上下文分段计费计划，可选全新会话、压缩上下文或保留上下文。" src="docs/assets/start-plan-light.png" width="100%">
</picture>

| 任务状态 | 开场方式 |
|---|---|
| 只有初步想法 | `/guided-goal` 让 Agent 先问你问题，明确范围、成功标准和停止条件。可以不写初始想法。 |
| 想先审方案 | `/plan <任务>` 提交计划后，你可以要求修改、仅保存，或选执行模型和上下文保留方式。收起后用 `/plan-review` 重新打开。 |
| 已有明确目标 | `/goal <目标>` 直接设定目标；需要按次数或时长重复执行时用 `/loop [次数或时长] <任务>`。 |
| 要逐项检查是否漏做 | `/precise <任务>` 在回合结束前检查遗漏，最多自动纠偏 3 次，可能额外计费。用 `/precise off` 关闭。 |

首页也支持 `/vibe`、技能和自定义命令。`/goal`、`/guided-goal` 和 `/loop` 开场只收文字。已有线程里，空闲且输入框为空时连按两次 `Esc` 可以回到之前的消息或工具回合，原路径保留为分支；**运行中连按则是中断**。详见[输入框与命令](docs/features.md#输入框)。

### 看懂 Agent 正在做什么

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/tool-cards-dark.png">
  <img alt="工具卡收起时显示意图和结果；展开后可看代码差异，运行中的 bash 会标出正在执行的行。" src="docs/assets/tool-cards-light.png" width="100%">
</picture>

- **看执行过程**：工具卡标题写明意图，旁边是命中数、增删行数或耗时。展开 `edit` 看 diff；展开 `bash` 看逐行执行轨迹，脚本调用的工具也有各自的卡片。
- **核对裁剪结果**：在「设置 → 工具与行为」开启工具输出筛选后，点工具卡下的 Spotlight 可对照原文与模型收到的文本，查看节省的 token、保留原因和被折叠的高分行。详见[转录与工具卡](docs/features.md#转录与工具卡)。
- **看并行任务**：右侧「信息」列出子 Agent 和后台任务。点开看实时输出、事件时间线和任务提供的图表；结束的任务会自动收起。子 Agent 之间的消息标明了谁发给谁。
- **补充上下文**：选中回复即可引用。在工作线程里用 `@` 提及文件、模型、线程、Git、集成、SSH 或密钥，用 `#` 引用 GitHub issue 和 PR。长文本可以折叠、转附件或展开编辑。粘贴疑似密钥时会询问是否保护，也可以用 `/secret` 主动插入。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/model-cache-dark.png">
  <img alt="模型选择台按角色和厂商选模型与思考档位；缓存详情列出剩余时间、可复用的前缀和下次新增的输入。" src="docs/assets/model-cache-light.png" width="100%">
</picture>

点输入框下方的模型名换模型或思考档位。准备继续长对话时，点页脚的缓存倒计时，查看下一条消息有多少输入能复用、多少需要重发。旁边还能看到上下文占用、会话费用和输出速度。

### 检查改动和文件

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/explain-changes-dark.png">
  <img alt="左侧选中 thaw-pending 的说明就地追问，右侧逐文件查看相对 main 的改动。" src="docs/assets/explain-changes-light.png" width="100%">
</picture>

解释卡走旁路提问，不打断正在运行的主回合，可以接着追问或转到「旁路提问」对话框。改动面板按文件列出相对基线分支的改动，可逐个暂存、推送或同步，范围也可以切到未提交的改动或单个提交。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/file-preview-dark.png">
  <img alt="文件面板的浏览器内预览：左为一份 PDF 基准报告（演示数据），右为带代码、表格输出与图表的 Jupyter Notebook。" src="docs/assets/file-preview-light.png" width="100%">
</picture>

文件面板在浏览器里直接预览 PDF、Office、Notebook、音视频、HEIC / PSD 图片、压缩包与 3D 模型，不经第三方服务；Word、Excel、PowerPoint 与 PDF 可以一键「转为 artifact」。环境停机时也能只读浏览，不会唤醒它。

### 接手远程桌面

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-control-dark.png">
  <img alt="远程桌面面板：顶部横幅提示「你在操作桌面」并提供「交还」按钮，下方是 orb 里浏览器打开的发布看板页面。" src="docs/assets/desktop-control-light.png" width="100%">
</picture>

Agent 操作浏览器时，你可以在「桌面」里观看。遇到登录或验证码，接管桌面亲自完成，再点「交还」让 Agent 继续。手机上可以从对话里的实时预览进入全屏桌面。

<picture>
  <img alt="线程右面板的桌面页签：左侧对话里有 desktop_record 开始与停止的工具卡，右侧远程桌面里终端窗口叠在代码编辑器之上，画面下方居中一条任务栏，依次为 Chromium、终端、代码编辑器、文件管理器、文本编辑器与 LibreOffice。" src="docs/assets/desktop-dock-light.png" width="100%">
</picture>

任务栏内置 Chromium、终端、VSCodium、文件管理器、文本编辑器和 LibreOffice。Agent 可以操作桌面应用，用 `desktop_record` 把演示录成视频发回对话。需要保留登录态时，选用[浏览器 Profile](docs/features.md#浏览器-profile)；可按 Profile 或线程指定[出口代理](docs/features.md#浏览器出口代理)，代理失败不会退回直连。连上 1Password 后，Agent 遇到登录页可以用 `browser_login` [代填用户名、密码与两步验证码](docs/features.md#1password-代填登录)，模型看不到密码。

## 执行环境

| 后端 | 隔离方式 | 适合 |
|---|---|---|
| Docker | 普通容器，剥离 `NET_RAW` / `NET_ADMIN` | 默认选择 |
| Sysbox | 非特权 UID 映射，容器里可跑 `dockerd` | 需要 Docker-in-Docker 的项目 |
| Firecracker | 独立内核的 microVM | 不可信代码、需要内核级隔离 |
| 本机 Runner | 你自己机器上的普通用户进程，跑 Oryn Core，配置不含密钥 | 本地目录、本地硬件 |
| 桌面 App 本机 Agent | 同本机 Runner，由桌面 App 托管，随 App 启停 | 不想配 provider / Docker：在这台电脑的任意目录里直接开线程 |

**桌面 App 本机 Agent**：新建线程时在执行位置里选「这台电脑 → 选择文件夹…」，或在「设置 → 桌面应用」打开「在这台电脑上运行线程」。App 从所连服务器下载同版本的 `orbd`，以本设备身份登记一台 runner 并作为子进程托管；这台 runner 可以在这台电脑上的**任意绝对路径**开线程（不设目录清单，权限即你的系统用户权限，不另加审批），手机等其它客户端也能看到这些线程，并能用「其他路径…」继续开新线程。App 退出即离线，期间的消息排队；吊销设备或更换服务器时这台 runner 一并删除。支持 Linux x64 / arm64、Apple 芯片 macOS、Windows x64，详见 [docs/desktop.md](docs/desktop.md#日常使用)。

工作线程默认使用新 orb。项目可以在 `.oryn/setup` 里安装依赖，在 `.oryn/resume` 里做唤醒后的快速检查。开启[项目快照与预热池](docs/features.md#项目快照与预热池)后，后台会跟随基线分支预构建，新线程可以直接使用准备好的环境。分叉线程时可以共用原环境，也可以复制一份独立修改。

| 你要做的事 | 环境里会发生什么 |
|---|---|
| 暂停几小时 | 空闲时自动冻结。重新打开线程或访问受管服务时可以唤醒。 |
| 换 CPU、内存或 Provider | 从线程菜单选「更换 Orb…」。同一台 orb 上的线程一起搬迁；同一 Provider 用磁盘快照，跨 Provider 完整保存后在新环境恢复。当前回合结束后才搬，期间发的消息先排队。 |
| 继续久未使用的线程 | 默认无活动满 7 天且已停机的 orb 可回收。控制面先加密备份，在断网沙箱里校验通过才删盘。只要备份还在，发消息就会在新环境恢复。 |

**跨 Provider 搬迁或回收时，哪些东西会留下？** 整个家目录都会带过去：各仓库、工作树、`.env`、数据库、会话与配置，连同你装的系统软件。可以重新生成的缓存和运行中的进程不带。有内容保存不了时不删除、不切换，原环境保留并说明原因。详见[工作区回收](docs/deploy.md#工作区回收m39)和[热换与回滚](docs/deploy.md#orb-热换m37)。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/sandbox-providers-dark.png">
  <img alt="线程信息页列出沙箱的网络状态与回收倒计时，Provider 总览显示节点负载和磁盘用量。" src="docs/assets/sandbox-providers-light.png" width="100%">
</picture>

- **[Agent 沙箱](docs/features.md#agent-沙箱)**：要在干净环境里复现问题，或当前 orb 缺少 Docker 时，可以另开一台不带凭据的临时机器。可选断网或允许出网；启动时就断网的沙箱不能再开网。默认空闲 30 分钟、到期或线程归档后自动销毁。
- **Provider 总览**：`/providers` 一页看每个 Provider 节点的在线状态、宿主机 CPU / 内存 / 磁盘、orb 状态分布、快照与任务队列，展开可看每台 orb 的可写盘与实占核数。

## Boxes

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/boxes-dark.png">
  <img alt="左图：Boxes 总览，列出 workbench 与 lab 两台 box 的规格、应用数与最近部署，下方是部署、重启、失败与停机的活动流；右图：workbench 的 box 页，三个应用各有自己的地址与部署提交，右侧是近 21 天的用量柱状图、运行时段与规格。" src="docs/assets/boxes-light.png" width="100%">
</picture>

**临时看效果，用 [Portal](docs/deploy.md#portal受管服务的浏览器入口)；要在线程结束后继续提供服务，用 [Boxes](docs/features.md#boxes)。** 在仓库里用 `.oryn/box.yaml` 声明构建命令和服务，让应用监听 `$PORT`。在「更多 → Boxes」建好机器后，第一次在线程中运行 `oryn boxes deploy --on <box> --name <应用名>`，以后在同一目录运行 `oryn boxes deploy`。部署的是仓库的 `HEAD`，不包含未提交的改动。

- **地址与访问**：一台 box 可运行至多 16 个应用。配置 Portal 泛域名后，每个应用都有独立地址。应用默认公开，内部工具部署时加 `--private`。
- **运行与回滚**：按时区设置每日启停时间。新版本启动失败自动退回，另可从最近三个版本中选择回滚。应用数据写入独立数据目录，重新部署不会覆盖。
- **线上排查**：可以直接在应用的线上目录开线程。这里的修改会影响线上数据；同一台 box 上的应用和线程共用系统用户，互不信任的应用应放到不同的 box。删除 box 也会删除上面的数据。

## Artifacts、设计画布与视图

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/design-variants-dark.png">
  <img alt="设计画布把同一官网首页的三版设计并排展示，每版都能单独选定。" src="docs/assets/design-variants-light.png" width="100%">
</picture>

### 把方案变成可交付的文件

- **选设计**：让 Agent 为同一屏做 2–4 版方案。点「选定此方案」，其余画框移到「备选方案」页，后续页面沿用选中的风格。可以套上手机或浏览器外壳，在原型模式里点通页面。
- **交付前端**：设计画布使用 TSX 和 Tailwind CSS 4。活跃 orb 配好 Portal 域名后可以实时预览；回合结束保存源码和静态产物。可以导出样机 PNG、PDF、可运行的前端工程，或部署到 box。
- **审阅文档**：[Artifacts](docs/features.md#artifacts) 保存页面、画布、文档、幻灯片与原生 Office 文件的版本。Word、Excel、PowerPoint 和 PDF 能在浏览器里预览，评论可以落到页面位置或单元格区域。要直接在线编辑 Office 文档，可部署 [Collabora](docs/deploy.md#office-引擎m32)。

### 在对话里看结果、做决定

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/views-dark.png">
  <img alt="左边是离线补拉回归的指标、耗时趋势和分端结果；右边用表单确认目标分支、评审人和灰度比例。" src="docs/assets/views-light.png" width="100%">
</picture>

[视图](docs/features.md#视图)适合当场做决定。比如先读各端的回归结果，再填右边的表单决定怎么开 PR。`render_ui` 使用跟随主题的表格、图表和表单，`render_html` 在隔离的沙箱帧中运行交互页面。表单提交一次后锁定，答案交回 Agent。

回复里的图片、视频和音频可直接查看，回合结束时保存到控制面，orb 释放后仍能回看。文件、线程、项目、事项、box 和 artifact 也可以作为[引用](docs/features.md#转录与工具卡)出现在正文或独立卡片里。

### 改稿与分享

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/writing-share-dark.png">
  <img alt="左侧在写作块里编辑发布前联调邮件；右侧分享线程时，自己的设备和公开读者使用不同链接。" src="docs/assets/writing-share-light.png" width="100%">
</picture>

**写作块**适合还要亲自改一遍的邮件、消息和短文档。直接改正文，或选中一段点「要求修改」。改动自动保存，下一次发消息时 Agent 会收到你改过的版本。定稿后可复制富文本、下载 Markdown 或 Word，或存为文档 artifact。

**换设备和公开分享是两件事。** 「给自己的设备」生成需要登录的私有链接，可以扫码接着看。「给别人看」可以发一份停在当前时刻的公开快照，或创建随线程更新的实时链接。公开页里的[写作块](docs/features.md#写作块)只展示 Agent 的原稿，不附上你的改稿全文。如果要交付改稿，请导出定稿再分享；已经发出的文件副本无法撤回。

## 收件箱与项目

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/artifacts-inbox-dark.png">
  <img alt="收件箱集中列出线程和 Bot 正在等的答复，Artifacts 总览用缩略图展示已保存的成果。" src="docs/assets/artifacts-inbox-light.png" width="100%">
</picture>

**要你做决定，去收件箱；要找做好的东西，去 Artifacts。** 收件箱按状态分组，选项题可以当场回答，Bot 的确认卡单独列出。Artifacts 可以按名称和类型找回页面、文档或画布，不用记得是哪条线程做的。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/project-palette-dark.png">
  <img alt="项目主页列出最近线程、提交和待办；命令面板搜索「快照」，同时匹配线程和对话内容。" src="docs/assets/project-palette-light.png" width="100%">
</picture>

- **找进度**：项目主页列出等你回复的线程、打开的 PR、失败的 CI、近 7 天成本和基线提交。只记得一句话时，按 `Ctrl/⌘ K` 搜索对话正文。
- **归档前检查**：线程空闲后，侧栏的琥珀色上传图标提醒你还有提交没推送或文件没提交。悬停可看数量和上次检查时间。
- **留待办**：在项目主页或线程的「信息」里写下后续工作，点「交给 Agent」开线程。线程标记为已交付后，对应[项目待办](docs/features.md#项目待办)自动勾选。Agent 可以更正或撤回自己登记且尚未派发的条目。已经做完但还没勾选的待办，无论谁登记的，Agent 都可以用 `oryn todo done <id> --commit <提交>` 标为完成并附上提交。只有你能删除别人登记的待办。
- **管理代码**：可以连接现有 Git 仓库，也可以新建 [Oryn 托管仓库](docs/features.md#托管仓库)，用 `oryn clone` 克隆到本地。

### 在一个线程里改多个仓库

比如同时改 RPC 的两端：在 Oryn 项目里关联 `oryn-core`，让同一个 Agent 修改协议、联调客户端和内核，再分别提交、开 PR。两个仓库各自保留 Git 历史。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/linked-repos-dark.png">
  <img alt="左边在项目设置里给 oryn-core 指定挂载名和说明；右边新建线程时勾选本次需要的关联仓库。" src="docs/assets/linked-repos-light.png" width="100%">
</picture>

1. 在「项目设置 → 关联项目」点「添加关联」，填挂载名和说明，选择是否默认挂载、是否同时在对方项目里建立反向关联。每个项目最多关联 8 个项目，关联不传递。
2. 新建线程时在项目菜单里勾选仓库。已有的普通工作线程也可以在「信息 → 关联仓库」里点「挂载」，或在 orb 中用 `oryn repo ls`、`oryn repo add <挂载名>`。等克隆完成再操作。
3. 主仓库在 `~/workspace/repo`，关联仓库在 `~/workspace/linked/<挂载名>`。挂载不会自动执行对方的 setup 或注入对方的项目环境变量。文件和改动面板可以切换仓库，推送门禁按目标仓库所属的项目判断。

如果是**几个线程分别改同一个仓库**，可以在集成线程里用 `@` 提及其他线程，让 Agent 先读对话。在 orb 中用 `oryn thread list` 列出可以取回改动的父子线程、同项目或同 Space 线程，再用 `oryn thread pull <线程>` 取回提交与未提交的改动。两份结果分别写到 Git 引用，不直接改动当前工作区。

## 全局助手与 Space

**工作线程做具体任务，Bot 负责持续跟进，Space 围绕一个目标协调多个线程。** 以发布为例：让工作线程修改版本号和迁移脚本，让 Bot 盯住 PR 和 CI；如果还要并行跑多端回归，可以把整次发布交给一个 Space。

### 在主线看进度

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/assistant-dark.png">
  <img alt="全局助手主线：左侧列出派出的线程，中间是上游同步结果和定时提醒，右侧栏列出等你操作的请求和在做的事项。" src="docs/assets/assistant-light.png" width="100%">
</picture>

从「Bots」进入，点头像切换主线。派出的工作线程挂在对应 Bot 下方，查找和工具调用收在「幕后」。有结果需要告诉你时，Bot 才在主线发消息、推送通知。

[右侧栏](docs/features.md#现场)回答三个问题：**什么在等我、它正在做什么、接下来还有什么**。可以当场回答提问，点开派出的线程看进度、追加指示，也能翻它的记忆和定时。收起后点 Bot 的头像打开。

### 给专职 Bot 分工

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/bot-items-dark.png">
  <img alt="左侧预览 PR 评审模板的职责、第一次对话和建议触发条件；右侧打开「#12 发布 v2.3」，查看完成标准、关联线程、失败的 CI 和评论。" src="docs/assets/bot-items-light.png" width="100%">
</picture>

- **先试一件事**：在「设置 → Bot」从[模板](docs/features.md#bot-模板导入与导出)创建，先看它做什么、何时汇报。用「工作内容」写职责，persona 写语气。第一次先试做一小件事，建议的定时和触发规则要你同意才建立。
- **把承诺记成事项**：项目待办记的是以后要做的工作，[事项](docs/features.md#事项)记的是 Bot 已答应交付的结果。比如上图的 #12，把完成标准、相关线程、PR 和讨论串在一起。你改了标准或写了评论，Bot 会收到。仍有工作没收尾时，Bot 要先处理，或写明理由才能强制关闭。
- **减少重复交代**：每个 Bot 有自己的备忘、技能和工作日志，共享你允许保留的长期偏好。可以录一段操作演示让它整理成技能，看过全文再保存。专职 Bot 还会[定期巡视](docs/features.md#巡视与建议)，发现卡住的线程或失败的 CI 时先给建议，点「开始」才行动。

在 Bot 详情的「能碰到什么」里核对电脑、工具和凭据范围。可以不给电脑、单独分配一台，或共用电脑的不同屏幕。**分屏不等于隔离。** [只给 Bots 用的 MCP](docs/features.md#只给-bots-用的-mcp-服务器)控制工具发给谁；[守门人](docs/features.md#守门人)决定对外动作如何审查。默认自动判断，也能选「每次问我」。「全部放行」会跳过你亲自发起的回合里的审查，包括付款和改权限。支付渠道另见 [Link 钱包](docs/features.md#bots-的钱包link)和[支付宝](docs/features.md#bots-的支付宝)。

### 群聊与白板

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/room-board-dark.png">
  <img alt="v2.3 发布前对齐：左边是多个 Bot 在房间里讨论分工，右边是同一房间的共享白板和版本记录。" src="docs/assets/room-board-light.png" width="100%">
</picture>

把 2–6 个 Bot 拉进[群聊房间](docs/features.md#群聊房间)，用 `@` 点名或回复某条消息指定谁来答。把结论、分工和待办写到同一份 Markdown 白板，免得后来加入讨论的成员需要翻完整段对话。

白板每次保存都生成新版本，可以从最近 20 个历史版本恢复成新的一版。**改白板不会唤醒成员，群聊发言也不算批准。** 要人接手就在群里点名；要批准操作则回对应 Bot 的私聊处理确认卡。

### 跟进问题和控制成本

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/research-dark.png">
  <img alt="左侧管理 Firecracker 快照兼容性等跟进话题；右侧设置后台研究的数据来源、模型、每日花费上限和研究偏好。" src="docs/assets/research-light.png" width="100%">
</picture>

比如在工作线程里说「帮我跟进上游什么时候修复这个问题」。在主 Bot 右侧栏的「定时 → 管理跟进」里查看、暂停或立即检查话题。启用后台研究后，可在「设置 → Bot」里主 Bot 的详情选择研究模型、思考档位和每日花费上限。公开信息跟进与私有资料检查分开运行，有新发现再回主线汇报。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/coord-stats-dark.png">
  <img alt="左边是 Space 协调者和工作日巡检，右边按模型查看花费趋势、缓存命中率与预算。" src="docs/assets/coord-stats-light.png" width="100%">
</picture>

- **协调一次交付**：[Space 协调者](docs/features.md#space-协调者)拆解目标，给工作线程指定角色或模型，把你上传的文件交给执行者，需要决策时再汇总。协调者本身不能联网、调用 MCP 或操控 Runner。
- **按时或按事件启动**：[定时任务](docs/features.md#定时任务)可以复用现有线程，也可以每次开新线程。先跑一条检查命令，条件不满足就跳过，不调用模型。项目级定时可接[入站 Webhook](docs/features.md#入站-webhook)；外部系统若还要读进度、追加消息，用[对外线程 API](docs/features.md#访问令牌与对外线程-api)。
- **查看用量**：[统计](docs/features.md#成本与产出统计)按模型、项目和 Space 查看成本、缓存命中率与首字延迟，可以设置日、月预算告警。

## Agent 配置、记忆与集成

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/settings-dark.png">
  <img alt="左侧设置默认身份、思考档位和角色轮换顺序；右侧管理 SSH 主机、密钥和网关审计。" src="docs/assets/settings-light.png" width="100%">
</picture>

| 要调整什么 | 在哪里配置 |
|---|---|
| 默认模型和失败回退 | 「设置 → 模型与角色」里给各角色选模型、思考档位和备用模型链。技能、子 Agent、规则、扩展和 MCP 也可以在设置中管理。 |
| 只对一个项目生效的约定 | 在项目设置里加规则、技能、环境变量和 Git 令牌。项目 Agent 配置会下发到环境，不写进仓库。 |
| 让新线程接着上次的经验工作 | [Hindsight 记忆](docs/features.md#hindsight-记忆)按项目隔离，同一项目的线程共享；跨项目经验经你批准才生效。 |
| 让 PR 的后续进展回到线程 | 连接 GitHub 账号后，页头显示 PR 和 CI 状态，评审、评论与 CI 失败会回到对话。自动化预设包括分诊、PR 评审和发布哨兵。 |
| 让 Agent 操作远端机器 | 登记 [SSH 主机](docs/features.md#ssh-主机)后，Agent 可以按主机名读写文件、执行命令。私钥留在控制面，网关记录审计日志。 |
| 使用订阅模型 | 在[供应商登录](docs/features.md#供应商登录)里连接 Stencil（omp pass）、Codex、Claude Code 或 Antigravity，按账号查看配额和重置时间。 |
| 让模型读录音或视频 | 在模型选择器里看输入能力，上传文件后说要看哪一段。支持音频的模型也可以按时间转写；[Antigravity](docs/features.md#antigravity-订阅模型) 的可用能力取决于本机 CLI 和账号。 |

> [!WARNING]
> [Antigravity 订阅模型](docs/features.md#antigravity-订阅模型)是可选接入方式。Google 的条款不允许这种用法，账号可能被停用。启用前请先了解风险。

## 全平台客户端

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/mobile-views-dark.png">
  <img alt="iOS 模拟器里 Oryn App 的三张截图：打开的下沉式侧栏与系统液态玻璃底栏；线程页的原生页头（侧栏钮、标题胶囊、视图钮）与底部输入坞；新建线程页，点阵背景上的输入框与 role 胶囊。" src="docs/assets/mobile-views-light.png" width="100%">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/duo-views-dark.png">
  <img alt="iPhone Duo 模拟器里的 Oryn App：左为合上时的外屏，手机布局，页头只剩原生标题胶囊，侧栏开关、视图菜单与四个分区竖排在相机一侧的原生液态玻璃竖栏里；右为展开横放的内屏，侧栏与对话并排，会话树、信息面板与更多也进了右侧的原生竖栏。" src="docs/assets/duo-views-light.png" width="100%">
</picture>

| 平台 | 形态 | 亮点 |
|---|---|---|
| 浏览器 | Web / PWA | 无需安装 |
| Windows / macOS / Linux | Tauri 2 桌面 App | 无系统标题栏，macOS 原生红绿灯；托盘、全局快捷键、`oryn://` 深链接、开机自启（可隐藏窗口）；[本机 Agent](docs/desktop.md#日常使用)：在这台电脑的任意目录里开线程，不需要服务器有 Docker 或 orb |
| Android | Tauri 2 App（`foss` / `gms`） | 沉浸式全面屏；端到端加密推送：`foss` 走 UnifiedPush，`gms` 配对即经官方推送网关走 FCM；通知上直接作答 |
| iOS | Tauri 2 App（[TestFlight](https://testflight.apple.com/join/8QRYdUua)） | iOS 26 原生 Liquid Glass：系统底栏悬浮在内容之上，页头视图菜单是系统液态玻璃菜单，标题菜单从胶囊里形变展开；iPhone Duo（iOS 27.1+）合上与展开横放时页头按钮和分区竖排进相机一侧的原生竖栏，折叠展开不重载页面；APNs 推送经官方网关，见 [附录 A](docs/mobile.md#附录-aios) |
| 终端 | `oryn` CLI | `thread attach` 流式交互，`sync` 把远端改动实时镜像到本机 |
| Chrome | 浏览器中继扩展 | 让 agent 复用本机 Chrome 的登录态与内网；按标签页授权，新标签与高危操作在扩展里非阻塞审批，见 [features.md](docs/features.md#本机浏览器中继chrome-扩展) |

### 从另一台设备接着做

- **把内容交给 Oryn**：从其他 App [分享](docs/features.md#系统分享)文字、网址、图片或文件，选择新线程、已有工作线程、Bot 或 Space。Android 还可以选中文字点「问 Oryn」。桌面、PWA 和 Android 会预填输入框，等你发送。**iOS 分享扩展里写了话会直接发送**；没写话时，下次回到 App 再补充。
- **在手机和电脑间切换**：扫描私有链接的二维码，或在 iPhone、iPad 和 Mac 间用 Handoff 继续浏览。Handoff 只接收同一台已配对服务器上的页面。点通知会打开对应对话并补拉新消息，保留未发出的草稿。
- **只读重点**：「设置 → 通知 → 通知摘要」默认关闭。开启后可以单独选总结模型和思考档位，没选模型时用 `default`，超时或失败则发纯文本。启用 advisor 的线程会先等评议，最多等 90 秒。iOS 将同一线程的通知归成一组，读完后清除。

## 架构与安全

```mermaid
flowchart LR
  C[Web / Desktop / Mobile / CLI] -- REST + WebSocket --> D[orynd 控制面]
  P[oryn provider run] -- 长轮询拉取任务 --> D
  P -- Docker / Sysbox / Firecracker --> O
  subgraph O[隔离 Orb 环境]
    B[orbd] -- RPC + JSONL --> A[Oryn Core<br/>omp --mode rpc-ui]
  end
  R[个人机器 orbd --runner] -. 无密钥配置 · 模型 / 记忆 / SSH 中转 .-> D
  B -- WS + yamux 出站长连接 --> D
  D -- 按主机注入真实密钥 --> U[模型 API / Git 远端]
```

| 组件 | 路径 | 职责 |
|---|---|---|
| `orynd` | `cmd/orynd` | 控制面单二进制：REST + WebSocket、SQLite、Passkey / 密码 + TOTP 登录与设备配对、调度、协调沙箱、出站密钥注入代理、内嵌 Web 前端 |
| `orbd` | `cmd/orbd` | 环境内守护进程：出站长连接回控制面，监督 Oryn Core，托管服务、桌面与本地出站代理；`--runner` 模式接入个人机器 |
| `oryn` | `cmd/oryn` | 命令行客户端与宿主机 Provider 执行器（`docker`、`firecracker`、脚本 `dispatch`） |
| `web/` | `web/src` · `web/src-tauri` | React 19 + Tailwind CSS 4 前端，以及桌面与移动端的 Tauri 2 壳 |
| `images/` | `images/orb` · `images/fc` | Arch Linux 开发镜像与锁定摘要的 Firecracker 内核及根盘 |

### 数据会发给谁

自托管的是工作台。使用第三方模型、记忆或联网服务时，相关数据仍会发给这些服务。你配置了哪些服务，请求就发往哪些服务，当前清单在「设置 → 隐私与数据」。全局助手联网会访问公网网站，需要你[单独同意](docs/features.md#数据去向与同意)，可以随时撤回。

### 哪些权限会进入执行环境

1. **凭据隔离**：默认 `proxy` 模式下，环境里的配置只有 `oryn-ph-…` 占位符，真实值由控制面按上游主机注入，响应里的回显也会被脱敏回去；显式设为 `env` 模式的密钥和未绑定上游主机的模型 Key 会以环境变量下发。需要 OAuth 的 MCP 服务器在「设置 → MCP 授权」里授权一次，令牌同样只留在控制面，由出站代理注入（见[部署文档 · MCP OAuth](docs/deploy.md#mcp-oauthm43)）。
2. **Git 访问范围**：github.com 用 OAuth 账号令牌，能读写哪些仓库取决于账号自身权限，项目可另开推送 / 开 PR 门禁；其它 Git 主机（PAT）上，绑定仓库的环境只能读写那一个仓库，未绑定的只能只读克隆。
3. **单向信任**：环境令牌每次创建、唤醒、快照后轮换；个人机器 Runner 只接收不含密钥的配置并经控制面中转访问模型、记忆与 SSH 主机（密钥从不下发），普通环境里的 Agent 也无法操控 Runner。
4. **后台研究**：查公网的研究员只拿到话题标题和问题，不能读文件和其他对话。查私有资料的研究员不能浏览公网，只能用你选定的只读 MCP 工具。发现交给主线以只读方式处理。
5. **[公开的自动化入口](docs/features.md#公开的自动化入口)**：开放给任何人的 GitHub 规则、入站 Webhook 和对外 API 启动的线程按不可信任务处理。它们只用 Agent 的 GitHub 账号，不借用浏览器 Profile。项目密钥和环境变量默认不下发，需要的凭据在项目设置里逐项允许。

完整说明见[功能详解 · 安全边界](docs/features.md#安全边界)与[部署文档第 7 节](docs/deploy.md#7-安全)；后台研究的边界见[部署文档 · 后台研究](docs/deploy.md#后台研究m26)。

## 快速开始

以下步骤在一台 Linux 机器上运行控制面和 Docker Provider，目标是从浏览器开一个能回答问题的工作线程。全局助手和 Space 还需要[协调宿主](docs/deploy.md#8-协调宿主space-与全局助手)。

**准备**：在仓库根目录操作。需要 x86-64 或 ARM64 Linux、Git、Make、Go `1.27.1`、Bun `1.4.4`、Docker Engine（默认 `docker0` 网桥），以及 `ip`、`curl`、`jq`、`sha256sum` 和 `rsync`。确认当前用户能运行 `docker info`，Docker 数据盘至少留出 40 GB。

**1. 构建**

```bash
# 先构建内嵌前端，再编译控制面 bin/orynd、客户端 bin/oryn 等程序
make web
make build

# 拉取钉定版本（core/source.json）的 Oryn Core，构建本机开发镜像 oryn-orb:dev
scripts/fetch-core.sh
make image
```

`make image` 结束时会在断网容器里以非 root 用户跑冒烟，输出 `orb 镜像离线冒烟：通过`。

**2. 启动控制面**

```bash
# 网页和 CLI 走本机回环地址，orb 通过 docker0 上的 TLS 端口连接控制面
mkdir -p .dev
DOCKER_IP=$(ip -4 -o addr show docker0 | awk '{print $4}' | cut -d/ -f1)
cat > .dev/quickstart-orynd.yaml <<EOF
listen: ["127.0.0.1:7600"]
public_url: "http://localhost:7600"
portal_domain: "localhost"
data_dir: "./.dev/quickstart-data"
orb_tls: { listen: ["${DOCKER_IP}:7643"] }
EOF
./bin/orynd --config .dev/quickstart-orynd.yaml
```

首次启动会在日志里打印一次性的 `http://localhost:7600/setup#token=ost_…`。在浏览器打开它，注册管理员 Passkey（或改用密码 + 验证器 App 的 6 位验证码）并保存恢复码。

> [!NOTE]
> 仓库里的 `dev/orynd.yaml` 额外监听 Firecracker 网段 `172.31.255.1`，没有初始化该网卡时请用上面的纯 Docker 配置。

**3. 登录 CLI 并启动 Provider**（第二个终端）

```bash
./bin/oryn login --url http://localhost:7600

# 创建名为 local 的 Provider 并启动 Docker 执行器
DOCKER_IP=$(ip -4 -o addr show docker0 | awk '{print $4}' | cut -d/ -f1)
(umask 077; ./bin/oryn provider create local > .dev/quickstart-provider.token)
cat > .dev/quickstart-provider.yaml <<EOF
url: "http://127.0.0.1:7600"
token_file: ".dev/quickstart-provider.token"
orb_url: "https://${DOCKER_IP}:7643"
driver: docker
docker:
  image: "oryn-orb:dev"
EOF
./bin/oryn provider run --config .dev/quickstart-provider.yaml
```

**4. 配好模型，验证第一条线程**

1. 保持两个进程运行。在第三个终端执行 `./bin/oryn provider ls`，确认 `local` 的状态为 `online`、驱动为 `docker`。
2. 打开 `http://localhost:7600`，在「设置 → 配置文件」编辑 `models.yml`，在「密钥」里配置模型所需的凭据，再到「模型与角色」为 `default` 选择可用模型。已有本机 omp 配置也可以用 `./bin/oryn config push ~/.omp/agent` 导入，注意它会**整体替换**控制面的全局配置。
3. 新建工作线程，发送「只读查看当前工作目录，告诉我路径和可用的 Git 版本」。收到路径和版本号，就跑通了从网页到模型、再到 orb 执行命令的流程。

准备对外提供服务时，按[生产部署手册](docs/deploy.md)配置反向代理、Portal 泛域名证书和网络隔离。要改源码、生成协议或重拍截图，见[开发指南](docs/development.md)。

## CLI 速查

<details>
<summary><strong>控制面上的 <code>oryn</code> 命令</strong></summary>

```bash
# ── 认证、配置与密钥 ──
oryn login --url https://oryn.example.com                    # 设备配对登录（浏览器输入配对码批准）
oryn config push ~/.omp/agent                                # 整体替换全局配置；models.yml 的字面 apiKey 转入密钥库
oryn config pull                                             # 拉回文本配置（models.yml 默认存为 models.oryn.yml）
oryn config push --project myproj                            # 在仓库根目录把 ./.omp 上传为该项目的 Agent 配置（整体替换）
oryn config pull --project myproj                            # 把项目的 Agent 配置拉回 ./.omp
oryn secrets set git/gitlab.com/token                        # 写入 Git 令牌；github.com 使用 GitHub 集成的 OAuth 账号
oryn secrets set FOO bar --project myproj --plain            # 项目级环境变量（只注入该项目的 orb，同名时覆盖全局；--plain = 不保密，可读回）
oryn secrets set git/gitlab.com/token --project myproj       # 项目级 Git 令牌（只给该项目的 orb 与仓库镜像用）
oryn git-identity set --name "Ada" --email ada@example.com   # 设置 orb 内 Git 提交身份的全局默认值
oryn ssh key gen main                                        # 生成 SSH 钥匙，公钥打印到标准输出（加到目标机的 authorized_keys）
oryn ssh add web1 --host 10.0.0.5 --user deploy --key main   # 登记主机并立即测试连接（--project 限定到项目，--jump 走跳板）
oryn ssh ls --all && oryn ssh audit --host web1             # 列出主机与最近测试结果；查看网关审计

# ── Oryn 托管仓库 ──
oryn project create notes --hosted                           # 新建 Oryn 托管的空白仓库（带初始提交），输出项目 id
oryn clone notes                                             # 克隆托管仓库，登记 oryn git-credential 作凭据助手（用设备令牌认证）
oryn project create myapp --push --remote oryn               # 在本机仓库里运行：建成托管项目，基线 = 当前分支，推上去（含 LFS 对象）

# ── 执行后端（Provider 与个人机器 Runner）──
(umask 077; oryn provider create prod-fc > provider.token)    # 创建 Provider（令牌仅在标准输出显示一次）
sudo oryn provider preflight --config /etc/oryn/fc.yaml      # 启动前逐项核查 KVM / nftables / UID 区间
oryn provider run --config /etc/oryn/provider.yaml           # 运行宿主机 Provider 守护循环
oryn runner create macbook                                   # 注册个人开发机 Runner，获取 ort_… 令牌
# 在个人开发机上以普通用户接入目录：
# ORYN_URL=https://oryn.example.com orbd run --runner --dir /home/ada/code/app --terminal

# ── 线程、流式挂接与本地镜像同步 ──
oryn thread new --project myproj "排查登录重定向循环并补单测"  # 在指定项目的新 orb 中启动线程
oryn thread new --project Oryn --link oryn-core "检查两端 RPC 是否一致"  # --link 可重复；--no-link 跳过默认挂载
oryn thread new --runner macbook --dir /home/ada/code/app --worktree fix-auth "修复鉴权中间件"
oryn thread attach <线程>                                     # 流式查看转录，支持实时输入引导（steer）、作答与计划审批
oryn thread rpc <线程> '{"type":"get_state"}'                # 向 agent 下发任意 omp RPC 命令并打印应答
oryn thread abort <线程>                                      # 中止当前回合
oryn thread fork <线程> [--entry <条目>] [--env share|copy]   # 分叉线程，打印新线程 id
oryn sync <线程>                                              # 将 orb 内的改动实时镜像至当前干净检出（--apply 落盘）

# ── Space 协调、定时任务与统计分析 ──
oryn space create "v1.2 发布周" --project myproj --goal "完成迁移回归与变更日志"
oryn schedule set <线程> --cron "0 9 * * 1-5" --tz Asia/Shanghai --prompt "汇总昨日 CI 失败"
oryn schedule add --project myproj --every 6h --prompt "检查依赖安全更新并提 PR"
oryn schedule add --project ops --name watch --cron "0 * * * *" --prompt-file watch.md \
  --gate-command "./check.sh"                                # 闸门在本机沙箱里跑数据目录 gates/ 下的脚本，输出 {"wakeAgent": false} 时跳过
oryn schedule update <定时> --gate-host web1 --gate-command "./check.sh"   # 改到 SSH 主机上执行
oryn schedule add --project ops --name on-alert --manual --prompt-file triage.md   # 不按时间触发，只手动或经 Webhook 触发
oryn schedule webhook <定时> [--rotate] [--secret-stdin | --clear-secret]   # 开启 / 换新地址（只显示一次）、设置签名密钥
oryn schedule webhook rm <定时>                              # 关闭 Webhook，地址立即失效
oryn stats --since 30d --by model                            # 按模型汇总近 30 天 Token、缓存与成本（支持 --csv / --json）
oryn stats budget set --daily 20 --monthly 300 --warn 80     # 配置日/月成本预算与预警百分比

# ── Boxes（常驻机器与应用）──
oryn boxes create workbench && oryn boxes list               # 新建常驻机器并查看状态与已部署应用数
oryn boxes secrets set DATABASE_URL --box workbench --app wiki --value "postgres://localhost/wiki"
oryn boxes restart workbench --app wiki                      # 重启应用服务以加载最新密钥与环境变量
oryn boxes exec workbench --app wiki -- ./migrate            # 在应用线上目录执行命令（流式输出，Ctrl-C 中断）
oryn boxes cp ./seed.db workbench:seed.db --app wiki         # 与应用数据目录互传文件
oryn thread new --box workbench --app wiki "排查线上慢查询"    # 在 box 应用的线上目录直接启动线程
oryn sandbox ls --thread <线程> && oryn sandbox rm <沙箱>    # 列出线程名下的 Agent 沙箱并销毁其中一台
```

</details>

<details>
<summary><strong>环境内部的 <code>oryn</code> 命令</strong>（Agent 与开发者在 orb 里使用）</summary>

```bash
oryn orb setup run [--resume]                         # 手动重跑 setup 或 resume 生命周期脚本并上报控制面
oryn orb setup status | logs [--resume]               # 查看最近一次环境配置状态与完整输出
oryn orb service ls | start <名> | logs <名>           # 查看或启停 .oryn/services.yaml 定义的受管服务
oryn todo ls [--all] && oryn todo add "补一条回归测试"   # 查看本项目待办；把不属于当前任务的后续工作记进项目待办
oryn todo edit <id> "<更正后的描述>" | rm <id>         # 更正或撤回本线程登记、还没派给线程的待办
oryn todo done <id> [--commit HEAD]                   # 勾选已经做完的待办（谁登记的都可以），可附上提交
oryn orb desktop status | browser start               # 查看虚拟桌面状态或拉起受管 Chromium
oryn thread new "跑一遍全量集成测试" && oryn thread wait <id>   # 派生子线程并等待其静止（退出码 0/3/4/124）
oryn repo ls                                          # 查看关联仓库及挂载状态
oryn repo add oryn-core                               # 按挂载名追加仓库
oryn thread list                                      # 列出可取回改动的线程
oryn thread pull <线程>                                # 写入 refs/oryn/threads/<线程>/{head,snapshot}，不改工作区
oryn boxes deploy --on workbench --name wiki --create        # 将当前仓库 HEAD 构建打包并部署到 box（首次可顺手建 box）
oryn artifact pull <artifact> --to report.docx               # 取回 artifact 的文件（Office 文件修改前先取回）
oryn design eject <artifact> --to ./site                     # 把设计画布导出成可独立构建的前端工程

# Agent 沙箱（零凭据、用完即焚；orb 外只能用 ls 与 rm）
id=$(oryn sandbox up --network none --backend kvm)           # 开一台断网的沙箱（--network egress 可出网；--idle / --ttl 设回收期限）
oryn sandbox cp --gitignore ~/workspace/repo $id:repo        # 传目录（只带 git 会跟踪的文件）；反向写成 $id:<路径> <本机路径>
oryn sandbox exec $id --cwd '~/repo' -- make test            # 运行命令，输出实时转发、退出码透传；--detach 起后台作业
oryn sandbox jobs $id logs <作业>                             # 后台作业：jobs <id> [ls | logs <作业> | kill <作业>]
oryn sandbox net <沙箱> none && oryn sandbox extend <沙箱> --ttl 1h   # 切网络（创建时为 none 的不能开网）；续期
oryn sandbox ls && oryn sandbox rm $id                       # 列出本机的沙箱；销毁
```

</details>

## 后端性能基准

在仓库根目录使用 [go.mod](go.mod) 指定的 Go 工具链运行。以下微基准自建测试数据，涉及 SQLite 的用例使用临时数据库，不需要启动 `orynd` 或连接生产实例。

```bash
# 消息入库与重算、线程和机器列表、长会话、空闲巡检、搜索索引与稀疏统计
go test -p=1 ./internal/threads ./internal/coord ./internal/api ./internal/orbs ./internal/search ./internal/stats \
  -run '^$' -bench '^Benchmark(IngestBatch|RebuildThreadFacts|ThreadList|BranchRead|OrbList|EvaluateIdle|SpeechIndex|UsageSparse)$' \
  -benchmem -benchtime=60ms -count=1

# Agent 帧、WebSocket 广播与出站流式替换
go test -p=1 ./internal/orbdrt ./internal/threads ./internal/realtime ./internal/egress \
  -run '^$' -bench '^Benchmark(AgentStdout|AgentWriteLine|AgentFrame|FrameFanout|RedactStream)$' \
  -benchmem -benchtime=60ms -count=1 -cpu=1
```

每行的 `ns/op`、`B/op`、`allocs/op` 分别表示单次操作的耗时、累计分配字节数和分配次数。比较两个版本时，在同一台机器上用相同的 Go 版本和基准用例，把 `-count=1` 改成 `-count=6`，按同名场景比较中位数。微基准不代表线上请求延迟或进程常驻内存。

## 文档

完整的使用与部署文档在 **[docs.oryn.best](https://docs.oryn.best)**；下表是仓库内的工程文档。

| 文档 | 内容 |
|---|---|
| [`docs/features.md`](docs/features.md) | 每项能力的完整行为、边界与约束 |
| [`docs/deploy-agent.md`](docs/deploy-agent.md) | 给 AI agent 的代部署手册：只问用户必要的信息，其余自行探测、逐步验证，最后交付给用户 |
| [`docs/deploy.md`](docs/deploy.md) | 生产部署：反代、Portal 证书、网络隔离、协调宿主、快照与预热池、Sysbox、Runner、Firecracker、Hindsight、SSH 网关、[Antigravity 网关](docs/deploy.md#16-antigravity-订阅模型供应商m50) |
| [`docs/desktop.md`](docs/desktop.md) | 桌面客户端：安装、配对、窗口与标题栏、托盘、快捷键、自动更新、App 图标；服务端、桌面与移动 App 的统一发版（`v*`） |
| [`docs/mobile.md`](docs/mobile.md) | 移动客户端：Android 双包、扫码配对、推送与省电、发版；[附录 A](docs/mobile.md#附录-aios) 是 iOS |
| [`docs/app-store.md`](docs/app-store.md) | App Store 提交：审核备注模板与演示服务器、「App 隐私」问卷答案、出口合规、隐私政策与支持地址、提交前检查 |
| [`docs/protocol.md`](docs/protocol.md) | 以 [`schema/openapi.yaml`](schema/openapi.yaml) 为唯一源的协议索引与状态机 |
| [`docs/development.md`](docs/development.md) | 代码生成、构建目标、测试约定、验收脚本、[截图](docs/development.md#界面截图)、UI 排版审计与 ARM64 交叉构建 |
| [`docs/design/`](docs/design/) | 界面设计说明与前端开发守则 |
| [`docs/ui-audit/`](docs/ui-audit/inventory.md) | UI 排版审计：全部界面与浮层清单（含打开路径）、各区域问题记录与修复提交 |

## 内核与第三方组件

- **Agent 内核**：[`Lynricsy/oryn-core`](https://github.com/Lynricsy/oryn-core)，fork 自 [`can1357/oh-my-pi`](https://github.com/can1357/oh-my-pi)（MIT）；钉定版本与 SHA-256 见 [`core/source.json`](core/source.json)。
- **远程桌面客户端**：[`@novnc/novnc`](https://github.com/novnc/noVNC) `1.7.0`（MPL-2.0，未修改源码，按需独立分块加载）。
- **本机浏览器扩展**：`oryn-core/packages/browser-relay`（Chrome MV3 扩展，支持「Oryn 云端模式」直连控制面，按标签页授权与非阻塞审批）；构建好的 `omp-browser-relay-extension.zip` 随 Core 的 Release 发布，见 [`docs/features.md`](docs/features.md#本机浏览器中继chrome-扩展)。

## 许可证

Oryn 以 [GNU Affero General Public License v3.0 or later](LICENSE)（`AGPL-3.0-or-later`）发布。按 AGPL 第 13 条，修改 Oryn 后以网络服务形式提供给他人使用时，必须向这些远程用户提供修改后版本的完整对应源码。

`v0.1.0` 及更早版本中，桌面与移动客户端的 crate（`web/src-tauri`、`web/src-tauri/plugins/oryn-mobile`）声明为 MIT；已按 MIT 取得的这些版本副本继续适用 MIT。第三方组件保留各自的许可证，见上节与各目录下的 `LICENSE`、`NOTICE.md`。

## 贡献

合并 PR 前，每位贡献者都需要签署[贡献者许可协议（CLA）](CLA.md)。签署机器人（[`.github/workflows/cla.yml`](.github/workflows/cla.yml)）会在 PR 里贴出 CLA 当前修订的固定链接和签署语句，在 PR 下原样评论即可：

```text
I have read the Oryn CLA (sha256:<CLA.md 的 SHA-256>) and I hereby sign it
```

语句里的摘要就是该修订 `CLA.md` 的 `sha256sum`，签名只对这份确切文本有效：CLA 文本改动后摘要随之改变，旧的签署评论不会被算作同意新文本，贡献者需要重新签署。签名记录后 PR 上的 `cla/<摘要前 12 位>` 状态检查转为通过，同一账号对同一文本只需签一次。签名存放在 `cla-signatures` 分支的 `signatures/cla.json`。修复提交作者邮箱或补签后，评论 `recheck` 可立即重新检查。维护者修改 CLA 的流程见 [`docs/development.md`](docs/development.md#cla-换版)。

## 友情链接

- [LINUX DO](https://linux.do)：新的理想型社区。
