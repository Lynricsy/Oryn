# Web 前端开发守则

M3.5 重设计之后的长期约定，目的是防止后续开发让设计变差。设计的来龙去脉与评审记录见 [`ui-redesign.md`](ui-redesign.md)；本文只写「以后改界面时必须守住什么、怎么验证」。

## 1. 视觉基线

- **D 稿是锁定基线**：`.dev/design/explore/d.html`（本地文件，不入库）与截图 `shots/d-light.png`。工具调用卡、输入坞、左栏的结构和细节以它为准；右栏「信息」标签改以 B2 稿为准（一层底色，见「材质分层」）。
- 独立评审的意见与 D 稿冲突时，**先问主人，不要直接改**。第 1 轮曾按评审意见把工具卡降成灰度行、去掉右栏描边和着色曲线，结果整体变粗糙，后来又恢复了。
- 北极星：对话是摊在桌面上的一份工作记录。结论留在纸面上，过程退到页边，需要你处理的东西才有颜色。新界面先拿这句话检查一遍。

## 2. 不可回退的设计要点

### 颜色

- 组件里**不写颜色字面量**。颜色只来自 `web/src/index.css` 的令牌。只有两个例外：外观设置的 6 个色块和 favicon。
- 主按钮用墨色（`variant="primary"`）。**强调色只给「需要你」的东西**：未读点、`awaiting_input`、发送、提交回答、批准计划、焦点环、链接、选中滑块。不要用强调色做装饰或分类。
- **设置页有两处例外**（主人 2026-12-25 选定的「乙」版）：六个分组各用一个颜色的图标块（`HueTile`，只在目录和页头，取现成的 `--info` / `--violet` / `--teal` / `--viz-5` / `--good` / `--text-muted`，旁边总有文字）；页内开关打开时用主题色（`.settings-body` 里的 `--switch-on`，自动化页的卡片同样）。行首图标仍是中性灰，别处不跟。
- 绿、黄、红只表示成功、警告、错误。强调色的色相（默认 205）避开了这三条色带，新增预设也要避开。
- 彩色文字用 `text-accent` / `text-ok` / `text-warn` / `text-err` / `text-frost`：文字工具类取的是混过正文色的 `--*-ink`（`index.css` 的 `--text-color-*`），落在纸面、桌面底色和同色淡底上都 ≥ 4.5:1；底色、描边、圆点仍是原色。CSS 里写文字颜色时直接用 `--*-ink`。
- 开关、复选框、单选框没选中时的边界用 `--control-line`，焦点环用 `--ring`，两者都 ≥ 3:1。改这些颜色后跑 `src/styles/tokens.contrast.test.ts`（6 个主题色 × 明暗）。
- 不用 `opacity-*` 把要读的文字压淡，改用 `text-muted` 或 `text-faint`。
- 小字最淡用到 `--text-faint`，它的对比度已满足 4.5:1。`--text-ghost` 只能用在装饰和禁用态，不能用在要读的文字上。
- 新增颜色时，明暗两套主题、6 个主题色预设都要截图看一遍。

### 材质分层

| 层 | 用在 | 类名 |
|---|---|---|
| L0 桌面 | 根背景、壁纸 | `.shell-wash` |
| L1 纸面 | 对话区、右面板、首页、设置主容器 | `.sheet` |
| L2 玻璃 | 页头、输入坞、菜单、弹层、命令菜单、toast、折叠屏双段时的侧栏抽屉 | `.glass` / `.glass-dock` |
| 内嵌井 | 代码块、输入框、终端、量表轨道 | `bg-inset` |

- 玻璃的模糊**写在 `::before` 上**，不写在宿主元素上。否则宿主会变成 backdrop root 和 fixed 后代的包含块，嵌套在里面的菜单就模糊不出来。
- **全屏看图与编辑图片同一套外观**：灯箱（`ImageLightbox`）与图片编辑器（`ImageAnnotator`）共用 `ui/lightbox-chrome.tsx` 的深色毛玻璃、图标按钮和模态行为。两者始终是深色舞台，不随主题变；编辑器的工具与说明占自己的位置，适应窗口时不盖住图片。
- **下拉、菜单、弹层一律用 `ui/Floating.tsx`**（`Menu`、`Popover` 已基于它），不手写 `absolute`/`fixed` + z-index。它用 Popover API 进入顶层，不会被对话框或任何 `overflow` 容器裁切，也不会被后面层叠上下文里的开关、输入框压住；按锚点定位，放不下时自动翻面，并夹在视口内。
- **侧栏行的悬停说明用悬停卡片**（`layout/hover-card/`）：行上展开 `hoverCard(种类, id)`，不写原生 `title`；停留 450ms 才出，卡片只读、不放操作。新增一种侧栏条目时在 `cards.tsx` 里补它的卡片。
- **玻璃外壳不能是滚动容器**：`::before` 里的模糊底会随内容一起滚走，下面的文字直接透出来。滚动要放在内层（Floating 默认就这样包）。
- **玻璃浮层进入时只做位移，不做淡入**：在 opacity<1 的那段时间里，元素本身就是 backdrop root，模糊会失效，读起来就是「透明度时有时无」。同理，玻璃的祖先也不要在进入时淡入。
- **确认一律用 `confirmAction`（`lib/confirm.ts`），不用 `window.confirm`**：原生框样式不受控、审计截不到。标题是带对象名的问句（「删除项目 oryn？」），后果写进说明（会连带删掉什么、什么不受影响），按钮用具体动作词（删除 / 归档 / 切换），不可逆的传 `danger`。从菜单里打开时不用管焦点：共享 `Menu` 选中后已把焦点还给触发钮，确认框关闭后焦点回到那里。
- **页内跳转只滚最近的滚动区，不用 `scrollIntoView`**：它会连带滚动所有可滚祖先（含文档和 `overflow:hidden` 的外壳），把页头、侧栏一起拉走。对目标滚动区算好偏移再 `scrollTo`。
- **文档本身不滚动**：`index.css` 给根 `overflow: hidden`、body `position: relative; overflow: clip`，文档可滚动范围恒为 0；页面要滚就放进自己的滚动容器（认证卡片 `AuthCard` 的外层就是）。不要靠文档滚动兜底放不下的内容，下沉侧栏的根横滚模式（`:root[data-sink-native]`）是唯一例外，只放开横轴。软键盘把页面推上去时由 `lib/viewport.ts` 的 `settleViewport` 拉回，输入区按 `--kb-inset`（`pb-keyboard`）自己让位。
- **吸顶条放在带内边距的滚动区里时，`top` 取负的内边距**：sticky 按内边距内缘停靠，`top-0` 会在上方留一道缝透出滚过的内容。吸顶条底色不透明，并把自己的高度写进滚动区的 `scroll-padding-top`，跳转和 Tab 聚焦都停在它下方（参考记忆页目录 `MemoryPage.tsx`）。
- **对话纸面保持 `overflow-visible`，裁剪只放在转录层**。Chromium 下，如果祖先同时有「圆角 + overflow 裁剪」，后代 `backdrop-filter` 上的 `mask-image` 会失效，页头玻璃就会多出一截空带、底边被硬切。
- 输入坞只用一个滤镜令牌 `--dock-filter`，不要另写一套参数。
- **分段滚动条**（`components/transcript/TurnRail.tsx`）：只换画法，不接管滚动。它自己不接指针，按下与悬停由转录容器按坐标认；段的长度按文字量定，不跟着边滚边测的实际高度变。平时 4px 细段、靠近时 8px，热区 18px。
- **输入坞完全独立悬浮**：托盘外面不加渐隐、主题色晕或净空带，周围的内容不受影响。「回到底部」按钮是悬在托盘上方 8px 的小圆钮，往上翻时盖在内容上，这是主人选定的取舍。
- **输入托盘获得焦点时不加描边**：托盘上移 2px、投影加深一档，托盘内底部亮起一抹白色径向光，贴底边一层白色柔光（不是 1px 细线），外加一团贴身的白色光晕（`index.css` 的 `.glass-dock:has(textarea:focus)`，深色主题收着用）。不用主题色（主题色只给「需要你」的东西），光也不往周围正文铺。
- 托盘文字离边 20px，工具行 12px（30px 图标钮中心落在约 27px），错误行与页脚也是 20px。32px 大圆角下更小的内边距会让文字贴着弧线。
- 左栏玻璃外缘只有 1px 中性描边（`--sb-rim`），**不加渐变镜面边**：左上角的亮边会读成一圈细白边。
- 对话框面板用不透明的 `--panel`。减少透明（`<html data-transparency="reduce">`，由「设置 → 外观 → 透明效果」或系统决定）时，以及浏览器不支持 `backdrop-filter` 时，玻璃会回退为不透明，新的玻璃组件也要走这条回退。
- **右栏「信息」标签只有一层底色**（UI 调研里「卡片叠卡片」的反馈，主人选定 B2 稿）：纸面是 `bg-panel`；orb、CPU / 内存、上下文是无描边的 `bg-raised` 色块，块里不再套底色、描边或胶囊；待办、子 agent 分组和入口行（服务、环境、浏览器 Profile、能力、SSH 主机、报告）直接铺在纸面上，不用分割线、不加阴影，状态写成行右侧的淡底标签（`info-parts.tsx` 的 `InfoTag`，一行最多两个）。故障只用红点、红字、标签和 orb 徽记表圈的红色缺角表达，不把整块染红。

### 形状与尺寸

- 圆角只用令牌：`rounded`(4) / `xs`(6) / `sm`(9) / `md`(12) / `lg`(18) / `xl`(32) / `2xl`(36)。各档用途见 `ui-redesign.md` 的「令牌用途」。不要写 `rounded-[Npx]`。目前只有两处例外，它们不是表面，而是线条或微型色块：侧栏 fork 树引导线的拐角 `rounded-bl-[6px]`，以及上下文图例里 7px 色块的 `rounded-[2px]`。
- 圆角的同心规则：外层圆角里再套一层表面时，内层半径 ≈ 外层半径 − 两层之间的间距。实例：
  - 对话框 32 − 内边距 20 → 输入框 12；
  - 菜单 18 − 4 → 菜单项 12；
  - 输入坞托盘里第一节带色调底时，取 `calc(var(--r-xl) - 1px)`；
  - 右栏色块取 18（`rounded-lg`），这是全站卡片统一的值，因为色块不贴着外角；纸面上的行与待办取 12（`rounded-md`）。

### 超椭圆角形（主人选定的「h」）

- 主人在 6 个 demo（圆角 / squircle / 超椭圆 × 两档半径）里选了「h」：**全站带圆角的表面一律用 `corner-shape: superellipse(1.6)`**。这条规则写在 `index.css` 的 `@layer base` 里，作用于 `*, ::before, ::after`，新组件自动就是超椭圆，**不要在组件里覆盖或关掉**。
- 同样的半径下，超椭圆看起来更收，所以半径令牌整体比普通圆角**大了一档**（纸面是 32，不是 24）。不要因为「看着太圆」就把令牌改小，那是按普通圆角的直觉判断的。
- **正圆和胶囊必须保持 `round`**，否则会变成圆角方块：
  - Tailwind 的 `rounded-full`（包括 `after:rounded-full` 这类变体，以及玻璃 `::before` 继承来的胶囊圆角）由全局选择器 `[class*="rounded-full"]` 自动处理；
  - CSS 里用 `border-radius: 50%` 写的圆，要在**自己的规则里**声明 `corner-shape: round`（例如 `tool-render.css` 的 `.tv-spin`）；
  - OrbBead、Ring 是 SVG，不受这条规则影响。
- 新增圆形元素（头像、状态点、转圈、小圆钮）时，在 Chromium 下截图确认它是正圆。
- 浏览器支持：Chromium 139+、Safari 27.3+ 原生支持。不认 `corner-shape` 的引擎（Firefox、WebKitGTK 桌面 App、Safari / WKWebView 27.3 以前，即当前的 macOS 桌面 App）由 `lib/squircle.ts` 在挂载前做特性检测（`CSS.supports('corner-shape', 'superellipse(1.6)')`），只在不支持时动态加载 `lib/squircle-fallback.ts`（独立分块，原生路径不下载；系统 WebKit 升到 27.3 后 macOS 桌面 App 自然走原生）。降级只画**包络圆**，不逐元素剪出超椭圆：
  - 样式表里所有 `border-*-radius` 被改写成「原值 × `var(--sq-s, 1)`」。`--sq-s` 由引擎注册成不继承的自定义属性，初始值就是包络圆系数（≈0.698，即 `squircle-geometry.ts` 的 `ROUND_SCALE`），`index.css` 角形段落把正圆与胶囊设为 1。原生圆角因此缩成恰好包住超椭圆、在 45° 对角线上与它相切的圆，背景、边框、投影、焦点环、玻璃模糊照常绘制和过渡，都跟着同一个圆走。
  - 为什么只用包络圆：它与 superellipse(1.6) 的最大法向偏差是 1.42% 半径（r = 36px 时 0.51px，r = 18px 时 0.26px），肉眼分不出。以前在此之上还用 `clip-path` 剪掉圆与超椭圆之间的薄片、用 SVG `border-image` 画超椭圆边框，只换来亚像素精度，却有两个实机问题：`clip-path` 只剪得到盒内，`box-shadow` 仍按包络圆画在盒外，薄片处漏出投影，看起来是「超椭圆下面还垫着一层普通圆角」；逐元素跟踪（ResizeObserver / MutationObserver / 共享规则属性切换）让侧栏与面板开合动画每帧的样式 + 布局耗时约翻 5 倍。现在带投影的盒子只有一层圆角，动画期间引擎什么都不做。
  - 接受的差别：相邻半径之和超过边长时（CSS 等比缩小规则），浏览器按缩放后的包络圆半径等比缩小，近胶囊的形状比原生超椭圆略圆；行内样式（`style` 属性、React `style`、Web Animations 关键帧）里的半径不改写，停在原值的普通圆角（略圆于超椭圆）。目前行内半径只有 `DockPill` 变形动画的端点与头像裁剪框的百分比半径，两者都由计算值换算而来（已经乘过 `--sq-s`），本来就是包络圆，无需处理。
  - 重扫时机只有样式表可能变化的时候：`<head>` 子树变动（`<style>` 增删与改文本，即 Vite 热更新、CodeMirror 主题）、`<link>` 加载完成（懒加载的 CSS 分块）、`<body>` 直接子节点里新增的 `<style>` / `<link>`；按顶层规则数跳过没变过的表。不读布局、不碰元素。
- **新元素不需要做任何事**：新组件、新样式表、悬停 / 聚焦 / 主题切换 / 半径过渡都由浏览器在包络圆上照常处理。需要遵守的只有：
  - 半径必须写在样式表的 `border-radius` 系列属性里（不要用 SVG 遮罩、`mask`、`clip-path` 模拟圆角，也不要把固定半径写进行内样式）；圆形用 `rounded-full` 或 `50%`；
  - 动态插入的样式放进 `<head>`（各库默认如此）；深埋在 `<body>` 里的 `<style>` 要等下次重扫才会被改写；
  - 不要手写 `--sq-s`。
  - 改动角形规则后用 `/tmp` 下的对比场景在 Chromium 原生 / 降级下截图对比。降级的模拟方式：让 `CSS.supports` 对 corner-shape 返回 false，并把产物 CSS 里的 `corner-shape` 声明删掉（与真实的不支持引擎一样，解析时丢弃）。

### 字号

- 最小字号是 `text-2xs`（11px）。**不写 `text-[10px]` / `text-[11px]`，也不写 11.5、12.5、13.5 这类半档**。界面正文用 `text-xs`/`text-sm`，转录正文在 `.md` 里单独设为 14.5px/1.7。
- 非 Tailwind 的 CSS/JS 只引用原始变量 `--r-*`、`--sans`、`--mono`、`--sh-*`、`--ease`。

### 按钮与表单控件

- 按钮、输入框、下拉同高 32px、圆角 12（`rounded-md`），紧凑款都是 28px；图标按钮圆角 9。
- **点了之后要等的按钮给 `busy`**，不自己放 `Spinner`，也不写 `disabled={saving}`：转圈占图标位或盖在文字上，宽度不变，焦点不丢。`busy` 只给「正在进行的就是这个按钮的事」；几个按钮、一列行或一页字段共用一个「进行中」标记时用 `pending`，只有被点的那个转圈，其余变灰。`disabled` 只留给「现在不能点」。
- 不能点的原因不明显时给 `disabledReason`：悬停、聚焦、点按都会显示。
- 触屏点击区由公共按钮、开关、复选框自带（`index.css` 的 `.tap`，上下撑到 40px，左右各多 4px、图标按钮 2px），外观不变。手写的小按钮加上 `tap` 类；几个小图标按钮挨着放时，触屏间距至少 8px。
- 字段说明（`FormField` 的 `aside`）放不下时换到标题下一行写全，不截断。
- 字段填错的原因传给 `Field` / `FormField` 的 `error`：显示在控件正下方，`FormField` 同时让控件变红边。不要写在表单末尾，也不要只把保存按钮置灰。
- 输入框缺省占满一行；只填几位数字的给 `w-20` / `w-24`，不用再加 `!`。
- 方向键共用 `lib/roving.ts`：`Menu`、`Popover` + `Option` 已自带；标签页与点了就生效的单选组在容器上写 `onKeyDown={focusKeys}`（只移焦点，回车才切换）；只改外观或表单草稿的单选组写 `rovingKeys`（移到哪选到哪）。
- 菜单与弹层的选中勾用正文色粗体，不用强调色；危险项的图标跟文字同为红色。
- 设置页每一页的大标题、说明与标签由 `SettingsHead` 统一画，页面组件只写分组；整页铺灰一档的底（`.settings-body`），分组卡片带投影浮在上面，每行保留图标方块。
- 设置里的分组面板用 `GroupList` / `GroupPanel`，单句空状态用 `EmptyPanel`，不要手写 `glass rounded-[22px]`。

### 信息与文案

- **转录按 omp 的信息量全量展示**，不折叠成 `› N tool calls`。工具卡要保持「图标方块 + 圆角卡行」的形态。
- 工具卡展开后显示**完整参数**，不重复头部已经写过的内容。窄屏可以省略，但展开后必须能看到全文（路径、命令、PR 编号）。
- 工具卡**头部显示意图**（调用的 `i`），收起、展开都一样，展开体里不再另写一行意图；没有意图才显示参数摘要（`Summary`）。所以必须一直看得见的状态（等待输入、截断、退出码、目标状态）放进渲染器的 `Meta` 读数，不只写在 `Summary` 里；完整参数由输入段给出。
- 展开体分成输入、输出两段（`ToolRenderer.Input` / `Result`），**不写「输入」「输出」标题**，只靠底色与分隔线区分：输入留在纸面上，输出是下方一层内嵌井。输入段只放模型给的参数，输出段放结果、diff、图片、错误与运行中的进度。某段渲染为空时整段隐藏，不写占位文字。
- **当前一批工具调用默认展开**：线程工作中时，最后一条带工具调用的助手消息里的调用（并行调用同属一批）展开；模型开始下一批调用、或回合结束（等待用户输入）时自动收起（`components/transcript/active-tools.ts`）。用户手动开合过的卡片以用户为准。
- **回合结束后不收起的内容**（`turn-fold.ts`）：每段说完的答复（后台任务结束会在同一回合里再唤醒 agent，所以可能有几段）、生成的图片与录屏（卡片保持展开）、视图与还没作答的提问表单。过程里的截图和读到的图在折叠行下排一行小图。
- **一轮一张改动卡**（`turn-tail.ts`、`TurnChangesCard`）：挂在最后一段答复与脚注之间，agent 又动起来时留在原处，再次停下才移走。折叠行讲过程，卡讲结果，停下后折叠行不再显示改动芯片。图标、文件名、增减各成一列，行与行相接、整行可点；桌面行高 32px，窄处 36px。底部说明最多一句，解释放悬停提示。
- **自动重试**（`retry-errors.ts`）：恢复了的失败不用红色，连续几次并成一行淡色说明，点开看原文；没恢复的连续失败只留最后一条。
- **对话正文里的尖括号是文字**（`lib/markdown/literal-tags.ts`）：`<T>`、`<div>` 按字面显示，只认 `kbd` / `mark` / `sub` / `sup` / `br`。本来就带 HTML 的正文（GitHub 评论、网页、README）给 `Markdown` 传 `html` 或 `document`，解析后照常清洗。图片一律直接显示（`ChatImage`，不带来源地址，加载失败时写明）。
- **失败的输出先给结尾**：`Output` 在 `error` 时收起态显示开头 3 行与最后几行；展开后限高、在内部滚动，收起按钮留在视口里。
- 代码形态的内容一律带高亮语言：文件内容按路径（`languageFromPath`），diff 用 `DiffBlock` 并给 `lang`（git patch 按 `+++ b/<path>` 逐文件取），命令用 `CommandLine`（bash），grep / ast_grep 结果用 `SearchOutput`（按文件头逐文件取语言），JSON 用 `json`。高亮先整段做再截取折叠预览，跨行注释、字符串不会断色。
- bash 卡片的输入段默认显示 omp 的 **Pseudo 视图**（Python 风格、带执行状态与变量值），可切回原始命令。数据是 omp 原生 `ShellVisualization` 渲染的 `details.orynPseudo`：运行中由 Oryn Core 在转发 `tool_execution_update` 时补上（随执行轨迹每次变化更新，正在执行的行行首标 `›`、其余行弱化），最终结果由 orb 扩展（`oryn-orb.ts`）在 `tool_result` 里写入。Runner（用户自己的 omp）只有最终结果有；旧会话或 omp 关了 `display.shellVisualization` 时只有原始命令。
- 模型名一律通过 `lib/model-brand.ts` 的 `shortModelName` / `modelBrand` 显示为短名，全名放进 `title`。同一个模型全站只有一种写法：头像 → 品牌 logo → 淡色短名。例外是统计页：表格与图例写完整的模型名（几家都有「5」，只剩数字分不清），窄屏图例才缩短。
- 成本只显示 `$0.24`，不再加美元图标。
- 上下文分类与 omp 的实际行为对齐（`lib/context-segments.ts`）。钉定的内核版本见 `core/source.json`（当前 omp 18.19.0）。改分类前先看对应版本的源码。
- **加载、失败、空白各只有一种写法**（`ui/QueryState.tsx`）：首次加载用 `Skeleton` 按内容的大致形状占位，不放一个孤零零的 `Spinner`；读取失败用 `LoadError query={q}`（原因 + 重试，已有内容时改说「没能刷新」并留着内容）；空白用 `EmptyState`（整页、整栏）、`EmptyPanel`（设置分组）或 `EmptyLine`（弹窗小节、菜单、侧栏），只在确实读到空结果时出现，读取失败时不能说「还没有」。一个查询对应一块内容时用 `QueryState` 一次处理完。操作失败用 `ErrorText`。
- 错误文案由 `explainError` 给出：有专门文案的错误码写进 `FRIENDLY_CODES`，其余按断网、超时、服务器忙等归类，原始报错收在「详细信息」里。服务端没归类的内部错误走 `fault.Public`，原文只进日志。
- 失败提示要说清楚「哪一步、为什么、下一步怎么做」。setup/resume 失败统一走 `lib/setup-diagnosis.ts`：原因加建议各一句，orbd 原文留在日志对话框里备查。不要直接把原始错误串扔给用户。
- 新增一类东西的按钮只用两种说法：Oryn 里造出来的叫「新建」（Bot、令牌、技能、定时、节点），把已有的接进来叫「添加」（密钥、SSH 主机、代理、Passkey）。
- 模型来源叫「供应商」，跑 orb 的机器叫「节点」，界面上不单写「Provider」；接口、CLI 与配置文件仍是 `provider`。
- 提示语里指路写「设置 → 页名」，页名与设置目录一致（`lib/settings-index.test.ts` 会查）。
- 常驻的黄色警告只给需要现在处理的事；没做改动时的说明用灰色小字。
- 数字框里不用 0 代表「不限」「默认」：默认值直接显示出来，「不限」一类做成下拉里的一项。
- 所有新增文案都要**同时**写进 `zh-CN.json` 和 `en.json`。
- **模型选择器只选模型**。思考级别通过点输入坞里的级别圆圈弹出菜单来调，菜单每项左侧画该级别的圆圈（`ThinkingMenu`）；速度通过点页脚的速度读数弹出菜单来调（`SpeedControl`），也可以用 `/fast [on|ultra|off]`、`/slow`、`/thinking <级别>`。首页的模型胶囊同样如此：圆圈是独立按钮，宽屏叠在胶囊右端，窄屏是右下角角标。
- **档位菜单按模型能力列出，不写死**：思考级别取 omp 的 `availableThinkingLevels`（另加 auto）；速度只列 `fastModeSupported` / `ultrafastSupported` / `slowModeSupported` 为真的档位（`lib/speed-tier.ts`）。只剩一档时不做成按钮。每个档位有自己的图标：标准 gauge、快速 fastForward、极速 rocket、慢速 hourglass。首页还没有会话，思考级别取 `state/model-caps.ts` 的缓存（每次收到会话状态时按 `provider/id` 记下）；没见过的模型（包括 role 默认模型）只给「默认」并写明能力未知，不假装全部级别都可用；模型不推理时不显示圆圈；换模型时，新模型不支持的已选级别退回「默认」。

### 用词

中文界面里同一个东西只有一种写法：

|写|不写|说明|
|---|---|---|
|orb|Orb、orbs|普通名词，和 agent 一样小写|
|Box|box、BOX|页面名用 Boxes|
|Artifact|artifact、产物|页面名用 Artifacts；`delete_artifact` 等工具名照原样|
|节点|Provider、供应节点|跑 orb 的机器；模型那边的叫「供应商」|
|token|tokens、Token|用量单位|
|初始化、唤醒|setup、resume|环境的两个阶段；文件名 `.oryn/setup` 与命令照原样|
|自动化|定时任务页|全部定时与运行记录，在「更多」里|

发给 agent 的提示词不受此限。

### 图标与字体

- 图标用 Phosphor，**逐个深导入**并登记进 `components/ui/icons.tsx` 的映射，不要整包导入。表示选中或实心语义时用 `weight="fill"`。不用 emoji 当图标（omp 标题卡里自带的 emoji 属于内容，可以保留）。
- 一个图标只表达一种意思，不要借用（例如拿时钟当刷新）。
- 字体：Mona Sans（界面）、思源黑体（中文，按 unicode-range 分片按需下载）、JetBrains Mono（等宽）。Symbols Nerd Font 只覆盖私有区码点，页面出现 Nerd 字形时才下载。Fraunces 只给「Oryn」字标用（`--display` / `.wordmark`），不要用到正文或标题上。不要新增字体。

### 动效

- 只做四类动效：主操作反馈、状态切换的来路、首页首次出场、转录里新内容的到达。
- 列表行、悬停**不加入场动画**。退出不做动画，例外是左右栏、抽屉与展开体：左右栏和抽屉同一套 260ms 收窄或滑动（先走完动画再卸载），拖动改宽度时关掉过渡。一侧有动画，另一侧也必须有。
- **转录的动效只给「此刻新到达」的内容**（`components/transcript/entrance.ts`）：追加在末尾的新行与流式消息里新出现的块从下方 6px 淡入（`.tx-enter`），主人的气泡从右下角轻放大（`.tx-enter-user`）；历史、首轮补发（挂载后 800ms 内）、加载更早、一次并入超过 4 行、虚拟列表重新挂载的行与交接行（在途消息落盘、待发气泡换成真实 user 行）都不播放。贴底跟随是逐帧指数逼近（τ = 90ms）的平滑滚动，用户一滚轮 / 触摸 / 拖滚动条就停；离底超过一屏或输入坞变高时直接到位。滚动位置停在上限之外（WebKit 回弹中内容变矮）不算到位也不立即写：回弹中写 scrollTop 会被丢弃并冻住回弹，静止 150ms 后才拉回上限；精确指针下转录关掉纵向回弹（`overscroll-y-none`），触屏保留。流式正文的显示长度平滑追上到达的文字（`smooth-text.ts`）。思考块思考中自动展开、限高并跟住最新一行，思考结束自动合上。JS 动效统一由 `lib/motion.ts` 的 `motionAllowed()` 判定。
- **展开体的开合不对 height 做动画**（`lib/use-expand.ts`，工具卡与思考块）：排版一次到位，视觉用 FLIP 补回：外框 clip-path 从底边裁掉未露出的部分，可视区内之后的内容（含虚拟列表的后续行）用 `translate`（composite: add）跟着平移；收起时若滚动会被夹回，改为上方内容落下来。动画期间主线程不重排、不重渲染。对 height 做动画会让每帧都重排、触发虚拟列表测高与整段转录重渲染、重绘下方所有行。平移会计入滚动范围（clip-path 不减排版盒），所以转录的内容容器必须 `overflow-y: clip`：否则收起时整张卡往下平移会撑高 scrollHeight，贴底跟随追进空白，长卡收起时整屏变空。
- **转录的虚拟列表用 `directDomUpdates`（position 模式）**：行的 `top` 与内层总高由虚拟列表在 ResizeObserver 回调里直接写，同一帧生效、不经 React；React 不要再给行写纵向位置、给内层写 height。行高变化后的贴底跟随挂在虚拟列表的 `onChange` 上。
- 进出场用 `lib/presence.ts` 的 `usePresence`（挂载后强制一次样式计算再切 shown，播完退出再卸载），不要用 `@starting-style`（旧版 Safari 不认），也不要靠 rAF 等帧（节流页面里会被推迟到秒级）。
- **玻璃滑动只动 `translate`，不动 `opacity`**：opacity<1 的元素是 backdrop root，滑动途中模糊失效、落位才突然糊上。
- **手机（compact）是下沉式侧栏，不是悬浮抽屉**（`SinkLayout`，参照 Amp / ChatGPT / Claude App）：侧栏常驻底层（全屏高、页面底色、无外框无圆角，顶部沉浸由栏内 safe-area 内边距处理）；页头 + 转录 + 输入区是一张卡片，打开菜单时整张右移、左缘留一条，四角与屏幕圆角同心，关闭后全屏、圆角归 0。不要改回悬浮抽屉：它四周留边，和顶部沉浸、屏幕圆角、刘海 / 挖孔区域都协调不好。
- **底部栏归侧栏层**：手机的全局切换栏（`SinkTabBar`：线程 / 全局助手 / 项目 / 更多，像 Amp 的底部胶囊）挂在 `SinkLayout` 的 `footer` 槽里，是**下沉侧栏层**的最后一个子元素，平时被对话卡片盖住，只在打开侧栏时露出；不放在对话卡片上，也不常驻屏幕底部（会挤占输入坞、破坏沉浸）。下沉侧栏里的连接状态放在「更多」视图的第一行，不要把原来的「已连接 + 图标」底部行加回来。iOS 换成 SwiftUI 原生标签栏时同样只在侧栏打开时出现，显隐与位置跟随卡片的打开进度。
- 折叠屏双段时的侧栏仍是悬浮玻璃抽屉（四周 8px + 安全区）。**玻璃抽屉底下不压暗**：压暗遮罩铺在玻璃下面会被透上来、整块发灰，所以压暗写成外壳上的超大外投影（`.drawer-spot`，只画在边框盒之外、跟着圆角与抽屉一起动），整屏层只做模糊和点击关闭。
- 减少动效时，所有动画和过渡一律压到 1ms。新动画必须走 `--ease` 和这条规则。是否减少由「设置 → 外观 → 动效」决定（缺省跟随系统），结果写在 `<html data-motion="reduce|full">`：CSS 用 `:where(:root[data-motion="reduce"])` 或 `motion-reduce:`，组件用 `useReducedMotion()`，事件与副作用用 `motionAllowed()`（都在 `lib/motion.ts`），不要直接查 `prefers-reduced-motion`。
- 文字大小三档（`--text-scale`：0.9 / 1 / 1.125）作用在根字号上；样式表与 `text-[13px]` 里的 px 字号、行高在构建时由 `vite.text-scale.ts` 乘上同一系数。JS 里写死的字号或行高自己乘 `textScaleFactor()`（`state/theme.ts`）。
- 对话正文与输入坞的最大宽度一律用 `max-w-[var(--conv-max-w)]`，不要写死 `max-w-3xl`。

### 响应式

- 断点（`lib/viewport.ts`）：`compact` < 600 ≤ `medium` < 840 ≤ `expanded`。分支用 `useBreakpoint()` 判断，不自己读 `innerWidth`。
- 手机首页的工具行：附件、放大和发送在上，分隔线下面是选项行。模型、执行位置、项目都是带名字的短胶囊（名字过长截断，浏览器 Profile 只留图标），发送前就能看清用哪个模型、在哪里跑；一行放不下时整行横向滚动，不折行；思考级别显示为模型胶囊右下角的角标。
- 触屏没有悬停：悬停时才出现的操作（例如消息菜单）在触屏上必须能点出来（`tabIndex` + `group-focus-within`）。
- 改了窄屏布局，至少用 390 和 360 两个宽度验证。

- 整页内容只有两种宽度、一种边距（`components/layout/page-width.ts`）：列表与表单 `PAGE_LIST`，表格、图表、卡片墙与对象详情 `PAGE_WIDE`。同一种宽度的页面之间切换时左缘不跳。

- 同一种东西用同一个部件，不在页面里另写：
  - 「点一下筛选 / 换一种看法」用 `ui/Segmented`（灰槽加白色滑块）；收件箱顶上带图标和数量的那排标签是例外。
  - 一排数字卡用 `ui/KpiCard`，进度条、分布条作为卡里可选的一行。
  - 状态标签用 `Badge`（小圆角方形）；整圆角留给能点的胶囊。
  - 输入框：完整的输入坞由 `composer/ComposerParts` 拼成；对话框和浮卡里的小输入框用 `composer/MiniComposer`。只有「发送」与「换行」两种动作的输入框用 `isSendKey` 判断回车，不自己比较 `e.key`。
  - 右侧栏的拖宽用 `PanelResizer` 与 `PANEL_W`，每一栏的宽度各自记在 `state/ui.ts`。

### 已定的细节数值

这些是逐项给主人看过对比图后定下的，改之前先问。

| 处 | 定值 |
|---|---|
| 开关 | 宽滑块：轨道 42×22，滑块 22×16，关时浅灰底加 `--control-line` 细边（主人 2026-12-26 选定的「丙」）。正在保存传 `busy`，不要传 `disabled`：点了不算、焦点不丢，刚拨的那个滑块里转圈 |
| 品牌标 | 「O\|」光标形标志；字标用 Fraunces |
| 侧栏 | 悬浮毛玻璃，背后可以换壁纸（三种预设 + 自定义上传，强模糊）；左栏分组、右栏的待办与子 agent 分组都能收起，右栏入口行点开就地展开 |
| 页头玻璃 | 渐进模糊纱高 64px（`HEADER_VEIL`，等于页头 48 + 渐隐 16），底边不能硬切；底色接近不透明，反色的图片滚到下面时灰字仍看得清 |
| 对话类页面的页头 | 线程、Bot 对话、子 agent、Space、Bot 房间同一套。宽屏 48px 一行：面包屑（`text-sm`，上级 `text-muted`，标题半粗）+ 右侧 32px 图标钮，骨架是 `CoordinatorHeader` / `ThreadHeader`；手机一律用 `CompactHeader`（44px 侧栏圆钮、46px 两行标题胶囊、右侧圆钮），操作收进标题菜单。Bot 主线的头像页头（`BotHeroHeader`）除外。新页面接进这两个骨架，不另写页头 |
| 列表与详情页的页头 | 收件箱、项目、统计、算力、Boxes、Artifacts、助手的电脑用 `layout/PageHeader`：平时是 48px 一行；有原生页头的 iOS App（手机布局）换成与线程页同一套 `CompactHeader`，`nav` 给标题、左钮（顶层页是侧栏，详情页是返回）、右侧图标钮和标题菜单，内容最上面放 `PageTop` 让出高度。标签页、筛选、搜索留在页面里，不进页头。设置页与线程面板的网页页头各自保留，iOS 上同样用 `NativePageHeader` |
| 输入坞 | 和最后一条转录之间留 16px（`DOCK_GAP`）；「回到底部」是托盘上方 8px 的小圆钮 |
| 首条消息 | 首页居中的托盘用 View Transitions 变形落到输入坞（`DockTray.tsx`，`view-transition-name: composer-dock`）；浏览器不支持时直接切换 |
| 转录间距 | 只有 6px 和 12px 两档；整条转录只有一条左缘对齐线 |
| 头像 | 用户头像和 agent 头像都是 28px；agent 回合头一行是「头像 → 品牌 logo 16px → 淡色短名 13px」；回合脚注不再重复写模型；用户气泡右侧给头像留 `pr-10` |
| 上下文 | 10 段彩色条，按占比排序；图例只列前 3 类 +「其他」 |
| 右栏 | 一层底色（见「材质分层」）；orb 徽记 = 36 根 CPU 刻度表圈 + 状态核心（`OrbEmblem`）；CPU / 内存曲线着色；空的子 agent 分组不显示，空的待办只剩「添加待办…」一行 |
| 外观设置 | 6 个主题色块排一行，色块按当前明暗显示 |

## 3. 开发与验证流程

### 每次改界面

1. `bun run check`（biome + tsc）和 `bun run test`（vitest）。
2. 截图并亲自看图：
   ```bash
   cd web
   ORYN_SHOTS_DIR=/tmp/oryn-shots/<任务名> bun run shots:all --only <界面前缀> [--scheme light|dark]
   ```
   截图走 mock 后端，覆盖明暗两套主题、1280 和 390 两个宽度。改了共享样式（`index.css`、`primitives.tsx`、`tool-render.css`）时，去掉 `--only` 跑全量，并加上 `--check`（断言输入坞不遮挡最后一条转录，也包括软键盘弹出时）。
3. 关键区域在 100% 和 200%（DPR 2）下都要看。100% 下读不清的字不算通过。
4. 修 bug 要先写一个会失败的测试（红），再修到通过（绿）。截图类问题用一次性 playwright 脚本量尺寸或判断折行，用完删掉。

### 截图环境的坑

- 截图脚本用 SwiftShader（`--use-gl=angle --use-angle=swiftshader`）。默认的软件合成器在模拟 DPR 时 `backdrop-filter` 只部分生效，会误判成「玻璃不模糊」。别的脚本也要用同样的参数。
- 截图开了 `reducedMotion: "reduce"`，所以动效要另外在真实浏览器里看。

### mock 夹具

- mock 数据要和真实后端的**格式一致**。例如 setup 失败的 `error` 是 orbd 的 `<label>: exit status N`，原因写在日志尾部。用编出来的友好文案会掩盖真实的显示问题。
- 新增工具渲染器时，要往 `TOOL_ZOO_THREAD` 里加一个样例，`tools-*` 截图才能覆盖到它。

### 评审

- 大改之后找隔离上下文的评审员，按 oil-ui 评审手册做视觉 + UX + 代码三路评审。合格线是「可发布」：真实文字在 100% 下读得清，主角和主动作三秒内看得出来。
- 评审结论和处理方式记进 `ui-redesign.md` 的「评审记录」，不采纳的项也要写明理由。
- 和 D 稿冲突的意见，按第 1 节先问主人。

### 真机验收

- 改了线程页、终端、附件，跑 `bun run accept:m3`（T1–T14，真实 orynd + orb）。CI 有一个已知的偶发失败（`TestCatchUpBatchCursorAndTranscriptRev`），它和前端无关，重跑一次即可。

## 4. 新功能落位

Portal、Desktop、Ship/Review/Sync、Space、全局助手、定时、Artifacts 都在 `ui-redesign.md` 的「功能落位」里定好了位置和形态（已落地的标了「已实现」），按那里接入，不要另起骨架，也不要提前放占位 UI。

M9 之后守住的几条：

- 协调对话（`kind` 为 `space` / `assistant` 的线程）不是工作线程：不进侧栏的线程分组、不出现在「加入线程」与首页执行位置里（协调 orb 与 `@host` 一并过滤），经 `/t/<id>` 打开时重定向到 Space 页 / 助手页。判断一律用 `lib/thread-kind.ts` 的 `isCoordinatorThread`。
- 协调对话的页面复用 `ThreadScreen variant="coordinator"`，不另写一套转录 / 输入坞；它的命令菜单与服务端白名单（`internal/threads/coordinator.go`）同一批，改白名单时两边一起改。
- 「每次新建线程」定时的运行线程在侧栏按定时折叠成一行，不要把它们放回普通线程行（会刷屏）；数量由服务端的保留数限制，所以也不进「72 小时未活动」。
- 计数角标、折叠行计数、定时徽标都是中性信息，用 `CountPill` 那样的描边中性样式，不用强调色。
- 同一信息不在相邻两处同时出现：页头的 orb / runner 状态胶囊在右侧正显示「信息」标签时隐藏（`ThreadHeader` 的 `infoBeside`），切到其它标签或关掉面板再出现。
- 侧栏分组的折叠箭头一律放在标题之后、计数签之前，不放在行首：行首那一列是线程行的状态图标，空闲线程是 ✓，向下的箭头和它叠在同一列里分不清。
- 线程的标题卡图标（侧栏、页头、收件箱、分享页）一律用 `.title-glyph` 黑白小瓷片：不按标题或线程色着色，emoji 也去色；线程色只用竖条和圆点（`.thread-mark`）表达。按色相着色的 `.avatar` 只留给头像和项目徽标。
- 新标题卡的图标是 Nerd 字形（orbd 以 `ORYN_NERD_GLYPHS=1` 启动 agent，Core `oryn-v19.0.1-4` 起生效），旧线程保留原来的 emoji。凡是画不了 Nerd 字形的地方都不能直接放私有区字符：iOS 原生页头用 `lib/nerd-mask.ts` 在网页里画成模板图（`NativeIcon.mask`），系统通知与第三方通知渠道用 `withoutNerdIcon` / `glyph.WithoutNerdIcon` 去掉图标、只留「代码: 标题」。

## 5. 放弃过的做法（不要再提）

折叠过程只看结论、diff 行号列、自定义色相滑块、主题云同步（agent 头像除外）、按钮彩色投影、上亮下暗内高光（唯一例外：16–18px 的标题卡图标小瓷片，主人按参考图点名要的质感）、3D 球体头像、用户气泡着色、输入坞外的渐隐和净空带。原因见 `ui-redesign.md`。
