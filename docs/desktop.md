# 桌面 App（Tauri 2）

Windows / macOS / Linux 的 Oryn 桌面客户端。App 本身只带一个很小的「连接页」，配对完成后主窗口加载**所连服务器自己的 Web UI**，所以界面总是和服务器同一版本，服务器升级不需要同步升级 App。

- 产品名 `Oryn`，应用标识 `com.lynricsy.oryn`，二进制 `oryn-desktop`（`oryn` 是 CLI），深链接协议 `oryn://`。
- 设备令牌只存在于 App 的 Rust 进程和系统凭据库里，网页代码拿不到它：App 用令牌向服务器换一个「属于该设备」的网页会话 Cookie，再在主窗口里打开 Web UI。
- 服务器必须走 HTTPS（见 [deploy.md](deploy.md)）。App 需要联网，连不上时停在连接页自动重连。

## 安装

从 GitHub Releases 的 `v<版本>` 下载（服务端、桌面与移动 App 同一个 Release；`0.1.0` 及更早的预发布在 `desktop-v<版本>`）。客户端没有改动的版本不附安装包，Release 说明末尾的「客户端」一节会写明去哪个版本下载：

| 平台 | 安装包 |
|---|---|
| Windows x64 | `Oryn_<版本>_x64-setup.exe`（NSIS）或 `.msi`。包没有代码签名，SmartScreen 会提示「未知发布者」，选「仍要运行」。 |
| macOS（Apple Silicon / Intel 分架构） | Apple Silicon 用 `Oryn_<版本>_aarch64.dmg`，Intel 用 `Oryn_<版本>_x64.dmg`。已签名并公证的包可以直接打开；没配 Apple 证书的构建是 ad-hoc 签名，首次需在 Finder 里右键「打开」。 |
| Linux x64 | `.deb`、`.rpm` 或 `.AppImage`。 |

Linux 运行时依赖：WebKitGTK 4.1、GTK 3、librsvg，托盘需要 `libayatana-appindicator`（Debian / Ubuntu：`libayatana-appindicator3-1`；Arch：`libayatana-appindicator`），令牌存储使用 Secret Service（GNOME Keyring、KWallet 或 KeePassXC）。AppImage 需要 FUSE 2；没有 FUSE 时设 `APPIMAGE_EXTRACT_AND_RUN=1` 运行。

## 首次运行与配对

1. 在连接页填服务器地址，例如 `oryn.example.com`。不写协议时按 `https://` 处理，路径部分会被忽略。只有 `localhost`、`127.0.0.1`、`[::1]` 可以用 `http://`，但 Linux 上实际仍需 HTTPS，原因见 [deploy.md](deploy.md)。
2. App 在**系统浏览器**里打开 `<服务器>/pair`，连接页上显示配对码（如 `ABCD-EFGH`，10 分钟内有效）。
3. 在浏览器里登录（Passkey，或密码 + 验证码），输入配对码并批准。App 自动收到设备令牌，存入系统凭据库（macOS 钥匙串、Windows 凭据管理器、Linux Secret Service），随后进入 Web UI。

也可以从命令行预填地址：`oryn-desktop --server https://oryn.example.com`。

- **Linux 没有 Secret Service 时**：令牌写入 `~/.config/com.lynricsy.oryn/credentials.json`，权限 0600，与 CLI 的 `~/.config/oryn/credentials.json` 是同一种做法。连接页和「设置 → 桌面应用」会提示这一点。之后这台机器一直使用文件存储，不再尝试凭据库。
- **App 里不能批准其它设备的配对**：App 的会话由设备令牌换来，服务器拒绝它签发新设备。要批准配对，请在浏览器里登录（Passkey，或密码 + 验证码）。
- **吊销**：在任何一端的「设置 → 设备」里吊销这台桌面设备后，App 删除本地令牌并回到连接页。
- **更换服务器**：「设置 → 桌面应用 → 更换服务器…」或托盘菜单。确认后 App 会尽量在服务器上吊销自己，删除本地令牌，然后重启。

## 日常使用

- **启动画面**：已配对时启动不显示连接卡片，只在窗口中央显示一枚大品牌标（右侧竖线闪烁），底部点阵上有光扫过；Web UI 就绪后品牌标平移缩小，落到首页输入框上方的品牌标位置。连不上服务器或需要配对时，品牌标飞进连接卡片。系统开启「减少动态效果」时竖线不闪、光不扫，就绪后整体淡出。
- **托盘**：关闭窗口时默认隐藏到托盘，可在「设置 → 桌面应用」关掉。有待处理或未读线程时，托盘图标带一个点。
  - Windows / macOS：左键单击显示主窗口，右键弹出托盘面板：连接状态、提问入口（点它唤起快速提问小窗）、「待你处理」「未读」「进行中」三组线程（三组都空时是最近 3 条），底部是新建线程、打开主窗口、设置、更多（检查更新、更换服务器）与退出。面板在 macOS 上是毛玻璃、Windows 11 上是 Acrylic、Windows 10 上是实色；点别处收起，↑ / ↓ 选线程、Enter 打开、Esc 收起。面板建不出来时退回系统菜单。
  - Linux：系统菜单，最上方按「待你处理 · N」「未读 · N」分组列出线程（共最多 5 条），另有「快速提问」「新建线程」「打开 Oryn」「设置…」「检查更新…」「更换服务器…」「退出 Oryn」。
- **快速提问小窗**：默认快捷键 `Alt+Space`（macOS 上即 ⌥Space），与主窗口的快捷键各自独立。按下后在鼠标所在显示器底部居中出现一条输入条，问的问题直接开一个新的全局助手对话。发送成功后输入条向上展开成置顶的聊天小窗，系统开启「减少动态效果」时直接切换。把鼠标移到小窗顶部或用 Tab 聚焦顶栏按钮，即可新建对话、在主窗口打开或收起小窗。输入条失焦或按 Esc 就收起（没发出去的草稿留着），聊天小窗不随失焦收起，可以用快捷键、Esc 或 Ctrl/⌘+W 收起（有对话框或菜单开着时 Esc 先关它们；连按两次 Esc 仍是中断回复 / 回退，所以单按 Esc 要过约半秒才收起），Ctrl/⌘+N 开新对话。小窗里的站内链接在主窗口打开：主窗口有未保存的内容或开着对话框时先询问，取消就留在原页并提示没有打开（托盘菜单、系统通知与深链接的跳转同样处理；判断在主窗口页面里，不要求更新桌面端）。拖动小窗后下次在新位置出现。闲置超过设定的时间（「设置 → 桌面应用 → 空闲后开始新对话」，默认 10 分钟）再唤起会回到输入条，旧对话仍在助手的历史里。命令行 `oryn-desktop --quick` 唤起或收起正在运行的实例的小窗（Wayland 下把它绑到系统快捷键）。小窗要服务器也是这一版或更新；服务器较旧、或页面还没准备好时，快捷键改为显示主窗口。外观：macOS 毛玻璃、Windows 11 Acrylic、Windows 10 实色；Linux 有合成器时是半透明玻璃（KWin 与开了背景模糊的 picom 会模糊背后，GNOME 不模糊），没有合成器时是实色，圆角靠裁窗口形状。
- **系统通知**：窗口隐藏或最小化时，线程跑完、等你回答或出错会弹系统通知，点击直接打开该线程。窗口在前台时只显示应用内提示。App 没在运行时不会有桌面通知，这时由服务器上配置的其它渠道（Telegram、Web Push 等）送达。
- **深链接**：`oryn://thread/<线程 id>` 打开该线程，`oryn://` 打开首页，`oryn://go?path=<百分号编码的站内路径>` 打开任意站内页面（网页与登录页的「在 App 中打开」用它；路径必须以 `/` 开头、不以 `//` 开头、不带反斜杠与控制字符，否则忽略）。App 始终只有一个实例，再次启动或点击深链接都会唤起已运行的窗口。
- **全局快捷键**：默认 `Control+Alt+Space`，用来显示或隐藏主窗口。可在「设置 → 桌面应用」改成其它组合（格式如 `Control+Alt+K`），留空表示不注册。快捷键被别的程序占用、或与快速提问的快捷键相同时，设置页会显示原因并保留旧值。
- **窗口位置与大小**：退出前自动保存，下次启动时恢复。Windows 与 Linux 不恢复全屏：那里的全屏只来自网页里的元素全屏（如桌面面板的「全屏」），隐藏到托盘、退出或重启前会先退出全屏；在全屏中退出而存下了盖满整块屏幕的窗口尺寸时，下次启动改为最大化。
- **退出**：托盘「退出 Oryn」，或在命令行运行 `oryn-desktop --quit`，后者让正在运行的实例正常退出。
- **下载**：网页里的下载保存到系统「下载」目录，同名文件自动编号。下载期间应用内一直显示百分比、已下载大小与速度（服务器没给总大小时没有百分比），完成或失败时换成结果，并弹一条系统通知。
- **分享出去**：线程链接、图片、文件等的「分享…」在 macOS 弹系统分享菜单（`NSSharingServicePicker`，锚在点的按钮上），在 Windows 弹系统「共享」面板（`DataTransferManager`，不需要 MSIX）。Windows 不回报你选了什么或取消了，面板弹出即算分享过。Linux 没有系统分享面板，页面改为显示 Oryn 自己的菜单（复制、保存、邮件、二维码）。要分享的文件先暂存在应用缓存目录的 `share-out/` 下（一次至多 10 个、合计 64 MiB），下一次分享开始和 App 启动时清空。macOS 与 Windows 的原生面板尚未真机验收，调用失败时同样退到 Oryn 自己的菜单。
- **分享进来**（M52）：把文件交给 Oryn 后弹出「分享到 Oryn」选择页，选新线程、最近的工作线程、全局助手、Bot 或 Space 的协调对话，文件按落点上传到附件池或助手文件库并预填进那里的输入框，由你补话后发送。入口：
  - Linux：文件管理器的「打开方式 → Oryn」（deb / rpm 的 desktop 文件声明了常见类型，`Exec` 带 `%U`）；也可在命令行 `oryn-desktop <文件…>`。
  - Windows：资源管理器右键「发送到 → Oryn」（NSIS 安装包在 `SendTo` 目录建快捷方式，卸载时删除；MSI 没有这一项）、把文件拖到 Oryn 的快捷方式上。不注册「打开方式」（文件关联会抢默认程序）。
  - macOS：Finder 的「打开方式 → Oryn」（对任何文件以「备选」身份登记，不会成为默认程序）、拖到 Dock 图标；选中文字或文件后右键「服务 → Send to Oryn」。
  - App 已在运行时再次带文件启动，文件交给已运行的那个窗口；冷启动时先收下，页面就绪后再弹选择页。
  - App 只记路径、不拷贝：一次至多 20 个可读的普通文件（目录、读不到的与第 21 个起列为没收下），大小在选落点时按目标的池核对（附件池按服务器的 `attachments.max_mb`，文件库单文件 100 MiB），超限的不上传、在页面上列出。同一时刻只保留最近一次分享，新的取代旧的。`oryn://` 链接与文件同时出现在命令行时只处理链接。
  - 需要页面的宿主协议版本 16（服务器升级到 M52 S4 之后）；更旧的页面不显示选择页，分享留在内存里等新页面。macOS 与 Windows 的入口尚未真机验收。
- **本机 Agent**：在这台电脑的任意目录里开线程，不需要服务器有 Docker 或 orb 镜像。默认关闭；在「设置 → 桌面应用 → 本机 Agent」打开，或在新建线程的执行位置里第一次点「这台电脑 → 选择文件夹…」时自动打开。
  - 打开后 App 从所连服务器取同版本的 `orbd`（`GET /api/v1/runner-dist`，按 sha256 校验后缓存在应用数据目录的 `local-agent/` 下，服务器升级后在下一次页面加载时换新），再以设备令牌调用 `POST /api/v1/devices/self/runner` 取得绑定到本设备的 runner 与新令牌（每次启动都换发，令牌不落盘，只经环境变量交给子进程），然后托管 `orbd run --runner --managed --any-dir --terminal`。
  - 子进程随 App：App 退出时关闭它的 stdin，orbd 随即停止；隐藏到托盘时仍在线。异常退出按 1、2、4 … 封顶 60 秒退避重启；服务器上删除了这台 runner（令牌被拒）时自动关掉开关。吊销设备或更换服务器同样删除 runner 并关掉开关。
  - 平台：Linux x64 / arm64、macOS arm64、Windows x64。Intel Mac 与 Windows arm64 显示「暂不支持」；服务器没有内嵌 orbd（不是 `make build` 或 Release 构建的）时显示「请升级服务器」。
  - 这台电脑上已有手动运行的 runner（占着 `~/.oryn/orbd/runner.lock`）时 orbd 起不来，设置页显示 orbd 的报错。
  - 需要页面的宿主协议版本 18。
- **Handoff**（M52，macOS）：线程等页面会发布接力活动（`com.lynricsy.oryn.view`，地址是已配对服务器上的同一页面），同一 Apple ID 下的 iPhone / iPad 可以接着打开；从 iPhone / iPad 接力过来时，只认已配对服务器上的站内路径，其它一律忽略（事件日志 `handoff.rejected`）。接收依赖替换 tao 应用代理的两个方法，类名或方法变了时只发不收（事件日志 `handoff.unavailable`）。尚未真机验收。

### 窗口与标题栏

主窗口没有系统标题栏，窗口控件放进 Oryn 自己的侧栏 / 面板顶部。三个平台的做法不同：

| 平台 | 窗口控件 | 位置 |
|---|---|---|
| macOS | 保留系统红绿灯（`titleBarStyle: Overlay`，标题隐藏），不自绘 | 窗口左上 (22, 24)，与侧栏品牌行同一行：红绿灯右侧先是一条发丝分隔线（两侧各 10px），然后是品牌标、字标和通知 / 侧栏开关 / 新建，行高 48px、中线对齐红绿灯，按钮间距收紧。字标按品牌区剩余宽度显示：放得下完整字标才显示，否则只留品牌标（红绿灯让出的宽度随系统版本变化，比如 macOS 26 的红绿灯更宽，所以不按侧栏宽度写死）。侧栏收起时红绿灯落在页头左端，页头让出 84px |
| Windows | 自绘 最小化 / 最大化（最大化后变「还原」）/ 关闭，系统装饰关闭（`decorations: false`） | 右上：右面板展开时在面板标签条右侧、同一行，替掉原来关闭面板的 ×（关面板用页头的面板开关）；面板收起或没有面板的页面（首页、设置）在页头右端；登录、配对卡与连接页在页顶一条透明标题行的右端 |
| Linux | 同 Windows | 默认右上，位置同 Windows。启动时读 GTK 的 `gtk-decoration-layout`（GNOME 由「窗口标题栏按钮」设置同步过来，例如 `appmenu:close`、`close,minimize,maximize:`）：按它决定放左边还是右边、显示哪几个、按什么顺序；放左边时侧栏展开时在侧栏顶部单独一行（三个按钮和品牌行排不进 256px），侧栏收起时在页头左端，右面板保留 ×。读不到或一个按钮都没有时默认右侧三个 |

- **拖动**：侧栏顶部标题行与品牌行、各页头的空白处、右面板顶部标题行、整页卡片的页顶标题行都能拖动窗口；按住移动超过 3px 才开始移动窗口（单纯点击不交给窗口管理器，所以双击认得出来），双击这些地方切换最大化。按钮、链接、输入框、标签等可交互元素不会被拖动。
- **拉伸**：Windows / Linux 去掉系统装饰后仍可拖窗口四边与四角改变大小（Tauri 在窗口边缘保留了约 5px 的拉伸区）。
- **关闭**：自绘的关闭按钮与系统关闭完全一样，仍遵守「关闭窗口时隐藏到托盘」。
- **全屏时**自绘按钮隐藏；**窗口失焦时**自绘按钮变淡。macOS 全屏时系统收起红绿灯，分隔线立即淡出，侧栏品牌区用 transform 平移到红绿灯原来的位置（260ms、`--ease`），退出全屏时平移回来：进入全屏延后 180ms 再走（壳报告全屏时系统的全屏过渡刚开始，先让红绿灯随标题栏淡出），退出不延后（红绿灯在系统退出过渡结束时才出现，品牌区早已让出位置）。退出全屏时分隔线等品牌区回位后（260ms）再淡入。减少动效时直接切换。
- **macOS 全屏的红绿灯**：壳在进入全屏完成后（`NSWindowDidEnterFullScreen`）藏起原生红绿灯与工具栏、退出全屏完成后再显示（事件日志 `window.controls`）。不在「将要进入」时藏，是因为系统拒绝进入全屏时不会发「已退出」，窗口模式会丢掉原生红绿灯；代价是进入过渡期间原生红绿灯仍随标题栏显示。页面在原位置自绘一组红绿灯：平时隐藏，指针移到左上角（红绿灯让位宽 × 标题行）或键盘聚焦时淡入，离开 300ms 后淡出；唤出期间侧栏品牌区平移回来让位。红灯 = 关闭（同原生，遵守「隐藏到托盘」），黄灯置灰（全屏里不能最小化，与系统一致），绿灯 = 退出全屏（`host_window{toggleFullscreen}`）。侧栏收起时页头在全屏里仍按红绿灯让位，红绿灯不会盖住页头按钮。系统在指针贴到屏幕顶边时滑出的菜单栏不受影响。
- 起因：macOS 26 起主窗口挂了一个空的 unified 工具栏（换上大圆角外框），全屏后菜单栏下方曾出现一条白带、盖住页面顶部；最可能的原因是工具栏连同标题栏在全屏时被放进不透明的全屏工具栏窗口（未在真机对照验证）。若藏起后白带仍在，应转查 Overlay 标题栏本身。
- 只在桌面 App 里生效：浏览器和手机 App 里没有窗口按钮，留白也不变。页面靠壳注入的 `__ORYN_HOST__.chrome`（`platform`、`controls` = `native-left` / `custom-left` / `custom-right` / `none`、`buttons`、`inset`、`radius`、`fullscreenLights`）判断，宿主协议版本（bridge）为 3；没有 `fullscreenLights` 的旧壳全屏时页面不画红绿灯。最大化、全屏、聚焦变化由壳经 `window` 事件推给页面。窗口操作只有一个宿主命令 `host_window`（`state` / `minimize` / `toggleMaximize` / `close` / `startDrag` / `toggleFullscreen`），连接页（`capabilities/launcher-desktop.json`，只在桌面平台）与远程页面都只多这一项权限，没有开放任何 `core:window:*`。
- 窗口状态插件不再保存「是否有装饰」：老版本存下的设置不会把系统标题栏带回来。

### 已知限制

- **Wayland**：全局快捷键依赖 X11 抓键，在纯 Wayland 会话里不可用（设置页会显示错误），其它功能不受影响。XWayland 下运行的 App 能否抓到键取决于合成器。快速提问小窗在纯 Wayland 下也不能自己定位置、不能置顶，入口是托盘菜单的「快速提问」与 `oryn-desktop --quick`。
- **Alt+Space 被占用**：GNOME 与 openbox 默认把 Alt+Space 用作窗口菜单，KDE Plasma 用来打开 KRunner；在这些桌面上快速提问的默认快捷键注册不上（设置页会显示原因），请在「设置 → 桌面应用」换一个组合。
- **GNOME 托盘**：GNOME 默认不显示托盘图标，需要装 AppIndicator 扩展。没有托盘时，可以用全局快捷键或再次启动 App 唤回窗口，也可以在设置里关掉「关闭窗口时隐藏到托盘」。
- Linux 上缺少 `libayatana-appindicator` 时托盘不可用。此时 App 本次运行按「关闭窗口即退出」处理，避免窗口藏起来后找不回来。
- 终端面板固定使用 xterm 的 DOM 渲染器（Linux 的 WebKitGTK 上 WebGL 渲染器不稳定）。

## 自动更新

App 启动进入 Web UI 后检查一次更新，之后每 6 小时检查一次；托盘「检查更新…」和设置页可以立即检查。发现新版本后在后台下载，下载完托盘和设置页出现「重启以更新到 v<版本>」。打开「下载后自动安装并重启」时，下载完成后直接安装并重启。

更新源是 GitHub Releases 上滚动发布的 `desktop-updater` 里的 `latest.json`。每个更新包都用 App 内置的公钥校验签名，校验失败就不安装。预发布版本（tag 带后缀，如 `v0.2.0-rc.1`）不进入更新通道。Linux 的更新包只提供 AppImage，用 deb / rpm 安装的请下载新包后用系统包管理器升级。

## 开发

```bash
cd web && bun install
bun run tauri dev          # 连接页走 Vite 开发服务器（5173），改动 Rust 后自动重编
```

开发态和正式包一样，要求服务器是 HTTPS。本机起一套 orynd 时，用 `dev/tlsproxy` 在它前面加 TLS：

```bash
go run ./dev/tlsproxy -init -dir .dev/tls                  # 生成本机 CA 与 localhost 证书（已有则复用）
sudo trust anchor --store .dev/tls/ca.crt                  # 让系统与 WebKitGTK 信任该 CA
# orynd.yaml：public_url: "https://localhost:7643"，portal_domain 留空
go run ./dev/tlsproxy -listen 127.0.0.1:7643 -target http://127.0.0.1:7600 -dir .dev/tls
```

`tlsproxy` 保留原始 `Host`，设置 `X-Forwarded-For` / `-Proto`，透传 WebSocket 且不缓冲。`-static <目录>` 会把该目录挂到 `/updates/`，用于本机测试自动更新。CA 一旦生成就不再改动，叶子证书临近过期时自动重签。

关于这个本机 CA：

- CA 带 Critical 的 X.509 名称约束，只能为 `localhost`、`127.0.0.0/8`、`::1` 签发有效证书。即使 `.dev/tls/ca.key` 泄露，也不能用它冒充其它域名。
- 它只供本机使用。`ca.key` 不得复制到别处，也不得提交（`.dev/` 已在 `.gitignore` 中）。
- 不用时撤销信任：`sudo trust anchor --remove .dev/tls/ca.crt`。跑完本机验收后建议立即撤销，下次需要时再 `--store`。
- 旧版 `tlsproxy` 生成的 CA 没有名称约束，现在会被拒绝，启动时报错。处理方法：先 `sudo trust anchor --remove .dev/tls/ca.crt`，再 `rm -r .dev/tls`，然后重新 `-init` 并 `--store`。

Rust 侧的检查（与 CI 的 `desktop` job 相同）：

```bash
cd web && bun run build:launcher           # generate_context! 在编译期需要 dist-launcher
cd src-tauri && cargo fmt --check && cargo clippy --locked -- -D warnings && cargo test --locked
```

设环境变量 `ORYN_DESKTOP_EVENT_LOG=<文件>` 后，App 把关键事件逐行写成 JSON（配对、会话、窗口、托盘、通知、深链接、快捷键、更新等）。日志不包含令牌、verifier 和一次性码，验收脚本就是靠它观察 App 的行为。`oryn-desktop --smoke` 用临时配置目录启动一遍，连接页成功调用 IPC 后以退出码 0 退出；CI 在三个平台上都跑这一步。

### App 图标

各端图标都由 `web/scripts/gen-icons.py` 从同一份字形（与界面里的 `BrandMark` 相同）生成，产物直接入库；改设计后在 `web/` 下重跑 `python3 scripts/gen-icons.py --preview /tmp/icons.png`（需要 `rsvg-convert` 与 Pillow），看一眼总览图再提交。默认图标只用黑白两色。

| 平台 | 文件 | 浅色 / 深色 |
|---|---|---|
| macOS 26+ | `icons/macos/AppIcon.icon`（Icon Composer 包），CI 用 `ci/macos-appicon.sh` 编进 `Contents/Resources/Assets.car`，`Info.plist` 的 `CFBundleIconName` 指向它 | 浅色、深色、着色随系统外观切换 |
| macOS 26 之前、`tauri dev` | `icons/icon.icns`（macOS 图标网格 + 投影） | 只有浅色 |
| Windows / Linux | `icons/icon.ico`、`icons/*.png`（浅色圆角方块） | 系统不支持按深浅切换应用图标 |

本地在 Mac 上打正式包时，先跑 `bash src-tauri/ci/macos-appicon.sh <目录>`，再用 `--config` 把 `bundle.macOS.files` 的 `Resources/Assets.car` 指到 `<目录>/Assets.car`（CI 的「签名配置」步骤就是这么做的）；不加也能打包，只是回退到 icns。CI 的「断言 App 图标（macOS）」检查包里的 `CFBundleIconName` 与 `Assets.car` 里有带深色外观的 AppIcon。

### 本机验收

```bash
sudo pacman -S --needed libayatana-appindicator dunst gnome-keyring patchelf
make web && make build                                     # bin/orynd bin/orbd bin/oryn bin/fakeomp
go run ./dev/tlsproxy -init -dir .dev/tls && sudo trust anchor --store .dev/tls/ca.crt
cd web && bun run tauri build --no-bundle                  # D1 会构建全部安装包
bun run accept:m6 [-- --only D2,D5]
bun run accept:m6 -- --only D17,D18                       # M52：分享出去的自绘菜单、分享进来（不等 orb，Oryn orb 里也能跑，先 unset 宿主的 ORYN_*）
M6_WM=openbox bun run accept:m6 -- --only D16             # 无系统标题栏：按钮、拖动、拉伸、关闭（需要窗口管理器与 ImageMagick 的 import 截图）
bun run accept:m6 -- --only D2,D19                        # 本机 Agent（需 make build 把本机平台的 orbd 嵌进 orynd；Oryn orb 里也能跑，先 unset 宿主的 ORYN_*）
sudo trust anchor --remove .dev/tls/ca.crt                 # 验收结束后撤销对本机 CA 的信任
```

`web/scripts/m6-accept.ts` 在 `dbus-run-session` 和 `xvfb-run` 里运行，所需的服务全部在临时目录里自建：orynd（7610）、tlsproxy（7643）、process 驱动的 provider、私有的 gnome-keyring 与 dunst、一个只记录参数的假 `xdg-open`。跑完自动清理，结果和日志保存在 `/tmp/oryn-m6-accept/<run>/`。D11 需要两次签名的 release 构建，耗时较长，构建目录是 `.dev/m6-d11-target`。D14 / D15 只读取 CI 的结果，需要先推送 tag（见下）并登录 `gh`。D16 必须带 `M6_WM=openbox`：先用一个未配对的 App 在连接页上检查没有窗口管理器的标题栏框（`_NET_FRAME_EXTENTS` 全 0）、点最大化 / 还原后窗口尺寸变化、双击拖动区切换最大化、拖动顶栏能移动窗口、在按钮上按下拖动不会移动窗口、拖右缘能拉宽、关闭按钮把窗口藏到托盘，再在已配对的主 App 首页点一次最大化 / 还原；截图在 `<结果目录>/D16-*.png`。D18 带文件路径冷启动主 App（事件 `share.received{source: open}` 早于 `web.ready`、随后 `share.delivered{shape: meta}`），运行中再带路径起第二个实例（同一进程收到、新分享取代旧的），再用键盘在选择页选工作线程（`share.import{pool: attachments}`、服务端多一条内容一致的未绑定附件、`share.ack`）；截图在 `<结果目录>/D18-*.png`。D19 以 `localAgent: true` 启动主 App（`HOME` 指向临时目录，orbd 出站代理改到 17811，agent 用 `bin/fakeomp`）：60 秒内 `localagent{state: running}`，缓存的 orbd 与 `GET /api/v1/runner-dist` 的 sha256 一致；本设备的 runner 在线且带 `any-dir`、`terminal`；在声明目录之外的绝对路径建 runner 线程，目录被建出、orbd 登记了该线程；退出 App 后 runner 离线、不留 orbd 与 agent 进程；再启动沿用同一台 runner。D20 必须带 `M6_WM=openbox`（脚本用去掉 Alt+Space 窗口菜单绑定的配置副本启动 openbox）：主页面握手后 `quick.ready`；`Alt+Space` 触发 `shortcut.fired{slot: quick}` 与 `quick.show{mode: bar}`，输入条宽 400、水平居中、底边离屏幕底 96px；再按收起；`oryn-desktop --quick` 唤起、Esc 收起；把配置里的 `quickShortcut` 改成 `Control+Alt+J` 重启后按新组合注册成功；截图在 `<结果目录>/D20-bar.png`。再加 `M6_COMPOSITOR=picom` 会在 openbox 之外起一个开了背景模糊的 picom，截图里的小窗就是 Linux 玻璃；不加时是实色加裁出来的圆角。

D1（全部安装包）和 D11（两次签名的更新包）用的都是**一次性**更新密钥：每次运行用 `tauri signer generate` 在临时目录里新生成一把，再用 `--config` 把 `plugins.updater.pubkey` 换成它的公钥，运行结束随临时目录一起删除。验收不读取、也不需要正式发版密钥。因此 D1 产出的安装包内置的是一次性公钥，只能用于验收，不能对外分发。

## 发版

服务端、orb 镜像、桌面与移动 App 共用一个版本号：一个 tag、一个 Release。服务端二进制与 GHCR 上的 orb 镜像每次都发；三平台安装包、Android APK / AAB 与 iOS TestFlight **只在客户端有改动时**才构建——App 只带连接页，界面来自所连服务器，只改服务端的版本不需要新客户端。

1. 修改 `web/src-tauri/Cargo.toml` 的 `version`。这是全产品版本号的唯一来源，`tauri.conf.json` 不写版本，服务端的版本号由 tag 注入。
2. 提交并推送到 `main`。
3. `git tag v<版本> && git push origin v<版本>`；预发布打 `v<版本>-rc.N`。`Cargo.toml` 的版本只写 `x.y.z`（rpm 不接受 `-`，msi 只接受纯数字预发布号），tag 去掉后缀后必须与它一致，否则工作流直接失败。要不管有没有改动都重建全部客户端，改打注解 tag 并在说明里写上 `[clients]`：`git tag -a v<版本> -m "… [clients]"`。反过来，紧急的服务端修复要跳过全部客户端时在说明里写 `[server-only]`（约 16 分钟发完，不必等客户端构建与模拟器检查）：客户端的基线不变，期间积累的客户端改动会在下一次正常发版时照常检测到并构建；但这次服务端若依赖新的壳或宿主桥接，就不能用它。两个标记不能同时出现。iOS 签名暂时走不通（例如描述文件没更新）时在说明里写 `[skip-ios]`，见下面「iOS 签名走不通时」。

`.github/workflows/release.yml` 依次执行：

- 校验 tag，并按平台判断客户端要不要重建：桌面端与移动端各自以**最近一个带该平台安装包的正式 Release**（不算预发布与只发了服务端的版本）为基线，比对基线到本次提交之间打进 App 的文件——`web/src-tauri/**`、连接页（`web/src/launcher/**`、`web/launcher.html` 与它引用的 `web/public/webview-check.js`）、连接页导入的宿主桥接（`web/src/lib/` 下的 `host.ts`、`host-chrome.ts`、`window-chrome.ts`、`device-corners.ts`、`pair-qr.ts`）、`web/vite.config.ts`、`web/package.json`、`web/bun.lock`，以及该平台的 `desktop.yml` / `mobile.yml`。`Cargo.toml` 与 `Cargo.lock` 按去掉应用自身版本号后的内容比较：第 1 步的改版本号不算改动。有改动、还没有这样的基线，或 tag 说明里带 `[clients]` 时构建，否则跳过；tag 说明里带 `[server-only]` 时一律跳过。判断结果与改动的文件写在运行摘要里。连接页导入的文案、通用 UI 组件与样式只影响它的外观，不在清单里；只改它们时要客户端跟上就打 `[clients]`。连接页新增与壳交互的模块时，把它加进 `release.yml` 的清单。
- 创建草稿 Release（标题 `Oryn <版本>`）。
- 并行：
  - `server`：在 Linux 上构建 Web UI 并交叉编译（静态链接），上传 `oryn-server_<版本>_linux-{x64,arm64}.tar.gz`（`orynd`、`orbd`、`oryn`、`decision-rerank`、`oryn-push-gateway`，以及按 `core/source.json` 校验过的 `omp`）、`orbd_<版本>_darwin-arm64.tar.gz`（macOS Runner）、`orbd_<版本>_windows-x64.tar.gz`（Windows Runner）与 `oryn-server_<版本>_SHA256SUMS`。二进制的版本号就是 tag（`orynd --version` 输出 `v<版本>`）。上传前用临时数据目录启动 linux-x64 的 `orynd`，确认 `/healthz` 的版本、首页与入口脚本来自内嵌的 Web UI（没嵌入前端时 orynd 也能编译，但只返回占位页），并核对包里 `omp` 的 sha256。
  - 调用 `orb-image.yml`：amd64 与 arm64 各在原生 runner 上构建 orb 镜像并跑离线冒烟（确认没有内置微软官方 VS Code），推送后合成多架构的 `ghcr.io/<owner>/oryn-orb:<版本>` 与 `:<版本>-<UTC 日期>`。这个工作流每周还会重建最近一个已发布 Release 的镜像（软件包升级到当天最新，Oryn 组件仍是该 Release 的版本），覆盖 `:<版本>`、另加新的日期标签；Docker Provider 按 `docker.pull_interval` 自动拉取。也可在 Actions 里手动指定 tag 重建。
  - 需要时调用 `desktop.yml`：分别构建 Linux x64（Ubuntu 22.04）、Windows x64、macOS arm64、macOS x64（独立架构，不打 universal），原生架构跑 `--smoke`，把安装包上传到 Release。
  - 需要时调用 `mobile.yml`：见 [mobile.md](mobile.md)「发版」。
- 服务端与 orb 镜像必须成功；客户端只有「本次没选中」才允许跳过，选中了就必须成功。满足后发布 Release，否则 Release 停在草稿，修好后在 Actions 里「Re-run failed jobs」续跑。
- 构建了桌面端时生成 `latest.json`（`web/scripts/updater-manifest.ts`）；不是预发布时再用它覆盖 `desktop-updater`，已安装的 App 随后会收到更新。没构建桌面端时不动更新通道。
- 跳过了哪个客户端，就在 Release 说明末尾的「客户端」一节写明沿用哪个版本的安装包。

### iOS 签名走不通时

描述文件（secret `IOS_MOBILE_PROVISION`）缺少 App 声明的能力时，`ios-release` 失败，整个 Release 停在草稿。tag 说明打完就改不了，所以按时机选：

1. **打 tag 之前就知道描述文件没确认**：在注解 tag 的说明里写 `[skip-ios]`。只跳过 `ios-release`（签名打包）与 `ios-testflight`（上传）；`ios-build` 与五项 `ios-sim` 照跑，失败照样不发布。Release 说明写明这一版没有 iOS 包，并附一个标记文件 `Oryn_<版本>_no-ios.txt`：下一次发版据此把客户端文件分别与 iOS、Android 最近发出的版本比较，任一有改动就构建移动端，不会因为这一版带了 APK 就以为 iOS 也发过。不要删它。这几个标记按原文匹配：说明里只要出现就生效，哪怕是「新增 `[skip-ios]` 开关」这样的介绍；大小写写错则不生效。不想跳过就不要在 tag 说明里写这几个字。
2. **正常打了 tag，签名才失败，而描述文件能更新**：更新 secret 后在这次运行里点「Re-run failed jobs」。只重跑失败的作业和它后面的作业，已成功的服务端、桌面端、Android 与 orb 镜像不重新构建。不要点「Re-run all jobs」，那会重新构建并覆盖草稿里的产物，校验值随之改变。最迟在首次运行后 30 天内重跑。
3. **描述文件更新不了**：不动旧 tag，改 `Cargo.toml` 发下一个补丁版本，说明里带 `[skip-ios]`。上一版的草稿 Release 不要发布，标题改成「未发布，由 <新版本> 取代」或直接删除（只删 Release，保留 tag）。GHCR 上的 `oryn-orb:<旧版本>` 已经推送，见下。

**给已发布的版本补发 iOS**：描述文件更新后运行 `gh workflow run mobile.yml --ref v<版本> -f ios_release=true`（或在 Actions 里手动运行 `mobile`，ref 选该 tag、勾选 `ios_release`）。它用该 tag 的源码重跑模拟器检查、签名并上传 TestFlight，对 Release 没有写权限，已发布的产物和校验值不变。该 tag 必须已包含这个入口（0.4.0 起）。只给正式版补发，不要给预发布补发：`v0.4.0-rc.1` 与 `v0.4.0` 在 TestFlight 里是同一个版本，补发用的构建号比正式发版的大，之后正式版会因为构建号变小而上传失败。上传成功后手动改 Release 说明里的 iOS 一行，再删掉标记文件：`gh release delete-asset v<版本> Oryn_<版本>_no-ios.txt`；忘了删只会让下一版多构建一次移动端。

**没发布成功的版本，镜像标签仍在**：orb 镜像在 `publish` 之前就推送，Release 停在草稿时 `oryn-orb:<版本>` 和 `:<版本>-<UTC 日期>` 已经可以拉取。仓库不推 `latest`，provider 只拉取自己配置里写明的标签，每周重建只认已发布的 Release，所以已有的部署不会自动用上它，它也不会再更新。只有人手工把 `docker.image` 改成这个版本才会用到，那时控制面与镜像版本不一致。部署前以「Release 已发布」为准，不要以「镜像拉得到」为准。确定作废时在仓库的 Packages → `oryn-orb` 里删掉这个版本的标签。

只想先拿到某个提交的 orb 镜像（例如服务端修复要先在部署上验证）时不必发版：在 Actions 里手动运行 `orb-image`，`ref` 填提交 SHA 或分支，产出 `ghcr.io/<owner>/oryn-orb:sha-<提交前 12 位>`。它不建 Release、不加日期标签，也不进每周重建；服务端二进制仍要从源码构建（[deploy.md](deploy.md)）。

GHCR 上第一次出现 `oryn-orb` 包时它是私有的，部署方匿名 `docker pull` 会被拒绝：在仓库主页右侧 Packages → `oryn-orb` → Package settings → Change visibility 改为 Public，只需做一次。

PR 改到桌面端会打进 App 的文件（Tauri 壳与连接页、它们的构建依赖与配置，以及 `desktop.yml` 本身；只属于 Android / iOS 的原生文件除外，判断见 `.github/scripts/ci-scope.sh`）时，会跑一遍三平台构建和冒烟。构建产物作为 workflow artifacts 上传，不发布。

### 工作流的安全约束

- 构建分成两个 job，共用同一份步骤（YAML 锚点）：`build` 处理 PR、分支和手动触发，令牌只读，不签名；`build-release` 只在 `release.yml` 调用时（推送 `v*` tag）运行，才有 `contents: write` 和签名 secrets（调用方以 `secrets: inherit` 传入）。所有 PR 都拿不到签名 secrets，同仓库分支发起的也一样。
- 签名 secrets 不写进 `$GITHUB_ENV`，也不放在 job 级 `env`。它们只出现在 `tauri-action` 那一步的 `env` 里，而且只取「签名配置」步骤判定要用的那一组，其余为空。由一个包装脚本把非空的值以 tauri 认识的变量名交给 `tauri build`。App Store Connect 的 `.p8` 只在构建期间写进临时目录，构建结束即删除。
- 第三方 action 一律钉到完整的提交 SHA，行尾注释写对应版本；所有 checkout 都设 `persist-credentials: false`；每个 job 单独声明最小的 `permissions`。升级某个 action 时，先用 `gh api repos/<owner>/<repo>/commits/<tag> -q .sha` 查出新 SHA，再一并更新注释，然后跑 `actionlint`。

### Secrets（仓库 Settings → Secrets and variables → Actions）

| 名称 | 内容 | 没有时 |
|---|---|---|
| `TAURI_SIGNING_PRIVATE_KEY`、`TAURI_SIGNING_PRIVATE_KEY_PASSWORD` | 更新签名私钥（`bun run tauri signer generate`）及其口令；公钥在 `tauri.conf.json` 的 `plugins.updater.pubkey` | 不产出 `.sig` 与 `latest.json`，已安装的 App 收不到这一版的更新 |
| `APPLE_CERTIFICATE` | 「Developer ID Application」证书导出的 `.p12`，base64 单行 | macOS 包为 ad-hoc 签名 |
| `APPLE_CERTIFICATE_PASSWORD` | 导出 `.p12` 时设的口令 | 同上 |
| `APPLE_SIGNING_IDENTITY` | `Developer ID Application: <名称> (<TEAMID>)` | 同上 |
| `APPLE_API_ISSUER`、`APPLE_API_KEY`、`APPLE_API_KEY_P8` | App Store Connect API 密钥的 Issuer ID、Key ID、`.p8` 文件内容（推荐） | 若也没有下面一组：已签名但未公证 |
| `APPLE_ID`、`APPLE_PASSWORD`、`APPLE_TEAM_ID` | Apple ID、App 专用密码、Team ID（公证的另一种凭据，两组配一组即可） | 同上 |

每个构建 job 的 Step Summary 都会写明本次的签名状态：「已签名并公证」「已签名未公证」或「未签名（ad-hoc）」，以及更新包签名的有无。PR 运行一律显示「更新包签名 无」并走未签名路径，所以这条降级路径在每个 PR 上都有覆盖。

### 更新签名私钥的保管

更新签名私钥是自动更新通道唯一的完整性保障：谁拿到它，再加上 Release 的写权限，就能给所有已安装的 App 推送会被接受的更新。

- 私钥和口令**只放在两处**：离线备份（如密码管理器或加密的离线介质），以及上面的 CI secret。不要放进工作区（包括被 `.gitignore` 忽略的 `.dev/`），也不要把口令和私钥放在一起。
- 本机验收不需要私钥，D1 / D11 每次运行都用一次性密钥，见「本机验收」。
- 私钥一旦丢失，已安装的 App 就再也收不到更新，只能让用户手动重装带新公钥的版本。所以离线备份必不可少。
- 怀疑私钥泄露时（例如曾经放在工作区里），应生成新密钥对，更新 `tauri.conf.json` 的 `pubkey` 和 CI secret，并发一个新版本。还没有对外发布安装量时轮换最省事。
