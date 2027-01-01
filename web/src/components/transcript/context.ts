/** 转录渲染上下文：工具结果 / 运行中工具查找、子 agent 查看、消息操作回调；`readOnly` 用于匿名分享页。 */
import { createContext, useContext } from "react";
import type { Schemas } from "../../api/client";
import type { SessionFiles } from "../../lib/local-url";
import type { RoleFace } from "../../lib/turn-role";
import type { ViewAnswer } from "../../lib/view/answer";
import type { JsonRecord } from "../../state/message-builder";
import type { LiveTool, SubagentLive } from "../../state/thread-reducer";
import type { TranscriptModel } from "../../state/transcript";
import type { MenuItem } from "../ui/primitives";

/** 回合头的身份来源（M9.6 §7.3）。 */
export interface TurnIdentities {
	/** 能显示的 role：设了头像的，以及站内没设头像的内置 role（默认字形）（站内 key = role id；分享页 key = 不透明键）。 */
	faces: readonly RoleFace[];
	/** 回落身份；undefined = 默认品牌标 */
	fallback?: { name?: string; avatar: Schemas["AvatarIdentity"] };
	fallbackKind: "agent" | "assistant" | "default";
}

export interface TranscriptContextValue {
	threadId: string;
	toolResults: Map<string, JsonRecord>;
	/** 工具结果带的文件快照（`TranscriptModel.toolEmbeds`）。 */
	toolEmbeds?: TranscriptModel["toolEmbeds"];
	/** 仅只读页或测试兜底提供；在线线程由 ToolCard 经 useThread 按 toolCallId 原子订阅，避免工具流式更新穿透上下文。 */
	liveTools?: Record<string, LiveTool>;
	/** 被 agent 崩溃打断的工具调用（`TranscriptModel.interruptedTools`）：没有结果、也不在跑的卡片显示「已中断」。不给时不推断。 */
	interruptedTools?: ReadonlySet<string>;
	/** 工具结果所属的会话文件（`TranscriptModel.sessionFiles`）：卡片据此把 `local://` 解析成 orb 上的路径。不给时不解析。 */
	sessionFiles?: SessionFiles;
	subagents?: Record<string, SubagentLive>;
	openSubagent(id: string): void;
	forkFrom(entryId: string): void;
	/** 回退到这条用户消息之前，原文放回输入区（消息菜单的「回到这里编辑」）。 */
	rewindTo(entryId: string): void;
	/** 打开原位 Rewind 选择器，可选把高亮框直接定位到 `entryId`（助手/工具消息菜单的「从这里回退…」）。 */
	openRewind?(entryId?: string): void;
	labelEntry(entryId: string): void;
	/** 打开转录里 artifact 卡片指向的 artifact（线程页：右面板；协调对话没有面板：整页查看器）。不给时卡片不可点。 */
	openArtifact?(id: string): void;
	/** 在文件面板打开；不给时打开所在线程页的文件面板。 */
	openFile?(path: string, line?: number): void;
	/** 只是顺便看一眼（收件箱）：不为了读文件叫醒环境。 */
	passive?: boolean;
	/** Space 协调对话：回复里的媒体只来自本对话附件与共享文件，不活读。 */
	spaceReply?: boolean;
	/** 只读（分享页）：消息菜单只留「复制」，task 卡片不提供「查看转录」。 */
	readOnly?: boolean;
	/**
	 * 子 agent 会话的转录：`threadId` 仍是所属线程，但调用编号是子会话自己的，可能与主会话相同，
	 * 所以不按编号去取线程的在途工具与后台任务。
	 */
	subSession?: boolean;
	/**
	 * 回合头身份（分享页从匿名身份接口组出）。不给时：只读 → 全部默认品牌标；
	 * 否则由转录自己读站内设置（role 头像、助手 / agent 身份）。
	 */
	identities?: TurnIdentities;
	/**
	 * 子 agent 头像（M13 R9；分享页取自匿名身份接口的 `agents`，只含设了自定义头像的）。只读时只用它，没有的
	 * agent 显示默认字形；非只读时不看它，由头像自己读站内的 agent 头像设置。
	 */
	agentFaces?: readonly Schemas["PublicAgentIdentity"][];
	/** 用户回合的头像（分享页取自匿名身份接口的 `user`）。只读时只用它，没有时显示默认字形；非只读时不看它。 */
	userFace?: Schemas["AvatarIdentity"];
	/** 视图（M33）的作答与帧；不给时视图只读显示、没有作答记录。 */
	view?: TranscriptViewHost;
}

/** 回合菜单拿到的这一轮（见 `TurnMenuContext`）。 */
export interface TurnMenuTurn {
	/** 回合最后一条助手消息的条目 id */
	entryId: string;
	/** 回合内的助手消息 */
	messages: readonly JsonRecord[];
	toolResults: ReadonlyMap<string, JsonRecord>;
}

/**
 * 回合脚注「⋯」菜单里由宿主追加的项（本轮完整对比，见 `changes/turn-snapshot`）；null = 没有。
 * 换函数即让各回合重算，须保持引用稳定。
 */
export const TurnMenuContext = createContext<
	((turn: TurnMenuTurn) => MenuItem[]) | null
>(null);

/** 转录宿主给视图的能力（`ToolCard` 据此为每次调用构造 `ViewHost`）。 */
export interface TranscriptViewHost {
	/** 转录里已有的作答（`TranscriptModel.viewAnswers`）。 */
	answers: ReadonlyMap<string, ReadonlyMap<string, ViewAnswer>>;
	/** 提交作答；只读页不给。 */
	submit?(toolCallId: string, answer: ViewAnswer, text: string): Promise<void>;
	/** 申请 HTML 视图帧。 */
	openFrame?(toolCallId: string, fresh?: boolean): Promise<string>;
	/** 把一段文字填进输入框（不发送）；只读页不给。 */
	compose?(text: string): void;
}

export const TranscriptContext = createContext<TranscriptContextValue | null>(
	null,
);

export function useTranscriptContext(): TranscriptContextValue {
	const ctx = useContext(TranscriptContext);
	if (!ctx) throw new Error("TranscriptContext 缺失");
	return ctx;
}

/**
 * 转录末尾正在画「待回复的回合头」（回合已开始、agent 还没有任何输出）：头像行 + 跃动的三点。
 * 此时 footer 里的 WorkingFooter 不再画「工作中」行，免得两处同时表示同一件事。
 */
export const AwaitingReplyContext = createContext(false);

/** 主线的消息气泡模式：主人气泡用强调色淡底、不放头像（Bot 气泡见 `BubbleMessage`）。 */
export const BubbleModeContext = createContext(false);
