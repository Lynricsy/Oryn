/**
 * Tool renderer contract.
 *
 * Every tool gets a renderer:
 * - `Summary` — one-line inline header content (dense, truncated by the chrome).
 * - `Input` / `Result` — 展开体的两段：调用参数（输入）与执行结果（输出），由 ToolView 分段排版。
 *
 * Renderers are host-agnostic: they run inside the collab-web React app and
 * inside the `<omp-tool-view>` web component bundled into HTML session exports.
 * They must never import host-specific modules (wire types, coding-agent
 * runtime, node builtins) and must tolerate partial/malformed `args` and
 * `details` — these arrive as plain JSON over the wire.
 */
import type { ComponentType, ReactNode } from "react";
import type { AgentVisualState } from "../components/ui/AgentStatusAvatar";
import type { ViewAnswer } from "../lib/view/answer";
import type { SubagentProgress } from "../state/subagent-tree";

export interface ToolResultText {
	type: "text";
	text: string;
}

export interface ToolResultImage {
	type: "image";
	/** Base64-encoded image data. */
	data: string;
	/** e.g. "image/png". */
	mimeType: string;
}

/**
 * 音频块（omp `AudioContent`，GPT-6.3 Astra 的原生音频输入）。`data` 在转录条目里是 `blob:sha256:<hex>` 引用；
 * 实时帧里控制面把内联 base64 裁掉（`data` 为空串、`orynElided` 为原 base64 字节数），回合入库后才能回放。
 */
export interface ToolResultAudio {
	type: "audio";
	data: string;
	/** e.g. "audio/wav"；`audio/pcm` 是无头 PCM，浏览器放不了。 */
	mimeType: string;
	durationSeconds?: number;
	/** 源文件的绝对路径或会话 `local://` 地址。 */
	sourcePath?: string;
	orynElided?: number;
}

/** 视频引用块（omp `VideoReferenceContent`）：视频本身不随结果走，只带 id、源路径、联系表预览与探测元数据。 */
export interface ToolResultVideo {
	type: "video";
	videoId: string;
	/** 绝对路径或会话 `local://` 地址。 */
	sourcePath: string;
	mimeType: string;
	/** 联系表（多帧拼图）预览。 */
	preview?: ToolResultImage;
	metadata?: {
		durationSeconds?: number;
		width?: number;
		height?: number;
		sourceFps?: number;
		hasAudio?: boolean;
	};
}

export type ToolResultBlock =
	| ToolResultText
	| ToolResultImage
	| ToolResultAudio
	| ToolResultVideo
	| { type: string };

export interface ToolResultLike {
	content: readonly ToolResultBlock[];
	details?: unknown;
	isError?: boolean;
	/** 原生工具（`video_read`）交给模型的结构化输出（`{ type, execution, output }`）。 */
	providerMetadata?: unknown;
}

/** 后台任务的状态：Core 的四种，加上「已结束」（Core 不再记录、也没收到终态）。 */
export type ToolJobStatus =
	| "running"
	| "completed"
	| "failed"
	| "cancelled"
	| "ended";

/**
 * 这次调用转入了后台（结果带 `details.async`）：任务此刻的状态由宿主合成后传给卡片。
 * 卡片头部据此显示动态标记（收起时也在），展开体附任务的最近输出与入口。
 */
export interface ToolJobMark {
	/** Core 的任务 id（`bg_3`）。 */
	id: string;
	status: ToolJobStatus;
	/** 任务的最近输出（实时尾巴或最终结果）。 */
	output?: string;
	/** 打开任务详情；只读宿主不给。 */
	onOpen?: () => void;
}

/**
 * Capabilities the embedding host exposes to renderers. Functions are live
 * objects (passed via property assignment or the payload store) — they cannot
 * ride the JSON `payload` attribute.
 */
/** 一道题的回答：选中的选项（在这道题里的位置），与接在选项下面的话。 */
export interface AskReceipt {
	picked: ReadonlySet<number>;
	said: ReactNode;
}

export interface ToolRenderHost {
	/** True when the host can show a transcript for this agent id. */
	hasAgent?(id: string): boolean;
	/** Open the sub-session/transcript view for an agent id. */
	openAgent?(id: string): void;
	/** 在当前线程的右面板里打开一个 artifact（转录里的 artifact 卡片）；只读的分享页不提供。 */
	openArtifact?(id: string): void;
	/**
	 * 当前线程 orb 上某个文件的地址（没有存档的录像从这里放）。orb 已删除时返回 null；
	 * 只读的分享页不提供。
	 */
	orbFileUrl?(path: string): string | null;
	/** orbFileUrl 的后台取帧地址，不唤醒环境；冻结时返回 null。 */
	orbVideoPreviewUrl?(url: string): string | null;
	/** 这次调用的结果里某个文件存在控制面上的快照地址（`Entry.embeds`，录屏的录像）；没有存档时 null。分享页也提供。 */
	snapshotUrl?(path: string): string | null;
	/**
	 * 把这次调用所在会话的 `local://` 地址解析成 orb 上的路径（`~/…`，可交给 `orbFileUrl`）；不是 `local://`、
	 * 不知道所属会话时 null。只读的分享页不提供。
	 */
	localPath?(url: string): string | null;
	/** 仅站内工具结果可读。按需取回本次调用的原文或对照组裁剪稿。 */
	readSpotlight?(
		url: string,
		signal: AbortSignal,
		commandIndex?: number,
	): Promise<{ text: string; truncated: boolean }>;
	/** 在当前线程的文件面板里打开 orb 上的某个文件；只读的分享页不提供。 */
	openOrbFile?(path: string): void;
	/** 提问工具（`ask`）的完整内容：说明、表格、图片与引用（`components/thread/AskRecord`）。没有时只列题目与选项。 */
	askRecord?(
		html: string,
		/** 答完后给：每道题（按字段名）的回答；`fallback` 是表单与回答对不上时改列的内容 */
		answered?: {
			receipts: ReadonlyMap<string, AskReceipt>;
			fallback: ReactNode;
		},
	): ReactNode;
	/** 把一段文字接到当前线程输入框的末尾（回答被打断的提问）；只读的分享页不提供。 */
	draftReply?(text: string): void;
	/** 助手文件库里某个文件的内容地址（`computer_record` 卡片内嵌播放存进文件库的录像）；只读的分享页不提供。 */
	libraryFileUrl?(id: string): string;
	/**
	 * 渲染一个 agent 的状态头像（站内读 agent 头像设置，分享页读公开身份）。
	 * 不给时渲染器只用各 agent 的默认字形，不读任何设置。
	 */
	AgentAvatar?: ComponentType<AgentAvatarProps>;
	/** 渲染一个运行中子 agent 的已用时长（每秒走动）；不给时（分享页、导出）运行中的行不显示时长。 */
	AgentElapsed?: ComponentType<AgentElapsedProps>;
	/** 渲染一个运行中子 agent 的上下文占用条（窗口取自模型目录）；不给时不画。 */
	AgentContext?: ComponentType<AgentContextProps>;
	/** 视图（M33）的作答与帧；不给时视图只读显示、没有作答记录。 */
	view?: ViewHost;
}

/** 视图（M33，docs/plan-m33.md 的 C10）的宿主能力。 */
export interface ViewHost {
	/** 这次调用在转录里已有的作答（含在途提交）：块路径 → 作答。 */
	answers(toolCallId: string): ReadonlyMap<string, ViewAnswer>;
	/** 这次调用是否正挂起等待作答（`await`）。 */
	awaiting(toolCallId: string): boolean;
	/** 提交作答：挂起时作为工具结果返回，否则作为下一条消息。只读页不提供。 */
	submit?(toolCallId: string, answer: ViewAnswer, text: string): Promise<void>;
	/** 申请 HTML 视图帧，返回帧根地址；`fresh` = 旧帧失效，重新申请。 */
	openFrame?(toolCallId: string, fresh?: boolean): Promise<string>;
	/** 把一段文字填进输入框（不发送）。只读页不提供。 */
	compose?(text: string): void;
}

/** `ToolRenderHost.AgentAvatar` 的参数。 */
export interface AgentAvatarProps {
	/** agent 名（类型，如 `scout`），不是子 agent 的 id。 */
	agent: string;
	state: AgentVisualState;
	/** tooltip 与 aria-label。 */
	title: string;
	size?: number;
}

/** `ToolRenderHost.AgentContext` 的参数。 */
export interface AgentContextProps {
	/** task 卡片用这两个标识匹配同一次派工的实时进度。 */
	id?: string;
	toolCallId?: string;
	compactionBoundaries?: SubagentProgress["compactionBoundaries"];
	/** 当前占用的上下文 token 数。 */
	tokens: number;
	/** 实际所用的模型（`provider/id`，可带 `:级别`）。 */
	model: string;
}

/** `ToolRenderHost.AgentElapsed` 的参数。 */
export interface AgentElapsedProps {
	/** 子 agent 的 id。 */
	id: string;
	/** 派出它的调用：id 可能被后来的调用复用。 */
	toolCallId?: string;
}

export interface ToolRenderProps {
	toolCallId?: string;
	/** Wire tool name (may be an alias of the registry key, e.g. `grep` → search). */
	name: string;
	/** Parsed tool-call arguments with the internal `i` intent already stripped. */
	args: Record<string, unknown>;
	result?: ToolResultLike;
	/** Tool is still executing (live collab view). */
	running?: boolean;
	/** 运行中的结构化部分结果（tool_execution_update.partialResult）；仅在 running 且尚无 result 时有值。 */
	partial?: ToolResultLike;
	/** 调用开始执行的时刻（epoch ms）：只在实时视图里有值，运行中的计时、等待时长据此走动。 */
	startedAt?: number;
	/** Host capabilities (sub-session drill-down, …). */
	host?: ToolRenderHost;
	/** 编辑的操作行写成人话（审批卡）；不给时照原样显示。 */
	plainOps?: boolean;
	/** 输入段显示全文，不先截成几行（收在底部的原文点开时）。 */
	full?: boolean;
}

/**
 * 直出渲染器的参数（C10）：不套卡片外壳，三种规格来源都传下来——结果的 `details.view.spec`（在 `result` 里）、
 * `tool_execution_start` 的已修复参数（`liveArgs`）、toolCall 块里的原始参数（`args`，流式中是残缺对象）。
 */
export type ToolInlineProps = ToolRenderProps & {
	toolCallId: string;
	/** 参数仍在流式。 */
	streaming?: boolean;
	/** 已收到 `tool_execution_start`（参数已通过校验、调用已开始执行）。 */
	started?: boolean;
	/** `tool_execution_start` 带来的已修复参数（去掉了意图字段）。 */
	liveArgs?: Record<string, unknown>;
	/** 根元素的 ref（宿主在上面登记右键菜单）。 */
	rootRef?: (el: HTMLDivElement | null) => void;
};

export interface ToolRenderer {
	/**
	 * 头部摘要：一行内联内容（不得渲染块级元素）。有意图（`i`）时头部一直显示意图（收起、展开都一样），
	 * 没有意图才显示 Summary；完整参数由 Input 段给出。
	 */
	Summary: ComponentType<ToolRenderProps>;
	/**
	 * 头部右侧的结果读数（行数、+N −M、匹配数、通过数与耗时……），用 `tv-meta-*` 类按语义着色。
	 * 读数只在这里出现一次：Summary、Input、Result 不再重复。Omit when there is nothing to read out.
	 */
	Meta?: ComponentType<ToolRenderProps>;
	/**
	 * 展开体「输入」段：调用参数的完整视图（命令、代码、路径、模式、选项）。
	 * 只展示模型给出的参数；结果派生的信息放进 `Result`。渲染 null 时整段不出现。
	 */
	Input?: ComponentType<ToolRenderProps>;
	/**
	 * 结果已经写清这次做了什么时（写成了的编辑），返回参数原文：输出段提到前面，输入段收成卡片底部一行，点开看全文、可复制。
	 * 返回 null（没写成、还没有结果）或不提供时，照常先输入、后输出。
	 */
	foldedInput?(props: ToolRenderProps): string | null;
	/**
	 * 展开体「输出」段：执行结果（输出文本、diff、图片、错误、运行中的结构化进度）。
	 * 渲染 null 时整段不出现。
	 */
	Result?: ComponentType<ToolRenderProps>;
	/**
	 * 一次调用做了几件事、各有成败时（`task` 的子 agent）整体算什么：`part` 是有成有败，头部按警告显示，不算成功也不算
	 * 失败；`failed` 是一件都没成；`ok` 是结果标成出错、其实不算（主人改用消息回答了提问）。null 时照结果自己的成败。
	 */
	outcome?(props: ToolRenderProps): "part" | "failed" | "ok" | null;
	/** 为真时渲染器自己展示 partial，ToolView 不再输出文本尾巴。 */
	livePartial?: boolean;
	/** 输入段自己管限高（命令：切换按钮要留在裁切外面）。 */
	clipsInput?: boolean;
	/** 直出：有它时不出卡片外壳（头部 / 展开体）、不随批次开合，直接渲染它（视图）。 */
	Inline?: ComponentType<ToolInlineProps>;
}
