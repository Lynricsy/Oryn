package orbdrt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/mod/semver"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/sandbox"
)

// M9 协调宿主模式（协调宿主分册 H3）：`orynd coordinator-host` 在沙箱里以 Config.Coordinator 运行本包。
// 与普通 orb 的区别全部集中在这里的判定与专用实现：link 走继承来的 socketpair（不重连）、
// 只服务白名单里的 ctl 方法、setup 只落 omp 文本配置、agent 以协调档启动且环境从零构造。
// M13 起另接受文件库的 library.sync / library.fetch 与同步用的 library 流（见 library.go）。

// ErrNoRedial 由 Config.Connect 返回，表示 link 不能重建：linkLoop 随即返回，Run 结束。
var ErrNoRedial = errors.New("orbdrt: link cannot be redialed")

// coordinatorOverlay 是协调档 omp 的设置覆盖层（--config）：强制关闭会读写工作区文件或执行代码的功能。
// 19.9 的受限出图工具按 read 权限决定是否允许输入路径。旧版没有这个限制，
// 所以旧开关 generate_image 仍只给全局助手；Space 仅打开新版 media，不开放 eval。
func coordinatorOverlay(mode coordinatorMode) string {
	mcp := "enableProjectConfig: false"
	if mode.mcpExtra != "" {
		mcp += ", " + mode.mcpExtra
	}
	overlay := `autolearn: { enabled: false }
memory: { backend: "off" }
checkpoint: { enabled: false }
compaction: { experimentalContextManagement: false }
goal: { enabled: false }
plan: { enabled: false }
generate_image: { enabled: ` + strconv.FormatBool(mode.web) + ` }
media: { enabled: ` + strconv.FormatBool(mode.media) + ` }
lsp: { enabled: false }
mcp: { ` + mcp + ` }
marketplace: { autoUpdate: "off" }
startup: { checkUpdate: false }
bash: { direnv: "off" }
`
	if mode.web {
		overlay += "skills: { enabled: true, enablePiUser: true, ignoredSkills: [], customDirectories: [] }\n"
	}
	return overlay
}

// coordinatorSkills 是全局助手缺省加载的技能（--skills 的逗号列表，Core 按 glob 匹配技能名；与 coord.SkillName、
// coord.DocsSkillName、coord.DemoSkillName、bots.SkillMarkdown 的命名一致，文件由控制面经 omp-home 下发）：oryn 操作 Oryn，
// oryn-docs 是用户文档，learn-from-demonstration 从录像学技能（M47），bot-* 是主 Bot 自己写的技能（M41）。M44 起控制面在
// agent.start 的 skills 里按对话所属 Bot 下发白名单，这里只是没收到时（旧控制面）的退路。
const coordinatorSkills = "oryn,oryn-docs,learn-from-demonstration,bot-*"

// skillGlob 是 agent.start skills 里一项的格式：技能名字符与 *（不能带逗号，否则会拆出额外的项）。
var skillGlob = regexp.MustCompile(`^[a-z0-9*-]{1,64}$`)

// Space 协调者用待办与文生图。联网时只能额外搜索和读取网页；
// 附件与线程内容仍由控制面的宿主工具按范围提供，不给本地文件权限。
// 全局助手（web）有 read / write（M13）、web_search 与 generate_image。
const (
	coordinatorSpaceTools = "todo,generate_image"
	coordinatorWebTools   = "read,write,web_search,generate_image"
)

// coordinatorSpaceOverlay 固定 Space 协调者的几项设置（主人的 config.yml 也会下发，不能让它改掉）：
//   - todo：提醒必须关，否则停下来等线程回报时，Core 会因为还有未完成项一再催它继续，白跑回合；
//   - advisor：顾问自带读文件的工具，不受 --tools 限制；
//   - prompt.fileMentions：消息里的 @路径 会把文件内容展开进上下文，线程回报的正文也是消息；
//   - tools.artifactSpillThreshold（KiB，Core 缺省 50）：read_thread 一次至多 40000 字，中文约 120 KB，全是要转义的字符时约
//     200 KB。超过阈值 Core 会把结果中间掏空、存进溢出日志，而 Space 协调者没有办法读那份日志。控制面已经给每个工具设了上限。
const coordinatorSpaceOverlay = "todo: { enabled: true, reminders: false, eager: \"default\", backend: \"native\" }\n" +
	"advisor: { enabled: false }\nprompt: { fileMentions: false }\n" +
	"tools: { artifactSpillThreshold: 256 }\n"

const spaceWebOverlay = "read: { remoteOnly: true }\nweb_search: { enabled: true }\n"

// coordinatorMode 是协调档一种启动方式的工具、覆盖层与出站环境。
type coordinatorMode struct {
	tools        string // --tools 的值；空 = 不带 --tools（只有 --no-tools）
	overlayName  string // 覆盖层文件名（在协调目录下）；内容不同的覆盖层分文件写，并发启动的 agent 互不覆盖
	overlayExtra string // 追加在基础覆盖层之后的设置
	mcpExtra     string // 追加在覆盖层 mcp 映射里的设置
	web          bool   // 全局助手的第一层（M19）：加载内置技能 oryn
	media        bool   // 启用受限生图工具
	proxy        bool   // 设 PI_PROXY（出站经 orynd 的正向代理）
	mcp          bool   // 设 ORYN_MCP_BASE / ORYN_MCP_TOKEN
}

var (
	// 省略 variant 时的两种：Space 协调者与全局助手。
	coordinatorSpaceMode = coordinatorMode{tools: coordinatorSpaceTools, overlayName: "overlay-space.yml", overlayExtra: coordinatorSpaceOverlay, media: true}
	coordinatorWebMode   = coordinatorMode{tools: coordinatorWebTools, overlayName: "overlay-web.yml", web: true, media: true, proxy: true, mcp: true}
	// 研究员和受限主线都不加载技能：
	// 公网研究员只能搜索与读公网网址（read.remoteOnly），没有 MCP 凭据；私有研究员没有任何内置工具、连不到公网，
	// 只在控制面给了凭据时能用 MCP；受限的主线只有 read，没有出站与 MCP。两个研究员都关掉提示词里 @路径 的自动读取。
	coordinatorVariants = map[apigen.LinkCtlAgentStartParamsVariant]coordinatorMode{
		apigen.AgentVariantResearchWeb: {
			tools: "web_search,read", overlayName: "overlay-research-web.yml",
			overlayExtra: "read: { remoteOnly: true }\nprompt: { fileMentions: false }\n", proxy: true,
		},
		apigen.AgentVariantResearchPrivate: {
			overlayName: "overlay-research-private.yml", overlayExtra: "prompt: { fileMentions: false }\n", mcp: true,
			mcpExtra: researchPrivateMCP,
		},
		apigen.AgentVariantMainRestricted: {tools: "read", overlayName: "overlay.yml"},
	}
)

// researchPrivateMCP 让私有研究员的第一个回合尽量赶上 MCP 发现：每次运行都是冷启动的新 agent，提示词随即投递，而 Core
// 的首回合最多等发现 1.5 秒。共享模式（缺省）要先等 omp daemon 的套接字（沙箱里没有，超时 10 秒才退回进程内连接），
// 发现必然赶不上；startupTimeoutMs: 0 让发现等各服务器连接落定，而不是 250 毫秒后先交出空工具表。上游握手本身超过
// 1.5 秒时这一回合仍拿不到 MCP 工具（Core 的固定上限）。
const researchPrivateMCP = "shared: false, startupTimeoutMs: 0"

// coordinatorMethods 是协调宿主接受的 ctl 方法；其余一律 method_not_found。
// 包含 blob.fetch：协调档的用户上传图片、生图与工具截图存在 ~/.omp/state/omp/blobs/<sha256>。
var coordinatorMethods = map[string]bool{
	"setup.run": true, "resume.run": true, "agent.start": true, "agent.stop": true, "shutdown": true,
	string(apigen.MethodOmpHomeApply): true, string(apigen.MethodEntriesFlush): true,
	string(apigen.MethodLibrarySync): true, string(apigen.MethodLibraryFetch): true,
	string(apigen.MethodBlobFetch): true, string(apigen.MethodSpotlightRead): true,
}

func (r *Runtime) coordinatorDir() string { return filepath.Join(r.home, ".oryn", "coordinator") }

// coordinatorOverlays 是覆盖层文件的目录：文件每次启动都原子替换，confineCoordinator 按目录放行才不会认不出新的那份。
func (r *Runtime) coordinatorOverlays() string { return filepath.Join(r.coordinatorDir(), "overlays") }

// conversationHome 只接收已经校验的对话 ID。旧 HOME 的 out 和 tmp 不知道归属，不迁移、不再放行。
func (r *Runtime) conversationHome(threadID string) string {
	return filepath.Join(r.coordinatorDir(), "homes", threadID)
}

// 已有会话、库和缓存仍用原件，不依赖挂载命名空间。链接及其父目录不对 omp 开放写权限。
func (r *Runtime) prepareConversationHome(home string) error {
	for _, d := range []string{"tmp", "library/out", ".oryn"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			return err
		}
	}
	for _, name := range []string{".omp", ".oryn/threads", "library/shared", "library/threads"} {
		link := filepath.Join(home, name)
		target, err := filepath.Rel(filepath.Dir(link), filepath.Join(r.home, name))
		if err != nil {
			return err
		}
		if err := os.Symlink(target, link); err != nil {
			if !errors.Is(err, os.ErrExist) {
				return err
			}
			if got, err := os.Readlink(link); err != nil || got != target {
				return fmt.Errorf("unexpected coordinator home link: %s", link)
			}
		}
	}
	return nil
}

// Landlock 按目标目录授权，而非按链接名。共用工作目录只读，防止一个对话改动其它对话的项目配置。
func (r *Runtime) confineCoordinator(threadID, dir string) error {
	base, lib, home := r.coordinatorDir(), r.libraryRoot(), r.conversationHome(threadID)
	root := r.ompConfigRoot()
	readWrite := []string{dir, filepath.Join(home, "tmp"), filepath.Join(home, "library", "out"),
		r.coordState(), filepath.Join(root, "logs"), filepath.Join(root, "debug"), filepath.Join(root, "run", "daemon"),
		filepath.Join(r.ompAgentDir(), "custom-session-files")}
	readOnly := []string{root, r.coordNatives(), filepath.Join(base, "cwd"), filepath.Join(lib, "shared"), filepath.Join(lib, "threads", threadID)}
	for _, d := range slices.Concat(readWrite, readOnly) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return sandbox.RestrictThread(
		append(readWrite, "/dev/null"),
		append(readOnly, r.coordinatorOverlays(), filepath.Join(base, "prompts", threadID+".md"), "/etc", "/proc", "/sys", "/dev"),
		[]string{"/usr", "/lib", "/lib64", r.cfg.AgentBin},
	)
}

// coordinatorSetup 是协调宿主的 setup.run / resume.run：只写 omp 文本配置（含清理已移除的文件），
// 首次先离线预热、迁移数据。此后的每个 agent 仍按原语义还原配置，不重复准备。
func (r *Runtime) coordinatorSetup(p apigen.LinkCtlSetupRunParams) (apigen.LinkCtlSetupRunResult, error) {
	switch {
	case p.Repo != nil, nonEmpty(p.Scripts.Setup), nonEmpty(p.Scripts.Resume), len(p.GitHosts) > 0,
		p.GitIdentity != nil, len(p.Env) > 0:
		return apigen.LinkCtlSetupRunResult{}, ctlErr(link.CodeInvalidParams,
			"the coordinator host accepts only ompHome (no repo, scripts, git hosts, git identity or env)")
	}
	seq := r.nextOmpSeq()
	r.coordMu.Lock()
	defer r.coordMu.Unlock()
	if err := r.ctx.Err(); err != nil {
		return apigen.LinkCtlSetupRunResult{}, err
	}
	writeConfig := func() error {
		_, _, err := r.writeOmpConfigAt(seq, p.OmpHome, nil, false, nil)
		return err
	}
	if !r.coordReady.Load() {
		if err := r.retryCoordinator(r.ctx, func() error { return r.prepareCoordinatorHome(r.ctx) }); err != nil {
			return apigen.LinkCtlSetupRunResult{}, err
		}
		// 预热成功后也可能恰好写满磁盘。只重试配置落盘，不重跑迁移，也不吞掉无效配置。
		var writeErr error
		if err := r.retryCoordinator(r.ctx, func() error {
			writeErr = writeConfig()
			if errors.Is(writeErr, syscall.ENOSPC) {
				return writeErr
			}
			return nil
		}); err != nil {
			return apigen.LinkCtlSetupRunResult{}, err
		}
		if writeErr != nil {
			return apigen.LinkCtlSetupRunResult{}, ctlErr("failed", "%v", writeErr)
		}
	} else if err := writeConfig(); err != nil {
		return apigen.LinkCtlSetupRunResult{}, ctlErr("failed", "%v", err)
	}
	r.coordReady.Store(true)
	return apigen.LinkCtlSetupRunResult{Ok: true, SetupRan: false}, nil
}

// coordinatorAgentSpec 校验协调档的 agent.start 并构造启动参数与环境（环境从零构造，不继承 orbd 的环境）。
// variant 是本次使用的 M26 启动变体（省略时为空串），由监督器记下并在 agent.start 应答里报回。
func (r *Runtime) coordinatorAgentSpec(p apigen.LinkCtlAgentStartParams, dir string) (args []string, cwd string, env map[string]string, variant string, err error) {
	if p.Profile == nil || *p.Profile != apigen.AgentProfileCoordinator {
		return nil, "", nil, "", ctlErr(link.CodeInvalidParams, "the coordinator host only starts agents with profile %q", apigen.AgentProfileCoordinator)
	}
	if p.SystemPrompt == nil || *p.SystemPrompt == "" || !strings.Contains(*p.SystemPrompt, "\n") {
		return nil, "", nil, "", ctlErr(link.CodeInvalidParams, "systemPrompt must be a non-empty multi-line prompt")
	}
	if len(p.Env) > 0 {
		return nil, "", nil, "", ctlErr(link.CodeInvalidParams, "env is not accepted by the coordinator host")
	}
	web := p.Web != nil && *p.Web
	mode := coordinatorSpaceMode
	if web {
		mode = coordinatorWebMode
	} else if semver.Compare("v"+stripOmpVersionPrefix(r.agentVersion), "v19.9.0") < 0 {
		// 旧 Core 禁用出图后不接受 --tools generate_image，探测不到版本也按旧版启动。
		mode.tools = "todo"
		mode.media = false
	}
	if p.Variant != nil && *p.Variant != "" {
		if web {
			return nil, "", nil, "", ctlErr(link.CodeInvalidParams, "variant and web are mutually exclusive")
		}
		variant = string(*p.Variant)
		if *p.Variant == apigen.AgentVariantSpaceWeb {
			// 保留 Space 原有的版本和文件限制，避免与关闭联网的对话共写一份配置。
			mode.tools += ",web_search,read"
			mode.overlayName = "overlay-space-web.yml"
			mode.overlayExtra += spaceWebOverlay
			mode.proxy = true
		} else if v, ok := coordinatorVariants[*p.Variant]; ok {
			mode = v
		} else {
			return nil, "", nil, "", ctlErr(link.CodeInvalidParams, "unknown variant %q", *p.Variant)
		}
	}
	base := r.coordinatorDir()
	cwd = filepath.Join(base, "cwd")
	home := r.conversationHome(p.ThreadID)
	if err := r.prepareConversationHome(home); err != nil {
		return nil, "", nil, "", ctlErr("failed", "prepare conversation home: %v", err)
	}
	prompts := filepath.Join(base, "prompts")
	for _, d := range []string{cwd, prompts, r.coordinatorOverlays()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, "", nil, "", ctlErr("failed", "%v", err)
		}
	}
	overlay := filepath.Join(r.coordinatorOverlays(), mode.overlayName)
	if err := writeFileAtomic(overlay, []byte(coordinatorOverlay(mode)+mode.overlayExtra), 0o600); err != nil {
		return nil, "", nil, "", ctlErr("failed", "write overlay: %v", err)
	}
	// 系统提示词写成文件、argv 只带路径（M9 L4）：同 uid 的进程与 /proc/<pid>/cmdline 看不到正文。omp 对不含换行的
	// --system-prompt 按文件读（resolvePromptInput）；路径不含换行（threadId 已校验）。
	promptFile := filepath.Join(prompts, p.ThreadID+".md")
	if err := writeFileAtomic(promptFile, []byte(*p.SystemPrompt), 0o600); err != nil {
		return nil, "", nil, "", ctlErr("failed", "write system prompt: %v", err)
	}
	// 内置工具（全局助手 M13 起 read / write：读文件库、写 ~/library/out/；M19 第一层加 web_search 与 generate_image，
	// Space 的联网档仅额外开放搜索与读网页）：--no-tools 先关掉全部，--tools 再精确列出（私有研究员不带 --tools，一个内置工具都没有）。
	// MCP 与宿主工具不受 --tools 限制。
	// 技能：全局助手加载控制面按对话所属 Bot 下发的白名单（M44：oryn、oryn-docs、learn-from-demonstration 与这个 Bot 自己的
	// 技能前缀），没收到时退回内置缺省 coordinatorSkills（旧控制面）；Space 协调者与 M26 的变体一个都不加载。
	skills := []string{"--no-skills"}
	if mode.web {
		list := coordinatorSkills
		for _, sk := range p.Skills {
			if !skillGlob.MatchString(sk) {
				return nil, "", nil, "", ctlErr(link.CodeInvalidParams, "invalid skill pattern %q", sk)
			}
		}
		if len(p.Skills) > 0 {
			list = strings.Join(p.Skills, ",")
		}
		skills = []string{"--skills", list}
	}
	args = []string{"--mode", "rpc-ui", "--cwd", cwd, "--session-dir", dir, "--no-tools"}
	if mode.tools != "" {
		args = append(args, "--tools", mode.tools)
	}
	args = append(args, skills...)
	args = append(args, "--no-extensions", "--no-rules", "--no-context-files", "--no-lsp",
		"--config", overlay, "--system-prompt", promptFile)
	env = map[string]string{
		"HOME":              home,
		"PI_NATIVES_DIR":    r.coordNatives(),
		"XDG_DATA_HOME":     filepath.Dir(r.coordState()),
		"PATH":              "/usr/bin:/bin",
		"LANG":              "C.UTF-8",
		"TMPDIR":            filepath.Join(home, "tmp"),
		"PI_RPC_EMIT_TITLE": "1",
		"PI_NOTIFICATIONS":  "off",
		"OTEL_SDK_DISABLED": "true",
		// Core 19 起 RPC 默认不要求工具调用带 intent；Web 的工具卡要显示它
		"PI_INTENT_TRACING": "1",
		// Core oryn-v19.0.1-4 起：Web 自带 Symbols Nerd Font，标题卡片用 Nerd 字形而不是 emoji（rpc 宿主缺省只给 emoji）
		"ORYN_NERD_GLYPHS": "1",
		"ORYN_THREAD_ID":   p.ThreadID,
	}
	if p.Language != nil && *p.Language != "" {
		env[envLanguage] = string(*p.Language)
	}
	if mode.mcp {
		// Core 19.2.0 起 --no-tools 默认一并关闭 MCP；用环境变量显式放行（旧版 19.0.1 Core 静默忽略，不会因未知 CLI flag 退出）。
		env["ORYN_ALLOW_RESTRICTED_MCP"] = "1"
	}
	// 由 omp 直连（沙箱里只有回环 7811 连得通）；是否放行、放行哪些目标由控制面的出站策略决定。MCP 的地址前缀与凭据
	// 也只给全局助手（mcp.json 里是 ${ORYN_MCP_BASE}/mcp/m<i> 与 X-Oryn-MCP-Token: ${ORYN_MCP_TOKEN}，出站代理核对凭据）。
	// 联网的 Space 与公网研究员只有 PI_PROXY；私有研究员只在带了凭据时
	// 两个 MCP 变量一起设；受限的主线都没有。
	if r.egressLn != nil {
		addr := "http://" + r.egressLn.Addr().String()
		token := ""
		if p.McpToken != nil {
			token = *p.McpToken
		}
		if mode.proxy {
			env["PI_PROXY"] = addr
			if variant == string(apigen.AgentVariantSpaceWeb) {
				// 代理标记只收窄策略，不是凭据。Space 不使用全局助手的内网例外。
				env["PI_PROXY"] = "http://space:public@" + r.egressLn.Addr().String()
			}
		}
		if mode.mcp && (mode.web || token != "") {
			env[agentcfg.MCPBaseEnv] = addr
		}
		if mode.mcp && token != "" {
			env[agentcfg.MCPTokenEnv] = token
		}
	}
	r.applyManagedStencil(env)
	return args, cwd, env, variant, nil
}
