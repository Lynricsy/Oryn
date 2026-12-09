// Package live 是 M50 S0 的真机探针（docs/plan-m50.md 「S0 真机探针」表）：用真的 agy 与主人的 Antigravity 账号，
// 逐条验证计划里凡是关于 agy 行为的前提，把观察到的事实写成一份报告，据此调整默认值与 cmd/fakeagy 的脚本。
// 探针全部在构建标签 agylive 之下；普通构建里这个包只有本文件。
//
// # 运行
//
//	ORYN_AGY_LIVE=1 ORYN_AGY_DIR=/abs/antigravity go test -tags agylive ./internal/agy/live -v -run 'P[0-9]+' -timeout 60m
//
// 环境变量：
//
//	ORYN_AGY_LIVE=1         必须；没有时全部 Skip
//	ORYN_AGY_DIR            必须；antigravity 目录（即 host 的 dir，绝对路径），通常已登录
//	ORYN_AGY_PATH           可选；agy 可执行文件。不给时用 <dir>/bin 下已安装的，没有就按 Google 的 manifest 自动安装
//	ORYN_AGY_REPORT         可选；报告路径，缺省 <dir>/probe-report.md（追加写，每次运行一个「运行」小节）
//	ORYN_AGY_CODE_FILE      P1 的授权码文件：测试打印授权地址后每 2 s 读一次这个文件，读到非空内容即提交并删掉文件，
//	                        10 分钟没等到则 P1 失败。不给时 P1 不重新登录，只检查现有凭据的存放形式
//	ORYN_AGY_SYSTEM_PROMPT  可选；P7 用的系统提示词文件（例如从 orb 里抓到的 omp 真实系统提示词），缺省用 testdata 里的合成样本
//	ORYN_AGY_NOSANDBOX=1    可选；P1–P12 直接执行 agy、不经 agy-exec 沙箱（本机沙箱起不来时先用它跑通其余探针；P13 仍然强制沙箱）
//	ORYN_AGY_FAKE=1         自检模式：ORYN_AGY_PATH 指向现编译的 cmd/fakeagy，探针自己写替身脚本；只判定流程，
//	                        沙箱、真实网络与模型理解相关的断言记为「替身不判定」
//	ORYN_AGY_SELFTEST=1     跑 TestSelfCheckFake：现编译 fakeagy，以 ORYN_AGY_FAKE=1 重跑本测试二进制的 P1–P12，核对报告
//
// 沙箱模式下测试二进制兼任 `orynd agy-exec`（TestMain 分派），以 root 运行时 agy 降权到专用账号。探针按编号顺序执行、
// 互不并行；每个探针有自己的期限与自己的 agy 父进程，失败不影响其它探针。报告里不写令牌、授权码与 Cookie
// （凭据文件只记路径、大小与权限；授权地址只记主机、路径与参数名）。
//
// # 探针与验不过时的退路
//
//	P1  TestP01Login       三个环境变量下 `agy acp --login` 把凭据写成文件，授权码走 stdin 可行；登录后 session/new 不再报 -32000。
//	                       退路：逐个试三个变量；都不行就在沙箱里给私有的 XDG_RUNTIME_DIR 与文件型 keyring。
//	P2  TestP02Proxy       agy 与它的 worker 遵守 HTTPS_PROXY：经出口代理放行的主机（计数）、被拒的主机、进程树绕过代理的直连。
//	                       退路：RestrictConnect 扩成放行 443 与桥端口两个，放弃主机名单。
//	P3  TestP03DisabledTools  _meta.antigravity.disabledTools 的取值形状；关掉后模型只看得到 MCP 工具、不出现原生工具调用。
//	                       退路：改用自定义 agent（tools: []），设置页写明约 4 倍额度，要主人再确认。
//	P4  TestP04MCP         HTTP MCP：mcpServers 的形状、tools/list、单个与并行调用是否并发到达、60 s 响应头期限、
//	                       180 s 单次调用上限、antigravity/alwaysLoad。
//	                       退路：并发不到达就把归并窗口设 0；alwaysLoad 无效就只靠 1,350 字节压缩。
//	P5  TestP05Results     MCP 结果在多少字节处被截、截的是哪一段；大文本与图片经 steering 的 session/prompt 送达后模型看得到；
//	                       MCP 结果里的图片模型看得到。退路：大文本改成分页工具 mcp_oryn_more {id}，由网关自己应答。
//	P6  TestP06PromptSize  单条 prompt 100/130/200 KiB 各能看到哪几段；「发出后立即取消」的分块在历史里留得住。
//	                       退路：只发一条，按最新优先装到上限，丢弃的明确告知。
//	P7  TestP07Cloak       真实形状的 omp 系统提示词（首行 + `## functions` 内联块）按 user / append 放置、改写开或关、
//	                       去掉 `## functions` 块，各发一次，记下哪种被拒。退路：`## functions` 块在 user 放置下仍被拒，
//	                       就在 Core fork 里加按 provider 关内联工具描述的 compat 键（另开 Core 的活）。
//	P8  TestP08Resume      session/resume 接得上正常关闭的会话与父进程被杀后留下的会话（模型记得之前的内容）。
//	                       退路：只对正常回收的会话 resume，其余重放。
//	P9  TestP09LateResult  挂起中取消本轮后，用迟到结果的文案另起一轮，模型接得上、不重复调用。退路：脱钩后的结果走重放。
//	P10 TestP10Usage       session/prompt 的 usage、usage_update；会话库的真实建表语句与 gen_metadata 的字段号。
//	                       退路：只用协议里的两样。
//	P11 TestP11Quota       `agy usage` 与 `agy -p /usage --output-format json` 的原始输出与解析结果。
//	                       退路：用 `agy -p /usage --output-format json`。
//	P12 TestP12Roster      如实的 clientInfo 拿到的 initialize 与 configOptions 原文、模型名单与档位、各模型的 usage_update.size、
//	                       agy 运行后的 settings.json（contextWindow 的取值）。退路：按实际调整声明的窗口。
//	P13 TestP13Sandbox     agy 在专用账号 + RestrictPaths + 单端口下跑得起来；记下 stderr 与日志里的拒绝，推断要补的只读路径。
//	                       退路：补路径；实在不行去掉 RestrictPaths，只在 root（能换账号）下允许启用。
package live
